// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/shell.go

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/term"
)

// Typing claude in a terminal opens it in a tether session through one line in the shell's startup
// file, the same for zsh and bash. It hands everything to `tether claude`, which picks what opens in
// a session and what goes straight to Claude Code.

const shellLine = `command -v tether >/dev/null && function claude { tether claude "$@"; } # claude opens in tether`
const codexShellLine = `command -v tether >/dev/null && function codex { tether codex-cli "$@"; } # codex opens in tether`

// ownClaudeRe finds a claude function or alias someone set up themselves, like tether's old wrapper.
var ownClaudeRe = regexp.MustCompile(`(?m)^[ \t]*(function[ \t]+claude\b|claude[ \t]*\(\)|alias[ \t]+claude=)`)
var ownCodexRe = regexp.MustCompile(`(?m)^[ \t]*(function[ \t]+codex\b|codex[ \t]*\(\)|alias[ \t]+codex=)`)

// claudeCommands are Claude Code's own commands, which need no session.
var claudeCommands = []string{"accept-program", "agents", "attach", "auth", "auto-mode", "doctor", "gateway", "import", "install", "kill", "logs", "mcp", "plugin", "plugins",
	"purge", "respawn", "rm", "setup-token", "stop", "ultrareview", "update", "upgrade"}

// claudeOneShots are options that print something or start Claude elsewhere, and then exit.
var claudeOneShots = []string{"-p", "--print", "-v", "--version", "-h", "--help", "--bg", "--cloud", "--desktop", "--tmux"}

// needsNoSession reports whether these claude arguments print something or run a command and exit.
func needsNoSession(args []string) bool {
	command := ""
	for _, a := range args {
		if a == "--" { // the prompt follows
			break
		}
		if slices.Contains(claudeOneShots, a) {
			return true
		}
		if command == "" && !strings.HasPrefix(a, "-") {
			command = a
		}
	}
	return slices.Contains(claudeCommands, command)
}

// cmdClaude is what typing claude runs: a new session, or Claude Code itself for its one-off commands,
// in a pipe, inside a tether session, and with TETHER=0.
func cmdClaude(args []string) error {
	tty := term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
	if tty && os.Getenv("TETHER_SESSION") == "" && os.Getenv("TETHER") != "0" && !needsNoSession(args) {
		return cmdRun(append([]string{"--"}, args...))
	}
	claude, err := claudePath()
	if err != nil {
		return err
	}
	return syscall.Exec(claude, append([]string{"claude"}, args...), os.Environ())
}

// shellFile is the startup file of an interactive shell, or "" for one the line doesn't work in.
func shellFile(shell string) string {
	home, _ := os.UserHomeDir()
	switch filepath.Base(shell) {
	case "zsh":
		if dir, err := exec.Command(shell, "-c", `printf %s "${ZDOTDIR:-$HOME}"`).Output(); err == nil && filepath.IsAbs(string(dir)) { // ~/.zshenv can move it
			home = string(dir)
		}
		return filepath.Join(home, ".zshrc")
	case "bash":
		if runtime.GOOS == "darwin" { // its terminals open login shells, which don't read .bashrc
			return filepath.Join(home, ".bash_profile")
		}
		return filepath.Join(home, ".bashrc")
	}
	return ""
}

// addShellLine puts the line at the end of a startup file's text.
func addShellLine(data []byte, line string) []byte {
	text := string(data)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return []byte(text + line + "\n")
}

// removeShellLine takes the line out of a startup file's text again.
func removeShellLine(data []byte) []byte {
	lines := strings.SplitAfter(string(data), "\n")
	return []byte(strings.Join(slices.DeleteFunc(lines, func(l string) bool {
		l = strings.TrimSpace(l)
		return l == shellLine || l == codexShellLine
	}), ""))
}
