// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/agents.go

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// What Claude Code keeps beside a transcript: each subagent's own transcript, and the to-do list.

// agentInfo is a subagent of a session.
type agentInfo struct {
	Tool  string    `json:"tool"` // the tool call that started it
	About string    `json:"about"`
	Type  string    `json:"type"`
	Done  bool      `json:"done"`
	Since time.Time `json:"since"`
	path  string
}

// sessionAgents lists the subagents of a transcript, the newest first.
func sessionAgents(transcript string) []agentInfo {
	metas, _ := filepath.Glob(filepath.Join(globEscape(strings.TrimSuffix(transcript, ".jsonl")), "subagents", "agent-*.meta.json"))
	var list []agentInfo
	for _, meta := range metas {
		data, err := os.ReadFile(meta)
		var m struct {
			Type     string `json:"agentType"`
			About    string `json:"description"`
			Tool     string `json:"toolUseId"`
			Finished bool   `json:"finished"`
		}
		if err != nil || json.Unmarshal(data, &m) != nil || m.Tool == "" {
			continue
		}
		a := agentInfo{Tool: m.Tool, About: m.About, Type: m.Type, Done: m.Finished, path: strings.TrimSuffix(meta, ".meta.json") + ".jsonl"}
		f, err := os.Open(a.path)
		if err != nil {
			continue
		}
		first, _ := bufio.NewReader(f).ReadBytes('\n')
		f.Close()
		var l struct {
			Timestamp time.Time `json:"timestamp"`
		}
		json.Unmarshal(first, &l)
		a.Since = l.Timestamp
		list = append(list, a)
	}
	slices.SortFunc(list, func(a, b agentInfo) int { return b.Since.Compare(a.Since) })
	return list
}

// runningAgents lists the ones still at it. One from before the session was started ended with its Claude Code.
func runningAgents(transcript string, created time.Time) []agentInfo {
	return slices.DeleteFunc(sessionAgents(transcript), func(a agentInfo) bool { return a.Done || a.Since.Before(created) })
}

var globRe = regexp.MustCompile(`[*?\[\\]`)

func globEscape(s string) string { return globRe.ReplaceAllString(s, `\$0`) }

// readAgent returns what a subagent did from offset on, at most chatPageBytes of it, and where to go on.
func readAgent(path string, offset int64) ([]ChatEvent, int64, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, false, err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, 0, false, err
	}
	events := []ChatEvent{}
	from := offset
	for r := bufio.NewReaderSize(f, 64<<10); ; {
		if offset-from > chatPageBytes {
			return events, offset, true, nil
		}
		line, err := r.ReadBytes('\n')
		if err != nil {
			return events, offset, false, nil // the end, or a line still being written
		}
		offset += int64(len(line))
		// all of it is a side chain here; inside a string the quotes would be escaped, so this is the key
		line = bytes.Replace(line, []byte(`"isSidechain":true`), []byte(`"isSidechain":false`), 1)
		for _, e := range lineEvents(line, 0) {
			if e.Img != "" { // /api/image only looks in the session's own transcript
				e.Img = ""
				e.Text = strings.TrimSpace(e.Text + "\n[picture]")
			}
			e.File = ""
			if e.K == "user" {
				e.ID = "" // not a message you can go back to
			}
			events = append(events, e)
		}
	}
}

func (s *server) handleAgent(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	l, ok := s.liveSessionNamed(q.Get("name"))
	path, started := sessionTranscript(l.Name)
	if !ok || !started {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	agents := sessionAgents(path)
	i := slices.IndexFunc(agents, func(a agentInfo) bool { return a.Tool == q.Get("tool") })
	if i < 0 {
		httpError(w, errors.New("claude code kept nothing about this agent"), http.StatusNotFound)
		return
	}
	offset, _ := strconv.ParseInt(q.Get("offset"), 10, 64)
	events, next, more, err := readAgent(agents[i].path, max(0, offset))
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"agent": agents[i], "events": events, "offset": next, "more": more})
}

var agentNoticeRe = regexp.MustCompile(`(?s)^\s*<task-notification>.*?<tool-use-id>([\w-]+)</tool-use-id>.*?<status>(\w+)</status>`)

// agentNotice is the event of Claude Code's notice that something in the background ended, or nil.
func agentNotice(text, ts string) []ChatEvent {
	if m := agentNoticeRe.FindStringSubmatch(text); m != nil {
		return []ChatEvent{{K: "ended", ID: m[1], Text: m[2], TS: ts}}
	}
	return nil
}

// todoTools has Claude Code offer its to-do tools, which it leaves out for newer models. Set to 0 where
// tether runs, or in Claude Code's own settings, it stays that way.
const todoTools = "CLAUDE_CODE_ENABLE_TODO_TOOLS"

// todo is an entry of Claude's to-do list.
type todo struct {
	ID     string `json:"id"`
	Text   string `json:"subject"`
	Active string `json:"activeForm,omitempty"` // what it's called while Claude is on it
	Status string `json:"status"`               // pending, in_progress, completed
}

// sessionTodos reads the to-do list of a transcript's session.
func sessionTodos(transcript string) []todo {
	config := filepath.Dir(filepath.Dir(filepath.Dir(transcript))) // <config>/projects/<folder>/<session>.jsonl
	files, _ := filepath.Glob(filepath.Join(globEscape(config), "tasks", globEscape(strings.TrimSuffix(filepath.Base(transcript), ".jsonl")), "*.json"))
	var list []todo
	for _, file := range files {
		data, err := os.ReadFile(file)
		var t todo
		if err != nil || json.Unmarshal(data, &t) != nil || t.Text == "" {
			continue
		}
		switch t.Status {
		case "pending", "in_progress", "completed":
			list = append(list, t)
		}
	}
	slices.SortFunc(list, func(a, b todo) int {
		x, _ := strconv.Atoi(a.ID)
		y, _ := strconv.Atoi(b.ID)
		return x - y
	})
	return list
}
