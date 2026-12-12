// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/explain.go

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// The "What does this do?" button on an approval card: Claude Haiku explains the tool call in a
// sentence or two. It runs as a throwaway `claude -p` with no tools, hooks, MCP servers or saved
// session, so it uses the normal Claude login and leaves nothing behind.

const (
	explainTimeout  = 30 * time.Second
	explainInputMax = 8000 // bytes of the tool input sent; a Write of a whole file is cut
	explainCacheMax = 500
	explainPrompt   = "You explain a tool call that Claude Code is asking permission to run, to the person deciding whether to approve it. " +
		"In one or two plain sentences, say what it does and what it changes or touches. Mention any real risk (deleting data, rewriting history, " +
		"sending data out, running code from the internet). No preamble, no markdown headings, no advice to approve or deny."
)

var explainCache = struct {
	sync.Mutex
	m map[[32]byte]string
}{m: map[[32]byte]string{}}

// toolCall finds the tool_use block with this id in a transcript.
func toolCall(path, id string) (name string, input json.RawMessage, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	needle := []byte(`"` + id + `"`)
	r := bufio.NewReaderSize(f, 1<<16)
	for {
		line, rerr := r.ReadBytes('\n')
		if bytes.Contains(line, needle) {
			var l struct {
				Message struct {
					Content json.RawMessage `json:"content"`
				} `json:"message"`
			}
			var blocks []struct {
				Type  string          `json:"type"`
				ID    string          `json:"id"`
				Name  string          `json:"name"`
				Input json.RawMessage `json:"input"`
			}
			if json.Unmarshal(line, &l) == nil && json.Unmarshal(l.Message.Content, &blocks) == nil {
				for _, b := range blocks {
					if b.Type == "tool_use" && b.ID == id {
						return b.Name, b.Input, nil
					}
				}
			}
		}
		if rerr == io.EOF {
			return "", nil, errors.New("tool call not found")
		}
		if rerr != nil {
			return "", nil, rerr
		}
	}
}

// explainTool asks Haiku what a tool call does, from the cache when the same call was explained before.
func explainTool(ctx context.Context, name string, input json.RawMessage, cwd string) (string, error) {
	in := string(input)
	if len(in) > explainInputMax {
		in = in[:explainInputMax] + " …(cut)"
	}
	msg := fmt.Sprintf("Tool: %s\nWorking directory: %s\nInput: %s", name, cwd, in)
	key := sha256.Sum256([]byte(msg))
	explainCache.Lock()
	text, ok := explainCache.m[key]
	explainCache.Unlock()
	if ok {
		return text, nil
	}
	claude, err := claudePath()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, explainTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, claude, "-p", "--model", "haiku", "--no-session-persistence", "--setting-sources", "",
		"--strict-mcp-config", "--tools", "", "--system-prompt", explainPrompt, msg)
	cmd.Dir = os.TempDir() // no project CLAUDE.md
	cmd.Env = cleanEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() == context.DeadlineExceeded {
		return "", errors.New("Haiku took too long")
	}
	if err != nil {
		if s := strings.TrimSpace(stderr.String() + string(out)); s != "" {
			return "", errors.New(clip(s, 200))
		}
		return "", err
	}
	text = strings.TrimSpace(string(out))
	if text == "" {
		return "", errors.New("no answer from Haiku")
	}
	explainCache.Lock()
	if len(explainCache.m) >= explainCacheMax {
		clear(explainCache.m)
	}
	explainCache.m[key] = text
	explainCache.Unlock()
	return text, nil
}

func (s *server) handleExplain(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		ID   string `json:"id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	l, ok := s.liveSessionNamed(req.Name)
	if !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	path, ok := sessionTranscript(l.Name)
	if !ok || req.ID == "" {
		httpError(w, errors.New("tool call not found"), http.StatusNotFound)
		return
	}
	name, input, err := toolCall(path, req.ID)
	if err != nil {
		httpError(w, err, http.StatusNotFound)
		return
	}
	text, err := explainTool(r.Context(), name, input, l.Cwd)
	if err != nil {
		httpError(w, err, http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]string{"text": text})
}
