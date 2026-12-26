// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/tether_test.go

package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestSlugAndNames(t *testing.T) {
	cases := map[string]string{
		"/home/u/dev/local-ai/tether":   "tether",
		"/home/u/My Project.v2":         "my-project-v2",
		"/":                             "root",
		"/home/u/日本":                    "root",
		"/x/" + strings.Repeat("a", 50): strings.Repeat("a", 32),
	}
	for in, want := range cases {
		if got := slug(in); got != want {
			t.Errorf("slug(%q) = %q, want %q", in, got, want)
		}
		if name := "claude-" + slug(in) + "-1"; !validName(name) {
			t.Errorf("validName(%q) = false", name)
		}
	}
	for _, bad := range []string{"", "claude-x", "foo-tether-1", "claude-tether-1;rm", "claude-../x-1", "claude-a:b-1", "claude-tether-1\n"} {
		if validName(bad) {
			t.Errorf("validName(%q) = true", bad)
		}
	}
}

func TestClaudeArgv(t *testing.T) {
	got := strings.Join(claudeArgv("claude", "--resume", "x"), " ")
	if got != "claude --settings "+claudeSettings+" --resume x" {
		t.Errorf("claudeArgv = %q", got)
	}
	for _, own := range [][]string{{"--settings", "f.json"}, {"--settings=f.json"}} {
		if got := claudeArgv("claude", own...); strings.Contains(strings.Join(got, " "), claudeSettings) {
			t.Errorf("claudeArgv(%v) overrode the caller's settings: %v", own, got)
		}
	}
}

func TestResumeArgs(t *testing.T) {
	id := "0123abcd-0000-4000-8000-000000000001"
	cases := []struct {
		args       []string
		id         string
		bare, cont bool
	}{
		{[]string{"--dangerously-skip-permissions"}, "", false, false},
		{[]string{"--resume"}, "", true, false},
		{[]string{"-r", id}, id, false, false},
		{[]string{"--resume=" + id}, id, false, false},
		{[]string{"--resume", "my search"}, "", true, false},
		{[]string{"-c"}, "", false, true},
	}
	for _, c := range cases {
		gotID, bare, cont := resumeArgs(c.args)
		if gotID != c.id || bare != c.bare || cont != c.cont {
			t.Errorf("resumeArgs(%v) = %q %v %v", c.args, gotID, bare, cont)
		}
	}
}

func TestNewestTranscriptID(t *testing.T) {
	t.Setenv("TETHER_PROJECTS_DIR", t.TempDir())
	dir := filepath.Join(projectsDir(), "-home-u-dev-my-app-v2")
	os.MkdirAll(dir, 0o700)
	old := filepath.Join(dir, "0123abcd-0000-4000-8000-000000000001.jsonl")
	newer := filepath.Join(dir, "0123abcd-0000-4000-8000-000000000002.jsonl")
	os.WriteFile(old, nil, 0o600)
	os.WriteFile(newer, nil, 0o600)
	os.Chtimes(old, time.Now().Add(-time.Hour), time.Now().Add(-time.Hour))
	if got := newestTranscriptID("/home/u/dev/my.app_v2"); got != "0123abcd-0000-4000-8000-000000000002" {
		t.Errorf("newestTranscriptID = %q", got)
	}
}

func TestWaitingText(t *testing.T) {
	in := `{"questions":[{"question":"Pick a color","options":[{"label":"Red"},{"label":"Blue"}]},{"question":"Pets?","options":[{"label":"Cat"}]}]}`
	if got := waitingText("AskUserQuestion", json.RawMessage(in), ""); got != "Pick a color\nRed · Blue\n(+1 more)" {
		t.Errorf("ask = %q", got)
	}
	if got := waitingText("", nil, "Claude needs your permission to use Bash"); got != "Claude needs your permission to use Bash" {
		t.Errorf("notification = %q", got)
	}
	if got := waitingText("ExitPlanMode", nil, ""); !strings.Contains(got, "plan") {
		t.Errorf("plan = %q", got)
	}
}

func TestPushOnlyOnTransition(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // no ntfy.env: startPush must be a no-op
	if pushConfig() != nil {
		t.Fatal("pushConfig without a file should be nil")
	}
	cfgDir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "tether")
	os.MkdirAll(cfgDir, 0o700)
	os.WriteFile(filepath.Join(cfgDir, "ntfy.env"), []byte("# c\nNTFY_URL=https://x\nNTFY_TOPIC=T\nNTFY_TOKEN='tk_abc'\n"), 0o600)
	if c := pushConfig(); c == nil || c["NTFY_TOKEN"] != "tk_abc" || c["NTFY_TOPIC"] != "T" {
		t.Fatalf("pushConfig = %v", c)
	}
}

func TestHookToState(t *testing.T) {
	cases := []struct{ event, tool, note, want string }{
		{"SessionStart", "", "", "idle"},
		{"UserPromptSubmit", "", "", "working"},
		{"PreToolUse", "Bash", "", "working"},
		{"PreToolUse", "AskUserQuestion", "", "waiting"},
		{"PostToolUse", "AskUserQuestion", "", "working"},
		{"Notification", "", "permission_prompt", "waiting"},
		{"Notification", "", "idle_prompt", "idle"},
		{"Stop", "", "", "idle"},
		{"StopFailure", "", "", "idle"},
		{"PreCompact", "", "", "working"},
		{"SubagentStop", "", "", ""},
	}
	for _, c := range cases {
		if got := hookToState(c.event, c.tool, c.note); got != c.want {
			t.Errorf("hookToState(%s,%s,%s) = %q, want %q", c.event, c.tool, c.note, got, c.want)
		}
	}
}

func TestSessionState(t *testing.T) {
	now := Session{Activity: time.Now()}
	old := Session{Activity: time.Now().Add(-time.Minute)}
	if got := sessionState(now, HookState{}); got != "running" {
		t.Errorf("no state = %q", got)
	}
	if got := sessionState(now, HookState{State: "working"}); got != "working" {
		t.Errorf("fresh working = %q", got)
	}
	if got := sessionState(old, HookState{State: "working"}); got != "idle" {
		t.Errorf("stale working = %q", got)
	}
	if got := sessionState(old, HookState{State: "waiting"}); got != "waiting" {
		t.Errorf("stale waiting = %q", got)
	}
}

func TestStateWriteReadReap(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	writeState("claude-a-1", HookState{State: "idle", SessionID: "x"})
	writeState("claude-b-1", HookState{State: "working"})
	if st := readStates(); len(st) != 2 || st["claude-a-1"].SessionID != "x" {
		t.Fatalf("readStates = %+v", st)
	}
	// Age b's file past the grace period; a is live and must survive.
	old := time.Now().Add(-time.Minute)
	os.Chtimes(filepath.Join(sessionsDir(), "claude-b-1.json"), old, old)
	os.WriteFile(filepath.Join(sessionsDir(), ".tmp-123"), nil, 0o600)
	os.Chtimes(filepath.Join(sessionsDir(), ".tmp-123"), old, old)
	reapStates([]Session{{Name: "claude-a-1"}}, nil)
	entries, _ := os.ReadDir(sessionsDir())
	if len(entries) != 1 || entries[0].Name() != "claude-a-1.json" {
		t.Fatalf("after reap: %v", entries)
	}
}

func TestTranscriptTimeIsLastMessage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := filepath.Join(projectsDir(), "-home-u-x")
	os.MkdirAll(dir, 0o700)
	path := filepath.Join(dir, "65ff20b8-2318-44ea-9d4d-e24233af57bd.jsonl")
	os.WriteFile(path, []byte(`{"type":"user","timestamp":"2026-12-05T03:55:37.447Z","cwd":"/x","message":{"role":"user","content":"hi"}}
{"type":"assistant","timestamp":"2026-12-05T03:55:45.279Z","message":{"role":"assistant","content":[{"type":"text","text":"yo"}]}}
{"type":"custom-title","customTitle":"eye tracking"}
`), 0o600)
	later := time.Now() // a rewrite that adds no message
	os.Chtimes(path, later, later)
	tr, ok := transcripts.byPath(path)
	want, _ := time.Parse(time.RFC3339, "2026-12-05T03:55:45.279Z")
	if !ok || !tr.Modified.Equal(want) || tr.Title != "eye tracking" {
		t.Fatalf("got ok=%v modified=%v title=%q, want %v", ok, tr.Modified, tr.Title, want)
	}
}

func TestQueuedMessage(t *testing.T) {
	human := `{"type":"attachment","isSidechain":false,"timestamp":"2026-12-05T08:34:33Z","attachment":{"type":"queued_command","prompt":"For the spinner on the bottom","commandMode":"prompt","origin":{"kind":"human"},"timestamp":"2026-12-05T08:34:32.059Z"}}`
	ev := lineEvents([]byte(human), 0)
	if len(ev) != 1 || ev[0].K != "user" || ev[0].Text != "For the spinner on the bottom" || ev[0].TS != "2026-12-05T08:34:32.059Z" {
		t.Fatalf("queued message = %+v", ev)
	}
	task := `{"type":"attachment","attachment":{"type":"queued_command","prompt":"<task-notification>done</task-notification>","commandMode":"task-notification","origin":{"kind":"task-notification","producer":"session-task"}}}`
	if ev := lineEvents([]byte(task), 0); len(ev) != 0 {
		t.Fatalf("task notification shown: %+v", ev)
	}
}

func TestPastedMessage(t *testing.T) {
	str := `{"type":"user","message":{"role":"user","content":"\n\n<pasted_content id=\"1\">\nhello\n</pasted_content>"}}`
	blk := `{"type":"user","message":{"role":"user","content":[{"type":"text","text":"\n\n<pasted_content id=\"1\">\nhello\n</pasted_content>"}]}}`
	want := "<pasted_content id=\"1\">\nhello\n</pasted_content>"
	for _, l := range []string{str, blk} {
		if ev := lineEvents([]byte(l), 0); len(ev) != 1 || ev[0].K != "user" || ev[0].Text != want {
			t.Fatalf("pasted message %s gave %+v", l, ev)
		}
		if got := linePrompt([]byte(l)); got != "hello" {
			t.Fatalf("title from pasted message %s = %q", l, got)
		}
	}
	closed := `{"type":"user","message":{"role":"user","content":"<pasted_content id=\"a4d8\">\nfix this\n</pasted_content id=\"a4d8\">\nplease"}}`
	if got := linePrompt([]byte(closed)); got != "fix this please" {
		t.Fatalf("title from paste and text = %q", got)
	}
	task := `{"type":"user","message":{"role":"user","content":"<task-notification>x</task-notification>"}}`
	if ev := lineEvents([]byte(task), 0); len(ev) != 0 {
		t.Fatalf("task notification shown: %+v", ev)
	}
}

func TestCompaction(t *testing.T) {
	boundary := `{"type":"system","subtype":"compact_boundary","content":"Conversation compacted","timestamp":"2026-12-11T22:32:34.525Z","compactMetadata":{"trigger":"manual","preTokens":27280,"durationMs":9080}}`
	if ev := lineEvents([]byte(boundary), 0); len(ev) != 1 || ev[0].K != "compact" || ev[0].MS != 9080 || ev[0].TS != "2026-12-11T22:32:34.525Z" {
		t.Fatalf("compact boundary = %+v", ev)
	}
	summary := `{"type":"user","isCompactSummary":true,"isVisibleInTranscriptOnly":true,"message":{"role":"user","content":"This session is being continued from a previous conversation.\n\nSummary: x"}}`
	if ev := lineEvents([]byte(summary), 0); len(ev) != 1 || ev[0].K != "summary" || ev[0].Text != "This session is being continued from a previous conversation.\n\nSummary: x" {
		t.Fatalf("compact summary = %+v", ev)
	}
	blocks := `{"type":"user","isCompactSummary":true,"message":{"role":"user","content":[{"type":"text","text":"<system-reminder>y</system-reminder>"}]}}`
	if ev := lineEvents([]byte(blocks), 0); len(ev) != 1 || ev[0].K != "summary" || ev[0].Text != "<system-reminder>y</system-reminder>" {
		t.Fatalf("compact summary blocks = %+v", ev)
	}
}

func TestQueueOperations(t *testing.T) {
	enq := `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-05T15:01:55.760Z","content":"also testing interrupting you"}`
	if ev := lineEvents([]byte(enq), 0); len(ev) != 1 || ev[0].K != "queued" || ev[0].Text != "also testing interrupting you" {
		t.Fatalf("enqueue = %+v", ev)
	}
	paste := `{"type":"queue-operation","operation":"enqueue","content":"<pasted_content id=\"a4d8\">\nline 1\nline 2\n</pasted_content>"}`
	if ev := lineEvents([]byte(paste), 0); len(ev) != 1 || ev[0].K != "queued" || ev[0].Text != "<pasted_content id=\"a4d8\">\nline 1\nline 2\n</pasted_content>" {
		t.Fatalf("pasted enqueue = %+v", ev)
	}
	compacting := `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-16T08:41:54.491Z"}` // sent during a compaction
	if ev := lineEvents([]byte(compacting), 0); len(ev) != 1 || ev[0].K != "queued" || ev[0].Text != "" {
		t.Fatalf("enqueue without text = %+v", ev)
	}
	task := `{"type":"queue-operation","operation":"enqueue","content":"<task-notification>x</task-notification>"}`
	rm := `{"type":"queue-operation","operation":"remove","reason":"absorbed_mid_turn","content":"hi"}`
	for _, l := range []string{task, rm} {
		if ev := lineEvents([]byte(l), 0); len(ev) != 0 {
			t.Fatalf("%s gave %+v", l, ev)
		}
	}
	if ev := lineEvents([]byte(`{"type":"queue-operation","operation":"popAll","content":"hi"}`), 0); len(ev) != 1 || ev[0].K != "unqueued" {
		t.Fatalf("popAll = %+v", ev)
	}
}

func TestParseLimits(t *testing.T) {
	got := parseLimits([]byte(`{"model":{},"rate_limits":{"five_hour":{"used_percentage":3,"resets_at":1796496600},"seven_day":{"used_percentage":86.5,"resets_at":1796515200}}}`))
	if got["session"] != (Limit{3, 1796496600}) || got["week"] != (Limit{86.5, 1796515200}) {
		t.Fatalf("parseLimits = %v", got)
	}
	if got := parseLimits([]byte(`{"rate_limits":{"seven_day":{"used_percentage":0,"resets_at":1796515200}}}`)); len(got) != 1 || got["week"] != (Limit{0, 1796515200}) {
		t.Fatalf("missing session window = %v", got)
	}
	if parseLimits([]byte(`{"model":{}}`)) != nil || parseLimits([]byte("garbage")) != nil {
		t.Fatal("no rate limits should give nil")
	}
}

func TestParseContext(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_AUTOCOMPACT_PCT_OVERRIDE", "")
	got := parseContext([]byte(`{"context_window":{"total_input_tokens":100000,"context_window_size":200000,"used_percentage":56}}`))
	if got == nil || *got != (Context{100000, 200000, 171000}) {
		t.Fatalf("defaults = %v", got)
	}
	os.MkdirAll(filepath.Join(home, ".claude"), 0o700)
	os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{"autoCompactWindow":500000}`), 0o600)
	t.Setenv("CLAUDE_AUTOCOMPACT_PCT_OVERRIDE", "75")
	if got := parseContext([]byte(`{"context_window":{"total_input_tokens":33785,"context_window_size":1000000,"used_percentage":7}}`)); got == nil || *got != (Context{33785, 1000000, 360000}) {
		t.Fatalf("window and override = %v", got)
	}
	if parseContext([]byte(`{"model":{}}`)) != nil || parseContext([]byte("garbage")) != nil {
		t.Fatal("no context window should give nil")
	}
}

func TestParseSessionModel(t *testing.T) {
	cases := []struct {
		in   string
		want *SessionModel
	}{
		{`{"model":{"id":"claude-fable-5-2","display_name":"Fable 5.2"},"effort":{"level":"high"}}`, &SessionModel{"claude-fable-5-2", "Fable 5.2", "high"}},
		{`{"model":{"id":"claude-haiku-4-5","display_name":"Haiku 4.5"}}`, &SessionModel{"claude-haiku-4-5", "Haiku 4.5", ""}},
		{`{"model":{"display_name":"x"},"effort":{"level":"high"}}`, nil},
		{`{}`, nil},
		{`garbage`, nil},
	}
	for _, c := range cases {
		got := parseSessionModel([]byte(c.in))
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("parseSessionModel(%s) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestSessionModel(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if sessionModel("claude-a-1") != nil {
		t.Fatal("missing file should give nil")
	}
	writeAtomic(filepath.Join(modelDir(), "claude-a-1.json"), []byte(`{"id":"m","name":"M","effort":"low"}`))
	if got := sessionModel("claude-a-1"); got == nil || *got != (SessionModel{"m", "M", "low"}) {
		t.Fatalf("sessionModel = %v", got)
	}
	if sessionModel("../x") != nil {
		t.Fatal("invalid name should give nil")
	}
}

func TestSeen(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	p := filepath.Join(seenDir(), "claude-a-1")
	at := time.Now().Add(-time.Minute).Truncate(time.Second)
	markSeen("claude-a-1", at)
	if info, err := os.Stat(p); err != nil || !info.ModTime().Equal(at) {
		t.Fatalf("first mark not recorded at %v: %v", at, err)
	}
	markSeen("claude-a-1", at.Add(-time.Hour)) // an older poll arriving late never moves the mark back
	if info, _ := os.Stat(p); !info.ModTime().Equal(at) {
		t.Fatal("mark moved back in time")
	}
	markSeen("claude-a-1", at.Add(30*time.Second))
	if info, _ := os.Stat(p); !info.ModTime().Equal(at.Add(30 * time.Second)) {
		t.Fatal("newer mark not recorded")
	}
}

func TestWebUse(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if usedFromWeb("claude-a-1") {
		t.Fatal("never opened in the web UI, but counted as used")
	}
	touchWebUse("claude-a-1")
	if !usedFromWeb("claude-a-1") {
		t.Fatal("just opened, but not counted as used")
	}
	old := time.Now().Add(-pushWindow - time.Minute)
	os.Chtimes(filepath.Join(webUseDir(), "claude-a-1"), old, old)
	if usedFromWeb("claude-a-1") {
		t.Fatal("last used over an hour ago, but still counted")
	}
	touchWebUse("claude-a-1") // an old mark is refreshed, not skipped
	if !usedFromWeb("claude-a-1") {
		t.Fatal("refresh of an old mark failed")
	}
}

func TestFollowTranscript(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	os.WriteFile(path, []byte(`{"type":"assistant","timestamp":"2026-12-05T00:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":"one"},{"type":"tool_use","id":"toolu_01c"},{"type":"text","text":" "}]}}`+"\n"+`{"type":"assistant","timestamp":"2026-12-05T00:00:03Z","message":{"role":"assistant","content":[{"type":"text","text":"two"}]}}`), 0o600) // the last line is still being written
	if replies := followTranscript(path); len(replies) != 1 {
		t.Fatalf("replies %v, want only the finished line", replies)
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("\n")
	f.Close()
	if replies := followTranscript(path); len(replies) != 2 || replies[1] != 1796428803000 {
		t.Fatalf("replies %v", replies)
	}
}

func TestBackgroundText(t *testing.T) {
	for footer, want := range map[string]string{
		"  ⏵⏵ bypass permissions on · 1 shell · ← 1 agent · ↓ to manage":                                                                                   "1 shell",
		"  ⏵⏵ bypass permissions on · 2 background tasks · esc to interrupt · ← 1 agent · ↓ to manage\n  ● main\n  ◯ general-purpose  Footer test sleeper": "2 background tasks",
		"  ⏵⏵ bypass permissions on (shift+tab to cycle) · ← 1 agent":                                                                                      "",
		"  ⏵⏵ bypass permissions on · esc to interrupt\n  ● main\n  ◯ general-purpose  waiting on 1 shell · x":                                             "",
	} {
		if got := backgroundText(strings.Split(footer, "\n")); got != want {
			t.Errorf("%q: got %q, want %q", footer, got, want)
		}
	}
}

func TestLastInterrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	for _, c := range []struct {
		line string
		at   int64
		last bool
	}{
		{`{"type":"user","timestamp":"2026-12-05T00:00:01Z","message":{"role":"user","content":"what does [Request interrupted by user] mean"}}`, 0, false},
		{`{"type":"user","timestamp":"2026-12-05T00:00:03Z","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]}}`, 1796428803000, true},
		{`{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-05T00:00:04Z","content":"next"}`, 1796428803000, true},
		{`{"type":"user","timestamp":"2026-12-05T00:00:05Z","message":{"role":"user","content":"next"}}`, 1796428803000, false},
	} {
		f, _ := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		f.WriteString(c.line + "\n")
		f.Close()
		if at, last := lastInterrupt(path); at != c.at || last != c.last {
			t.Errorf("after %s: %d %v, want %d %v", c.line, at, last, c.at, c.last)
		}
	}
}

func TestMarkInterrupted(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	writeState("claude-a-1", HookState{State: "waiting", SessionID: "x", Transcript: "/t.jsonl"})
	markInterrupted("claude-a-1")
	markInterrupted("claude-none-1") // no state file: nothing is created
	st := readStates()
	if a := st["claude-a-1"]; a.State != "idle" || a.SessionID != "x" || a.Transcript != "/t.jsonl" {
		t.Fatalf("after interrupt = %+v", a)
	}
	if _, ok := st["claude-none-1"]; ok {
		t.Fatal("state created for an unknown session")
	}
}

func TestActivityText(t *testing.T) {
	cases := map[string]string{
		"* Causing problems… (7s · ↓ 207 tokens)":                       "Causing problems… (7s)",
		"✻ Losing my mind… (14m 2s · ↓ 1.5k tokens · esc to interrupt)": "Losing my mind… (14m 2s)",
		"✢ Thinking… (3s)":   "Thinking… (3s)",
		"✶ Wandering…":       "Wandering…",
		"> some prompt text": "",
		"● Still loading…":   "",
	}
	for in, want := range cases {
		if got := activityText(in); got != want {
			t.Errorf("activityText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUploads(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cases := map[string]string{"IMG_0042.HEIC": "IMG_0042.HEIC", "../../etc/passwd": "passwd", "my photo (1).jpg": "my_photo__1_.jpg", ".bashrc": "bashrc", "": "file", "/": "file", "naïve.png": "na_ve.png"}
	for in, want := range cases {
		if got := uploadName(in); got != want {
			t.Errorf("uploadName(%q) = %q, want %q", in, got, want)
		}
	}
	// a session's uploads are removed once it is gone, a live one's stay
	for _, n := range []string{"claude-a-1", "claude-b-1"} {
		os.MkdirAll(filepath.Join(uploadsDir(), n), 0o700)
		os.WriteFile(filepath.Join(uploadsDir(), n, "x.png"), nil, 0o600)
		old := time.Now().Add(-time.Minute)
		os.Chtimes(filepath.Join(uploadsDir(), n), old, old)
	}
	reapStates([]Session{{Name: "claude-a-1"}}, nil)
	entries, _ := os.ReadDir(uploadsDir())
	if len(entries) != 1 || entries[0].Name() != "claude-a-1" {
		t.Fatalf("uploads after reap: %v", entries)
	}
	// a live session's uploads go after 7 days
	stale := filepath.Join(uploadsDir(), "claude-a-1", "old.png")
	os.WriteFile(stale, nil, 0o600)
	week := time.Now().Add(-uploadMaxAge - time.Minute)
	os.Chtimes(stale, week, week)
	lastUploadPrune = time.Time{}
	pruneUploads()
	files, _ := os.ReadDir(filepath.Join(uploadsDir(), "claude-a-1"))
	if len(files) != 1 || files[0].Name() != "x.png" {
		t.Fatalf("uploads after prune: %v", files)
	}
}

func TestLinePrompt(t *testing.T) {
	cases := map[string]string{
		`{"type":"user","message":{"role":"user","content":"fix the   bug\nplease"}}`:                "fix the bug please",
		`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"hello"}]}}`:       "hello",
		`{"type":"user","message":{"role":"user","content":"<command-name>/clear</command-name>"}}`:  "",
		`{"type":"user","isMeta":true,"message":{"role":"user","content":"meta"}}`:                   "",
		`{"type":"user","isSidechain":true,"message":{"role":"user","content":"sub"}}`:               "",
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"x"}]}}`: "",
		`{"type":"assistant","message":{"role":"assistant","content":"hi"},"x":"\"type\":\"user\""}`: "",
	}
	for in, want := range cases {
		if got := linePrompt([]byte(in)); got != want {
			t.Errorf("linePrompt(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestParseTranscript(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TETHER_PROJECTS_DIR", dir)
	id := "0123abcd-0000-4000-8000-000000000001"
	proj := filepath.Join(dir, "-home-u-p")
	os.MkdirAll(proj, 0o700)
	path := filepath.Join(proj, id+".jsonl")
	lines := []string{
		`{"type":"mode","mode":"normal"}`,
		`{"type":"user","cwd":"/home/u/p","message":{"role":"user","content":"<local-command-caveat>x</local-command-caveat>"}}`,
		`{"type":"user","cwd":"/home/u/p","message":{"role":"user","content":"first real prompt"}}`,
		`{"type":"ai-title","aiTitle":"Old title"}`,
		`{"type":"ai-title","aiTitle":"New title"}`,
	}
	os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
	tr, ok := transcripts.byPath(path)
	if !ok || tr.ID != id || tr.Cwd != "/home/u/p" || tr.Prompt != "first real prompt" || tr.Title != "New title" {
		t.Fatalf("byPath = %+v %v", tr, ok)
	}
	os.WriteFile(path, []byte(strings.Join(append(lines, `{"type":"custom-title","customTitle":"Mine"}`), "\n")+"\n"), 0o600)
	os.Chtimes(path, time.Now().Add(time.Second), time.Now().Add(time.Second))
	if tr, _ := transcripts.find(id); tr.Title != "Mine" {
		t.Fatalf("custom title not preferred after change: %+v", tr)
	}
	if r := transcripts.recent(time.Hour); len(r) != 1 || r[0].ID != id {
		t.Fatalf("recent = %+v", r)
	}
	if _, ok := transcripts.byPath("/etc/passwd"); ok {
		t.Fatal("byPath accepted a path outside the projects dir")
	}
	if _, ok := transcripts.find("../../etc/passwd"); ok {
		t.Fatal("find accepted a non-uuid id")
	}
}

func TestAllowedHost(t *testing.T) {
	s := &server{hostname: "workstation"}
	for _, h := range []string{"desk.tail-scale.ts.net", "100.1.2.3:8080", "[fd7a::1]:8080", "localhost:8080", "workstation:8080", "WORKSTATION:8080"} {
		if !s.allowedHost(h) {
			t.Errorf("allowedHost(%q) = false", h)
		}
	}
	for _, h := range []string{"ts.net.example.com", "evilts.net", "evil.com:8080", "workstation.evil.com", "workstation.example.net", "100.1.2.3:8080; script-src *", "100.1.2.3:abc", ""} {
		if s.allowedHost(h) {
			t.Errorf("allowedHost(%q) = true", h)
		}
	}
}

func TestSameOrigin(t *testing.T) {
	r := httptest.NewRequest("POST", "http://100.1.2.3:8080/api/kill", nil)
	if sameOrigin(r) {
		t.Error("missing Origin accepted")
	}
	r.Header.Set("Origin", "http://evil.com")
	if sameOrigin(r) {
		t.Error("foreign Origin accepted")
	}
	r.Header.Set("Origin", "http://100.1.2.3:8080")
	if !sameOrigin(r) {
		t.Error("same Origin rejected")
	}
}

func TestMenuFocused(t *testing.T) {
	focused := " Do you want to proceed?\n ❯ 1. Yes\n   2. No\n tab to amend · esc to cancel"
	blocked := " Do you want to proceed?\n   1. Yes\n   2. No\n  " + draftHint + " · ctrl+s to stash\n❯ draft"
	if !menuFocused.MatchString(focused) || menuFocused.MatchString(blocked) {
		t.Fatal("menuFocused should only match a menu with its cursor on an option")
	}
	if !draftBlocks(blocked) {
		t.Fatal("draft hint under a menu not seen")
	}
	quoted := "⏺ The hint \"" + draftHint + "\" shows when a draft blocks a menu.\n" + strings.Repeat("\n", 20) + focused
	if draftBlocks(quoted) || draftBlocks(draftHint+"\n"+strings.Repeat("line\n", 20)+focused) {
		t.Fatal("the hint's words in the conversation count as the hint")
	}
}

func TestCrossSiteAPI(t *testing.T) {
	s := &server{unix: true}
	h := s.guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	for path, sfs := range map[string]string{"/api/chat?name=x&car=1": "cross-site", "/api/voice?text=hi": "same-site", "/api/sessions": "same-origin", "/": "cross-site"} {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Sec-Fetch-Site", sfs)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if want := sfs == "same-origin" || path == "/"; (w.Code == 200) != want {
			t.Errorf("%s from %s: %d", path, sfs, w.Code)
		}
	}
}

// Scripts only come from tether itself, and can't eval.
func TestCSPScripts(t *testing.T) {
	s := &server{unix: true}
	w := httptest.NewRecorder()
	s.guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	csp := w.Header().Get("Content-Security-Policy")
	var script string
	for _, d := range strings.Split(csp, ";") {
		if d = strings.TrimSpace(d); strings.HasPrefix(d, "script-src ") {
			script = d
		}
	}
	if script != "script-src 'self'" {
		t.Errorf("script-src = %q", script)
	}
	if strings.Contains(csp, "unsafe-eval") || strings.Contains(csp, "http") {
		t.Errorf("CSP allows eval or a remote origin: %s", csp)
	}
}

func TestSlim(t *testing.T) {
	body := strings.Repeat("hello ", 1000)
	h := slim(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.Error(w, body, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, body)
	}))
	get := func(path string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		for i := 0; i < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := get("/api/sessions", "Accept-Encoding", "gzip, br")
	z, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := io.ReadAll(z); string(got) != body {
		t.Error("gzipped body differs")
	}
	etag := w.Header().Get("ETag")
	if w := get("/api/sessions", "If-None-Match", etag); w.Code != 304 || w.Body.Len() != 0 {
		t.Errorf("unchanged: %d with %d bytes, want an empty 304", w.Code, w.Body.Len())
	}
	if w := get("/api/sessions", "If-None-Match", `W/"old"`); w.Code != 200 || w.Body.String() != body {
		t.Errorf("changed, no gzip: %d, want 200 and the plain body", w.Code)
	}
	if w := get("/missing", "Accept-Encoding", "gzip"); w.Code != 404 || w.Header().Get("ETag") != "" {
		t.Errorf("error: %d with ETag %q, want 404 and none", w.Code, w.Header().Get("ETag"))
	}
	if w := get("/api/chat"); w.Header().Get("ETag") != "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Error("chat polls should not be cached")
	}
	if w := get("/api/image", "Accept-Encoding", "gzip"); w.Body.String() != body || w.Header().Get("Content-Encoding") != "" {
		t.Error("images should pass through untouched")
	}
}

func TestCheckDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dev := filepath.Join(home, "dev")
	os.MkdirAll(filepath.Join(dev, "proj"), 0o700)
	os.Mkdir(filepath.Join(home, "notdev"), 0o700)
	os.WriteFile(filepath.Join(dev, "file"), nil, 0o600)
	os.Symlink(t.TempDir(), filepath.Join(dev, "scratch")) // points outside ~/dev
	os.Symlink(filepath.Join(dev, "proj"), filepath.Join(home, "link-to-proj"))
	for _, ok := range []string{filepath.Join(dev, "proj") + "/", dev, filepath.Join(home, "link-to-proj")} {
		if _, err := checkDir(ok, dev); err != nil {
			t.Errorf("checkDir(%q) rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"proj", "/etc", home, filepath.Join(home, "notdev"), dev + "/../notdev", dev + "x", filepath.Join(dev, "file"), filepath.Join(dev, "missing"), filepath.Join(dev, "scratch")} {
		if _, err := checkDir(bad, dev); err == nil {
			t.Errorf("checkDir(%q) accepted", bad)
		}
	}
	if _, err := checkDir(filepath.Join(home, "notdev"), home); err != nil {
		t.Errorf("resume root (home) rejected a home dir: %v", err)
	}
}

func TestCleanEnv(t *testing.T) {
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "cli")
	t.Setenv("TMUX", "/tmp/x,1,0")
	t.Setenv("GPG_TTY", "/dev/pts/9")
	t.Setenv("TETHER_KEEP", "yes")
	t.Setenv("CLAUDE_CONFIG_DIR", "/moved")
	env := strings.Join(cleanEnv(), "\n")
	for _, k := range []string{"CLAUDECODE=", "CLAUDE_CODE_ENTRYPOINT=", "TMUX=", "GPG_TTY="} {
		if strings.Contains(env, k) {
			t.Errorf("cleanEnv kept %s", k)
		}
	}
	if !strings.Contains(env, "CLAUDE_CONFIG_DIR=/moved") {
		t.Error("cleanEnv dropped CLAUDE_CONFIG_DIR, where tether looks for the chats")
	}
	if !strings.Contains(env, "TETHER_KEEP=yes") {
		t.Error("cleanEnv dropped an unrelated var")
	}
}

// TestTmuxLifecycle runs against a real tmux server on a private socket.
func TestTmuxLifecycle(t *testing.T) {
	t.Setenv("TETHER_TMUX_SOCKET", "tether-gotest")
	t.Setenv("TMUX_TMPDIR", t.TempDir()) // socket goes in a dir the test deletes
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	defer tmux("kill-server")

	dir := t.TempDir()
	a, err := newSession(dir, []string{"sleep", "60"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := newSession(dir, []string{"/bin/cat"}) // single-arg path goes through sh -c exec
	if err != nil {
		t.Fatal(err)
	}
	base := slug(dir)
	if a != "claude-"+base+"-1" || b != "claude-"+base+"-2" {
		t.Fatalf("names = %s, %s", a, b)
	}
	// A prefix of a name must not match the session (tmux targets are prefix-matched without "=").
	if sessionExists("claude-" + base) {
		t.Fatal("prefix matched a session")
	}
	if err := killSession(a); err != nil {
		t.Fatal(err)
	}
	c, _ := newSession(dir, []string{"sh", "-c", "exit 0"}) // an ended session's name isn't used again
	if c != "claude-"+base+"-3" {
		t.Fatalf("expected a new name, got %s", c)
	}
	// The pane process exiting ends the session: no ghost sessions.
	deadline := time.Now().Add(3 * time.Second)
	for sessionExists(c) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if sessionExists(c) {
		t.Fatal("session outlived its process")
	}
	live, _ := listSessions()
	if len(live) != 1 || live[0].Name != b || live[0].Cwd != dir {
		t.Fatalf("live = %+v", live)
	}
	// also not once every session has ended and their state files are gone
	if err := killSession(b); err != nil {
		t.Fatal(err)
	}
	reapStates(nil, nil)
	if d, err := newSession(dir, []string{"sleep", "60"}); err != nil || d != "claude-"+base+"-4" {
		t.Fatalf("expected a new name, got %s, %v", d, err)
	}
}

func TestReadChat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	lines := []string{
		`{"type":"user","message":{"role":"user","content":"hello **there**"}}`,
		`{"type":"user","isMeta":true,"message":{"role":"user","content":"injected"}}`,
		`{"type":"user","message":{"role":"user","content":"<command-name>/clear</command-name>"}}`,
		`{"type":"attachment","attachment":{"type":"hook_success"}}`,
		`{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"pondering","signature":"x"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Sure."}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls -la","description":"List files"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"a\nb"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"q1","name":"AskUserQuestion","input":{"questions":[{"question":"Pick","header":"H","multiSelect":false,"options":[{"label":"A","description":"a"},{"label":"B","description":"b"}]}]}}]}}`,
		`{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"subagent"}]}}`,
	}
	data := strings.Join(lines, "\n") + "\n"
	os.WriteFile(path, []byte(data+`{"type":"assistant","message":{"content":[{"type":"text","text":"partial`), 0o600)
	events, next, err := readChat(path, -1)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range events {
		kinds = append(kinds, e.K)
	}
	if got := strings.Join(kinds, ","); got != "user,thinking,text,tool,result,ask" {
		t.Fatalf("kinds = %s", got)
	}
	if events[3].Summary != "List files" || events[3].Code != "ls -la" || events[3].Lang != "bash" || events[4].ID != "t1" || len(events[5].Questions) != 1 {
		t.Fatalf("events = %+v", events)
	}
	if next != int64(len(data)) {
		t.Fatalf("next = %d, want %d (partial last line must not be consumed)", next, len(data))
	}
	if ask, ok := pendingAsk(path); !ok || ask.ID != "q1" {
		t.Fatalf("pendingAsk = %+v %v", ask, ok)
	}
	// the partial line completes, plus the question's answer: both arrive from the saved offset
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`"}]}}` + "\n" + `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"q1","content":"answered"}]}}` + "\n")
	f.Close()
	more, _, _ := readChat(path, next)
	if len(more) != 2 || more[0].Text != "partial" || more[1].ID != "q1" {
		t.Fatalf("incremental = %+v", more)
	}
	if _, ok := pendingAsk(path); ok {
		t.Fatal("answered question still pending")
	}
	// scrolled back: the history just before an offset, up to it and no further
	before := int64(len(strings.Join(lines[:5], "\n")) + 1) // through the thinking line
	older, start, _, err := readChatFrom(path, -1, before, chatInitialBytes)
	if err != nil || start != 0 || len(older) != 2 || older[0].K != "user" || older[1].K != "thinking" {
		t.Fatalf("older = %+v start %d %v", older, start, err)
	}
}

// A line longer than the scroll-back window must still be returned, or scrolling back stalls on it.
func TestReadChatLongLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	first := `{"type":"user","message":{"content":"first"}}` + "\n"
	long := `{"type":"user","message":{"content":"` + strings.Repeat("x", chatInitialBytes+1000) + `"}}` + "\n"
	last := `{"type":"user","message":{"content":"last"}}` + "\n"
	if err := os.WriteFile(path, []byte(first+long+last), 0o600); err != nil {
		t.Fatal(err)
	}
	older, start, _, err := readChatFrom(path, -1, int64(len(first+long)), chatInitialBytes)
	if err != nil || start != int64(len(first)) || len(older) != 1 || older[0].K != "user" {
		t.Fatalf("older = %d events, start %d %v", len(older), start, err)
	}
}

// A backlog past chatMaxBytes comes in parts: every part but the last says there's more to ask for.
func TestReadChatMore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	line := `{"type":"user","message":{"content":"` + strings.Repeat("x", 1<<20) + `"}}` + "\n"
	if err := os.WriteFile(path, []byte(strings.Repeat(line, 20)), 0o600); err != nil {
		t.Fatal(err)
	}
	var offset int64
	var got []int
	for more := true; more && len(got) < 10; {
		events, next, err := readChat(path, offset)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, len(events))
		more = moreChat(path, offset, next)
		offset = next
	}
	if fmt.Sprint(got) != "[7 7 6]" || offset != int64(20*len(line)) {
		t.Fatalf("parts = %v, ended at %d of %d", got, offset, 20*len(line))
	}
	if moreChat(path, -1, offset) || moreChat(path, 0, 0) {
		t.Fatal("more after a first load, or a read that got nowhere")
	}
}

func TestToolCode(t *testing.T) {
	cases := []struct{ name, input, code, lang string }{
		{"Bash", `{"command":"ls -la"}`, "ls -la", "bash"},
		{"Write", `{"file_path":"/x/main.go","content":"package main"}`, "package main", "go"},
		{"Write", `{"file_path":"/x/notes.weird","content":"hi"}`, "hi", ""},
		{"Edit", `{"file_path":"/x/a.py","old_string":"a = 1","new_string":"a = 2\nb = 3"}`, "- a = 1\n+ a = 2\n+ b = 3", "diff"},
		{"Edit", `{"file_path":"/x/a.py","old_string":"x\na = 1\ny","new_string":"x\na = 2\ny"}`, "  x\n- a = 1\n+ a = 2\n  y", "diff"},
		{"MultiEdit", `{"file_path":"/x/a.py","edits":[{"old_string":"a","new_string":"b"},{"old_string":"c","new_string":"d"}]}`, "- a\n+ b\n…\n- c\n+ d", "diff"},
		{"Grep", `{"pattern":"x"}`, "{\n  \"pattern\": \"x\"\n}", "json"},
	}
	for _, c := range cases {
		code, lang := toolCode(c.name, json.RawMessage(c.input))
		if code != c.code || lang != c.lang {
			t.Errorf("toolCode(%s) = %q %q, want %q %q", c.name, code, lang, c.code, c.lang)
		}
	}
}

func TestParsePrompt(t *testing.T) {
	pane := []string{
		"● Bash(git push)",
		"────────────────────────────────────────",
		" Bash command",
		" Push the repo",
		" │ git push",
		" Rule Bash(git push:*) from user settings says to ask.",
		" Do you want to proceed?",
		" ❯ 1. Yes",
		"   2. No",
		" Esc to cancel · Tab to amend",
	}
	p, ok := parsePrompt(pane)
	if !ok || p.Title != "Bash command" || p.Question != "Do you want to proceed?" || len(p.Options) != 2 || p.Options[1].Label != "No" ||
		p.Body != "Push the repo\n│ git push\nRule Bash(git push:*) from user settings says to ask." || !p.cancel {
		t.Fatalf("parsePrompt = %+v %v", p, ok)
	}
	// a narrow pane wraps a long option onto the next line
	p, ok = parsePrompt([]string{
		" Do you want to proceed?",
		" ❯ 1. Yes",
		"   2. Yes, and don't ask again for git * commands in",
		"   /home/user/dev/project",
		"   3. No",
		" Esc to cancel · Tab to amend",
	})
	if !ok || len(p.Options) != 3 || p.Options[1].Label != "Yes, and don't ask again for git * commands in /home/user/dev/project" || p.Options[2].Label != "No" {
		t.Fatalf("wrapped option = %+v %v", p, ok)
	}
	// taller than the pane: the title and the rule above it are scrolled off
	p, ok = parsePrompt([]string{
		" │ echo 20",
		" │ git push",
		" Do you want to proceed?",
		" ❯ 1. Yes",
		"   2. No",
		" ↑ 10 more lines",
		" tab to amend · esc to cancel",
	})
	if !ok || p.Title != "" || p.Body != "│ echo 20\n│ git push" || !p.cancel {
		t.Fatalf("cut prompt = %+v %v", p, ok)
	}
	if p, ok := parsePrompt([]string{"Steps:", "1. build", "2. test", "", "✻ Working…"}); !ok || p.cancel {
		t.Fatalf("a numbered list in a reply = %+v %v, want parsed without the cancel hint", p, ok)
	}
	if _, ok := parsePrompt([]string{"❯ ", "some text", "  2. not a menu start"}); ok {
		t.Fatal("parsed a menu that doesn't start at 1")
	}
	if _, ok := parsePrompt([]string{"──────────", "❯ "}); ok {
		t.Fatal("parsed an idle prompt as a menu")
	}
}

func TestPromptTool(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	call := func(id, cmd string) string {
		return `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"` + id + `","name":"Bash","input":{"command":"` + cmd + `"}}]}}` + "\n"
	}
	p := Prompt{Body: "Push the repo\n│ git push origin\n│ main"}
	push := toolEvent("a", "Bash", []byte(`{"command":"git push origin main"}`))
	if got := promptTool(p, path, &push); got == nil || got.ID != "a" {
		t.Fatalf("no transcript yet = %+v, want the hook's call", got)
	}
	os.WriteFile(path, []byte(call("a", "git push origin main")+call("b", "uptime")), 0o600)
	if got := promptTool(p, path, nil); got == nil || got.ID != "a" {
		t.Fatalf("parallel calls = %+v, want the one on screen", got)
	}
	if got := promptTool(Prompt{}, path, &push); got == nil || got.ID != "a" {
		t.Fatalf("nothing on screen = %+v, want the hook's call", got)
	}
	os.WriteFile(path, []byte(call("a", "git push origin main")+`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"ok"}]}}`+"\n"), 0o600)
	if got := promptTool(p, path, &push); got != nil {
		t.Fatalf("answered call = %+v, want none", got)
	}
}

func TestTranscriptImage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	png := "iVBORw0KGgo=" // png magic, base64
	first := `{"type":"user","message":{"role":"user","content":"hi"}}` + "\n"
	img := `{"type":"user","message":{"role":"user","content":[{"type":"text","text":"look"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + png + `"}}]}}` + "\n"
	res := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"r1","content":[{"type":"text","text":"x"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + png + `"}}]}]}}` + "\n"
	os.WriteFile(path, []byte(first+img+res), 0o600)
	events, _, _ := readChat(path, -1)
	var refs []string
	for _, e := range events {
		if e.Img != "" {
			refs = append(refs, e.Img)
		}
	}
	want := []string{fmt.Sprintf("%d:1", len(first)), fmt.Sprintf("%d:0:1", len(first)+len(img))}
	if strings.Join(refs, " ") != strings.Join(want, " ") {
		t.Fatalf("image refs = %v, want %v", refs, want)
	}
	for _, ref := range refs {
		if mt, data, err := transcriptImage(path, ref); err != nil || mt != "image/png" || string(data[:4]) != "\x89PNG" {
			t.Fatalf("transcriptImage(%s) = %q %v", ref, mt, err)
		}
	}
	for _, bad := range []string{"", "x:1", "0:0", "-1:0", "0:9", fmt.Sprintf("%d:0", len(first))} {
		if _, _, err := transcriptImage(path, bad); err == nil {
			t.Errorf("transcriptImage(%q) accepted", bad)
		}
	}
}

func TestAnswerKeys(t *testing.T) {
	q := func(multi bool, n int) Question {
		var x Question
		x.MultiSelect = multi
		for i := 0; i < n; i++ {
			x.Options = append(x.Options, struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			}{Label: strconv.Itoa(i + 1)})
		}
		return x
	}
	cases := []struct {
		qs   []Question
		ans  []Answer
		want string
	}{
		{[]Question{q(false, 2)}, []Answer{{Choices: []int{2}}}, "2"},                                                                      // lone single: no review
		{[]Question{q(false, 2)}, []Answer{{Text: "Zed the cat"}}, "3 lit:Zed the cat Enter"},                                              // free text
		{[]Question{q(true, 3)}, []Answer{{Choices: []int{1, 3}}}, "1 3 Tab Enter"},                                                        // lone multi: no review
		{[]Question{q(false, 3), q(true, 3)}, []Answer{{Choices: []int{2}}, {Choices: []int{1, 3}}}, "2 1 3 Tab 1"},                        // measured sequence
		{[]Question{q(true, 2)}, []Answer{{Choices: []int{1}, Text: "Pineapple"}}, "1 Down Down lit:Pineapple Tab Enter"},                  // measured: multi + free text
		{[]Question{q(true, 2), q(false, 2)}, []Answer{{Text: "Pineapple"}, {Choices: []int{2}}}, "Down Down lit:Pineapple Tab Enter 2 1"}, // the same, with a review
	}
	for _, c := range cases {
		keys, err := answerKeys(c.qs, c.ans)
		if got := strings.Join(keys, " "); err != nil || got != c.want {
			t.Errorf("answerKeys = %q, %v; want %q", got, err, c.want)
		}
	}
	bad := []struct {
		qs  []Question
		ans []Answer
	}{
		{[]Question{q(false, 2)}, nil},                                      // missing answer
		{[]Question{q(false, 2)}, []Answer{{Choices: []int{3}}}},            // out of range
		{[]Question{q(false, 2)}, []Answer{{Choices: []int{1, 2}}}},         // two picks on single
		{[]Question{q(true, 2)}, []Answer{{Choices: []int{1, 1}}}},          // duplicate
		{[]Question{q(true, 2)}, []Answer{{}}},                              // nothing picked
		{[]Question{q(false, 2)}, []Answer{{Choices: []int{1}, Text: "x"}}}, // both
	}
	for _, b := range bad {
		if _, err := answerKeys(b.qs, b.ans); err == nil {
			t.Errorf("answerKeys(%+v) accepted", b.ans)
		}
	}
}

func TestResultPatch(t *testing.T) {
	line := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"e1","content":"updated"}]},"toolUseResult":{"structuredPatch":[{"oldStart":3,"oldLines":1,"newStart":3,"newLines":1,"lines":["-a","+b"]}]}}`
	ev := lineEvents([]byte(line), 0)
	if len(ev) != 1 || len(ev[0].Patch) != 1 || ev[0].Patch[0].NewStart != 3 || len(ev[0].Patch[0].Lines) != 2 {
		t.Fatalf("patch = %+v", ev)
	}
	errLine := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"e1","content":"no","is_error":true}]},"toolUseResult":"Error: no"}`
	if ev := lineEvents([]byte(errLine), 0); len(ev) != 1 || ev[0].Patch != nil {
		t.Fatalf("error result = %+v", ev)
	}
}

func TestParseTrust(t *testing.T) {
	pane := []string{
		"────────────────────────────────────────",
		" Accessing workspace:",
		" /home/user/dev/project",
		" Quick safety check: Is this a project you created or one you trust?",
		" Claude Code'll be able to read, edit, and execute files here.",
		" Security guide",
		" ❯ No, exit",
		"   Yes, I trust this folder",
		" Enter to confirm · Esc to cancel",
	}
	p, ok := parseTrust(pane)
	if !ok || !p.trust || len(p.Options) != 2 || p.Options[1].Label != "Yes, I trust this folder" {
		t.Fatalf("parseTrust = %+v %v", p, ok)
	}
	if k := strings.Join(p.Options[1].keys, " "); k != "Down Enter" {
		t.Errorf("trust keys = %q", k)
	}
	if k := strings.Join(p.Options[0].keys, " "); k != "Enter" {
		t.Errorf("exit keys = %q", k)
	}
	pane = []string{ // newer Claude Code's wording
		"────────────────────────────────────────",
		" Trust this folder?",
		" /home/user/dev/project",
		" Files here can run code without asking. Learn more",
		" ❯ No, exit",
		"   Yes, I trust this folder",
		" enter to confirm · esc to cancel",
	}
	if p, ok := parseTrust(pane); !ok || len(p.Options) != 2 {
		t.Errorf("parseTrust (new wording) = %+v %v", p, ok)
	}
	lower := append(append([]string{}, pane[:len(pane)-1]...), " enter to confirm · esc to cancel") // newer Claude Code
	if _, ok := parseTrust(lower); !ok {
		t.Error("lowercase key hint not read as the trust screen")
	}
	if _, ok := parseTrust([]string{"❯ ", "  ⏵⏵ bypass permissions on"}); ok {
		t.Error("input box read as the trust screen")
	}
	// the same lines in Claude's output, with the input box under them, are not the screen
	shown := append(append([]string{}, pane...), "────", "❯ ", "────", "  ⏵⏵ bypass permissions on")
	if _, ok := parseTrust(shown); ok {
		t.Error("trust screen text in the output read as the screen")
	}
}

func TestFindRepos(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"git/me/app/.git", "git/me/app/sub/.git", "projects/tool/.git", "projects/notes", ".hidden/x/.git", "a/b/c/d/deep/.git"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	got := strings.Join(findRepos(root), " ")
	if got != "git/me/app projects/tool" {
		t.Errorf("findRepos = %q", got)
	}
}

func TestDiffLimits(t *testing.T) {
	big := strings.Repeat("x\n", 2000)
	if d := diffLines(big+"a", big+"b"); !strings.HasPrefix(d, "- x") || strings.Count(d, "\n") != 4001 {
		t.Errorf("oversized diff not listed whole: %d lines", strings.Count(d, "\n")+1)
	}
	lines := make([]string, 300)
	p := clipPatch([]Hunk{{Lines: lines}, {Lines: lines}, {Lines: lines}})
	if len(p) != 2 || len(p[0].Lines)+len(p[1].Lines) != patchLinesMax {
		t.Errorf("clipPatch kept %d hunks", len(p))
	}
}

func TestNewerReleases(t *testing.T) {
	data := []byte(`[
		{"tag_name":"v1.10.0","name":"v1.10.0","body":"ten","html_url":"u10"},
		{"tag_name":"v1.5.0-rc1","name":"rc"},
		{"tag_name":"v1.4.1","name":"pre","prerelease":true},
		{"tag_name":"v1.4.0","name":"draft","draft":true},
		{"tag_name":"v1.3.1","name":"v1.3.1","body":"fix"},
		{"tag_name":"v1.3.0","name":"v1.3.0"},
		{"tag_name":"v1.2.0","name":"v1.2.0"}
	]`)
	got, err := newerReleases(data, "v1.3.0")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Tag != "v1.10.0" || got[0].Body != "ten" || got[0].URL != "u10" || got[1].Tag != "v1.3.1" {
		t.Fatalf("got %+v", got)
	}
	if got, _ := newerReleases(data, "v1.10.0"); len(got) != 0 {
		t.Fatalf("up to date: got %+v", got)
	}
	if got, _ := publishedReleases(data); len(got) != 4 || got[3].Tag != "v1.2.0" { // the changelog has the old ones too
		t.Fatalf("published: got %+v", got)
	}
}

func TestStalledRequest(t *testing.T) {
	bodyIdle = 300 * time.Millisecond
	defer func() { bodyIdle = 30 * time.Second }()
	s := &server{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/login", func(w http.ResponseWriter, r *http.Request) {
		if data, err := io.ReadAll(r.Body); err != nil || len(data) != 8 {
			httpError(w, errors.New("cut off"), http.StatusBadRequest)
			return
		}
		select { // a slow answer isn't a stalled request
		case <-r.Context().Done():
			t.Error("given up while answering")
		case <-time.After(3 * bodyIdle):
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	srv := httptest.NewServer(s.handler(mux))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	send := func(path, kind string, parts ...string) (answer string, took time.Duration) {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		start := time.Now()
		fmt.Fprintf(c, "POST %s HTTP/1.1\r\nHost: %s\r\nOrigin: %s\r\nContent-Type: %s\r\nContent-Length: 8\r\nConnection: close\r\n\r\n", path, addr, srv.URL, kind)
		for i, p := range parts {
			if i > 0 {
				time.Sleep(2 * bodyIdle / 3)
			}
			io.WriteString(c, p)
		}
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		data, err := io.ReadAll(c)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("%s: still held open", path)
		}
		answer, _, _ = strings.Cut(string(data), "\r\n")
		return answer, time.Since(start)
	}
	if a, took := send("/api/login", "application/json", "{"); !strings.Contains(a, "400") || took > 2*time.Second {
		t.Errorf("stalled: %q after %v", a, took)
	}
	if a, took := send("/api/login", "text/plain", "{"); !strings.Contains(a, "403") || took > 2*time.Second { // refused without reading it
		t.Errorf("stalled and refused: %q after %v", a, took)
	}
	if a, _ := send("/api/login", "application/json", "ab", "cd", "ef", "gh"); !strings.Contains(a, "200") {
		t.Errorf("slow but coming in: %q", a)
	}
}

func TestOnce(t *testing.T) {
	var ran atomic.Int32
	fail := false
	h := once(func(w http.ResponseWriter, r *http.Request) {
		ran.Add(1)
		time.Sleep(50 * time.Millisecond)
		if fail {
			httpError(w, errors.New("no"), http.StatusBadGateway)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	ask := func(id string) (int, string) {
		r := httptest.NewRequest("POST", "/api/send", nil)
		r.Header.Set("X-Once", id)
		w := httptest.NewRecorder()
		h(w, r)
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	var wg sync.WaitGroup
	for range 5 { // the repeats come while the first is still going
		wg.Go(func() {
			if code, body := ask("a1"); code != http.StatusOK || body != `{"ok":true}` {
				t.Errorf("a repeat got %d %s", code, body)
			}
		})
	}
	wg.Wait()
	if ask("a1"); ran.Load() != 1 {
		t.Fatalf("ran %d times, want once", ran.Load())
	}
	ask("")
	if ask(""); ran.Load() != 3 {
		t.Fatal("requests without an ID aren't repeats")
	}
	fail = true
	if code, _ := ask("b2"); code != http.StatusBadGateway {
		t.Fatalf("failed: got %d", code)
	}
	fail = false
	if code, _ := ask("b2"); code != http.StatusOK || ran.Load() != 5 {
		t.Fatal("one that failed can't be tried again")
	}
}

func TestPromptKey(t *testing.T) {
	a := Prompt{Title: "Bash command", Body: "touch one", Question: "Do you want to proceed?"}
	b, wrapped := a, a
	b.Body, wrapped.Body = "touch two", "touch\n  one"
	if a.key() == b.key() || a.key() != wrapped.key() {
		t.Fatal("the key has to follow the command, not how it's wrapped")
	}
	a.Tool = &ChatEvent{ID: "toolu_1"}
	if a.key() != "toolu_1" {
		t.Fatal("the tool call is the key when it's known")
	}
}

// Every user of the machine can see a command's arguments, so what you and Claude write must not be in them.
func TestTextNotInArguments(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	fake := []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + dir + "/args'\ncase \"$*\" in *load-buffer*|*haiku*) cat >> '" + dir + "/stdin';; esac\necho ok\n")
	for _, name := range []string{"tmux", "claude"} {
		os.WriteFile(filepath.Join(dir, name), fake, 0o700)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("TETHER_CLAUDE", filepath.Join(dir, "claude"))
	long := strings.Repeat("private ", 5000) // tmux takes 16 KB of arguments at most
	if err := sendText("claude-x-1", long+"message", false); err != nil {
		t.Fatal(err)
	}
	if err := sendKeys("claude-x-1", []string{"1", "lit:private answer", "Enter"}); err != nil {
		t.Fatal(err)
	}
	if _, err := haikuRun([32]byte{}, "rules", "private reply"); err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	stdin, _ := os.ReadFile(filepath.Join(dir, "stdin"))
	if strings.Contains(string(args), "private") || !strings.Contains(string(args), "paste-buffer") {
		t.Errorf("arguments: %s", clip(string(args), 2000))
	}
	if string(stdin) != long+"messageprivate answerprivate reply" {
		t.Errorf("stdin has %d bytes", len(stdin))
	}
}

// Claude Code ignores Enter while it reads pasted pictures, so Enter waits for their tags in the box.
func TestSendPicturesWaits(t *testing.T) {
	dir := t.TempDir()
	fake := "#!/bin/sh\ncd '" + dir + "'\ncase \"$*\" in\n" +
		"*load-buffer*) cat > /dev/null;;\n" +
		"*paste-buffer*) echo paste >> log;;\n" +
		"*Enter*) echo enter >> log;;\n" +
		"*capture-pane*) echo look >> log; printf '❯ [Image #1] [Image #2]\\n  done\\n❯ '; [ $(grep -c look log) -gt 2 ] && echo '[Image #3] [Image #4]';;\n" +
		"esac\nexit 0\n"
	os.WriteFile(filepath.Join(dir, "tmux"), []byte(fake), 0o700)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	for text, want := range map[string]string{
		"/up/a.jpg /up/b.PNG":       "look paste look look enter",
		"what is this /up/a.jpg":    "paste enter",
		"/up/a.jpg /up/invoice.pdf": "paste enter",
	} {
		os.Remove(filepath.Join(dir, "log"))
		if err := sendText("claude-x-1", text, false); err != nil {
			t.Fatal(err)
		}
		log, _ := os.ReadFile(filepath.Join(dir, "log"))
		if got := strings.Join(strings.Fields(string(log)), " "); got != want {
			t.Errorf("%q: %s, want %s", text, got, want)
		}
	}
}

func TestPushWithoutSession(t *testing.T) {
	var title, body, click string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct{ Title, Message, Click, Topic string }
		json.NewDecoder(r.Body).Decode(&m)
		title, body, click = m.Title, m.Message, m.Click
	}))
	defer srv.Close()
	cfgDir := filepath.Join(t.TempDir(), "tether")
	os.MkdirAll(cfgDir, 0o700)
	os.WriteFile(filepath.Join(cfgDir, "ntfy.env"), []byte("NTFY_URL="+srv.URL+"\nNTFY_TOPIC=T\nTETHER_URL=https://t.example\n"), 0o600)
	t.Setenv("XDG_CONFIG_HOME", filepath.Dir(cfgDir))
	cmdPush([]string{"", "tether is back online", "Reconnected after 4m."})
	if title != "tether is back online" || body != "Reconnected after 4m." || click != "https://t.example/" {
		t.Fatalf("title=%q body=%q click=%q", title, body, click)
	}
	cmdPush([]string{"claude-x-1", "t", "b"})
	if click != "https://t.example/#/s/claude-x-1" {
		t.Fatalf("click=%q", click)
	}
	r, w, _ := os.Pipe()
	stdin := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = stdin }()
	w.WriteString("Claude's reply")
	w.Close()
	if cmdPush([]string{"claude-x-1", "t", "-"}); body != "Claude's reply" { // startPush hands the body over on stdin
		t.Fatalf("body=%q", body)
	}
}

func TestPushDeleteAndWatch(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	var seq, method, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			Seq string `json:"sequence_id"`
		}
		json.NewDecoder(r.Body).Decode(&m)
		seq, method, path = m.Seq, r.Method, r.URL.Path
	}))
	defer srv.Close()
	cfgDir := filepath.Join(t.TempDir(), "tether")
	os.MkdirAll(cfgDir, 0o700)
	os.WriteFile(filepath.Join(cfgDir, "ntfy.env"), []byte("NTFY_URL="+srv.URL+"\nNTFY_TOPIC=T\n"), 0o600)
	t.Setenv("XDG_CONFIG_HOME", filepath.Dir(cfgDir))

	cmdPush([]string{"claude-x-1", "t", "b", "buttons"}) // a "needs you" alert carries the session's sequence ID
	if seq != "tether-claude-x-1" {
		t.Fatalf("sequence_id = %q", seq)
	}
	if _, err := os.Stat(filepath.Join(pushedDir(), "claude-x-1")); err != nil {
		t.Fatal("not marked as pushed")
	}
	cmdPush([]string{"--delete", "claude-x-1"})
	if method != "DELETE" || path != "/T/tether-claude-x-1" {
		t.Fatalf("delete: %s %s", method, path)
	}
	if _, err := os.Stat(filepath.Join(pushedDir(), "claude-x-1")); err == nil {
		t.Fatal("still marked as pushed")
	}
	cmdPush([]string{"", "tether is back online", "x"}) // other alerts aren't replaced or deleted
	if seq != "" {
		t.Fatalf("plain alert got sequence_id %q", seq)
	}

	if watched("claude-x-1") {
		t.Fatal("watched before any page looked")
	}
	markWatching("claude-x-1", true)
	if !watched("claude-x-1") {
		t.Fatal("not watched after a focused fetch")
	}
	old := time.Now().Add(-watchFresh - time.Second)
	os.Chtimes(filepath.Join(watchDir(), "claude-x-1"), old, old)
	if watched("claude-x-1") {
		t.Fatal("a stale fetch still counts as watching")
	}
	markWatching("claude-x-1", true)
	markWatching("claude-x-1", false)
	if watched("claude-x-1") {
		t.Fatal("still watched after unwatch")
	}
}

// A chat fetch that's still on its way when the page leaves the session must not hold its alerts back.
func TestUnwatchDuringFetch(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := &server{liveList: []liveSession{{Name: "claude-x-1", State: "working"}}, liveAt: time.Now().Add(time.Hour)}
	fetch := func() {
		s.handleChat(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/chat?name=claude-x-1&focus=1", nil))
	}
	leave := func() {
		s.handleUnwatch(httptest.NewRecorder(), httptest.NewRequest("POST", "/api/unwatch", strings.NewReader(`{"name":"claude-x-1"}`)))
	}
	done := make(chan struct{})
	s.liveMu.Lock() // the fetch waits here, looking the session up
	go func() { fetch(); close(done) }()
	time.Sleep(50 * time.Millisecond)
	leave()
	s.liveMu.Unlock()
	<-done
	if watched("claude-x-1") {
		t.Fatal("still watched after leaving")
	}
	if fetch(); !watched("claude-x-1") {
		t.Fatal("not watched after coming back")
	}
}

func pngBytes(t *testing.T, w, h int) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestRepoIcon(t *testing.T) {
	repo := t.TempDir()
	sub := filepath.Join(repo, "cmd", "x")
	os.MkdirAll(sub, 0o700)
	os.MkdirAll(filepath.Join(repo, ".git"), 0o700)
	os.MkdirAll(filepath.Join(repo, ".screens"), 0o700)
	want := func(path string) {
		t.Helper()
		got, v, ok := repoIcon(sub)
		if path == "" {
			if ok {
				t.Fatalf("repoIcon = %q, want none", got)
			}
			return
		}
		if !ok || got != path || v == "" {
			t.Fatalf("repoIcon = %q %q %v, want %q", got, v, ok, path)
		}
	}
	want("")
	if _, _, ok := repoIcon(t.TempDir()); ok {
		t.Fatal("icon outside a repo")
	}

	// names best first across the folders and one level down, icon-# by size, and no other icon-* file
	for _, f := range []string{"assets/icon-close.png", "static/x-logo.png", "app/assets/x-app-icon.png", "public/favicon.png",
		"static/apple-touch-icon.png", "public/icon.png", "static/icons/icon-192.png", "app/static/icon-512x512.png", ".github/logo.png"} {
		p := filepath.Join(repo, f)
		os.MkdirAll(filepath.Dir(p), 0o700)
		os.WriteFile(p, pngBytes(t, 64, 64), 0o600)
		if f == "assets/icon-close.png" {
			want("")
		} else {
			want(p)
		}
	}

	// a banner loses to anything squarer, and shows when it's all there is
	banner := filepath.Join(repo, ".github", "logo.png")
	os.WriteFile(banner, pngBytes(t, 64, 20), 0o600)
	want(filepath.Join(repo, "app", "static", "icon-512x512.png"))
	for _, d := range []string{"assets", "public", "static", "app"} {
		os.RemoveAll(filepath.Join(repo, d))
	}
	want(banner)
	os.WriteFile(banner, []byte(`<svg viewBox="0 0 64 20"/>`), 0o600) // not a PNG
	want("")
	os.WriteFile(filepath.Join(repo, ".github", "logo.svg"), []byte(`<svg xmlns="x" viewBox="0 0 64 20"/>`), 0o600)
	os.WriteFile(filepath.Join(repo, ".github", "icon.svg"), []byte(`<svg xmlns="x" viewBox="0 0 64 64"/>`), 0o600)
	want(filepath.Join(repo, ".github", "icon.svg"))
	os.RemoveAll(filepath.Join(repo, ".github"))

	// lookup order: .git, then the repo root, then .screens, then docs
	os.MkdirAll(filepath.Join(repo, "docs"), 0o700)
	os.WriteFile(filepath.Join(repo, "docs", "icon.png"), pngBytes(t, 64, 64), 0o600)
	want(filepath.Join(repo, "docs", "icon.png"))
	os.WriteFile(filepath.Join(repo, ".screens", "icon.png"), pngBytes(t, 64, 64), 0o600)
	want(filepath.Join(repo, ".screens", "icon.png"))
	os.Remove(filepath.Join(repo, ".screens", "icon.png"))
	os.Remove(filepath.Join(repo, "docs", "icon.png"))
	os.WriteFile(filepath.Join(repo, ".screens", "logo.png"), pngBytes(t, 64, 64), 0o600)
	want(filepath.Join(repo, ".screens", "logo.png"))
	os.WriteFile(filepath.Join(repo, "logo.svg"), []byte("<?xml version=\"1.0\"?>\n<svg xmlns=\"http://www.w3.org/2000/svg\"/>"), 0o600)
	want(filepath.Join(repo, "logo.svg"))
	os.WriteFile(filepath.Join(repo, ".git", "logo.png"), pngBytes(t, 64, 64), 0o600)
	want(filepath.Join(repo, ".git", "logo.png"))
	os.Remove(filepath.Join(repo, ".git", "logo.png"))
	os.Remove(filepath.Join(repo, "logo.svg"))

	// files that must not be served: a symlink, text named .png, a huge image, an oversize file
	secret := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(secret, pngBytes(t, 8, 8), 0o600)
	os.Symlink(secret, filepath.Join(repo, ".git", "logo.png"))
	os.WriteFile(filepath.Join(repo, "logo.png"), []byte("<html><script>alert(1)</script></html>"), 0o600)
	os.WriteFile(filepath.Join(repo, "logo.jpg"), pngBytes(t, 8, 8), 0o600) // a PNG named .jpg
	os.WriteFile(filepath.Join(repo, "logo.webp"), append([]byte("RIFF\x00\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x00\x00\x00\x00"), 0xff, 0xff, 0x00, 0xff, 0xff, 0x00), 0o600)
	os.WriteFile(filepath.Join(repo, "logo.svg"), []byte("not an svg"), 0o600)
	os.WriteFile(filepath.Join(repo, ".screens", "logo.svg"), append([]byte("<svg>"), make([]byte, iconMax)...), 0o600)
	os.Remove(filepath.Join(repo, ".screens", "logo.png"))
	os.WriteFile(filepath.Join(repo, ".screens", "logo.png"), pngBytes(t, iconMaxSide+1, 1), 0o600)
	want("")

	// a worktree's .git file leads to the main repo's git folder
	os.Remove(filepath.Join(repo, ".git", "logo.png"))
	os.WriteFile(filepath.Join(repo, ".git", "logo.png"), pngBytes(t, 32, 32), 0o600)
	wtGit := filepath.Join(repo, ".git", "worktrees", "wt")
	os.MkdirAll(wtGit, 0o700)
	os.WriteFile(filepath.Join(wtGit, "commondir"), []byte("../..\n"), 0o600)
	wt := t.TempDir()
	os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+wtGit+"\n"), 0o600)
	if got, _, ok := repoIcon(wt); !ok || got != filepath.Join(repo, ".git", "logo.png") {
		t.Fatalf("worktree icon = %q %v", got, ok)
	}

	if w, h, ok := webpSize(append([]byte("RIFF\x00\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x00\x00\x00\x00"), 0x3f, 0x00, 0x00, 0x1f, 0x00, 0x00)); !ok || w != 64 || h != 32 {
		t.Fatalf("webpSize = %d %d %v", w, h, ok)
	}
}

func TestLsIcon(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b", "c", "d") // deeper than findRepos looks
	os.MkdirAll(filepath.Join(deep, "repo", ".git"), 0o700)
	os.MkdirAll(filepath.Join(deep, "plain"), 0o700)
	os.WriteFile(filepath.Join(deep, "repo", "logo.png"), pngBytes(t, 64, 64), 0o600)
	w := httptest.NewRecorder()
	(&server{newRoot: root}).handleLs(w, httptest.NewRequest("GET", "/api/ls?dir=a/b/c/d", nil))
	var got struct{ Entries []FolderEntry }
	json.Unmarshal(w.Body.Bytes(), &got)
	if e := got.Entries; len(e) != 2 || e[0].Icon != "" || !e[1].Repo || e[1].Icon == "" {
		t.Fatalf("entries = %+v", e)
	}
}

func TestHandleIcon(t *testing.T) {
	repo := t.TempDir()
	os.MkdirAll(filepath.Join(repo, ".git"), 0o700)
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	os.WriteFile(filepath.Join(repo, "logo.svg"), svg, 0o600)
	s := &server{}
	w := httptest.NewRecorder()
	s.handleIcon(w, httptest.NewRequest("GET", "/api/icon?dir="+repo, nil))
	h := w.Header()
	if w.Code != 200 || h.Get("Content-Type") != "image/svg+xml" || !strings.Contains(h.Get("Content-Security-Policy"), "sandbox") || !bytes.Equal(w.Body.Bytes(), svg) {
		t.Fatalf("icon = %d %v %q", w.Code, h, w.Body.String())
	}
	for _, dir := range []string{"relative/path", t.TempDir()} {
		w := httptest.NewRecorder()
		s.handleIcon(w, httptest.NewRequest("GET", "/api/icon?dir="+dir, nil))
		if w.Code == 200 {
			t.Fatalf("icon served for %q", dir)
		}
	}
}

func TestSessionUsage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	reply := func(id string, in, out int64) string {
		return fmt.Sprintf(`{"type":"assistant","message":{"id":%q,"usage":{"input_tokens":%d,"cache_read_input_tokens":100,"cache_creation_input_tokens":10,"output_tokens":%d}}}`+"\n", id, in, out)
	}
	// one reply written as two lines counts once; a partial line waits for the rest
	os.WriteFile(path, []byte(reply("a", 5, 1)+reply("a", 5, 7)+`{"type":"user"}`+"\n"+reply("b", 3, 2)+`{"type":"assi`), 0o600)
	if u, _ := sessionUsage(path); u != (Usage{In: 8, CacheRead: 200, CacheWrite: 20, Out: 9}) {
		t.Fatalf("usage = %+v", u)
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`stant","message":{"id":"c","usage":{"input_tokens":1,"output_tokens":1}}}` + "\n")
	f.Close()
	if u, _ := sessionUsage(path); u != (Usage{In: 9, CacheRead: 200, CacheWrite: 20, Out: 10}) {
		t.Fatalf("usage after append = %+v", u)
	}
}

func TestSearchTranscripts(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TETHER_PROJECTS_DIR", dir)
	os.MkdirAll(filepath.Join(dir, "p"), 0o700)
	id := "11111111-2222-3333-4444-555555555555"
	path := filepath.Join(dir, "p", id+".jsonl")
	lines := `{"type":"user","cwd":"/x","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":"set up the Grafana box"}}
{"type":"assistant","timestamp":"2026-01-01T00:00:01Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t","name":"Bash","input":{"command":"grafana-only-in-a-tool"}}]}}
{"type":"assistant","timestamp":"2026-01-01T00:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":"Plug into port 2 and open Grafana."}]}}
`
	os.WriteFile(path, []byte(lines), 0o600)
	hits := searchTranscripts("grafana")
	if len(hits) != 2 || hits[0].Role != "claude" || hits[1].Role != "user" || hits[0].ID != id || hits[0].Snippet != "Plug into port 2 and open Grafana." {
		t.Fatalf("hits = %+v", hits)
	}
	// appended lines are found without rereading; a too-short query finds nothing
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"type":"user","timestamp":"2026-01-01T00:00:03Z","message":{"role":"user","content":"grafana again"}}` + "\n")
	f.Close()
	if hits := searchTranscripts("GRAFANA"); len(hits) != 3 {
		t.Fatalf("after append = %+v", hits)
	}
	if hits := searchTranscripts("p"); len(hits) != 0 {
		t.Fatalf("one letter = %+v", hits)
	}
	if s := snippet(strings.Repeat("a", 200)+"needle"+strings.Repeat("b", 200), strings.Repeat("a", 200)+"needle"+strings.Repeat("b", 200), 200, 6); !strings.HasPrefix(s, "…") || !strings.HasSuffix(s, "…") || !strings.Contains(s, "needle") {
		t.Fatalf("snippet = %q", s)
	}
}

func TestPINLock(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	s := &server{}
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("app")) })
	h := s.auth(ok)
	get := func(path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := get("/api/sessions"); w.Code != 200 {
		t.Fatalf("no PIN set: %d", w.Code)
	}
	if err := savePIN("123456"); err != nil {
		t.Fatal(err)
	}
	if w := get("/api/sessions"); w.Code != http.StatusUnauthorized {
		t.Fatalf("API without a cookie: %d", w.Code)
	}
	if w := get("/"); w.Code != 200 || !strings.Contains(w.Body.String(), "tether is locked") {
		t.Fatalf("page without a cookie: %d", w.Code)
	}
	if w := get("/login.js"); w.Body.String() != "app" {
		t.Fatal("the sign-in page's script must load without a cookie")
	}
	// a signed cookie gets in; a forged or old one doesn't
	p := s.pin.current()
	good := &http.Cookie{Name: authCookie, Value: cookieValue(p.Key, time.Now())}
	if w := get("/api/sessions", good); w.Body.String() != "app" {
		t.Fatalf("valid cookie: %d", w.Code)
	}
	if w := get("/api/sessions", &http.Cookie{Name: authCookie, Value: cookieValue([]byte("other key"), time.Now())}); w.Code != http.StatusUnauthorized {
		t.Fatal("cookie signed with another key got in")
	}
	if w := get("/api/sessions", &http.Cookie{Name: authCookie, Value: cookieValue(p.Key, time.Now().Add(-authLife-time.Hour))}); w.Code != http.StatusUnauthorized {
		t.Fatal("expired cookie got in")
	}
	// signing everyone out invalidates the old cookie
	newKey(p)
	if w := get("/api/sessions", good); w.Code != http.StatusUnauthorized {
		t.Fatal("cookie still works after signing everyone out")
	}
	// five wrong PINs lock sign-in, even for the right one
	p = s.pin.current()
	for range pinTries {
		if s.pin.check(p, "000000") == nil {
			t.Fatal("wrong PIN accepted")
		}
	}
	if err := s.pin.check(p, "123456"); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatalf("after %d wrong PINs: %v", pinTries, err)
	}
	s.pin.locked = time.Time{}
	if err := s.pin.check(p, "123456"); err != nil {
		t.Fatalf("right PIN after the lockout: %v", err)
	}
	// a burst of guesses at once gets no more than the allowed tries before the lockout refuses the rest
	s.pin.locked, s.pin.fails = time.Time{}, 0
	var wg sync.WaitGroup
	var tried atomic.Int32
	for range 4 * pinTries {
		wg.Go(func() {
			if err := s.pin.check(p, "000000"); err != nil && err.Error() == "wrong PIN" {
				tried.Add(1)
			}
		})
	}
	wg.Wait()
	if n := tried.Load(); n != pinTries || s.pin.locked.IsZero() {
		t.Fatalf("a burst of %d guesses had %d checked, want %d", 4*pinTries, n, pinTries)
	}
	s.pin.locked = time.Time{}
	// each lockout before a right PIN is twice as long, up to the longest
	s.pin.fails, s.pin.locks = 0, 0
	for _, want := range []time.Duration{pinLockout, 2 * pinLockout, 4 * pinLockout, 8 * pinLockout, pinLockMax, pinLockMax} {
		s.pin.locked = time.Time{}
		for range pinTries {
			s.pin.check(p, "000000")
		}
		if left := time.Until(s.pin.locked).Round(time.Minute); left != want {
			t.Fatalf("locked for %v, want %v", left, want)
		}
	}
	// setting the PIN again on the machine ends a lockout, and closes the sockets signed in before it
	old := httptest.NewRequest("GET", "/ws", nil)
	old.AddCookie(&http.Cookie{Name: authCookie, Value: cookieValue(p.Key, time.Now())})
	if !s.mayStay(old) {
		t.Fatal("a signed-in socket can't stay")
	}
	savePIN("123456")
	if err := s.pin.check(s.pin.current(), "123456"); err != nil {
		t.Fatalf("after setting the PIN again: %v", err)
	}
	if s.mayStay(old) {
		t.Fatal("a socket from before the new PIN stays open")
	}
	// a PIN file that can't be read locks tether instead of opening it
	os.WriteFile(pinPath(), []byte("not json"), 0o600)
	if w := get("/api/sessions"); w.Code != http.StatusUnauthorized {
		t.Fatalf("unreadable PIN file let a request in: %d", w.Code)
	}
	if err := s.pin.check(s.pin.current(), "123456"); err == nil {
		t.Fatal("sign-in worked with an unreadable PIN file")
	}
	if err := cmdPin([]string{"--clear"}); err != nil || s.pin.current() != nil {
		t.Fatal("pin --clear left a PIN")
	}
}

func TestPushToggle(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := &server{}
	for _, on := range []bool{false, true} {
		r := httptest.NewRequest("POST", "/api/push", strings.NewReader(fmt.Sprintf(`{"on":%v}`, on)))
		r.Header.Set("Content-Type", "application/json")
		s.handlePush(httptest.NewRecorder(), r)
		if pushOff() == on {
			t.Fatalf("set on=%v, pushOff()=%v", on, pushOff())
		}
	}
}

func TestToolCall(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	os.WriteFile(path, []byte(`{"type":"user","message":{"content":"mentions \"toolu_2\" in text"}}`+"\n"+
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"/a"}},{"type":"tool_use","id":"toolu_2","name":"Bash","input":{"command":"ls"}}]}}`), 0o600)
	name, in, err := toolCall(path, "toolu_2")
	if err != nil || name != "Bash" || string(in) != `{"command":"ls"}` {
		t.Fatalf("got %q %s %v", name, in, err)
	}
	if _, _, err := toolCall(path, "toolu_9"); err == nil {
		t.Fatal("missing id found")
	}
}

func TestClientKind(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if !onMobile() {
		t.Fatal("no record should allow alerts")
	}
	now := time.Now()
	markClient("Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Mobile/15E148", now.Add(-time.Minute))
	if !onMobile() {
		t.Fatal("phone not recorded")
	}
	markClient("Mozilla/5.0 (X11; Linux x86_64) Chrome/154.0.0.0", now)
	if onMobile() {
		t.Fatal("desktop not recorded")
	}
	markClient("Mozilla/5.0 (Linux; Android 15) Mobile", now.Add(-30*time.Second)) // older touch: a background phone tab
	if onMobile() {
		t.Fatal("older touch overrode a newer one")
	}
}

func TestReplySigning(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	key, err := replyKey()
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := replyKey(); !bytes.Equal(key, again) {
		t.Fatal("key not kept")
	}
	body := signReply(key, "p", "claude-x-1", "toolu_1", 2, "Yes, and don't ask again")
	r, err := parseReply(key, body)
	if err != nil || r.kind != "p" || r.name != "claude-x-1" || r.id != "toolu_1" || r.n != 2 || r.hash != labelHash("Yes, and don't ask again") {
		t.Fatalf("got %+v %v", r, err)
	}
	if _, err := parseReply(key, strings.Replace(body, ".2.", ".3.", 1)); err == nil {
		t.Fatal("changed option accepted")
	}
	if _, err := parseReply(make([]byte, 32), body); err == nil {
		t.Fatal("other key accepted")
	}
	if _, err := parseReply(key, "junk"); err == nil {
		t.Fatal("junk accepted")
	}
}

func TestTranscribe(t *testing.T) {
	var gotPath, gotAuth, gotModel, gotFile, gotAudio string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth, gotModel = r.URL.Path, r.Header.Get("Authorization"), r.FormValue("model")
		if f, h, err := r.FormFile("file"); err == nil {
			b, _ := io.ReadAll(f)
			gotFile, gotAudio = h.Filename, string(b)
		}
		w.Write([]byte(`{"text":" hello there "}`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if sttConfig() != nil {
		t.Fatal("no file should mean no transcription server")
	}
	os.MkdirAll(filepath.Join(dir, "tether"), 0o700)
	os.WriteFile(filepath.Join(dir, "tether", "stt.env"), []byte("STT_URL="+srv.URL+"/v1\nSTT_KEY=k1\n"), 0o600)
	text, err := transcribe(t.Context(), sttConfig(), []byte("AUDIO"), "mp4")
	if err != nil || text != "hello there" || gotPath != "/v1/audio/transcriptions" || gotAuth != "Bearer k1" ||
		gotModel != "whisper-1" || gotFile != "speech.mp4" || gotAudio != "AUDIO" {
		t.Fatalf("%q %v path=%s auth=%s model=%s file=%s audio=%s", text, err, gotPath, gotAuth, gotModel, gotFile, gotAudio)
	}
}

func TestTTS(t *testing.T) {
	var gotPath, gotAuth, gotKey string
	var gotBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth, gotKey = r.URL.String(), r.Header.Get("Authorization"), r.Header.Get("xi-api-key")
		json.NewDecoder(r.Body).Decode(&gotBody)
		w.Write([]byte("MP3"))
	}))
	defer srv.Close()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if ttsConfig() != nil {
		t.Fatal("no file should mean no server voice")
	}
	os.MkdirAll(filepath.Join(dir, "tether"), 0o700)
	write := func(s string) { os.WriteFile(filepath.Join(dir, "tether", "tts.env"), []byte(s), 0o600) }

	write("TTS_URL=" + srv.URL + "/v1\nTTS_KEY=k1\nTTS_VOICE=alloy\n")
	audio, err := ttsSay(t.Context(), ttsConfig(), "hello there")
	if err != nil || string(audio) != "MP3" || gotPath != "/v1/audio/speech" || gotAuth != "Bearer k1" ||
		gotBody["voice"] != "alloy" || gotBody["input"] != "hello there" || gotBody["model"] != "tts-1" || gotBody["response_format"] != "mp3" {
		t.Fatalf("openai: %q %v path=%s auth=%s body=%v", audio, err, gotPath, gotAuth, gotBody)
	}
	// a restart keeps it: said again from disk, without the voice server
	clear(ttsCache.m)
	gotPath = ""
	if audio, err := ttsSay(t.Context(), ttsConfig(), "hello there"); err != nil || string(audio) != "MP3" || gotPath != "" {
		t.Fatalf("from disk: %q %v path=%s", audio, err, gotPath)
	}

	write("TTS_PROVIDER=elevenlabs\nTTS_URL=" + srv.URL + "/v1\nTTS_KEY=k2\nTTS_VOICE=abc123\n")
	if _, err := ttsSay(t.Context(), ttsConfig(), "hi"); err != nil || gotPath != "/v1/text-to-speech/abc123?output_format=mp3_44100_128" ||
		gotKey != "k2" || gotBody["text"] != "hi" || gotBody["model_id"] != "eleven_flash_v2_5" {
		t.Fatalf("elevenlabs: %v path=%s key=%s body=%v", err, gotPath, gotKey, gotBody)
	}

	write("TTS_PROVIDER=other\nTTS_VOICE=x\n")
	if ttsConfig() != nil {
		t.Fatal("unknown provider accepted")
	}
}

func TestGitStatus(t *testing.T) {
	g := parseGitStatus("# branch.oid 0123456789abcdef\n# branch.head main\n# branch.upstream origin/main\n# branch.ab +2 -1\n1 .M N... 100644 100644 100644 a b say.go\n")
	if *g != (gitInfo{Branch: "main", Dirty: true, Ahead: 2, Behind: 1}) {
		t.Errorf("parsed %+v", *g)
	}
	if g := parseGitStatus("# branch.oid 0123456789abcdef\n# branch.head (detached)\n"); *g != (gitInfo{Branch: "0123456"}) {
		t.Errorf("detached %+v", *g)
	}
	repo := t.TempDir()
	if gitStatus(repo) != nil || projectName(repo) != filepath.Base(repo) {
		t.Fatal("not a repo")
	}
	for _, args := range [][]string{{"init", "-q", "-b", "trunk"}, {"commit", "-q", "--allow-empty", "-m", "x"}} {
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	sub := filepath.Join(repo, "a", "b")
	os.MkdirAll(sub, 0o700)
	os.WriteFile(filepath.Join(repo, "new.txt"), []byte("x"), 0o600)
	if g := readGitStatus(sub); g == nil || g.Branch != "trunk" || !g.Dirty || projectName(sub) != filepath.Base(repo) {
		t.Fatalf("repo: %+v %s", g, projectName(sub))
	}
	// a repo's config can't make tether run a program
	marker := filepath.Join(t.TempDir(), "ran")
	exec.Command("git", "-C", repo, "config", "core.fsmonitor", "touch "+marker).Run()
	readGitStatus(repo)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("core.fsmonitor ran")
	}
	// nor the filters files go through
	exec.Command("git", "-C", repo, "config", "filter.x.clean", "touch "+marker+"; cat").Run()
	os.MkdirAll(filepath.Join(repo, ".git", "info"), 0o700)
	os.WriteFile(filepath.Join(repo, ".git", "info", "attributes"), []byte("* filter=x\n"), 0o600)
	names, _ := filepath.Glob(filepath.Join(repo, "*"))
	for _, name := range names { // git only runs them on files that look changed
		os.Chtimes(name, time.Now(), time.Now().Add(time.Hour))
	}
	if readGitStatus(repo) == nil {
		t.Fatal("no status with a filter in the config")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the repo's filter ran")
	}
	exec.Command("git", "-C", repo, "status").Run()
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("the filter doesn't run in a plain git status, so this tests nothing")
	}
}

// A repo's config can name the program that checks its commits' signatures: reading the history must
// not start it.
func TestGitSignature(t *testing.T) {
	t.Setenv("GIT_CONFIG_COUNT", "0") // or a gpg.program set there is used in place of the repo's
	repo, marker := t.TempDir(), filepath.Join(t.TempDir(), "ran")
	prog := filepath.Join(t.TempDir(), "gpg")
	os.WriteFile(prog, []byte("#!/bin/sh\ntouch '"+marker+"'\nexit 1\n"), 0o700)
	git := func(stdin string, args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("", "init", "-q")
	who := "t <t@example.com> 1700000000 +0000"
	commit := git("tree "+git("", "write-tree")+"\nauthor "+who+"\ncommitter "+who+"\ngpgsig -----BEGIN PGP SIGNATURE-----\n \n x\n -----END PGP SIGNATURE-----\n\nsigned\n", "hash-object", "-t", "commit", "-w", "--stdin")
	git("", "update-ref", "HEAD", commit)
	git("", "config", "log.showSignature", "true")
	git("", "config", "gpg.program", prog)
	f, err := openSessionFiles(repo)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if l := f.log(); len(l) != 1 || l[0].Subject != "signed" {
		t.Fatalf("log: %+v", l)
	}
	if c, err := f.commit(commit); err != nil || c.Subject != "signed" {
		t.Fatalf("commit: %+v %v", c, err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the repo's gpg.program ran")
	}
	git("", "log")
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("it doesn't run in a plain git log, so this tests nothing")
	}
}

func TestSayText(t *testing.T) {
	for in, want := range map[string]string{
		"Ran it in tmux, e.g. with sudo, etc. Then pushed PR #42.":               "Ran it in tee mux, for example with sue do, et cetera. Then pushed P R number forty-two.",
		"It costs $5 vs $1.50 or ~$2k, i.e. cheap & fast":                        "It costs five dollars versus one dollar fifty or about two thousand dollars, that is cheap and fast",
		"main -> prod, uptime >= 99%, runs 24/7 at 1920x1080 and 0x10":           "main to prod, uptime at least ninety-nine percent, runs twenty four seven at nineteen twenty by ten eighty and 0x10",
		"Edit the README and JSON via the CLI w/o the API, ~5 min":               "Edit the reed me and jason via the C L I without the A P I, about five minutes",
		"It hit 72°F, +3 from > 60":                                              "It hit seventy-two degrees Fahrenheit, plus three from more than sixty",
		"README.md, .gitignore and .env.example":                                 "reed me dot M D, dot git ignore and dot E N V dot example",
		"Fixed cmd/web/server.js and vite.config.ts.":                            "Fixed server dot J S and veet dot config dot T S.",
		"useState in .github/workflows/test.yml":                                 "use State in test dot Y M L",
		"see https://www.example.com/docs/x?y=1, then /health":                   "see example dot com, then slash health",
		"I've read it, let me read the read-only copy":                           "I've red it, let me reed the reed only copy",
		"It's done. Go on, and/or stop... ok":                                    "It's done. Go on, and/or stop... ok",
		"Python3 on macOS":                                                       "Python three on mac O S",
		"Put it on VLAN 20, then the other VLANs":                                "Put it on vee lan twenty, then the other vee lans",
		"PR #1646 adds the social-preview and DNSSEC, 1000 of 2005":              "P R number sixteen forty-six adds the social preview and D N S sec, one thousand of two thousand five",
		"9.5M IPs in 2h30m, the binary is 17.9MB, 100Mbps at 2.4GHz, 500µs":      "nine point five million IPs in two hours thirty minutes, the binary is seventeen point nine megabytes, one hundred megabits per second at two point four gigahertz, five hundred microseconds",
		"$1,250.50, $0.99, $1.5M, €40 and ¥500":                                  "twelve fifty dollars fifty, ninety-nine cents, one point five million dollars, forty euros and five hundred yen",
		"1/2, 3/4, 8/8 and 5/12, on 12/19 and 1/2/2027, at 16:9":                 "one half, three quarters, eight out of eight and five out of twelve, on December nineteenth and January second, twenty twenty seven, at sixteen by nine",
		"a != b && c == d || e, @alice or bob@example.com ✅":                     "a not equal to b and c equals d or e, at alice or bob at example dot com",
		"localhost:3000, 192.0.2.1:8080/x, C#, C++, H.264 at 4K with 2FA, TL;DR": "localhost port three thousand, one hundred ninety-two dot zero dot two dot one port eighty eighty, C sharp, C plus plus, H two sixty-four at four K with two F A, T L D R",
		"In geoip, the geo data":                                                 "In jee oh I P, the jee oh data",
	} {
		if got := sayText(in); got != want {
			t.Errorf("%q:\n got %q\nwant %q", in, got, want)
		}
	}
	if got := splitSpeech(sayAbbrevs("I fixed it, e.g. the tests and the docs. All good now, nothing left.")); len(got) != 2 {
		t.Errorf("e.g. split a sentence: %q", got)
	}
}

func TestSayNumbers(t *testing.T) {
	for in, want := range map[string]string{
		"100% — December 13th, 5:30 PM.":            "one hundred percent — December thirteenth, five thirty PM.",
		"about 2–4s, 3.7s for two, 2.5s for one":    "about two to four seconds, three point seven seconds for two, two point five seconds for one",
		"1-2s sooner, 1s later":                     "one to two seconds sooner, one second later",
		"2–4 hours from now":                        "two to four hours from now",
		"moved 3.5 GB across 1,204 files in 2h 14m": "moved three point five gigabytes across twelve oh four files in two hours fourteen minutes",
		"back in the 1990s and 2000s":               "back in the nineteen nineties and two thousands",
		"at 11:05 am, 7:00 and 21st, 22nd, 3rd":     "at eleven oh five AM, seven o'clock and twenty-first, twenty-second, third",
		"v1.7.0 is 3x faster, 250ms, 0042":          "version one point seven point zero is three times faster, two hundred fifty milliseconds, zero zero four two",
		"2026-12-13":                                "December thirteenth, twenty twenty-six",
		"open http://127.0.0.1:8080 at 10:30:45":    "open http://one hundred twenty-seven dot zero dot zero dot one:eighty eighty at ten:thirty:forty-five",
		"3–5 min, 5 min, at 5pm or 9 a.m., 1x, -5":  "three to five minutes, five minutes, at five PM or nine AM, one times, minus five",
		"12:5 and 25:00":                            "twelve:five and twenty-five:zero zero",
		"Python3 and Python3.12 on IPv6, v2, md5":   "Python three and Python three point one two on IPv six, version two, md five",
		"commit b536321 and abc1234 stay":           "commit b536321 and abc1234 stay",
	} {
		if got := sayNumbers(in); got != want {
			t.Errorf("%q:\n got %q\nwant %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"Done, dude. The tests pass. Ship it?":                                                       "Done, dude. The tests pass. Ship it?",
		"Alright bro, a linked list is a chain of nodes. Each points to the next one in line.":       "Alright bro, a linked list is a chain of nodes.|Each points to the next one in line.",
		"Yep. All good here, the build is green and pushed.":                                         "Yep. All good here, the build is green and pushed.",
		"No punctuation at the end":                                                                  "No punctuation at the end",
		"I bumped it to version 1.2 and pushed it to the remote. Then the suite ran in 3.7 seconds.": "I bumped it to version 1.2 and pushed it to the remote.|Then the suite ran in 3.7 seconds.",
		"...and that's it for the build today.":                                                      "...and that's it for the build today.",
	} {
		if got := strings.Join(splitSpeech(in), "|"); got != want {
			t.Errorf("split %q:\n got %q\nwant %q", in, got, want)
		}
	}
}

func TestLoginNeeded(t *testing.T) {
	dir := t.TempDir()
	write := func(lines ...string) string {
		p := filepath.Join(dir, "t.jsonl")
		os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
		return p
	}
	user := `{"type":"user","message":{"role":"user","content":"say hi"}}`
	expired := `{"type":"assistant","isApiErrorMessage":true,"error":"authentication_failed","message":{"model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"Login expired · Please run /login"}]}}`
	reply := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}`
	tail := `{"type":"last-prompt"}`
	cases := []struct {
		name  string
		lines []string
		want  bool
	}{
		{"expired, then bookkeeping lines", []string{user, expired, tail, `{"type":"mode"}`}, true},
		{"a normal reply", []string{user, reply, tail}, false},
		{"resent after the error", []string{user, expired, user}, false},
		{"signed in and answered", []string{user, expired, user, reply}, false},
		{"a subagent's own error", []string{user, reply, strings.Replace(expired, `"type":"assistant"`, `"type":"assistant","isSidechain":true`, 1)}, false},
	}
	for _, c := range cases {
		if got := loginNeeded(write(c.lines...)); got != c.want {
			t.Errorf("%s: loginNeeded = %v, want %v", c.name, got, c.want)
		}
	}
	if loginNeeded(filepath.Join(dir, "missing.jsonl")) {
		t.Error("a missing transcript needs no login")
	}
}

func TestParseLoginScreen(t *testing.T) {
	rule := strings.Repeat("▔", 60)
	link := "https://claude.ai/oauth/authorize?abc123-example"
	screens := map[string][]string{
		"menu":    {"❯ say hi", "∷ Login expired · Please run /login", rule, "  Login", "  Claude Code can be used with your Claude subscription or billed based on API usage through your", "  Console account.", "", "  Select login method:", "", "  ❯ 1. Claude account with subscription · Individual, Team, or Enterprise", "    2. Anthropic Console account · API usage billing", "    3. 3rd-party platform · Bedrock, Microsoft Foundry, Google Vertex AI", "", "  esc to cancel"},
		"link":    {"∷ Login expired · Please run /login", rule, "  Login", "", "  Browser didn't open? Use the URL below to sign in (c to copy)", "", link, "", "  Hold Shift (Option in iTerm2, Fn in Terminal.app) while selecting to use your terminal's native", "  copy", "", "  Paste code here if prompted", "  >", "", "  esc to cancel"},
		"refused": {rule, "  Login", "", "  ✘ OAuth error: That code wasn't accepted. It may be incomplete, expired, already used, or from", "    an earlier sign-in attempt. Sign in again to get a new code.", "", "  Press Enter to retry", "", "  esc to cancel"},
		"signed":  {rule, "  Login", "", "  Login successful. Press Enter to continue…"},
		// the same words higher up in the conversation, with the normal prompt at the bottom
		"quoted": append([]string{"  Paste code here if prompted", link, "  Select login method:", "  ✘ OAuth error: nope", "  Login successful."}, strings.Split(strings.Repeat("filler line\n", 15)+"❯ \n  ⏵⏵ auto mode on", "\n")...),
	}
	if sc, ok := parseLoginScreen(screens["menu"]); !ok || sc.Menu == nil || len(sc.Menu.Options) != 3 || !strings.HasPrefix(sc.Menu.Options[0].Label, "Claude account with subscription") {
		t.Errorf("menu: %+v %v", sc, ok)
	}
	if sc, ok := parseLoginScreen(screens["link"]); !ok || sc.URL != link {
		t.Errorf("link: %+v %v", sc, ok)
	}
	if sc, ok := parseLoginScreen(screens["refused"]); !ok || sc.Error != "That code wasn't accepted. It may be incomplete, expired, already used, or from an earlier sign-in attempt. Sign in again to get a new code." {
		t.Errorf("refused: %+v %v", sc, ok)
	}
	if sc, ok := parseLoginScreen(screens["signed"]); !ok || !sc.Signed {
		t.Errorf("signed: %+v %v", sc, ok)
	}
	if sc, ok := parseLoginScreen(screens["quoted"]); ok {
		t.Errorf("quoted words read as a login screen: %+v", sc)
	}
}

// A reply that re-sent a big context uncached is marked once; the cache's TTL comes from what it wrote.
func TestCacheMiss(t *testing.T) {
	miss := `{"type":"assistant","timestamp":"2026-01-02T03:04:05Z","message":{"id":"m1","content":[{"type":"text","text":"hi"}],"usage":{"input_tokens":3,"cache_creation_input_tokens":90000,"cache_read_input_tokens":8000,"output_tokens":5,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":90000}}}}` + "\n"
	hit := `{"type":"assistant","timestamp":"2026-01-02T03:05:05Z","message":{"id":"m2","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":3,"cache_creation_input_tokens":500,"cache_read_input_tokens":98000,"output_tokens":5}}}` + "\n"
	ev := lineEvents([]byte(miss), 0)
	if len(ev) != 2 || ev[0].K != "cache" || ev[0].ID != "m1" || ev[0].N != 98000 {
		t.Fatalf("miss = %+v", ev)
	}
	if ev := lineEvents([]byte(hit), 0); len(ev) != 1 || ev[0].K != "text" {
		t.Fatalf("hit = %+v", ev)
	}
	path := filepath.Join(t.TempDir(), "t.jsonl")
	os.WriteFile(path, []byte(miss+hit), 0o600)
	if _, c := sessionUsage(path); c == nil || c.At != "2026-01-02T03:05:05Z" || c.TTL != 3600 {
		t.Fatalf("cache = %+v", c)
	}
}

func TestBlockedMessage(t *testing.T) {
	line := func(apiError, stop, text string) string {
		return `{"type":"assistant","isApiErrorMessage":` + apiError + `,"message":{"role":"assistant","stop_reason":"` + stop + `","content":[{"type":"text","text":"` + text + `"}]}}`
	}
	long := "API Error: Opus 5's safeguards flagged this message (https://www.anthropic.com/legal/aup). Our intentionally broad safeguards allow us to deliver more capabilities faster."
	for _, c := range []struct{ name, line, want string }{
		{"blocked", line("true", "refusal", long), "⚠️ Opus 5's safeguards blocked this message. Reword it or switch models."},
		{"new wording", line("true", "refusal", "API Error: Something else."), "⚠️ Claude's safeguards blocked this message. Reword it or switch models."},
		{"another API error", line("true", "stop_sequence", "API Error: Something odd"), "⚠️ Something odd"},
		{"a reply quoting it", line("false", "end_turn", long), long},
		{"a reply cut off by it", line("false", "refusal", "Half a reply"), "Half a reply"},
	} {
		if ev := lineEvents([]byte(c.line), 0); len(ev) != 1 || ev[0].K != "text" || ev[0].Text != c.want {
			t.Errorf("%s: got %+v", c.name, ev)
		} else if ev[0].Error != (c.want != long && strings.HasPrefix(c.want, "⚠️")) {
			t.Errorf("%s: Error = %v", c.name, ev[0].Error)
		}
	}
	switched := `{"type":"system","subtype":"model_refusal_fallback","content":"long","originalModel":"claude-opus-5-5","fallbackModel":"claude-opus-5"}`
	if ev := lineEvents([]byte(switched), 0); len(ev) != 1 || ev[0].K != "flagged" || ev[0].Text != "⚠️ Opus 5.5's safeguards flagged this. Opus 5 is answering instead." {
		t.Errorf("switched model: got %+v", ev)
	}
	for id, want := range map[string]string{"claude-opus-4-8": "Opus 4.8", "claude-haiku-4-5-20251001": "Haiku 4.5", "claude-opus-4-20250514": "Opus 4", "claude-opus-5-5[1m]": "Opus 5.5", "": "Claude", "other": "other"} {
		if got := modelName(id); got != want {
			t.Errorf("modelName(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestErrorText(t *testing.T) {
	for _, c := range []struct{ kind, text, want string }{
		{"server_error", "API Error: 529 Overloaded. This is a server-side issue, usually temporary.", "🔥 Claude's servers are overloaded. Try again in a moment."},
		{"server_error", "API Error: 500 Internal server error. This is a server-side issue.", "🔌 Claude's servers had a problem. Try again in a moment."},
		{"server_error", "API Error: Server error mid-response. The response above may be incomplete.", "🔌 Claude's reply was cut off by a server error. Ask it to continue."},
		{"server_error", "API Error: Connection refused — a firewall or proxy may be blocking it (ECONNREFUSED)", "🔌 Couldn't reach Claude. Check this machine's internet connection, then try again."},
		{"rate_limit", "API Error: Request rejected (429) · Rate limited", "⏳ Too many requests right now. Try again in a minute."},
		{"rate_limit", "You've hit your session limit · resets 5pm", "⏳ You've hit your session limit · resets 5pm"},
		{"billing_error", "Credit balance is too low", "💳 Your credit balance is too low. Add funds to keep going."},
		{"authentication_failed", "Login expired · Please run /login", "🔑 Claude Code is signed out. Sign in again to keep going."},
		{"invalid_request", "Prompt is too long · the request is ~250000 tokens", "📦 This conversation is too long for Claude. Send /compact or /clear."},
		{"unknown", "API Error: Output blocked by content filtering policy", "⚠️ A content filter blocked Claude's reply. Reword your message and try again."},
	} {
		if got := errorText([]byte(`"`+c.kind+`"`), c.text); got != c.want {
			t.Errorf("errorText(%s, %q) = %q, want %q", c.kind, c.text, got, c.want)
		}
	}
}

func TestRetryText(t *testing.T) {
	for in, want := range map[string]string{
		"✻ 529 Overloaded · retrying in 5s · attempt 4/10\n  ⎿  If it persists, check status":                             "⚠️ 529 Overloaded, trying again (4 of 10)",
		"✻ Connection refused — a firewall or proxy may be blocking it (ECONNREFUSED) · retrying in 3s ·\n  attempt 4/10": "⚠️ Connection refused, trying again (4 of 10)",
		"✻ 500 Internal server error ·\n  retrying in 12s ·\n  attempt 7/10":                                              "⚠️ 500 Internal server error, trying again (7 of 10)",
		"● It said 529 Overloaded · retrying in 5s · attempt 4/10":                                                        "",
		"✻ Thinking… (7s)": "",
		"":                 "",
	} {
		if got := retryText(strings.Split(in, "\n")); got != want {
			t.Errorf("retryText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPluginPrompt(t *testing.T) {
	screen := strings.Repeat("─", 60) + `
  LSP plugin recommendation

  LSP provides code intelligence like go-to-definition and error checking

  Plugin: gopls-lsp
  Triggered by: .go files

  Install this LSP plugin?
  ❯ 1. Not now
    2. Yes, install
    3. Never for this plugin
    4. Disable all LSP recommendations

  enter to confirm · esc to cancel`
	p, ok := parsePrompt(strings.Split(screen, "\n"))
	if !ok || !p.cancel || p.Title != pluginPrompt || p.Question != "Install this LSP plugin?" || len(p.Options) != 4 || !strings.Contains(p.Body, "Plugin: gopls-lsp") {
		t.Errorf("got %+v, %v", p, ok)
	}
}

func TestLoginExpiry(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	if loginExpiring(loginWarning) != 0 {
		t.Error("a warning without credentials")
	}
	for _, c := range []struct {
		left time.Duration
		want bool
	}{{30 * 24 * time.Hour, false}, {4 * 24 * time.Hour, true}, {time.Hour, true}, {-time.Hour, false}} {
		at := time.Now().Add(c.left).UnixMilli()
		os.WriteFile(filepath.Join(dir, ".credentials.json"), fmt.Appendf(nil, `{"claudeAiOauth":{"expiresAt":1,"refreshTokenExpiresAt":%d}}`, at), 0o600)
		if got := loginExpiring(loginWarning); (got == at) != c.want {
			t.Errorf("%v left: got %d, want a warning: %v", c.left, got, c.want)
		}
	}
	for d, want := range map[time.Duration]string{20 * time.Minute: "less than an hour", time.Hour: "1 hour", 23*time.Hour + 50*time.Minute: "24 hours"} {
		if got := hoursLeft(d); got != want {
			t.Errorf("hoursLeft(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestPushKinds(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cfgDir := filepath.Join(t.TempDir(), "tether")
	os.MkdirAll(cfgDir, 0o700)
	t.Setenv("XDG_CONFIG_HOME", filepath.Dir(cfgDir))
	if pushWanted(pushDone) {
		t.Error("wanted without ntfy set up")
	}
	os.WriteFile(filepath.Join(cfgDir, "ntfy.env"), []byte("NTFY_URL=https://x\nNTFY_TOPIC=T\n"), 0o600)
	set := func(body string) int {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/api/push", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		(&server{}).handlePush(w, r)
		return w.Code
	}
	for _, k := range pushKinds {
		if !pushWanted(k) {
			t.Errorf("%s is off by default", k)
		}
	}
	set(`{"kind":"done","on":false}`)
	set(`{"kind":"online","on":false}`)
	set(`{"kind":"online","on":true}`)
	if pushWanted(pushDone) || !pushWanted(pushOnline) || !pushWanted(pushNeeds) || pushOff() {
		t.Errorf("muted = %v, want only done", pushMuted())
	}
	if set(`{"kind":"nope","on":false}`) != 400 {
		t.Error("an unknown kind was taken")
	}
	set(`{"on":false}`)
	if pushWanted(pushNeeds) {
		t.Error("wanted while all alerts are off")
	}
	set(`{"on":true}`)
	if !pushWanted(pushNeeds) || pushWanted(pushDone) {
		t.Error("turning alerts back on lost the kinds")
	}
}

func TestTurnPush(t *testing.T) {
	for _, c := range []struct{ err, text, kind, title, body string }{
		{"", "All done.", pushDone, "x finished", "All done."},
		{"", "It said Opus 5's safeguards flagged this message.", pushDone, "x finished", "It said Opus 5's safeguards flagged this message."},
		{"", "", pushDone, "x finished", "Claude finished its turn."},
		{"authentication_failed", "Login expired · Please run /login", pushLogin, "x needs you to sign in", "Claude Code's login expired. Open the session in Tether to sign in again."},
		{"invalid_request", "API Error: Opus 5's safeguards flagged this message (https://www.anthropic.com/legal/aup).", pushError, "x stopped", "⚠️ Opus 5's safeguards blocked this message. Reword it or switch models."},
		{"invalid_request", "API Error: Haiku 4.5 can't help with this. Start a new session to continue.\n\nLearn more: https://www.anthropic.com/legal/aup", pushError, "x stopped", "⚠️ Haiku 4.5's safeguards blocked this message. Reword it or switch models."},
		{"billing_error", "Credit balance is too low", pushError, "x stopped", "💳 Your credit balance is too low. Add funds to keep going."},
	} {
		var kind json.RawMessage
		if c.err != "" {
			kind = json.RawMessage(`"` + c.err + `"`)
		}
		if k, title, body := turnPush("x", kind, c.text); k != c.kind || title != c.title || body != c.body {
			t.Errorf("%s %q: got %q, %q, %q", c.err, c.text, k, title, body)
		}
	}
}

func TestProjectsDir(t *testing.T) {
	t.Setenv("TETHER_PROJECTS_DIR", "")
	t.Setenv("HOME", "/home/x")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if got := projectsDir(); got != "/home/x/.claude/projects" {
		t.Errorf("default: %s", got)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "/moved")
	if got := projectsDir(); got != "/moved/projects" {
		t.Errorf("moved: %s", got)
	}
}

func TestAppIcon(t *testing.T) {
	static, _ := fs.Sub(webFS, "assets/web")
	get := func(url string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handleAppIcon(http.FileServerFS(static))(w, httptest.NewRequest("GET", url, nil))
		return w
	}
	for _, name := range []string{"apple-touch-icon", "icon-192", "icon-512", "maskable-512"} {
		img, err := png.Decode(get("/icons/" + name + ".png?c=7a4be8").Body)
		if err != nil {
			t.Fatal(name, err)
		}
		mid := img.Bounds().Dx() / 2
		if r, g, b, a := img.At(mid, 3).RGBA(); r>>8 != 0x7a || g>>8 != 0x4b || b>>8 != 0xe8 || a>>8 != 255 {
			t.Errorf("%s: background %x %x %x %x", name, r>>8, g>>8, b>>8, a>>8)
		}
		if r, g, b, _ := img.At(mid, img.Bounds().Dy()*2/5).RGBA(); r>>8 != 255 || g>>8 != 255 || b>>8 != 255 {
			t.Errorf("%s: the bubble isn't white", name)
		}
	}
	if s := get("/icons/favicon.svg?c=7a4be8").Body.String(); strings.Contains(s, iconBlue) || !strings.Contains(s, "#7a4be8") {
		t.Errorf("favicon: %s", s)
	}
	var m struct{ Icons []struct{ Src string } }
	if json.Unmarshal(get("/manifest.webmanifest?c=7a4be8").Body.Bytes(), &m) != nil || len(m.Icons) != 4 || m.Icons[1].Src != "/icons/icon-192.png?c=7a4be8" {
		t.Errorf("manifest: %+v", m)
	}
	for _, url := range []string{"/icons/favicon.svg", "/icons/favicon.svg?c=red", "/icons/favicon.svg?c=%22%3E%3Cscript"} {
		if s := get(url).Body.String(); !strings.Contains(s, "#"+iconBlue) {
			t.Errorf("%s isn't the plain icon", url)
		}
	}
	if w := get("/icons/nope.png?c=7a4be8"); w.Code != 404 {
		t.Errorf("missing icon: %d", w.Code)
	}
}

// The page finds the docs by these marks in docs.html, and each entry of the contents list needs its section.
func TestDocs(t *testing.T) {
	w := httptest.NewRecorder()
	handleDocs(w, httptest.NewRequest("GET", "/api/docs", nil))
	body := w.Body.String()
	if !strings.HasPrefix(strings.TrimSpace(body), "<aside") || !strings.HasSuffix(body, "</article>") || strings.Contains(body, "<script") || strings.Contains(body, "<footer") {
		t.Fatalf("not just the docs: %.80q ... %q", body, body[max(0, len(body)-40):])
	}
	links := regexp.MustCompile(`href="#([^"]+)"`).FindAllStringSubmatch(body, -1)
	if len(links) < 20 {
		t.Errorf("only %d contents links", len(links))
	}
	for _, l := range links {
		if !strings.Contains(body, `id="`+l[1]+`"`) {
			t.Errorf("no section for #%s", l[1])
		}
	}
}

// A server often has no locale set.
func TestSessionsWithoutLocale(t *testing.T) {
	for _, k := range []string{"LANG", "LC_CTYPE"} {
		t.Setenv(k, "")
	}
	t.Setenv("LC_ALL", "C")
	t.Setenv("TETHER_TMUX_SOCKET", "tether-gotest-locale")
	t.Setenv("TMUX_TMPDIR", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	defer tmux("kill-server")
	name, err := newSession(t.TempDir(), []string{"sleep", "60"})
	if err != nil {
		t.Fatal(err)
	}
	if list, err := listSessions(); err != nil || len(list) != 1 || list[0].Name != name {
		t.Fatalf("listSessions = %+v, %v, want %s", list, err, name)
	}
}

func TestOpenToNetwork(t *testing.T) {
	for listen, want := range map[string]bool{"127.0.0.1:3000": false, "localhost:3000": false, "[::1]:3000": false, "unix:/x/tether.sock": false, "0.0.0.0:3000": true, ":3000": true, "[::]:3000": true, "203.0.113.5:3000": true, "desk:3000": true} {
		if got := openToNetwork(listen); got != want {
			t.Errorf("%s: %v, want %v", listen, got, want)
		}
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	s := &server{exposed: true}
	w := httptest.NewRecorder()
	s.auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != http.StatusForbidden {
		t.Errorf("open to the network with its PIN removed: %d, want 403", w.Code)
	}
}

func TestUpdateTo(t *testing.T) {
	name := "tether-" + runtime.GOOS + "-" + runtime.GOARCH
	good := []byte("#!/bin/sh\necho v9.9.9\n")
	files := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, ok := files[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
		}
		w.Write(data)
	}))
	defer srv.Close()
	old := releaseFiles
	releaseFiles = srv.URL + "/"
	defer func() { releaseFiles = old }()
	bin := filepath.Join(t.TempDir(), "tether")
	offer := func(program, listed []byte) error {
		os.WriteFile(bin, []byte("old"), 0o755)
		sum := sha256.Sum256(listed)
		files["/v9.9.9/"+name] = program
		files["/v9.9.9/SHA256SUMS"] = []byte(hex.EncodeToString(sum[:]) + "  " + name + "\n")
		return updateTo(t.Context(), "v9.9.9", bin)
	}
	broken := []byte("#!/bin/sh\nexit 1\n")
	for what, err := range map[string]error{"changed on the way": offer([]byte("evil"), good), "doesn't run": offer(broken, broken), "not a release": updateTo(t.Context(), "../x", bin), "not there": updateTo(t.Context(), "v9.9.8", bin)} {
		if err == nil {
			t.Errorf("%s: no error", what)
		}
	}
	if data, _ := os.ReadFile(bin); string(data) != "old" {
		t.Fatal("a bad download replaced the binary")
	}
	if err := offer(good, good); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(bin); string(data) != string(good) {
		t.Fatal("not replaced")
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(bin), ".tether-update-*")); len(left) > 0 {
		t.Fatalf("left behind: %v", left)
	}
}

// Two questions in one message: Claude shows the first, then the second.
func TestPendingAskSeveral(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	ask := func(id string) string {
		return `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"` + id + `","name":"AskUserQuestion","input":{"questions":[{"question":"Pick","options":[{"label":"A"},{"label":"B"}]}]}}]}}` + "\n"
	}
	result := func(id string) string {
		return `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"` + id + `","content":"answered"}]}}` + "\n"
	}
	user := `{"type":"user","message":{"content":"carry on"}}` + "\n"
	for _, c := range []struct{ data, want string }{
		{ask("q1") + ask("q2"), "q1"},
		{ask("q1") + ask("q2") + result("q1"), "q2"},
		{ask("q1") + ask("q2") + result("q1") + result("q2"), ""},
		{ask("old") + user + ask("q1") + ask("q2"), "q1"}, // left open in an earlier turn
		{ask("old") + user + ask("q1") + result("q1"), ""},
	} {
		os.WriteFile(path, []byte(c.data), 0o600)
		if got, ok := readPendingAsk(path); got.ID != c.want || ok != (c.want != "") {
			t.Errorf("readPendingAsk = %q %v, want %q", got.ID, ok, c.want)
		}
	}
}

func TestSwitchArgv(t *testing.T) {
	base := []string{"/usr/bin/claude", "--settings", "{}", "--resume", "abc", "--model=opus", "--effort", "high", "--permission-mode", "plan"}
	want := []string{"/usr/bin/claude", "--settings", "{}", "--permission-mode", "plan", "--resume", "xyz", "--model", "fable", "--effort", "ultracode"}
	if got, err := switchArgv(base, "xyz", "fable", "ultracode"); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
	got, _ := switchArgv([]string{"claude", "-c", "--continue", "-r", "q", "--model", "m"}, "id", "", "")
	if want := []string{"claude", "--resume", "id"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
	// one-shot launch flags go with their values, like --resume
	got, err := switchArgv([]string{"claude", "--session-id", "0a1b2c3d-0000", "--fork-session", "--settings", "s.json", "--resume-session-at", "msg1", "--rewind-files", "msg2", "--session-id=x", "--add-dir", "d"}, "id", "", "")
	if want := []string{"claude", "--settings", "s.json", "--add-dir", "d", "--resume", "id"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("one-shot: %q %v", got, err)
	}
}

func TestSwitchArgvKeepsUserConfig(t *testing.T) {
	base := []string{"claude", "--settings", "{\"a\":1}", "--mcp-config", "m.json", "--mcp-config", "n.json", "--resume", "old", "--effort=low"}
	got, _ := switchArgv(base, "new", "opus", "high")
	for _, a := range got {
		switch a {
		case "--setting-sources", "--strict-mcp-config", "--bare":
			t.Fatalf("added %s", a)
		}
	}
	joined := strings.Join(got, "\x00")
	for _, pair := range []string{"--settings\x00{\"a\":1}", "--mcp-config\x00m.json", "--mcp-config\x00n.json"} {
		if !strings.Contains(joined, pair) {
			t.Fatalf("lost %q in %q", pair, got)
		}
	}
}

func TestShellSplit(t *testing.T) {
	got, err := shellSplit(`exec '/usr/bin/claude' '--settings' '{"a":"b c"}'`)
	if want := []string{"/usr/bin/claude", "--settings", `{"a":"b c"}`}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, %v", got, err)
	}
	if got, err := shellSplit(`'it'\''s'`); err != nil || !reflect.DeepEqual(got, []string{"it's"}) {
		t.Fatalf("got %q, %v", got, err)
	}
	if got, err := shellSplit(`"a \"b\"" c\ d`); err != nil || !reflect.DeepEqual(got, []string{`a "b"`, "c d"}) {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := shellSplit(`'oops`); err == nil {
		t.Fatal("expected error")
	}
}

func TestArgvRecordedOnNewSession(t *testing.T) {
	t.Setenv("TETHER_TMUX_SOCKET", "tether-gotest-argv")
	t.Setenv("TMUX_TMPDIR", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	defer tmux("kill-server")

	name, err := newSession(t.TempDir(), []string{"sleep", "30"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := sessionArgv(name)
	if err != nil || !reflect.DeepEqual(got, []string{"sleep", "30"}) {
		t.Fatalf("recorded: %q, %v", got, err)
	}
	raw, _ := tmux("display", "-p", "-t", "="+name+":", "#{pane_start_command}")
	t.Logf("pane_start_command = %q", raw)
	if err := os.Remove(filepath.Join(argvDir(), name+".json")); err != nil {
		t.Fatal(err)
	}
	got, err = sessionArgv(name)
	if err != nil || !reflect.DeepEqual(got, []string{"sleep", "30"}) {
		t.Fatalf("from pane: %q, %v", got, err)
	}
}

func TestSwitchArgvPositionalsAndArity(t *testing.T) {
	cases := []struct{ in, want []string }{
		{[]string{"claude", "--permission-mode", "plan", "do X"}, []string{"claude", "--permission-mode", "plan", "--resume", "ID", "--model", "m"}},
		{[]string{"claude", "-r", "--permission-mode", "plan"}, []string{"claude", "--permission-mode", "plan", "--resume", "ID", "--model", "m"}},
		{[]string{"claude", "--add-dir", "a", "b", "--model", "opus", "hello"}, []string{"claude", "--add-dir", "a", "b", "--resume", "ID", "--model", "m"}},
		{[]string{"claude", "--debug", "api", "--bare"}, []string{"claude", "--debug", "api", "--bare", "--resume", "ID", "--model", "m"}},
		{[]string{"claude", "--resume", "old", "--debug", "--effort=low", "hi"}, []string{"claude", "--debug", "--resume", "ID", "--model", "m"}},
	}
	for _, c := range cases {
		if got, err := switchArgv(c.in, "ID", "m", ""); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: got %q want %q", c.in, got, c.want)
		}
	}
}

func TestChoiceRoundTrip(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	id := "0a1b2c3d-1111-2222-3333-444455556666"
	if _, ok := loadChoice(id); ok {
		t.Fatal("missing choice reported present")
	}
	want := ChatChoice{Model: "fable", Effort: "high", Ultracode: true}
	if err := saveChoice(id, want); err != nil {
		t.Fatal(err)
	}
	got, ok := loadChoice(id)
	if !ok || got != want {
		t.Fatalf("got %+v, %v", got, ok)
	}
	if err := saveChoice("../x", want); err == nil {
		t.Fatal("invalid id accepted")
	}
	if _, ok := loadChoice("../x"); ok {
		t.Fatal("invalid id loaded")
	}
}

func TestChoiceFlags(t *testing.T) {
	cases := []struct {
		c    ChatChoice
		want []string
	}{
		{ChatChoice{"fable", "high", false}, []string{"--model", "fable", "--effort", "high"}},
		{ChatChoice{"opus", "xhigh", true}, []string{"--model", "opus", "--effort", "ultracode"}},
		{ChatChoice{}, nil},
	}
	for _, c := range cases {
		if got := choiceFlags(c.c); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%+v: got %q want %q", c.c, got, c.want)
		}
	}
}

func TestSwitchArgvToolRestrictions(t *testing.T) {
	got, err := switchArgv([]string{"claude", "--disallowed-tools", "Bash", "Edit", "--model", "opus"}, "ID", "m", "")
	if want := []string{"claude", "--disallowed-tools", "Bash", "Edit", "--resume", "ID", "--model", "m"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, %v", got, err)
	}
	got, err = switchArgv([]string{"claude", "--tools", "", "--permission-mode", "plan"}, "ID", "", "")
	if want := []string{"claude", "--tools", "", "--permission-mode", "plan", "--resume", "ID"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, %v", got, err)
	}
	got, err = switchArgv([]string{"claude", "--permission-mode", "plan", "do X"}, "ID", "", "")
	if want := []string{"claude", "--permission-mode", "plan", "--resume", "ID"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, %v", got, err)
	}
	got, err = switchArgv([]string{"claude", "--worktree", "--permission-mode", "plan"}, "ID", "", "")
	if want := []string{"claude", "--worktree", "--permission-mode", "plan", "--resume", "ID"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, %v", got, err)
	}
	// A prompt after --restriction-list=value may be one more value of it: refuse.
	for _, in := range [][]string{
		{"claude", "--disallowed-tools=Bash", "Edit"},
		{"claude", "--mcp-config=a.json", "b.json", "--model", "x"},
	} {
		if got, err := switchArgv(in, "ID", "", ""); err == nil {
			t.Errorf("%q: expected error, got %q", in, got)
		}
	}
	// ...but the =value form on its own, or a single-value flag in = form, is fine.
	if _, err := switchArgv([]string{"claude", "--tools=Bash", "--permission-mode=plan", "do X"}, "ID", "", ""); err != nil {
		t.Errorf("unexpected error %v", err)
	}
}

func TestChoiceValidation(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	id := "0123abcd-0123-abcd-0123-0123456789ab"
	bad := ChatChoice{Model: "--dangerously-skip-permissions"}
	if saveChoice(id, bad) == nil {
		t.Fatal("saveChoice accepted a bad model")
	}
	if saveChoice(id, ChatChoice{Effort: "turbo"}) == nil {
		t.Fatal("saveChoice accepted a bad effort")
	}
	p, _ := choicePath(id)
	os.MkdirAll(filepath.Dir(p), 0o700)
	os.WriteFile(p, []byte(`{"model":"--dangerously-skip-permissions","effort":"high"}`), 0o600)
	if _, ok := loadChoice(id); ok {
		t.Fatal("loadChoice returned an invalid choice")
	}
	if f := choiceFlags(bad); len(f) != 0 {
		t.Fatalf("flags = %q", f)
	}
	if f := choiceFlags(ChatChoice{Model: "opus[1m]", Effort: "bogus"}); !reflect.DeepEqual(f, []string{"--model", "opus[1m]"}) {
		t.Fatalf("flags = %q", f)
	}
	if err := saveChoice(id, ChatChoice{Model: "claude-opus-4.1", Effort: "max"}); err != nil {
		t.Fatal(err)
	}
}

func TestSwitchWarnings(t *testing.T) {
	const cacheTxt = "First reply after switching will be slower and use more of your limit."
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	fresh := &CacheState{At: now.Add(-time.Minute).Format(time.RFC3339), TTL: 300}
	stale := &CacheState{At: now.Add(-time.Hour).Format(time.RFC3339), TTL: 300}
	opus := &SessionModel{ID: "claude-opus-5-5", Effort: "high"}
	has := func(ws []Warning, kind string) *Warning {
		for i := range ws {
			if ws[i].Kind == kind {
				return &ws[i]
			}
		}
		return nil
	}
	base := func() SwitchInput {
		return SwitchInput{Cur: opus, Req: SwitchReq{Model: "fable"}, TargetID: "claude-fable-5-1", Cache: fresh, Now: now}
	}
	t.Run("model change warns cache", func(t *testing.T) {
		if w := has(switchWarnings(base()), "cache"); w == nil || w.Text != cacheTxt {
			t.Fatalf("got %v", w)
		}
	})
	t.Run("expired cache", func(t *testing.T) {
		in := base()
		in.Cache = stale
		if has(switchWarnings(in), "cache") != nil {
			t.Fatal("cache warning for expired cache")
		}
	})
	t.Run("effort on cache-safe model", func(t *testing.T) {
		in := SwitchInput{Cur: opus, Req: SwitchReq{Model: opus.ID, Effort: "max"}, TargetID: opus.ID, Cache: fresh, Now: now}
		if has(switchWarnings(in), "cache") != nil {
			t.Fatal("unexpected cache warning")
		}
	})
	t.Run("effort on opus 4.7", func(t *testing.T) {
		cur := &SessionModel{ID: "claude-opus-4-7", Effort: "high"}
		in := SwitchInput{Cur: cur, Req: SwitchReq{Model: cur.ID, Effort: "max"}, TargetID: cur.ID, Cache: fresh, Now: now}
		if has(switchWarnings(in), "cache") == nil {
			t.Fatal("missing cache warning")
		}
	})
	t.Run("context", func(t *testing.T) {
		in := base()
		in.Tokens = 500000
		in.Settings = []byte(`{"modelSettings":{"claude-fable-5-1":{"autoCompactWindow":400000}}}`)
		want := "This chat is 500K tokens; claude-fable-5-1 compacts at about 361K, so it will compact right away."
		if w := has(switchWarnings(in), "context"); w == nil || w.Text != want {
			t.Fatalf("got %v", w)
		}
	})
	t.Run("busy background waiting", func(t *testing.T) {
		in := base()
		in.State, in.Background, in.Waiting = "working", "2 shells", true
		ws := switchWarnings(in)
		if has(ws, "busy") == nil {
			t.Fatal("no busy")
		}
		if w := has(ws, "background"); w == nil || !strings.Contains(w.Text, "2 shells") {
			t.Fatalf("background %v", w)
		}
		if w := has(ws, "waiting"); w == nil || !w.Blocks || ws[0].Kind != "waiting" {
			t.Fatalf("waiting %v", ws)
		}
	})
	t.Run("ultracode only", func(t *testing.T) {
		req := SwitchReq{Model: opus.ID, Effort: "high", Ultracode: true}
		in := SwitchInput{Cur: opus, Req: req, TargetID: opus.ID, LimitPct: 4, Cache: fresh, Now: now}
		ws := switchWarnings(in)
		if w := has(ws, "ultracode"); w == nil || !strings.HasSuffix(w.Text, "You're at 4% of your 5-hour limit.") {
			t.Fatalf("ultracode %v", w)
		}
		if has(ws, "cache") != nil || needsRestart(opus, false, req) {
			t.Fatalf("restart-only warnings: %v", ws)
		}
	})
	t.Run("alias with ultracode only", func(t *testing.T) {
		req := SwitchReq{Model: "opus", Effort: "high", Ultracode: true}
		ws := switchWarnings(SwitchInput{Cur: opus, Req: req, TargetID: opus.ID, Cache: fresh, Now: now})
		if has(ws, "cache") != nil {
			t.Fatalf("%v", ws)
		}
	})
	t.Run("context absent under compact point or unchanged model", func(t *testing.T) {
		in := base()
		in.Tokens = 100000
		if has(switchWarnings(in), "context") != nil {
			t.Fatal("context under compact point")
		}
		in = SwitchInput{Cur: opus, Req: SwitchReq{Model: "opus", Effort: "max"}, TargetID: opus.ID, Tokens: 990000}
		if has(switchWarnings(in), "context") != nil {
			t.Fatal("context with unchanged model")
		}
	})
	t.Run("nil cache warns", func(t *testing.T) {
		in := base()
		in.Cache = nil
		if has(switchWarnings(in), "cache") == nil {
			t.Fatal("no cache warning")
		}
	})
	t.Run("haiku 4 window", func(t *testing.T) {
		if got := compactFor("claude-haiku-4-5", nil, nil); got != 171000 {
			t.Fatal(got)
		}
		if got := compactFor("claude-haiku-5-5", nil, nil); got != 931000 {
			t.Fatal(got)
		}
	})
	t.Run("default", func(t *testing.T) {
		in := base()
		in.Req.MakeDefault = true
		ws := switchWarnings(in)
		if has(ws, "default") == nil || !needsRestart(opus, false, in.Req) {
			t.Fatalf("%v", ws)
		}
	})
	t.Run("no-op warns nothing", func(t *testing.T) {
		// the sheet opened on the chat's own model and effort: nothing restarts, so nothing resets
		in := SwitchInput{Cur: opus, Req: SwitchReq{Model: "opus", Effort: "high"}, TargetID: opus.ID, Cache: fresh, Now: now}
		if ws := switchWarnings(in); len(ws) != 0 {
			t.Fatalf("%v", ws)
		}
		// before the status line first reports: an empty request changes nothing either
		if ws := switchWarnings(SwitchInput{Now: now}); len(ws) != 0 {
			t.Fatalf("no status line: %v", ws)
		}
	})
	t.Run("default names what is saved", func(t *testing.T) {
		cases := []struct {
			req  SwitchReq
			want string // "" for no default warning
		}{
			{SwitchReq{Model: "fable", Effort: "high"}, "New chats will start with fable · high too."},
			{SwitchReq{Model: "fable", Effort: "xhigh", Ultracode: true}, "New chats will start with fable too."}, // /effort can't save ultracode
			{SwitchReq{Model: "claude-opus-4-7"}, "New chats will start with claude-opus-4-7 too."},
			{SwitchReq{Effort: "max"}, "New chats will start with max effort too."},
			{SwitchReq{Effort: "xhigh", Ultracode: true}, ""},
		}
		for _, c := range cases {
			c.req.MakeDefault = true
			w := has(switchWarnings(SwitchInput{Cur: opus, Req: c.req, TargetID: resolveModel(opus, c.req.Model), Now: now}), "default")
			if (w == nil) != (c.want == "") || (w != nil && w.Text != c.want) {
				t.Errorf("%+v: %v", c.req, w)
			}
		}
	})
}

func TestEffortLevels(t *testing.T) {
	if got := effortLevels("claude-sonnet-4-6"); !reflect.DeepEqual(got, []string{"low", "medium", "high", "max"}) {
		t.Fatal(got)
	}
	if got := effortLevels("claude-haiku-4-5"); len(got) != 0 {
		t.Fatal(got)
	}
	if got := effortLevels("claude-fable-5-1"); len(got) != 5 {
		t.Fatal(got)
	}
}

func TestSwitchArgvAllowlist(t *testing.T) {
	// Hidden value/list flags consume their values, so the restriction after them is kept.
	kept := []struct{ in, want []string }{
		{[]string{"claude", "--plan-mode-instructions", "be careful", "--permission-mode", "plan"}, []string{"claude", "--plan-mode-instructions", "be careful", "--permission-mode", "plan", "--resume", "ID"}},
		{[]string{"claude", "--prefill", "hi", "--disallowed-tools", "Bash"}, []string{"claude", "--prefill", "hi", "--disallowed-tools", "Bash", "--resume", "ID"}},
		{[]string{"claude", "--workload", "w", "--settings", `{"permissions":{"deny":["Bash"]}}`}, []string{"claude", "--workload", "w", "--settings", `{"permissions":{"deny":["Bash"]}}`, "--resume", "ID"}},
		{[]string{"claude", "--channels", "a", "b", "--strict-mcp-config", "--mcp-config", "m.json"}, []string{"claude", "--channels", "a", "b", "--strict-mcp-config", "--mcp-config", "m.json", "--resume", "ID"}},
		{[]string{"claude", "--tmux", "do X"}, []string{"claude", "--tmux", "--resume", "ID"}},
		{[]string{"claude", "--permission-mode", "plan", "do X"}, []string{"claude", "--permission-mode", "plan", "--resume", "ID"}},
	}
	for _, c := range kept {
		if got, err := switchArgv(c.in, "ID", "", ""); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: got %q, %v", c.in, got, err)
		}
	}
	for _, in := range [][]string{
		{"claude", "--some-future-flag", "x", "--permission-mode", "plan"},
		{"claude", "-cp"},
		{"claude", "-rabc"},
		{"claude", "-n=x"},
	} {
		if got, err := switchArgv(in, "ID", "", ""); err == nil {
			t.Errorf("%q: expected error, got %q", in, got)
		}
	}
	if _, err := switchArgv([]string{"claude"}, "ID", "--bad", ""); err == nil {
		t.Error("bad model accepted")
	}
	if _, err := switchArgv([]string{"claude"}, "ID", "opus", "turbo"); err == nil {
		t.Error("bad effort accepted")
	}
	if _, err := switchArgv([]string{"claude"}, "ID", "opus", "ultracode"); err != nil {
		t.Errorf("ultracode rejected: %v", err)
	}
}

func TestSwitchArgvDashValues(t *testing.T) {
	for _, in := range [][]string{
		{"claude", "--disallowed-tools", "--", "Bash"},
		{"claude", "--allowed-tools", "--", "--permission-mode", "plan"},
		{"claude", "--disallowed-tools", "-p", "Bash"},
		{"claude", "--disallowed-tools", "--verbose", "Bash"},
		{"claude", "--disallowed-tools", "--name", "x", "Bash"},
		{"claude", "--disallowed-tools", "-c", "Bash"},
		{"claude", "--mcp-config", "--", "m.json", "--strict-mcp-config"},
		{"claude", "--tools", "--", "Read", "--settings", "{}"},
		{"claude", "--add-dir", "--", "--permission-mode", "plan"},
		{"claude", "--permission-mode", "-"},
		{"claude", "--permission-mode"},
	} {
		if got, err := switchArgv(in, "ID", "", ""); err == nil {
			t.Errorf("%q: expected error, got %q", in, got)
		}
	}
	got, err := switchArgv([]string{"claude", "--append-system-prompt", "be brief", "--permission-mode", "plan"}, "ID", "", "")
	if want := []string{"claude", "--append-system-prompt", "be brief", "--permission-mode", "plan", "--resume", "ID"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, %v", got, err)
	}
	got, err = switchArgv([]string{"claude", "--disallowed-tools", "Bash", "Edit"}, "ID", "", "")
	if want := []string{"claude", "--disallowed-tools", "Bash", "Edit", "--resume", "ID"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, %v", got, err)
	}
}

// fakeSw stands in for tmux, Claude Code and the clock behind a switcher.
type fakeSw struct {
	mu        sync.Mutex
	calls     []string // kill, start and type calls in order
	starts    [][]string
	sent      []string
	st, bg    string
	waiting   bool
	cur       *SessionModel
	argv      []string
	startErrs []error
	dead      bool
	pane      string
	clock     time.Time
	tid       string
	sendErr   error
	queued    int
	hook      HookState
}

const swTID = "0a1b2c3d-1111-2222-3333-444455556666"

func newFakeSwitcher(f *fakeSw) *switcher {
	f.clock = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	if f.tid == "" {
		f.tid = swTID
	}
	sw := &switcher{pending: map[string]*pendingSwitch{}, ultra: map[string]bool{}}
	sw.now = func() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.clock }
	sw.kill = func(n string) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, "kill "+n)
		return nil
	}
	sw.start = func(n, dir string, argv []string) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, "start "+n+" "+dir)
		f.starts = append(f.starts, argv)
		if len(f.startErrs) > 0 {
			err := f.startErrs[0]
			f.startErrs = f.startErrs[1:]
			return err
		}
		return nil
	}
	sw.typeText = func(n, text string) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, "type "+text)
		return nil
	}
	sw.send = func(n, text string) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, "send "+text)
		if f.sendErr != nil {
			return f.sendErr
		}
		f.sent = append(f.sent, text)
		return nil
	}
	sw.state = func(string) (string, string, bool) { f.mu.Lock(); defer f.mu.Unlock(); return f.st, f.bg, f.waiting }
	sw.model = func(string) *SessionModel {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.cur == nil {
			return nil
		}
		m := *f.cur
		return &m
	}
	sw.argv = func(string) ([]string, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.argv == nil {
			return nil, fmt.Errorf("no argv")
		}
		return append([]string{}, f.argv...), nil
	}
	sw.info = func(string) (string, string, bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		return "/work", f.tid, f.tid != ""
	}
	sw.pane = func(string) string { f.mu.Lock(); defer f.mu.Unlock(); return f.pane }
	sw.alive = func(string) bool { f.mu.Lock(); defer f.mu.Unlock(); return !f.dead }
	sw.forget = func(string) { f.mu.Lock(); defer f.mu.Unlock(); f.cur = nil }
	sw.queued = func(string) int { f.mu.Lock(); defer f.mu.Unlock(); return f.queued }
	sw.hook = func(string) HookState { f.mu.Lock(); defer f.mu.Unlock(); return f.hook }
	return sw
}

func (f *fakeSw) set(fn func()) { f.mu.Lock(); defer f.mu.Unlock(); fn() }

func (f *fakeSw) callList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.calls...)
}

func swStatus(sw *switcher, name string) (string, string) {
	v, ok := sw.view(name)
	if !ok {
		return "", ""
	}
	return v.Status, v.Err
}

func TestSwitchWaitsForIdleAndBackground(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	f := &fakeSw{st: "working", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude", "--settings", "x.json", "hello"}}
	sw := newFakeSwitcher(f)
	if _, err := sw.request(name, SwitchReq{Model: "fable", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	sw.tick()
	if st, _ := swStatus(sw, name); st != "pending" || len(f.callList()) != 0 {
		t.Fatalf("working: %s %q", st, f.callList())
	}
	f.set(func() { f.st, f.bg = "idle", "1 shell" })
	sw.tick()
	if st, _ := swStatus(sw, name); st != "pending" || len(f.callList()) != 0 {
		t.Fatalf("background: %s %q", st, f.callList())
	}
	f.set(func() { f.bg = "" })
	sw.tick()
	want := []string{"kill " + name, "start " + name + " /work"}
	if got := f.callList(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %q", got)
	}
	if want := []string{"claude", "--settings", "x.json", "--resume", swTID, "--model", "fable", "--effort", "high"}; !reflect.DeepEqual(f.starts[0], want) {
		t.Fatalf("argv = %q", f.starts[0])
	}
	if st, _ := swStatus(sw, name); st != "switching" {
		t.Fatalf("status %s", st)
	}
	if c, ok := loadChoice(swTID); !ok || c != (ChatChoice{Model: "fable", Effort: "high"}) {
		t.Fatalf("choice %+v %v", c, ok)
	}
	f.set(func() { f.cur = &SessionModel{"claude-fable-5-2", "Fable 5.2", "high"} })
	sw.tick()
	if st, err := swStatus(sw, name); st != "done" || err != "" {
		t.Fatalf("status %s %q", st, err)
	}
}

func TestSwitchKeepsPermissionModeAndMakesDefault(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	f := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"},
		pane: paneWith("  ⏸ plan mode on (shift+tab to cycle)")}
	sw := newFakeSwitcher(f)
	if _, err := sw.request(name, SwitchReq{Model: "sonnet", Effort: "max", MakeDefault: true}); err != nil {
		t.Fatal(err)
	}
	sw.tick()
	if want := []string{"claude", "--permission-mode", "plan", "--resume", swTID, "--model", "sonnet", "--effort", "max"}; len(f.starts) != 1 || !reflect.DeepEqual(f.starts[0], want) {
		t.Fatalf("starts = %q", f.starts)
	}
	f.set(func() { f.cur = &SessionModel{"claude-sonnet-5-5", "Sonnet 5.5", "max"} })
	sw.tick()
	got := f.callList()
	if want := []string{"type /model sonnet", "type /effort max"}; !reflect.DeepEqual(got[2:], want) {
		t.Fatalf("calls = %q", got)
	}
	// plan mode on screen wins over whatever mode the command names: a restart never relaxes it
	for _, argv := range [][]string{
		{"claude", "--permission-mode", "acceptEdits", "--add-dir", "a"},
		{"claude", "--add-dir", "a", "--permission-mode=plan"},
	} {
		f2 := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: argv,
			pane: paneWith("  ⏸ plan mode on (shift+tab to cycle)")}
		sw2 := newFakeSwitcher(f2)
		if _, err := sw2.request(name, SwitchReq{Model: "opus", Effort: "low"}); err != nil {
			t.Fatal(err)
		}
		sw2.tick()
		// "opus" is the family it runs: the restart keeps its exact version
		if want := []string{"claude", "--permission-mode", "plan", "--add-dir", "a", "--resume", swTID, "--model", "claude-opus-5-5", "--effort", "low"}; len(f2.starts) != 1 || !reflect.DeepEqual(f2.starts[0], want) {
			t.Fatalf("%q: starts = %q", argv, f2.starts)
		}
	}
	// without plan mode on screen the command's own mode stays
	f3 := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude", "--permission-mode", "default"},
		pane: paneWith("  ? for shortcuts")}
	sw3 := newFakeSwitcher(f3)
	sw3.request(name, SwitchReq{Model: "opus", Effort: "low"})
	sw3.tick()
	if want := []string{"claude", "--permission-mode", "default", "--resume", swTID, "--model", "claude-opus-5-5", "--effort", "low"}; !reflect.DeepEqual(f3.starts[0], want) {
		t.Fatalf("starts = %q", f3.starts)
	}
}

// paneWith is an idle Claude Code screen with footer as the line under the input box.
func paneWith(footer string, below ...string) string {
	rule := strings.Repeat("─", 40)
	lines := append([]string{"● Done.", "", rule, "❯ ", rule, footer}, below...)
	return strings.Join(lines, "\n") + "\n"
}

func TestFooterPermissionMode(t *testing.T) {
	rule := strings.Repeat("─", 40)
	cases := map[string]string{
		paneWith("  ⏸ plan mode on (shift+tab to cycle)"):                                                 "plan",
		paneWith("  ⏸ plan mode on (shift+tab to cycle) · 1 shell", "  ● main", "  ◯ general-purpose  x"): "plan",
		paneWith("  ⏵⏵ accept edits on (shift+tab to cycle)"):                                             "acceptEdits",
		paneWith("  ⏸ manual mode on · ← for agents"):                                                     "manual",
		paneWith("  my status line", "  ⏸ plan mode on · 1 shell"):                                        "plan", // your own status line comes first
		// the same words printed by Claude above the input box don't count
		"  ⏵⏵ accept edits on (shift+tab to cycle)\n" + paneWith("  ? for shortcuts"):                                     "",
		"  ⏸ plan mode on (shift+tab to cycle)\n" + paneWith("  ? for shortcuts"):                                         "",
		"tool output:\n  ⏸ plan mode on (shift+tab to cycle)\n" + rule + "\n❯ \n" + rule + "\n  ⏵⏵ bypass permissions on": "bypassPermissions",
		// no input box: no footer
		"  ⏸ plan mode on (shift+tab to cycle)\n": "",
		"": "",
	}
	for screen, want := range cases {
		if got := footerPermissionMode(screen); got != want {
			t.Errorf("%q = %q, want %q", screen, got, want)
		}
	}
	// end to end: the footer's mode is kept, not what Claude printed above it
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	f := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"},
		pane: "  ⏵⏵ bypass permissions on (shift+tab to cycle)\n" + paneWith("  ⏸ manual mode on")}
	sw := newFakeSwitcher(f)
	sw.request("claude-work-1", SwitchReq{Model: "fable", Effort: "high"})
	sw.tick()
	if want := []string{"claude", "--permission-mode", "manual", "--resume", swTID, "--model", "fable", "--effort", "high"}; len(f.starts) != 1 || !reflect.DeepEqual(f.starts[0], want) {
		t.Fatalf("starts = %q", f.starts)
	}
}

// A chat launched with permissions skipped, then set to ask again, still asks after a switch.
func TestKeepMode(t *testing.T) {
	skip, allow := "--dangerously-skip-permissions", "--allow-dangerously-skip-permissions"
	cases := []struct {
		mode       string
		base, want []string
	}{
		{"bypassPermissions", []string{"claude", skip}, []string{"claude", skip}},
		{"manual", []string{"claude", skip, "--add-dir", "a"}, []string{"claude", "--permission-mode", "manual", allow, "--add-dir", "a"}},
		{"plan", []string{"claude", "--permission-mode=bypassPermissions"}, []string{"claude", "--permission-mode", "plan", allow}},
		{"acceptEdits", []string{"claude"}, []string{"claude", "--permission-mode", "acceptEdits"}},
		{"bypassPermissions", []string{"claude", "--permission-mode", "manual", allow}, []string{"claude", "--permission-mode", "bypassPermissions", allow}}, // switched before, then set back
		{"bypassPermissions", []string{"claude", "--permission-mode", "plan"}, []string{"claude", "--permission-mode", "plan"}},                              // never looser than launched
		{"", []string{"claude", "--permission-mode", "plan"}, []string{"claude", "--permission-mode", "plan"}},
		{"", []string{"claude", skip}, nil}, // can't tell: refused
	}
	for _, c := range cases {
		got, err := keepMode(c.base, c.mode)
		if !reflect.DeepEqual(got, c.want) || (err != nil) != (c.want == nil) {
			t.Errorf("keepMode(%q, %q) = %q %v, want %q", c.base, c.mode, got, err, c.want)
		}
	}
}

// Claude Code runs a Haiku chat on Sonnet while it's in plan mode: that's a switch done, not one failed.
func TestSwitchHaikuInPlanMode(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	for footer, want := range map[string]string{"  ⏸ plan mode on": "done", "  ⏸ manual mode on": "switching"} {
		f := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}, pane: paneWith(footer)}
		sw := newFakeSwitcher(f)
		if _, err := sw.request(name, SwitchReq{Model: "haiku", Effort: "low"}); err != nil {
			t.Fatal(err)
		}
		sw.tick()
		f.set(func() { f.cur = &SessionModel{"claude-sonnet-5-5", "Sonnet 5.5", "low"} })
		sw.tick()
		if st, msg := swStatus(sw, name); st != want || (msg != "") != (want == "done") {
			t.Errorf("%s: status %s %q, want %s", footer, st, msg, want)
		}
	}
}

// A restart would lose what's typed in Claude's message box, so the switch is refused and nothing is ended.
func TestSwitchRefusesDraft(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	f := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	draft := true
	sw.draft = func(string) bool { return draft }
	if _, err := sw.request("claude-work-1", SwitchReq{Model: "fable"}); err == nil || err.Error() != refuseDraft {
		t.Fatalf("err = %v", err)
	}
	draft = false
	if _, err := sw.request("claude-work-1", SwitchReq{Model: "fable"}); err != nil {
		t.Fatal(err)
	}
	draft = true // typed while the switch waited
	sw.tick()
	if st, msg := swStatus(sw, "claude-work-1"); st != "failed" || msg != refuseDraft || len(f.callList()) != 0 {
		t.Fatalf("status %s %q, calls %q", st, msg, f.callList())
	}
}

func TestSwitchUltracodeOnlyTypes(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	f := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "xhigh"}, argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	if _, err := sw.request(name, SwitchReq{Model: "opus", Effort: "xhigh", Ultracode: true, MakeDefault: true}); err != nil {
		t.Fatal(err)
	}
	sw.tick()
	if got := f.callList(); !reflect.DeepEqual(got, []string{"type /effort ultracode on", "type /model opus"}) {
		t.Fatalf("calls = %q", got)
	}
	if st, _ := swStatus(sw, name); st != "done" || !sw.ultracode(name) {
		t.Fatalf("status %s ultra %v", st, sw.ultracode(name))
	}
	if c, ok := loadChoice(swTID); !ok || !c.Ultracode {
		t.Fatalf("choice %+v", c)
	}
	// and off again
	f.set(func() { f.calls = nil })
	if _, err := sw.request(name, SwitchReq{Effort: "xhigh"}); err != nil {
		t.Fatal(err)
	}
	sw.tick()
	if got := f.callList(); !reflect.DeepEqual(got, []string{"type /effort ultracode off"}) || sw.ultracode(name) {
		t.Fatalf("calls = %q", got)
	}
	// a request that changes nothing types no toggle and doesn't restart; make-default still types
	f.set(func() { f.calls = nil })
	if _, err := sw.request(name, SwitchReq{Model: "opus", Effort: "xhigh", MakeDefault: true}); err != nil {
		t.Fatal(err)
	}
	sw.tick()
	if got := f.callList(); !reflect.DeepEqual(got, []string{"type /model opus", "type /effort xhigh"}) {
		t.Fatalf("no-change calls = %q", got)
	}
	if st, _ := swStatus(sw, name); st != "done" {
		t.Fatalf("status %s", st)
	}
}

func TestSwitchRestoresOnFailure(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	f := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"},
		argv: []string{"claude", "--model", "opus", "--effort", "high", "do X"}, startErrs: []error{fmt.Errorf("boom")}}
	sw := newFakeSwitcher(f)
	if _, err := sw.request(name, SwitchReq{Model: "fable", Effort: "max"}); err != nil {
		t.Fatal(err)
	}
	sw.tick()
	if len(f.starts) != 2 {
		t.Fatalf("starts = %q", f.starts)
	}
	if want := []string{"claude", "--resume", swTID, "--model", "opus", "--effort", "high"}; !reflect.DeepEqual(f.starts[1], want) {
		t.Fatalf("restore argv = %q", f.starts[1])
	}
	st, msg := swStatus(sw, name)
	if st != "failed" || msg != "Couldn't switch: boom. Still on Opus 5.5 · high." {
		t.Fatalf("status %s %q", st, msg)
	}
	if _, ok := loadChoice(swTID); ok {
		t.Fatal("a failed switch saved its choice")
	}

	// Claude Code exiting right after the restart (resume id gone) restores the chat too.
	f2 := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	sw2 := newFakeSwitcher(f2)
	sw2.request(name, SwitchReq{Model: "fable", Effort: "max"})
	sw2.tick()
	f2.set(func() { f2.dead = true })
	sw2.tick()
	if len(f2.starts) != 2 || !reflect.DeepEqual(f2.starts[1], []string{"claude", "--resume", swTID}) {
		t.Fatalf("starts = %q", f2.starts)
	}
	if st, msg := swStatus(sw2, name); st != "failed" || !strings.HasPrefix(msg, "Couldn't switch: ") {
		t.Fatalf("status %s %q", st, msg)
	}
	if c, ok := loadChoice(swTID); !ok || c != (ChatChoice{}) {
		t.Fatalf("choice after restore %+v %v", c, ok)
	}
}

func TestSwitchRefusesUnsafeArgv(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	f := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude", "--mystery", "x"}}
	sw := newFakeSwitcher(f)
	_, err := sw.request("claude-work-1", SwitchReq{Model: "fable", Effort: "high"})
	if err == nil || err.Error() != "Couldn't switch: this chat's command line couldn't be read safely. Start it again from tether." {
		t.Fatalf("err = %v", err)
	}
	f.set(func() { f.argv = nil })
	if _, err := sw.request("claude-work-1", SwitchReq{Model: "fable"}); err == nil || !strings.Contains(err.Error(), "couldn't be read safely") {
		t.Fatalf("err = %v", err)
	}
	sw.tick()
	if len(f.callList()) != 0 {
		t.Fatalf("calls = %q", f.callList())
	}
}

func TestSwitchConfirmTimeout(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	f := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	sw.request(name, SwitchReq{Model: "fable", Effort: "high"})
	sw.tick()
	f.set(func() { f.clock = f.clock.Add(19 * time.Second) })
	sw.tick()
	if st, _ := swStatus(sw, name); st != "switching" {
		t.Fatalf("status %s", st)
	}
	f.set(func() { f.clock = f.clock.Add(2 * time.Second) })
	sw.tick()
	if st, msg := swStatus(sw, name); st != "failed" || msg != "Couldn't switch: Claude Code didn't confirm. Still on fable · high?" {
		t.Fatalf("status %s %q", st, msg)
	}
	// a wrong effort does not confirm
	f2 := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	sw2 := newFakeSwitcher(f2)
	sw2.request(name, SwitchReq{Model: "fable", Effort: "max"})
	sw2.tick()
	f2.set(func() { f2.cur = &SessionModel{"claude-fable-5-2", "Fable 5.2", "high"} })
	sw2.tick()
	if st, _ := swStatus(sw2, name); st != "switching" {
		t.Fatalf("status %s", st)
	}
}

func TestModelConfirmed(t *testing.T) {
	cases := []struct {
		m    SessionModel
		req  SwitchReq
		want bool
	}{
		{SessionModel{"claude-fable-5-2", "", "high"}, SwitchReq{Model: "fable", Effort: "high"}, true},
		{SessionModel{"claude-opus-5-5", "", "high"}, SwitchReq{Model: "fable", Effort: "high"}, false},
		{SessionModel{"claude-opus-5-5", "", "xhigh"}, SwitchReq{Model: "opus", Effort: "xhigh", Ultracode: true}, true},
		{SessionModel{"claude-opus-5-5", "", "max"}, SwitchReq{Model: "opus", Ultracode: true}, false},
		{SessionModel{"claude-opus-5-5", "", "high"}, SwitchReq{Model: "claude-opus-5-5"}, true},
		{SessionModel{"claude-opus-5-5", "", "high"}, SwitchReq{Model: "claude-opus-5"}, false},
		{SessionModel{"claude-haiku-4-5", "", ""}, SwitchReq{Model: "haiku", Effort: "high"}, true}, // no effort levels
		{SessionModel{"claude-sonnet-5-5", "", "high"}, SwitchReq{Model: "sonnet[1m]", Effort: "high"}, true},
		{SessionModel{"claude-opus-4-5-20251101", "", "high"}, SwitchReq{Model: "claude-opus-4-5"}, true},
		{SessionModel{"claude-opus-4-5-2025110", "", "high"}, SwitchReq{Model: "claude-opus-4-5"}, false},
		{SessionModel{"claude-opus-4-5-20251101x", "", "high"}, SwitchReq{Model: "claude-opus-4-5"}, false},
		{SessionModel{"claude-opus-4-5-latest01", "", "high"}, SwitchReq{Model: "claude-opus-4-5"}, false},
		{SessionModel{"claude-opus-5-5", "", "high"}, SwitchReq{Model: "claude-opus-5"}, false},
		{SessionModel{"claude-opus-5-20260101", "", "high"}, SwitchReq{Model: "claude-opus-5"}, true},
	}
	for _, c := range cases {
		m := c.m
		if got := modelConfirmed(&m, c.req); got != c.want {
			t.Errorf("%+v %+v = %v", c.m, c.req, got)
		}
	}
	if modelConfirmed(nil, SwitchReq{Model: "fable"}) {
		t.Error("nil confirmed")
	}
}

func TestSwitchCancel(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	f := &fakeSw{st: "working", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	sw.request(name, SwitchReq{Model: "fable", Effort: "high"})
	if !sw.hold(name, "later") {
		t.Fatal("not held")
	}
	if err := sw.cancel(name); err != nil {
		t.Fatal(err)
	}
	f.set(func() { f.st = "idle" })
	sw.tick()
	if got := f.callList(); !reflect.DeepEqual(got, []string{"send later"}) {
		t.Fatalf("calls = %q", got)
	}
	if _, ok := sw.view(name); ok {
		t.Fatal("cancelled switch still shown")
	}
	if err := sw.cancel(name); err != nil {
		t.Fatal("cancel with nothing pending:", err)
	}
	// a new switch can be requested after a cancel
	if _, err := sw.request(name, SwitchReq{Model: "fable", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
}

func TestSwitchNow(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	f := &fakeSw{st: "idle", bg: "2 shells", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	if err := sw.forceNow(name); err == nil {
		t.Fatal("now with nothing pending")
	}
	sw.request(name, SwitchReq{Model: "fable", Effort: "high"})
	sw.tick()
	if len(f.callList()) != 0 {
		t.Fatal("fired with background work")
	}
	if err := sw.forceNow(name); err != nil {
		t.Fatal(err)
	}
	sw.tick()
	if got := f.callList(); len(got) != 2 || got[0] != "kill "+name {
		t.Fatalf("calls = %q", got)
	}
	// "now" still waits for Claude's question to be answered
	f2 := &fakeSw{st: "idle", bg: "1 shell", waiting: true, cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	sw2 := newFakeSwitcher(f2)
	sw2.request(name, SwitchReq{Model: "fable", Effort: "high"})
	sw2.forceNow(name)
	sw2.tick()
	if len(f2.callList()) != 0 {
		t.Fatal("fired while waiting")
	}
}

// switchServer runs a real tmux session (sleep) for the handlers to find, with a fake switcher.
func switchServer(t *testing.T, f *fakeSw) (*server, string) {
	t.Setenv("TETHER_TMUX_SOCKET", "tether-gotest-switch")
	t.Setenv("TMUX_TMPDIR", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Cleanup(func() { tmux("kill-server") })
	name, err := newSession(t.TempDir(), []string{"sleep", "60"})
	if err != nil {
		t.Fatal(err)
	}
	return &server{sw: newFakeSwitcher(f)}, name
}

func postJSON(h http.HandlerFunc, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/api/x", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

func TestSwitchConflict(t *testing.T) {
	f := &fakeSw{st: "working", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "xhigh"}}
	s, name := switchServer(t, f)
	body := `{"name":"` + name + `","model":"opus","effort":"xhigh","ultracode":true}`
	if w := postJSON(s.handleSwitch, body); w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), `"status":"pending"`) {
		t.Fatalf("first: %d %s", w.Code, w.Body)
	}
	w := postJSON(s.handleSwitch, body)
	var e map[string]string
	json.Unmarshal(w.Body.Bytes(), &e)
	if w.Code != http.StatusConflict || e["error"] != "A switch is already pending for this chat." {
		t.Fatalf("second: %d %s", w.Code, w.Body)
	}
	// a dry run while pending still answers
	w = postJSON(s.handleSwitch, `{"name":"`+name+`","model":"fable","effort":"high","dry":true}`)
	var dry struct {
		Warnings []Warning `json:"warnings"`
		Restart  bool      `json:"restart"`
		Levels   []string  `json:"levels"`
	}
	if json.Unmarshal(w.Body.Bytes(), &dry) != nil || w.Code != http.StatusOK || !dry.Restart || len(dry.Levels) != 5 || len(dry.Warnings) == 0 || dry.Warnings[0].Kind != "busy" {
		t.Fatalf("dry: %d %s", w.Code, w.Body)
	}
	// a chat waiting on a question blocks with its text
	f.set(func() { f.waiting = true })
	s.sw.cancel(name)
	w = postJSON(s.handleSwitch, `{"name":"`+name+`","model":"fable","effort":"high"}`)
	json.Unmarshal(w.Body.Bytes(), &e)
	if w.Code != http.StatusConflict || e["error"] != "Answer Claude's question first." {
		t.Fatalf("waiting: %d %s", w.Code, w.Body)
	}
	// ultracode on a model without xhigh is refused
	f.set(func() { f.waiting = false })
	w = postJSON(s.handleSwitch, `{"name":"`+name+`","model":"claude-sonnet-4-6","effort":"high","ultracode":true}`)
	json.Unmarshal(w.Body.Bytes(), &e)
	if w.Code != http.StatusBadRequest || e["error"] != "This model can't run ultracode (needs xhigh effort)." {
		t.Fatalf("ultracode: %d %s", w.Code, w.Body)
	}
	if w := postJSON(s.handleSwitch, `{"name":"`+name+`","model":"Bad Model"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad model: %d", w.Code)
	}
	if w := postJSON(s.handleSwitch, `{"name":"claude-nope-9","model":"fable"}`); w.Code != http.StatusNotFound {
		t.Fatalf("unknown chat: %d", w.Code)
	}
}

func TestSendHeldDuringSwitch(t *testing.T) {
	f := &fakeSw{st: "working", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "xhigh"}}
	s, name := switchServer(t, f)
	if w := postJSON(s.handleSwitch, `{"name":"`+name+`","model":"opus","effort":"xhigh","ultracode":true}`); w.Code != http.StatusAccepted {
		t.Fatalf("switch: %d %s", w.Code, w.Body)
	}
	run := fmt.Sprintf("held-%d-", time.Now().UnixNano()) // once() remembers ids for a day, across runs of this test too
	for i, text := range []string{"one", "two", "two"} {
		r := httptest.NewRequest("POST", "/api/send", strings.NewReader(`{"name":"`+name+`","text":"`+text+`"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Once", fmt.Sprintf("%sm%d", run, min(i, 1))) // the third is a retry of the second
		w := httptest.NewRecorder()
		once(s.handleSend)(w, r)
		if w.Code != http.StatusOK || (i < 2 && !strings.Contains(w.Body.String(), `"held":true`)) {
			t.Fatalf("send %d: %d %s", i, w.Code, w.Body)
		}
	}
	if len(f.sent) != 0 {
		t.Fatal("sent during the switch")
	}
	m := chatModel(t, s, name)
	if m["status"] != "pending" || m["requested"].(map[string]any)["model"] != "opus" {
		t.Fatalf("model block %v", m)
	}
	if ws, _ := m["warnings"].([]any); len(ws) != 1 || ws[0].(map[string]any)["kind"] != "busy" {
		t.Fatalf("pending warnings %v", m["warnings"])
	}
	f.set(func() { f.st = "idle" })
	s.sw.tick()
	if got := f.callList(); !reflect.DeepEqual(got, []string{"type /effort ultracode on", "send one", "send two"}) {
		t.Fatalf("calls = %q", got)
	}
	if m := chatModel(t, s, name); m["status"] != "done" || m["ultracode"] != true || m["id"] != "claude-opus-5-5" || m["effort"] != "xhigh" {
		t.Fatalf("model block %v", m)
	}
}

func chatModel(t *testing.T, s *server, name string) map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	s.handleChat(w, httptest.NewRequest("GET", "/api/chat?name="+name, nil))
	var resp struct {
		Model map[string]any `json:"model"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.Model == nil {
		t.Fatalf("chat: %d %s", w.Code, w.Body)
	}
	return resp.Model
}

func TestSendTracksUltracode(t *testing.T) {
	f := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "xhigh"}}
	s, name := switchServer(t, f)
	if m := chatModel(t, s, name); m["ultracode"] != false || m["status"] != "" {
		t.Fatalf("start %v", m)
	}
	for _, c := range []struct {
		text string
		want bool
	}{{"/effort ultracode", true}, {"/effort ultracode off", false}, {"/effort ultracode on", true}, {"/effort ultracodes", true}} {
		if w := postJSON(s.handleSend, `{"name":"`+name+`","text":"`+c.text+`"}`); w.Code != http.StatusOK {
			t.Fatalf("send: %d %s", w.Code, w.Body)
		}
		if m := chatModel(t, s, name); m["ultracode"] != c.want {
			t.Fatalf("%q: ultracode %v", c.text, m["ultracode"])
		}
	}
	if c, ok := loadChoice(swTID); !ok || !c.Ultracode {
		t.Fatalf("choice %+v %v", c, ok)
	}
}

func TestKillCancelsSwitch(t *testing.T) {
	f := &fakeSw{st: "working", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	s, name := switchServer(t, f)
	if _, err := s.sw.request(name, SwitchReq{Model: "fable", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	if w := postJSON(s.handleKill, `{"name":"`+name+`"}`); w.Code != http.StatusOK {
		t.Fatalf("kill: %d %s", w.Code, w.Body)
	}
	f.set(func() { f.st = "idle" })
	s.sw.tick()
	if got := f.callList(); len(got) != 0 {
		t.Fatalf("calls after kill = %q", got)
	}
	if _, ok := s.sw.view(name); ok || sessionExists(name) {
		t.Fatal("switch or chat survived the kill")
	}
	// a chat whose session is already gone still has its switch dropped
	f.set(func() { f.st = "working" })
	if _, err := s.sw.request(name, SwitchReq{Model: "fable", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	if w := postJSON(s.handleKill, `{"name":"`+name+`"}`); w.Code != http.StatusNotFound {
		t.Fatalf("kill gone: %d", w.Code)
	}
	if _, ok := s.sw.view(name); ok {
		t.Fatal("switch survived killing a gone chat")
	}

	// a switch already under way: the chat exiting after a kill is not restored
	f2 := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	sw := newFakeSwitcher(f2)
	sw.request(name, SwitchReq{Model: "fable", Effort: "high"})
	sw.tick()
	sw.drop(name)
	f2.set(func() { f2.dead = true; f2.calls = nil })
	sw.tick()
	if got := f2.callList(); len(got) != 0 {
		t.Fatalf("calls after drop = %q", got)
	}
}

func TestSwitchNameReuseStartsClean(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	f := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "xhigh"}, argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	sw.request(name, SwitchReq{Model: "opus", Effort: "xhigh", Ultracode: true})
	sw.tick()
	if st, _ := swStatus(sw, name); st != "done" || !sw.ultracode(name) {
		t.Fatalf("status %s ultra %v", st, sw.ultracode(name))
	}
	// the chat ends and a new one gets the same name
	f.set(func() { f.tid = "9f9f9f9f-0000-1111-2222-333344445555" })
	if _, ok := sw.view(name); ok || sw.ultracode(name) {
		t.Fatal("new chat inherited the old chat's switch or ultracode")
	}
	if sw.hold(name, "hi") {
		t.Fatal("held a message for the new chat")
	}
	sw.tick()
	sw.mu.Lock()
	n := len(sw.pending)
	sw.mu.Unlock()
	if n != 0 {
		t.Fatal("stale record kept")
	}
	// and a finished record goes once its chat is gone
	f.set(func() { f.tid = swTID })
	sw.request(name, SwitchReq{Model: "opus", Effort: "xhigh"})
	sw.tick()
	f.set(func() { f.st = "" })
	sw.tick()
	if _, ok := sw.view(name); ok {
		t.Fatal("record outlived its chat")
	}
}

func TestHeldSendErrorKeepsUnsent(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	f := &fakeSw{st: "working", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "xhigh"}, argv: []string{"claude"}, sendErr: fmt.Errorf("tmux gone")}
	sw := newFakeSwitcher(f)
	sw.request(name, SwitchReq{Model: "opus", Effort: "xhigh", Ultracode: true})
	sw.hold(name, "one")
	sw.hold(name, "two")
	path := filepath.Join(heldDir(), name+".json")
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), `"held":["one","two"]`) {
		t.Fatalf("persisted %s %v", data, err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
	if info, _ := os.Stat(heldDir()); info.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", info.Mode())
	}
	f.set(func() { f.st = "idle" })
	sw.tick()
	v, ok := sw.view(name)
	if !ok || v.Status != "done" || !reflect.DeepEqual(v.Unsent, []string{"one", "two"}) {
		t.Fatalf("view %+v", v)
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), `"unsent":["one","two"]`) {
		t.Fatalf("persisted %s", data)
	}
	s := &server{sw: sw}
	m := s.modelInfo(name)
	if m["unsentError"] != "Couldn't send 2 messages held during the switch." || len(m["unsent"].([]string)) != 2 {
		t.Fatalf("model block %v", m)
	}
	// unsent messages stay past the finished window, the chip's status doesn't
	f.set(func() { f.clock = f.clock.Add(time.Hour) })
	sw.tick()
	if v, ok := sw.view(name); !ok || len(v.Unsent) != 2 || v.Status != "" {
		t.Fatalf("after an hour: %+v %v", v, ok)
	}
	// cancel doesn't discard them, even of a new pending switch that carried them over; dismiss does
	f.set(func() { f.st = "working" })
	if _, err := sw.request(name, SwitchReq{Model: "fable", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := sw.view(name); v.Status != "pending" || len(v.Unsent) != 2 {
		t.Fatalf("new switch %+v", v)
	}
	if err := sw.cancel(name); err != nil {
		t.Fatal(err)
	}
	if v, ok := sw.view(name); !ok || len(v.Unsent) != 2 {
		t.Fatal("cancel discarded unsent messages")
	}
	if err := sw.dismiss(name); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("dismissed unsent still on disk")
	}
	if _, ok := sw.view(name); ok {
		t.Fatal("dismissed record still shown")
	}
	sw.mu.Lock()
	n := len(sw.pending)
	sw.mu.Unlock()
	if n != 0 {
		t.Fatal("dismissed record kept")
	}
}

func TestSwitchRecoverOnStart(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	write := func(name string, hf heldFile) {
		data, _ := json.Marshal(hf)
		if err := writeAtomic(filepath.Join(heldDir(), name+".json"), data); err != nil {
			t.Fatal(err)
		}
	}
	req := SwitchReq{Model: "fable", Effort: "high"}
	write("claude-work-1", heldFile{TID: swTID, Req: req, Status: "pending", Held: []string{"a", "b"}})                     // live, same chat
	write("claude-work-2", heldFile{TID: swTID, Req: req, Status: "switching", Held: []string{"c"}, Unsent: []string{"x"}}) // gone
	write("claude-work-3", heldFile{TID: swTID, Req: req, Status: "pending"})                                               // nothing held
	write("claude-work-4", heldFile{TID: swTID, Req: req, Status: "pending", Held: []string{"d"}})                          // transcript unreadable
	write("claude-work-5", heldFile{TID: swTID, Req: req, Status: "pending", Held: []string{"e"}})                          // a new chat has the name
	f := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	sw.alive = func(name string) bool { return name != "claude-work-2" }
	sw.state = func(name string) (string, string, bool) {
		if name == "claude-work-2" {
			return "", "", false
		}
		return "idle", "", false
	}
	sw.info = func(name string) (string, string, bool) {
		switch name {
		case "claude-work-4":
			return "", "", false
		case "claude-work-5":
			return "/work", "9f9f9f9f-0000-1111-2222-333344445555", true
		}
		return "/work", swTID, true
	}
	sw.recover()
	// the switch itself is dropped everywhere: nothing restarts and no status shows
	if v, ok := sw.view("claude-work-1"); ok {
		t.Fatalf("dropped switch still shown: %+v", v)
	}
	// a gone chat, and a name now used by a new chat, lose the switch and its messages (logged)
	for _, n := range []string{"claude-work-2", "claude-work-3", "claude-work-5"} {
		if _, ok := sw.view(n); ok {
			t.Fatalf("%s recovered", n)
		}
	}
	// their messages wait on the home screen instead
	got := map[string][]string{}
	for _, r := range listUnsent() {
		got[r.Name] = r.Texts
	}
	if want := map[string][]string{"claude-work-2": {"x", "c"}, "claude-work-5": {"e"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("unsent %v", got)
	}
	// a chat tether can't identify yet gets nothing typed into it: its messages wait as unsent
	if v, ok := sw.view("claude-work-4"); !ok || v.Status != "" || !reflect.DeepEqual(v.Unsent, []string{"d"}) {
		t.Fatalf("unidentified chat %+v %v", v, ok)
	}
	sw.tick()
	sw.tick()
	if got := f.callList(); !reflect.DeepEqual(got, []string{"send a", "send b"}) {
		t.Fatalf("calls = %q", got)
	}
	if v, ok := sw.view("claude-work-4"); !ok || len(v.Unsent) != 1 {
		t.Fatal("unsent messages lost")
	}
	for _, n := range []string{"claude-work-1", "claude-work-2", "claude-work-3", "claude-work-5"} {
		if _, err := os.Stat(filepath.Join(heldDir(), n+".json")); !os.IsNotExist(err) {
			t.Fatalf("%s still on disk", n)
		}
	}
	if _, err := os.Stat(filepath.Join(heldDir(), "claude-work-4.json")); err != nil {
		t.Fatal("unsent messages not on disk")
	}
}

func TestSwitchKeepsRecordsWhenLiveListFails(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	f := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "xhigh"}, argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	sw.setUltra(name, "", true)
	sw.mu.Lock()
	p := &pendingSwitch{Req: SwitchReq{Model: "fable"}, Status: "failed", tid: swTID, ended: f.clock, flushAt: f.clock.Add(time.Hour), Held: []string{"h"}, Unsent: []string{"u"}}
	sw.pending[name] = p
	sw.persist(name, p)
	sw.mu.Unlock()
	// tmux hiccups: no transcript id, state unknown
	f.set(func() { f.tid, f.st = "", "unknown" })
	sw.tick()
	sw.tick()
	v, ok := sw.view(name)
	if !ok || v.Status != "failed" || !reflect.DeepEqual(v.Unsent, []string{"u"}) {
		t.Fatalf("view %+v %v", v, ok)
	}
	if !sw.hold(name, "h2") {
		t.Fatal("a message sent during the hiccup jumped the held queue")
	}
	if !sw.ultracode(name) {
		t.Fatal("ultracode chip fell back to off")
	}
	data, err := os.ReadFile(filepath.Join(heldDir(), name+".json"))
	if err != nil || !strings.Contains(string(data), `"held":["h","h2"]`) || !strings.Contains(string(data), `"unsent":["u"]`) {
		t.Fatalf("persisted %s %v", data, err)
	}
	// back to normal: the held messages go out in order
	f.set(func() { f.tid, f.st, f.clock = swTID, "idle", f.clock.Add(2*time.Hour) })
	sw.tick()
	if got := f.callList(); !reflect.DeepEqual(got, []string{"send h", "send h2"}) {
		t.Fatalf("calls = %q", got)
	}
}

func TestSwitchNoChangeFinishesAtOnce(t *testing.T) {
	f := &fakeSw{st: "working", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "xhigh"}, argv: []string{"claude"}}
	s, name := switchServer(t, f)
	w := postJSON(s.handleSwitch, `{"name":"`+name+`","model":"opus","effort":"xhigh"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"done"`) {
		t.Fatalf("no-change: %d %s", w.Code, w.Body)
	}
	if st, _ := swStatus(s.sw, name); st != "done" {
		t.Fatalf("status %s", st)
	}
	if s.sw.hold(name, "hi") {
		t.Fatal("held a message after a no-change switch")
	}
	f.set(func() { f.st = "idle" })
	s.sw.tick()
	if got := f.callList(); len(got) != 0 {
		t.Fatalf("calls = %q", got)
	}
	// a new switch can follow right away
	if w := postJSON(s.handleSwitch, `{"name":"`+name+`","model":"fable","effort":"high"}`); w.Code != http.StatusAccepted {
		t.Fatalf("follow-up: %d %s", w.Code, w.Body)
	}
}

func TestSwitchNameReusedWhilePending(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	f := &fakeSw{st: "working", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	if _, err := sw.request(name, SwitchReq{Model: "fable", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	sw.hold(name, "for the old chat")
	const newTID = "9f9f9f9f-0000-1111-2222-333344445555"
	f.set(func() { f.tid, f.st = newTID, "idle" })
	sw.tick()
	if got := f.callList(); len(got) != 0 {
		t.Fatalf("calls = %q", got)
	}
	v, ok := sw.view(name)
	if !ok || v.Status != "failed" || v.Err != "Couldn't switch: the chat changed before the switch could run." || !reflect.DeepEqual(v.Unsent, []string{"for the old chat"}) {
		t.Fatalf("view %+v %v", v, ok)
	}
}

func TestSendNotHeldWhileWaiting(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	f := &fakeSw{st: "working", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	sw.request(name, SwitchReq{Model: "fable", Effort: "high"})
	f.set(func() { f.st, f.waiting = "waiting", true })
	if sw.hold(name, "yes, go ahead") {
		t.Fatal("a reply to Claude's question was held")
	}
	f.set(func() { f.st, f.waiting = "working", false })
	if !sw.hold(name, "later") {
		t.Fatal("not held while working")
	}
}

func writeFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanCommands(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	c := filepath.Join(home, ".claude")
	writeFixture(t, c+"/skills/mine/SKILL.md", "---\nname: mine\ndescription: \"Does my thing\"\n---\nbody")
	writeFixture(t, c+"/skills/plain/SKILL.md", "no frontmatter here")
	writeFixture(t, c+"/skills/hidden/SKILL.md", "---\nname: hidden\ndescription: x\nuser-invocable: false\n---\n")
	writeFixture(t, c+"/skills/broken/SKILL.md", "---\nthis is: [not\njust garbage\n---\n")
	writeFixture(t, c+"/skills/folded/SKILL.md", "---\nname: folded\ndescription: >\n  First line here\n  second line\n---\n")
	writeFixture(t, c+"/commands/git/commit.md", "---\ndescription: Commit things\n---\n")
	pl := filepath.Join(home, "plug")
	writeFixture(t, pl+"/on/skills/deep/SKILL.md", "---\nname: deep\ndescription: Deep skill\n---\n")
	writeFixture(t, pl+"/on/commands/go.md", "---\ndescription: Go there\n---\n")
	writeFixture(t, pl+"/off/skills/nope/SKILL.md", "---\nname: nope\ndescription: no\n---\n")
	writeFixture(t, c+"/plugins/installed_plugins.json", `{"version":2,"plugins":{"on@mk":[{"scope":"user","installPath":"`+pl+`/on"}],"off@mk":[{"scope":"user","installPath":"`+pl+`/off"}]}}`)
	writeFixture(t, c+"/settings.json", `{"enabledPlugins":{"on@mk":true,"off@mk":false}}`)
	writeFixture(t, c+"/plugins/synced/abc/skills/sy/SKILL.md", "---\nname: sy\ndescription: Synced one\n---\n")
	writeFixture(t, cwd+"/.claude/commands/proj.md", "---\ndescription: Project thing\n---\n")

	got := map[string]Command{}
	for _, cmd := range scanCommands(filepath.Join(home, ".claude"), cwd) {
		got[cmd.Name] = cmd
	}
	want := map[string]string{"/mine": "your skill", "/folded": "your skill", "/git:commit": "your command",
		"/on:deep": "on", "/on:go": "on", "/sy": "synced", "/proj": "project", "/compact": "Claude Code"}
	for n, src := range want {
		if got[n].Source != src {
			t.Errorf("%s: source %q, want %q", n, got[n].Source, src)
		}
	}
	for _, n := range []string{"/plain", "/hidden", "/broken", "/off:nope", "/nope", "/plugin"} {
		if _, ok := got[n]; ok {
			t.Errorf("%s should not be listed", n)
		}
	}
	if got["/folded"].Desc != "First line here" || got["/mine"].Desc != "Does my thing" {
		t.Errorf("descriptions: %q %q", got["/folded"].Desc, got["/mine"].Desc)
	}
}

func TestCommandsCap(t *testing.T) {
	home := t.TempDir()
	for i := 0; i < 2500; i++ {
		writeFixture(t, filepath.Join(home, ".claude/skills", fmt.Sprintf("s%04d", i), "SKILL.md"), "---\ndescription: d\n---\n")
	}
	if n := len(scanCommands(filepath.Join(home, ".claude"), "")); n != 2000 {
		t.Errorf("got %d commands, want 2000", n)
	}
}

func TestScanCommandsRobust(t *testing.T) {
	home := t.TempDir()
	c := filepath.Join(home, ".claude")
	writeFixture(t, c+"/skills/listy/SKILL.md", "---\nname: listy\ndescription: Has a list\ntags:\n- IoT-security\n- more\n# comment\n---\n")
	writeFixture(t, c+"/skills/badname/SKILL.md", "---\nname: \"bad name/../x\"\ndescription: d\n---\n")
	writeFixture(t, c+"/skills/long/SKILL.md", "---\nname: "+strings.Repeat("a", 65)+"\ndescription: d\n---\n")
	writeFixture(t, c+"/skills/big/SKILL.md", "---\nname: big\ndescription: d\n"+strings.Repeat("x: y\n", 20000)+"---\n")
	writeFixture(t, c+"/commands/we ird.md", "---\ndescription: d\n---\n")
	// a real skill folder reached through a symlink is followed in ~/.claude/skills, a symlinked SKILL.md to a regular file too
	real := filepath.Join(home, "elsewhere")
	writeFixture(t, real+"/SKILL.md", "---\nname: linked\ndescription: Linked skill\n---\n")
	os.Symlink(real, c+"/skills/linked")
	// a FIFO named SKILL.md must not block the scan
	os.MkdirAll(c+"/skills/fifo", 0o755)
	if err := syscall.Mkfifo(c+"/skills/fifo/SKILL.md", 0o644); err != nil {
		t.Fatal(err)
	}
	// plugin: relative install path ignored, duplicate plugin name keeps the first marketplace, symlinked skill not followed
	pl := filepath.Join(home, "plug")
	writeFixture(t, pl+"/a/skills/one/SKILL.md", "---\nname: one\ndescription: d\n---\n")
	writeFixture(t, pl+"/b/skills/two/SKILL.md", "---\nname: two\ndescription: d\n---\n")
	writeFixture(t, pl+"/a/skills/target/SKILL.md", "---\nname: viaLink\ndescription: d\n---\n")
	os.Symlink(pl+"/a/skills/target", pl+"/a/skills/link")
	writeFixture(t, c+"/plugins/installed_plugins.json", `{"plugins":{"dup@b":[{"installPath":"`+pl+`/b"}],"dup@a":[{"installPath":"`+pl+`/a"}],"rel@m":[{"installPath":"relative/path"}]}}`)
	writeFixture(t, c+"/settings.json", `{"enabledPlugins":{"dup@a":true,"dup@b":true,"rel@m":true}}`)
	got := map[string]Command{}
	for _, cmd := range scanCommands(filepath.Join(home, ".claude"), "") {
		got[cmd.Name] = cmd
	}
	for _, n := range []string{"/listy", "/linked", "/dup:one", "/dup:viaLink"} {
		if _, ok := got[n]; !ok {
			t.Errorf("%s missing", n)
		}
	}
	for _, n := range []string{"/big", "/fifo", "/dup:two", "/dup:link", "/dup:target", "/bad name/../x", "/we ird"} {
		if _, ok := got[n]; ok {
			t.Errorf("%s should not be listed", n)
		}
	}
	for n := range got {
		if !commandName.MatchString(n[1:]) {
			t.Errorf("odd name %q", n)
		}
	}
}

func TestCommandsHandler(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	writeFixture(t, home+"/.claude/skills/mine/SKILL.md", "---\nname: mine\ndescription: Mine\n---\n")
	s := &server{liveList: []liveSession{{Name: "claude-work-1", Cwd: cwd}}, liveAt: time.Now().Add(time.Hour)}
	w := httptest.NewRecorder()
	s.handleCommands(w, httptest.NewRequest("GET", "/api/commands?name=nope", nil))
	if w.Code != 404 {
		t.Errorf("unknown session: %d", w.Code)
	}
	w = httptest.NewRecorder()
	s.handleCommands(w, httptest.NewRequest("GET", "/api/commands?name=claude-work-1", nil))
	if w.Code != 200 {
		t.Fatalf("code %d", w.Code)
	}
	var resp struct {
		Commands []map[string]any `json:"commands"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || len(resp.Commands) == 0 {
		t.Fatalf("bad response: %v %s", err, w.Body.String())
	}
	found := false
	for _, c := range resp.Commands {
		if len(c) != 3 || c["name"] == nil || c["desc"] == nil || c["source"] == nil {
			t.Fatalf("unexpected keys: %v", c)
		}
		found = found || c["name"] == "/mine"
	}
	if !found {
		t.Error("/mine missing")
	}
	// a new skill folder shows up, and a removed one goes away, without restarting
	writeFixture(t, home+"/.claude/skills/later/SKILL.md", "---\nname: later\ndescription: L\n---\n")
	names := func() map[string]bool {
		m := map[string]bool{}
		for _, c := range cachedCommands(filepath.Join(home, ".claude"), cwd) {
			m[c.Name] = true
		}
		return m
	}
	if !names()["/later"] {
		t.Error("cache missed a new skill")
	}
	os.RemoveAll(home + "/.claude/skills/later")
	if names()["/later"] {
		t.Error("cache kept a removed skill")
	}
	// CLAUDE_CONFIG_DIR moves Claude Code's folder, skills and all
	conf := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", conf)
	writeFixture(t, conf+"/skills/moved/SKILL.md", "---\nname: moved\ndescription: M\n---\n")
	w = httptest.NewRecorder()
	s.handleCommands(w, httptest.NewRequest("GET", "/api/commands?name=claude-work-1", nil))
	if body := w.Body.String(); !strings.Contains(body, `"/moved"`) || strings.Contains(body, `"/mine"`) {
		t.Errorf("CLAUDE_CONFIG_DIR not used: %s", body)
	}
}

func TestHandleNewFlags(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	root := t.TempDir()
	var got []string
	ctx, cancel := context.WithCancel(context.Background())
	s := &server{claude: []string{"claude"}, newRoot: root, root: ctx, startFn: func(dir string, argv []string) (string, error) {
		got = argv
		return "claude-x-1", nil
	}}
	// the choice savers handleNew starts would poll for a minute, into later tests' state folders:
	// they end with the test (they used to leak into TestNewSessionIDIgnoresReusedName, whose chat has
	// the same name)
	t.Cleanup(func() { cancel(); s.choices.Wait() })
	cases := []struct {
		body string
		want []string // nil: rejected with 400
	}{
		{`{"dir":"` + root + `","model":"sonnet","effort":"low"}`, []string{"claude", "--model", "sonnet", "--effort", "low"}},
		{`{"dir":"` + root + `","model":"opus","ultracode":true}`, []string{"claude", "--model", "opus", "--effort", "ultracode"}},
		{`{"dir":"` + root + `"}`, []string{"claude"}},
		{`{"dir":"` + root + `","model":"--x"}`, nil},
		{`{"dir":"` + root + `","effort":"huge"}`, nil},
		{`{"dir":"` + root + `","model":"claude-opus-4-6","ultracode":true}`, nil},
		{`{"dir":"` + root + `","model":"claude-opus-4-6","effort":"xhigh"}`, nil},
	}
	for _, c := range cases {
		got = nil
		w := postJSON(s.handleNew, c.body)
		if c.want == nil {
			if w.Code != http.StatusBadRequest || got != nil {
				t.Errorf("%s: code %d argv %v, want 400 and no start", c.body, w.Code, got)
			}
			continue
		}
		if w.Code != 200 || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: code %d argv %v, want %v", c.body, w.Code, got, c.want)
		}
	}
}

func TestSaveChoiceWhenKnown(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	n := 0
	saveChoiceWhenKnown(context.Background(), func() string {
		if n++; n < 3 {
			return ""
		}
		return "0123abcd-4567"
	}, ChatChoice{Model: "sonnet", Effort: "low"}, time.Millisecond, time.Second)
	if c, ok := loadChoice("0123abcd-4567"); !ok || c.Model != "sonnet" || c.Effort != "low" {
		t.Fatalf("choice not saved: %v %v", c, ok)
	}
}

func TestSwitchEffortKeepsModelVersion(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	// an effort change on an older Opus asked as "opus" (the sheet sends the family) stays on it
	f := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-4-7", "Opus 4.7", "high"}, argv: []string{"claude", "--model", "opus"}}
	sw := newFakeSwitcher(f)
	if _, err := sw.request(name, SwitchReq{Model: "opus", Effort: "max"}); err != nil {
		t.Fatal(err)
	}
	sw.tick()
	if want := []string{"claude", "--resume", swTID, "--model", "claude-opus-4-7", "--effort", "max"}; len(f.starts) != 1 || !reflect.DeepEqual(f.starts[0], want) {
		t.Fatalf("starts = %q", f.starts)
	}
	if c, ok := loadChoice(swTID); !ok || c.Model != "claude-opus-4-7" || c.Effort != "max" {
		t.Fatalf("choice %+v %v", c, ok)
	}
	f.set(func() { f.cur = &SessionModel{"claude-opus-4-7", "Opus 4.7", "max"} })
	sw.tick()
	if st, _ := swStatus(sw, name); st != "done" {
		t.Fatalf("status %s", st)
	}
	// a 1M context the command asked for stays
	f2 := &fakeSw{st: "idle", cur: &SessionModel{"claude-sonnet-5-5", "Sonnet 5.5", "high"}, argv: []string{"claude", "--model", "sonnet[1m]"}}
	sw2 := newFakeSwitcher(f2)
	sw2.request(name, SwitchReq{Model: "sonnet", Effort: "low"})
	sw2.tick()
	if want := []string{"claude", "--resume", swTID, "--model", "claude-sonnet-5-5[1m]", "--effort", "low"}; len(f2.starts) != 1 || !reflect.DeepEqual(f2.starts[0], want) {
		t.Fatalf("1m starts = %q", f2.starts)
	}
	// another family is a real change: the alias goes as asked
	f3 := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-4-7", "Opus 4.7", "high"}, argv: []string{"claude"}}
	sw3 := newFakeSwitcher(f3)
	sw3.request(name, SwitchReq{Model: "fable", Effort: "high"})
	sw3.tick()
	if want := []string{"claude", "--resume", swTID, "--model", "fable", "--effort", "high"}; len(f3.starts) != 1 || !reflect.DeepEqual(f3.starts[0], want) {
		t.Fatalf("family starts = %q", f3.starts)
	}
}

func TestQueueDepth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	since := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	op := func(o, ts string) string {
		return `{"type":"queue-operation","operation":"` + o + `","timestamp":"` + ts + `","sessionId":"x"}` + "\n"
	}
	cases := []struct {
		lines string
		want  int
	}{
		{"", 0},
		{op("enqueue", "2026-12-15T12:00:01.000Z"), 1},
		{op("enqueue", "2026-12-15T12:00:01.000Z") + op("dequeue", "2026-12-15T12:00:02.000Z"), 0},
		{op("enqueue", "2026-12-15T12:00:01.000Z") + op("enqueue", "2026-12-15T12:00:01.500Z") + op("remove", "2026-12-15T12:00:02.000Z"), 1},
		{op("enqueue", "2026-12-15T12:00:01.000Z") + op("enqueue", "2026-12-15T12:00:01.500Z") + op("popAll", "2026-12-15T12:00:02.000Z"), 0},
		// left by an earlier process (before this one started): it never comes out of the queue
		{op("enqueue", "2026-12-15T11:59:00.000Z"), 0},
		// a dequeue whose enqueue came before doesn't go negative
		{op("enqueue", "2026-12-15T11:59:00.000Z") + op("dequeue", "2026-12-15T12:00:01.000Z") + op("enqueue", "2026-12-15T12:00:02.000Z"), 1},
		{`{"type":"user","message":{"content":"\"queue-operation\""}}` + "\n", 0},
	}
	for i, c := range cases {
		os.WriteFile(path, []byte(c.lines), 0o600)
		if got, _ := queueDepth(path, since); got != c.want {
			t.Errorf("case %d: %d, want %d", i, got, c.want)
		}
	}
	os.WriteFile(path, []byte(op("enqueue", "2026-12-15T12:00:01.000Z")+op("dequeue", "2026-12-15T12:00:02.500Z")+op("enqueue", "2026-12-15T11:00:00.000Z")), 0o600)
	if n, last := queueDepth(path, since); n != 0 || !last.Equal(since.Add(2500*time.Millisecond)) {
		t.Errorf("last op: %d %v", n, last)
	}
	if n, _ := queueDepth(filepath.Join(t.TempDir(), "missing"), since); n != 0 {
		t.Error("missing transcript")
	}
}

func TestSwitchWaitsForQueuedMessages(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	// Claude's turn just ended with a message in its own queue: it takes that in next, so no restart
	f := &fakeSw{st: "idle", queued: 1, cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	sw.request(name, SwitchReq{Model: "fable", Effort: "high"})
	sw.tick()
	if st, _ := swStatus(sw, name); st != "pending" || len(f.callList()) != 0 {
		t.Fatalf("queued: %s %q", st, f.callList())
	}
	f.set(func() { f.queued = 0 })
	sw.tick()
	if st, _ := swStatus(sw, name); st != "switching" {
		t.Fatalf("status %s", st)
	}
}

func TestReapKeepsSwitchingChat(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	old := time.Now().Add(-time.Minute)
	files := []string{filepath.Join(sessionsDir(), name+".json"), filepath.Join(argvDir(), name+".json"), filepath.Join(uploadsDir(), name, "a.png"), filepath.Join(seenDir(), name)}
	for _, p := range files {
		writeFixture(t, p, "[]")
		os.Chtimes(p, old, old)
		os.Chtimes(filepath.Dir(p), old, old)
	}
	os.Chtimes(filepath.Join(uploadsDir(), name), old, old)
	// tmux doesn't list the chat (killed, not started again yet) while its switch is under way
	f := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	sw.request(name, SwitchReq{Model: "fable", Effort: "high"})
	sw.tick()
	s := &server{sw: sw}
	if !s.keepState(name) {
		t.Fatal("a switching chat isn't kept")
	}
	reapStates(nil, s.keepState)
	for _, p := range files {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s reaped during the switch", p)
		}
	}
	// once it's done and the chat is really gone, they go
	f.set(func() { f.cur = &SessionModel{"claude-fable-5-2", "Fable 5.2", "high"} })
	sw.tick()
	if s.keepState(name) {
		t.Fatal("a finished switch still keeps the chat's files")
	}
	reapStates(nil, s.keepState)
	if _, err := os.Stat(files[1]); !os.IsNotExist(err) {
		t.Fatal("argv not reaped after the switch")
	}
}

func TestNewSessionIDIgnoresReusedName(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-x-1"
	writeState(name, HookState{State: "idle", SessionID: "0000aaaa-0000"})
	lookup := newSessionID(name, readStates()[name].SessionID)
	if id := lookup(); id != "" {
		t.Fatalf("got the previous chat's id %q", id)
	}
	writeState(name, HookState{State: "idle", SessionID: "1111bbbb-1111"})
	if id := lookup(); id != "1111bbbb-1111" {
		t.Fatalf("id %q", id)
	}
	// end to end: the new chat's choice lands under its own transcript, not the old one's
	writeState(name, HookState{State: "idle", SessionID: "0000aaaa-0000"})
	go func() {
		time.Sleep(20 * time.Millisecond)
		writeState(name, HookState{State: "idle", SessionID: "2222cccc-2222"})
	}()
	saveChoiceWhenKnown(context.Background(), newSessionID(name, "0000aaaa-0000"), ChatChoice{Model: "sonnet"}, time.Millisecond, time.Second)
	if _, ok := loadChoice("0000aaaa-0000"); ok {
		t.Fatal("choice saved under the previous chat")
	}
	if c, ok := loadChoice("2222cccc-2222"); !ok || c.Model != "sonnet" {
		t.Fatalf("choice %+v %v", c, ok)
	}
}

func TestSwitchConfirmsWithoutStatusLine(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	// no model ever reported: `tether limits` isn't the status line
	f := &fakeSw{st: "idle", argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	if _, err := sw.request(name, SwitchReq{Model: "fable", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	sw.tick()
	if st, _ := swStatus(sw, name); st != "switching" {
		t.Fatalf("status %s", st)
	}
	// a hook from before the restart, or a fresh start rather than a resume, doesn't confirm
	for _, h := range []HookState{
		{Event: "SessionStart", Source: "resume", Updated: f.clock.Add(-time.Minute).Unix(), At: f.clock.Add(-time.Minute).UnixMilli()},
		// the old process's own resume hook, from the same second as the kill but before it
		{Event: "SessionStart", Source: "resume", Updated: f.clock.Unix(), At: f.clock.UnixMilli() - 1},
		// no ms (a hook from before At): the same second isn't enough
		{Event: "SessionStart", Source: "resume", Updated: f.clock.Unix()},
		{Event: "SessionStart", Source: "startup", Updated: f.clock.Unix(), At: f.clock.UnixMilli()},
		{Event: "Stop", Updated: f.clock.Unix(), At: f.clock.UnixMilli()},
	} {
		f.set(func() { f.hook = h })
		sw.tick()
		if st, _ := swStatus(sw, name); st != "switching" {
			t.Fatalf("%+v confirmed: %s", h, st)
		}
	}
	f.set(func() {
		f.hook = HookState{State: "idle", Event: "SessionStart", Source: "resume", Updated: f.clock.Unix(), At: f.clock.UnixMilli() + 400}
	})
	sw.tick()
	if st, msg := swStatus(sw, name); st != "done" || msg != "" {
		t.Fatalf("status %s %q", st, msg)
	}
	// with the status line set up, the hook alone isn't enough: the model has to show
	f2 := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	sw2 := newFakeSwitcher(f2)
	sw2.request(name, SwitchReq{Model: "fable", Effort: "high"})
	sw2.tick()
	f2.set(func() {
		f2.hook = HookState{Event: "SessionStart", Source: "resume", Updated: f2.clock.Unix(), At: f2.clock.UnixMilli() + 400}
	})
	sw2.tick()
	if st, _ := swStatus(sw2, name); st != "switching" {
		t.Fatalf("status line chat confirmed by the hook: %s", st)
	}
}

func TestHookRecordsSessionStartSource(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("TETHER_SESSION", "claude-a-1")
	run := func(in string) {
		r, w, _ := os.Pipe()
		w.WriteString(in)
		w.Close()
		old := os.Stdin
		os.Stdin = r
		defer func() { os.Stdin = old }()
		cmdHook()
	}
	run(`{"hook_event_name":"SessionStart","source":"resume","session_id":"abc"}`)
	if st := readStates()["claude-a-1"]; st.Event != "SessionStart" || st.Source != "resume" || st.State != "idle" {
		t.Fatalf("state %+v", st)
	}
	run(`{"hook_event_name":"UserPromptSubmit","source":"resume","session_id":"abc"}`)
	if st := readStates()["claude-a-1"]; st.Source != "" {
		t.Fatalf("source kept on another event: %+v", st)
	}
}

func TestSwitchBothRestartsFailKeepsMessages(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	f := &fakeSw{st: "working", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"},
		startErrs: []error{fmt.Errorf("boom"), fmt.Errorf("no tmux")}}
	sw := newFakeSwitcher(f)
	sw.request(name, SwitchReq{Model: "fable", Effort: "high"})
	if !sw.hold(name, "one") || !sw.hold(name, "two") {
		t.Fatal("not held")
	}
	f.set(func() { f.st = "idle" })
	sw.tick()
	st, msg := swStatus(sw, name)
	if st != "failed" || msg != "Couldn't switch: boom, and the chat couldn't be started again: no tmux." {
		t.Fatalf("status %s %q", st, msg)
	}
	// the chat is gone: nothing can be typed, and nothing is lost
	f.set(func() { f.st = "" })
	sw.tick()
	sw.tick()
	if len(f.sent) != 0 {
		t.Fatalf("sent %q", f.sent)
	}
	list := listUnsent()
	if len(list) != 1 || list[0].Name != name || list[0].Error != msg || !reflect.DeepEqual(list[0].Texts, []string{"one", "two"}) {
		t.Fatalf("unsent %+v", list)
	}
	if info, err := os.Stat(filepath.Join(unsentDir(), list[0].ID+".json")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("unsent file %v %v", info, err)
	}
	// dismissed from the home screen
	if w := postJSON((&server{}).handleUnsentDismiss, `{"id":"../x"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad id: %d", w.Code)
	}
	if w := postJSON((&server{}).handleUnsentDismiss, `{"id":"`+list[0].ID+`"}`); w.Code != http.StatusOK {
		t.Fatalf("dismiss: %d %s", w.Code, w.Body)
	}
	if len(listUnsent()) != 0 {
		t.Fatal("dismissed messages still listed")
	}
	// a finished switch whose chat ends with unsent messages keeps them too
	f2 := &fakeSw{st: "working", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "xhigh"}, argv: []string{"claude"}, sendErr: fmt.Errorf("tmux gone")}
	sw2 := newFakeSwitcher(f2)
	sw2.request(name, SwitchReq{Model: "opus", Effort: "xhigh", Ultracode: true})
	sw2.hold(name, "three")
	f2.set(func() { f2.st = "idle" })
	sw2.tick()
	f2.set(func() { f2.st = "" })
	sw2.tick()
	if l := listUnsent(); len(l) != 1 || l[0].Error != "Couldn't send them: the chat ended." || !reflect.DeepEqual(l[0].Texts, []string{"three"}) {
		t.Fatalf("unsent %+v", l)
	}
}

func TestUnsentCap(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	for i := range maxUnsent + 3 {
		saveUnsent("claude-work-1", "x", []string{fmt.Sprint(i)}, at.Add(time.Duration(i)*time.Second))
	}
	l := listUnsent()
	if len(l) != maxUnsent || l[0].Texts[0] != "3" {
		t.Fatalf("%d kept, first %v", len(l), l[0].Texts)
	}
}

func TestNoteSentUltracodeNeedsXhigh(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	f := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-4-6", "Opus 4.6", "high"}, argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	sw.noteSent(name, "/effort ultracode on")
	if sw.ultracode(name) {
		t.Fatal("ultracode on for a model without xhigh")
	}
	f.set(func() { f.cur = &SessionModel{"claude-opus-5-5", "Opus 5.5", "xhigh"} })
	sw.noteSent(name, "/effort ultracode")
	if !sw.ultracode(name) {
		t.Fatal("ultracode not on")
	}
	f.set(func() { f.cur = &SessionModel{"claude-opus-4-6", "Opus 4.6", "high"} })
	sw.noteSent(name, "/effort ultracode off") // off always counts
	if sw.ultracode(name) {
		t.Fatal("ultracode still on")
	}
}

func TestUltracodeChoiceCached(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	f := &fakeSw{st: "idle", argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	if err := saveChoice(swTID, ChatChoice{Ultracode: true}); err != nil {
		t.Fatal(err)
	}
	if !sw.ultracode(name) {
		t.Fatal("saved ultracode not read")
	}
	// read once: a change on disk that didn't go through saveChoice isn't seen
	p, _ := choicePath(swTID)
	os.WriteFile(p, []byte(`{"ultracode":false}`), 0o600)
	if !sw.ultracode(name) {
		t.Fatal("choice read again on every poll")
	}
	// a save anywhere (a resume, a new chat) makes it read again
	if err := saveChoice(swTID, ChatChoice{}); err != nil {
		t.Fatal(err)
	}
	if sw.ultracode(name) {
		t.Fatal("cache not dropped after a save")
	}
}

func TestSwitchLastEnded(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	f := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	if sw.lastEnded(name) != "" {
		t.Fatal("ended before any switch")
	}
	sw.request(name, SwitchReq{Model: "fable", Effort: "high"})
	sw.tick()
	f.set(func() { f.cur = &SessionModel{"claude-fable-5-2", "Fable 5.2", "high"} })
	sw.tick()
	f.set(func() { f.clock = f.clock.Add(time.Hour) })
	sw.tick() // finished long ago: the chip shows nothing, the page can still tell it ended
	if v, ok := sw.view(name); ok || sw.lastEnded(name) != "done" {
		t.Fatalf("view %+v %v, ended %q", v, ok, sw.lastEnded(name))
	}
	if m := (&server{sw: sw}).modelInfo(name); m["ended"] != "done" {
		t.Fatalf("model block %v", m)
	}
	// a new chat on the name doesn't inherit it
	f.set(func() { f.tid = "9f9f9f9f-0000-1111-2222-333344445555" })
	if sw.lastEnded(name) != "" {
		t.Fatal("new chat inherited the end")
	}
	// a switch tether restarted in the middle of is lost, even with nothing held
	f.set(func() { f.tid = swTID })
	data, _ := json.Marshal(heldFile{TID: swTID, Req: SwitchReq{Model: "sonnet"}, Status: "pending"})
	writeAtomic(filepath.Join(heldDir(), name+".json"), data)
	sw2 := newFakeSwitcher(f)
	sw2.recover()
	if sw2.lastEnded(name) != "lost" {
		t.Fatalf("ended %q", sw2.lastEnded(name))
	}
}

func TestSwitchQueuedFromTranscript(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	path := filepath.Join(projectsDir(), "-w", swTID+".jsonl")
	created := time.Now().Add(-time.Hour)
	s := &server{liveList: []liveSession{{Name: name, Created: created}}, liveAt: time.Now().Add(time.Hour)}
	op := func(o string, at time.Time, content string) string {
		return `{"type":"queue-operation","operation":"` + o + `","timestamp":"` + at.UTC().Format(time.RFC3339Nano) + `","content":` + strconv.Quote(content) + `}` + "\n"
	}
	state := func(st string, at time.Time) {
		os.MkdirAll(sessionsDir(), 0o700)
		os.WriteFile(filepath.Join(sessionsDir(), name+".json"), []byte(`{"state":"`+st+`","session_id":"`+swTID+`","transcript":"`+path+`","updated":`+fmt.Sprint(at.Unix())+`,"at":`+fmt.Sprint(at.UnixMilli())+`}`), 0o600)
	}
	t0 := created.Add(time.Minute)
	state("working", t0)
	writeFixture(t, path, op("enqueue", t0.Add(time.Second), "do this next"))
	if n := s.switchQueued(name); n != 1 {
		t.Fatalf("queued %d", n)
	}
	// just taken in: Claude's next turn may not have reported yet, so it still holds
	writeFixture(t, path, op("enqueue", t0.Add(time.Second), "do this next")+op("dequeue", time.Now(), ""))
	if n := s.switchQueued(name); n != 1 {
		t.Fatalf("just dequeued %d", n)
	}
	writeFixture(t, path, op("enqueue", t0.Add(time.Second), "do this next")+op("dequeue", time.Now().Add(-time.Minute), ""))
	if n := s.switchQueued(name); n != 0 {
		t.Fatalf("settled %d", n)
	}
	// replayed from a real transcript: three enqueues mid-turn, two of them background task
	// notifications, and a single dequeue. Task notifications never count.
	tn := "<task-notification>\n<task-id>x</task-id>\n</task-notification>"
	unmatched := op("enqueue", t0.Add(time.Second), tn) + op("enqueue", t0.Add(2*time.Second), "user text") + op("enqueue", t0.Add(3*time.Second), tn) + op("dequeue", t0.Add(4*time.Second), "") + op("enqueue", t0.Add(5*time.Second), "another")
	writeFixture(t, path, unmatched)
	if n := s.switchQueued(name); n != 1 {
		t.Fatalf("mid-turn %d", n)
	}
	// the turn just ended (Stop: idle) and Claude hasn't taken the queued message in yet: the Stop
	// hook runs a fraction of a second before the dequeue, so it still holds
	state("idle", time.Now())
	if n := s.switchQueued(name); n != 1 {
		t.Fatalf("just after the turn end, before the dequeue %d", n)
	}
	// the turn ended a while after them (Stop: idle): whatever was queued went in
	state("idle", t0.Add(10*time.Second))
	if n := s.switchQueued(name); n != 0 {
		t.Fatalf("after the turn ended %d", n)
	}
	// a message queued after that turn end counts again
	writeFixture(t, path, unmatched+op("enqueue", t0.Add(20*time.Second), "queued after"))
	if n := s.switchQueued(name); n != 1 {
		t.Fatalf("queued after the turn end %d", n)
	}
	if n := s.switchQueued("claude-other-1"); n != 0 {
		t.Fatalf("unknown chat %d", n)
	}

	// end to end: the unmatched pattern holds a switch until the turn-end hook, then it fires
	f := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	sw.queued = s.switchQueued
	s.sw = sw
	state("idle", t0) // an idle report from before the turn the notifications came in
	writeFixture(t, path, unmatched)
	sw.request(name, SwitchReq{Model: "fable", Effort: "high"})
	sw.tick()
	if st, _ := swStatus(sw, name); st != "pending" || len(f.callList()) != 0 {
		t.Fatalf("held: %s %q", st, f.callList())
	}
	if ws := s.modelInfo(name)["warnings"].([]Warning); len(ws) != 1 || ws[0].Kind != "queued" {
		t.Fatalf("warnings %v", ws)
	}
	state("idle", t0.Add(10*time.Second))
	sw.tick()
	if st, _ := swStatus(sw, name); st != "switching" {
		t.Fatalf("after the idle hook: %s", st)
	}
}

func TestSwitchQueuedWarningAndForce(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-work-1"
	f := &fakeSw{st: "idle", queued: 2, cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	sw.request(name, SwitchReq{Model: "fable", Effort: "high"})
	sw.tick()
	m := (&server{sw: sw}).modelInfo(name)
	ws, _ := m["warnings"].([]Warning)
	if m["status"] != "pending" || len(ws) != 1 || ws[0].Kind != "queued" || ws[0].Text != "Waiting for queued messages to go in first." || ws[0].Blocks {
		t.Fatalf("model block %v", m)
	}
	// no queued warning while Claude works: busy says it
	f.set(func() { f.st = "working" })
	if ws := (&server{sw: sw}).modelInfo(name)["warnings"].([]Warning); len(ws) != 1 || ws[0].Kind != "busy" {
		t.Fatalf("working warnings %v", ws)
	}
	// "Switch now anyway" goes past the queue
	f.set(func() { f.st = "idle" })
	if err := sw.forceNow(name); err != nil {
		t.Fatal(err)
	}
	sw.tick()
	if st, _ := swStatus(sw, name); st != "switching" {
		t.Fatalf("forced: %s", st)
	}
}

// While a switch is pending, the error card's model picker (and its list) is refused: the switch
// would restart on a model of its own. Stopping a background command isn't: a pending switch may be
// waiting for that very command. Once the switch restarts the chat, every screen waits.
func TestScreensRefusedDuringSwitch(t *testing.T) {
	f := &fakeSw{st: "working", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	s, name := switchServer(t, f)
	s.liveList, s.liveAt = []liveSession{{Name: name, State: "idle"}}, time.Now().Add(time.Hour)
	if w := postJSON(s.handleSwitch, `{"name":"`+name+`","model":"fable","effort":"high"}`); w.Code != http.StatusAccepted {
		t.Fatalf("switch: %d %s", w.Code, w.Body)
	}
	models := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.handleModels(w, httptest.NewRequest("GET", "/api/models?name="+name, nil))
		return w
	}
	refused := func(w *httptest.ResponseRecorder) bool {
		return w.Code == http.StatusConflict && strings.Contains(w.Body.String(), "a model switch is under way")
	}
	for what, w := range map[string]*httptest.ResponseRecorder{"model": postJSON(s.handleModel, `{"name":"`+name+`","label":"Sonnet"}`), "models": models()} {
		if !refused(w) {
			t.Errorf("pending, %s: %d %s", what, w.Code, w.Body)
		}
	}
	if w := postJSON(s.handleShellStop, `{"name":"`+name+`","id":"b1"}`); refused(w) || s.switchTyping(name) {
		t.Errorf("pending, stop refused: %d %s", w.Code, w.Body)
	}
	// fired: the chat restarts, and every screen waits until the new process confirms
	f.set(func() { f.st = "idle" })
	s.sw.tick()
	if st, _ := swStatus(s.sw, name); st != "switching" {
		t.Fatalf("status %q", st)
	}
	if w := postJSON(s.handleShellStop, `{"name":"`+name+`","id":"b1"}`); !refused(w) {
		t.Errorf("switching, stop: %d %s", w.Code, w.Body)
	}
	if err := s.withScreen(name, "/tasks", "x to stop", func() error { t.Error("the screen opened"); return nil }); err != errSwitchUnderWay {
		t.Errorf("withScreen = %v", err)
	}
}

// A pending switch waiting for a background command: stopping it from the web UI goes through, and
// once the command is gone the switch fires.
func TestShellStopDuringPendingSwitch(t *testing.T) {
	f := &fakeSw{st: "idle", bg: "npm run dev", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	s, name := switchServer(t, f)
	// a live chat with a transcript, so the stop gets past the lookup and on to the screen lock
	t.Setenv("TETHER_PROJECTS_DIR", t.TempDir())
	path := filepath.Join(projectsDir(), "p", "11111111-1111-4111-8111-111111111111.jsonl")
	os.MkdirAll(filepath.Dir(path), 0o700)
	started := `{"type":"user","timestamp":"2026-12-19T10:00:00Z","toolUseResult":{"backgroundTaskId":"b1"},"message":{"role":"user","content":[{"tool_use_id":"tu1","type":"tool_result","content":"Command running in background with ID: b1"}]}}
`
	ended := started + `{"type":"queue-operation","content":"<task-id>b1</task-id><status>killed</status>"}
`
	os.WriteFile(path, []byte(ended), 0o600)
	writeState(name, HookState{Transcript: path})
	s.liveList, s.liveAt = []liveSession{{Name: name, State: "idle"}}, time.Now().Add(time.Hour)
	if w := postJSON(s.handleSwitch, `{"name":"`+name+`","model":"fable","effort":"high"}`); w.Code != http.StatusAccepted {
		t.Fatalf("switch: %d %s", w.Code, w.Body)
	}
	s.sw.tick()
	if st, _ := swStatus(s.sw, name); st != "pending" || !s.switchBusy(name) {
		t.Fatalf("status %q", st)
	}
	if w := postJSON(s.handleShellStop, `{"name":"`+name+`","id":"b1"}`); w.Code != http.StatusOK || s.switchTyping(name) {
		t.Fatalf("stop refused: %d %s", w.Code, w.Body)
	}
	f.set(func() { f.bg = "" }) // stopped
	s.sw.tick()
	if got := f.callList(); len(got) < 2 || got[0] != "kill "+name || !strings.HasPrefix(got[1], "start "+name) {
		t.Fatalf("calls = %q", got)
	}
	// restarting, with the command still listed: the screen lock refuses it, as the handler does
	os.WriteFile(path, []byte(started), 0o600)
	if !s.switchTyping(name) {
		t.Fatal("the switch isn't holding the terminal")
	}
	if w := postJSON(s.handleShellStop, `{"name":"`+name+`","id":"b1"}`); w.Code != http.StatusConflict {
		t.Errorf("restarting, stop: %d %s", w.Code, w.Body)
	}
	if err := s.stopShell(name, path, "b1"); err != errSwitchUnderWay {
		t.Errorf("stopShell = %v", err)
	}
}

// A switch that gets the terminal after the handler's own check, while the stop waits for the screen
// lock: the lock's check refuses it, and the handler says so as a conflict, not as Claude Code failing.
func TestShellStopSwitchAfterCheck(t *testing.T) {
	f := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	s, name := switchServer(t, f)
	t.Setenv("TETHER_PROJECTS_DIR", t.TempDir())
	path := filepath.Join(projectsDir(), "p", "22222222-2222-4222-8222-222222222222.jsonl")
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte(`{"type":"user","timestamp":"2026-12-19T10:00:00Z","toolUseResult":{"backgroundTaskId":"b1"},"message":{"role":"user","content":[{"tool_use_id":"tu1","type":"tool_result","content":"Command running in background with ID: b1"}]}}
`), 0o600)
	writeState(name, HookState{Transcript: path})
	s.liveList, s.liveAt = []liveSession{{Name: name, State: "working"}}, time.Now().Add(time.Hour)
	if s.switchTyping(name) {
		t.Fatal("a switch has the terminal already")
	}
	unlock := lockScreen(name) // the stop gets past the handler's check, then waits here
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- postJSON(s.handleShellStop, `{"name":"`+name+`","id":"b1"}`) }()
	// past the check: the session lookup after it marks the session as used from the web
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(webUseDir(), name)); err == nil {
			break
		}
		if time.Now().After(deadline) {
			unlock()
			t.Fatal("the stop never got past the check")
		}
	}
	s.sw.mu.Lock()
	s.sw.pending[name] = &pendingSwitch{Status: "switching"} // the switch restarts the chat
	s.sw.mu.Unlock()
	if !s.switchTyping(name) {
		t.Fatal("the switch isn't holding the terminal")
	}
	unlock()
	if w := <-done; w.Code != http.StatusConflict {
		t.Errorf("stop: %d %s", w.Code, w.Body)
	}
}

// The switcher holds the chat's terminal while it restarts it or types in it, so a screen tether
// drives there waits for it.
func TestSwitchHoldsScreenLock(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-lock-1"
	f := &fakeSw{st: "idle", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	inKill, release := make(chan struct{}), make(chan struct{})
	kill := sw.kill
	sw.kill = func(n string) error { close(inKill); <-release; return kill(n) }
	if _, err := sw.request(name, SwitchReq{Model: "fable", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { sw.tick(); close(done) }()
	<-inKill
	m, _ := screenLocks.Load(name)
	if m.(*sync.Mutex).TryLock() {
		t.Error("the screen lock was free during the restart")
		m.(*sync.Mutex).Unlock()
	}
	got := make(chan struct{})
	go func() { unlock := lockScreen(name); close(got); unlock() }()
	select {
	case <-got:
		t.Fatal("a screen got the terminal during the restart")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	<-done
	select {
	case <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("the screen lock wasn't given back")
	}
}

// A model picked from the error card while a switch of ours was only pending wins: ours would
// restart on the model the chat had before, so it ends without firing, and what it held goes out.
func TestSwitchYieldsToErrorCardModel(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const name = "claude-yield-1"
	f := &fakeSw{st: "working", cur: &SessionModel{"claude-opus-5-5", "Opus 5.5", "high"}, argv: []string{"claude"}}
	sw := newFakeSwitcher(f)
	if _, err := sw.request(name, SwitchReq{Effort: "low"}); err != nil {
		t.Fatal(err)
	}
	if !sw.hold(name, "after") {
		t.Fatal("not held")
	}
	sw.yield(name)
	if st, msg := swStatus(sw, name); st != "failed" || !strings.Contains(msg, "error card") {
		t.Fatalf("status %q %q", st, msg)
	}
	f.set(func() { f.st = "idle" })
	sw.tick()
	if got := f.callList(); !reflect.DeepEqual(got, []string{"send after"}) {
		t.Fatalf("calls = %q", got)
	}
	sw.yield(name) // nothing pending: nothing happens
	if st, _ := swStatus(sw, name); st != "failed" {
		t.Fatalf("status %q", st)
	}
}

// startPush runs "tether push --kind <kind> name title body [buttons]" in a child: the child takes the
// kind off the front and sends that kind's priority and tags. With no kind, the defaults.
func TestCmdPushKind(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		got = append(got, m)
	}))
	defer srv.Close()
	cfgDir := filepath.Join(t.TempDir(), "tether")
	os.MkdirAll(cfgDir, 0o700)
	os.WriteFile(filepath.Join(cfgDir, "ntfy.env"), []byte("NTFY_URL="+srv.URL+"\nNTFY_TOPIC=T\n"), 0o600)
	t.Setenv("XDG_CONFIG_HOME", filepath.Dir(cfgDir))
	for _, c := range []struct {
		args []string
		kind string
		want float64
	}{
		{[]string{"--kind", pushNeeds, "claude-x-1", "t", "b", "buttons"}, pushNeeds, 4},
		{[]string{"--kind", pushError, "claude-x-1", "t", "b"}, pushError, 4},
		{[]string{"--kind", pushDone, "claude-x-1", "t", "b"}, pushDone, 3},
		{[]string{"--kind", pushOnline, "", "t", "b"}, pushOnline, 4},
		{[]string{"claude-x-1", "t", "b"}, "", 4},
	} {
		got = nil
		cmdPush(c.args)
		if len(got) != 1 {
			t.Fatalf("%q: %d messages", c.args, len(got))
		}
		m := got[0]
		var tags []string
		for _, x := range m["tags"].([]any) {
			tags = append(tags, x.(string))
		}
		if m["priority"] != c.want || m["title"] != "t" || m["message"] != "b" || !reflect.DeepEqual(tags, pushTags(c.kind)) {
			t.Errorf("%q: priority %v title %v message %v tags %v", c.args, m["priority"], m["title"], m["message"], tags)
		}
	}
	if pushPriority("") != 4 || !reflect.DeepEqual(pushTags(""), []string{"robot"}) {
		t.Errorf("no kind: priority %d, tags %v", pushPriority(""), pushTags(""))
	}
}

func TestPushPriority(t *testing.T) {
	for kind, want := range map[string]int{pushNeeds: 4, pushError: 4, pushDone: 3, pushLogin: 4, pushOnline: 4, pushPIN: 4} {
		if got := pushPriority(kind); got != want {
			t.Errorf("pushPriority(%q) = %d, want %d", kind, got, want)
		}
	}
}

func TestPushTags(t *testing.T) {
	for _, kind := range pushKinds {
		if tags := pushTags(kind); len(tags) == 0 || tags[0] != "robot" {
			t.Errorf("pushTags(%q) = %v, want robot first", kind, tags)
		}
	}
	for kind, want := range map[string]string{pushNeeds: "raising_hand", pushError: "warning", pushDone: "white_check_mark"} {
		if tags := pushTags(kind); len(tags) != 2 || tags[1] != want {
			t.Errorf("pushTags(%q) = %v, want robot and %s", kind, tags, want)
		}
	}
}

func TestPushMsgKind(t *testing.T) {
	cfg := map[string]string{}
	if got := pushMsg(cfg, pushDone, "s", "t", "b")["priority"]; got != 3 {
		t.Errorf("done priority = %v, want 3", got)
	}
	if got := pushMsg(cfg, pushNeeds, "s", "t", "b")["priority"]; got != 4 {
		t.Errorf("needs priority = %v, want 4", got)
	}
}

func TestShareRouteServesApp(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	static, _ := fs.Sub(webFS, "assets/web")
	h := appPage(static, http.FileServerFS(static))
	get := func(url string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest("GET", url, nil))
		return w
	}
	home, share := get("/"), get("/share?text=hello&url=https%3A%2F%2Fexample.test")
	if share.Code != 200 || share.Body.String() != home.Body.String() || share.Header().Get("X-Tether-App") == "" {
		t.Fatalf("/share: %d, same body as /: %v", share.Code, share.Body.String() == home.Body.String())
	}
	if share.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("/share Cache-Control = %q", share.Header().Get("Cache-Control"))
	}
	if w := get("/nope"); w.Code != 404 {
		t.Errorf("unknown page: %d", w.Code)
	}
}

func TestShareRouteSignedOut(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	s := &server{}
	if err := savePIN("123456"); err != nil {
		t.Fatal(err)
	}
	static, _ := fs.Sub(webFS, "assets/web")
	h := s.auth(appPage(static, http.FileServerFS(static)))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/share?text=x", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "tether is locked") || w.Header().Get("X-Tether-App") != "" {
		t.Fatalf("signed out /share: %d, %q", w.Code, w.Header().Get("X-Tether-App"))
	}
	if strings.Contains(w.Body.String(), "share-dialog") {
		t.Error("the app came back to a signed-out visitor")
	}
	p := s.pin.current()
	r := httptest.NewRequest("GET", "/share?text=x", nil)
	r.AddCookie(&http.Cookie{Name: authCookie, Value: cookieValue(p.Key, time.Now())})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "share-dialog") {
		t.Errorf("signed in /share: %d", w.Code)
	}
}

func TestManifestHasShortcutsAndShareTarget(t *testing.T) {
	static, _ := fs.Sub(webFS, "assets/web")
	for _, url := range []string{"/manifest.webmanifest", "/manifest.webmanifest?c=7a4be8"} {
		w := httptest.NewRecorder()
		handleAppIcon(http.FileServerFS(static))(w, httptest.NewRequest("GET", url, nil))
		var m struct {
			Shortcuts []struct {
				Name, URL string
				Icons     []struct{ Src string }
			}
			ShareTarget struct {
				Action, Method string
				Params         map[string]string
			} `json:"share_target"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
			t.Fatal(url, err)
		}
		if len(m.Shortcuts) != 2 || m.Shortcuts[0].Name != "New session" || m.Shortcuts[0].URL != "/#/new" || m.Shortcuts[1].Name != "Needs you" || m.Shortcuts[1].URL != "/#/needs" {
			t.Errorf("%s shortcuts: %+v", url, m.Shortcuts)
		}
		for _, sc := range m.Shortcuts {
			if len(sc.Icons) != 1 || !strings.HasPrefix(sc.Icons[0].Src, "/icons/icon-192.png") {
				t.Errorf("%s shortcut icon: %+v", url, sc)
			}
		}
		st := m.ShareTarget
		if st.Action != "/share" || st.Method != "GET" || st.Params["title"] != "title" || st.Params["text"] != "text" || st.Params["url"] != "url" {
			t.Errorf("%s share_target: %+v", url, st)
		}
	}
}

func TestShareGate(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	s := &server{}
	if err := savePIN("123456"); err != nil {
		t.Fatal(err)
	}
	static, _ := fs.Sub(webFS, "assets/web")
	app := appPage(static, http.FileServerFS(static))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", app)
	mux.HandleFunc("GET /share", app)
	h := s.handler(mux) // the chain serve uses: the gate has to come before the sign-in
	p := s.pin.current()
	signedIn := &http.Cookie{Name: authCookie, Value: cookieValue(p.Key, time.Now())}
	for _, c := range []struct {
		site   string // "-" is no header at all
		passes bool
	}{{"none", true}, {"same-origin", true}, {"cross-site", false}, {"same-site", false}, {"-", false}, {"", false}} {
		for _, in := range []bool{false, true} {
			r := httptest.NewRequest("GET", "/share?text=x", nil)
			r.Host = "localhost"
			if c.site != "-" {
				r.Header.Set("Sec-Fetch-Site", c.site)
			}
			if in {
				r.AddCookie(signedIn)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if c.passes && w.Code != 200 || !c.passes && (w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/") {
				t.Errorf("Sec-Fetch-Site %q, signed in %v: %d %q", c.site, in, w.Code, w.Header().Get("Location"))
			}
			if !c.passes && strings.Contains(w.Body.String(), "tether is locked") {
				t.Errorf("Sec-Fetch-Site %q: the sign-in page came back", c.site)
			}
		}
	}
	r := httptest.NewRequest("GET", "/", nil) // other pages are not gated
	r.Host = "localhost"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Errorf("/: %d", w.Code)
	}
}
