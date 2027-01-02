// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/chat.go

package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	chatInitialBytes = 2 << 20   // how far back tether itself looks for what's going on
	chatPageBytes    = 512 << 10 // what a page loads at first, and each time it scrolls back
	chatMaxBytes     = 8 << 20   // most read per request; the client asks for the rest at once
	chatResultMax    = 3000      // characters of a tool result shown in the chat
	chatInputMax     = 1500      // characters of a tool call's input shown in the chat
	chatCodeMax      = 8000      // characters of a command, written file or edit shown in the chat
	keyGap           = 350 * time.Millisecond
	diffCellsMax     = 1 << 20 // old × new lines an edit diff compares at most (a table of that many ints)
	patchLinesMax    = 400     // lines of a recorded patch sent to the chat
	cacheMissMin     = 40000   // uncached input tokens in one reply that mark it in the chat
)

// ChatEvent is one item of the chat view, built from a session transcript.
type ChatEvent struct {
	K         string       `json:"k"` // user, queued, unqueued, text, thinking, tool, result, ask, compact, summary, cache, flagged, interrupt, ended, rewind
	ID        string       `json:"id,omitempty"`
	Text      string       `json:"text,omitempty"`
	Name      string       `json:"name,omitempty"`
	Summary   string       `json:"summary,omitempty"`
	Img       string       `json:"img,omitempty"`      // "offset:block[:part]" of an image in the transcript, for /api/image
	Code      string       `json:"code,omitempty"`     // a tool call's input: the command for Bash, JSON otherwise
	Lang      string       `json:"lang,omitempty"`     // highlight.js language of Code
	File      string       `json:"file,omitempty"`     // the file a tool call reads or changes, when the file browser can open it
	FileLang  string       `json:"fileLang,omitempty"` // an edit's file language, for the code inside its diff
	TS        string       `json:"ts,omitempty"`
	Error     bool         `json:"error,omitempty"`
	MS        int64        `json:"ms,omitempty"`      // how long a thinking block took, as Claude Code recorded it
	Patch     []Hunk       `json:"patch,omitempty"`   // an Edit or Write result: the change as Claude Code recorded it
	Patches   []fileChange `json:"patches,omitempty"` // files in a Codex edit result
	Questions []Question   `json:"questions,omitempty"`
	Async     bool         `json:"async,omitempty"`
	N         int64        `json:"n,omitempty"` // a cache event: the input tokens the reply sent uncached
}

// Hunk is one part of a file change: where it starts and its lines, each prefixed ' ', '-' or '+'.
type Hunk struct {
	OldStart int      `json:"oldStart"`
	NewStart int      `json:"newStart"`
	Lines    []string `json:"lines"`
}

// Question is one AskUserQuestion question.
type Question struct {
	Question    string           `json:"question"`
	Header      string           `json:"header"`
	MultiSelect bool             `json:"multiSelect"`
	Options     []QuestionOption `json:"options"`
}

type QuestionOption = struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

// readChat parses transcript lines from offset (or the last chatInitialBytes when offset < 0 or
// past the end) and returns the events plus the offset to continue from. Only complete lines
// are consumed, so a line Claude is still writing is picked up on the next call.
func readChat(path string, offset int64) ([]ChatEvent, int64, error) {
	events, _, next, err := readChatFrom(path, offset, -1, chatInitialBytes)
	return events, next, err
}

// readChatFrom is readChat that also returns where the events start, and with before >= 0 reads
// the window of bytes of history just before that offset instead, for scrolling further back.
func readChatFrom(path string, offset, before, window int64) ([]ChatEvent, int64, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, 0, err
	}
	size := info.Size()
	end := size
	start := offset
	if before >= 0 {
		end, start = min(before, size), -1
	}
	if start < 0 || start > size {
		start = max(0, end-window)
	}
	if before >= 0 {
		// back up to the line's start: skipping a partial line longer than the window would
		// land on before again and scrolling back would never move
		if start, err = lineStart(f, start); err != nil {
			return nil, 0, 0, err
		}
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, 0, 0, err
	}
	r := bufio.NewReaderSize(io.LimitReader(f, min(chatMaxBytes, max(0, end-start))), 64<<10)
	pos := start
	if start > 0 && start != offset && before < 0 {
		skipped, _ := r.ReadBytes('\n') // landed mid-line: start at the next one
		pos += int64(len(skipped))
	}
	first := pos
	read := claudeLines(path)
	codex := isCodexTranscript(path)
	var events []ChatEvent
	last := "" // the line the next one normally follows
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			break // EOF or a partial last line: leave it for next time
		}
		size := int64(len(line))
		line = read(line)
		var l chainLine
		if bytes.Contains(line, []byte(`"uuid":"`)) {
			json.Unmarshal(line, &l)
		}
		evs := transcriptEvents(line, pos, codex)
		if l.Parent != last && slices.ContainsFunc(evs, func(e ChatEvent) bool { return e.K == "user" && e.ID != "" }) {
			if id := undoneBy(f, pos, l.Parent); id != "" {
				events = append(events, ChatEvent{K: "rewind", ID: id})
			}
		}
		if l.UUID != "" && !l.Sidechain {
			last = l.UUID
		}
		events = append(events, evs...)
		pos += size
	}
	return events, first, pos, nil
}

// moreChat reports whether a read from offset stopped at chatMaxBytes, at next, with more to read.
func moreChat(path string, offset, next int64) bool {
	info, err := os.Stat(path)
	return err == nil && offset >= 0 && next > offset && info.Size()-offset > chatMaxBytes
}

// lineStart returns the offset of the start of the line holding the byte at at.
func lineStart(f *os.File, at int64) (int64, error) {
	buf := make([]byte, 64<<10)
	for at > 0 {
		n := min(int64(len(buf)), at)
		if _, err := f.ReadAt(buf[:n], at-n); err != nil {
			return 0, err
		}
		if i := bytes.LastIndexByte(buf[:n], '\n'); i >= 0 {
			return at - n + int64(i) + 1, nil
		}
		at -= n
	}
	return 0, nil
}

// blockedText is the short line the chat shows for a message the model's safeguards blocked, in place
// of Claude Code's long one ("API Error: Opus 5's safeguards flagged this message (https://...").
func blockedText(text string) string {
	text = strings.TrimPrefix(text, "API Error: ")
	model, _, ok := strings.Cut(text, "'s safeguards")
	if !ok {
		model, _, ok = strings.Cut(text, " can't help with this")
	}
	if !ok || len(model) > 40 {
		model = "Claude"
	}
	return "⚠️ " + model + "'s safeguards blocked this message. Reword it or switch models."
}

// errorText is the short line the chat shows for an API error that ended the turn, by the kind Claude
// Code gave it. A plan limit keeps Claude Code's own words, which say when it resets.
func errorText(kind json.RawMessage, text string) string {
	var k string
	json.Unmarshal(kind, &k)
	has := func(s string) bool { return strings.Contains(text, s) }
	api := strings.HasPrefix(text, "API Error: ")
	switch {
	case k == "authentication_failed":
		return "🔑 Claude Code is signed out. Sign in again to keep going."
	case k == "billing_error":
		return "💳 Your credit balance is too low. Add funds to keep going."
	case k == "rate_limit" && api:
		return "⏳ Too many requests right now. Try again in a minute."
	case k == "rate_limit":
		return "⏳ " + text
	case has("Prompt is too long"):
		return "📦 This conversation is too long for Claude. Send /compact or /clear."
	case has("content filtering"):
		return "⚠️ A content filter blocked Claude's reply. Reword your message and try again."
	case has("mid-response"):
		return "🔌 Claude's reply was cut off by a server error. Ask it to continue."
	case k == "server_error" && has("529"):
		return "🔥 Claude's servers are overloaded. Try again in a moment."
	case k == "server_error" && serverErrRe.MatchString(text):
		return "🔌 Claude's servers had a problem. Try again in a moment."
	case k == "server_error":
		return "🔌 Couldn't reach Claude. Check this machine's internet connection, then try again."
	}
	return "⚠️ " + strings.TrimPrefix(text, "API Error: ")
}

// errorFix is what helps with such an error, for the buttons under it: "edit" the message, "retry" it as
// it is, "continue" a reply, "compact" the chat, "model" for another one, or "" when nothing here does.
func errorFix(kind json.RawMessage, text string, blocked bool) string {
	var k string
	json.Unmarshal(kind, &k)
	switch {
	case k == "authentication_failed": // it has a sign-in card
		return ""
	case blocked || strings.Contains(text, "content filtering"):
		return "edit"
	case strings.Contains(text, "Prompt is too long"):
		return "compact"
	case strings.Contains(text, "mid-response"):
		return "continue"
	case k == "rate_limit" && !strings.HasPrefix(text, "API Error: "): // a plan limit, which can be one model's
		return "model"
	}
	return "retry"
}

var serverErrRe = regexp.MustCompile(`^API Error: 5\d\d\b`)

var modelRe = regexp.MustCompile(`^claude-([a-z])([a-z]*)-(\d+)(?:-(\d{1,2}))?(?:\D|-\d|$)`)

// modelName is a model id as people say it: "claude-opus-5-5" is "Opus 5.5".
func modelName(id string) string {
	m := modelRe.FindStringSubmatch(id)
	if m == nil {
		return cmp.Or(id, "Claude")
	}
	name := strings.ToUpper(m[1]) + m[2] + " " + m[3]
	if m[4] != "" {
		name += "." + m[4]
	}
	return name
}

// lineEvents turns one transcript line into chat events; at is the line's byte offset, used to
// point image events back at the line.
func lineEvents(line []byte, at int64) []ChatEvent {
	return transcriptEvents(line, at, false)
}

func transcriptEvents(line []byte, at int64, codex bool) []ChatEvent {
	var l struct {
		Type      string          `json:"type"`
		Subtype   string          `json:"subtype"`
		Sidechain bool            `json:"isSidechain"`
		Meta      bool            `json:"isMeta"`
		Summary   bool            `json:"isCompactSummary"`
		APIError  bool            `json:"isApiErrorMessage"`
		Err       json.RawMessage `json:"error"`         // an API error's kind, like "rate_limit"
		Refused   string          `json:"originalModel"` // a model_refusal_fallback: the model that stopped, and the one that took over
		Fallback  string          `json:"fallbackModel"`
		Timestamp string          `json:"timestamp"`
		UUID      string          `json:"uuid"`
		ThinkMS   int64           `json:"thinkingDurationMs"`
		Result    json.RawMessage `json:"toolUseResult"` // an object, or a string for an error
		Message   struct {
			ID      string          `json:"id"`
			Stop    string          `json:"stop_reason"`
			Content json.RawMessage `json:"content"`
			Usage   struct {
				CacheRead  int64 `json:"cache_read_input_tokens"`
				CacheWrite int64 `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		} `json:"message"`
		Compact struct {
			MS int64 `json:"durationMs"`
		} `json:"compactMetadata"`
		Attachment struct {
			Type   string          `json:"type"`
			Prompt json.RawMessage `json:"prompt"` // text, or text and image blocks when an image was queued
			Mode   string          `json:"commandMode"`
			Origin struct {
				Kind string `json:"kind"`
			} `json:"origin"`
			Timestamp string `json:"timestamp"`
		} `json:"attachment"`
	}
	if json.Unmarshal(line, &l) != nil || l.Sidechain || l.Meta {
		return nil
	}
	// A message typed while Claude works is written as "enqueue" right away; the message itself only
	// lands when Claude takes it in, which can be many seconds later. "popAll" pulled the queue back
	// into Claude's input box. During a compaction "enqueue" comes without the text, so the page goes by
	// what it just sent. Content starting with "<" other than a paste is a background task notification.
	if l.Type == "queue-operation" {
		var q struct {
			Op      string `json:"operation"`
			Content string `json:"content"`
		}
		json.Unmarshal(line, &q)
		text := strings.TrimSpace(q.Content)
		switch {
		case q.Op == "enqueue" && (text == "" || !isNoise(text)):
			return []ChatEvent{{K: "queued", Text: text, TS: l.Timestamp}}
		case q.Op == "enqueue":
			return agentNotice(text, l.Timestamp)
		case q.Op == "popAll":
			return []ChatEvent{{K: "unqueued"}}
		}
		return nil
	}
	// A message typed while Claude was working is absorbed into the running turn and saved as a
	// queued_command attachment, not a user message. (Background task notifications use the same
	// attachment with another origin; those stay hidden.)
	if a := l.Attachment; l.Type == "attachment" && a.Type == "queued_command" && a.Origin.Kind == "human" && a.Mode == "prompt" {
		ts := a.Timestamp
		if ts == "" {
			ts = l.Timestamp
		}
		var text string
		if json.Unmarshal(a.Prompt, &text) == nil {
			if text = strings.TrimSpace(text); text != "" {
				return []ChatEvent{{K: "user", Text: text, TS: ts}}
			}
			return nil
		}
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		json.Unmarshal(a.Prompt, &blocks)
		var events []ChatEvent
		for bi, b := range blocks {
			switch {
			case b.Type == "text" && strings.TrimSpace(b.Text) != "":
				events = append(events, ChatEvent{K: "user", Text: strings.TrimSpace(b.Text), TS: ts})
			case b.Type == "image":
				events = appendUser(events, ChatEvent{K: "user", Img: fmt.Sprintf("%d:%d", at, bi), TS: ts})
			}
		}
		return events
	}
	// Compaction writes a boundary with how long it took, then the summary Claude continues from as
	// a user message; the chat shows them as one folded "Compacted" block instead of a user bubble.
	if l.Type == "system" && l.Subtype == "compact_boundary" {
		return []ChatEvent{{K: "compact", MS: l.Compact.MS, TS: l.Timestamp}}
	}
	// The safeguards flagged a message and another model carries on with it.
	if l.Type == "system" && l.Subtype == "model_refusal_fallback" {
		return []ChatEvent{{K: "flagged", Text: "⚠️ " + modelName(l.Refused) + "'s safeguards flagged this. " + modelName(l.Fallback) + " is answering instead.", TS: l.Timestamp}}
	}
	if l.Type != "user" && l.Type != "assistant" {
		return nil
	}
	var text string
	if l.Summary {
		if json.Unmarshal(l.Message.Content, &text) != nil {
			var blocks []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			json.Unmarshal(l.Message.Content, &blocks)
			for _, b := range blocks {
				if b.Type == "text" {
					text += b.Text
				}
			}
		}
		return []ChatEvent{{K: "summary", Text: strings.TrimSpace(text)}}
	}
	if json.Unmarshal(l.Message.Content, &text) == nil {
		if l.Type == "user" && isInterrupt(text) {
			return []ChatEvent{{K: "interrupt", TS: l.Timestamp}}
		}
		if l.Type == "user" && !isNoise(text) {
			return []ChatEvent{{K: "user", ID: l.UUID, Text: strings.TrimSpace(text), TS: l.Timestamp}}
		}
		return nil
	}
	var blocks []struct {
		Type      string          `json:"type"`
		Text      string          `json:"text"`
		Thinking  string          `json:"thinking"`
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Input     json.RawMessage `json:"input"`
		ToolUseID string          `json:"tool_use_id"`
		Content   json.RawMessage `json:"content"`
		IsError   bool            `json:"is_error"`
		Patches   []fileChange    `json:"codex_patches"`
	}
	if json.Unmarshal(l.Message.Content, &blocks) != nil {
		return nil
	}
	var events []ChatEvent
	// a reply that sent most of a big context uncached: the cache had expired, or it was a compact
	// or a fresh start. A reply is several lines with the same usage; the client shows it once per ID.
	if u := l.Message.Usage; l.Type == "assistant" && u.CacheWrite >= cacheMissMin && u.CacheWrite > u.CacheRead {
		events = append(events, ChatEvent{K: "cache", ID: l.Message.ID, N: u.CacheWrite + u.CacheRead, TS: l.Timestamp})
	}
	for bi, b := range blocks {
		switch {
		case b.Type == "text" && l.Type == "user" && isInterrupt(b.Text):
			events = append(events, ChatEvent{K: "interrupt"})
		case b.Type == "text" && l.Type == "user" && !isNoise(b.Text):
			events = append(events, ChatEvent{K: "user", ID: l.UUID, Text: strings.TrimSpace(b.Text)})
		case b.Type == "image" && l.Type == "user":
			events = appendUser(events, ChatEvent{K: "user", ID: l.UUID, Img: fmt.Sprintf("%d:%d", at, bi)})
		case b.Type == "text" && l.Type == "assistant" && strings.TrimSpace(b.Text) != "":
			if l.APIError {
				text := errorText(l.Err, b.Text)
				if l.Message.Stop == "refusal" {
					text = blockedText(b.Text)
				}
				events = append(events, ChatEvent{K: "text", Text: text, Error: true, Name: errorFix(l.Err, b.Text, l.Message.Stop == "refusal")})
				continue
			}
			events = append(events, ChatEvent{K: "text", Text: b.Text})
		case b.Type == "thinking" && strings.TrimSpace(b.Thinking) != "":
			events = append(events, ChatEvent{K: "thinking", Text: b.Thinking, MS: l.ThinkMS})
		case b.Type == "tool_use" && b.Name == "AskUserQuestion":
			var in struct {
				Questions []Question `json:"questions"`
				Async     bool       `json:"async"`
			}
			json.Unmarshal(b.Input, &in)
			events = append(events, ChatEvent{K: "ask", ID: b.ID, Questions: in.Questions, Async: in.Async})
		case b.Type == "tool_use":
			ev := toolEvent(b.ID, b.Name, b.Input)
			if codex && b.Name == "Bash" {
				var in struct{ Command string }
				if json.Unmarshal(b.Input, &in) == nil {
					if command, ok := codexShellCommand(in.Command); ok {
						ev.Code = clip(command, chatCodeMax)
						ev.Summary = clip(strings.Join(strings.Fields(command), " "), 140)
					}
				}
			}
			events = append(events, ev)
		case b.Type == "tool_result":
			text := resultText(b.Content)
			ev := ChatEvent{K: "result", ID: b.ToolUseID, Text: clip(text, chatResultMax), Error: b.IsError}
			if codex {
				ev.Patches = b.Patches
				if len(ev.Patches) == 0 {
					ev.Patches = codexFilePatches(text)
				}
			}
			if part := firstImagePart(b.Content); part >= 0 {
				ev.Img = fmt.Sprintf("%d:%d:%d", at, bi, part)
			}
			var res struct {
				Patch []Hunk `json:"structuredPatch"`
			}
			if json.Unmarshal(l.Result, &res) == nil {
				ev.Patch = clipPatch(res.Patch)
			}
			events = append(events, ev)
		}
	}
	for i := range events {
		events[i].TS = l.Timestamp
	}
	return events
}

// isInterrupt reports the line Claude Code logs when you stop it mid-turn.
func isInterrupt(s string) bool {
	return strings.HasPrefix(strings.TrimSpace(s), "[Request interrupted")
}

// appendUser adds a user image event, joining it to the text just before it ("[Image #1] what is
// this") so the message and its image show as one bubble.
func appendUser(events []ChatEvent, e ChatEvent) []ChatEvent {
	if n := len(events); n > 0 && events[n-1].K == "user" && events[n-1].Img == "" && events[n-1].Text != "" {
		events[n-1].Img = e.Img
		return events
	}
	return append(events, e)
}

// Codex includes its launcher in recorded commands. Unwrap one layer for display.
func codexShellCommand(command string) (string, bool) {
	args, err := shellSplit(command)
	if err != nil || len(args) != 3 || (args[1] != "-lc" && args[1] != "-c") || args[2] == "" {
		return "", false
	}
	switch filepath.Base(args[0]) {
	case "zsh", "bash", "sh":
		return args[2], true
	default:
		return "", false
	}
}

// toolEvent is a tool call as the chat shows it.
func toolEvent(id, name string, input json.RawMessage) ChatEvent {
	code, lang := toolCode(name, input)
	ev := ChatEvent{K: "tool", ID: id, Name: name, Summary: toolSummary(name, input), Code: code, Lang: lang}
	var in struct {
		FilePath string `json:"file_path"`
		Notebook string `json:"notebook_path"`
		Diff     string `json:"diff"`
		Kind     string `json:"codex_kind"`
	}
	json.Unmarshal(input, &in)
	if path := cmp.Or(in.FilePath, in.Notebook); filepath.IsAbs(path) {
		ev.File = path
	}
	if lang == "diff" { // an edit: the file's language colours the code inside the diff
		ev.FileLang = langForPath(in.FilePath)
	}
	if name == "Edit" && in.Diff != "" {
		if hunks := codexFileHunks(in.Diff, in.Kind); len(hunks) > 0 {
			ev.Code, ev.Lang = "", ""
			ev.Patch, ev.FileLang = hunks, langForPath(in.FilePath)
		} else {
			ev.Code, ev.Lang = clip(in.Diff, chatCodeMax), langForPath(in.FilePath)
		}
	}
	return ev
}

// Codex's bridge records each completed file as a path followed by its unified diff.
func codexFilePatches(text string) []fileChange {
	path, rest, ok := strings.Cut(text, "\n")
	if !ok || !filepath.IsAbs(path) || !strings.HasPrefix(rest, "@@ ") {
		return nil
	}
	var patches []fileChange
	var diff strings.Builder
	add := func() {
		if hunks := codexFileHunks(diff.String(), ""); len(hunks) > 0 {
			patches = append(patches, fileChange{Path: path, Lang: langForPath(path), Hunks: hunks})
		}
	}
	for line := range strings.Lines(rest) {
		if next := strings.TrimSuffix(line, "\n"); filepath.IsAbs(next) {
			add()
			diff.Reset()
			path = next
		} else {
			diff.WriteString(line)
		}
	}
	add()
	return patches
}

// toolCode is the body shown inside a tool call: the command for Bash, the file content for Write
// (highlighted by extension), a diff for Edit and MultiEdit, indented JSON for anything else.
func toolCode(name string, input json.RawMessage) (string, string) {
	var in struct {
		Command   string `json:"command"`
		FilePath  string `json:"file_path"`
		Content   string `json:"content"`
		OldString string `json:"old_string"`
		NewString string `json:"new_string"`
		Edits     []struct {
			OldString string `json:"old_string"`
			NewString string `json:"new_string"`
		} `json:"edits"`
	}
	json.Unmarshal(input, &in)
	switch {
	case name == "Bash" && in.Command != "":
		return clip(in.Command, chatCodeMax), "bash"
	case name == "Write" && in.Content != "":
		return clip(in.Content, chatCodeMax), langForPath(in.FilePath)
	case name == "Edit" && (in.OldString != "" || in.NewString != ""):
		return clip(diffLines(in.OldString, in.NewString), chatCodeMax), "diff"
	case name == "MultiEdit" && len(in.Edits) > 0:
		parts := make([]string, len(in.Edits))
		for i, e := range in.Edits {
			parts[i] = diffLines(e.OldString, e.NewString)
		}
		return clip(strings.Join(parts, "\n…\n"), chatCodeMax), "diff"
	}
	var buf bytes.Buffer
	if json.Indent(&buf, input, "", "  ") == nil {
		return clip(buf.String(), chatInputMax), "json"
	}
	return clip(string(input), chatInputMax), ""
}

// clipPatch keeps the first patchLinesMax lines of a patch, so a whole-file rewrite isn't sent whole.
func clipPatch(hunks []Hunk) []Hunk {
	n := 0
	for i, h := range hunks {
		if n+len(h.Lines) > patchLinesMax {
			h.Lines = h.Lines[:patchLinesMax-n]
			return append(hunks[:i:i], h)
		}
		n += len(h.Lines)
	}
	return hunks
}

// diffLines shows an edit as a line diff: removed (-), added (+) and unchanged ( ) lines, from the
// longest common subsequence. Shown until the result brings Claude Code's own patch.
func diffLines(oldText, newText string) string {
	a, b := strings.Split(oldText, "\n"), strings.Split(newText, "\n")
	if len(a)*len(b) > diffCellsMax { // too big to compare: every old line out, every new line in
		out := make([]string, 0, len(a)+len(b))
		for _, l := range a {
			out = append(out, "- "+l)
		}
		for _, l := range b {
			out = append(out, "+ "+l)
		}
		return strings.Join(out, "\n")
	}
	lcs := make([][]int, len(a)+1) // lcs[i][j]: common lines of a[i:] and b[j:]
	for i := range lcs {
		lcs[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out []string
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			out = append(out, "  "+a[i])
			i, j = i+1, j+1
		case i < len(a) && (j == len(b) || lcs[i+1][j] >= lcs[i][j+1]):
			out = append(out, "- "+a[i])
			i++
		default:
			out = append(out, "+ "+b[j])
			j++
		}
	}
	return strings.Join(out, "\n")
}

// langForPath picks the highlight.js language for a file name.
func langForPath(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	langs := map[string]string{
		".go": "go", ".py": "python", ".js": "javascript", ".mjs": "javascript", ".ts": "typescript", ".sh": "bash",
		".bash": "bash", ".zsh": "bash", ".json": "json", ".yml": "yaml", ".yaml": "yaml", ".md": "markdown",
		".html": "xml", ".xml": "xml", ".svg": "xml", ".css": "css", ".rs": "rust", ".c": "c", ".h": "c",
		".cpp": "cpp", ".lua": "lua", ".sql": "sql", ".toml": "ini", ".ini": "ini", ".conf": "ini", ".service": "ini",
		".php": "php", ".rb": "ruby", ".java": "java", ".kt": "kotlin", ".swift": "swift", ".mk": "makefile",
	}
	if l, ok := langs[ext]; ok {
		return l
	}
	if strings.EqualFold(filepath.Base(path), "Makefile") {
		return "makefile"
	}
	return ""
}

// toolSummary is the one-line label of a tool call.
func toolSummary(name string, input json.RawMessage) string {
	var in map[string]any
	json.Unmarshal(input, &in)
	for _, k := range []string{"description", "command", "file_path", "path", "pattern", "url", "query", "prompt", "skill"} {
		if s, ok := in[k].(string); ok && s != "" {
			return clip(strings.Join(strings.Fields(s), " "), 140)
		}
	}
	return ""
}

// firstImagePart returns the index of the first image inside a tool result's content, or -1.
func firstImagePart(raw json.RawMessage) int {
	var parts []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return -1
	}
	for i, p := range parts {
		if p.Type == "image" {
			return i
		}
	}
	return -1
}

type imageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

// transcriptImage reads the image a ChatEvent.Img ref points at: the line at offset, its content
// block (or the block of a queued message's prompt), and for a tool result the part inside it. Only base64 png/jpeg/gif/webp is served.
func transcriptImage(path, ref string) (string, []byte, error) {
	f := strings.Split(ref, ":")
	if len(f) < 2 || len(f) > 3 {
		return "", nil, errors.New("bad image ref")
	}
	n := make([]int64, len(f))
	for i, x := range f {
		v, err := strconv.ParseInt(x, 10, 64)
		if err != nil || v < 0 {
			return "", nil, errors.New("bad image ref")
		}
		n[i] = v
	}
	file, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	defer file.Close()
	if _, err := file.Seek(n[0], io.SeekStart); err != nil {
		return "", nil, err
	}
	line, err := bufio.NewReaderSize(file, 64<<10).ReadBytes('\n')
	if err != nil {
		return "", nil, errors.New("image line not found")
	}
	type contentBlock struct {
		Type    string          `json:"type"`
		Source  imageSource     `json:"source"`
		Content json.RawMessage `json:"content"`
	}
	var l struct {
		Message struct {
			Content []contentBlock `json:"content"`
		} `json:"message"`
		Attachment struct {
			Prompt json.RawMessage `json:"prompt"`
		} `json:"attachment"`
	}
	if json.Unmarshal(line, &l) != nil {
		return "", nil, errors.New("image not found")
	}
	blocks := l.Message.Content
	if len(blocks) == 0 && len(l.Attachment.Prompt) > 0 {
		json.Unmarshal(l.Attachment.Prompt, &blocks)
	}
	if int(n[1]) >= len(blocks) {
		return "", nil, errors.New("image not found")
	}
	block := blocks[n[1]]
	src := block.Source
	if len(n) == 3 {
		var parts []struct {
			Type   string      `json:"type"`
			Source imageSource `json:"source"`
		}
		if json.Unmarshal(block.Content, &parts) != nil || int(n[2]) >= len(parts) || parts[n[2]].Type != "image" {
			return "", nil, errors.New("image not found")
		}
		src = parts[n[2]].Source
	} else if block.Type != "image" {
		return "", nil, errors.New("image not found")
	}
	switch src.MediaType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		return "", nil, errors.New("unsupported image type")
	}
	if src.Type != "base64" {
		return "", nil, errors.New("unsupported image source")
	}
	data, err := base64.StdEncoding.DecodeString(src.Data)
	if err != nil {
		return "", nil, errors.New("bad image data")
	}
	return src.MediaType, data, nil
}

func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	json.Unmarshal(raw, &parts)
	var out []string
	for _, p := range parts {
		switch p.Type {
		case "text":
			out = append(out, p.Text)
		}
	}
	return strings.Join(out, "\n")
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// Usage is the tokens a session's transcript has used so far, summed over Claude's replies.
type Usage struct {
	In         int64 `json:"in"`         // input not from the cache
	CacheRead  int64 `json:"cacheRead"`  // input read from the prompt cache
	CacheWrite int64 `json:"cacheWrite"` // input written to the prompt cache
	Out        int64 `json:"out"`
}

// usageCache keeps each transcript's running total and how far it has been read, so each poll
// only reads what was appended since.
var usageCache = struct {
	sync.Mutex
	m map[string]*usageState
}{m: map[string]*usageState{}}

type usageState struct {
	offset int64
	total  Usage
	lastID string // a reply is written as one line per content block, each with the same usage
	last   Usage
	lastAt string // when the last reply was written: the prompt cache's clock starts there
	ttl    int    // seconds the prompt cache lives, 300 or 3600, from what the replies wrote
}

// CacheState is when a session's prompt cache was last used and how long it lives.
type CacheState struct {
	At  string `json:"at"`
	TTL int    `json:"ttl"`
}

func (st *usageState) cache() *CacheState {
	if st.lastAt == "" {
		return nil
	}
	return &CacheState{At: st.lastAt, TTL: cmp.Or(st.ttl, 300)}
}

// sessionUsage returns the transcript's token use, counting each reply once, and the state of
// its prompt cache (nil before the first reply).
func sessionUsage(path string) (Usage, *CacheState) {
	usageCache.Lock()
	defer usageCache.Unlock()
	st := usageCache.m[path]
	if st == nil {
		if len(usageCache.m) >= transcriptCacheMax { // sessions long gone: totals are read again if needed
			clear(usageCache.m)
		}
		st = &usageState{}
		usageCache.m[path] = st
	}
	f, err := os.Open(path)
	if err != nil {
		return st.total, st.cache()
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.Size() < st.offset { // rewritten: start over
		*st = usageState{}
	}
	f.Seek(st.offset, io.SeekStart)
	r := bufio.NewReaderSize(f, 1<<16)
	read := claudeLines(path)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil { // a partial last line is read again next time
			break
		}
		st.offset += int64(len(line))
		line = read(line)
		if !bytes.Contains(line, []byte(`"usage"`)) {
			continue
		}
		var l struct {
			Timestamp string `json:"timestamp"`
			Message   struct {
				ID    string `json:"id"`
				Usage struct {
					In         int64 `json:"input_tokens"`
					CacheRead  int64 `json:"cache_read_input_tokens"`
					CacheWrite int64 `json:"cache_creation_input_tokens"`
					Out        int64 `json:"output_tokens"`
					Created    struct {
						Short int64 `json:"ephemeral_5m_input_tokens"`
						Long  int64 `json:"ephemeral_1h_input_tokens"`
					} `json:"cache_creation"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &l) != nil || l.Message.ID == "" {
			continue
		}
		mu := l.Message.Usage
		u := Usage{In: mu.In, CacheRead: mu.CacheRead, CacheWrite: mu.CacheWrite, Out: mu.Out}
		if mu.Created.Long > 0 {
			st.ttl = 3600
		} else if mu.Created.Short > 0 {
			st.ttl = 300
		}
		if l.Timestamp != "" {
			st.lastAt = l.Timestamp
		}
		if l.Message.ID != st.lastID {
			st.total.In += u.In
			st.total.CacheRead += u.CacheRead
			st.total.CacheWrite += u.CacheWrite
			st.total.Out += u.Out
		} else { // the same reply again: replace what it counted with its latest figures
			st.total.In += u.In - st.last.In
			st.total.CacheRead += u.CacheRead - st.last.CacheRead
			st.total.CacheWrite += u.CacheWrite - st.last.CacheWrite
			st.total.Out += u.Out - st.last.Out
		}
		st.lastID, st.last = l.Message.ID, u
	}
	return st.total, st.cache()
}

// transcriptCacheMax bounds the per-transcript caches, which otherwise grow with every session seen.
const transcriptCacheMax = 500

// askCache holds pendingAsk's answer per transcript until the file changes: a waiting session is
// polled every 2s, and reading a long transcript each time is most of that request's work.
var askCache = struct {
	sync.Mutex
	m map[string]askCached
}{m: map[string]askCached{}}

type askCached struct {
	size  int64
	mtime time.Time
	ask   ChatEvent
	ok    bool
}

// pendingAsk returns the AskUserQuestion Claude's menu is showing. Claude can send several in one
// message, and shows them one at a time in order, so it is the oldest one of the latest turn with
// no answer yet.
func pendingAsk(path string) (ChatEvent, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return ChatEvent{}, false
	}
	askCache.Lock()
	c, hit := askCache.m[path]
	askCache.Unlock()
	if hit && c.size == info.Size() && c.mtime.Equal(info.ModTime()) {
		return c.ask, c.ok
	}
	ask, ok := readPendingAsk(path)
	askCache.Lock()
	if len(askCache.m) >= transcriptCacheMax {
		clear(askCache.m)
	}
	askCache.m[path] = askCached{info.Size(), info.ModTime(), ask, ok}
	askCache.Unlock()
	return ask, ok
}

func readPendingAsk(path string) (ChatEvent, bool) {
	events, _, err := readChat(path, -1)
	if err != nil {
		return ChatEvent{}, false
	}
	answered := map[string]bool{}
	for _, e := range events {
		if e.K == "result" {
			answered[e.ID] = true
		}
	}
	var ask ChatEvent
	seen, found := false, false
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		if seen && e.K == "user" {
			break // an earlier turn: a question left open there was abandoned
		}
		if e.K == "ask" {
			seen = true
			if !answered[e.ID] {
				ask, found = e, true
			}
		}
	}
	return ask, found
}

// pendingTool returns the id of the newest tool call in a transcript that has no result yet: the
// one a permission prompt or plan approval on screen is asking about.
func pendingTool(path string) (string, bool) {
	events, _, err := readChat(path, -1)
	if err != nil {
		return "", false
	}
	answered := map[string]bool{}
	for _, e := range events {
		if e.K == "result" {
			answered[e.ID] = true
		}
	}
	for i := len(events) - 1; i >= 0; i-- {
		if e := events[i]; (e.K == "tool" || e.K == "ask") && e.ID != "" {
			return e.ID, !answered[e.ID]
		}
	}
	return "", false
}

// promptTool returns the tool call a permission prompt is asking about: the one the PreToolUse hook
// last reported, or one in the transcript with no result yet. With several calls waiting, it is the
// one that has the most of the screen's lines in it.
func promptTool(p Prompt, path string, hook *ChatEvent) *ChatEvent {
	events, _, _ := readChat(path, -1)
	answered := map[string]bool{}
	for _, e := range events {
		if e.K == "result" {
			answered[e.ID] = true
		}
	}
	var calls []ChatEvent
	if hook != nil && !answered[hook.ID] {
		calls = append(calls, *hook)
	}
	for i := len(events) - 1; i >= 0; i-- {
		if e := events[i]; e.K == "tool" && !answered[e.ID] {
			calls = append(calls, e)
		}
	}
	if p.qwen {
		return qwenPromptTool(p, calls)
	}
	var best *ChatEvent
	most := -1
	for i, c := range calls {
		text, n := squash(c.Summary+"\n"+c.Code), 0
		for _, l := range strings.Split(p.Body, "\n") {
			if l = squash(strings.TrimPrefix(strings.TrimSpace(l), "│")); l != "" && strings.Contains(text, l) {
				n++
			}
		}
		if n > most {
			best, most = &calls[i], n
		}
	}
	return best
}

// Answer is the reply to one question: 1-based option numbers, or free text for a single-select question.
type Answer struct {
	Choices []int  `json:"choices"`
	Text    string `json:"text"`
}

// answerKeys turns answers into the keystrokes Claude Code's question menu expects (measured on
// Claude Code 2.1.336): a single-select option is its number, which also moves to the next
// question; free text is the "Type something" number, the text, then Enter; multi-select options
// toggle with their numbers and Tab moves on; free text on a multi-select question means moving
// the cursor down to the "Type something" row, typing, then Tab and Enter. With several questions a
// review screen follows, where 1 submits. A lone question has none (measured on 2.1.358): a
// multi-select one submits with Tab and Enter, and any key after that would land in Claude's message
// box. Each item is a tmux key name, or text to type when prefixed with "lit:".
func answerKeys(qs []Question, answers []Answer) ([]string, error) {
	if len(qs) == 0 || len(answers) != len(qs) {
		return nil, errors.New("answer every question")
	}
	var keys []string
	for i, q := range qs {
		a, n := answers[i], len(q.Options)
		if n == 0 || n > 8 {
			return nil, fmt.Errorf("question %d: unsupported option count", i+1)
		}
		seen := map[int]bool{}
		for _, c := range a.Choices {
			if c < 1 || c > n || seen[c] {
				return nil, fmt.Errorf("question %d: bad option %d", i+1, c)
			}
			seen[c] = true
		}
		text := strings.TrimSpace(strings.ReplaceAll(a.Text, "\n", " "))
		switch {
		case q.MultiSelect:
			if len(a.Choices) == 0 && text == "" {
				return nil, fmt.Errorf("question %d: pick at least one option", i+1)
			}
			for _, c := range a.Choices {
				keys = append(keys, strconv.Itoa(c))
			}
			if text == "" {
				keys = append(keys, "Tab")
				if len(qs) == 1 {
					keys = append(keys, "Enter")
				}
				break
			}
			for range n {
				keys = append(keys, "Down")
			}
			keys = append(keys, "lit:"+text, "Tab", "Enter")
		case text != "" && len(a.Choices) == 0:
			keys = append(keys, strconv.Itoa(n+1), "lit:"+text, "Enter")
		case len(a.Choices) == 1 && text == "":
			keys = append(keys, strconv.Itoa(a.Choices[0]))
		default:
			return nil, fmt.Errorf("question %d: pick one option or type an answer", i+1)
		}
	}
	if len(qs) > 1 {
		keys = append(keys, "1")
	}
	return keys, nil
}

var keyLocks sync.Map // session name -> *sync.Mutex, so two key sequences never interleave

func sessionLock(name string) *sync.Mutex {
	m, _ := keyLocks.LoadOrStore(name, &sync.Mutex{})
	return m.(*sync.Mutex)
}

// leaveScroll takes the session's terminal out of tmux's scroll mode, where someone who scrolled up
// left it: tmux keeps the keys pressed there for itself, so Claude would never see them.
func leaveScroll(name string) error {
	_, err := tmux("copy-mode", "-q", "-t", "="+name+":")
	return err
}

// stopClaude presses Esc until Claude stops: something open in its terminal can take the first one. It
// looks for the interrupt in the transcript too, since a queued message starts the next turn at once,
// and another Esc would stop that one. Stopped before it answered, Claude Code writes no interrupt and
// puts the message back in its box, where the next one would be joined to it, so that is cleared. The
// lock is held throughout: a message sent meanwhile goes in after.
func stopClaude(name, path string) error {
	mu := sessionLock(name)
	mu.Lock()
	defer mu.Unlock()
	since := time.Now().UnixMilli()
	interrupted := func() bool { at, _ := lastInterrupt(path); return at >= since }
	drafted := hasDraft(name) // typed in the terminal: not ours to clear
	queued := isQwen(name) && slices.ContainsFunc(paneLines(name), qwenQueueRe.MatchString)
	for range 3 {
		if err := pressKeys(name, []string{"Escape"}); err != nil {
			return err
		}
		if !waitCleared(1500*time.Millisecond, func() bool { return interrupted() || paneActivity(name) == "" }) {
			continue
		}
		if queued && !drafted { // they're in its box now, and start the next turn, as with Claude
			if waitCleared(500*time.Millisecond, func() bool { return hasDraft(name) }) {
				return pressKeys(name, []string{"Enter"})
			}
			return nil
		}
		if drafted || !waitCleared(500*time.Millisecond, func() bool { return interrupted() || hasDraft(name) }) || interrupted() {
			return nil
		}
		for range 100 {
			if !hasDraft(name) {
				break
			}
			if err := pressKeys(name, []string{"C-u"}); err != nil { // a line at a time
				return err
			}
			time.Sleep(50 * time.Millisecond)
		}
		return nil
	}
	return errors.New(agentName(name) + " didn't stop: try Esc in the terminal")
}

// sendKeys types keys into the session one at a time, pausing so each is handled before the next.
func sendKeys(name string, keys []string) error {
	mu := sessionLock(name)
	mu.Lock()
	defer mu.Unlock()
	return pressKeys(name, keys)
}

// pressKeys is sendKeys for a caller that holds the session's lock.
func pressKeys(name string, keys []string) error {
	if err := leaveScroll(name); err != nil {
		return err
	}
	target := "=" + name + ":"
	for i, k := range keys {
		if i > 0 {
			time.Sleep(keyGap)
		}
		var err error
		if lit, ok := strings.CutPrefix(k, "lit:"); ok {
			err = pasteText(name, lit, "-r") // as if typed: no bracketed paste
		} else {
			_, err = tmux("send-keys", "-t", target, k)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// sendFirstKey presses the first key of an answer. A menu that was only just drawn can ignore keys for
// a moment, so the key is pressed again as long as the screen stays exactly as it was.
func sendFirstKey(name, key string) error {
	screen := func() string { out, _ := tmux("capture-pane", "-p", "-t", "="+name+":"); return out }
	before := screen()
	for range 4 {
		if err := sendKeys(name, []string{key}); err != nil {
			return err
		}
		if waitCleared(900*time.Millisecond, func() bool { return screen() != before }) {
			return nil
		}
	}
	return nil // the caller checks that the menu closed
}

// pasteText puts text into the session, with paste-buffer's options for how.
func pasteText(name, text, how string) error {
	buf := "tether-" + name
	if _, err := tmuxIn(text, "load-buffer", "-b", buf, "-"); err != nil {
		return err
	}
	_, err := tmux("paste-buffer", how, "-d", "-b", buf, "-t", "="+name+":")
	return err
}

var (
	picturePathRe = regexp.MustCompile(`(?i)^/.+\.(png|jpe?g|gif|webp)$`)
	imageTagRe    = regexp.MustCompile(`\[Image\s+#\d+\]`)
)

// pictureCount returns how many pictures a message of only picture paths has, or 0 for any other.
// Claude Code reads those files when they're pasted, and ignores Enter until it has.
func pictureCount(text string) int {
	paths := strings.Fields(text)
	for _, p := range paths {
		if !picturePathRe.MatchString(p) {
			return 0
		}
	}
	return len(paths)
}

// boxImages counts the "[Image #1]" tags in Claude's message box: one for each picture it has read.
func boxImages(name string) int {
	out, _ := tmux("capture-pane", "-p", "-t", "="+name+":")
	return len(imageTagRe.FindAllString(out[max(0, strings.LastIndex(out, "\n❯")):], -1))
}

// sendText pastes text into the session as one bracketed paste (so "?" or "/" at the start are not
// read as shortcuts and newlines stay inside the message), then presses Enter. With now, it presses
// Claude Code's send-now key (Ctrl+X Ctrl+S) instead, so a message typed while Claude works goes
// in right away rather than waiting in the queue.
func sendText(name, text string, now bool) error {
	mu := sessionLock(name)
	mu.Lock()
	defer mu.Unlock()
	if err := leaveScroll(name); err != nil {
		return err
	}
	target := "=" + name + ":"
	if isQwen(name) {
		if text == "" { // Enter would send the message it suggests in an empty box
			return nil
		}
		if err := qwenReady(name); err != nil {
			return err
		}
		text, now = qwenMessage(text), false // Enter alone gives it to the running turn
	}
	if text != "" {
		pics, before := pictureCount(text), 0
		if pics > 0 {
			before = boxImages(name)
		}
		if err := pasteText(name, text, "-p"); err != nil {
			return err
		}
		time.Sleep(120 * time.Millisecond)
		if pics > 0 {
			waitCleared(10*time.Second, func() bool { return boxImages(name) >= before+pics })
		}
		if isQwen(name) && qwenMenu(name) { // it came up just now
			return errQwenMenu
		}
	}
	if now {
		_, err := tmux("send-keys", "-t", target, "C-x", "C-s")
		return err
	}
	_, err := tmux("send-keys", "-t", target, "Enter")
	return err
}

// activityRe matches Claude Code's live status line, like "* Causing problems… (7s · ↓ 207 tokens)",
// capturing the words and the elapsed time; token counts and hints after a "·" are dropped.
var activityRe = regexp.MustCompile(`^\S\s(.+…)\s*\((\d+[smh][^·)]*?)\s*(?:·[^)]*)?\)\s*$`)

// activityBareRe matches the status line before Claude Code adds the time, which takes it a while.
var activityBareRe = regexp.MustCompile(`^[·✢✳✶✻✽*]\s(\S.*…)$`)

// activityText returns "Causing problems… (7s)" for a status line, without the time until it has one, or "".
func activityText(line string) string {
	line = strings.TrimSpace(line)
	if m := activityRe.FindStringSubmatch(line); m != nil {
		return m[1] + " (" + m[2] + ")"
	}
	if m := activityBareRe.FindStringSubmatch(line); m != nil {
		return m[1]
	}
	return ""
}

// retryRe matches the status line while Claude Code retries a failed request, like
// "✻ 529 Overloaded · retrying in 5s · attempt 4/10".
var retryRe = regexp.MustCompile(`^[·✢✳✶✻✽*]\s(.+?)\s+·\s+retrying\s+in\s+\d+\w*\s+·\s+attempt\s+(\d+)/(\d+)`)

// retryText returns "⚠️ 529 Overloaded, trying again (4 of 10)" when lines start with a retry status
// line, which a narrow pane wraps, or "".
func retryText(lines []string) string {
	m := retryRe.FindStringSubmatch(strings.Join(strings.Fields(strings.Join(lines[:min(4, len(lines))], " ")), " "))
	if m == nil {
		return ""
	}
	why, _, _ := strings.Cut(m[1], " — ")
	return "⚠️ " + why + ", trying again (" + m[2] + " of " + m[3] + ")"
}

// paneActivity returns what Claude's status line says it is doing right now, read from the pane.
func paneActivity(name string) string {
	out, err := tmux("capture-pane", "-p", "-t", "="+name+":")
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if isQwen(name) {
		return qwenActivity(lines)
	}
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-20; i-- {
		if a := cmp.Or(activityText(lines[i]), retryText(lines[i:])); a != "" {
			return a
		}
	}
	return ""
}

// backgroundRe matches the background work in Claude's footer, like "· 2 shells" or
// "· 1 background task" (a count of shells and agents together). The "← 1 agent" next to it
// is the agent switcher and is always there.
var backgroundRe = regexp.MustCompile(`·\s+(\d+ (?:shells?|background tasks?|local agents?|agents?|monitors?))\b`)

// paneBackground returns the background work Claude's footer reports, or "".
func paneBackground(name string) string {
	out, err := tmux("capture-pane", "-p", "-t", "="+name+":")
	if err != nil {
		return ""
	}
	return backgroundText(strings.Split(strings.TrimRight(out, "\n"), "\n"))
}

func backgroundText(lines []string) string {
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-12; i-- {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "◯") {
			continue // a row of the agent list, like "◯ general-purpose  waiting on 1 shell · ..."
		}
		if m := backgroundRe.FindStringSubmatch(lines[i]); m != nil {
			return m[1]
		}
	}
	return ""
}

// Prompt is a numbered menu Claude is showing that its transcript doesn't describe: a permission
// prompt ("Do you want to proceed? 1. Yes 2. No") or a plan approval.
type Prompt struct {
	Title    string         `json:"title"`
	Question string         `json:"question"`
	Body     string         `json:"body,omitempty"` // what it asks about, like the command, between the title and the question
	Options  []PromptOption `json:"options"`
	Tool     *ChatEvent     `json:"tool,omitempty"` // the tool call it asks about, whole: the screen's copy is cut to the pane
	Key      string         `json:"key,omitempty"`  // which prompt this is, sent back with the answer
	trust    bool           // the folder trust screen
	cancel   bool           // the line under the options is Claude Code's "Esc to cancel" hint

	qwen  bool   // Qwen Code's
	call  string // Qwen Code: the line of the call it's about, "" when that's above the pane
	shown string // Qwen Code: what's under that line
	after int    // Qwen Code: how many calls it asks about next
}

// key tells prompts with the same question apart: the tool call it's about, or else what's on screen.
func (p Prompt) key() string {
	if p.qwen { // the same call can come twice in a turn
		return labelHash(strconv.Itoa(p.after) + squash(p.Body))
	}
	if p.Tool != nil && p.Tool.ID != "" {
		return p.Tool.ID
	}
	return labelHash(p.Title + strings.Join(strings.Fields(p.Body), ""))
}

type PromptOption struct {
	N     int      `json:"n"`
	Label string   `json:"label"`
	keys  []string // keys that pick it when the menu is not numbered; the number otherwise
}

var (
	promptOptionRe = regexp.MustCompile(`^\s*(?:❯\s*)?([1-9])\.\s+(.+?)\s*$`)
	promptRuleRe   = regexp.MustCompile(`^\s*[─━]{10,}\s*$`)
	promptCutRe    = regexp.MustCompile(`^\s*↑ \d+ more lines?\s*$`) // under the options of a prompt taller than the pane
)

// draftHint is the line Claude Code shows under a menu while its message box has text in it: the
// menu takes no keys until the box is sent or cleared, so a picked number goes into the box instead.
const draftHint = "Send or clear your message to answer"

// draftBlocks reports whether Claude Code's draft hint is up: on a line of its own near the bottom
// of the screen, not the same words quoted in the conversation above.
func draftBlocks(screen string) bool {
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	for _, l := range lines[max(0, len(lines)-15):] {
		if strings.HasPrefix(strings.TrimSpace(l), draftHint) {
			return true
		}
	}
	return false
}

// menuFocused matches the cursor on a menu's option, there only while the menu takes keys.
var menuFocused = regexp.MustCompile(`(?m)^\s*❯ \d+\.`)

// focusMenu empties Claude's message box when text left in it keeps the menu above from taking
// keys: Ctrl+S stashes the draft (Claude Code gives it back later), or, with a draft already
// stashed, Ctrl+U clears it. Then it waits for the menu to take keys again.
func focusMenu(name string) {
	pane := func() string { out, _ := tmux("capture-pane", "-p", "-t", "="+name+":"); return out }
	out := pane()
	if !draftBlocks(out) {
		return
	}
	key := "C-u"
	if strings.Contains(out, "ctrl+s to stash") {
		key = "C-s"
	}
	for range 20 { // Ctrl+U clears one line of a longer draft at a time
		sendKeys(name, []string{key})
		if waitCleared(time.Second, func() bool { return !draftBlocks(pane()) }) {
			break
		}
		key = "C-u"
	}
	waitCleared(2*time.Second, func() bool { return menuFocused.MatchString(pane()) })
}

// panePrompt reads the numbered menu at the bottom of the pane: the option lines (numbered from 1),
// the question line above them and the title under the last horizontal rule.
func panePrompt(name string) (Prompt, bool) {
	out, err := tmux("capture-pane", "-p", "-t", "="+name+":")
	if err != nil {
		return Prompt{}, false
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if isQwen(name) {
		return qwenPrompt(lines)
	}
	return screenPrompt(lines)
}

// screenPrompt is what the screen asks, a menu or the folder trust screen.
func screenPrompt(lines []string) (Prompt, bool) {
	if p, ok := parsePrompt(lines); ok {
		return p, true
	}
	return parseTrust(lines)
}

// pluginPrompt is the title of Claude Code's offer to install a language plugin. It comes up once a
// turn is over and goes away by itself after 30 seconds.
const pluginPrompt = "LSP plugin recommendation"

// promptBody is the text between a prompt's title and its question, with blank lines at the ends
// and the indent the lines share removed, so a command keeps its own indentation.
func promptBody(lines []string) string {
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	indent := -1
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			n := len(l) - len(strings.TrimLeft(l, " "))
			if indent < 0 || n < indent {
				indent = n
			}
		}
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = strings.TrimRight(l[min(indent, len(l)-len(strings.TrimLeft(l, " "))):], " ")
	}
	return strings.Join(out, "\n")
}

// parseTrust reads the folder trust screen Claude shows in a folder it has never opened. Its menu
// isn't numbered and starts on "No, exit", so the first message typed into the chat would quit
// Claude; as a prompt card, each option moves the selection to itself and presses Enter.
func parseTrust(lines []string) (Prompt, bool) {
	// Only the screen itself counts, so the same words in Claude's output can't fake it: the last
	// three lines are the two options and the key hint, under an "Accessing workspace:" header (newer
	// Claude Code: "Trust this folder?").
	var tail []string
	for i := len(lines) - 1; i >= 0 && len(tail) < 3; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			tail = append([]string{t}, tail...)
		}
	}
	if len(tail) < 3 || !strings.HasPrefix(strings.ToLower(tail[2]), "enter to confirm") || !slices.ContainsFunc(lines, func(l string) bool {
		t := strings.TrimSpace(l)
		return t == "Accessing workspace:" || t == "Trust this folder?"
	}) {
		return Prompt{}, false
	}
	var opts []string
	sel := -1
	for _, t := range tail[:2] {
		if after, ok := strings.CutPrefix(t, "❯"); ok {
			t = strings.TrimSpace(after)
			sel = len(opts)
		}
		opts = append(opts, t)
	}
	if sel < 0 || !slices.Contains(opts, "No, exit") || !slices.Contains(opts, "Yes, I trust this folder") {
		return Prompt{}, false
	}
	p := Prompt{trust: true, Title: "Accessing workspace", Question: "Do you trust this folder? Claude Code will be able to read, edit, and run files here."}
	for i, label := range opts {
		var keys []string
		for at := sel; at < i; at++ {
			keys = append(keys, "Down")
		}
		for at := sel; at > i; at-- {
			keys = append(keys, "Up")
		}
		p.Options = append(p.Options, PromptOption{N: i + 1, Label: label, keys: append(keys, "Enter")})
	}
	return p, true
}

func parsePrompt(lines []string) (Prompt, bool) {
	end := -1
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-25; i-- {
		if promptOptionRe.MatchString(lines[i]) {
			end = i
			break
		}
	}
	if end < 0 {
		return Prompt{}, false
	}
	// walk up to option 1; a narrow pane wraps a long option, so a line between options continues the one above it
	start := end
	for ; start >= 0; start-- {
		if m := promptOptionRe.FindStringSubmatch(lines[start]); m != nil && m[1] == "1" {
			break
		} else if m == nil && strings.TrimSpace(lines[start]) == "" {
			return Prompt{}, false
		}
	}
	if start < 0 {
		return Prompt{}, false
	}
	var p Prompt
	for i := start; i <= end; i++ {
		m := promptOptionRe.FindStringSubmatch(lines[i])
		if m == nil {
			p.Options[len(p.Options)-1].Label += " " + strings.TrimSpace(lines[i])
			continue
		}
		n, _ := strconv.Atoi(m[1])
		if n != len(p.Options)+1 {
			return Prompt{}, false // not a clean 1..n menu
		}
		p.Options = append(p.Options, PromptOption{N: n, Label: m[2]})
	}
	q := -1
	for i := start - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			p.Question, q = t, i
			break
		}
	}
	rest := lines[end+1:]
	for len(rest) > 0 && (strings.TrimSpace(rest[0]) == "" || promptCutRe.MatchString(rest[0])) {
		if promptCutRe.MatchString(rest[0]) { // its title and rule are above the pane: what's left of the body
			p.Body = promptBody(lines[:max(q, 0)])
		}
		rest = rest[1:]
	}
	for i := start - 1; i >= 0 && p.Body == ""; i-- {
		if promptRuleRe.MatchString(lines[i]) {
			for j := i + 1; j < start; j++ {
				if t := strings.TrimSpace(lines[j]); t != "" {
					p.Title = t
					p.Body = promptBody(lines[j+1 : max(q, j+1)])
					break
				}
			}
			break
		}
	}
	if len(p.Options) < 2 || p.Question == "" {
		return Prompt{}, false
	}
	p.cancel = len(rest) > 0 && strings.Contains(strings.ToLower(rest[0]), "esc to cancel")
	return p, true
}

// waitCleared polls until gone reports true or the timeout passes; it reports whether it cleared.
func waitCleared(timeout time.Duration, gone func() bool) bool {
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(300 * time.Millisecond) {
		if gone() {
			return true
		}
	}
	return gone()
}

// sessionTranscript returns the transcript path the hooks recorded for a live session.
func sessionTranscript(name string) (string, bool) {
	st, ok := readStates()[name]
	if !ok || st.Transcript == "" {
		return "", false
	}
	if _, ok := transcripts.byPath(st.Transcript); !ok {
		return "", false
	}
	return st.Transcript, true
}
