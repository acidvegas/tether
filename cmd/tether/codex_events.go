// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/codex_events.go

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type codexThread struct {
	ID        string `json:"id"`
	Cwd       string `json:"cwd"`
	Name      string `json:"name"`
	Ephemeral bool   `json:"ephemeral"`
}

type codexTokenUsage struct {
	Last struct {
		Total int64 `json:"totalTokens"`
	}
	Window int64 `json:"modelContextWindow"`
}

type codexItem struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Text      string `json:"text"`
	Command   string `json:"command"`
	Output    string `json:"aggregatedOutput"`
	Status    string `json:"status"`
	Delivery  string `json:"delivery"`
	Questions []struct {
		Title   string
		Options []string
	}
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Changes []codexFileChange `json:"changes"`
}

type codexFileChange struct {
	Path string `json:"path"`
	Diff string `json:"diff"`
	Kind struct {
		Type string `json:"type"`
	} `json:"kind"`
}

func codexFileHunks(diff, kind string) []Hunk {
	if hunks, _ := parseHunks([]byte(diff)); len(hunks) > 0 {
		return clipPatch(hunks)
	}
	var h Hunk
	var prefix string
	switch kind {
	case "add":
		h.NewStart, prefix = 1, "+"
	case "delete":
		h.OldStart, prefix = 1, "-"
	default:
		return nil
	}
	for line := range strings.Lines(diff) {
		h.Lines = append(h.Lines, prefix+strings.TrimSuffix(line, "\n"))
		if len(h.Lines) >= patchLinesMax {
			break
		}
	}
	if len(h.Lines) == 0 {
		return nil
	}
	return []Hunk{h}
}

// The Codex daemon can keep an idle thread for a minute after its last client exits.
func (b *codexBridge) resumeLocked(id, key string) {
	if b.resume == nil || !strings.HasPrefix(b.resume.Key, id+":") {
		p := &Prompt{
			Title:    "Codex session in use",
			Question: "Close this conversation in the other app. Tether will retry once in about a minute. Fork a copy to keep both open.",
			Options: []PromptOption{
				{N: 1, Label: "Retry", keys: []string{"r"}},
				{N: 2, Label: "Fork a copy", keys: []string{"f"}},
			},
		}
		b.resume = p
		time.AfterFunc(65*time.Second, func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if b.resume == p && b.ctx.Err() == nil {
				p.Question = "Close this conversation in the other app and retry, or fork a copy to keep both open."
				b.action(codexAction{Kind: "prompt", Key: p.Key, N: 1}, nil)
				b.saveState()
			}
		})
	} else {
		b.resume.Title = "Codex session still in use"
	}
	b.resume.Key = id + ":" + key
	b.saveState()
}

func (b *codexBridge) observe(m codexWire) {
	if m.Method == "" {
		key := string(m.ID)
		if method, ok := b.calls[key]; ok {
			delete(b.calls, key)
			if method == "thread/resume" && m.Error != nil {
				id, ok := strings.CutPrefix(m.Error.Message, "thread ")
				id, locked := strings.CutSuffix(id, " already has an active writer")
				if ok && locked && uuidRe.MatchString(id) {
					b.resumeLocked(id, key)
				}
				return
			}
			var v struct {
				Thread codexThread
				codexThreadSettings
			}
			if json.Unmarshal(m.Result, &v) == nil && !v.Thread.Ephemeral && uuidRe.MatchString(v.Thread.ID) {
				b.resume = nil
				b.thread, b.cwd, b.title = v.Thread.ID, v.Thread.Cwd, v.Thread.Name
				b.settings, b.models = v.codexThreadSettings, nil
				b.settings.Effort = v.ReasoningEffort
				b.busy, b.turn, b.err, b.queue, b.requests = false, "", "", nil, nil
				b.queueWait = nil
				b.asyncAsks, b.asyncReplies = nil, nil
				b.edits = nil
				os.Remove(filepath.Join(contextDir(), b.name+".json"))
				if _, err := os.Stat(codexLogPath(b.thread)); os.IsNotExist(err) {
					b.appendLine(map[string]any{"type": "session", "cwd": b.cwd})
				}
				b.restoreAsyncQuestions()
				if b.title != "" {
					b.appendLine(map[string]any{"type": "custom-title", "customTitle": b.title})
				}
				b.saveState()
			}
		}
		return
	}
	var v struct {
		ThreadID       string          `json:"threadId"`
		RequestID      json.RawMessage `json:"requestId"`
		ThreadName     string          `json:"threadName"`
		ThreadSettings codexThreadSettings
		Item           codexItem
		Turn           struct {
			ID     string
			Status string
			Error  *struct{ Message string }
		}
		Error      *struct{ Message string }
		TokenUsage codexTokenUsage
		WillRetry  bool `json:"willRetry"`
	}
	if json.Unmarshal(m.Params, &v) != nil || v.ThreadID == "" || v.ThreadID != b.thread {
		return
	}
	switch m.Method {
	case "thread/settings/updated":
		b.settings = v.ThreadSettings
	case "turn/started":
		b.busy, b.turn, b.err = true, v.Turn.ID, ""
	case "turn/completed":
		b.busy, b.turn = false, ""
		for _, p := range b.requests {
			if p.ask != nil {
				b.finishQuestion(p.ask.ID, "The user doesn't want to proceed")
			}
		}
		b.requests = nil
		if v.Turn.Error != nil {
			b.err = v.Turn.Error.Message
		}
		if v.Turn.Status == "interrupted" {
			b.message("user", nil, "[Request interrupted by user]")
		}
		b.sendNextQueued()
		if !b.busy && !watched(b.name) && usedFromWeb(b.name) {
			startPush(pushDone, b.name, b.name+" finished", "Codex finished its turn.", false)
		}
	case "thread/name/updated":
		if b.title != v.ThreadName {
			b.title = v.ThreadName
			b.appendLine(map[string]any{"type": "custom-title", "customTitle": b.title})
		}
	case "thread/tokenUsage/updated":
		if v.TokenUsage.Window > 0 {
			context := Context{Tokens: v.TokenUsage.Last.Total, Size: v.TokenUsage.Window}
			data, _ := json.Marshal(context)
			writeAtomic(filepath.Join(contextDir(), b.name+".json"), data)
		}
	case "item/started":
		b.recordStarted(v.Item)
	case "item/completed":
		b.recordCompleted(v.Item)
	case "serverRequest/resolved":
		for i, pending := range b.requests {
			if pending.rpcID == string(v.RequestID) {
				if pending.ask != nil {
					b.finishQuestion(pending.ask.ID, "Answered in Codex")
				}
				b.requests = append(b.requests[:i], b.requests[i+1:]...)
				break
			}
		}
	case "error":
		if !v.WillRetry && v.Error != nil {
			b.err = v.Error.Message
		}
	default:
		if len(m.ID) == 0 {
			return
		}
		p := codexPending(m, b.edits)
		if p.ask != nil {
			b.recordQuestion(*p.ask)
		}
		b.requests = append(b.requests, p)
		if !watched(b.name) && usedFromWeb(b.name) {
			startPush(pushNeeds, b.name, b.name+" needs you", "Codex is waiting for your input.", false)
		}
	}
	b.saveState()
}

func (b *codexBridge) appendLine(line map[string]any) {
	if !uuidRe.MatchString(b.thread) {
		return
	}
	line["timestamp"] = time.Now().UTC().Format(time.RFC3339Nano)
	data, err := json.Marshal(line)
	if err != nil || os.MkdirAll(codexLogDir(), 0o700) != nil {
		return
	}
	f, err := os.OpenFile(codexLogPath(b.thread), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(append(data, '\n'))
}

func (b *codexBridge) message(role string, id any, content any) {
	b.appendLine(map[string]any{"type": role, "uuid": id, "message": map[string]any{"role": role, "content": content}})
}

func (b *codexBridge) recordStarted(it codexItem) {
	var tool string
	var input any
	switch it.Type {
	case "commandExecution":
		tool, input = "Bash", map[string]string{"command": it.Command}
	case "fileChange":
		tool = "Edit"
		if len(it.Changes) == 0 {
			return
		}
		if b.edits == nil {
			b.edits = make(map[string][]string)
		}
		for _, change := range it.Changes {
			b.edits[it.ID] = append(b.edits[it.ID], change.Path)
		}
		change := it.Changes[0]
		input = map[string]string{"file_path": change.Path, "diff": change.Diff, "codex_kind": change.Kind.Type}
	default:
		return
	}
	b.message("assistant", nil, []any{map[string]any{"type": "tool_use", "id": it.ID, "name": tool, "input": input}})
}

func (b *codexBridge) recordCompleted(it codexItem) {
	switch it.Type {
	case "contextCompaction":
		b.appendLine(map[string]any{"type": "system", "subtype": "compact_boundary"})
	case "userMessage":
		var parts []string
		for _, c := range it.Content {
			if c.Type == "text" && len(parseCodexAsyncReplies(c.Text)) == 0 {
				parts = append(parts, c.Text)
			}
		}
		if len(parts) > 0 {
			b.message("user", it.ID, strings.Join(parts, "\n"))
		}
	case "agentMessage", "plan":
		if it.Type == "agentMessage" && it.Delivery == "async" && it.ID != "" && len(it.Questions) > 0 {
			b.recordAsyncQuestion(it)
			return
		}
		if strings.TrimSpace(it.Text) != "" {
			b.message("assistant", nil, []any{map[string]any{"type": "text", "text": it.Text}})
		}
	case "fileChange":
		delete(b.edits, it.ID)
		var patches []fileChange
		for _, change := range it.Changes {
			hunks := codexFileHunks(change.Diff, change.Kind.Type)
			patches = append(patches, fileChange{Path: change.Path, Hunks: hunks, Lang: langForPath(change.Path)})
		}
		b.message("user", nil, []any{map[string]any{"type": "tool_result", "tool_use_id": it.ID, "codex_patches": patches, "content": it.Status, "is_error": it.Status == "failed" || it.Status == "declined"}})
	case "commandExecution":
		b.message("user", nil, []any{map[string]any{"type": "tool_result", "tool_use_id": it.ID, "content": clip(it.Output, 12000), "is_error": it.Status == "failed" || it.Status == "declined"}})
	}
}

func (b *codexBridge) recordQuestion(ask ChatEvent) {
	b.message("assistant", nil, []any{map[string]any{
		"type": "tool_use", "id": ask.ID, "name": "AskUserQuestion",
		"input": map[string]any{"questions": ask.Questions, "async": ask.Async},
	}})
}

func (b *codexBridge) finishQuestion(id, text string) {
	b.message("user", nil, []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": text}})
}
