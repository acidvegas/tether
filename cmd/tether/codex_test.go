package main

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCodexCommandDisplay(t *testing.T) {
	for _, c := range []struct{ recorded, displayed string }{
		{`/usr/bin/zsh -lc "printf '%s\n' \"\$HOME\" | sort"`, `printf '%s\n' "$HOME" | sort`},
		{`/usr/bin/bash -lc 'printf '\''%s\n'\'' "hello world"'`, `printf '%s\n' "hello world"`},
		{"/bin/sh -c 'printf first\nprintf second'", "printf first\nprintf second"},
		{`/usr/bin/zsh -lc 'bash -c "echo hello"'`, `bash -c "echo hello"`},
		{`/usr/bin/bash -lc 'echo "$1"' placeholder argument`, `/usr/bin/bash -lc 'echo "$1"' placeholder argument`},
		{`/usr/bin/zsh -lc 'unclosed`, `/usr/bin/zsh -lc 'unclosed`},
		{`git status`, `git status`},
	} {
		command, _ := json.Marshal(c.recorded)
		record := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"command","name":"Bash","input":{"command":` + string(command) + `}}]}}`
		got := transcriptEvents([]byte(record), 0, true)
		if summary := strings.Join(strings.Fields(c.displayed), " "); len(got) != 1 || got[0].Code != c.displayed || got[0].Summary != summary || got[0].Lang != "bash" {
			t.Errorf("Codex command %q shown as %+v, want %q with Bash highlighting", c.recorded, got, c.displayed)
		}
		if got := transcriptEvents([]byte(record), 0, false); len(got) != 1 || got[0].Code != c.recorded {
			t.Errorf("non-Codex command %q shown as %+v", c.recorded, got)
		}
	}
}

func TestCodexSideQuestionDuringMainTurn(t *testing.T) {
	bridge, app := net.Pipe()
	t.Cleanup(func() { bridge.Close(); app.Close() })
	app.SetDeadline(time.Now().Add(5 * time.Second))
	b := &codexBridge{up: bridge, ctx: t.Context(), thread: "parent", turn: "main-turn", busy: true, waiters: make(map[string]chan codexWire)}
	go b.readApp(bridge, func() {})
	record := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		b.handleAction(record, httptest.NewRequest(http.MethodPost, "/action", strings.NewReader(`{"kind":"side","text":"Where was the setting?"}`)))
	}()
	decoder, encoder := json.NewDecoder(app), json.NewEncoder(app)
	request := func(method string) codexWire {
		t.Helper()
		var wire codexWire
		if err := decoder.Decode(&wire); err != nil || wire.Method != method {
			t.Fatalf("want %s, got %s (%v)", method, wire.Method, err)
		}
		return wire
	}
	send := func(wire codexWire) {
		t.Helper()
		if err := encoder.Encode(wire); err != nil {
			t.Fatal(err)
		}
	}
	fork := request("thread/fork")
	var params struct {
		ThreadID, Sandbox, ApprovalPolicy string
		Ephemeral, ExcludeTurns           bool
	}
	if err := json.Unmarshal(fork.Params, &params); err != nil || params.ThreadID != "parent" || !params.Ephemeral || !params.ExcludeTurns || params.Sandbox != "read-only" || params.ApprovalPolicy != "never" {
		t.Fatalf("invalid side fork %s (%v)", fork.Params, err)
	}
	send(codexWire{ID: fork.ID, Result: json.RawMessage(`{"thread":{"id":"child","ephemeral":true}}`)})
	start := request("turn/start")
	if !bytes.Contains(start.Params, []byte(`"threadId":"child"`)) || !bytes.Contains(start.Params, []byte("Where was the setting?")) {
		t.Fatalf("invalid side input %s", start.Params)
	}
	send(codexWire{ID: start.ID, Result: json.RawMessage(`{"turn":{"id":"side-turn"}}`)})
	send(codexWire{Method: "item/completed", Params: json.RawMessage(`{"threadId":"child","item":{"type":"agentMessage","text":"In the config file."}}`)})
	send(codexWire{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"child","turn":{"id":"side-turn","status":"completed"}}`)})
	unsubscribe := request("thread/unsubscribe")
	if string(unsubscribe.Params) != `{"threadId":"child"}` {
		t.Fatalf("unexpected unsubscribe target %s", unsubscribe.Params)
	}
	send(codexWire{ID: unsubscribe.ID, Result: json.RawMessage(`{}`)})
	<-done
	if record.Code != http.StatusOK || strings.TrimSpace(record.Body.String()) != `{"answer":"In the config file."}` {
		t.Fatalf("side response %d %s", record.Code, record.Body)
	}
	if b.thread != "parent" || b.turn != "main-turn" || !b.busy || len(b.sides) != 0 {
		t.Fatal("side question affected the main turn or was not cleaned up")
	}
}

func TestHandleNewCodex(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "custom codex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TETHER_CODEX", bin)
	self, err := ownBinary()
	if err != nil {
		t.Fatal(err)
	}
	s := &server{newRoot: root, claude: []string{"claude", "--dangerously-skip-permissions"}}
	var launched []string
	s.startFn = func(agent, dir string, argv []string) (string, error) {
		launched = append([]string{agent, dir}, argv...)
		return agent + "-test-1", nil
	}
	for _, tt := range []struct {
		name, agent, dir string
		resume           bool
		status           int
		want             []string
	}{
		{"legacy Claude", "", root, false, 200, []string{"claude", root, "claude", "--dangerously-skip-permissions"}},
		{"Codex", "codex", root, false, 200, []string{"codex", root, self, "codex-pane", bin}},
		{"Codex picker", "codex", root, true, 200, []string{"codex", root, self, "codex-pane", bin, "resume"}},
		{"outside root", "codex", "/", false, 400, nil},
		{"unknown agent", "other", root, false, 400, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			launched = nil
			body, _ := json.Marshal(map[string]any{"dir": tt.dir, "agent": tt.agent, "resume": tt.resume})
			w := postJSON(s.handleNew, string(body))
			if w.Code != tt.status || !slices.Equal(launched, tt.want) {
				t.Fatalf("status = %d, launch = %q, body = %s", w.Code, launched, w.Body)
			}
		})
	}
	t.Setenv("TETHER_CODEX", filepath.Join(root, "missing"))
	launched = nil
	body, _ := json.Marshal(map[string]string{"dir": root, "agent": "codex"})
	if w := postJSON(s.handleNew, string(body)); w.Code != http.StatusBadRequest || launched != nil {
		t.Fatalf("missing Codex: status = %d, launch = %q", w.Code, launched)
	}
}

func TestCodexTerminalSession(t *testing.T) {
	t.Setenv("TETHER_TMUX_SOCKET", "tether-codex-test")
	t.Setenv("TMUX_TMPDIR", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Cleanup(func() { tmux("kill-server") })

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	claude, err := newSession("claude", dir, []string{"/bin/cat"})
	if err != nil {
		t.Fatal(err)
	}
	codex, err := newSession("codex", dir, []string{"/bin/cat"})
	if err != nil {
		t.Fatal(err)
	}
	if claude != "claude-"+slug(dir)+"-1" || codex != "codex-"+slug(dir)+"-1" {
		t.Fatalf("Claude = %q, Codex = %q", claude, codex)
	}
	qwen, err := newSession("qwen", dir, []string{"/bin/cat"})
	if err != nil {
		t.Fatal(err)
	}
	s := &server{}
	if list, _, err := s.live(); err != nil || len(list) != 3 {
		t.Fatalf("mixed live list = %+v, %v", list, err)
	}
	if l, ok := s.liveSessionNamed(codex); !ok || l.Cwd != dir || l.State != "running" {
		t.Fatalf("live Codex = %+v, found = %t", l, ok)
	}
	send, _ := json.Marshal(map[string]string{"name": codex, "text": "must not reach the pane"})
	if w := postJSON(s.handleSend, string(send)); w.Code != http.StatusConflict {
		t.Fatalf("send accepted for unbridged Codex: %d %s", w.Code, w.Body)
	}
	w := httptest.NewRecorder()
	s.handleChat(w, httptest.NewRequest(http.MethodGet, "/api/chat?name="+codex, nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Open the terminal") {
		t.Fatalf("missing terminal guidance for Codex: %d %s", w.Code, w.Body)
	}
	// The browser must get the current thread ID even if its live list was cached
	// before Codex finished starting or resuming.
	const thread = "01234567-aaaa-4aaa-8aaa-123456789abc"
	bridge := codexBridge{name: codex, ctx: t.Context(), cwd: dir, calls: map[string]string{}}
	reply := func(method, id, result string) {
		t.Helper()
		bridge.calls[id] = method
		var m codexWire
		if err := json.Unmarshal([]byte(`{"id":`+id+`,`+result+`}`), &m); err != nil {
			t.Fatal(err)
		}
		bridge.observe(m)
	}
	const locked = `"error":{"code":-32600,"message":"thread ` + thread + ` already has an active writer"}`
	reply("thread/start", "1", locked)
	reply("thread/resume", "2", `"error":{"message":"thread not found"}`)
	if bridge.resume != nil {
		t.Fatal("unrelated error offered retry")
	}
	reply("thread/resume", "3", locked)
	w = httptest.NewRecorder()
	s.handleChat(w, httptest.NewRequest(http.MethodGet, "/api/chat?name="+codex, nil))
	var chat struct {
		State, Notice string
		Prompt        *Prompt
	}
	if err := json.Unmarshal(w.Body.Bytes(), &chat); err != nil || chat.State != "waiting" || chat.Notice != "" || chat.Prompt == nil || len(chat.Prompt.Options) != 2 {
		t.Fatalf("missing resume choices: %s", w.Body)
	}
	reply("thread/resume", "4", locked)
	if bridge.resume.Key == chat.Prompt.Key {
		t.Fatal("retry reused the previous prompt")
	}
	for _, action := range []codexAction{
		{Kind: "send", Text: "must not reach the pane"},
		{Kind: "prompt", Key: chat.Prompt.Key, N: 1},
		{Kind: "prompt", Key: bridge.resume.Key, N: 3},
		{Kind: "prompt", Key: bridge.resume.Key, N: 2}, // cat isn't showing the retry screen
	} {
		if _, err := bridge.action(action, nil); err == nil {
			t.Fatalf("accepted %+v on the wrong screen", action)
		}
	}
	reply("thread/resume", "5", `"result":{"thread":{"id":"`+thread+`"}}`)
	if st := readStates()[codex]; st.State != "idle" || st.CodexPrompt != nil {
		t.Fatalf("resume did not clear the lock: %+v", st)
	}
	bridge.message("user", "first", "a resumed message")
	bridge.saveState()
	w = httptest.NewRecorder()
	s.handleChat(w, httptest.NewRequest(http.MethodGet, "/api/chat?name="+codex, nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"transcript":"`+thread+`"`) {
		t.Fatalf("fresh Codex transcript missing from chat: %d %s", w.Code, w.Body)
	}
	if got := liveCodexThread(thread); got != codex {
		t.Fatalf("resume for %s should reuse %s, got %s", thread, codex, got)
	}

	bridge.recordCompleted(codexItem{Type: "agentMessage", Text: "Progress update."})
	bridge.recordCompleted(codexItem{Type: "agentMessage", Text: "Final reply."})
	w = httptest.NewRecorder()
	s.handleSpeech(w, httptest.NewRequest(http.MethodGet, "/api/speech?name="+codex, nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"text":"Final reply."`) {
		t.Fatalf("unexpected Codex speech: %d %s", w.Code, w.Body)
	}

	if err := killSession(codex); err != nil || sessionExists(codex) || !sessionExists(claude) || !sessionExists(qwen) {
		t.Fatalf("ending Codex: %v, Codex live = %t, Claude live = %t", err, sessionExists(codex), sessionExists(claude))
	}
}

func TestCodexRedirectsInitialResume(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	data := []byte(`{"id":1,"method":"thread/resume","params":{"threadId":"` + id + `"}}`)
	var up bytes.Buffer
	b := &codexBridge{up: &up, calls: map[string]string{}}
	b.attach = func(got string) bool {
		if got != id {
			t.Fatalf("attach requested for %q, want %q", got, id)
		}
		return true
	}
	if err := b.fromTUI(data); err != nil || up.Len() != 0 {
		t.Fatalf("redirect wrote to the app server: %q, %v", up.String(), err)
	}
	b.thread = id
	if err := b.fromTUI(data); err != nil || up.Len() == 0 {
		t.Fatalf("running pane did not forward resume: %q, %v", up.String(), err)
	}
}

func TestCodexSendQueuedNow(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	for _, rejected := range []bool{false, true} {
		var up bytes.Buffer
		b := &codexBridge{ctx: t.Context(), up: &up, thread: id, busy: true, turn: "active",
			waiters: map[string]chan codexWire{}, queue: []string{"first", "second"}}
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		waiter := make(chan codexWire, 1)
		if wait, err := b.action(codexAction{Kind: "send", Now: true}, waiter); !wait || err != nil {
			t.Fatalf("Send now: wait=%t, err=%v", wait, err)
		}
		var sent struct {
			ID     json.RawMessage
			Method string
			Params struct {
				ExpectedTurnID string
				Input          []struct{ Text string }
			}
		}
		if err := json.Unmarshal(up.Bytes(), &sent); err != nil || sent.Method != "turn/steer" ||
			sent.Params.ExpectedTurnID != "active" || len(sent.Params.Input) != 1 || sent.Params.Input[0].Text != "first\n\nsecond" {
			t.Fatalf("unexpected steer: %s (%v)", up.String(), err)
		}
		up.Reset()
		b.observe(codexWire{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"` + id + `","turn":{"status":"completed"}}`)})
		if _, err := b.action(codexAction{Kind: "send", Text: "later"}, nil); err != nil {
			t.Fatal(err)
		}
		if up.Len() != 0 {
			t.Fatalf("turn completion sent the queue again before the steer reply: %s", up.String())
		}
		result := `"result":{}`
		if rejected {
			result = `"error":{"message":"turn ended"}`
		}
		b.readApp(strings.NewReader(`{"id":`+string(sent.ID)+`,`+result+`}`), func() {})
		next, remaining := "later", []string{}
		if rejected {
			next, remaining = "first", []string{"second", "later"}
		}
		if !slices.Equal(b.queue, remaining) || !strings.Contains(up.String(), `"text":"`+next+`"`) || len(waiter) != 1 {
			t.Fatalf("rejected=%t: unexpected queue %q and next turn %s", rejected, b.queue, up.String())
		}
	}
}

func TestCodexAsyncQuestions(t *testing.T) {
	const thread = "11111111-2222-3333-4444-555555555555"
	const key = "codex-async:question"
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	var up bytes.Buffer
	b := &codexBridge{ctx: t.Context(), up: &up, thread: thread, busy: true, turn: "active",
		waiters: map[string]chan codexWire{}}
	b.observe(codexWire{Method: "item/completed", Params: json.RawMessage(`{"threadId":"` + thread + `",
		"item":{"type":"agentMessage","id":"question","delivery":"async","text":"Which fruit?",
		"questions":[{"title":"Which fruit?","options":["Apple","Pear"]},{"title":"Which snack?"}]}}`)})
	b.asyncAsks = nil
	b.restoreAsyncQuestions()
	if ask := b.asyncAsks[key]; !ask.Async || len(ask.Questions) != 2 {
		t.Fatalf("question was not restored: %+v", ask)
	}
	answer := codexAction{Kind: "answer", Key: key, Answers: []Answer{{Choices: []int{2}}, {Text: "Trail mix"}}}
	for _, rejected := range []bool{true, false} {
		up.Reset()
		if wait, err := b.action(answer, nil); err != nil || !wait {
			t.Fatalf("answer: wait=%t, err=%v", wait, err)
		}
		if _, err := b.action(answer, nil); err == nil {
			t.Fatal("sent the same answer while a reply was pending")
		}
		var sent struct {
			ID     json.RawMessage
			Method string
			Params struct {
				ExpectedTurnID string
				Input          []struct{ Text string }
			}
		}
		if err := json.Unmarshal(up.Bytes(), &sent); err != nil || sent.Method != "turn/steer" ||
			sent.Params.ExpectedTurnID != "active" || len(sent.Params.Input) != 1 {
			t.Fatalf("unexpected steer: %s (%v)", up.String(), err)
		}
		want := []codexAsyncReply{
			{Answer: "Pear", Question: "Which fruit?", QuestionItemID: `["request_user_input_async","question",0]`},
			{Answer: "Trail mix", Question: "Which snack?", QuestionItemID: `["request_user_input_async","question",1]`},
		}
		if got := parseCodexAsyncReplies(sent.Params.Input[0].Text); !slices.Equal(got, want) {
			t.Fatalf("unexpected reply: %v", got)
		}
		result := `"result":{}`
		if rejected {
			result = `"error":{"message":"turn ended"}`
		}
		b.readApp(strings.NewReader(`{"id":`+string(sent.ID)+`,`+result+`}`), func() {})
		if _, pending := b.asyncAsks[key]; pending != rejected {
			t.Fatalf("rejected=%t: question pending=%t", rejected, pending)
		}
	}
	b.restoreAsyncQuestions()
	if len(b.asyncAsks) != 0 {
		t.Fatalf("restored an answered question: %v", b.asyncAsks)
	}
	events, _, err := readChat(codexLogPath(thread), 0)
	if err != nil || len(events) != 2 || events[1].K != "result" || events[1].Text != "Pear, Trail mix" {
		t.Fatalf("unexpected transcript: %+v (%v)", events, err)
	}
}

func TestCodexCompactAt(t *testing.T) {
	for _, c := range []struct{ usable, window, limit, want int64 }{
		{475000, 500000, 193800, 193800},
		{475000, 500000, 0, 450000},
		{475000, 500000, 490000, 450000},
		{475000, 0, 193800, 193800},
		{475000, 0, 0, 0},
	} {
		if got := codexCompactAt(c.usable, c.window, c.limit); got != c.want {
			t.Errorf("codexCompactAt(%d, %d, %d) = %d, want %d", c.usable, c.window, c.limit, got, c.want)
		}
	}
}

func TestCodexEditDiffs(t *testing.T) {
	const thread = "11111111-2222-3333-4444-555555555555"
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	b := &codexBridge{thread: thread}
	historyInput := json.RawMessage(`{"file_path":"/project/legacy.go","diff":"@@ -8 +9 @@\n-old\n+new\n"}`)
	b.message("assistant", nil, []any{map[string]any{"type": "tool_use", "id": "old", "name": "Edit", "input": historyInput}})
	b.message("user", nil, []any{map[string]any{"type": "tool_result", "tool_use_id": "old",
		"content": "/project/legacy.go\n@@ -8 +9 @@\n-old\n+new\n\n/project/other.py\n@@ -2 +2 @@\n-gone\n+here\n"}})
	var item codexItem
	if err := json.Unmarshal([]byte(`{"id":"now","type":"fileChange","status":"completed","changes":[
		{"path":"/project/new.go","diff":"package newfile\n","kind":{"type":"add"}},
		{"path":"/project/removed.py","diff":"pass\n","kind":{"type":"delete"}}]}`), &item); err != nil {
		t.Fatal(err)
	}
	b.recordStarted(item)
	b.recordCompleted(item)
	events, _, err := readChat(codexLogPath(thread), 0)
	if err != nil || len(events) != 4 {
		t.Fatalf("edit events: %+v (%v)", events, err)
	}
	if p := events[0].Patch; len(p) != 1 || p[0].OldStart != 8 || p[0].NewStart != 9 ||
		!slices.Equal(p[0].Lines, []string{"-old", "+new"}) || events[0].Code != "" {
		t.Fatalf("historical preview: %+v", events[0])
	}
	if p := events[1].Patches; len(p) != 2 || p[1].Path != "/project/other.py" ||
		!slices.Equal(p[1].Hunks[0].Lines, []string{"-gone", "+here"}) {
		t.Fatalf("historical result: %+v", events[1])
	}
	if p := events[2].Patch; len(p) != 1 || p[0].NewStart != 1 || !slices.Equal(p[0].Lines, []string{"+package newfile"}) {
		t.Fatalf("new file preview: %+v", events[2])
	}
	if p := events[3].Patches; len(p) != 2 || p[1].Hunks[0].OldStart != 1 ||
		!slices.Equal(p[1].Hunks[0].Lines, []string{"-pass"}) {
		t.Fatalf("new result: %+v", events[3])
	}
}

func TestLegacyCodexRolloutQuestion(t *testing.T) {
	const thread = "11111111-2222-3333-4444-555555555555"
	const key = "codex-async:question"
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	question := `{"type":"event_msg","payload":{"type":"item_completed","thread_id":"` + thread + `",` +
		`"item":{"type":"AgentMessage","id":"question","delivery":"async","content":[{"type":"text","text":"Which fruit?"}],` +
		`"questions":[{"title":"Which fruit?","options":["Apple","Pear"]}]}}}` + "\n"
	if err := os.WriteFile(path, []byte(question), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &codexRolloutSettings{path: path}
	r.read(thread)
	if r.ask.ID != key || r.ask.Text != "Which fruit?" || r.answered != "" {
		t.Fatalf("unexpected pending question: %+v", r.ask)
	}
	reply, err := codexQuestionReply(r.ask, []Answer{{Choices: []int{2}}})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	complete := `{"type":"event_msg","payload":{"type":"item_completed","thread_id":"` + thread + `","item":{"type":"UserMessage","content":[{"type":"text","text":` + string(data) + `}]}}}` + "\n"
	if err := os.WriteFile(path, []byte(question+complete), 0o600); err != nil {
		t.Fatal(err)
	}
	r.read(thread)
	if r.answered != key {
		t.Fatalf("terminal answer did not resolve the card: %q", r.answered)
	}
}

func TestCodexSettings(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	var up bytes.Buffer
	const id = "11111111-aaaa-4aaa-8aaa-123456789abc"
	b := &codexBridge{name: "codex-test-1", up: &up, calls: map[string]string{"1": "thread/resume"}, waiters: map[string]chan codexWire{}}
	b.observe(codexWire{ID: json.RawMessage("1"), Result: json.RawMessage(`{
		"thread":{"id":"` + id + `","cwd":"/work"}, "model":"first", "reasoningEffort":"low",
		"approvalPolicy":"on-request","approvalsReviewer":"user","sandbox":{"type":"readOnly"}}`)})
	if st := readStates()[b.name]; st.CodexModel != "first" || st.CodexEffort != "low" || st.CodexMode != "readonly" {
		t.Fatalf("resume settings: %+v", st)
	}
	b.observe(codexWire{Method: "thread/settings/updated", Params: json.RawMessage(`{
		"threadId":"` + id + `","threadSettings":{"model":"second","effort":"high","approvalPolicy":"on-request",
		"approvalsReviewer":"auto_review","activePermissionProfile":{"id":":workspace"}}}`)})
	b.observe(codexWire{Method: "thread/settings/updated", Params: json.RawMessage(`{"threadId":"other","threadSettings":{"model":"other"}}`)})
	if st := readStates()[b.name]; st.CodexModel != "second" || st.CodexEffort != "high" || st.CodexMode != "review" {
		t.Fatalf("updated settings: %+v", st)
	}
	if err := json.Unmarshal([]byte(`[{"model":"first","supportedReasoningEfforts":[{"reasoningEffort":"low"}]}]`), &b.models); err != nil {
		t.Fatal(err)
	}
	for _, a := range []codexAction{
		{Kind: "mode", ThreadID: "old", Mode: "workspace"},
		{Kind: "mode", ThreadID: id, Mode: "bypass"},
		{Kind: "mode", ThreadID: id, Mode: "full"},
		{Kind: "model", ThreadID: id, Model: "unknown", Effort: "low"},
		{Kind: "model", ThreadID: id, Model: "first", Effort: "high"},
	} {
		if _, err := b.action(a, nil); err == nil || up.Len() != 0 {
			t.Fatalf("accepted invalid action: %+v", a)
		}
	}
	for _, a := range []codexAction{
		{Kind: "model", ThreadID: id, Model: "first", Effort: "low"},
		{Kind: "mode", ThreadID: id, Mode: "full", Confirmed: true},
	} {
		if wait, err := b.action(a, nil); err != nil || !wait {
			t.Fatalf("settings request: wait=%v err=%v", wait, err)
		}
	}
	if !strings.Contains(up.String(), `"method":"thread/settings/update","params":{"effort":"low","model":"first","threadId":"`+id+`"}`) ||
		!strings.Contains(up.String(), `"approvalPolicy":"never","approvalsReviewer":"user","permissions":":danger-full-access","threadId":"`+id+`"`) {
		t.Fatalf("wrong settings requests: %s", &up)
	}
}

func TestCodexBridgeKeepsMainThreadAndScopesApproval(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	var up bytes.Buffer
	b := &codexBridge{name: "codex-test-1", up: &up, calls: map[string]string{}, waiters: map[string]chan codexWire{}}
	const thread = "11111111-aaaa-4aaa-8aaa-123456789abc"
	const titleThread = "22222222-aaaa-4aaa-8aaa-123456789abc"
	fromApp := func(data string) {
		t.Helper()
		var m codexWire
		if err := json.Unmarshal([]byte(data), &m); err != nil {
			t.Fatal(err)
		}
		b.observe(m)
	}
	for _, request := range []string{
		`{"id":1,"method":"thread/start"}`,
		`{"id":2,"method":"thread/start","params":{"ephemeral":true}}`,
	} {
		if err := b.fromTUI([]byte(request)); err != nil {
			t.Fatal(err)
		}
	}
	fromApp(`{"id":1,"result":{"thread":{"id":"` + thread + `","cwd":"/work"}}}`)
	fromApp(`{"id":2,"result":{"thread":{"id":"` + titleThread + `","ephemeral":true}}}`)
	fromApp(`{"method":"item/completed","params":{"threadId":"` + titleThread + `","item":{"type":"agentMessage","text":"private title-generation reply"}}}`)
	fromApp(`{"method":"turn/started","params":{"threadId":"` + thread + `","turn":{"id":"turn-1"}}}`)
	fromApp(`{"method":"item/completed","params":{"threadId":"` + thread + `","item":{"type":"userMessage","id":"user-1","content":[{"type":"text","text":"request a test approval"}]}}}`)
	fromApp(`{"id":9,"method":"item/commandExecution/requestApproval","params":{"threadId":"` + thread + `","turnId":"turn-1","itemId":"cmd","command":"printf test","availableDecisions":["accept","cancel"]}}`)
	st := readStates()[b.name]
	if st.SessionID != thread || st.State != "waiting" || st.CodexPrompt == nil || len(st.CodexPrompt.Options) != 2 {
		t.Fatalf("bad live state: %+v", st)
	}
	if _, err := b.action(codexAction{Kind: "send", Text: "should not answer approval"}, nil); err == nil {
		t.Fatal("message accepted while approval is waiting")
	}
	if _, err := b.action(codexAction{Kind: "prompt", Key: "stale", N: 1}, nil); err == nil {
		t.Fatal("stale approval accepted")
	}
	if _, err := b.action(codexAction{Kind: "prompt", Key: st.CodexPrompt.Key, N: 2}, nil); err != nil {
		t.Fatal(err)
	}
	if want := `{"id":9,"result":{"decision":"cancel"}}`; !strings.Contains(up.String(), want) {
		t.Fatalf("wire did not cancel the scoped request: %s", &up)
	}
	if _, err := b.action(codexAction{Kind: "prompt", Key: st.CodexPrompt.Key, N: 1}, nil); err == nil {
		t.Fatal("answered approval accepted again")
	}
	fromApp(`{"method":"serverRequest/resolved","params":{"threadId":"` + thread + `","requestId":9}}`)
	fromApp(`{"method":"item/completed","params":{"threadId":"` + thread + `","item":{"type":"agentMessage","text":"Cancelled."}}}`)
	fromApp(`{"method":"turn/completed","params":{"threadId":"` + thread + `","turn":{"id":"turn-1","status":"completed"}}}`)
	events, _, err := readChat(codexLogPath(thread), -1)
	if err != nil || len(events) != 2 || events[0].Text != "request a test approval" || events[1].Text != "Cancelled." {
		t.Fatalf("unexpected transcript: %+v, %v", events, err)
	}
	if st := readStates()[b.name]; st.State != "idle" || st.CodexPrompt != nil {
		t.Fatalf("approval did not clear: %+v", st)
	}
}
