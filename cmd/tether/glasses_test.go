// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/glasses_test.go

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestGlassesListen(t *testing.T) {
	for addr, ok := range map[string]bool{
		"127.0.0.1:3457": true, "[::1]:3457": true, "100.101.102.103:3457": true, "[fd7a:115c:a1e0::1]:3457": true,
		"0.0.0.0:3457": false, "192.168.1.5:3457": false, "[::]:3457": false, "100.128.0.1:3457": false, "8.8.8.8:3457": false,
		"127.0.0.1": false, "localhost:3457": false, "127.0.0.1:0": false, ":3457": false, "": false,
	} {
		if err := checkGlassesListen(addr); (err == nil) != ok {
			t.Errorf("checkGlassesListen(%q) = %v", addr, err)
		}
	}
	ips := func(s ...string) (out []netip.Addr) {
		for _, a := range s {
			out = append(out, netip.MustParseAddr(a))
		}
		return out
	}
	for _, c := range []struct {
		name string
		ips  []netip.Addr
		want string
	}{
		{"tailscale0", ips("100.101.102.103"), "100.101.102.103"},
		{"utun4", ips("fe80::1", "100.101.102.103", "fd7a:115c:a1e0::1"), "100.101.102.103"},
		{"eth0", ips("100.70.1.2"), ""}, // a provider's network can use the same range
		{"tailscale0", ips("fd7a:115c:a1e0::1"), ""},
		{"eth0", ips("192.168.1.5"), ""},
	} {
		if ip, ok := tailscaleAddr(c.name, c.ips); ok != (c.want != "") || ok && ip.String() != c.want {
			t.Errorf("tailscaleAddr(%s, %v) = %v, want %q", c.name, c.ips, ip, c.want)
		}
	}
}

func TestPairing(t *testing.T) {
	if got := pairingURL("http://100.1.2.3:3457", "abc", "Ann's Mac & co"); got != "http://100.1.2.3:3457/?token=abc&name=Ann%27s%20Mac%20%26%20co" {
		t.Error(got)
	}
	if got := pairingURL("http://h:1/", "abc", " "); got != "http://h:1/?token=abc" {
		t.Error(got)
	}
	if got := pairingURL("http://h:1", "abc", strings.Repeat("é", 40)); strings.Count(got, "%C3%A9") != 30 {
		t.Error(got)
	}
	code, err := qrText(pairingURL("http://100.101.102.103:3457", strings.Repeat("a", 32), strings.Repeat("n", 30)))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(code), "\n"); len([]rune(lines[0])) > 80 || len(lines) > 24+2 {
		t.Errorf("too big for a terminal: %d lines", len(lines))
	}
}

func TestGlassesAnswers(t *testing.T) {
	var one, two []Question
	json.Unmarshal([]byte(`[{"question":"Colour?","header":"C","options":[{"label":"Red"},{"label":"Blue, dark"}]}]`), &one)
	json.Unmarshal([]byte(`[{"question":"Colour?","header":"C","options":[{"label":"Red"},{"label":"Blue"}]},{"question":"Tools?","header":"T","multiSelect":true,"options":[{"label":"Saw"},{"label":"Axe"}]}]`), &two)
	for _, c := range []struct {
		qs   []Question
		in   string
		want []Answer
		err  bool
	}{
		{one, `Red`, []Answer{{Choices: []int{1}}}, false},
		{one, `red`, []Answer{{Choices: []int{1}}}, false}, // spoken
		{one, `{"Colour?":"Blue, dark"}`, []Answer{{Choices: []int{2}}}, false},
		{one, `{"C":"Green"}`, []Answer{{Text: "Green"}}, false},
		{one, `{"Colour?":["Red"]}`, []Answer{{Choices: []int{1}}}, false},
		{one, `42`, []Answer{{Text: "42"}}, false},
		{one, `skip`, nil, false},
		{one, `"skip"`, nil, false},
		{one, `{}`, nil, false},
		{two, `{"Colour?":"Blue","Tools?":"Saw, Axe"}`, []Answer{{Choices: []int{2}}, {Choices: []int{1, 2}}}, false},
		{two, `{"Colour?":"Blue","T":["Axe"]}`, []Answer{{Choices: []int{2}}, {Choices: []int{2}}}, false},
		{two, `{"Colour?":"Blue","T":"Saw and a hammer"}`, []Answer{{Choices: []int{2}}, {Text: "Saw and a hammer"}}, false},
		{two, `{"Colour?":"Blue"}`, nil, true},
	} {
		got, said, err := glassesAnswers(c.qs, c.in)
		if (err != nil) != c.err || !reflect.DeepEqual(got, c.want) || got != nil && len(said) != len(c.qs) {
			t.Errorf("glassesAnswers(%s) = %v %v %v, want %v", c.in, got, said, err, c.want)
		}
	}
}

func TestGlassesMenu(t *testing.T) {
	menu := func(labels ...string) Prompt {
		p := Prompt{Title: "Bash command", Question: "Do you want to proceed?", Body: "╌╌╌\n  1 one\n╌╌╌"}
		for i, l := range labels {
			p.Options = append(p.Options, PromptOption{N: i + 1, Label: l})
		}
		return p
	}
	for _, c := range []struct {
		labels []string
		want   map[string]int
	}{
		{[]string{"Yes", "No"}, map[string]int{"allow": 1, "deny": 2}},
		{[]string{"Yes", "Yes, and don’t ask again for: npm run *", "No"}, map[string]int{"allow": 1, "deny": 3}},
		{[]string{"Yes", "Yes, allow all edits during this session (shift+tab)", "No, and tell Claude what to do differently (esc)"}, map[string]int{"allow": 1, "deny": 3}},
		{[]string{"Yes", "Yes, and switch to accept edits for this session (shift+tab)", "No"}, map[string]int{"allow": 1, "deny": 3}},
		{[]string{"Yes, auto-accept edits", "Yes, manually approve edits", "Tell Claude what to change"}, nil},
		{[]string{"No, exit", "Yes, I trust this folder"}, nil},
		{[]string{"Yes", "Yes", "No"}, nil},
		{[]string{"Yes", "Maybe", "No"}, nil},
		{[]string{"Yes", "Yes, and don't ask again"}, nil},
	} {
		ask := glassesMenu(menu(c.labels...))
		if !maps.Equal(ask.keys, c.want) {
			t.Errorf("%q = %v, want %v", c.labels, ask.keys, c.want)
		}
		if kind := map[bool]string{true: "permission_request", false: "user_question"}[c.want != nil]; ask.msg["type"] != kind {
			t.Errorf("%q is a %v", c.labels, ask.msg["type"])
		}
	}
	if options := glassesMenu(menu("Yes", "Yes, and don’t ask again for: npm run *", "No")).msg["options"].([]any); len(options) != 2 {
		t.Errorf("a yes for good is offered: %v", options)
	}
	if got := glassesMenu(menu("Yes", "No")).msg["detail"]; got != "1 one" {
		t.Errorf("detail = %q", got)
	}
	if a, b := glassesMenu(menu("Yes", "No")).id, glassesMenu(menu("Yes", "Yes, and don't ask again", "No")).id; a == b {
		t.Error("two menus have the same ID")
	}

	plan := menu("Yes, auto-accept edits", "Yes, manually approve edits", "Tell Claude what to change")
	code, _ := json.MarshalIndent(map[string]string{"plan": "1. a \"shed\"\n" + strings.Repeat("é\n", 900)}, "", "  ")
	for _, c := range []string{string(code), clip(string(code), chatInputMax), clip(string(code), chatInputMax+1)} {
		plan.Tool = &ChatEvent{Name: "ExitPlanMode", ID: "t", Code: c}
		ask := glassesMenu(plan)
		if ask.typed != 3 || !strings.HasPrefix(ask.context, "1. a \"shed\"\né\né") || !strings.HasSuffix(ask.context, "…\n\n(Tether has more choices.)") {
			t.Errorf("plan = %d %q", ask.typed, ask.context)
		}
		if o := ask.questions[0].Options; !slices.Equal(ask.picks, []int{2, 3}) || len(o) != 2 || o[0].Label != "Yes, manually approve edits" {
			t.Errorf("plan offers %v %v", ask.picks, o)
		}
	}

	// a command that isn't all there says so before anything else
	run := menu("Yes", "No")
	for code, cut := range map[string]bool{"ls": false, strings.Repeat("a ", glassesContext): true, "read by tether as far as this…": true} {
		run.Tool = &ChatEvent{Name: "Bash", ID: "t", Code: code}
		if got := glassesMenu(run).msg["detail"].(string); strings.HasPrefix(got, glassesCut) != cut {
			t.Errorf("cut %v: %.80q", cut, got)
		}
	}
	run.Tool = &ChatEvent{Name: "Bash", ID: "t", Code: "ls" + strings.Repeat("\n", 900) + "rm x"}
	if got := glassesMenu(run).msg["detail"]; got != "ls ⋯ rm x" {
		t.Errorf("a gap = %.80q", got)
	}
}

// Nothing the glasses get has a password, the user's name or what a command said in it.
func TestGlassesLeak(t *testing.T) {
	t.Setenv("HOME", "/home/ann")
	secret := "ghp_" + strings.Repeat("aB3dE6gH9", 5)
	text := "see /home/ann/x with " + secret
	f := newGlassesFeed("claude-x-1", "claude-x-1")
	for _, e := range []ChatEvent{{K: "user", Text: text}, {K: "text", Text: text}, {K: "tool", ID: "t1", Name: "Bash", Summary: text, Code: text}, {K: "result", ID: "t1", Text: "what it said"}, {K: "tool", ID: "t2", Name: "Read", File: "/home/ann/deep/down/x.go"}, {K: "result", ID: "t2", Text: "what it said"}, {K: "text", Text: text, Error: true}} {
		f.tell(e)
	}
	var qs []Question
	json.Unmarshal([]byte(`[{"question":"`+text+`","header":"`+text+`","options":[{"label":"`+text+`","description":"`+text+`"},{"label":"B"}]}]`), &qs)
	ask := glassesQuestions(ChatEvent{ID: "q", Questions: qs})
	answers, said, err := glassesAnswers(ask.questions, ask.msg["questions"].([]any)[0].(map[string]any)["options"].([]any)[0].(map[string]string)["label"])
	if err != nil || !reflect.DeepEqual(answers, []Answer{{Choices: []int{1}}}) {
		t.Errorf("a cleaned option can't be picked: %v %v", answers, err)
	}
	if qs[0].Options[0].Label != text {
		t.Error("the question itself was changed")
	}
	asks := []*glassesAsk{ask}
	for _, labels := range [][]string{{"Yes", "No"}, {text, "B"}} {
		p := Prompt{Title: text, Question: text, Body: text}
		for i, l := range labels {
			p.Options = append(p.Options, PromptOption{N: i + 1, Label: l})
		}
		asks = append(asks, glassesMenu(p))
		p.Tool = &ChatEvent{ID: "t3", Name: "Bash", Summary: text, Code: text}
		asks = append(asks, glassesMenu(p))
	}
	for _, a := range asks {
		f.waiting = a
		f.say(a.context)
		f.publish(a.msg)
		f.settle("allowed", said)
	}
	f.end()
	var all strings.Builder
	for _, m := range f.log {
		all.Write(m.frame())
	}
	for _, leak := range []string{secret, "/home/ann", "what it said", "deep"} {
		if strings.Contains(all.String(), leak) {
			t.Errorf("%q got out: %s", leak, all.String())
		}
	}
	if n := strings.Count(all.String(), "see ~/x with [hidden]"); n < 20 {
		t.Errorf("only %d texts are left", n)
	}
}

func TestPrivate(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const a, b, chat, next = "claude-x-1", "claude-x-2", "11111111-2222-3333-4444-555555555555", "21111111-2222-3333-4444-555555555555"
	check := func(what, name string, want bool) {
		t.Helper()
		if isPrivate(name) != want {
			t.Errorf("%s: private = %v", what, !want)
		}
	}
	check("at first", a, false)
	keepPrivate(a, chat)
	check("nothing to keep", a, false)
	setPrivate(a, chat, true)
	check("made private", a, true)
	check("another session", b, false)
	keepPrivate(b, chat)
	check("resumed", b, true)
	keepPrivate(a, next) // after /clear
	setPrivate(a, next, false)
	check("no longer", a, false)
	keepPrivate(a, next)
	check("and it stays so", a, false)

	// the marks of sessions go with them, the chats' stay
	old := time.Now().Add(-time.Minute)
	os.Chtimes(filepath.Join(privateDir(), b), old, old)
	reapStates(nil, nil)
	check("ended", b, false)
	keepPrivate("claude-x-3", chat)
	check("resumed later", "claude-x-3", true)

	for _, c := range [][4]string{
		{a + " finished", "All done in secret.go", "A private session finished", "Open Tether to read it."},
		{a + " needs you", "Run secret?", "A private session needs you", "Open Tether to read it."},
		{"tether is back online", "Reconnected after 5m.", "tether is back online", "Reconnected after 5m."},
	} {
		if title, body := privateAlert(a, c[0], c[1]); title != c[2] || body != c[3] {
			t.Errorf("%s = %s: %s", c[0], title, body)
		}
	}

	f := newGlassesFeed(a, "private-1")
	for _, e := range []ChatEvent{{K: "user", Text: "secret"}, {K: "thinking"}, {K: "tool", ID: "t1", Name: "Secret", Summary: "secret"}, {K: "result", ID: "t1", Text: "secret"}, {K: "text", Text: "secret"}} {
		f.tell(e)
	}
	f.end()
	out := ""
	for _, m := range f.log {
		out += string(m.frame())
	}
	if strings.Contains(strings.ToLower(out), "secret") || strings.Contains(out, a) || !strings.Contains(out, `"text":"Claude has finished. Read and answer it in Tether"`) {
		t.Errorf("a private turn = %s", out)
	}
}

func TestGlassesFeed(t *testing.T) {
	f := newGlassesFeed("claude-x-1", "claude-x-1")
	first := f.seq
	kinds := func(ms []glassesMsg) string {
		var out []string
		for _, m := range ms {
			k := m["type"].(string)
			if s, ok := m["state"].(string); ok {
				k = s
			}
			out = append(out, k)
		}
		return strings.Join(out, " ")
	}
	for _, e := range []ChatEvent{{K: "user", Text: "hi"}, {K: "tool", ID: "t1", Name: "Bash", Summary: "List", Code: "ls"}, {K: "result", ID: "t1", Text: "a b"}, {K: "result", ID: "gone"}, {K: "text", Text: "Two files."}} {
		f.tell(e)
	}
	f.end()
	if got := kinds(f.after(0)); got != "busy user_prompt tool_start tool_end text_start text_delta text_end result idle" {
		t.Fatalf("a turn = %s", got)
	}
	if r := f.log[len(f.log)-2]; r["success"] != true || r["text"] != "Two files." || r["id"] != first+8 {
		t.Errorf("result = %v", r)
	}
	if got := kinds(f.after(first + 7)); got != "result idle" {
		t.Errorf("after = %s", got)
	}
	f.begin() // a slash command
	f.end()
	if got := kinds(f.after(first + 9)); got != "busy idle" {
		t.Errorf("nothing said = %s", got)
	}

	// an open request outlasts the log, and only it can be answered, once
	f.begin()
	f.waiting = glassesMenu(Prompt{Question: "Go?", Options: []PromptOption{{N: 1, Label: "Yes"}, {N: 2, Label: "No"}}})
	f.publish(f.waiting.msg)
	id, _ := json.Marshal(f.waiting.id)
	f.active = 0
	for range glassesKept + 10 {
		f.publish(glassesMsg{"type": "text_delta", "text": "x"})
	}
	if ms := f.after(0); len(ms) != glassesKept+1 || ms[0]["type"] != "permission_request" || f.state() != "awaiting" {
		t.Errorf("kept %d, the first %v, state %s", len(ms), ms[0]["type"], f.state())
	}
	if _, err := f.answer("permission_request", json.RawMessage(`"other"`)); err == nil {
		t.Error("another request was answered")
	}
	if _, err := f.answer("user_question", id); err == nil {
		t.Error("a permission was answered as a question")
	}
	ask, err := f.answer("permission_request", id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.answer("permission_request", nil); err == nil {
		t.Error("answered twice")
	}
	f.answered(ask, "", nil)
	if f.state() != "awaiting" {
		t.Error("a failed answer closed it")
	}
	f.answer("permission_request", nil)
	f.answered(ask, "allowed", nil)
	if m := f.log[len(f.log)-1]; m["decision"] != "allowed" || f.state() != "busy" {
		t.Errorf("answered = %v, %s", m, f.state())
	}

	// a running turn is kept whole, and a stream that falls behind is dropped
	f.end()
	f.begin()
	for range glassesKept + 50 {
		f.publish(glassesMsg{"type": "text_delta", "text": "x"})
	}
	if got := len(f.after(0)); got != glassesKept+51 {
		t.Errorf("a long turn kept %d", got)
	}
	slow, fine := f.subscribe(false), f.subscribe(true)
	f.publish(glassesMsg{"type": "text_delta", "text": strings.Repeat("x", glassesBehind-200)})
	f.take(fine)
	f.publish(glassesMsg{"type": "text_delta", "text": strings.Repeat("x", 300)})
	if _, open := f.take(slow); open {
		t.Error("a stream that fell behind is still open")
	}
	if data, open := f.take(fine); !open || !strings.HasPrefix(string(data), fmt.Sprintf("id: %d\ndata: {", f.seq)) || !strings.HasSuffix(string(data), "}\n\n") {
		t.Errorf("stream = %v %.60q", open, data)
	}
}

// TestGlassesServer turns glasses on and off in a running server, and follows a session over the API.
func TestGlassesServer(t *testing.T) {
	t.Setenv("TETHER_TMUX_SOCKET", "tether-gotest-glasses")
	t.Setenv("TMUX_TMPDIR", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	defer tmux("kill-server")
	root, _ := filepath.EvalSymlinks(t.TempDir())
	shed := filepath.Join(root, "shed")
	os.Mkdir(shed, 0o700)
	name, err := newSession(shed, []string{"sleep", "60"})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(config, "projects", "p", "11111111-2222-3333-4444-555555555555.jsonl")
	os.MkdirAll(filepath.Dir(path), 0o700)
	say := func(lines ...string) {
		f, _ := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		defer f.Close()
		fmt.Fprintln(f, strings.Join(lines, "\n"))
	}
	turn := func(ask, reply string) []string {
		at := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
		return []string{
			`{"type":"user","timestamp":"` + at + `","message":{"content":"` + ask + `"}}`,
			`{"type":"assistant","timestamp":"` + at + `","message":{"content":[{"type":"text","text":"` + reply + `"}]}}`,
		}
	}
	say(turn("before", "earlier reply")...)
	writeState(name, HookState{State: "idle", Event: "Stop", Transcript: path})

	free, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := free.Addr().String()
	free.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	started := ""
	s := &server{claude: []string{"claude"}, newRoot: root, root: ctx, startFn: func(dir string, argv []string) (string, error) {
		started = strings.Join(append([]string{dir}, argv...), " ")
		return name, nil
	}}
	writeAtomic(glassesConfigPath(), []byte("GLASSES_TOKEN=secret\nGLASSES_LISTEN="+addr+"\n"))
	go func() { s.runGlasses(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	if !glassesAnswer(addr, 5*time.Second) {
		t.Fatal("not listening")
	}

	call := func(method, path, token, body string) (int, string, http.Header) {
		r, _ := http.NewRequest(method, "http://"+addr+path, strings.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if strings.HasPrefix(path, "/evil") {
			r.Host, r.URL.Path = "evil.example", "/health"
		}
		resp, err := http.DefaultTransport.RoundTrip(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b), resp.Header
	}
	id := "sessionId=" + name
	for _, c := range []struct {
		method, path, token, body string
		code                      int
		want                      string
	}{
		{"GET", "/health", "", "", 200, `{"status":"ok"}`},
		{"GET", "/evil", "", "", 403, "unknown_host"},
		{"GET", "/api/providers", "", "", 401, `"code":"auth_failed"`},
		{"GET", "/api/providers", "wrong", "", 401, `"code":"auth_failed"`},
		{"GET", "/api/providers?token=secret", "wrong", "", 401, "auth_failed"}, // the header counts
		{"GET", "/api/providers?token=secret&token=secret", "", "", 401, "auth_failed"},
		{"GET", "/api/providers?token=secret", "", "", 200, `"id":"claude"`},
		{"GET", "/api/providers", "secret", "", 200, `"preferredProvider":"claude"`},
		{"GET", "/api/nope", "secret", "", 404, `"code":"not_found"`},
		{"POST", "/api/sessions", "secret", "{}", 405, `{"error":"Method not allowed"}`},
		{"GET", "/api/sessions", "secret", "", 200, `"id":"` + name + `"`},
		{"GET", "/api/sessions?limit=0", "secret", "", 200, `{"sessions":[]}`},
		{"GET", "/api/sessions?limit=x", "secret", "", 400, "nonnegative integer"},
		{"GET", "/api/sessions?limit=1&limit=2", "secret", "", 400, "Duplicate limit"},
		{"GET", "/api/sessions?provider=codex", "secret", "", 400, "Supported providers"},
		{"GET", "/api/sessions?cwd=/elsewhere", "secret", "", 200, `{"sessions":[]}`},
		{"GET", "/api/sessions", "secret", "", 200, `"cwd":"/shed"`},
		{"GET", "/api/sessions?cwd=/shed", "secret", "", 200, `"title":"shed: `},
		{"GET", "/api/sessions/" + name + "/history", "secret", "", 200, `{"history":[{"role":"user","text":"before"},{"role":"assistant","text":"earlier reply"}]}`},
		{"GET", "/api/sessions/" + name + "/history?limit=1", "secret", "", 200, `{"history":[{"role":"assistant","text":"earlier reply"}]}`},
		{"GET", "/api/sessions/claude-no-1/history", "secret", "", 200, `"error":"Session not found"`},
		{"GET", "/api/status", "secret", "", 400, "sessionId"},
		{"GET", "/api/status?sessionId=claude-no-1", "secret", "", 404, "Session not found"},
		{"GET", "/api/status?" + id, "secret", "", 200, `"state":"idle"`},
		{"GET", "/api/messages?" + id, "secret", "", 200, `"messages":[]`}, // what was said before is in the history
		{"POST", "/api/interrupt", "secret", `{"sessionId":"` + name + `"}`, 200, `{"ok":true}`},
		{"POST", "/api/permission-response", "secret", `{"sessionId":"` + name + `","decision":"allow"}`, 409, "No matching"},
		{"POST", "/api/question-response", "secret", `{"sessionId":"` + name + `","answer":"x","requestId":3}`, 409, "No matching"},
		{"POST", "/api/prompt", "secret", `{"text":" "}`, 400, "text must be"},
		{"POST", "/api/prompt", "secret", `{"text":`, 400, "Invalid JSON"},
		{"POST", "/api/prompt", "secret", ``, 415, "application/json"},
		{"POST", "/api/prompt", "secret", `{"text":"` + strings.Repeat("x", glassesBody) + `"}`, 413, "1 MiB"},
		{"POST", "/api/prompt", "secret", `{"text":"x","cwd":"/usr/bin"}`, 400, "inside"},
		{"POST", "/api/prompt", "secret", `{"text":"x","cwd":"/gone"}`, 400, "no such directory"},
		{"POST", "/api/prompt", "secret", `{"text":" !ls"}`, 400, "can't be run"},
		{"POST", "/api/prompt", "secret", `{"text":"\u001b\u0000 !ls"}`, 400, "can't be run"},
		{"POST", "/api/prompt", "secret", `{"text":"\u0000"}`, 400, "text must be"},
		{"GET", "/api/providers", "secret", "", 200, `"hostName":"Tether"`},
	} {
		code, body, h := call(c.method, c.path, c.token, c.body)
		if code != c.code || !strings.Contains(body, c.want) || h.Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s = %d %.200s, want %d %s", c.method, c.path, code, body, c.code, c.want)
		}
		if h.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s lets other sites read it", c.path)
		}
	}

	// a turn as it happens
	resp, err := http.Get("http://" + addr + "/api/events?needReplay=true&token=secret&" + id)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines := bufio.NewScanner(resp.Body)
	until := func(want string) string {
		got := ""
		for lines.Scan() {
			got += lines.Text() + "\n"
			if strings.Contains(lines.Text(), want) {
				return got
			}
		}
		t.Fatalf("the stream ended before %s: %s", want, got)
		return ""
	}
	until(":ok")
	writeState(name, HookState{State: "working", Event: "UserPromptSubmit", Transcript: path})
	say(turn("and now", "later reply")...)
	until(`"text":"later reply"`)
	time.Sleep(10 * time.Millisecond)
	writeState(name, HookState{State: "idle", Event: "Stop", Transcript: path})
	if got := until(`"state":"idle"`); strings.Count(got, `"type":"result"`) != 1 || !strings.Contains(got, `"success":true`) || strings.Contains(got, "earlier reply") {
		t.Errorf("the end of the turn = %s", got)
	}

	// a new session gets the message as an argument, whatever it starts with
	if code, body, _ := call("POST", "/api/prompt", "secret", `{"text":"--help me"}`); code != 202 || !strings.Contains(body, `"sessionId":"`+name+`"`) || started != shed+" claude -- --help me" {
		t.Errorf("new session = %d %s, started %q", code, body, started)
	}

	// the folder the app was given goes back to where it came from
	started = ""
	if code, body, _ := call("POST", "/api/prompt", "secret", `{"text":"hi","cwd":"/shed"}`); code != 202 || started != shed+" claude -- hi" {
		t.Errorf("new session in a folder = %d %s, started %q", code, body, started)
	}

	// made private, the session gets another ID, ends its stream and says nothing of itself
	setPrivate(name, "", true)
	s.forgetLive()
	if got := until(`"type":"error"`); !strings.Contains(got, "made private") {
		t.Errorf("made private = %s", got)
	}
	for lines.Scan() {
	}
	_, body, _ := call("GET", "/api/sessions", "secret", "")
	var list struct{ Sessions []map[string]string }
	json.Unmarshal([]byte(body), &list)
	if len(list.Sessions) != 1 || strings.Contains(body, "shed") || strings.Contains(body, "before") || list.Sessions[0]["title"] != "Private session" {
		t.Fatalf("a private session is listed as %s", body)
	}
	hidden := list.Sessions[0]["id"]
	if code, _, _ := call("GET", "/api/status?"+id, "secret", ""); code != 404 {
		t.Errorf("a private session still has its name: %d", code)
	}
	if code, body, _ := call("GET", "/api/status?sessionId="+hidden, "secret", ""); code != 200 || !strings.Contains(body, hidden) || strings.Contains(body, name) {
		t.Errorf("status = %d %s", code, body)
	}
	if _, body, _ := call("GET", "/api/sessions/"+hidden+"/history", "secret", ""); strings.Contains(body, "reply") || !strings.Contains(body, "Read and answer it in Tether") {
		t.Errorf("history = %s", body)
	}
	if code, body, _ := call("POST", "/api/prompt", "secret", `{"sessionId":"`+hidden+`","text":"hi"}`); code != 409 {
		t.Errorf("a message to a private session = %d %s", code, body)
	}
	if code, _, _ := call("POST", "/api/prompt", "secret", `{"text":"hi"}`); code != 202 || started != root+" claude -- hi" {
		t.Errorf("a new session starts in a private one's folder: %q", started)
	}
	setPrivate(name, "", false)
	s.forgetLive()
	if resp, err = http.Get("http://" + addr + "/api/events?token=secret&" + id); err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines = bufio.NewScanner(resp.Body)
	until(":ok")

	// another token ends the stream, and off closes the port
	writeAtomic(glassesConfigPath(), []byte("GLASSES_TOKEN=another\nGLASSES_LISTEN="+addr+"\n"))
	for lines.Scan() {
	}
	if !glassesAnswer(addr, 5*time.Second) {
		t.Fatal("not listening with the new token")
	}
	if code, _, _ := call("GET", "/api/providers", "secret", ""); code != 401 {
		t.Error("the old token still works")
	}
	os.Remove(glassesConfigPath())
	if !waitCleared(5*time.Second, func() bool { _, err := net.Dial("tcp", addr); return err != nil }) {
		t.Error("still listening")
	}
}
