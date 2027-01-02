// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/transcripts.go

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	headBytes = 1 << 20   // cwd and first prompt are read from the start of the file
	tailBytes = 512 << 10 // titles are last-wins, so they are read from the end
)

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Transcript is the summary of one Claude Code session transcript.
type Transcript struct {
	ID       string    `json:"id"`
	Cwd      string    `json:"cwd"`
	Title    string    `json:"title"`
	Prompt   string    `json:"prompt"`
	Modified time.Time `json:"modified"`       // the last message, or the file's mtime if none has a timestamp
	Icon     string    `json:"icon,omitempty"` // version of the repo's icon, set for the session list
	Codex    bool      `json:"codex,omitempty"`
	Qwen     bool      `json:"qwen,omitempty"` // Qwen Code's, not Claude Code's
	path     string
	size     int64
	mtime    time.Time // cache key: Claude Code rewrites transcripts without adding messages
}

type transcriptCache struct {
	mu    sync.Mutex
	items map[string]Transcript
}

var transcripts = &transcriptCache{items: map[string]Transcript{}}

func projectsDir() string {
	if d := os.Getenv("TETHER_PROJECTS_DIR"); d != "" {
		return d
	}
	return filepath.Join(filepath.Dir(claudeSettingsPath()), "projects") // CLAUDE_CONFIG_DIR moves it
}

// get returns the parsed transcript, reparsing only when the file changed.
func (c *transcriptCache) get(path string, info os.FileInfo) Transcript {
	c.mu.Lock()
	t, ok := c.items[path]
	c.mu.Unlock()
	if ok && t.size == info.Size() && t.mtime.Equal(info.ModTime()) {
		return t
	}
	t = parseTranscript(path)
	t.path, t.size, t.mtime = path, info.Size(), info.ModTime()
	if t.Modified.IsZero() {
		t.Modified = info.ModTime()
	}
	c.mu.Lock()
	c.items[path] = t
	c.mu.Unlock()
	return t
}

// byPath returns the transcript at path, if it is a transcript under the projects dir.
func (c *transcriptCache) byPath(path string) (Transcript, bool) {
	if path == "" || filepath.Dir(filepath.Dir(path)) != projectsDir() && !isQwenTranscript(path) && !isCodexTranscript(path) || !strings.HasSuffix(path, ".jsonl") {
		return Transcript{}, false
	}
	info, err := os.Stat(path)
	if err != nil {
		return Transcript{}, false
	}
	return c.get(path, info), true
}

// recent lists transcripts modified within window that hold at least one prompt, newest first.
func (c *transcriptCache) recent(window time.Duration) []Transcript {
	paths := transcriptPaths("*.jsonl")
	seen := map[string]bool{}
	var list []Transcript
	for _, p := range paths {
		seen[p] = true
		info, err := os.Stat(p)
		if err != nil || time.Since(info.ModTime()) > window {
			continue
		}
		if t := c.get(p, info); t.ID != "" && t.Prompt != "" {
			list = append(list, t)
		}
	}
	c.mu.Lock()
	for p := range c.items {
		if !seen[p] {
			delete(c.items, p)
		}
	}
	c.mu.Unlock()
	sort.Slice(list, func(i, j int) bool { return list[i].Modified.After(list[j].Modified) })
	return list
}

// find returns the transcript for a session id, searching every project dir.
func (c *transcriptCache) find(id string) (Transcript, bool) {
	if !uuidRe.MatchString(id) {
		return Transcript{}, false
	}
	for _, p := range transcriptPaths(id + ".jsonl") {
		if t, ok := c.byPath(p); ok && t.ID != "" {
			return t, true
		}
	}
	return Transcript{}, false
}

// dirs lists the distinct working directories of all transcripts that still exist, most recent first.
func (c *transcriptCache) dirs() []string {
	projects := map[string][]string{} // folder: its transcripts
	for _, p := range transcriptPaths("*.jsonl") {
		projects[filepath.Dir(p)] = append(projects[filepath.Dir(p)], p)
	}
	type dirAt struct {
		dir string
		at  time.Time
	}
	best := map[string]time.Time{}
	for _, files := range projects {
		// One transcript per project dir is enough to learn its cwd: take the newest.
		var newest string
		var newestInfo os.FileInfo
		for _, f := range files {
			if info, err := os.Stat(f); err == nil && (newestInfo == nil || info.ModTime().After(newestInfo.ModTime())) {
				newest, newestInfo = f, info
			}
		}
		if newestInfo == nil {
			continue
		}
		cwd := readCwd(newest)
		if cwd == "" || newestInfo.ModTime().Before(best[cwd]) {
			continue
		}
		if st, err := os.Stat(cwd); err == nil && st.IsDir() {
			best[cwd] = newestInfo.ModTime()
		}
	}
	list := make([]dirAt, 0, len(best))
	for d, at := range best {
		list = append(list, dirAt{d, at})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].at.After(list[j].at) })
	out := make([]string, len(list))
	for i, d := range list {
		out[i] = d.dir
	}
	return out
}

func readCwd(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	var cwd string
	eachLine(io.LimitReader(f, headBytes), func(line []byte) bool {
		cwd = lineCwd(line)
		return cwd == ""
	})
	return cwd
}

func lineCwd(line []byte) string {
	if !bytes.Contains(line, []byte(`"cwd":"`)) {
		return ""
	}
	var v struct {
		Cwd string `json:"cwd"`
	}
	json.Unmarshal(line, &v)
	return v.Cwd
}

// messageTime is the timestamp of a user or assistant entry, or zero for anything else
// (titles, snapshots, hook summaries).
func messageTime(line []byte) time.Time {
	if !bytes.Contains(line, []byte(`"type":"user"`)) && !bytes.Contains(line, []byte(`"type":"assistant"`)) {
		return time.Time{}
	}
	var v struct {
		Type      string    `json:"type"`
		Timestamp time.Time `json:"timestamp"`
	}
	if json.Unmarshal(line, &v) != nil || (v.Type != "user" && v.Type != "assistant") {
		return time.Time{}
	}
	return v.Timestamp
}

func parseTranscript(path string) Transcript {
	t := Transcript{}
	id := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if !uuidRe.MatchString(id) {
		return t
	}
	t.ID, t.Qwen, t.Codex = id, isQwenTranscript(path), isCodexTranscript(path)
	f, err := os.Open(path)
	if err != nil {
		return Transcript{}
	}
	defer f.Close()

	read := claudeLines(path)
	var aiTitle, customTitle string
	titles := func(line []byte) {
		if at := messageTime(line); at.After(t.Modified) {
			t.Modified = at
		}
		switch {
		case bytes.Contains(line, []byte(`"type":"custom-title"`)):
			var v struct {
				T string `json:"customTitle"`
			}
			if json.Unmarshal(line, &v) == nil && v.T != "" {
				customTitle = v.T
			}
		case bytes.Contains(line, []byte(`"type":"ai-title"`)):
			var v struct {
				T string `json:"aiTitle"`
			}
			if json.Unmarshal(line, &v) == nil && v.T != "" {
				aiTitle = v.T
			}
		}
	}

	eachLine(io.LimitReader(f, headBytes), func(line []byte) bool {
		line = read(line)
		if t.Cwd == "" {
			t.Cwd = lineCwd(line)
		}
		if t.Prompt == "" {
			t.Prompt = linePrompt(line)
		}
		titles(line)
		return true
	})

	// Later titles win; the tail holds the latest ones on files larger than the head.
	if info, err := f.Stat(); err == nil && info.Size() > headBytes {
		start := max(info.Size()-tailBytes, headBytes)
		if _, err := f.Seek(start, io.SeekStart); err == nil {
			r := bufio.NewReader(f)
			r.ReadBytes('\n') // skip the partial first line
			eachLine(r, func(line []byte) bool { titles(read(line)); return true })
		}
	}

	t.Title = customTitle
	if t.Title == "" {
		t.Title = aiTitle
	}
	return t
}

// pasteTagRe matches the tags Claude Code wraps pasted text in.
var pasteTagRe = regexp.MustCompile(`</?pasted_content(?: id="[^"]*")?>`)

// linePrompt returns the text of a real user prompt line, or "".
func linePrompt(line []byte) string {
	if !bytes.Contains(line, []byte(`"type":"user"`)) {
		return ""
	}
	var v struct {
		Type      string `json:"type"`
		Sidechain bool   `json:"isSidechain"`
		Meta      bool   `json:"isMeta"`
		Message   struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &v) != nil || v.Type != "user" || v.Sidechain || v.Meta || v.Message.Role != "user" {
		return ""
	}
	var text string
	if json.Unmarshal(v.Message.Content, &text) != nil {
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		json.Unmarshal(v.Message.Content, &parts)
		for _, p := range parts {
			if p.Type == "text" && !isNoise(p.Text) {
				text = p.Text
				break
			}
		}
	}
	text = strings.TrimSpace(text)
	if isNoise(text) {
		return ""
	}
	text = strings.Join(strings.Fields(pasteTagRe.ReplaceAllString(text, " ")), " ")
	if r := []rune(text); len(r) > 160 {
		text = string(r[:160]) + "…"
	}
	return text
}

// isNoise reports text that Claude Code injects as a user turn rather than something typed.
func isNoise(s string) bool {
	s = strings.TrimSpace(s)
	return s == "" || (strings.HasPrefix(s, "<") && !strings.HasPrefix(s, "<pasted_content")) || strings.HasPrefix(s, "Caveat:") || strings.HasPrefix(s, "[Request interrupted")
}

// eachLine calls fn for every line until fn returns false.
func eachLine(r io.Reader, fn func([]byte) bool) {
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 && !fn(line) {
			return
		}
		if err != nil {
			return
		}
	}
}

// scans follow each live transcript, reading only what was appended since the last look, for the
// times of Claude's recent replies.
var scans = struct {
	sync.Mutex
	m map[string]*transcriptScan
}{m: map[string]*transcriptScan{}}

type transcriptScan struct {
	offset  int64
	replies []int64 // unix ms of each text reply from Claude, the last maxReplies
	stopped int64   // unix ms of the last time you stopped Claude mid-turn
	resumed bool    // something came after that
}

// maxReplies is one more than the unread count shown, so the page can tell "99" from "99+".
const maxReplies = 100

// followTranscript returns the times of Claude's last replies in a transcript.
func followTranscript(path string) []int64 {
	scans.Lock()
	defer scans.Unlock()
	a := scans.m[path]
	if a == nil {
		a = &transcriptScan{}
		scans.m[path] = a
	}
	if f, err := os.Open(path); err == nil {
		if info, err := f.Stat(); err == nil && info.Size() < a.offset {
			*a = transcriptScan{} // rewritten from scratch
		}
		if _, err := f.Seek(a.offset, io.SeekStart); err == nil {
			read := claudeLines(path)
			eachLine(f, func(line []byte) bool {
				if line[len(line)-1] != '\n' {
					return false // still being written: read it whole next time
				}
				a.offset += int64(len(line))
				scanLine(a, read(line))
				return true
			})
		}
		f.Close()
	}
	return slices.Clone(a.replies)
}

// lastInterrupt returns when Claude was last stopped mid-turn (unix ms), and whether nothing came
// after that in the transcript.
func lastInterrupt(path string) (at int64, last bool) {
	followTranscript(path)
	scans.Lock()
	defer scans.Unlock()
	a := scans.m[path]
	return a.stopped, a.stopped > 0 && !a.resumed
}

// scanLine records the reply times in one transcript line: each non-empty text block from Claude
// is one bubble in the chat view. It also notes when Claude was stopped.
func scanLine(a *transcriptScan, line []byte) {
	if bytes.Contains(line, []byte("[Request interrupted")) {
		for _, e := range lineEvents(line, 0) {
			if t, err := time.Parse(time.RFC3339, e.TS); e.K == "interrupt" && err == nil {
				a.stopped, a.resumed = t.UnixMilli(), false
				return
			}
		}
	}
	if bytes.Contains(line, []byte(`"type":"user"`)) || bytes.Contains(line, []byte(`"type":"assistant"`)) {
		a.resumed = true
	}
	if !bytes.Contains(line, []byte(`"type":"assistant"`)) || !bytes.Contains(line, []byte(`"type":"text"`)) {
		return
	}
	var v struct {
		Type      string    `json:"type"`
		Timestamp time.Time `json:"timestamp"`
		Message   struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &v) != nil || v.Type != "assistant" {
		return
	}
	for _, c := range v.Message.Content {
		if c.Type == "text" && strings.TrimSpace(c.Text) != "" {
			a.replies = append(a.replies, v.Timestamp.UnixMilli())
		}
	}
	if len(a.replies) > maxReplies {
		a.replies = a.replies[len(a.replies)-maxReplies:]
	}
}
