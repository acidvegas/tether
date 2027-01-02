// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/codex.go

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/term"
)

func isCodex(name string) bool { return strings.HasPrefix(name, "codex-") }

func codexPath() (string, error) {
	bin := os.Getenv("TETHER_CODEX")
	if bin == "" {
		bin = "codex"
	}
	path, err := exec.LookPath(bin)
	if err != nil {
		return "", fmt.Errorf("cannot run Codex (%s): %w", bin, err)
	}
	return filepath.Abs(path)
}

// cmdCodexCLI is the shell wrapper. Native commands and pipes use Codex directly.
func cmdCodexCLI(args []string) error {
	if term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) &&
		os.Getenv("TETHER_SESSION") == "" && os.Getenv("TETHER") != "0" && !codexNeedsNoSession(args) {
		return cmdCodex(args)
	}
	bin, err := codexPath()
	if err != nil {
		return err
	}
	return syscall.Exec(bin, append([]string{bin}, args...), os.Environ())
}

func codexNeedsNoSession(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if slices.Contains([]string{"-h", "--help", "-V", "--version"}, arg) {
			return true
		}
	}
	return len(args) > 0 && slices.Contains([]string{"agents", "exec", "e", "review", "login", "logout", "mcp",
		"plugin", "app-server", "remote-control", "completion", "update", "doctor", "sandbox", "debug",
		"queue", "archive", "delete", "migrate-rollouts", "migrate-nfs-db", "unarchive", "exec-server", "features", "help"}, args[0])
}

// cmdCodex passes arguments to Codex itself, including its native resume picker.
func cmdCodex(args []string) error {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	bin, err := codexPath()
	if err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	tty := term.IsTerminal(int(os.Stdin.Fd()))
	if len(args) == 2 && args[0] == "resume" {
		if name := liveCodexThread(args[1]); name != "" {
			if tty {
				return execAttach(name)
			}
			fmt.Println(name)
			return nil
		}
	}
	argv, err := codexPaneArgv(bin, args...)
	if err != nil {
		return err
	}
	if tty && len(args) > 0 && args[0] == "resume" && !slices.ContainsFunc(args[1:], func(arg string) bool {
		return arg != "--last" && arg != "--all" && arg != "--include-non-interactive"
	}) {
		// A picker or --last chooses the thread inside Codex. A prompt or settings override
		// must stay with the native invocation, since attaching would discard those arguments.
		argv = slices.Insert(argv, 2, codexAttachFlag+strconv.Itoa(os.Getpid()))
	}
	return launchSession("codex", cwd, argv, tty)
}

func isCodexTranscript(path string) bool {
	return filepath.Dir(path) == codexLogDir() && uuidRe.MatchString(strings.TrimSuffix(filepath.Base(path), ".jsonl"))
}

func liveCodexThread(id string) string {
	if !uuidRe.MatchString(id) {
		return ""
	}
	live, err := listSessions()
	if err != nil {
		return ""
	}
	states := readStates()
	for _, pane := range live {
		if !isCodex(pane.Name) {
			continue
		}
		if st := states[pane.Name]; st.SessionID == id {
			return pane.Name
		} else if st.SessionID != "" {
			continue
		}
		// A resume is already on its way while the TUI is starting.
		argv, _ := sessionArgv(pane.Name)
		if len(argv) >= 3 && argv[1] == "codex-pane" {
			args, _ := codexPaneArgs(argv[2:])
			if len(args) == 3 && args[1] == "resume" && args[2] == id {
				return pane.Name
			}
		}
	}
	return ""
}
