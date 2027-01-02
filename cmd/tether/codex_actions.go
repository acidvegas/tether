// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/codex_actions.go

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
)

type codexRequest struct {
	rpcID     string
	sent      bool
	prompt    *Prompt
	ask       *ChatEvent
	decisions []string
	questions []string
}

func codexPending(m codexWire, edits map[string][]string) codexRequest {
	var v struct {
		ThreadID  string            `json:"threadId"`
		ItemID    string            `json:"itemId"`
		Command   string            `json:"command"`
		Reason    string            `json:"reason"`
		Grant     string            `json:"grantRoot"`
		Network   json.RawMessage   `json:"networkApprovalContext"`
		Allowed   []json.RawMessage `json:"availableDecisions"`
		Questions []struct {
			ID       string
			Header   string
			Question string
			IsOther  bool
			IsSecret bool
			Options  []struct {
				Label       string
				Description string
			}
		}
	}
	json.Unmarshal(m.Params, &v)
	p := codexRequest{rpcID: string(m.ID)}
	key := labelHash(v.ThreadID + ":" + v.ItemID + ":" + p.rpcID)
	switch m.Method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		question, body := "Allow Codex to run this command?", v.Command
		file := m.Method == "item/fileChange/requestApproval"
		if file {
			question, body = "Allow Codex to edit these files?", strings.Join(edits[v.ItemID], "\n")
		}
		// Leave approvals whose full scope is unavailable to the native dialog.
		var extra struct {
			Additional json.RawMessage `json:"additionalPermissions"`
		}
		json.Unmarshal(m.Params, &extra)
		if len(v.Network) != 0 && string(v.Network) != "null" ||
			len(extra.Additional) != 0 && string(extra.Additional) != "null" || v.Grant != "" || body == "" {
			return p
		}
		if v.Reason != "" {
			body += "\n" + v.Reason
		}
		p.prompt = &Prompt{Key: key, Title: "Codex approval", Question: question, Body: body}
		for _, d := range []struct{ id, label string }{
			{"accept", "Allow once"}, {"acceptForSession", "Allow for this session"}, {"decline", "Decline"}, {"cancel", "Cancel"},
		} {
			if file && d.id == "acceptForSession" {
				continue
			}
			allowed := v.Allowed == nil
			for _, raw := range v.Allowed {
				var value string
				if json.Unmarshal(raw, &value) == nil && value == d.id {
					allowed = true
					break
				}
			}
			if !allowed {
				continue
			}
			p.decisions = append(p.decisions, d.id)
			p.prompt.Options = append(p.prompt.Options, PromptOption{N: len(p.decisions), Label: d.label})
		}
		if len(p.decisions) == 0 {
			p.prompt = nil
		}
	case "item/tool/requestUserInput":
		ask := ChatEvent{K: "ask", ID: key}
		for _, q := range v.Questions {
			if q.IsSecret || q.ID == "" {
				return p
			}
			out := Question{Header: q.Header, Question: q.Question}
			for _, opt := range q.Options {
				out.Options = append(out.Options, QuestionOption{Label: opt.Label, Description: opt.Description})
			}
			ask.Questions = append(ask.Questions, out)
			p.questions = append(p.questions, q.ID)
		}
		if len(ask.Questions) > 0 {
			p.ask = &ask
		}
	}
	return p
}

type codexAction struct {
	Kind    string
	Text    string
	Key     string
	N       int
	Now     bool
	Answers []Answer

	ThreadID, Model, Effort, Mode string
	Confirmed                     bool
}

func (b *codexBridge) handleAction(w http.ResponseWriter, r *http.Request) {
	var a codexAction
	if !readJSON(w, r, &a) {
		return
	}
	if a.Kind == "side" {
		w.Header().Set("Content-Type", "application/json")
		http.NewResponseController(w).Flush()
		answer, err := b.sideQuestion(r.Context(), a.Text)
		if err != nil {
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"answer": answer})
		return
	}
	waiter := make(chan codexWire, 1)
	b.mu.Lock()
	resume := b.resume
	wait, err := b.action(a, waiter)
	draining := b.queueWait == waiter
	b.mu.Unlock()
	if err == nil && resume != nil && !waitCleared(3*time.Second, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.resume == nil || b.resume.Key != a.Key
	}) {
		err = errors.New("Codex did not finish resuming. Check the terminal")
	}
	if err != nil {
		httpError(w, err, http.StatusConflict)
		return
	}
	if wait {
		select {
		case m := <-waiter:
			if m.Error != nil {
				if a.Kind == "send" && !draining {
					b.mu.Lock()
					if b.turn == "" {
						b.busy = false
						b.saveState()
					}
					b.mu.Unlock()
				}
				httpError(w, errors.New(m.Error.Message), http.StatusConflict)
				return
			}
			if a.Kind == "models" {
				var list struct{ Data []codexModel }
				if err := json.Unmarshal(m.Result, &list); err != nil {
					httpError(w, err, http.StatusBadGateway)
					return
				}
				models := slices.DeleteFunc(list.Data, func(m codexModel) bool { return m.Hidden })
				b.mu.Lock()
				b.models = models
				b.mu.Unlock()
				writeJSON(w, map[string]any{"models": models})
				return
			}
		case <-r.Context().Done():
			return
		case <-b.ctx.Done():
			httpError(w, errors.New("Codex exited"), http.StatusConflict)
			return
		}
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (b *codexBridge) action(a codexAction, waiter chan codexWire) (bool, error) {
	if p := b.resume; p != nil {
		if a.Kind != "prompt" || a.Key != p.Key || a.N < 1 || a.N > len(p.Options) {
			return false, errors.New("resolve the Codex session conflict first")
		}
		// Retry and fork belong to the TUI. Never type into a different screen.
		if !screenHas(paneLines(b.name), "r retry f fork") {
			return false, errors.New("the Codex retry screen is no longer showing")
		}
		return false, pressKeys(b.name, p.Options[a.N-1].keys)
	}
	if b.thread == "" {
		return false, errors.New("open the terminal to finish starting Codex")
	}
	thread := map[string]string{"threadId": b.thread}
	switch a.Kind {
	case "models":
		return true, b.call("model/list", map[string]any{"modelProvider": b.settings.ModelProvider, "limit": 100}, waiter)
	case "model", "mode":
		if a.ThreadID != b.thread {
			return false, errors.New("the Codex conversation changed")
		}
		if err := b.settingsUpdate(a, thread); err != nil {
			return false, err
		}
		return true, b.call("thread/settings/update", thread, waiter)
	case "send":
		empty := strings.TrimSpace(a.Text) == ""
		if empty && !a.Now {
			return false, errors.New("write a message first")
		}
		if empty && len(b.queue) == 0 {
			return false, nil
		}
		for _, p := range b.requests {
			if !p.sent {
				return false, errors.New("answer the Codex prompt first")
			}
		}
		if a.Now && b.queueWait != nil {
			return false, errors.New("Codex is already sending the queued messages")
		}
		if a.Now && len(b.queue) != 0 && (!b.busy || b.turn != "") {
			messages := b.queue
			if !empty {
				messages = append(slices.Clone(messages), a.Text)
			}
			if err := b.startTurn(strings.Join(messages, "\n\n"), b.busy, waiter); err != nil {
				return false, err
			}
			b.queueWait, b.queueCount = waiter, len(b.queue)
			return true, nil
		}
		if empty {
			return false, errors.New("Codex is starting a turn. Try Send now again in a moment")
		}
		if b.queueWait != nil || b.busy && (!a.Now || b.turn == "") {
			if len(b.queue) >= 32 {
				return false, errors.New("the Codex message queue is full")
			}
			b.queue = append(b.queue, a.Text)
			b.appendLine(map[string]any{"type": "queue-operation", "operation": "enqueue", "content": a.Text})
			return false, nil
		}
		return true, b.startTurn(a.Text, b.busy, waiter)
	case "stop":
		if b.turn == "" {
			return false, errors.New("Codex has no active turn")
		}
		thread["turnId"] = b.turn
		return true, b.call("turn/interrupt", thread, waiter)
	case "rename":
		thread["name"] = a.Text
		return true, b.call("thread/name/set", thread, waiter)
	case "prompt", "answer":
		if a.Kind == "answer" && strings.HasPrefix(a.Key, codexAsyncAskPrefix) {
			return b.answerAsyncQuestion(a, waiter)
		}
		for i := range b.requests {
			p := &b.requests[i]
			if p.sent {
				continue
			}
			var result any
			switch {
			case a.Kind == "prompt" && p.prompt != nil && a.Key == p.prompt.Key:
				if a.N < 1 || a.N > len(p.decisions) {
					return false, errors.New("unknown Codex approval choice")
				}
				result = map[string]string{"decision": p.decisions[a.N-1]}
			case a.Kind == "answer" && p.ask != nil && a.Key == p.ask.ID:
				answers, err := codexAnswers(*p, a.Answers)
				if err != nil {
					return false, err
				}
				result = map[string]any{"answers": answers}
			default:
				return false, errors.New("that Codex prompt is no longer waiting")
			}
			data, err := json.Marshal(result)
			if err != nil {
				return false, err
			}
			if err := b.writeMessage(codexWire{ID: json.RawMessage(p.rpcID), Result: data}); err != nil {
				return false, err
			}
			p.sent = true
			b.saveState()
			return false, nil
		}
		return false, errors.New("that Codex prompt is no longer waiting")
	}
	return false, errors.New("unknown Codex action")
}

func codexAnswers(p codexRequest, got []Answer) (map[string]map[string][]string, error) {
	if len(got) != len(p.questions) {
		return nil, errors.New("answer every question")
	}
	out := make(map[string]map[string][]string, len(got))
	for i, a := range got {
		text, err := codexChoice(p.ask.Questions[i], a)
		if err != nil {
			return nil, err
		}
		out[p.questions[i]] = map[string][]string{"answers": {text}}
	}
	return out, nil
}

func codexChoice(q Question, a Answer) (string, error) {
	text := strings.TrimSpace(a.Text)
	if len(a.Choices) == 1 && text == "" {
		c := a.Choices[0]
		if c < 1 || c > len(q.Options) {
			return "", errors.New("unknown Codex answer choice")
		}
		return q.Options[c-1].Label, nil
	}
	if len(a.Choices) == 0 && text != "" {
		return text, nil
	}
	return "", errors.New("choose one answer for each Codex question")
}

func (b *codexBridge) startTurn(text string, steer bool, waiter chan codexWire) error {
	verb := "turn/start"
	params := map[string]any{"threadId": b.thread, "input": []any{map[string]string{"type": "text", "text": text}}}
	if steer {
		verb = "turn/steer"
		params["expectedTurnId"] = b.turn
	}
	if err := b.call(verb, params, waiter); err != nil {
		return err
	}
	b.busy = true
	b.saveState()
	return nil
}

func (b *codexBridge) removeQueued(count int) {
	b.queue = b.queue[count:]
	b.appendLine(map[string]any{"type": "queue-operation", "operation": "popAll"})
	for _, text := range b.queue {
		b.appendLine(map[string]any{"type": "queue-operation", "operation": "enqueue", "content": text})
	}
}

func (b *codexBridge) sendNextQueued() {
	if b.busy || b.queueWait != nil || len(b.queue) == 0 {
		return
	}
	if err := b.startTurn(b.queue[0], false, nil); err != nil {
		b.err = err.Error()
		return
	}
	b.removeQueued(1)
}

func codexControl(ctx context.Context, name string, a codexAction, reply any) error {
	if !isCodex(name) || !validName(name) {
		return errors.New("unknown Codex session")
	}
	path, err := os.ReadFile(codexSocketRef(name))
	if err != nil {
		return errors.New("open the Codex terminal to use this session")
	}
	tr := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", string(path))
	}}
	defer tr.CloseIdleConnections()
	data, _ := json.Marshal(a)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/action", bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Transport: tr, Timeout: 12 * time.Second}
	if a.Kind == "side" {
		tr.ResponseHeaderTimeout = client.Timeout
		client.Timeout = 0 // The side question has its own deadline after headers arrive.
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("Codex was unavailable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var v struct{ Error string }
		if json.NewDecoder(resp.Body).Decode(&v) == nil && v.Error != "" {
			return errors.New(v.Error)
		}
		return fmt.Errorf("Codex returned %s", resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(reply)
}

func (s *server) handleCodexAction(w http.ResponseWriter, r *http.Request, name string, action codexAction) {
	if _, ok := s.liveSessionNamed(name); !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	if action.Kind == "send" || action.Kind == "answer" {
		defer lockScreen(name)()
	}
	if action.Kind == "answer" && strings.HasPrefix(action.Key, codexAsyncAskPrefix) {
		state := readStates()[name]
		if !state.CodexAsync {
			if err := answerLegacyCodexQuestion(r.Context(), name, state, action); err != nil {
				httpError(w, err, http.StatusConflict)
				return
			}
			writeJSON(w, map[string]bool{"ok": true})
			return
		}
	}
	if (action.Kind == "models" || action.Kind == "model" || action.Kind == "mode") && readStates()[name].CodexModel == "" {
		var err error
		var reply any = map[string]bool{"ok": true}
		if action.Kind == "models" {
			reply, err = legacyCodexModels(name, action.Model)
		} else {
			err = legacyCodexUpdate(name, action)
			if err == nil {
				legacyCodexSettings(name, action.ThreadID, &action)
			}
		}
		if err != nil {
			httpError(w, err, http.StatusConflict)
			return
		}
		writeJSON(w, reply)
		return
	}
	var reply json.RawMessage
	if err := codexControl(r.Context(), name, action, &reply); err != nil {
		if action.Kind == "send" && action.Now && strings.TrimSpace(action.Text) == "" && err.Error() == "write a message first" {
			err = errors.New("Reopen this Codex session to use Send now")
		}
		httpError(w, err, http.StatusConflict)
		return
	}
	s.forgetLive()
	writeJSON(w, reply)
}
