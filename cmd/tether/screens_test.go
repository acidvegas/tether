// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/screens_test.go

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunningShells(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "b1.output")
	os.WriteFile(out, []byte("\x1b[32mstart\x1b[0m\n10%\r50%\r100%\ndone é\n"), 0o600)
	start := func(id, tool string) string {
		return `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"` + tool + `","name":"Bash","input":{"command":"run ` + id + `","description":"About ` + id + `"}}]}}` + "\n" +
			`{"type":"user","timestamp":"2026-12-16T20:00:00Z","toolUseResult":{"backgroundTaskId":"` + id + `","backgroundOutputPath":"` + dir + `/` + id + `.output"},"message":{"content":[{"type":"tool_result","tool_use_id":"` + tool + `","content":"x"}]}}`
	}
	end := func(kind, id string) string {
		return `{"type":"` + kind + `","content":"<task-notification>\n<task-id>` + id + `</task-id>\n<status>killed</status>\n</task-notification>"}`
	}
	p := filepath.Join(dir, "t.jsonl")
	os.WriteFile(p, []byte(strings.Join([]string{start("b1", "t1"), start("b2", "t2"), start("b3", "t3"), end("queue-operation", "b2"), end("user", "b1"),
		`{"type":"queue-operation","content":"<task-notification>\n<task-id>b3</task-id>\n<event>a line</event>\n</task-notification>"}`}, "\n")+"\n"), 0o600)
	got := runningShells(p)
	if len(got) != 2 || got[0].ID != "b3" || got[1].ID != "b1" { // a message that only quotes a notice ends nothing
		t.Fatalf("running = %+v", got)
	}
	if got[1].Command != "run b1" || got[1].About != "About b1" || got[1].Tail != "start\n100%\ndone é" || got[0].Tail != "" {
		t.Errorf("b1 = %+v", got[1])
	}
	os.Remove(out)
	os.Symlink("/etc/passwd", out)
	if tail := runningShells(p)[1].Tail; tail != "" {
		t.Errorf("followed a link: %q", tail)
	}
}

func TestTaskRow(t *testing.T) {
	tasks := []shellTask{{ID: "e", Command: "sleep 303"}, {ID: "d", Command: "npm run dev -- --port 3000 --host 127.0.0.1 --verbose"}, {ID: "c", Command: "sleep 303"}, {ID: "b", Command: "make\nsecond line"}, {ID: "a", Command: "sleep 3"}}
	screen := strings.Split(`  Background
  5 shells

  ❯ ● sleep 303   running
    ● npm run dev -- --port 3000…   running
    ● sleep 303   running
    ● make   running
    ● sleep 3   running

  ↑/↓ to navigate · x to stop · enter to view · esc to close`, "\n")
	for id, want := range map[string]int{"e": 0, "d": 1, "c": 2, "b": 3, "a": 4} {
		if down, ok := taskRow(screen, tasks, id); !ok || down != want {
			t.Errorf("%s: %d, %v, want %d", id, down, ok, want)
		}
	}
	if _, ok := taskRow(screen, append(tasks, shellTask{ID: "x", Command: "rm -rf x"}), "x"); ok {
		t.Error("found a command that isn't there")
	}
}

func TestParseModels(t *testing.T) {
	got := parseModels(strings.Split(`  Select model
  Your pick is the default for new sessions. For other models, use --model.

    1. Default (recommended)  Use the default model (currently Opus 5.5) ·
                              $4/$20 per Mtok
  ❯ 2. Opus                   Opus 5.5 · For complex work
    3. Haiku 4.5 ✔            Newer version available · select Haiku for Haiku
                              5.5

  ◐ Medium effort (default) ←/→ to adjust

  ↑/↓ to navigate · s to use this session only · enter to save · esc to cancel`, "\n"))
	if len(got) != 3 || got[1].Label != "Opus" || !got[1].marked || got[0].marked || got[2].Label != "Haiku 4.5" || !got[2].Current || got[2].About != "Newer version available · select Haiku for Haiku 5.5" {
		t.Errorf("models = %+v", got)
	}
}

func TestBoxDraft(t *testing.T) {
	for screen, want := range map[string]bool{
		"❯ old message\n──\n\x1b[39m❯ \x1b[7m \x1b[0m\n──":                     false,
		"\x1b[39m❯ a draft\x1b[7m \x1b[0m\n──":                                 true,
		"\x1b[39m❯ \x1b[7mO\x1b[0;2mnce fixed, resend your message\x1b[0m\n──": false,
		"nothing here": false,
	} {
		if got := boxDraft(screen); got != want {
			t.Errorf("boxDraft(%q) = %v", screen, got)
		}
	}
}

func TestErrorFix(t *testing.T) {
	for _, c := range []struct {
		kind, text string
		blocked    bool
		want       string
	}{
		{"invalid_request", "API Error: Opus 5's safeguards flagged this", true, "edit"},
		{"server_error", "API Error: 529 Overloaded.", false, "retry"},
		{"server_error", "API Error: Server error mid-response.", false, "continue"},
		{"invalid_request", "Prompt is too long", false, "compact"},
		{"rate_limit", "You've hit your session limit", false, "model"},
		{"rate_limit", "API Error: Request rejected (429)", false, "retry"},
		{"authentication_failed", "Login expired", false, ""},
	} {
		if got := errorFix([]byte(`"`+c.kind+`"`), c.text, c.blocked); got != c.want {
			t.Errorf("%s %q: %q, want %q", c.kind, c.text, got, c.want)
		}
	}
}

// A busy computer draws a closed screen late: a second Esc by then would stop Claude.
func TestScreenClosesWithOneEsc(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	fake := `#!/bin/sh
cd '` + dir + `'
case "$*" in
	*capture-pane*) if [ -e open ]; then echo 'x to stop · esc to close'; else echo '❯ '; fi ;;
	*send-keys*Enter) touch open ;;
	*send-keys*Escape) echo esc >> escs; (sleep 0.9; rm -f open) >/dev/null 2>&1 & ;;
esac
`
	os.WriteFile(filepath.Join(dir, "tmux"), []byte(fake), 0o700)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	if err := new(server).withScreen("claude-x-1", "/tasks", "x to stop", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if escs, _ := os.ReadFile(filepath.Join(dir, "escs")); string(escs) != "esc\n" {
		t.Fatalf("pressed %q", escs)
	}
}
