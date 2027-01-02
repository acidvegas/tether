// tether - run coding agents in tmux and watch them from a browser
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"golang.org/x/term"
)

const usage = `usage: tether <command> [args]

  install [-listen addr] [-root dir] [-skip-permissions] [-insecure] [-yes]
                           set tether up: the command, a service that runs the web UI, Claude Code's
                           hooks, and claude opening in tether when you type it
  update                   get the newest release and restart the web UI with it
  uninstall [-yes]         take those out again
  run [--] [claude args]   start claude in a new tmux session and attach
  claude [claude args]     what typing claude runs: "run", or Claude Code itself for commands like claude update
  codex [--] [codex args]   start Codex in a new tmux session and attach
  qwen [qwen args]         the same with Qwen Code
  ls                       list live sessions
  attach <name>            attach to a live session
  kill <name>              end a live session
  serve [-listen addr] [-skip-permissions] [-insecure] [-root dir]
                           serve the web UI; -insecure lets other machines connect without a PIN
  hook                     record session state (called by Claude Code hooks)
  limits                   record plan and context usage from the status line JSON on stdin
  key [--code|--remove n]  list the passkeys that sign in, make a one-time code to sign in without one, or remove one
  version                  say which version this is
  pin [--clear|--signout]  set the web UI's PIN, remove it, or sign every device out
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}

	var err error
	switch os.Args[1] {
	case "install":
		err = cmdInstall(os.Args[2:])
	case "update":
		err = cmdUpdate(os.Args[2:])
	case "version", "-v", "--version":
		fmt.Println(version)
	case "uninstall":
		err = cmdUninstall(os.Args[2:])
	case "run":
		err = cmdRun(os.Args[2:])
	case "claude":
		err = cmdClaude(os.Args[2:])
	case "codex":
		err = cmdCodex(os.Args[2:])
	case "codex-cli":
		err = cmdCodexCLI(os.Args[2:])
	case "codex-pane":
		err = cmdCodexPane(os.Args[2:])
	case "qwen":
		err = cmdQwen(os.Args[2:])
	case "ls":
		err = cmdLs()
	case "attach":
		err = cmdAttach(os.Args[2:])
	case "kill":
		err = cmdKill(os.Args[2:])
	case "serve":
		err = cmdServe(os.Args[2:])
	case "hook":
		cmdHook()
	case "push":
		cmdPush(os.Args[2:])
	case "rename":
		cmdRename(os.Args[2:])
	case "limits":
		cmdLimits()
	case "key":
		err = cmdKey(os.Args[2:])
	case "pin":
		err = cmdPin(os.Args[2:])
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "tether:", err)
		os.Exit(1)
	}
}

// cmdRun starts the real claude binary in a new tmux session, then attaches to it.
func cmdRun(args []string) error {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}

	claude, err := claudePath()
	if err != nil {
		return err
	}
	return runSession("claude", claudeArgv(claude, args...), args)
}

// runSession starts argv in a new session here and attaches to it. args are the ones that were typed.
func runSession(agent string, argv, args []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}

	tty := term.IsTerminal(int(os.Stdin.Fd()))
	if live := liveResumeTarget(cwd, agent, args, tty); live != "" {
		fmt.Fprintf(os.Stderr, "tether: that conversation is already open in %s, attaching to it\n", live)
		if !tty {
			fmt.Println(live)
			return nil
		}
		return execAttach(live)
	}

	return launchSession(agent, cwd, argv, tty)
}

func launchSession(agent, cwd string, argv []string, tty bool) error {
	name, err := newSession(agent, cwd, argv)
	if err != nil {
		return err
	}
	if !tty {
		fmt.Println(name)
		return nil
	}
	return execAttach(name)
}

// liveResumeTarget returns the live session to attach to instead of starting a second claude on a
// conversation that is already running: --resume <id> and --continue are matched against the session
// ids the hooks recorded. A bare --resume opens Claude's own picker, so the conversation isn't known
// yet; in a terminal, the sessions already live in this directory are offered first.
func liveResumeTarget(cwd, agent string, args []string, tty bool) string {
	id, bare, cont := resumeArgs(args)
	if !bare && !cont && id == "" {
		return ""
	}
	live, err := listSessions()
	if err != nil || len(live) == 0 {
		return ""
	}
	states := readStates()
	if cont {
		id = newestTranscriptID(cwd, agent)
	}
	if id != "" {
		for _, s := range live {
			if strings.HasPrefix(s.Name, agent+"-") && states[s.Name].SessionID == id {
				return s.Name
			}
		}
		return ""
	}
	if !tty {
		return ""
	}
	var here []Session
	for _, s := range live {
		if s.Cwd == cwd && strings.HasPrefix(s.Name, agent+"-") {
			here = append(here, s)
		}
	}
	if len(here) == 0 {
		return ""
	}
	fmt.Fprintln(os.Stderr, "Already live in this directory:")
	for i, s := range here {
		title := ""
		if t, ok := transcripts.byPath(states[s.Name].Transcript); ok {
			title = t.Title
			if title == "" {
				title = t.Prompt
			}
		}
		fmt.Fprintf(os.Stderr, "  %d) %s  %s\n", i+1, s.Name, clip(title, 60))
	}
	fmt.Fprint(os.Stderr, "Attach to one (number), or Enter to pick a conversation to resume: ")
	var line string
	fmt.Fscanln(os.Stdin, &line)
	if n, err := strconv.Atoi(strings.TrimSpace(line)); err == nil && n >= 1 && n <= len(here) {
		return here[n-1].Name
	}
	return ""
}

// resumeArgs reads claude's resume flags: the session id given to --resume/-r, whether --resume was
// given without one (Claude then shows a picker), and whether --continue/-c was given.
func resumeArgs(args []string) (id string, bare, cont bool) {
	for i, a := range args {
		switch {
		case a == "--continue" || a == "-c":
			cont = true
		case a == "--resume" || a == "-r":
			if i+1 < len(args) && uuidRe.MatchString(args[i+1]) {
				id = args[i+1]
			} else {
				bare = true
			}
		case strings.HasPrefix(a, "--resume="):
			if v := strings.TrimPrefix(a, "--resume="); uuidRe.MatchString(v) {
				id = v
			} else {
				bare = true
			}
		}
	}
	return id, bare, cont
}

// newestTranscriptID is the conversation --continue would pick: the newest transcript of this directory.
// Both name a directory's project folder after its path with every non-alphanumeric byte as "-".
func newestTranscriptID(cwd, agent string) string {
	project := regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(cwd, "-")
	dir := filepath.Join(projectsDir(), project)
	if agent == "qwen" {
		dir = filepath.Join(qwenProjectsDir(), project, "chats")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	var newest string
	var at time.Time
	for _, f := range files {
		if info, err := os.Stat(f); err == nil && info.ModTime().After(at) {
			newest, at = f, info.ModTime()
		}
	}
	return strings.TrimSuffix(filepath.Base(newest), ".jsonl")
}

func cmdLs() error {
	live, err := listSessions()
	if err != nil {
		return err
	}
	states := readStates()
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tSTATE\tVIEWERS\tAGE\tDIR")
	for _, s := range live {
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\n", s.Name, sessionState(s, states[s.Name]), s.Attached, time.Since(s.Created).Round(time.Second), s.Cwd)
	}
	return w.Flush()
}

func cmdAttach(args []string) error {
	if len(args) != 1 || !validName(args[0]) {
		return fmt.Errorf("usage: tether attach <name>")
	}
	return execAttach(args[0])
}

func cmdKill(args []string) error {
	if len(args) != 1 || !validName(args[0]) {
		return fmt.Errorf("usage: tether kill <name>")
	}
	return killSession(args[0])
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:3000", "address to listen on, or unix:/path for a private socket")
	skip := fs.Bool("skip-permissions", false, "start web-launched sessions with --dangerously-skip-permissions")
	insecure := fs.Bool("insecure", false, "let other machines connect without a PIN")
	root := fs.String("root", "~/dev", "the only directory tree new sessions can be started in from the web UI")
	fs.Parse(args)
	return serve(*listen, *skip, *insecure, *root)
}

// execAttach replaces this process with a tmux client attached to the session.
func execAttach(name string) error {
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		return err
	}
	argv := append([]string{"tmux"}, tmuxArgs("attach-session", "-t", "="+name)...)
	// The tmux client draws on this terminal, so it needs the TERM that cleanEnv drops.
	return syscall.Exec(tmux, argv, append(cleanEnv(), "TERM="+os.Getenv("TERM")))
}

// claudeSettings turns off Claude Code's wheel-scroll acceleration for tether sessions. With it on,
// the lines moved per wheel event depend on event timing (1 to 36), so a phone swipe cannot track
// the finger; with it off every wheel event moves exactly one line.
const claudeSettings = `{"wheelScrollAccelerationEnabled":false}`

// claudeArgv builds the claude command line, adding claudeSettings unless the caller passes its own --settings.
func claudeArgv(claude string, args ...string) []string {
	for _, a := range args {
		if a == "--settings" || strings.HasPrefix(a, "--settings=") {
			return append([]string{claude}, args...)
		}
	}
	return append([]string{claude, "--settings", claudeSettings}, args...)
}

// claudePath finds the real claude binary (typing claude runs a shell function, which PATH lookup skips).
func claudePath() (string, error) {
	if p := os.Getenv("TETHER_CLAUDE"); p != "" {
		return p, nil
	}
	p, err := exec.LookPath("claude")
	if err != nil {
		return "", fmt.Errorf("claude not found in PATH")
	}
	return p, nil
}

// cleanEnv is the environment handed to tmux: the caller's, minus anything that belongs to
// the caller's own terminal or Claude Code process and would be wrong inside the new session.
func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case k == "TMUX", k == "TMUX_PANE", k == "TERM", strings.HasPrefix(k, "TERM_PROGRAM"),
			k == "GPG_TTY", k == "CLAUDECODE", strings.HasPrefix(k, "CLAUDE_") && k != "CLAUDE_CONFIG_DIR", k == "AI_AGENT", // the config dir is yours, and tether reads the chats there
			k == "TETHER_SESSION", k == "CODEX_THREAD_ID":
			continue
		}
		env = append(env, kv)
	}
	return env
}
