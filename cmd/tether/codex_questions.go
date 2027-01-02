// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/codex_questions.go

package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

const codexAsyncQuestion = "request_user_input_async"
const codexAsyncAskPrefix = "codex-async:"
const codexReplyStart = "<send_user_message_question_reply>\n"
const codexReplyEnd = "\n</send_user_message_question_reply>"

type codexAsyncReply struct {
	Answer         string `json:"answer"`
	Question       string `json:"question"`
	QuestionItemID string `json:"questionItemId"`
}

func codexQuestionCard(item codexItem) ChatEvent {
	ask := ChatEvent{K: "ask", ID: codexAsyncAskPrefix + item.ID, Async: true}
	for _, question := range item.Questions {
		q := Question{Question: question.Title, Options: make([]QuestionOption, 0, len(question.Options))}
		for _, label := range question.Options {
			q.Options = append(q.Options, QuestionOption{Label: label})
		}
		ask.Questions = append(ask.Questions, q)
	}
	return ask
}

func (b *codexBridge) recordAsyncQuestion(item codexItem) {
	ask := codexQuestionCard(item)
	if b.asyncAsks == nil {
		b.asyncAsks = make(map[string]ChatEvent)
	}
	b.asyncAsks[ask.ID] = ask
	b.recordQuestion(ask)
}

func (b *codexBridge) restoreAsyncQuestions() {
	var offset int64
	for {
		events, next, err := readChat(codexLogPath(b.thread), offset)
		if err != nil || next <= offset {
			return
		}
		for _, event := range events {
			if !strings.HasPrefix(event.ID, codexAsyncAskPrefix) {
				continue
			}
			switch {
			case event.K == "ask" && event.Async:
				if b.asyncAsks == nil {
					b.asyncAsks = make(map[string]ChatEvent)
				}
				b.asyncAsks[event.ID] = event
			case event.K == "result":
				delete(b.asyncAsks, event.ID)
			}
		}
		offset = next
	}
}

func parseCodexAsyncReplies(text string) []codexAsyncReply {
	data, ok := strings.CutPrefix(text, codexReplyStart)
	if !ok {
		return nil
	}
	data, ok = strings.CutSuffix(data, codexReplyEnd)
	var replies []codexAsyncReply
	if !ok || json.Unmarshal([]byte(data), &replies) != nil {
		return nil
	}
	return replies
}

func (reply codexAsyncReply) target() (string, int, bool) {
	var id []json.RawMessage
	var kind, item string
	var index int
	if json.Unmarshal([]byte(reply.QuestionItemID), &id) != nil || len(id) != 3 ||
		json.Unmarshal(id[0], &kind) != nil || kind != codexAsyncQuestion ||
		json.Unmarshal(id[1], &item) != nil || json.Unmarshal(id[2], &index) != nil {
		return "", 0, false
	}
	return codexAsyncAskPrefix + item, index, item != "" && index >= 0
}

func (b *codexBridge) answerAsyncQuestion(a codexAction, waiter chan codexWire) (bool, error) {
	ask, exists := b.asyncAsks[a.Key]
	if !exists {
		return false, errors.New("that Codex question is no longer waiting")
	}
	for _, pending := range b.asyncReplies {
		if _, ok := pending[a.Key]; ok {
			return false, errors.New("that Codex answer is already being sent")
		}
	}
	if b.busy && b.turn == "" {
		return false, errors.New("Codex is starting a turn. Try submitting again in a moment")
	}
	reply, err := codexQuestionReply(ask, a.Answers)
	if err != nil {
		return false, err
	}
	return true, b.startTurn(reply, b.busy, waiter)
}

func codexQuestionReply(ask ChatEvent, answers []Answer) (string, error) {
	if len(answers) != len(ask.Questions) {
		return "", errors.New("answer every question")
	}
	replies := make([]codexAsyncReply, len(answers))
	for i, answer := range answers {
		q := ask.Questions[i]
		text, err := codexChoice(q, answer)
		if err != nil {
			return "", err
		}
		itemID, _ := json.Marshal([]any{codexAsyncQuestion, strings.TrimPrefix(ask.ID, codexAsyncAskPrefix), i})
		replies[i] = codexAsyncReply{Answer: text, Question: q.Question, QuestionItemID: string(itemID)}
	}
	data, err := json.Marshal(replies)
	if err != nil {
		return "", err
	}
	return codexReplyStart + string(data) + codexReplyEnd, nil
}

// Codex uses ordinary turn input for these replies in both the terminal and chat.
func (b *codexBridge) trackAsyncReply(method, rpcID string, raw json.RawMessage) {
	if len(b.asyncAsks) == 0 || (method != "turn/start" && method != "turn/steer") {
		return
	}
	var args struct {
		ThreadID string
		Input    []struct{ Type, Text string }
	}
	if json.Unmarshal(raw, &args) != nil || args.ThreadID != b.thread {
		return
	}
	for _, input := range args.Input {
		if input.Type != "text" {
			continue
		}
		for _, reply := range parseCodexAsyncReplies(input.Text) {
			key, index, ok := reply.target()
			if !ok {
				continue
			}
			questions := b.asyncAsks[key].Questions
			if index >= len(questions) || questions[index].Question != reply.Question {
				continue
			}
			if b.asyncReplies == nil {
				b.asyncReplies = make(map[string]map[string][]string)
			}
			if b.asyncReplies[rpcID] == nil {
				b.asyncReplies[rpcID] = make(map[string][]string)
			}
			b.asyncReplies[rpcID][key] = append(b.asyncReplies[rpcID][key], reply.Answer)
		}
	}
}

func (b *codexBridge) finishAsyncReplies(rpcID string, accepted bool) {
	answers := b.asyncReplies[rpcID]
	delete(b.asyncReplies, rpcID)
	if !accepted {
		if len(answers) > 0 && b.busy && b.turn == "" {
			b.busy = false
			b.saveState()
		}
		return
	}
	for key, choices := range answers {
		if _, pending := b.asyncAsks[key]; pending {
			delete(b.asyncAsks, key)
			b.finishQuestion(key, strings.Join(choices, ", "))
		}
	}
}

// Existing panes keep their original bridge when the web server is upgraded.
// Recover the live question from Codex's rollout and use that bridge's Send now RPC.
func legacyCodexQuestion(name string, state HookState) *ChatEvent {
	if state.CodexPrompt != nil || state.CodexAsk != nil {
		return nil
	}
	r := codexRollout(name, state.SessionID)
	r.mu.Lock()
	ask, answered := r.ask, r.answered
	r.mu.Unlock()
	if ask.ID == "" || ask.ID == answered {
		return nil
	}
	for _, line := range paneLines(name) {
		if strings.TrimSpace(line) == "shift+← to answer" || strings.HasSuffix(strings.TrimSpace(line), "shift+→ main prompt") {
			return &ask
		}
	}
	return nil
}

func answerLegacyCodexQuestion(ctx context.Context, name string, state HookState, action codexAction) error {
	ask := legacyCodexQuestion(name, state)
	if ask == nil || ask.ID != action.Key {
		return errors.New("that Codex question is no longer waiting")
	}
	reply, err := codexQuestionReply(*ask, action.Answers)
	if err != nil {
		return err
	}
	// Old bridges merge Send now with their message queue. The question
	// protocol needs the entire input to be exactly the reply envelope.
	var queued bool
	for offset := int64(0); ; {
		events, next, err := readChat(state.Transcript, offset)
		if err != nil {
			return err
		}
		for _, event := range events {
			switch event.K {
			case "queued":
				queued = true
			case "unqueued":
				queued = false
			}
		}
		if next <= offset {
			break
		}
		offset = next
	}
	if queued {
		return errors.New("Clear the Codex message queue before answering this question")
	}
	var response json.RawMessage
	if err := codexControl(ctx, name, codexAction{Kind: "send", Now: true, Text: reply}, &response); err != nil {
		return err
	}
	r := codexRollout(name, state.SessionID)
	r.mu.Lock()
	r.answered = ask.ID
	r.mu.Unlock()
	return nil
}
