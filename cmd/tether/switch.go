package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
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

// Switch copy and timing.
const (
	refuseArgv      = "Couldn't switch: this chat's command line couldn't be read safely. Start it again from tether."
	refuseNoChat    = "Couldn't switch: this chat has no conversation yet. Send a message first."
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
	fired    time.Time  // when the chat was restarted
	ended    time.Time  // when it finished
	flushAt  time.Time  // held messages go out from then on
	flushing bool       // held messages are being typed: new ones queue behind them
	plan     switchPlan // the restart, kept to restore the chat if the new process exits
}

func (p *pendingSwitch) active() bool { return p.Status == "pending" || p.Status == "switching" }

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
	mu      sync.Mutex
	tickMu  sync.Mutex // one tick at a time
	pending map[string]*pendingSwitch
	ultra   map[string]bool // ultracode as tether last set or saw it typed, by transcript id
	lastUlt map[string]bool // ultracode last shown for each chat, for when its transcript can't be read

	now      func() time.Time
	kill     func(string) error
	start    func(name, dir string, argv []string) error
	typeText func(name, text string) error
	state    func(name string) (st, background string, waiting bool) // st "" when the chat is gone
	send     func(name, text string) error                           // a held message, through the normal send path
	model    func(name string) *SessionModel
	argv     func(name string) ([]string, error)
	info     func(name string) (dir, transcriptID string, ok bool) // id as soon as Claude Code starts; ok once it has a transcript
	pane     func(name string) string
	alive    func(name string) bool
	forget   func(name string) // drop the model last reported, so only the restarted process can confirm
}

func newSwitcher(s *server) *switcher {
	typeIn := func(name, text string) error { return sendText(name, text, false) }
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
		send:     typeIn,
		state:    s.switchState,
		model:    sessionModel,
		argv:     sessionArgv,
		info:     s.switchInfo,
		pane:     paneText,
		alive:    sessionExists,
		forget:   func(name string) { os.Remove(filepath.Join(modelDir(), name+".json")) },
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

// footerPermissionMode returns "plan" when Claude Code's footer says plan mode is on, so a restart
// keeps it. Only plan, which restricts, is carried over: a mode read off the screen never makes a
// restarted chat more permissive (accept-edits chats restart in the default mode and ask again).
// The footer is the first line under the input box's bottom rule (agent rows may follow it), so
// text Claude printed above the box can't pass for it.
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
		if t := strings.TrimSpace(l); t != "" {
			if strings.HasPrefix(t, "⏸ plan mode on") {
				return "plan"
			}
			return ""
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
		c, _ := loadChoice(tid)
		on = c.Ultracode
	}
	sw.rememberUltLocked(name, on)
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

// noteSent tracks an "/effort ultracode [on|off]" typed into a chat, so its chip stays right.
func (sw *switcher) noteSent(name, text string) {
	text = strings.TrimSpace(text)
	if ultraTypedRe.MatchString(text) {
		sw.setUltra(name, "", !strings.HasSuffix(text, " off"))
	}
}

// setPlanMode makes a validated argv run in plan mode, replacing any other --permission-mode.
func setPlanMode(base []string) []string {
	out := []string{base[0], "--permission-mode", "plan"}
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
		if strings.HasPrefix(a, "--permission-mode=") {
			continue
		}
		out = append(out, a)
	}
	return out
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
	base = slices.Clone(base)
	// a restart loses plan mode set with shift+tab: it always carries over, over any other mode
	if footerPermissionMode(sw.pane(name)) == "plan" {
		base = setPlanMode(base)
	}
	p.model, p.effort = req.Model, req.Effort
	if req.Model == "" { // keep the model it runs
		p.model = flagValue(base, "--model")
		if p.model == "" && p.cur != nil && modelArgRe.MatchString(p.cur.ID) {
			p.model = p.cur.ID
		}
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
	if p := sw.pending[name]; p != nil && !sw.staleLocked(p, tid) {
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

// dropLocked forgets a record whose chat is gone or changed, saying what messages went with it.
func (sw *switcher) dropLocked(name string, p *pendingSwitch, why string) {
	if n, u := len(p.Held), len(p.Unsent); n+u > 0 {
		log.Printf("switch %s: %s; dropped %d held and %d unsent message(s)", name, why, n, u)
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
		if err != nil || json.Unmarshal(data, &hf) != nil || len(hf.Held)+len(hf.Unsent) == 0 {
			continue
		}
		_, tid, _ := sw.info(name)
		if !sw.alive(name) || (tid != "" && tid != hf.TID) {
			log.Printf("switch %s: dropped a switch left by the last run with %d held and %d unsent message(s): the chat is gone or is a new one", name, len(hf.Held), len(hf.Unsent))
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
		sw.step(n)
	}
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
		sw.mu.Lock()
		ready := p.Status == "pending" && st == "idle" && !waiting && (bg == "" || p.force)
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
				sw.dropLocked(name, p, "the chat is gone")
			} else if sw.staleLocked(p, tid) {
				sw.dropLocked(name, p, "the name went to a new chat")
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
		sw.persist(name, p)
	}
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
	p.plan, p.fired = pl, sw.now()
	sw.mu.Unlock()
}

// confirm finishes a restarted switch once the status line reports it, or fails it after
// confirmWait; a chat whose new process exited goes back to its own command.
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
	if modelConfirmed(sw.model(name), p.Req) {
		msg := ""
		if p.Req.MakeDefault {
			msg = sw.makeDefault(name, p.Req)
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
			for _, w := range switchWarnings(SwitchInput{State: st, Background: bg, Waiting: waiting}) {
				if w.Kind == "busy" || w.Kind == "waiting" || w.Kind == "background" {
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
