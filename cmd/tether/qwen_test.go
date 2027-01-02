// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/qwen_test.go

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The tests must not read the Qwen Code transcripts of whoever runs them.
func init() {
	os.Setenv("QWEN_HOME", filepath.Join(os.TempDir(), "tether-no-qwen"))
	os.Unsetenv("QWEN_RUNTIME_DIR")
}

// Lines as Qwen Code 0.34.0 writes them, without the fields tether doesn't read.
const (
	qwenUser      = `{"uuid":"u1","parentUuid":null,"timestamp":"2026-12-01T10:00:00.000Z","type":"user","provenance":"real_user","cwd":"/home/u/dev/app","message":{"role":"user","parts":[{"text":"make a file"}]}}`
	qwenTelemetry = `{"uuid":"s1","type":"system","subtype":"ui_telemetry","systemPayload":{"uiEvent":{"model":"m"}}}`
	qwenCall      = `{"uuid":"a1","timestamp":"2026-12-01T10:00:01.000Z","type":"assistant","message":{"role":"model","parts":[{"text":"I should write it","thought":true},{"text":"On it."},{"functionCall":{"id":"call_1","name":"run_shell_command","args":{"command":"echo hi > out.txt","description":"Write a file"}}}]},"usageMetadata":{"promptTokenCount":1000,"cachedContentTokenCount":400,"candidatesTokenCount":5},"contextWindowSize":200000}`
	qwenDone      = `{"uuid":"r1","timestamp":"2026-12-01T10:00:02.000Z","type":"tool_result","message":{"role":"user","parts":[{"functionResponse":{"id":"call_1","name":"run_shell_command","response":{"output":"ok"}}}]},"toolCallResult":{"callId":"call_1","status":"success","executionStatus":"success"}}`
	qwenDenied    = `{"uuid":"r1","timestamp":"2026-12-01T10:00:02.000Z","type":"tool_result","message":{"role":"user","parts":[{"functionResponse":{"id":"call_1","name":"run_shell_command","response":{"error":"User did not allow tool call"}}}]},"toolCallResult":{"callId":"call_1","status":"cancelled","executionStatus":"not_started"}}`
	qwenStopped   = `{"uuid":"r1","timestamp":"2026-12-01T10:00:02.000Z","type":"tool_result","message":{"role":"user","parts":[{"functionResponse":{"id":"call_1","name":"run_shell_command","response":{"error":"User intentionally cancelled this tool call."}}}]},"toolCallResult":{"callId":"call_1","status":"cancelled","executionStatus":"cancelled"}}`
	qwenAsk       = `{"uuid":"a2","timestamp":"2026-12-01T10:00:03.000Z","type":"assistant","message":{"role":"model","parts":[{"functionCall":{"id":"call_2","name":"ask_user_question","args":{"questions":[{"question":"Pick a color","header":"Color","multiSelect":false,"options":[{"label":"Red","description":"warm"},{"label":"Blue","description":"cool"}]}]}}}]}}`
	qwenTitle     = `{"uuid":"s2","timestamp":"2026-12-01T10:00:04.000Z","type":"system","subtype":"custom_title","cwd":"/home/u/dev/app","systemPayload":{"customTitle":"My title","titleSource":"manual"}}`
	qwenNotice    = `{"uuid":"n1","type":"user","subtype":"notification","message":{"role":"user","parts":[{"text":"a task ended"}]},"systemPayload":{"displayText":"a task ended"}}`
	qwenSteer     = `{"uuid":"u2","timestamp":"2026-12-01T10:00:05.000Z","type":"user","subtype":"mid_turn_user_message","message":{"role":"user","parts":[{"text":"also this"}]}}`
)

// writeQwen puts a transcript where Qwen Code keeps them, in a config folder of its own.
func writeQwen(t *testing.T, id string, lines ...string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("QWEN_HOME", home)
	t.Setenv("QWEN_RUNTIME_DIR", "")
	t.Setenv("TETHER_PROJECTS_DIR", t.TempDir())
	path := filepath.Join(home, "projects", "-home-u-dev-app", "chats", id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestQwenChat(t *testing.T) {
	path := writeQwen(t, "0123abcd-0000-4000-8000-000000000001", qwenUser, qwenTelemetry, qwenCall, qwenDone, qwenNotice, qwenSteer)
	events, next, err := readChat(path, -1)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range events {
		kinds = append(kinds, e.K)
	}
	if want := []string{"user", "thinking", "text", "tool", "result", "user"}; !reflect.DeepEqual(kinds, want) {
		t.Fatalf("events = %v, want %v", kinds, want)
	}
	if e := events[0]; e.Text != "make a file" || e.ID != "" { // an id would offer to go back to it with /rewind
		t.Errorf("user = %+v", e)
	}
	if e := events[3]; e.Name != "Bash" || e.ID != "call_1" || e.Code != "echo hi > out.txt" || e.Lang != "bash" {
		t.Errorf("tool = %+v", e)
	}
	if e := events[4]; e.ID != "call_1" || e.Text != "ok" || e.Error {
		t.Errorf("result = %+v", e)
	}
	if info, _ := os.Stat(path); next != info.Size() { // offsets are the file's, not the translated lines'
		t.Errorf("next = %d, want %d", next, info.Size())
	}
	if u, _ := sessionUsage(path); u != (Usage{In: 600, CacheRead: 400, Out: 5}) {
		t.Errorf("usage = %+v", u)
	}
	if c := qwenContext(path); c == nil || c.Tokens != 1000 || c.Size != 200000 {
		t.Errorf("context = %+v", c)
	}
	if got := followTranscript(path); len(got) != 1 {
		t.Errorf("replies = %v, want one", got)
	}
}

// The card that asks to approve a plan leaves the plan itself to the chat.
func TestQwenPlan(t *testing.T) {
	path := writeQwen(t, "0123abcd-0000-4000-8000-000000000005", `{"uuid":"a1","timestamp":"2026-12-01T10:00:00.000Z","type":"assistant","message":{"role":"model","parts":[{"functionCall":{"id":"call_1","name":"exit_plan_mode","args":{"plan":"1. Test it"}}}]}}`)
	events, _, _ := readChat(path, -1)
	if len(events) != 2 || events[0].K != "text" || events[0].Text != "1. Test it" || events[1].Name != "ExitPlanMode" {
		t.Errorf("events = %+v", events)
	}
}

// An uploaded file goes in with an @, and Qwen Code adds what's in it to the message.
func TestQwenUpload(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	sent := "what is this " + filepath.Join(uploadsDir(), "qwen-app-1", "a.png")
	text, _ := json.Marshal(qwenMessage(sent))
	if !strings.Contains(string(text), " @"+uploadsDir()) {
		t.Errorf("sent as %s", text)
	}
	path := writeQwen(t, "0123abcd-0000-4000-8000-000000000004", `{"uuid":"u1","timestamp":"2026-12-01T10:00:00.000Z","type":"user","message":{"role":"user","parts":[{"text":`+string(text)+`},{"text":"\n--- Content from referenced files ---"},{"inlineData":{"data":"AAAA","mimeType":"image/png"}},{"text":"\n--- End of content ---"}]}}`)
	if events, _, _ := readChat(path, -1); len(events) != 1 || events[0].Text != sent {
		t.Errorf("shown as %+v", events)
	}
}

func TestQwenPastes(t *testing.T) {
	const stored = "look at this\n<clipboard-paste>\ncost: $1\nC:\\\\dir\n</clipboard-paste>\nEach block delimited by <clipboard-paste> markers in this message was pasted from the system clipboard, and so on."
	const want = "look at this\n<pasted_content id=\"\">\ncost: $1\nC:\\dir\n</pasted_content>"
	if got := qwenPastes(stored); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestQwenStopped(t *testing.T) {
	for _, c := range []struct {
		name, line string
		stopped    bool
	}{{"denied", qwenDenied, false}, {"stopped", qwenStopped, true}} {
		path := writeQwen(t, "0123abcd-0000-4000-8000-000000000002", qwenUser, qwenCall, c.line)
		events, _, _ := readChat(path, -1)
		if !slices.ContainsFunc(events, func(e ChatEvent) bool { return e.K == "result" && e.Error }) {
			t.Errorf("%s: no failed result in %+v", c.name, events)
		}
		if _, last := lastInterrupt(path); last != c.stopped {
			t.Errorf("%s: interrupted = %v, want %v", c.name, last, c.stopped)
		}
	}
}

func TestQwenTranscripts(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const id = "0123abcd-0000-4000-8000-000000000003"
	path := writeQwen(t, id, qwenUser, qwenCall, qwenAsk, qwenTitle)
	got, ok := transcripts.find(id)
	if !ok || !got.Qwen || got.Title != "My title" || got.Prompt != "make a file" || got.Cwd != "/home/u/dev/app" {
		t.Fatalf("find = %+v, %v", got, ok)
	}
	if list := transcripts.recent(recentWindow); len(list) != 1 || list[0].ID != id {
		t.Errorf("recent = %+v", list)
	}
	if got := newestTranscriptID("/home/u/dev/app", "qwen"); got != id {
		t.Errorf("newestTranscriptID = %q", got)
	}
	if ask, ok := pendingAsk(path); !ok || ask.ID != "call_2" || len(ask.Questions) != 1 || ask.Questions[0].Options[1].Label != "Blue" {
		t.Errorf("pendingAsk = %+v, %v", ask, ok)
	}
	hits := searchTranscripts("on it") // in the same record as a tool call
	if len(hits) != 1 || !hits[0].Qwen || hits[0].Role != "claude" {
		t.Errorf("search = %+v", hits)
	}
	if _, ok := transcripts.byPath(filepath.Join(filepath.Dir(filepath.Dir(path)), id+".jsonl")); ok {
		t.Error("a file outside chats/ was taken for a transcript")
	}
}

const qwenBoxScreen = `  ◆︎ Done.

  ────────────────────────────────────────────────────
  %s
  ───────────────── ⏸ Ask permissions (shift + tab to cycle) ──
  ~/dev/app · main`

func TestQwenBox(t *testing.T) {
	for line, want := range map[string]string{
		">   Type your message or @path/to/file": "",
		"*   Type your message or @path/to/file": "",
		"!   Type your message or @path/to/file": "",
		"> make a file \u200b":                   "make a file",
		">\n    second\n    third":               "…",
	} {
		lines := strings.Split(strings.Replace(qwenBoxScreen, "%s", line, 1), "\n")
		if _, got, ok := qwenBox(lines); !ok || got != want {
			t.Errorf("qwenBox(%q) = %q, %v", line, got, ok)
		}
	}
}

func TestQwenDraft(t *testing.T) {
	for line, want := range map[string]bool{
		"\x1b[38;2;137;180;250m> \x1b[39mrun it\x1b[4m \x1b[0m":                                           true,
		"\x1b[38;2;137;180;250m> \x1b[4m\x1b[39mr\x1b[0m\x1b[38;2;146;146;155mun the tests\x1b[39m":       false, // suggested
		"\x1b[38;2;137;180;250m> \x1b[4m\x1b[39m \x1b[0m\x1b[38;2;146;146;155m Type your message\x1b[39m": false,
	} {
		if got := qwenDraft(strings.Replace(qwenBoxScreen, "%s", line, 1)); got != want {
			t.Errorf("qwenDraft(%q) = %v", line, got)
		}
	}
}

func TestQwenPrompt(t *testing.T) {
	const approval = `  > make a file

  ? Shell echo hi > out.txt (Write a file) ←

     echo hi > out.txt

   Allow execution of: 'echo'?

   › 1. Yes, allow once
     2. Always allow run 'echo *' commands in this project
     3. No, suggest changes (esc)

  ⠏ Waiting for user confirmation...`
	scrolled := strings.ReplaceAll(approval, "\n", "  █\n") // with its scroll bar, also on the empty lines
	for _, screen := range []string{approval, scrolled, strings.ReplaceAll(scrolled, "█", "│")} {
		p, ok := qwenPrompt(strings.Split(screen, "\n"))
		if !ok || p.Question != "Allow execution of: 'echo'?" || len(p.Options) != 3 || p.Options[0].Label != "Yes, allow once" || !p.cancel || p.trust {
			t.Errorf("approval = %+v, %v", p, ok)
		}
	}

	const trust = `   ╭─────────────────────────────────────────────
   │
   │ Do you trust this folder?
   │ Trusting a folder allows Qwen Code to execute commands it suggests.
   │
   │ › 1. Trust folder (app)
   │   2. Trust parent folder (dev)
   │   3. Don't trust (esc)
   │
   ╰─────────────────────────────────────────────`
	p, ok := qwenPrompt(strings.Split(trust, "\n"))
	if !ok || !p.trust || len(p.Options) != 3 || p.Options[2].Label != "Don't trust (esc)" {
		t.Errorf("trust = %+v, %v", p, ok)
	}

	reply := strings.Replace(strings.Replace(qwenBoxScreen, "◆︎ Done.", "◆︎ Pick one:\n  1. this\n  2. that", 1), "%s", ">   Type your message", 1)
	if p, ok := qwenPrompt(strings.Split(reply, "\n")); ok {
		t.Errorf("a list in a reply was taken for a menu: %+v", p)
	}
}

// Three calls in one turn, with Qwen Code asking about the second. %s is its line, what it does and the question.
const qwenBatch = `  > do it all

  o Shell git status (Look)
%s

   › 1. Yes, allow once
     2. No, suggest changes (esc)

  ? WriteFile Writing to new.txt

  ⠏ Waiting for user confirmation...`

func TestQwenPromptTool(t *testing.T) {
	const (
		ask  = "\n\n   Allow execution of: 'git'?"
		edit = "\n\n   Apply this change?"
	)
	call := func(id, name, input string) ChatEvent { return toolEvent(id, name, json.RawMessage(input)) }
	long := strings.Repeat("echo some words\n", 20) + "touch last"
	quoted, _ := json.Marshal(map[string]string{"command": long})
	calls := []ChatEvent{
		call("new", "Write", `{"file_path":"/a/new.txt","content":"- one\ntwo"}`), // the hook's: the last of the turn
		call("status", "Bash", `{"command":"git status"}`),
		call("push", "Bash", `{"command":"git push --force"}`),
		call("pushes", "Bash", `{"command":"git push --force && git push --tags"}`),
		call("a", "Edit", `{"file_path":"/a/a.txt","old_string":"beta","new_string":"BETA two"}`),
		call("b", "Edit", `{"file_path":"/a/b.txt","old_string":"beta","new_string":"BETA two"}`),
		call("b2", "Edit", `{"file_path":"/a/b.txt","old_string":"elt","new_string":"ELT"}`),
		call("long", "Bash", string(quoted)),
		call("plan", "ExitPlanMode", `{"plan":"Do it"}`),
	}
	const head = "echo some words\n     echo some words"
	keys := map[string]bool{}
	for _, c := range []struct{ screen, want, body string }{
		{"  ? Shell git push --force (Push) ←\n\n     git push --force" + ask, "push", ""},
		{"  ? Shell git push --force && git push --tags          ←\n    (Push)\n\n     git push --force &&\n     git push --tags" + ask, "pushes", ""},
		{"  ? Shell git push --mirror (Push) ←\n\n     git push --mirror" + ask, "", "Shell git push --mirror (Push)\n\ngit push --mirror"},
		{"  ? Edit a.txt ←\n\n   1   alpha\n   2 - beta\n   2 + BETA two\n   3   delta" + edit, "a", ""},
		{"  ? Edit b.txt ←\n\n   1   alpha\n   2 - beta\n   2 + BETA two\n   3   delta" + edit, "b", ""},
		{"  ? Edit b.txt ←\n\n   2   BETA two\n   3 - delta\n   3 + dELTa" + edit, "b2", ""},
		{"  ? Edit b.txt ←\n\n   2   beta\n   3 - gamma" + edit, "", "Edit b.txt\n\n2   beta\n3 - gamma"},
		{"  ? WriteFile Writing to new.txt ←\n\n   1 - one\n   2 two" + edit, "new", ""},
		{"  ? ExitPlanMode Plan: ←\n\n     Do it\n\n   Would you like to proceed?", "plan", ""},
		{"  ? Shell " + head + " ←\n\n     " + head + "\n     ... last 19 lines hidden ..." + ask, "long", ""},
		{"    echo some words\n    touch last (Many)\n\n     " + head + "\n     ... last 19 lines hidden ..." + ask, "long", ""},                                                          // its line is above the pane
		{"  ? Shell rm -rf x (Tidy) ←\n\n     rm -rf x\n     ? Shell git status ←\n\n     git status" + ask, "", "Shell rm -rf x (Tidy)\n\nrm -rf x\n? Shell git status ←\n\ngit status"}, // a command that looks like the menu of another
		{"←\n\n     git status --short" + ask, "", "> do it all\n\n  o Shell git status (Look)\n←\n\n     git status --short"},
		{"  ? WebFetch Fetching https://example.com ←\n\n     Fetch https://example.com\n\n   Do you want to proceed?", "", "WebFetch Fetching https://example.com\n\nFetch https://example.com"},
	} {
		p, ok := qwenPrompt(strings.Split(strings.Replace(qwenBatch, "%s", c.screen, 1), "\n"))
		if !ok || p.after != 1 {
			t.Fatalf("no menu, or not one more call: %+v in\n%s", p, c.screen)
		}
		got := ""
		if tool := promptTool(p, "", &calls[0]); tool != nil && tool.ID != "new" {
			t.Errorf("the hook's call was taken for %q", c.screen)
		}
		if tool := qwenPromptTool(p, calls); tool != nil {
			got = tool.ID
		}
		if got != c.want || c.body != "" && p.Body != c.body {
			t.Errorf("call = %q, want %q, body %q for\n%s", got, c.want, p.Body, c.screen)
		}
		keys[p.key()] = true
	}
	if len(keys) != 14 {
		t.Errorf("%d keys for 14 prompts", len(keys))
	}
	again := strings.Replace(qwenBatch, "%s", "  ? Shell ls (List) ←\n\n     ls"+ask, 1)
	first, _ := qwenPrompt(strings.Split(again, "\n"))
	second, _ := qwenPrompt(strings.Split(strings.Replace(again, "  ? WriteFile", "  o WriteFile", 1), "\n"))
	if first.key() == second.key() {
		t.Error("the same command twice in a turn has one key")
	}
}

func TestQwenMessage(t *testing.T) {
	for text, want := range map[string]string{
		"read @a.txt":                               "read @a.txt ",
		`read @my\ old\ notes.txt`:                  `read @my\ old\ notes.txt `,
		"read @a.txt now":                           "read @a.txt now",
		"mail me@example.com":                       "mail me@example.com",
		"see " + uploadsDir() + "/qwen-app-1/a.png": "see @" + uploadsDir() + "/qwen-app-1/a.png ",
	} {
		if got := qwenMessage(text); got != want {
			t.Errorf("qwenMessage(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestQwenOneShot(t *testing.T) {
	for args, want := range map[string]bool{
		"": false, "--yolo": false, "-c": false, "--model x": false, "--model=x -y": false, "--resume 0123 --yolo": false, "-i hello": false,
		"mcp list": true, "fix": true, "--yolo fix": true, "--model x fix": true, "--model=x fix": true, "-p fix": true, "--prompt=fix": true, "--version": true,
	} {
		if got := qwenOneShot(strings.Fields(args)); got != want {
			t.Errorf("qwenOneShot(%q) = %v", args, got)
		}
	}
}

func TestQwenActivity(t *testing.T) {
	for line, want := range map[string]string{
		"  .. (5s · esc to cancel)":                                "Working… (5s)",
		"  .. (5s · esc to cancel)        █":                       "Working… (5s)",
		"  ⠋ Reading files (1m 12s · ↑ 16 tokens · esc to cancel)": "Reading files (1m 12s)",
		"  ⠏ Waiting for user confirmation...":                     "",
	} {
		if got := qwenActivity([]string{line, "  ────────────"}); got != want {
			t.Errorf("qwenActivity(%q) = %q, want %q", line, got, want)
		}
	}
}

func TestQwenAnswerKeys(t *testing.T) {
	var single, multi Question
	json.Unmarshal([]byte(`{"question":"Color","options":[{"label":"Red"},{"label":"Blue"}]}`), &single)
	json.Unmarshal([]byte(`{"question":"Pets","multiSelect":true,"options":[{"label":"Cat"},{"label":"Dog"},{"label":"Fish"}]}`), &multi)
	for _, c := range []struct {
		qs   []Question
		ans  []Answer
		want []string
	}{
		{[]Question{single}, []Answer{{Choices: []int{2}}}, []string{"2"}},
		{[]Question{single}, []Answer{{Text: "Green"}}, []string{"3", "lit:Green", "Enter"}},
		{[]Question{multi}, []Answer{{Choices: []int{3, 1}}}, []string{"Space", "Down", "Down", "Space", "Enter"}},
		{[]Question{multi}, []Answer{{Text: "Bird"}}, []string{"Down", "Down", "Down", "lit:Bird", "Enter"}},
		{[]Question{single, multi}, []Answer{{Choices: []int{1}}, {Choices: []int{2}}}, []string{"1", "Down", "Space", "Down", "Enter", "Enter"}},
	} {
		if got, err := sessionAnswerKeys("qwen-app-1", c.qs, c.ans); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("keys for %+v = %v, %v, want %v", c.ans, got, err, c.want)
		}
	}
	if _, err := qwenAnswerKeys([]Question{single}, []Answer{{Choices: []int{4}}}); err == nil {
		t.Error("an option that isn't there was accepted")
	}
}

func TestQwenDefaults(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	system := filepath.Join(t.TempDir(), "system-defaults.json")
	if err := os.WriteFile(system, []byte(`{"ui":{"theme":"x"},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"theirs"}]}]},"context":{"includeDirectories":["/srv/docs"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(qwenDefaultsEnv, system)
	path, err := writeQwenDefaults("qwen-app-1")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if missing, err := missingHooks(data); err != nil || len(missing) > 0 {
		t.Errorf("missing %v, %v", missing, err)
	}
	for _, want := range []string{`"theirs"`, `"theme": "x"`, `"/srv/docs"`, filepath.Join(uploadsDir(), "qwen-app-1")} {
		if !strings.Contains(string(data), want) {
			t.Errorf("no %s in %s", want, data)
		}
	}
	t.Setenv(qwenDefaultsEnv, path) // tether started in a tether session: the hooks aren't added to themselves
	path, _ = writeQwenDefaults("qwen-app-2")
	if data, _ = os.ReadFile(path); strings.Count(string(data), " hook\"") != len(hookEvents) || strings.Contains(string(data), "qwen-app-1") {
		t.Errorf("the other session's settings were added: %s", data)
	}
}

func TestClaudeOnly(t *testing.T) {
	passed := false
	h := claudeOnly(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Name, Label string }
		passed = readJSON(w, r, &req) && req.Label == "x"
	})
	if w := postJSON(h, `{"name":"qwen-app-1","label":"x"}`); w.Code != http.StatusConflict || passed {
		t.Errorf("qwen: %d, passed on: %v", w.Code, passed)
	}
	if postJSON(h, `{"name":"claude-app-1","label":"x"}`); !passed {
		t.Error("claude: the body didn't get through")
	}
	w := httptest.NewRecorder()
	if h(w, httptest.NewRequest("GET", "/api/models?name=qwen-app-1", nil)); w.Code != http.StatusConflict {
		t.Errorf("GET: %d", w.Code)
	}
}
