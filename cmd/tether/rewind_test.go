// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/rewind_test.go

package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func said(id, parent, text string) string {
	return `{"type":"user","uuid":"` + id + `","parentUuid":"` + parent + `","timestamp":"2026-01-02T03:04:05Z","message":{"role":"user","content":"` + text + `"}}`
}

func replied(id, parent string) string {
	return `{"type":"assistant","uuid":"` + id + `","parentUuid":"` + parent + `","message":{"role":"assistant","content":[{"type":"text","text":"ok"}]}}`
}

func writeLines(t *testing.T, path string, lines ...string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A message that carries on from before other messages undid them.
func TestReadChatRewind(t *testing.T) {
	lines := []string{said("u1", "", "one"), replied("a1", "u1"), said("u2", "a1", "two"), replied("a2", "u2"), said("u3", "a2", "three"), replied("a3", "u3"), said("u4", "a1", "four"), replied("a4", "u4"), said("u5", "a4", "five")}
	path := writeLines(t, filepath.Join(t.TempDir(), "s.jsonl"), lines...)
	rewinds := func(offset int64) (ids []string) {
		events, _, err := readChat(path, offset)
		if err != nil {
			t.Fatal(err)
		}
		for i, e := range events {
			if e.K == "rewind" {
				ids = append(ids, e.ID+" before "+events[i+1].ID)
			}
		}
		return ids
	}
	if got := rewinds(0); !reflect.DeepEqual(got, []string{"u2 before u4"}) {
		t.Errorf("from the start: %v", got)
	}
	if got := rewinds(int64(len(strings.Join(lines[:6], "\n")) + 1)); !reflect.DeepEqual(got, []string{"u2 before u4"}) { // only the new lines, as a poll reads them
		t.Errorf("a later poll: %v", got)
	}
	ids := func(undone string) (ids []string) {
		for _, p := range activePrompts(path, undone) {
			ids = append(ids, p.id)
		}
		return ids
	}
	if got := ids(""); !reflect.DeepEqual(got, []string{"u1", "u4", "u5"}) {
		t.Errorf("active: %v", got)
	}
	if got := ids("u5"); !reflect.DeepEqual(got, []string{"u1", "u4"}) {
		t.Errorf("active after a rewind that isn't written yet: %v", got)
	}
}

func TestRewindScreens(t *testing.T) {
	list := strings.Split(`❯ an older message in the chat
 Rewind
 Restore the code and/or conversation to
 the point before…
   first
   No code changes
 ❯ make a fi…
   a.txt +1
   (current)
 ↑/↓ to navigate · enter to continue ·
 esc to cancel`, "\n")
	if got := rewindRow(list); got != "make a fi…" {
		t.Errorf("row: %q", got)
	}
	ask := strings.Split(` Rewind
 Restore to the point before you sent this message:
 │ make a file that has a long na
 │ me in it
 │ (28s ago)

 The conversation goes back to before this message.
 The code will be restored +0 -1
 in a.txt.

 ❯ 1. Restore code and conversation
   2. Restore conversation
   3. Restore code
   4. Summarize from here
 ↓ 5. Never mind

 ⚠ Restored files go back whole.
 enter to confirm · esc to go back`, "\n")
	o, ok := parseRewind(ask)
	if !ok || !reflect.DeepEqual(o.Modes, []string{"both", "chat", "code"}) || o.keys["code"] != "3" {
		t.Fatalf("offer: %+v %v", o, ok)
	}
	if o.Files != "The code will be restored +0 -1 in a.txt." || o.Warn != "Restored files go back whole." {
		t.Errorf("files %q, warn %q", o.Files, o.Warn)
	}
	if !sameMessage(o.quote, "make a file that has a long name in it\nand more") || sameMessage(o.quote, "make a file") || sameMessage("", "x") {
		t.Errorf("quote %q", o.quote)
	}
	if _, ok := parseRewind(list); ok {
		t.Error("the list was taken for the question")
	}
}

func TestScreenMode(t *testing.T) {
	rule := strings.Repeat("─", 20)
	for footer, want := range map[string]string{
		"  ⏸ manual mode on · ? for shortcuts":                     "manual",
		"  ⏵⏵ accept edits on (shift+tab to cycle)":                "accept",
		"  ⏸ plan mode on (shift+tab to cycle)":                    "plan",
		"  ⏵⏵ bypass permissions on (shift+tab to cycle)":          "bypass",
		"  my status line\n  ⏵⏵ auto mode on (shift+tab to cycle)": "auto",
		"  talking about plan mode on":                             "",
	} {
		if got := screenMode(strings.Split("⏸ plan mode on\n"+rule+"\n❯ \n"+rule+"\n"+footer, "\n")); got != want {
			t.Errorf("%q: %q, want %q", footer, got, want)
		}
	}
}

func TestAgentsAndTodos(t *testing.T) {
	config := t.TempDir()
	transcript := filepath.Join(config, "projects", "-x", "abc.jsonl")
	dir := filepath.Join(config, "projects", "-x", "abc", "subagents")
	side := func(s string) string { return `{"isSidechain":true,` + s[1:] }
	writeLines(t, filepath.Join(dir, "agent-1.meta.json"), `{"agentType":"Explore","description":"Look around","toolUseId":"toolu_1"}`)
	path := writeLines(t, filepath.Join(dir, "agent-1.jsonl"), side(said("s1", "", "look")), side(replied("s2", "s1")))
	writeLines(t, filepath.Join(dir, "agent-2.meta.json"), `{"agentType":"Plan","description":"Think","toolUseId":"toolu_2","finished":true}`)
	writeLines(t, filepath.Join(dir, "agent-2.jsonl"), side(strings.Replace(said("s1", "", "think"), "2026-01-02", "2026-01-03", 1)))
	agents := sessionAgents(transcript)
	if len(agents) != 2 || agents[0].Tool != "toolu_2" || !agents[0].Done || agents[1].About != "Look around" || agents[1].Done {
		t.Fatalf("agents: %+v", agents)
	}
	events, next, more, err := readAgent(path, 0)
	if err != nil || more || len(events) != 2 || events[0].K != "user" || events[0].ID != "" || events[1].Text != "ok" {
		t.Fatalf("events: %+v %v %v", events, more, err)
	}
	if events, _, _, _ := readAgent(path, next); len(events) != 0 {
		t.Errorf("read again: %+v", events)
	}
	notice := agentNotice("<task-notification>\n<tool-use-id>toolu_1</tool-use-id>\n<status>completed</status>\n</task-notification>", "")
	if len(notice) != 1 || notice[0].ID != "toolu_1" || notice[0].Text != "completed" || agentNotice("say <status>x</status>", "") != nil {
		t.Errorf("notice: %+v", notice)
	}

	tasks := filepath.Join(config, "tasks", "abc")
	writeLines(t, filepath.Join(tasks, "10.json"), `{"id":"10","subject":"last","status":"pending"}`)
	writeLines(t, filepath.Join(tasks, "2.json"), `{"id":"2","subject":"first","activeForm":"Doing it","status":"in_progress"}`)
	writeLines(t, filepath.Join(tasks, "3.json"), `{"id":"3","subject":"gone","status":"deleted"}`)
	if got := sessionTodos(transcript); !reflect.DeepEqual(got, []todo{{"2", "first", "Doing it", "in_progress"}, {"10", "last", "", "pending"}}) {
		t.Errorf("todos: %+v", got)
	}
}
