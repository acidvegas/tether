// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/glassesfeed.go

package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	glassesKept    = 500              // messages kept for replay, besides the running turn's
	glassesBehind  = 1 << 20          // bytes a stream may be behind before it's dropped
	glassesUnused  = 10 * time.Minute // how long a session is followed with no stream open
	glassesTick    = 500 * time.Millisecond
	glassesGrace   = 10 * time.Second // how long a message may take to start a turn
	glassesOutput  = 2000             // characters of a tool's input and output that are sent
	glassesContext = 1500             // characters of what a menu is about
)

// glassesMsg is one message to the app, with a "type" and, once published, its "id".
type glassesMsg map[string]any

// glassesFeed follows one live session and tells it as the app's messages: what's new in the transcript,
// what Claude asks, and when a turn starts and ends.
type glassesFeed struct {
	name  string
	ready chan struct{} // closed once it has caught up with the session

	// what the messages were read from: only step uses these
	path   string
	offset int64
	quiet  int // steps in a row that found the turn over
	tools  map[string]ChatEvent

	mu      sync.Mutex
	log     []glassesMsg
	seq     int64
	active  int64 // the ID of the running turn's first message, 0 between turns
	subs    map[*glassesSub]bool
	used    time.Time
	closed  bool
	turn    bool // Claude is at it
	asked   bool // the turn has a message of yours
	started time.Time
	last    string // the last thing Claude said in the turn
	failed  bool   // and it was an error
	stopped bool   // you stopped it
	waiting *glassesAsk
	replied bool // an answer to waiting is being typed
	doneID  string
	doneAt  time.Time
}

// glassesSub is one open stream.
type glassesSub struct {
	wake   chan struct{}
	queue  bytes.Buffer
	behind int
	lost   bool
}

// glassesAsk is something Claude waits for: its questions, or a menu on screen.
type glassesAsk struct {
	id        string
	msg       glassesMsg
	context   string         // what a menu is about, when the message has no room for it
	event     *ChatEvent     // the questions' tool call, nil for a menu
	prompt    Prompt         // the menu
	keys      map[string]int // the choices offered for a permission, and the options they press
	typed     int            // the option that takes text of your own, 0 when there is none
	questions []Question
}

func newGlassesFeed(name string) *glassesFeed {
	// The app drops a message whose ID it has seen, so they have to go up across restarts too
	return &glassesFeed{name: name, ready: make(chan struct{}), tools: map[string]ChatEvent{}, seq: time.Now().UnixMilli(), subs: map[*glassesSub]bool{}, used: time.Now()}
}

// follow keeps the messages up to date until the session ends or nobody has used it for a while.
func (f *glassesFeed) follow(g *glasses) {
	go func() {
		defer g.forget(f)
		defer f.close()
		on := f.step(g)
		close(f.ready)
		tick := time.NewTicker(glassesTick)
		defer tick.Stop()
		for on {
			select {
			case <-g.ctx.Done():
				return
			case <-tick.C:
			}
			on = f.step(g) && !f.unused()
		}
	}()
}

// use says whether the feed is still followed, and keeps it so for a while.
func (f *glassesFeed) use() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.used = time.Now()
	return !f.closed
}

// unused closes a feed nobody has used for a while, at once, so nobody gets one that is about to end.
func (f *glassesFeed) unused() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.subs) == 0 && time.Since(f.used) > glassesUnused {
		f.closed = true
	}
	return f.closed
}

func (f *glassesFeed) close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	for sub := range f.subs {
		sub.poke()
	}
}

func (sub *glassesSub) poke() {
	select {
	case sub.wake <- struct{}{}:
	default:
	}
}

// step reads what changed since the last one. It returns false once the session is gone.
func (f *glassesFeed) step(g *glasses) bool {
	began := time.Now()
	live, _, err := g.s.live()
	if err != nil {
		return true
	}
	i := slices.IndexFunc(live, func(l liveSession) bool { return l.Name == f.name })
	if i < 0 {
		if g.s.keepState(f.name) || sessionExists(f.name) { // a model switch is restarting it, or it's only just there
			return true
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.publish(glassesMsg{"type": "error", "message": "The session has ended"})
		f.end()
		return false
	}
	st := readStates()[f.name]
	ask := glassesAsking(f.name) // before the transcript, so a tool call comes before the question about it
	path, _ := sessionTranscript(f.name)
	var events []ChatEvent
	fresh := path != f.path
	if path != "" {
		offset := f.offset
		if fresh {
			offset = -1
		}
		var next int64
		if events, next, err = readChat(path, offset); err != nil {
			return true
		}
		f.path, f.offset = path, next
	}

	busy := st.State == "working" || st.State == "waiting"
	if live[i].State == "idle" && began.Sub(st.when()) > glassesGrace { // it ended without a hook to say so
		busy = false
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if fresh { // the running turn only: what was said before is in the history
		from := len(events)
		if busy || f.turn {
			for from--; from >= 0 && events[from].K != "user"; from-- {
			}
			if from < 0 {
				from = len(events)
			}
		}
		events = events[from:]
	}
	for _, e := range events {
		f.tell(e)
	}
	if busy {
		f.begin()
	}

	if ask != nil && ask.id == f.doneID && began.Before(f.doneAt) {
		ask = nil // it was answered while this looked at the screen
	}
	if !f.replied {
		if f.waiting != nil && (ask == nil || ask.id != f.waiting.id) {
			f.settle("resolved", nil) // answered somewhere else
		}
		if ask != nil && f.waiting == nil {
			f.begin()
			f.waiting = ask
			if ask.context != "" {
				f.say(ask.context)
			}
			f.publish(ask.msg)
		}
	}

	// A turn is over once a hook or an interrupt said so after it began. What Claude said last can come
	// after that, so it has to stay so for another step.
	over := f.turn && !busy && ask == nil && !f.replied && st.State != "" && (st.when().After(f.started) || began.Sub(f.started) > glassesGrace)
	if !over {
		f.quiet = 0
	} else if f.quiet++; f.quiet >= 2 {
		f.quiet = 0
		f.end()
	}
	return true
}

// The functions from here on, up to state, need f.mu held.

// begin starts a turn, unless one is running.
func (f *glassesFeed) begin() {
	if f.turn {
		return
	}
	f.turn, f.asked, f.started, f.last, f.failed, f.stopped = true, false, time.Now(), "", false, false
	f.status("busy")
}

// end closes a turn with its result. One that never got to anything, like a slash command, has none.
func (f *glassesFeed) end() {
	if f.waiting != nil {
		f.settle("resolved", nil)
	}
	if !f.turn {
		return
	}
	if f.asked || f.last != "" || f.stopped {
		text := f.last
		if f.stopped {
			text = "Interrupted by user"
		}
		f.publish(glassesMsg{"type": "result", "success": !f.stopped && !f.failed, "text": text, "sessionId": f.name, "provider": glassesAgent, "durationMs": max(0, time.Since(f.started).Milliseconds())})
	}
	f.turn = false
	f.status("idle")
}

func (f *glassesFeed) status(state string) {
	f.publish(glassesMsg{"type": "status", "state": state, "sessionId": f.name, "provider": glassesAgent})
}

// say publishes something as Claude's words.
func (f *glassesFeed) say(text string) {
	f.status("text_start")
	f.publish(glassesMsg{"type": "text_delta", "text": text})
	f.status("text_end")
}

// tell publishes one event of the transcript.
func (f *glassesFeed) tell(e ChatEvent) {
	switch e.K {
	case "user":
		text := e.Text
		if text == "" {
			text = "(picture)"
		}
		f.begin()
		if at, err := time.Parse(time.RFC3339, e.TS); err == nil && !f.asked { // when it was sent, for a turn found halfway
			f.started = at
		}
		f.asked, f.last, f.failed, f.stopped = true, "", false, false
		f.publish(glassesMsg{"type": "user_prompt", "text": text})
	case "text", "flagged":
		f.begin()
		f.say(e.Text)
		f.last, f.failed = e.Text, e.Error
	case "thinking":
		f.begin()
		f.status("think_start")
		f.status("think_end")
	case "tool":
		f.begin()
		f.tools[e.ID] = e
		f.publish(glassesMsg{"type": "tool_start", "name": e.Name, "toolId": e.ID})
	case "result":
		t, ok := f.tools[e.ID]
		if !ok {
			return
		}
		delete(f.tools, e.ID)
		input := map[string]string{}
		if t.Name == "Bash" {
			input["command"] = clip(t.Code, glassesOutput)
		} else if t.File != "" {
			input["file_path"] = t.File
		}
		f.publish(glassesMsg{"type": "tool_end", "name": t.Name, "toolId": e.ID, "summary": glassesSummary(t), "detail": map[string]any{"input": input, "output": clip(e.Text, glassesOutput)}})
	case "interrupt":
		f.stopped = true
	}
}

// settle says how the thing Claude waited for was answered.
func (f *glassesFeed) settle(decision string, answers map[string]string) {
	ask := f.waiting
	f.waiting = nil
	if ask.msg["type"] == "user_question" {
		if answers == nil {
			answers = map[string]string{}
		}
		f.publish(glassesMsg{"type": "question_answer", "requestId": ask.id, "answers": answers})
		return
	}
	f.publish(glassesMsg{"type": "permission_result", "requestId": ask.id, "toolName": ask.msg["toolName"], "summary": ask.msg["description"], "decision": decision})
}

// publish numbers a message, keeps it and sends it to every stream.
func (f *glassesFeed) publish(m glassesMsg) {
	f.seq++
	m["id"] = f.seq
	f.log = append(f.log, m)
	if f.active == 0 && (m["type"] == "user_prompt" || m["state"] == "busy") {
		f.active = f.seq
	} else if m["state"] == "idle" {
		f.active = 0
	}
	drop := len(f.log) - glassesKept
	if f.active > 0 {
		drop = min(drop, slices.IndexFunc(f.log, func(m glassesMsg) bool { return m["id"] == f.active }))
	}
	if drop > 0 {
		f.log = slices.Delete(f.log, 0, drop)
	}
	data := m.frame()
	for sub := range f.subs {
		if sub.behind += len(data); sub.behind > glassesBehind {
			sub.lost = true
		} else {
			sub.queue.Write(data)
		}
		sub.poke()
	}
}

// frame is a message as an event of the stream, where the ID has a line of its own.
func (m glassesMsg) frame() []byte {
	body := make(glassesMsg, len(m))
	for k, v := range m {
		if k != "id" {
			body[k] = v
		}
	}
	data, _ := json.Marshal(body)
	return fmt.Appendf(nil, "id: %d\ndata: %s\n\n", m["id"], data)
}

// kept returns the messages after an ID, and the open request even when it has left the log.
func (f *glassesFeed) kept(after int64) []glassesMsg {
	out := []glassesMsg{}
	if f.waiting != nil {
		if id, _ := f.waiting.msg["id"].(int64); id > after && (len(f.log) == 0 || id < f.log[0]["id"].(int64)) {
			out = append(out, f.waiting.msg)
		}
	}
	for _, m := range f.log {
		if m["id"].(int64) > after {
			out = append(out, m)
		}
	}
	return out
}

// state is what the app calls the session's state.
func (f *glassesFeed) state() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.waiting != nil:
		return "awaiting"
	case f.turn:
		return "busy"
	}
	return "idle"
}

func (f *glassesFeed) after(id int64) []glassesMsg {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.kept(id)
}

func (f *glassesFeed) subscribe(replay bool) *glassesSub {
	f.mu.Lock()
	defer f.mu.Unlock()
	sub := &glassesSub{wake: make(chan struct{}, 1)}
	if replay {
		for _, m := range f.kept(0) {
			sub.queue.Write(m.frame())
		}
	}
	f.subs[sub] = true
	return sub
}

func (f *glassesFeed) unsubscribe(sub *glassesSub) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.subs, sub)
	f.used = time.Now()
}

// take returns what a stream has to send next, and whether more can come after it.
func (f *glassesFeed) take(sub *glassesSub) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data := bytes.Clone(sub.queue.Bytes())
	sub.queue.Reset()
	sub.behind = 0
	return data, !f.closed && !sub.lost
}

// submitted notes that a message was just sent, so the session counts as busy before Claude has it.
func (f *glassesFeed) submitted() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.begin()
}

// interrupted notes that the turn was stopped from the glasses.
func (f *glassesFeed) interrupted() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = f.turn
}

// answer claims the open request for an answer. Whoever gets it has to call answered.
func (f *glassesFeed) answer(kind string, requestID json.RawMessage) (*glassesAsk, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := strings.Trim(string(requestID), `"`)
	if f.waiting == nil || f.replied || f.waiting.msg["type"] != kind || id != "" && id != "null" && id != f.waiting.id {
		return nil, glassesError{http.StatusConflict, "No matching pending Claude request"}
	}
	f.replied = true
	return f.waiting, nil
}

// answered settles a request with the decision made, or leaves it open when there is none.
func (f *glassesFeed) answered(ask *glassesAsk, decision string, answers map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replied = false
	if decision != "" && f.waiting == ask {
		f.doneID, f.doneAt = ask.id, time.Now()
		f.settle(decision, answers)
	}
}

// glassesAsking returns what a session waits for you to answer, or nil.
func glassesAsking(name string) *glassesAsk {
	p, menu := panePrompt(name)
	if menu && p.Title == pluginPrompt { // goes away by itself, and the next message closes it
		return nil
	}
	path, ok := sessionTranscript(name)
	if !ok { // before the first hook: Claude may be asking to trust the folder
		if !menu {
			return nil
		}
		return glassesMenu(p)
	}
	st := readStates()[name]
	if st.State != "waiting" && (!menu || !p.cancel) { // else it can be a list in what Claude said
		return nil
	}
	if ask, ok := pendingAsk(path); ok {
		return glassesQuestions(ask)
	}
	if !menu {
		return nil
	}
	p.Tool = promptTool(p, path, st.Tool)
	p.Key = p.key()
	return glassesMenu(p)
}

// glassesQuestions is Claude's questions as the app shows them.
func glassesQuestions(ask ChatEvent) *glassesAsk {
	return &glassesAsk{id: ask.ID, event: &ask, questions: ask.Questions, msg: questionMsg(ask.ID, ask.ID, ask.Questions, true)}
}

func questionMsg(id, tool string, qs []Question, freeText bool) glassesMsg {
	list := []any{}
	for _, q := range qs {
		options := []any{}
		for _, o := range q.Options {
			options = append(options, map[string]string{"label": o.Label, "description": o.Description})
		}
		list = append(list, map[string]any{"question": q.Question, "header": q.Header, "multiSelect": q.MultiSelect, "allowFreeText": freeText, "options": options})
	}
	return glassesMsg{"type": "user_question", "requestId": id, "toolUseId": tool, "questions": list}
}

// glassesMenu is a menu on screen as the app shows it: a permission when it's a plain yes, a yes for good
// and a no, and otherwise, like for a plan, a question with all of its options.
func glassesMenu(p Prompt) *glassesAsk {
	labels := p.Question
	for _, o := range p.Options {
		labels += "\n" + o.Label
	}
	tool := ""
	if p.Tool != nil {
		tool = p.Tool.ID
	}
	ask := &glassesAsk{id: "menu-" + labelHash(labels) + "-" + p.key(), prompt: p}
	if ask.keys = permissionKeys(p.Options); ask.keys != nil {
		name, about, detail := cmp.Or(p.Title, "Claude"), p.Question, menuBody(p.Body)
		if p.Tool != nil {
			name, about = p.Tool.Name, glassesSummary(*p.Tool)
			if p.Tool.Name == "Bash" {
				detail = p.Tool.Code
			}
		}
		options := []any{}
		for _, key := range []string{"allow", "allowAlways", "deny"} {
			if n := ask.keys[key]; n > 0 {
				options = append(options, map[string]string{"key": key, "text": p.Options[n-1].Label})
			}
		}
		ask.msg = glassesMsg{"type": "permission_request", "requestId": ask.id, "toolUseId": tool, "toolName": name, "description": about, "detail": clip(detail, glassesContext), "options": options}
		return ask
	}
	q := Question{Question: p.Question, Header: clip(p.Title, 40)}
	ask.context = menuBody(p.Body)
	if p.Tool != nil && p.Tool.Name == "ExitPlanMode" {
		q.Header, ask.context = "Plan", cmp.Or(planText(p.Tool.Code), ask.context)
	}
	for i, o := range p.Options {
		if strings.HasPrefix(o.Label, "Tell Claude what to change") {
			ask.typed = i + 1
		}
		q.Options = append(q.Options, struct {
			Label       string `json:"label"`
			Description string `json:"description"`
		}{Label: o.Label})
	}
	ask.questions, ask.context = []Question{q}, clip(ask.context, glassesContext)
	ask.msg = questionMsg(ask.id, tool, ask.questions, ask.typed > 0)
	return ask
}

// planText is the plan in an ExitPlanMode call, also when the call was too long to keep whole.
func planText(code string) string {
	var in struct {
		Plan string `json:"plan"`
	}
	if json.Unmarshal([]byte(code), &in) == nil {
		return strings.TrimSpace(in.Plan)
	}
	_, cut, _ := strings.Cut(strings.TrimSuffix(code, "…"), `"plan": "`)
	for range 6 { // it can end halfway an escape, like \u00e9
		if json.Unmarshal([]byte(`"`+cut+`"`), &in.Plan) == nil {
			return strings.TrimSpace(in.Plan) + "…"
		}
		cut = cut[:max(0, len(cut)-1)]
	}
	return ""
}

// menuBody is what a menu is about without the lines drawn around it, which only take up room.
func menuBody(body string) string {
	lines := slices.DeleteFunc(strings.Split(body, "\n"), func(l string) bool { return strings.Trim(l, " ─━╌┄│╭╮╰╯") == "" })
	for i, l := range lines {
		lines[i] = strings.Trim(l, "│ ")
	}
	return strings.Join(lines, "\n")
}

// permissionKeys sorts a menu's options into allow, allowAlways and deny. It returns nil for a menu
// that is anything else, so that no option is left out or taken for another.
func permissionKeys(options []PromptOption) map[string]int {
	keys := map[string]int{}
	for i, o := range options {
		l := strings.ReplaceAll(strings.ToLower(o.Label), "’", "'")
		key := ""
		switch {
		case strings.HasPrefix(l, "yes, ") && (strings.Contains(l, "don't ask again") || strings.Contains(l, "this session") || strings.Contains(l, "always allow")):
			key = "allowAlways"
		case l == "yes":
			key = "allow"
		case l == "no" || strings.HasPrefix(l, "no, and tell claude"):
			key = "deny"
		}
		if key == "" || keys[key] > 0 {
			return nil
		}
		keys[key] = i + 1
	}
	if keys["allow"] == 0 || keys["deny"] == 0 {
		return nil
	}
	return keys
}

// glassesSummary is a tool call in a line: "Bash Run the tests", "Edit main.go".
func glassesSummary(t ChatEvent) string {
	about := t.Summary
	if t.File != "" {
		about = filepath.Base(t.File)
	}
	return clip(strings.TrimSpace(t.Name+" "+about), 300)
}
