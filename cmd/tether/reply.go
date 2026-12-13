// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/reply.go

package main

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Buttons on "needs you" alerts. Each is an ntfy http action: tapping it makes the phone's ntfy app
// post a signed reply to a private reply topic on the ntfy server (with a token that can only
// write there), and `tether serve` reads that topic over its own outbound connection. Nothing ever
// connects to tether. A reply names the session, the tool call waiting and the option; it is acted
// on only if its signature checks out and that same call is still waiting with that same option.

func replyKeyPath() string { return filepath.Join(stateDir(), "reply.key") }

// replyKey is the HMAC key replies are signed with, made on first use; it never leaves this machine.
func replyKey() ([]byte, error) {
	if k, err := os.ReadFile(replyKeyPath()); err == nil && len(k) == 32 {
		return k, nil
	}
	k := make([]byte, 32)
	rand.Read(k)
	os.MkdirAll(stateDir(), 0o700)
	f, err := os.OpenFile(replyKeyPath(), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil { // made by another process meanwhile
		if k, err := os.ReadFile(replyKeyPath()); err == nil && len(k) == 32 {
			return k, nil
		}
		return nil, errors.New("no reply key")
	}
	defer f.Close()
	if _, err := f.Write(k); err != nil {
		return nil, err
	}
	return k, nil
}

func labelHash(label string) string {
	h := sha256.Sum256([]byte(label))
	return hex.EncodeToString(h[:4])
}

func replySig(key []byte, msg string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(msg))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:16])
}

// signReply builds a reply: kind is "a" (a question option) or "p" (a menu option on screen).
func signReply(key []byte, kind, name, id string, n int, label string) string {
	msg := fmt.Sprintf("t1.%s.%s.%s.%d.%s", kind, name, id, n, labelHash(label))
	return msg + "." + replySig(key, msg)
}

type reply struct {
	kind, name, id, hash string
	n                    int
}

func parseReply(key []byte, s string) (reply, error) {
	f := strings.Split(strings.TrimSpace(s), ".")
	if len(f) != 7 || f[0] != "t1" || (f[1] != "a" && f[1] != "p") {
		return reply{}, errors.New("not a reply")
	}
	msg := strings.Join(f[:6], ".")
	if !hmac.Equal([]byte(replySig(key, msg)), []byte(f[6])) {
		return reply{}, errors.New("bad signature")
	}
	n, err := strconv.Atoi(f[4])
	if err != nil || n < 1 || !validName(f[2]) {
		return reply{}, errors.New("bad reply")
	}
	return reply{kind: f[1], name: f[2], id: f[3], n: n, hash: f[5]}, nil
}

// pushActions are the buttons for a session's "needs you" alert: up to two options of a single
// question plus one that opens the session to type an answer, or Approve / Always / Deny for a
// permission prompt or plan approval on screen. None when no reply topic is set up.
func pushActions(cfg map[string]string, name string) []map[string]any {
	if cfg["NTFY_REPLY_TOPIC"] == "" || cfg["NTFY_REPLY_TOKEN"] == "" {
		return nil
	}
	key, err := replyKey()
	if err != nil {
		return nil
	}
	button := func(label, body string) map[string]any {
		return map[string]any{
			"action": "http", "label": label, "method": "POST", "clear": true, "body": body,
			"url":     strings.TrimRight(cfg["NTFY_URL"], "/") + "/" + cfg["NTFY_REPLY_TOPIC"],
			"headers": map[string]string{"Authorization": "Bearer " + cfg["NTFY_REPLY_TOKEN"]},
		}
	}
	// the hook fires as the prompt appears: give the transcript and the pane a moment to show it
	for range 10 {
		path, ok := sessionTranscript(name)
		if !ok {
			return nil
		}
		if ask, ok := pendingAsk(path); ok {
			if len(ask.Questions) != 1 || ask.Questions[0].MultiSelect {
				return nil // several questions or several picks: answer them in the session
			}
			var acts []map[string]any
			opts := ask.Questions[0].Options
			for i, o := range opts[:min(2, len(opts))] {
				acts = append(acts, button(clip(o.Label, 30), signReply(key, "a", name, ask.ID, i+1, o.Label)))
			}
			if cfg["TETHER_URL"] != "" {
				label := "Other…"
				if len(opts) > 2 {
					label = "More…"
				}
				acts = append(acts, map[string]any{"action": "view", "label": label, "url": strings.TrimRight(cfg["TETHER_URL"], "/") + "/#/s/" + name})
			}
			return acts
		}
		id, waiting := pendingTool(path)
		if p, ok := panePrompt(name); ok && waiting && !p.trust {
			var yes, always, no []map[string]any
			for i, o := range p.Options {
				l := strings.ReplaceAll(strings.ToLower(o.Label), "’", "'") // Claude Code writes "don’t"
				switch {
				case strings.Contains(l, "don't ask again") && always == nil:
					always = append(always, button("Always", signReply(key, "p", name, id, i+1, o.Label)))
				case strings.HasPrefix(l, "yes") && yes == nil:
					yes = append(yes, button("Approve", signReply(key, "p", name, id, i+1, o.Label)))
				case strings.HasPrefix(l, "no") && no == nil:
					no = append(no, button("Deny", signReply(key, "p", name, id, i+1, o.Label)))
				}
			}
			return append(append(yes, always...), no...)
		}
		time.Sleep(300 * time.Millisecond)
	}
	return nil
}

// publish posts one message to ntfy as JSON, so labels and bodies need no header escaping.
func publish(cfg map[string]string, msg map[string]any) {
	msg["topic"] = cfg["NTFY_TOPIC"]
	data, _ := json.Marshal(msg)
	req, err := http.NewRequest("POST", strings.TrimRight(cfg["NTFY_URL"], "/"), strings.NewReader(string(data)))
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", pushUA)
	req.Header.Set("Content-Type", "application/json")
	if cfg["NTFY_TOKEN"] != "" {
		req.Header.Set("Authorization", "Bearer "+cfg["NTFY_TOKEN"])
	}
	client := &http.Client{Timeout: 15 * time.Second}
	if resp, err := client.Do(req); err == nil {
		resp.Body.Close()
	}
}

// watchReplies follows the reply topic for as long as the server runs, reconnecting after errors.
func (s *server) watchReplies(ctx context.Context) {
	since := "10m" // taps made while tether restarted; stale ones fail the checks anyway
	used := map[string]bool{}
	var mu sync.Mutex
	for ctx.Err() == nil {
		cfg := pushConfig()
		if cfg != nil && cfg["NTFY_REPLY_TOPIC"] != "" {
			since = s.readReplies(ctx, cfg, since, func(body string) {
				mu.Lock()
				dup := used[body]
				used[body] = true
				mu.Unlock()
				if !dup {
					s.actOnReply(cfg, body)
				}
			})
		}
		select {
		case <-ctx.Done():
		case <-time.After(15 * time.Second):
		}
	}
}

// readReplies streams the reply topic until the connection drops, and returns the id to resume from.
func (s *server) readReplies(ctx context.Context, cfg map[string]string, since string, handle func(string)) string {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	u := strings.TrimRight(cfg["NTFY_URL"], "/") + "/" + cfg["NTFY_REPLY_TOPIC"] + "/json?since=" + url.QueryEscape(since)
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return since
	}
	req.Header.Set("User-Agent", pushUA)
	if cfg["NTFY_TOKEN"] != "" {
		req.Header.Set("Authorization", "Bearer "+cfg["NTFY_TOKEN"])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return since
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return since
	}
	// ntfy sends a keepalive every 45s; a silent connection is a dead one
	idle := time.AfterFunc(2*time.Minute, cancel)
	defer idle.Stop()
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		idle.Reset(2 * time.Minute)
		var ev struct {
			ID      string `json:"id"`
			Event   string `json:"event"`
			Message string `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		if ev.Event == "message" {
			since = ev.ID
			go handle(ev.Message)
		}
	}
	return since
}

// actOnReply checks a reply and answers the prompt it names, then sends a quiet alert saying
// whether it went through, since the phone gives no sign of its own.
func (s *server) actOnReply(cfg map[string]string, body string) {
	key, err := replyKey()
	if err != nil {
		return
	}
	r, err := parseReply(key, body)
	if err != nil {
		return // junk or forged: say nothing
	}
	label, err := s.answerReply(r)
	msg := map[string]any{"priority": 2, "tags": []string{"robot"}}
	if err != nil {
		msg["title"], msg["message"] = r.name+": not sent", err.Error()
	} else {
		msg["title"], msg["message"] = r.name+": answered", label
	}
	publish(cfg, msg)
}

var errStale = errors.New("that prompt is no longer waiting")

// answerReply answers the prompt a checked reply names, if that prompt is still the one waiting.
func (s *server) answerReply(r reply) (string, error) {
	if _, ok := s.liveSessionNamed(r.name); !ok {
		return "", errors.New("the session is gone")
	}
	path, ok := sessionTranscript(r.name)
	if !ok {
		return "", errStale
	}
	if r.kind == "a" {
		ask, ok := pendingAsk(path)
		if !ok || ask.ID != r.id || len(ask.Questions) != 1 || r.n > len(ask.Questions[0].Options) {
			return "", errStale
		}
		label := ask.Questions[0].Options[r.n-1].Label
		if labelHash(label) != r.hash {
			return "", errStale
		}
		keys, err := answerKeys(ask.Questions, []Answer{{Choices: []int{r.n}}})
		if err != nil {
			return "", err
		}
		return label, s.answerAsk(r.name, path, ask.ID, keys)
	}
	id, waiting := pendingTool(path)
	p, ok := panePrompt(r.name)
	if !waiting || id != r.id || !ok || p.trust || r.n > len(p.Options) || labelHash(p.Options[r.n-1].Label) != r.hash {
		return "", errStale
	}
	return p.Options[r.n-1].Label, s.pickOption(r.name, p, r.n)
}
