// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/tmux.go

package main

import (
	"bytes"
	"cmp"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

//go:embed assets/tmux.conf
var tmuxConf []byte

var (
	nameRe   = regexp.MustCompile(`^(?:claude|qwen|codex)-[a-z0-9_-]{1,32}-[0-9]{1,9}$`)
	slugBad  = regexp.MustCompile(`[^a-z0-9_-]+`)
	errNoRun = errors.New("no server running")
)

// Session is one live tmux session running a coding agent.
type Session struct {
	Name     string
	Created  time.Time
	Activity time.Time // last pane output
	Attached int
	Cwd      string
}

func validName(name string) bool { return nameRe.MatchString(name) }

// socketName is the dedicated tmux server; TETHER_TMUX_SOCKET overrides it for tests.
func socketName() string {
	if s := os.Getenv("TETHER_TMUX_SOCKET"); s != "" {
		return s
	}
	return "tether"
}

func stateDir() string {
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "tether")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "tether")
}

func confPath() string { return filepath.Join(stateDir(), "tmux.conf") }

// tmuxArgs prefixes args with the socket and config. The config is only read when the
// server starts, so it is (re)written here before any server can be started. -u: without a UTF-8
// locale, as on many servers, tmux prints tabs and other characters as "_" and no session is found.
func tmuxArgs(args ...string) []string {
	if cur, err := os.ReadFile(confPath()); err != nil || !bytes.Equal(cur, tmuxConf) {
		os.MkdirAll(stateDir(), 0o700)
		os.WriteFile(confPath(), tmuxConf, 0o600)
	}
	return append([]string{"-u", "-L", socketName(), "-f", confPath()}, args...)
}

func tmux(args ...string) (string, error) { return tmuxIn("", args...) }

// tmuxIn is tmux with something to read. Text you or Claude wrote goes in this way: every user of the
// machine can see a command's arguments, and tmux takes only 16 KB of them.
func tmuxIn(stdin string, args ...string) (string, error) {
	cmd := exec.Command("tmux", tmuxArgs(args...)...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	cmd.Env = cleanEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if strings.HasPrefix(msg, "no server running") || strings.HasPrefix(msg, "error connecting to") {
			return "", errNoRun
		}
		return "", fmt.Errorf("tmux %s: %s", args[0], msg)
	}
	return string(out), nil
}

// slug turns a directory into the middle part of a session name.
func slug(dir string) string {
	s := strings.Trim(slugBad.ReplaceAllString(strings.ToLower(filepath.Base(dir)), "-"), "-")
	if len(s) > 32 {
		s = strings.Trim(s[:32], "-")
	}
	if s == "" {
		s = "root"
	}
	return s
}

func listSessions() ([]Session, error) {
	out, err := tmux("list-sessions", "-F", "#{session_name}\t#{session_created}\t#{window_activity}\t#{session_attached}\t#{pane_current_path}")
	if err == errNoRun {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []Session
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 5 || !validName(f[0]) {
			continue
		}
		created, _ := strconv.ParseInt(f[1], 10, 64)
		activity, _ := strconv.ParseInt(f[2], 10, 64)
		attached, _ := strconv.Atoi(f[3])
		list = append(list, Session{Name: f[0], Created: time.Unix(created, 0), Activity: time.Unix(activity, 0), Attached: attached, Cwd: f[4]})
	}
	return list, nil
}

func sessionExists(name string) bool {
	_, err := tmux("has-session", "-t", "="+name)
	return err == nil
}

// newSession starts argv in a detached session named <agent>-<dir>-<n>. A name is never used
// twice: pages keep unsent messages and drafts by session name, and a new chat must not get an old one's.
// tmux runs argv as the pane's only process, so the session ends when the agent exits.
func newSession(agent, dir string, argv []string) (string, error) {
	live, err := listSessions()
	if err != nil {
		return "", err
	}
	base := slug(dir)
	counter := base
	if agent == "codex" {
		counter = filepath.Join(agent, base)
	}
	last := filepath.Join(numbersDir(), counter) // the last number given out
	data, err := os.ReadFile(last)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	n, _ := strconv.Atoi(string(data))
	for _, s := range live {
		if num, ok := strings.CutPrefix(s.Name, agent+"-"+base+"-"); ok {
			if i, err := strconv.Atoi(num); err == nil {
				n = max(n, i)
			}
		}
	}
	for range 100 {
		n++
		if err := writeAtomic(last, []byte(strconv.Itoa(n))); err != nil {
			return "", err
		}
		name := fmt.Sprintf("%s-%s-%d", agent, base, n)
		err := newSessionNamed(name, dir, argv)
		if err == nil {
			return name, nil
		}
		if !strings.Contains(err.Error(), "duplicate session") {
			return "", err
		}
	}
	return "", errors.New("no free session name")
}

// newSessionNamed starts a detached session with a fixed name and remembers its launch argv.
func newSessionNamed(name, dir string, argv []string) error {
	orig := argv
	// With a single argument tmux hands the command to sh -c, so quote it and exec.
	if len(argv) == 1 {
		argv = []string{"exec " + shQuote(argv[0])}
	}
	args := []string{"new-session", "-d", "-s", name, "-c", dir, "-e", "TETHER_SESSION=" + name, "-e", "COLORTERM=truecolor"}
	if isCodex(name) {
		// A running tmux server can have a different PATH from the caller that found Codex.
		for _, key := range []string{"PATH", "CODEX_HOME"} {
			if value := os.Getenv(key); value != "" {
				args = append(args, "-e", key+"="+value)
			}
		}
	} else {
		args = append(args, "-e", todoTools+"="+cmp.Or(os.Getenv(todoTools), "1"))
	}
	if isQwen(name) {
		defaults, err := writeQwenDefaults(name)
		if err != nil {
			return err
		}
		args = append(args, "-e", qwenDefaultsEnv+"="+defaults)
	}
	args = append(append(args, "--"), argv...)
	if _, err := tmux(args...); err != nil {
		return err
	}
	recordArgv(name, orig) // best effort: sessionArgv falls back to the pane's start command
	return nil
}

func killSession(name string) error {
	_, err := tmux("kill-session", "-t", "="+name)
	return err
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
