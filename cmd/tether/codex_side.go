// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/codex_side.go

package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type codexSide struct {
	answer string
	turn   string
	done   chan error
}

func (b *codexBridge) sideQuestion(ctx context.Context, question string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, sideWait)
	defer cancel()
	b.mu.Lock()
	parent, settings := b.thread, b.settings
	b.mu.Unlock()
	if parent == "" {
		return "", errors.New("open the terminal to finish starting Codex")
	}
	params := map[string]any{
		"threadId": parent, "ephemeral": true, "excludeTurns": true,
		"sandbox": "read-only", "approvalPolicy": "never",
	}
	if settings.Model != "" {
		params["model"] = settings.Model
	}
	if settings.ModelProvider != "" {
		params["modelProvider"] = settings.ModelProvider
	}
	var fork struct{ Thread codexThread }
	if err := b.sideCall("thread/fork", params, &fork); err != nil {
		return "", err
	}
	child := fork.Thread.ID
	if child == "" || child == parent || !fork.Thread.Ephemeral {
		return "", errors.New("Codex did not create a temporary side thread")
	}
	side := &codexSide{done: make(chan error, 1)}
	b.mu.Lock()
	if b.sides == nil {
		b.sides = make(map[string]*codexSide)
	}
	b.sides[child] = side
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if side.turn != "" {
			b.call("turn/interrupt", map[string]string{"threadId": child, "turnId": side.turn}, nil)
		}
		b.call("thread/unsubscribe", map[string]string{"threadId": child}, nil)
		delete(b.sides, child)
	}()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	params = map[string]any{
		"threadId": child,
		"input":    []map[string]string{{"type": "text", "text": "Answer this side question briefly using the conversation so far. Do not use tools or carry out changes.\n\n" + question}},
	}
	if settings.Effort != "" {
		params["effort"] = settings.Effort
	}
	var started struct{ Turn struct{ ID string } }
	if err := b.sideCall("turn/start", params, &started); err != nil {
		return "", err
	}
	b.mu.Lock()
	if len(side.done) == 0 {
		side.turn = started.Turn.ID
	}
	b.mu.Unlock()
	select {
	case err := <-side.done:
		b.mu.Lock()
		defer b.mu.Unlock()
		return side.answer, err
	case <-ctx.Done():
		return "", ctx.Err()
	case <-b.ctx.Done():
		return "", errors.New("Codex exited")
	}
}

func (b *codexBridge) sideCall(method string, params map[string]any, result any) error {
	// Collect the RPC result even on browser disconnect so we can clean up the created thread/turn.
	ctx, cancel := context.WithTimeout(b.ctx, 12*time.Second)
	defer cancel()
	waiter := make(chan codexWire, 1)
	b.mu.Lock()
	err := b.call(method, params, waiter)
	b.mu.Unlock()
	if err != nil {
		return err
	}
	select {
	case m := <-waiter:
		if m.Error != nil {
			return errors.New(m.Error.Message)
		}
		return json.Unmarshal(m.Result, result)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Side replies belong to the popup, so keep their events out of the main chat and terminal.
func (b *codexBridge) observeSide(m codexWire) bool {
	if len(b.sides) == 0 || m.Method == "" {
		return false
	}
	var event struct {
		ThreadID string
		Item     codexItem
		Turn     struct {
			ID, Status string
			Error      *struct{ Message string }
		}
	}
	if json.Unmarshal(m.Params, &event) != nil {
		return false
	}
	side := b.sides[event.ThreadID]
	if side == nil {
		return false
	}
	switch m.Method {
	case "turn/started":
		side.turn = event.Turn.ID
	case "item/completed":
		if event.Item.Type == "agentMessage" && strings.TrimSpace(event.Item.Text) != "" {
			side.answer = event.Item.Text
		}
	case "turn/completed":
		side.turn = ""
		var err error
		switch {
		case event.Turn.Error != nil:
			err = errors.New(event.Turn.Error.Message)
		case event.Turn.Status != "completed":
			err = errors.New("Codex did not finish the side question")
		case side.answer == "":
			err = errors.New("Codex returned no side answer")
		}
		select {
		case side.done <- err:
		default:
		}
	}
	return true
}
