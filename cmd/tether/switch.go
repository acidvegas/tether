package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// recordArgv remembers the argv a session was launched with.
func recordArgv(name string, argv []string) error {
	out, err := json.Marshal(argv)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(argvDir(), 0o700); err != nil {
		return err
	}
	return writeAtomic(filepath.Join(argvDir(), name+".json"), out)
}

// sessionArgv returns a session's launch argv: the record if there is one, else
// the pane's start command (for chats started before argv was recorded).
func sessionArgv(name string) ([]string, error) {
	if data, err := os.ReadFile(filepath.Join(argvDir(), name+".json")); err == nil {
		var argv []string
		if json.Unmarshal(data, &argv) == nil && len(argv) > 0 {
			return argv, nil
		}
	}
	out, err := tmux("display", "-p", "-t", "="+name+":", "#{pane_start_command}")
	if err != nil {
		return nil, err
	}
	argv, err := shellSplit(strings.TrimSpace(out))
	if err != nil {
		return nil, err
	}
	if len(argv) == 0 {
		return nil, errors.New("no start command for " + name)
	}
	return argv, nil
}

// shellSplit splits a command line the way sh would for plain words: '…' (with
// '\” for a quote), "…", backslash escapes. A leading "exec " is dropped.
// tmux 3.6 prints pane_start_command for a multi-arg command as the args joined
// by spaces, double-quoting (with \" escapes) only the ones that need it, e.g.
// sleep "a b" "{\"x\":1}" "it's". A single-arg command shows as exec '<arg>'.
func shellSplit(s string) ([]string, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "exec ")
	var out []string
	var cur strings.Builder
	has := false
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n':
			if has {
				out = append(out, cur.String())
				cur.Reset()
				has = false
			}
		case c == '\'':
			has = true
			i++
			for ; i < len(rs) && rs[i] != '\''; i++ {
				cur.WriteRune(rs[i])
			}
			if i >= len(rs) {
				return nil, errors.New("unterminated single quote")
			}
		case c == '"':
			has = true
			i++
			for ; i < len(rs) && rs[i] != '"'; i++ {
				if rs[i] == '\\' && i+1 < len(rs) && strings.ContainsRune("\"\\$`", rs[i+1]) {
					i++
				}
				cur.WriteRune(rs[i])
			}
			if i >= len(rs) {
				return nil, errors.New("unterminated double quote")
			}
		case c == '\\':
			has = true
			if i+1 < len(rs) {
				i++
				cur.WriteRune(rs[i])
			}
		default:
			has = true
			cur.WriteRune(c)
		}
	}
	if has {
		out = append(out, cur.String())
	}
	return out, nil
}

// Flag arity table: an allowlist taken from Claude Code 2.1.348's `claude --help`
// plus its hidden flags (commander semantics). Any flag not in one of the four
// sets makes switchArgv refuse, because its arity is unknown.
var (
	valueFlags = setOf("--agent --agents --append-system-prompt --autocompact --debug-file --effort --environment --fallback-model --input-format --json-schema --max-budget-usd --model -n --name --output-format --permission-mode --permission-prompts --plugin-dir --plugin-url --remote-control-session-name-prefix --session-id --setting-sources --settings --system-prompt --system-prompt-snapshot --permission-prompt-tool " +
		// hidden
		"--plan-mode-instructions --prefill --workload --agent-id --parent-session-id --sdk-url --advisor --fast-mode --resume-session-at --rewind-files --system-prompt-file --append-system-prompt-file --managed-settings --plugin-dir-no-mcp --max-turns --max-thinking-tokens --thinking --task-budget --inherit-permission-mode")
	listFlags = setOf("--add-dir --betas --file --mcp-config --allowed-tools --allowedTools --disallowed-tools --disallowedTools --tools --channels --dangerously-load-development-channels") // take every following token that is not a flag
	optFlags  = setOf("-r --resume -d --debug --cloud --from-pr --prompt-suggestions --remote-control --teleport -w --worktree")                                                              // take the next token only if it is not a flag
	boolFlags = setOf("--allow-account-switch --allow-dangerously-skip-permissions --ax-screen-reader --bare --bg --background --brief -c --continue --chrome --dangerously-skip-permissions --desktop --disable-slash-commands --exclude-dynamic-system-prompt-sections --fork-session --forward-subagent-text -h --help --ide --include-hook-events --include-partial-messages --no-chrome --no-session-persistence -p --print --replay-user-messages --restricted --safe-mode --strict-mcp-config --tmux --verbose -v --version")
)

func setOf(s string) map[string]bool {
	m := map[string]bool{}
	for _, f := range strings.Fields(s) {
		m[f] = true
	}
	return m
}

func isFlag(a string) bool { return len(a) > 1 && a[0] == '-' }

// restrictionFlags narrow what a chat may do. A restarted chat must never lose one.
var restrictionFlags = setOf("--allowed-tools --allowedTools --disallowed-tools --disallowedTools --tools --permission-mode --settings --setting-sources --mcp-config --strict-mcp-config")

func effortArgOK(e string) bool { return e == "ultracode" || effortOK(e) }

// switchArgv builds the argv that restarts a chat on its transcript with a new
// model and effort. base[0] is the program. Resume/continue/model/effort flags
// and the positional prompt (which must not be sent again) are dropped;
// everything else, including --settings and --mcp-config pairs, is kept in order.
//
// It fails closed, returning an error when it cannot be sure what a token is:
//   - an unknown flag (not in the arity tables), including combined short
//     flags like -cp, because its arity decides what the next token is;
//   - a required value (or the first value of a list flag) that is missing or
//     starts with a dash, even a bare - or --: commander takes it as the value;
//   - a would-be prompt right after a restriction list flag written as
//     --flag=value (tools, --mcp-config), which could be one more value of it.
//
// After a single-value flag (--permission-mode plan), or after a flag with a
// space-separated list (which swallows every non-flag token), there is no
// ambiguity. Everything after "--" is the prompt and is dropped.
func switchArgv(base []string, transcriptID, model, effort string) ([]string, error) {
	if len(base) == 0 {
		return nil, errors.New("empty argv")
	}
	if model != "" && !modelArgRe.MatchString(model) {
		return nil, errors.New("invalid model")
	}
	if !effortArgOK(effort) {
		return nil, errors.New("invalid effort")
	}
	out := []string{base[0]}
	ambiguous := false // inside the tail of a --restriction-list=value
	for i := 1; i < len(base); i++ {
		a := base[i]
		if a == "--" { // everything after is the prompt
			break
		}
		if !isFlag(a) {
			if ambiguous {
				return nil, errors.New("positional after a restriction flag value")
			}
			continue // positional: the prompt
		}
		ambiguous = false
		name, _, hasEq := strings.Cut(a, "=")
		if !strings.HasPrefix(a, "--") && len(a) != 2 {
			return nil, errors.New("combined short flag " + a)
		}
		known := valueFlags[name] || listFlags[name] || optFlags[name] || boolFlags[name]
		if !known || (!strings.HasPrefix(name, "--") && hasEq) {
			return nil, errors.New("unknown flag " + name)
		}
		drop := name == "--resume" || name == "-r" || name == "--continue" || name == "-c" || name == "--model" || name == "--effort"
		var vals []string
		if hasEq {
			ambiguous = listFlags[name] && restrictionFlags[name]
		} else {
			switch {
			case valueFlags[a]:
				// A required value is taken whatever it looks like, so one that
				// starts with a dash (or is missing) cannot be told from a flag.
				if i+1 >= len(base) || strings.HasPrefix(base[i+1], "-") {
					return nil, errors.New("value of " + a + " is missing or starts with a dash")
				}
				i++
				vals = base[i : i+1]
			case listFlags[a]:
				if i+1 >= len(base) || strings.HasPrefix(base[i+1], "-") {
					return nil, errors.New("first value of " + a + " is missing or starts with a dash")
				}
				for i+1 < len(base) && !isFlag(base[i+1]) {
					i++
					vals = append(vals, base[i])
				}
			case optFlags[a]:
				if i+1 < len(base) && !isFlag(base[i+1]) {
					i++
					vals = base[i : i+1]
				}
			}
		}
		if !drop {
			out = append(out, a)
			out = append(out, vals...)
		}
	}
	out = append(out, "--resume", transcriptID)
	if model != "" {
		out = append(out, "--model", model)
	}
	if effort != "" {
		out = append(out, "--effort", effort)
	}
	return out, nil
}

// ChatChoice is the model, effort and ultracode setting a chat was last switched to.
type ChatChoice struct {
	Model     string `json:"model"`
	Effort    string `json:"effort"`
	Ultracode bool   `json:"ultracode"`
}

var modelArgRe = regexp.MustCompile(`^[a-z0-9][a-z0-9.\-\[\]]{0,63}$`)

func effortOK(e string) bool {
	switch e {
	case "", "low", "medium", "high", "xhigh", "max":
		return true
	}
	return false
}

// valid says whether a choice is safe to turn into command-line flags.
func (c ChatChoice) valid() bool {
	return (c.Model == "" || modelArgRe.MatchString(c.Model)) && effortOK(c.Effort)
}

var transcriptIDRe = regexp.MustCompile(`^[0-9a-fA-F-]{8,64}$`)

func choicesDir() string { return filepath.Join(stateDir(), "choices") }

func choicePath(id string) (string, error) {
	if !transcriptIDRe.MatchString(id) {
		return "", errors.New("invalid transcript id")
	}
	return filepath.Join(choicesDir(), id+".json"), nil
}

// saveChoice records a chat's choice by transcript id so a later resume reapplies it.
func saveChoice(id string, c ChatChoice) error {
	if !c.valid() {
		return errors.New("invalid model or effort")
	}
	p, err := choicePath(id)
	if err != nil {
		return err
	}
	out, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return writeAtomic(p, out)
}

func loadChoice(id string) (ChatChoice, bool) {
	var c ChatChoice
	p, err := choicePath(id)
	if err != nil {
		return c, false
	}
	data, err := os.ReadFile(p)
	if err != nil || json.Unmarshal(data, &c) != nil || !c.valid() {
		return ChatChoice{}, false
	}
	return c, true
}

// choiceFlags turns a choice into claude flags; ultracode is an effort level.
func choiceFlags(c ChatChoice) []string {
	var out []string
	if modelArgRe.MatchString(c.Model) {
		out = append(out, "--model", c.Model)
	}
	if c.Ultracode {
		out = append(out, "--effort", "ultracode")
	} else if effortOK(c.Effort) && c.Effort != "" {
		out = append(out, "--effort", c.Effort)
	}
	return out
}
