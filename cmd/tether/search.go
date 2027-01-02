// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/search.go

package main

import (
	"bufio"
	"bytes"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	searchWindow  = 30 * 24 * time.Hour // transcripts modified this recently are searched
	searchResults = 50
	snippetChars  = 80 // shown each side of a match
)

// searchMsg is one message you or Claude wrote, kept in memory for search. Tool calls and their
// output are left out: they are most of a transcript's bytes and rarely what you look for.
type searchMsg struct {
	ts    string
	role  string // user or claude
	text  string
	lower string
}

// searchIndex keeps each transcript's messages and how far it has been read, so a search only
// reads what was appended since the last one. The first search reads everything (a few seconds).
var searchIndex = struct {
	sync.Mutex
	m map[string]*searchFile
}{m: map[string]*searchFile{}}

type searchFile struct {
	sync.Mutex
	offset int64
	msgs   []searchMsg
}

// SearchHit is one message that matched, with the session it belongs to.
type SearchHit struct {
	ID      string `json:"id"`
	Cwd     string `json:"cwd"`
	Title   string `json:"title"`
	TS      string `json:"ts"`
	Role    string `json:"role"`
	Snippet string `json:"snippet"`
	Icon    string `json:"icon,omitempty"` // version of the repo's icon, for /api/icon
	Codex   bool   `json:"codex,omitempty"`
	Qwen    bool   `json:"qwen,omitempty"` // Qwen Code's, not Claude Code's
}

// update reads the lines appended to path since the last call.
func (sf *searchFile) update(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.Size() < sf.offset { // rewritten: start over
		sf.offset, sf.msgs = 0, nil
	}
	f.Seek(sf.offset, 0)
	r := bufio.NewReaderSize(f, 1<<20)
	read := claudeLines(path)
	for {
		line, err := r.ReadSlice('\n')
		n := len(line)
		for err == bufio.ErrBufferFull { // a huge line: a tool result or a pasted file, never a hit
			line = nil
			var more []byte
			more, err = r.ReadSlice('\n')
			n += len(more)
		}
		if err != nil { // a partial last line is read again next time
			return
		}
		sf.offset += int64(n)
		if line == nil || bytes.Contains(line, []byte(`"tool_result"`)) || bytes.Contains(line, []byte(`"tool_use"`)) ||
			!(bytes.Contains(line, []byte(`"type":"user"`)) || bytes.Contains(line, []byte(`"type":"assistant"`))) {
			continue
		}
		for _, e := range lineEvents(read(line), 0) {
			if (e.K == "user" || e.K == "text") && strings.TrimSpace(e.Text) != "" {
				role := "user"
				if e.K == "text" {
					role = "claude"
				}
				sf.msgs = append(sf.msgs, searchMsg{ts: e.TS, role: role, text: e.Text, lower: strings.ToLower(e.Text)})
			}
		}
	}
}

// searchTranscripts finds q (case-insensitive) in the messages of recent transcripts, newest first.
func searchTranscripts(q string) []SearchHit {
	q = strings.ToLower(strings.TrimSpace(q))
	if len([]rune(q)) < 2 {
		return []SearchHit{}
	}
	paths := transcriptPaths("*.jsonl")
	var files []string
	keep := map[string]bool{}
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && time.Since(info.ModTime()) < searchWindow {
			files = append(files, p)
			keep[p] = true
		}
	}
	searchIndex.Lock()
	for p := range searchIndex.m { // forget transcripts that aged out or were deleted
		if !keep[p] {
			delete(searchIndex.m, p)
		}
	}
	entries := make([]*searchFile, len(files))
	for i, p := range files {
		if searchIndex.m[p] == nil {
			searchIndex.m[p] = &searchFile{}
		}
		entries[i] = searchIndex.m[p]
	}
	searchIndex.Unlock()

	var mu sync.Mutex
	var hits []SearchHit
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range runtime.NumCPU() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				sf := entries[i]
				sf.Lock()
				sf.update(files[i])
				var found []SearchHit
				for _, m := range sf.msgs {
					if at := strings.Index(m.lower, q); at >= 0 {
						found = append(found, SearchHit{TS: m.ts, Role: m.role, Snippet: snippet(m.text, m.lower, at, len(q))})
					}
				}
				sf.Unlock()
				if len(found) == 0 {
					continue
				}
				t, _ := transcripts.byPath(files[i])
				_, icon, _ := repoIcon(t.Cwd)
				for j := range found {
					found[j].ID, found[j].Cwd, found[j].Title, found[j].Icon, found[j].Qwen, found[j].Codex = t.ID, t.Cwd, t.Title, icon, t.Qwen, t.Codex
					if found[j].Title == "" {
						found[j].Title = t.Prompt
					}
				}
				mu.Lock()
				hits = append(hits, found...)
				mu.Unlock()
			}
		}()
	}
	for i := range files {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	sort.Slice(hits, func(i, j int) bool { return hits[i].TS > hits[j].TS })
	if len(hits) > searchResults {
		hits = hits[:searchResults]
	}
	if hits == nil {
		hits = []SearchHit{}
	}
	return hits
}

// snippet is the text around a match, on one line, with "…" where it was cut.
func snippet(text, lower string, at, n int) string {
	if len(lower) != len(text) { // lowercasing changed byte lengths: cut the lowered copy instead
		text = lower
	}
	start, end := max(0, at-snippetChars), min(len(text), at+n+snippetChars)
	for start > 0 && !utf8Start(text[start]) {
		start--
	}
	for end < len(text) && !utf8Start(text[end]) {
		end++
	}
	s := strings.Join(strings.Fields(text[start:end]), " ")
	if start > 0 {
		s = "…" + s
	}
	if end < len(text) {
		s += "…"
	}
	return s
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

func (s *server) handleSearch(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"hits": searchTranscripts(r.URL.Query().Get("q"))})
}
