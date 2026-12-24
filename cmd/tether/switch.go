// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/switch.go

package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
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

// oneShotFlags only make sense for the launch that named them: which session to
// start or fork, and where to rewind it. A restart resumes the transcript instead.
var oneShotFlags = setOf("-r --resume -c --continue --session-id --fork-session --resume-session-at --rewind-files")

// switchArgv builds the argv that restarts a chat on its transcript with a new
// model and effort. base[0] is the program. Resume/continue and the other
// one-shot launch flags, model/effort flags and the positional prompt (which
// must not be sent again) are dropped, with their values; everything else,
// including --settings and --mcp-config pairs, is kept in order.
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
		drop := oneShotFlags[name] || name == "--model" || name == "--effort"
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
	defer choiceVersion.Add(1)
	return writeAtomic(p, out)
}

// choiceVersion changes whenever a choice is saved, so values read from them are read again.
var choiceVersion atomic.Int64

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

// Switch copy and timing.
const (
	refuseArgv      = "Couldn't switch: this chat's command line couldn't be read safely. Start it again from tether."
	refuseNoChat    = "Couldn't switch: this chat has no conversation yet. Send a message first."
	refuseMode      = "Couldn't switch: this chat's permission mode isn't on its screen right now. Try again in a moment."
	refuseDraft     = "Couldn't switch: there's unsent text in Claude's message box, which a restart would lose. Open the terminal and send or clear it first."
	switchPending   = "A switch is already pending for this chat."
	ultraNeedsXhigh = "This model can't run ultracode (needs xhigh effort)."
	confirmWait     = 20 * time.Second // for the status line to report the new model
	keepFinished    = 5 * time.Minute  // a done or failed switch stays in the chat poll this long
	restoreSettle   = 5 * time.Second  // a chat restarted on its old command gets this long before held messages go in
)

// pendingSwitch is a switch asked for in one chat: waiting for Claude to be idle (pending), restarted
// and waiting for the status line to confirm it (switching), then done or failed. Held are messages
// sent meanwhile, typed in order once it ends.
type pendingSwitch struct {
	Req    SwitchReq
	Since  time.Time
	Status string // pending|switching|done|failed; internal: cancelled, and lost (left by the last run)
	Err    string
	Held   []string
	Unsent []string // held messages that couldn't be sent, shown until cleared

	tid string // the chat's transcript when asked, so a new chat reusing the name doesn't inherit it

	force    bool       // fire even with background work running
	killed   time.Time  // when the old process was ended, so only hooks after it confirm
	fired    time.Time  // when the chat was restarted
	ended    time.Time  // when it finished
	flushAt  time.Time  // held messages go out from then on
	flushing bool       // held messages are being typed: new ones queue behind them
	plan     switchPlan // the restart, kept to restore the chat if the new process exits
}

func (p *pendingSwitch) active() bool { return p.Status == "pending" || p.Status == "switching" }

// queuedNow is how many messages hold a switch in Claude Code's own queue: only counted while
// Claude is idle (while it works, the busy warning says it all).
func (sw *switcher) queuedNow(name, state string) int {
	if sw.queued == nil || state != "idle" {
		return 0
	}
	return sw.queued(name)
}

// busy says whether a chat has a switch under way or messages still to type for it: its session
// may be gone from tmux for a moment (restarting), and its files must stay.
func (sw *switcher) busy(name string) bool {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	p := sw.pending[name]
	return p != nil && (p.active() || p.flushing || len(p.Held) > 0)
}

// typing says whether a switch is restarting the chat (until the new process confirms) or has held
// messages to type now that it's over.
func (sw *switcher) typing(name string) bool {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	p := sw.pending[name]
	return p != nil && (p.Status == "switching" || p.flushing || (!p.active() && len(p.Held) > 0))
}

// switchPlan is how a switch will happen: typed (ultracode only) or by restarting the chat.
type switchPlan struct {
	restart  bool
	noop     bool // nothing changes
	cur      *SessionModel
	curUltra bool
	dir, tid string
	argv     []string // the new command
	restore  []string // the chat's own command, resumed on its transcript, for when the new one fails
	model    string   // what the saved choice gets
	effort   string
}

// switcher runs per-chat model, effort and ultracode switches. Its functions are fields so tests
// can fake tmux, Claude Code and the clock.
type switcher struct {
	mu       sync.Mutex
	tickMu   sync.Mutex // one tick at a time
	pending  map[string]*pendingSwitch
	ultra    map[string]bool // ultracode as tether last set or saw it typed, by transcript id
	lastUlt  map[string]bool // ultracode last shown for each chat, for when its transcript can't be read
	savedUlt map[string]bool // ultracode read from saved choices, by transcript id, for savedVer
	savedVer int64
	ended    map[string]endMark // how each chat's last switch ended, for a page that missed it

	now      func() time.Time
	kill     func(string) error
	start    func(name, dir string, argv []string) error
	typeText func(name, text string) error
	state    func(name string) (st, background string, waiting bool) // st "" when the chat is gone
	send     func(name, text string) error                           // a held message, past the same guards as a message sent from the page (readyForText)
	model    func(name string) *SessionModel
	argv     func(name string) ([]string, error)
	info     func(name string) (dir, transcriptID string, ok bool) // id as soon as Claude Code starts; ok once it has a transcript
	pane     func(name string) string
	draft    func(name string) bool // text left in Claude's message box
	alive    func(name string) bool
	forget   func(name string)           // drop the model last reported, so only the restarted process can confirm
	queued   func(name string) int       // messages waiting in Claude Code's own input queue
	hook     func(name string) HookState // what Claude Code's hooks last reported
}

// endMark is how a chat's last switch ended (done, failed, cancelled, or lost in a tether restart).
type endMark struct {
	tid, status string
}

func newSwitcher(s *server) *switcher {
	typeIn := func(name, text string) error { return sendText(name, text, false) }
	sendIn := func(name, text string) error {
		if err := readyForText(name); err != nil {
			return err
		}
		return sendText(name, text, false)
	}
	return &switcher{
		pending: map[string]*pendingSwitch{},
		ultra:   map[string]bool{},
		now:     time.Now,
		kill:    func(name string) error { defer s.forgetLive(); return killSession(name) },
		start: func(name, dir string, argv []string) error {
			defer s.forgetLive()
			return newSessionNamed(name, dir, argv)
		},
		typeText: typeIn,
		send:     sendIn,
		state:    s.switchState,
		model:    sessionModel,
		argv:     sessionArgv,
		info:     s.switchInfo,
		pane:     paneText,
		draft:    hasDraft,
		alive:    sessionExists,
		forget:   func(name string) { os.Remove(filepath.Join(modelDir(), name+".json")) },
		queued:   s.switchQueued,
		hook:     func(name string) HookState { return readStates()[name] },
	}
}

// switchState is a live chat's state for the switcher: idle (background work or not), working,
// waiting, or "" once the chat is gone.
func (s *server) switchState(name string) (string, string, bool) {
	live, _, err := s.live()
	if err != nil {
		return "unknown", "", false
	}
	for _, l := range live {
		if l.Name == name {
			st := l.State
			if st == "background" {
				st = "idle"
			}
			return st, l.Background, st == "waiting"
		}
	}
	return "", "", false
}

// switchInfo is where a live chat runs and the transcript it's on; ok only once it has one.
func (s *server) switchInfo(name string) (string, string, bool) {
	live, _, err := s.live()
	if err != nil {
		return "", "", false
	}
	for _, l := range live {
		if l.Name != name {
			continue
		}
		path, ok := sessionTranscript(name)
		if !ok || l.SessionID == "" {
			return l.Cwd, l.SessionID, false
		}
		dir := l.Cwd
		if t, ok := transcripts.byPath(path); ok && t.Cwd != "" {
			dir = t.Cwd // the folder the transcript belongs to: --resume only finds it from there
		}
		return dir, l.SessionID, true
	}
	return "", "", false
}

// switchQueued counts the messages waiting in Claude Code's own input queue (typed while it
// worked, taken in when its turn ends): a restart then would lose them. Only operations since the
// process started and, once Claude is idle, since its turn ended count: whatever was queued before
// then was taken in (background task notifications are enqueued without a matching dequeue). Any
// queue operation moments ago still holds the switch, until the hooks have had time to report the
// turn it starts.
func (s *server) switchQueued(name string) int {
	live, _, err := s.live()
	if err != nil {
		return 0
	}
	for _, l := range live {
		if l.Name != name {
			continue
		}
		st, ok := readStates()[name]
		if !ok || st.Transcript == "" {
			return 0
		}
		if _, ok := transcripts.byPath(st.Transcript); !ok {
			return 0
		}
		// Claude Code runs the Stop hook before it takes in what was queued during the turn (a
		// fraction of a second later), so the turn end only clears the queue once queueSettle has
		// passed since it
		since := l.Created
		if st.State == "idle" && st.when().After(since) && time.Since(st.when()) >= queueSettle {
			since = st.when()
		}
		n, last := queueDepth(st.Transcript, since)
		if n == 0 && time.Since(last) < queueSettle {
			n = 1
		}
		return n
	}
	return 0
}

// queueSettle is how long after the last queue operation a switch still waits.
const queueSettle = 3 * time.Second

// queueTail is how much of a transcript's end queueDepth reads.
const queueTail = 1 << 20

// queueDepth replays the queue operations Claude Code writes to a transcript since a time: enqueue
// adds a message (not a background task notification), dequeue and remove take one, popAll (the
// queue pulled back into the input box) empties it. It returns the messages left and the time of
// the last queue operation, counted or not.
func queueDepth(path string, since time.Time) (int, time.Time) {
	var last time.Time
	f, err := os.Open(path)
	if err != nil {
		return 0, last
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.Size() > queueTail {
		f.Seek(info.Size()-queueTail, 0)
	}
	data, _ := io.ReadAll(io.LimitReader(f, queueTail))
	n := 0
	for _, line := range bytes.Split(data, []byte("\n")) {
		if !bytes.Contains(line, []byte(`"queue-operation"`)) {
			continue
		}
		var q struct {
			Type    string `json:"type"`
			Op      string `json:"operation"`
			TS      string `json:"timestamp"`
			Content string `json:"content"`
		}
		if json.Unmarshal(line, &q) != nil || q.Type != "queue-operation" {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, q.TS)
		if err != nil {
			continue
		}
		if t.After(last) {
			last = t
		}
		if t.Before(since) {
			continue
		}
		switch q.Op {
		case "enqueue":
			if !strings.HasPrefix(strings.TrimSpace(q.Content), "<task-notification>") {
				n++
			}
		case "dequeue", "remove":
			n = max(0, n-1)
		case "popAll":
			n = 0
		}
	}
	return n, last
}

func paneText(name string) string {
	out, _ := tmux("capture-pane", "-p", "-t", "="+name+":")
	return out
}

// aliasFamily is the model id prefix each model button's alias resolves to.
var aliasFamily = map[string]string{"fable": "claude-fable-", "opus": "claude-opus-", "sonnet": "claude-sonnet-", "haiku": "claude-haiku-"}

// aliasLevels stands for the model an alias runs today, to look up its effort levels.
var aliasLevels = map[string]string{"fable": "claude-fable", "opus": "claude-opus-5", "opusplan": "claude-opus-5", "sonnet": "claude-sonnet-5", "haiku": "claude-haiku-5-5"}

// resolveModel turns a requested model into the id needsRestart compares: the current id when the
// request is empty or an alias of the current family, else the request itself (a different family
// is a change even before Claude Code says which version it picked).
func resolveModel(cur *SessionModel, m string) string {
	if m == "" || (cur != nil && aliasFamily[m] != "" && strings.HasPrefix(cur.ID, aliasFamily[m])) {
		if cur == nil {
			return ""
		}
		return cur.ID
	}
	return m
}

// levelsFor lists the effort levels of a model id or alias.
func levelsFor(target string) []string {
	if r, ok := aliasLevels[strings.TrimSuffix(target, "[1m]")]; ok {
		target = r
	}
	return effortLevels(target)
}

// datedRe is the snapshot date after a model id: claude-opus-4-5 runs as claude-opus-4-5-20251101.
var datedRe = regexp.MustCompile(`^-[0-9]{8}$`)

// modelConfirmed says whether the status line reports the requested model and effort. An alias
// matches its family, a full id matches exactly or with a snapshot date after it, any other alias (opusplan, default) any model.
// Ultracode reports as xhigh; models without effort levels skip the effort check.
func modelConfirmed(m *SessionModel, req SwitchReq) bool {
	if m == nil {
		return false
	}
	want := strings.TrimSuffix(req.Model, "[1m]")
	id := strings.TrimSuffix(m.ID, "[1m]")
	switch {
	case aliasFamily[want] != "":
		if !strings.HasPrefix(id, aliasFamily[want]) {
			return false
		}
	case strings.HasPrefix(want, "claude-"):
		if !strings.EqualFold(id, want) && !(len(id) == len(want)+9 && strings.EqualFold(id[:len(want)], want) && datedRe.MatchString(id[len(want):])) {
			return false
		}
	}
	if len(effortLevels(m.ID)) == 0 {
		return true
	}
	if req.Ultracode {
		return m.Effort == "xhigh"
	}
	return req.Effort == "" || m.Effort == req.Effort
}

// footerModes is how Claude Code's footer names each permission mode, and the --permission-mode for it.
var footerModes = []struct{ text, mode string }{
	{"⏸ plan mode on", "plan"},
	{"⏸ manual mode on", "manual"},
	{"⏵⏵ accept edits on", "acceptEdits"},
	{"⏵⏵ auto mode on", "auto"},
	{"⏵⏵ bypass permissions on", bypassMode},
}

const bypassMode = "bypassPermissions"

// footerPermissionMode returns the permission mode Claude Code's footer shows, or "" when it shows none.
// The footer is under the input box's bottom rule, after your own status line if there is one, so text
// Claude printed above the box can't pass for it.
func footerPermissionMode(screen string) string {
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	rule := -1
	for i := len(lines) - 1; i >= max(0, len(lines)-15); i-- {
		if promptRuleRe.MatchString(lines[i]) {
			rule = i
			break
		}
	}
	if rule < 0 {
		return ""
	}
	for _, l := range lines[rule+1:] {
		for _, f := range footerModes {
			if strings.HasPrefix(strings.TrimSpace(l), f.text) {
				return f.mode
			}
		}
	}
	return ""
}

// flagValue returns the value of --flag v or --flag=v before any "--"; base must have passed switchArgv.
func flagValue(argv []string, flag string) string {
	for i, a := range argv {
		if a == "--" {
			break
		}
		if a == flag && i+1 < len(argv) {
			return argv[i+1]
		}
		if v, ok := strings.CutPrefix(a, flag+"="); ok {
			return v
		}
	}
	return ""
}

func hasFlag(argv []string, flag string) bool {
	for _, a := range argv {
		if a == "--" {
			break
		}
		if a == flag || strings.HasPrefix(a, flag+"=") {
			return true
		}
	}
	return false
}

// choiceFromArgv is the choice a command line carries, for when a chat goes back to its own command.
func choiceFromArgv(argv []string) ChatChoice {
	c := ChatChoice{Model: flagValue(argv, "--model")}
	if e := flagValue(argv, "--effort"); e == "ultracode" {
		c.Ultracode = true
	} else if effortOK(e) {
		c.Effort = e
	}
	if !modelArgRe.MatchString(c.Model) {
		c.Model = ""
	}
	return c
}

// modelLabel is what a chat runs, for "Still on …": "Opus 5.5 · high · ultracode".
func modelLabel(m *SessionModel, ultra bool) string {
	if m == nil {
		return "its previous model"
	}
	parts := []string{cmp.Or(m.Name, m.ID)}
	if m.Effort != "" {
		parts = append(parts, m.Effort)
	}
	if ultra {
		parts = append(parts, "ultracode")
	}
	return strings.Join(parts, " · ")
}

// reqLabel is what was asked for: "fable · high".
func reqLabel(r SwitchReq) string {
	parts := []string{cmp.Or(r.Model, "the same model")}
	if r.Effort != "" {
		parts = append(parts, r.Effort)
	}
	if r.Ultracode {
		parts = append(parts, "ultracode")
	}
	return strings.Join(parts, " · ")
}

// ultracode is the chat's ultracode state: as tether last set or saw it, else its saved choice.
// It's kept by transcript id, so a new chat that reuses a session name starts clean.
// While the transcript can't be read (the live list failed, or Claude Code is still starting) it
// keeps the value last seen for the chat.
func (sw *switcher) ultracode(name string) bool {
	_, tid, _ := sw.info(name)
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if tid == "" {
		return sw.lastUlt[name]
	}
	on, ok := sw.ultra[tid]
	if !ok {
		on = sw.savedUltLocked(tid)
	}
	sw.rememberUltLocked(name, on)
	return on
}

// savedUltLocked is ultracode from a transcript's saved choice, read once and kept in memory until
// any choice is saved again (the chat poll asks every few seconds).
func (sw *switcher) savedUltLocked(tid string) bool {
	if v := choiceVersion.Load(); sw.savedUlt == nil || sw.savedVer != v {
		sw.savedUlt, sw.savedVer = map[string]bool{}, v
	}
	on, ok := sw.savedUlt[tid]
	if !ok {
		c, _ := loadChoice(tid)
		on = c.Ultracode
		sw.savedUlt[tid] = on
	}
	return on
}

func (sw *switcher) rememberUltLocked(name string, on bool) {
	if sw.lastUlt == nil {
		sw.lastUlt = map[string]bool{}
	}
	sw.lastUlt[name] = on
}

// setUltra records ultracode on or off for a chat's transcript, in memory and in its saved choice.
func (sw *switcher) setUltra(name, tid string, on bool) {
	if tid == "" {
		_, tid, _ = sw.info(name)
	}
	if tid == "" {
		return
	}
	sw.mu.Lock()
	sw.ultra[tid] = on
	sw.rememberUltLocked(name, on)
	sw.mu.Unlock()
	c, _ := loadChoice(tid)
	c.Ultracode = on
	if err := saveChoice(tid, c); err != nil {
		log.Printf("switch %s: saving ultracode: %v", name, err)
	}
}

var ultraTypedRe = regexp.MustCompile(`^/effort ultracode( on| off)?$`)

// noteSent tracks an "/effort ultracode [on|off]" typed into a chat, so its chip stays right. Claude
// Code leaves ultracode off on a model without xhigh effort, so "on" counts only when the model
// the status line reports takes xhigh (or isn't reported yet).
func (sw *switcher) noteSent(name, text string) {
	text = strings.TrimSpace(text)
	if !ultraTypedRe.MatchString(text) {
		return
	}
	on := !strings.HasSuffix(text, " off")
	if m := sw.model(name); on && m != nil && !slices.Contains(effortLevels(m.ID), "xhigh") {
		return
	}
	sw.setUltra(name, "", on)
}

const (
	skipFlag  = "--dangerously-skip-permissions"
	allowSkip = "--allow-dangerously-skip-permissions"
)

// keepMode makes a validated argv start in the permission mode the chat is in now, so a restart never
// asks less than it did: Claude Code would go back to the mode it was launched in. skipFlag wins over
// --permission-mode, so it becomes allowSkip, which only leaves that mode there to go back to.
func keepMode(base []string, mode string) ([]string, error) {
	skips := hasFlag(base, skipFlag) || flagValue(base, "--permission-mode") == bypassMode
	switch {
	case mode == "" && skips:
		return nil, errors.New(refuseMode)
	case mode == "" || mode == bypassMode && !hasFlag(base, allowSkip): // as launched, never looser
		return base, nil
	}
	out := []string{base[0], "--permission-mode", mode}
	if skips && !hasFlag(base, allowSkip) {
		out = append(out, allowSkip)
	}
	for i := 1; i < len(base); i++ {
		a := base[i]
		if a == "--" {
			out = append(out, base[i:]...)
			break
		}
		if a == "--permission-mode" { // a flag here, not a value: base passed switchArgv
			i++
			continue
		}
		if a == skipFlag || strings.HasPrefix(a, "--permission-mode=") {
			continue
		}
		out = append(out, a)
	}
	return out, nil
}

// plan works out how a switch would happen, refusing one that can't be done safely.
func (sw *switcher) plan(name string, req SwitchReq) (switchPlan, error) {
	p := switchPlan{cur: sw.model(name), curUltra: sw.ultracode(name)}
	resolved := req
	resolved.Model = resolveModel(p.cur, req.Model)
	p.noop = switchNoop(p.cur, p.curUltra, resolved)
	if p.restart = switchRestarts(p.cur, p.curUltra, resolved); !p.restart {
		return p, nil
	}
	dir, tid, ok := sw.info(name)
	if !ok || !transcriptIDRe.MatchString(tid) {
		return p, errors.New(refuseNoChat)
	}
	base, err := sw.argv(name)
	if err != nil || len(base) == 0 {
		return p, errors.New(refuseArgv)
	}
	if _, err := switchArgv(base, tid, "", ""); err != nil { // the chat's own command must read cleanly first
		return p, errors.New(refuseArgv)
	}
	if sw.draft != nil && sw.draft(name) {
		return p, errors.New(refuseDraft)
	}
	if base, err = keepMode(base, footerPermissionMode(sw.pane(name))); err != nil {
		return p, err
	}
	p.model, p.effort = req.Model, req.Effort
	if req.Model == "" || (p.cur != nil && resolved.Model == p.cur.ID) { // keep the model it runs
		p.model = keptModel(base, p.cur)
		if p.effort == "" { // and its effort
			if e := flagValue(base, "--effort"); e != "" && effortOK(e) {
				p.effort = e
			} else if p.cur != nil && effortOK(p.cur.Effort) {
				p.effort = p.cur.Effort
			}
		}
	}
	effortArg := p.effort
	if req.Ultracode {
		effortArg = "ultracode"
	}
	if p.argv, err = switchArgv(base, tid, p.model, effortArg); err != nil {
		return p, errors.New(refuseArgv)
	}
	if p.restore, err = switchArgv(base, tid, flagValue(base, "--model"), flagValue(base, "--effort")); err != nil {
		p.restore, err = switchArgv(base, tid, "", "")
	}
	if err != nil || len(p.restore) == 0 { // never restart without a way back
		return p, errors.New(refuseArgv)
	}
	p.dir, p.tid = dir, tid
	return p, nil
}

// keptModel is the --model for a restart that keeps the chat's model: the exact version it runs,
// so an effort change on claude-opus-4-7 doesn't move it to whatever "opus" means today. A 1M
// context the command asked for ("opus[1m]") stays. With the model not reported (or not a plain
// id) it's the command's own --model, if any.
func keptModel(base []string, cur *SessionModel) string {
	own := flagValue(base, "--model")
	if cur == nil || !modelArgRe.MatchString(cur.ID) {
		return own
	}
	id := cur.ID
	if strings.HasSuffix(own, "[1m]") && !strings.HasSuffix(id, "[1m]") && modelArgRe.MatchString(id+"[1m]") {
		id += "[1m]"
	}
	return id
}

// switchRestarts says whether a request (with its model resolved) restarts Claude Code. A request
// that changes nothing doesn't: at most it makes the current choice the default.
func switchRestarts(cur *SessionModel, curUltra bool, req SwitchReq) bool {
	return !switchNoop(cur, curUltra, req) && needsRestart(cur, curUltra, req)
}

func switchNoop(cur *SessionModel, curUltra bool, req SwitchReq) bool {
	return !modelChanged(cur, req.Model) && !effortChanged(cur, req.Effort) && req.Ultracode == curUltra
}

var errSwitchPending = errors.New(switchPending)

// request queues a switch for a chat; it fires on the next tick that finds Claude idle. One that
// changes nothing (and makes nothing the default) is done at once. It returns the new status.
func (sw *switcher) request(name string, req SwitchReq) (string, error) {
	pl, err := sw.plan(name, req)
	if err != nil {
		return "", err
	}
	_, tid, _ := sw.info(name)
	sw.mu.Lock()
	defer sw.mu.Unlock()
	var unsent []string
	if p := sw.pending[name]; p != nil && sw.staleLocked(p, tid) {
		sw.dropLocked(name, p, "the chat changed") // an earlier chat's: its messages go to the home screen
	} else if p != nil {
		if p.active() || p.flushing || len(p.Held) > 0 {
			return "", errSwitchPending
		}
		unsent = p.Unsent
	}
	p := &pendingSwitch{Req: req, Since: sw.now(), Status: "pending", Unsent: unsent, tid: tid}
	if pl.noop && !req.MakeDefault {
		p.Status, p.ended, p.flushAt = "done", p.Since, p.Since
	}
	sw.pending[name] = p
	sw.persist(name, p)
	return p.Status, nil
}

// cancel drops a pending switch; its held messages go out on the next tick.
func (sw *switcher) cancel(name string) error {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	p := sw.pending[name]
	switch {
	case p == nil || !p.active():
		return nil
	case p.Status == "switching":
		return errors.New("The switch has already started.")
	}
	p.Status, p.ended, p.flushAt = "cancelled", sw.now(), sw.now()
	sw.markEndLocked(name, p.tid, "cancelled")
	sw.persist(name, p)
	return nil
}

// dismiss discards the messages that couldn't be sent, and forgets a finished switch.
func (sw *switcher) dismiss(name string) error {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	p := sw.pending[name]
	if p == nil {
		return nil
	}
	p.Unsent = nil
	if !p.active() && !p.flushing && len(p.Held) == 0 {
		sw.removeLocked(name)
		return nil
	}
	sw.persist(name, p)
	return nil
}

// dropLocked forgets a record whose chat is gone or changed. Messages it still had (held for the
// switch, or ones that couldn't be sent) move to the home screen's unsent list.
func (sw *switcher) dropLocked(name string, p *pendingSwitch, why string) {
	if texts := append(slices.Clone(p.Unsent), p.Held...); len(texts) > 0 {
		log.Printf("switch %s: %s; %d message(s) kept as unsent", name, why, len(texts))
		msg := fmt.Sprintf("Couldn't send them: %s.", why)
		if p.Status == "failed" && p.Err != "" {
			msg = p.Err
		}
		saveUnsent(name, msg, texts, sw.now())
	}
	sw.removeLocked(name)
}

// drop forgets a chat's switch, pending or under way, with its held messages: the chat is being
// ended. It waits out a tick in progress, so no restart, and no restore after the chat exits, can
// follow it.
func (sw *switcher) drop(name string) {
	sw.tickMu.Lock()
	defer sw.tickMu.Unlock()
	sw.mu.Lock()
	defer sw.mu.Unlock()
	sw.removeLocked(name)
	delete(sw.ended, name)
}

func (sw *switcher) removeLocked(name string) {
	delete(sw.pending, name)
	os.Remove(filepath.Join(heldDir(), name+".json"))
}

// forceNow lets a pending switch fire with background work still running.
func (sw *switcher) forceNow(name string) error {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	p := sw.pending[name]
	if p == nil || p.Status != "pending" {
		return errors.New("No switch is pending for this chat.")
	}
	p.force = true
	return nil
}

// hold keeps a message sent during a switch, to type it once the switch ends; false means send it
// now. A chat waiting on Claude's question gets the reply at once: the switch waits for it.
func (sw *switcher) hold(name, text string) bool {
	_, tid, _ := sw.info(name)
	_, _, waiting := sw.state(name)
	sw.mu.Lock()
	defer sw.mu.Unlock()
	p := sw.pending[name]
	if p == nil || sw.staleLocked(p, tid) || !(p.active() || p.flushing || len(p.Held) > 0) {
		return false
	}
	if p.Status == "pending" && waiting {
		return false
	}
	p.Held = append(p.Held, text)
	sw.persist(name, p)
	return true
}

// staleLocked says whether a finished record belongs to an earlier chat that had this name. An
// unknown transcript ("": the live list failed, or Claude Code is starting) is not a change.
func (sw *switcher) staleLocked(p *pendingSwitch, tid string) bool {
	return !p.active() && tid != "" && p.tid != tid
}

// heldFile is a chat's switch and the messages held for it, kept on disk so a tether restart
// doesn't lose them.
type heldFile struct {
	TID    string    `json:"tid"`
	Req    SwitchReq `json:"req"`
	Status string    `json:"status"`
	Held   []string  `json:"held"`
	Unsent []string  `json:"unsent"`
}

// persist saves a record's state; one with nothing left to keep is removed. It runs with sw.mu
// held, file I/O and all, on purpose: the snapshots then reach the disk in the order they were
// taken, so an older one can never overwrite a newer one. The files are tiny.
func (sw *switcher) persist(name string, p *pendingSwitch) {
	path := filepath.Join(heldDir(), name+".json")
	if !p.active() && len(p.Held) == 0 && len(p.Unsent) == 0 {
		os.Remove(path)
		return
	}
	data, _ := json.Marshal(heldFile{p.tid, p.Req, p.Status, p.Held, p.Unsent})
	if err := writeAtomic(path, data); err != nil {
		log.Printf("switch %s: saving held messages: %v", name, err)
	}
}

// unsentDir holds messages held for a switch whose chat ended (or whose name went to a new chat)
// before they could be typed: one file each, listed on the home screen until dismissed.
func unsentDir() string { return filepath.Join(stateDir(), "unsent") }

// unsentRecord is one chat's messages that a switch couldn't send.
type unsentRecord struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Error string   `json:"error"`
	Texts []string `json:"texts"`
	At    int64    `json:"at"` // unix ms
}

var unsentIDRe = regexp.MustCompile(`^[0-9a-f]{16}$`)

// maxUnsent caps the list; the oldest go first.
const maxUnsent = 20

func saveUnsent(name, why string, texts []string, at time.Time) {
	var b [8]byte
	rand.Read(b[:])
	r := unsentRecord{ID: hex.EncodeToString(b[:]), Name: name, Error: why, Texts: texts, At: at.UnixMilli()}
	data, _ := json.Marshal(r)
	if err := writeAtomic(filepath.Join(unsentDir(), r.ID+".json"), data); err != nil {
		log.Printf("switch %s: saving unsent messages: %v", name, err)
		return
	}
	if all := listUnsent(); len(all) > maxUnsent {
		for _, old := range all[:len(all)-maxUnsent] {
			os.Remove(filepath.Join(unsentDir(), old.ID+".json"))
		}
	}
}

// listUnsent returns the saved unsent messages, oldest first.
func listUnsent() []unsentRecord {
	out := []unsentRecord{}
	entries, _ := os.ReadDir(unsentDir())
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !unsentIDRe.MatchString(id) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(unsentDir(), e.Name()))
		var r unsentRecord
		if err != nil || json.Unmarshal(data, &r) != nil || r.ID != id || len(r.Texts) == 0 {
			continue
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b unsentRecord) int { return cmp.Or(cmp.Compare(a.At, b.At), strings.Compare(a.ID, b.ID)) })
	return out
}

func dismissUnsent(id string) error {
	if !unsentIDRe.MatchString(id) {
		return errors.New("unknown unsent messages")
	}
	if err := os.Remove(filepath.Join(unsentDir(), id+".json")); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// handleUnsentDismiss forgets unsent messages listed on the home screen.
func (s *server) handleUnsentDismiss(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := dismissUnsent(req.ID); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// recover runs once when tether starts. A switch saved by the previous run is dropped (the page
// says so). Its held messages go to the chat if it's still the same one; if tether can't tell
// yet, they stay as unsent; if the chat is gone or is a new one, they're dropped with it, logged.
func (sw *switcher) recover() {
	entries, _ := os.ReadDir(heldDir())
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !validName(name) {
			continue
		}
		path := filepath.Join(heldDir(), e.Name())
		data, err := os.ReadFile(path)
		os.Remove(path)
		var hf heldFile
		if err != nil || json.Unmarshal(data, &hf) != nil {
			continue
		}
		_, tid, _ := sw.info(name)
		if !sw.alive(name) || (tid != "" && tid != hf.TID) {
			if texts := append(slices.Clone(hf.Unsent), hf.Held...); len(texts) > 0 {
				log.Printf("switch %s: dropped a switch left by the last run: the chat is gone or is a new one; %d message(s) kept as unsent", name, len(texts))
				saveUnsent(name, "Couldn't send them: tether restarted, and the chat ended or changed meanwhile.", texts, sw.now())
			}
			continue
		}
		sw.mu.Lock()
		if hf.Status == "pending" || hf.Status == "switching" {
			sw.markEndLocked(name, hf.TID, "lost")
		}
		sw.mu.Unlock()
		if len(hf.Held)+len(hf.Unsent) == 0 {
			continue
		}
		now := sw.now()
		p := &pendingSwitch{Req: hf.Req, Since: now, Status: "lost", tid: hf.TID, ended: now, flushAt: now, Held: hf.Held, Unsent: hf.Unsent}
		if tid == "" { // can't tell it's the same chat: don't type into it
			p.Held, p.Unsent = nil, append(append([]string{}, hf.Unsent...), hf.Held...)
		}
		log.Printf("switch %s: dropped a switch left by the last run; %d held message(s) to send, %d unsent", name, len(p.Held), len(p.Unsent))
		sw.mu.Lock()
		sw.pending[name] = p
		sw.persist(name, p)
		sw.mu.Unlock()
	}
}

// switchView is a switch as the chat poll shows it.
type switchView struct {
	Req    SwitchReq
	Status string
	Err    string
	Unsent []string
}

// view returns a chat's switch, if any. A cancelled one, one lost in a tether restart, or one that
// finished more than keepFinished ago only shows its unsent messages.
func (sw *switcher) view(name string) (switchView, bool) {
	_, tid, _ := sw.info(name)
	sw.mu.Lock()
	defer sw.mu.Unlock()
	p := sw.pending[name]
	if p == nil || sw.staleLocked(p, tid) {
		return switchView{}, false
	}
	v := switchView{p.Req, p.Status, p.Err, slices.Clone(p.Unsent)}
	if p.Status == "cancelled" || p.Status == "lost" || (!p.active() && sw.now().Sub(p.ended) > keepFinished) {
		if len(v.Unsent) == 0 {
			return switchView{}, false
		}
		v = switchView{Unsent: v.Unsent}
	}
	return v, true
}

// mark changes whenever what view shows of a chat's switch does, for the events socket.
func (sw *switcher) mark(name string) string {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	p := sw.pending[name]
	if p == nil {
		return ""
	}
	return fmt.Sprint(p.Status, p.Err, len(p.Unsent))
}

// run ticks every second until ctx ends.
func (sw *switcher) run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sw.tick()
		}
	}
}

// tick moves every switch along: fires pending ones whose chat is idle, confirms restarted ones,
// types held messages and forgets finished ones.
//
// Each chat's step holds its terminal (screenLocks, see withScreen in screens.go), so what the
// switcher types or restarts never mixes with a screen tether drives there, like the error card's
// model picker. Lock order: tickMu, then the chat's screen lock, then mu.
func (sw *switcher) tick() {
	sw.tickMu.Lock()
	defer sw.tickMu.Unlock()
	sw.mu.Lock()
	names := make([]string, 0, len(sw.pending))
	for n := range sw.pending {
		names = append(names, n)
	}
	sw.mu.Unlock()
	slices.Sort(names)
	for _, n := range names {
		// a screen tether is driving in chat n (withScreen: the error card's model picker, /tasks)
		// makes this wait until it's closed, bounded by that screen's own timeouts, about a minute at
		// most; meanwhile a kill (drop takes tickMu) and the chats after n wait too
		unlock := lockScreen(n)
		sw.step(n)
		unlock()
	}
}

// lockScreen takes a chat's terminal, as withScreen does, and returns what gives it back.
func lockScreen(name string) func() {
	m, _ := screenLocks.LoadOrStore(name, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// errSwitchUnderWay refuses the screens tether drives in a chat (the error card's model picker,
// stopping a background command) while a switch has it, or still has messages to type there.
var errSwitchUnderWay = errors.New("a model switch is under way: try again once it's done")

// switchBusy says whether a chat has a model switch under way, pending included: the error card's
// model picker waits for it, since the switch restarts on a model of its own.
func (s *server) switchBusy(name string) bool { return s.sw != nil && s.sw.busy(name) }

// switchTyping says whether a model switch is in the chat's terminal right now: restarting it and
// waiting for the new process, or typing the messages it held. Only then do other screens wait. A
// switch that is only pending may itself be waiting for background work, which /tasks stops.
func (s *server) switchTyping(name string) bool { return s.sw != nil && s.sw.typing(name) }

// yield gives way to a model picked from the error card (screens.go) while a switch of ours was
// only pending: ours planned to keep the model the chat had then, so firing it would undo the
// pick. It ends as failed, saying so, and its held messages go out as after any switch. It runs
// with the chat's screen lock held, so the switch can't be firing meanwhile.
func (sw *switcher) yield(name string) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	p := sw.pending[name]
	if p == nil || p.Status != "pending" {
		return
	}
	now := sw.now()
	p.Status, p.Err, p.ended, p.flushAt = "failed", "Not switched: this session's model was changed from the error card meanwhile.", now, now
	sw.markEndLocked(name, p.tid, "failed")
	sw.persist(name, p)
}

func (sw *switcher) step(name string) {
	sw.mu.Lock()
	p := sw.pending[name]
	status := ""
	if p != nil {
		status = p.Status
	}
	sw.mu.Unlock()
	switch status {
	case "":
		return
	case "pending":
		st, bg, waiting := sw.state(name)
		if st == "" {
			sw.finish(name, p, "failed", "Couldn't switch: the chat ended.", 0)
			break
		}
		if _, tid, _ := sw.info(name); tid != "" && p.tid != "" && tid != p.tid {
			// the name went to a new chat: nothing fires; what was held for the switch shows there as
			// unsent, since it was typed in this chat view
			sw.mu.Lock()
			p.Unsent, p.Held, p.tid = append(p.Unsent, p.Held...), nil, tid
			sw.mu.Unlock()
			sw.finish(name, p, "failed", "Couldn't switch: the chat changed before the switch could run.", 0)
			break
		}
		queued := sw.queuedNow(name, st) // Claude takes these in as soon as its turn ends
		sw.mu.Lock()
		ready := p.Status == "pending" && st == "idle" && !waiting && ((queued == 0 && bg == "") || p.force)
		if ready {
			p.Status = "switching"
		}
		sw.mu.Unlock()
		if ready {
			sw.fire(name, p)
		}
	case "switching":
		sw.confirm(name, p)
	default: // finished: forget it once its chat is gone or the name went to a new chat; a failed
		// read ("unknown", or no transcript id) keeps it
		st, _, _ := sw.state(name)
		_, tid, _ := sw.info(name)
		sw.mu.Lock()
		if sw.pending[name] == p {
			if st == "" {
				sw.dropLocked(name, p, "the chat ended")
			} else if sw.staleLocked(p, tid) {
				sw.dropLocked(name, p, "the chat changed")
			}
		}
		sw.mu.Unlock()
	}
	sw.settle(name, p)
}

// finish ends a switch; held messages wait settle longer.
func (sw *switcher) finish(name string, p *pendingSwitch, status, msg string, settle time.Duration) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	now := sw.now()
	p.Status, p.Err, p.ended, p.flushAt = status, msg, now, now.Add(settle)
	if sw.pending[name] == p {
		sw.markEndLocked(name, p.tid, status)
		sw.persist(name, p)
	}
}

func (sw *switcher) markEndLocked(name, tid, status string) {
	if sw.ended == nil {
		sw.ended = map[string]endMark{}
	}
	sw.ended[name] = endMark{tid, status}
}

// lastEnded is how the chat's last switch ended, if tether remembers: done, failed, cancelled, or
// lost (dropped by a tether restart). A page that asked for a switch and missed its end uses it.
func (sw *switcher) lastEnded(name string) string {
	_, tid, _ := sw.info(name)
	sw.mu.Lock()
	defer sw.mu.Unlock()
	e, ok := sw.ended[name]
	if !ok || (tid != "" && e.tid != "" && e.tid != tid) {
		return ""
	}
	return e.status
}

// settle types the held messages of a finished switch, and forgets it once they're out and it's
// old. A message that can't be sent stays, with the ones after it, as unsent.
func (sw *switcher) settle(name string, p *pendingSwitch) {
	sw.mu.Lock()
	if p.active() || p.flushing || sw.pending[name] != p {
		sw.mu.Unlock()
		return
	}
	now := sw.now()
	flush := len(p.Held) > 0 && !now.Before(p.flushAt)
	if flush {
		p.flushing = true
	} else if len(p.Held) == 0 && len(p.Unsent) == 0 && (p.Status == "cancelled" || p.Status == "lost" || now.Sub(p.ended) > keepFinished) {
		sw.removeLocked(name)
	}
	sw.mu.Unlock()
	if !flush {
		return
	}
	for {
		sw.mu.Lock()
		if len(p.Held) == 0 {
			p.flushing = false
			if sw.pending[name] == p {
				if p.Status == "cancelled" || p.Status == "lost" {
					if len(p.Unsent) == 0 {
						sw.removeLocked(name)
					}
				} else {
					sw.persist(name, p)
				}
			}
			sw.mu.Unlock()
			return
		}
		text := p.Held[0]
		sw.mu.Unlock()
		err := sw.send(name, text)
		sw.mu.Lock()
		if err != nil {
			log.Printf("switch %s: sending %d held message(s): %v", name, len(p.Held), err)
			p.Unsent = append(p.Unsent, p.Held...)
			p.Held, p.flushing = nil, false
			if sw.pending[name] == p {
				sw.persist(name, p)
			}
			sw.mu.Unlock()
			return
		}
		p.Held = p.Held[1:]
		if sw.pending[name] == p {
			sw.persist(name, p)
		}
		sw.mu.Unlock()
		sw.noteSent(name, text)
	}
}

// makeDefault types Claude Code's own commands that save the default: /model, and /effort unless
// ultracode is on. It returns the error line for the chip, or "".
func (sw *switcher) makeDefault(name string, req SwitchReq) string {
	var cmds []string
	if req.Model != "" {
		cmds = append(cmds, "/model "+req.Model)
	}
	if req.Effort != "" && !req.Ultracode {
		cmds = append(cmds, "/effort "+req.Effort)
	}
	for _, c := range cmds {
		if err := sw.typeText(name, c); err != nil {
			return fmt.Sprintf("Switched, but couldn't make it your default: %v.", err)
		}
	}
	return ""
}

// fire makes the switch: types the ultracode toggle, or restarts the chat on its transcript.
func (sw *switcher) fire(name string, p *pendingSwitch) {
	pl, err := sw.plan(name, p.Req)
	if err != nil {
		sw.finish(name, p, "failed", err.Error(), 0)
		return
	}
	if !pl.restart {
		if p.Req.Ultracode != pl.curUltra {
			text := "/effort ultracode off"
			if p.Req.Ultracode {
				text = "/effort ultracode on"
			}
			if err := sw.typeText(name, text); err != nil {
				sw.finish(name, p, "failed", fmt.Sprintf("Couldn't switch: %v. Still on %s.", err, modelLabel(pl.cur, pl.curUltra)), 0)
				return
			}
			sw.setUltra(name, "", p.Req.Ultracode)
		}
		msg := ""
		if p.Req.MakeDefault {
			msg = sw.makeDefault(name, p.Req)
		}
		sw.finish(name, p, "done", msg, 0)
		return
	}
	still := modelLabel(pl.cur, pl.curUltra)
	killed := sw.now()
	if err := sw.kill(name); err != nil {
		sw.finish(name, p, "failed", fmt.Sprintf("Couldn't switch: %v. Still on %s.", err, still), 0)
		return
	}
	sw.forget(name)
	if err := sw.start(name, pl.dir, pl.argv); err != nil {
		msg := fmt.Sprintf("Couldn't switch: %v. Still on %s.", err, still)
		if rerr := sw.start(name, pl.dir, pl.restore); rerr != nil {
			msg = fmt.Sprintf("Couldn't switch: %v, and the chat couldn't be started again: %v.", err, rerr)
		}
		log.Printf("switch %s: %s", name, msg)
		sw.finish(name, p, "failed", msg, restoreSettle)
		return
	}
	log.Printf("switch %s: restarted on %s", name, reqLabel(p.Req))
	if err := saveChoice(pl.tid, ChatChoice{Model: pl.model, Effort: pl.effort, Ultracode: p.Req.Ultracode}); err != nil {
		log.Printf("switch %s: saving choice: %v", name, err)
	}
	sw.mu.Lock()
	sw.ultra[pl.tid] = p.Req.Ultracode
	sw.rememberUltLocked(name, p.Req.Ultracode)
	p.plan, p.killed, p.fired = pl, killed, sw.now()
	sw.mu.Unlock()
}

// confirm finishes a restarted switch once the status line reports it, or fails it after
// confirmWait; a chat whose new process exited goes back to its own command. Without the status
// line (no model was ever reported for the chat, so `tether limits` isn't set up), the new process
// resuming the transcript is all there is to see: its SessionStart hook with source resume.
func (sw *switcher) confirm(name string, p *pendingSwitch) {
	pl := p.plan
	if !sw.alive(name) {
		still := modelLabel(pl.cur, pl.curUltra)
		msg := fmt.Sprintf("Couldn't switch: Claude Code exited right after restarting. Still on %s.", still)
		if err := sw.start(name, pl.dir, pl.restore); err != nil {
			msg = fmt.Sprintf("Couldn't switch: Claude Code exited right after restarting, and the chat couldn't be started again: %v.", err)
		} else {
			c := choiceFromArgv(pl.restore)
			if err := saveChoice(pl.tid, c); err != nil {
				log.Printf("switch %s: saving choice: %v", name, err)
			}
			sw.mu.Lock()
			sw.ultra[pl.tid] = c.Ultracode
			sw.rememberUltLocked(name, c.Ultracode)
			sw.mu.Unlock()
		}
		log.Printf("switch %s: %s", name, msg)
		sw.finish(name, p, "failed", msg, restoreSettle)
		return
	}
	m := sw.model(name)
	ok := modelConfirmed(m, p.Req)
	if !ok && pl.cur == nil && m == nil && sw.hook != nil {
		// by the millisecond: the old process's own resume hook may be from the same second as the kill
		h := sw.hook(name)
		after := h.At >= p.killed.UnixMilli() || (h.At == 0 && h.Updated > p.killed.Unix())
		ok = h.Event == "SessionStart" && h.Source == "resume" && after
	}
	msg := ""
	if !ok && strings.Contains(p.Req.Model, "haiku") && flagValue(pl.argv, "--permission-mode") == "plan" {
		plan := p.Req
		plan.Model = "sonnet"
		if ok = modelConfirmed(m, plan); ok {
			msg = "Switched to Haiku. Claude Code uses Sonnet in its place while in plan mode."
		}
	}
	if ok {
		if p.Req.MakeDefault {
			msg = cmp.Or(sw.makeDefault(name, p.Req), msg)
		}
		sw.finish(name, p, "done", msg, 0)
		return
	}
	if sw.now().Sub(p.fired) >= confirmWait {
		sw.finish(name, p, "failed", fmt.Sprintf("Couldn't switch: Claude Code didn't confirm. Still on %s?", reqLabel(p.Req)), 0)
	}
}

// modelInfo is the chat poll's model block: what the status line last reported, ultracode, and
// the switch in progress or just ended, with what holds a pending one back.
func (s *server) modelInfo(name string) map[string]any {
	out := map[string]any{"id": "", "name": "", "effort": "", "ultracode": false, "requested": nil, "status": "", "error": ""}
	if s.sw == nil {
		return out
	}
	if m := s.sw.model(name); m != nil {
		out["id"], out["name"], out["effort"] = m.ID, m.Name, m.Effort
	}
	out["ultracode"] = s.sw.ultracode(name)
	out["ended"] = s.sw.lastEnded(name)
	if v, ok := s.sw.view(name); ok {
		if v.Status != "" {
			out["requested"], out["status"], out["error"] = v.Req, v.Status, v.Err
		}
		if n := len(v.Unsent); n > 0 {
			out["unsent"] = v.Unsent
			out["unsentError"] = fmt.Sprintf("Couldn't send %d messages held during the switch.", n)
			if n == 1 {
				out["unsentError"] = "Couldn't send 1 message held during the switch."
			}
		}
		if v.Status == "pending" {
			st, bg, waiting := s.sw.state(name)
			ws := []Warning{}
			for _, w := range switchWarnings(SwitchInput{State: st, Background: bg, Waiting: waiting, Queued: s.sw.queuedNow(name, st)}) {
				if w.Kind == "busy" || w.Kind == "waiting" || w.Kind == "background" || w.Kind == "queued" {
					ws = append(ws, w)
				}
			}
			out["warnings"] = ws
		}
	}
	return out
}

// switchInput gathers what the warnings need for a switch in a live chat.
func (s *server) switchInput(name string, req SwitchReq) SwitchInput {
	in := SwitchInput{Cur: s.sw.model(name), CurUltracode: s.sw.ultracode(name), Req: req, Now: s.sw.now(), Env: os.Getenv}
	in.TargetID = resolveModel(in.Cur, req.Model)
	in.State, in.Background, in.Waiting = s.sw.state(name)
	in.Queued = s.sw.queuedNow(name, in.State)
	if c := sessionContext(name); c != nil {
		in.Tokens = c.Tokens
	}
	if l := planLimits(); l != nil {
		in.LimitPct = l["session"].Pct
	}
	if path, ok := sessionTranscript(name); ok {
		_, in.Cache = sessionUsage(path)
	}
	in.Settings, _ = os.ReadFile(claudeSettingsPath()) // CLAUDE_CONFIG_DIR moves it
	return in
}

// handleSwitch asks for a model, effort or ultracode change in a chat. With dry it only returns the
// warnings, whether Claude Code restarts, and the target model's effort levels.
func (s *server) handleSwitch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		SwitchReq
		Dry bool `json:"dry"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if _, ok := s.liveSessionNamed(req.Name); !ok || s.sw == nil {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	if req.Model != "" && !modelArgRe.MatchString(req.Model) {
		httpError(w, errors.New("invalid model"), http.StatusBadRequest)
		return
	}
	if !effortOK(req.Effort) {
		httpError(w, errors.New("invalid effort"), http.StatusBadRequest)
		return
	}
	in := s.switchInput(req.Name, req.SwitchReq)
	levels := levelsFor(in.TargetID)
	warnings := switchWarnings(in)
	if warnings == nil {
		warnings = []Warning{}
	}
	if req.Ultracode && !slices.Contains(levels, "xhigh") {
		if !req.Dry {
			httpError(w, errors.New(ultraNeedsXhigh), http.StatusBadRequest)
			return
		}
		warnings = append(warnings, Warning{Kind: "unavailable", Text: ultraNeedsXhigh, Blocks: true})
	}
	if path, _ := sessionTranscript(req.Name); s.rewoundTo(req.Name, path) != "" {
		warnings = append(warnings, Warning{Kind: "unavailable", Text: "send a message first: a switch now would bring back what you undid", Blocks: true})
	}
	resolved := req.SwitchReq
	resolved.Model = in.TargetID
	if req.Dry {
		writeJSON(w, map[string]any{"warnings": warnings, "restart": switchRestarts(in.Cur, in.CurUltracode, resolved), "levels": levels})
		return
	}
	for _, wa := range warnings {
		if wa.Blocks {
			httpError(w, errors.New(wa.Text), http.StatusConflict)
			return
		}
	}
	status, err := s.sw.request(req.Name, req.SwitchReq)
	if err != nil {
		httpError(w, err, http.StatusConflict)
		return
	}
	if status == "done" { // nothing to change
		writeJSON(w, map[string]string{"status": status})
		return
	}
	log.Printf("switch %s: requested %s", req.Name, reqLabel(req.SwitchReq))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(map[string]string{"status": status})
}

// handleSwitchCancel drops a chat's pending switch.
func (s *server) handleSwitchCancel(w http.ResponseWriter, r *http.Request) {
	s.switchAction(w, r, (*switcher).cancel)
}

// handleSwitchDismiss discards the messages a switch couldn't send, and forgets the finished switch.
func (s *server) handleSwitchDismiss(w http.ResponseWriter, r *http.Request) {
	s.switchAction(w, r, (*switcher).dismiss)
}

// handleSwitchNow fires a chat's pending switch without waiting for its background work.
func (s *server) handleSwitchNow(w http.ResponseWriter, r *http.Request) {
	s.switchAction(w, r, (*switcher).forceNow)
}

func (s *server) switchAction(w http.ResponseWriter, r *http.Request, act func(*switcher, string) error) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if _, ok := s.liveSessionNamed(req.Name); !ok || s.sw == nil {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	if err := act(s.sw, req.Name); err != nil {
		httpError(w, err, http.StatusConflict)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}
