// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/login.go

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Signing Claude Code back in from the web UI. When its login expires, a turn ends with a synthetic
// reply marked "authentication_failed" ("Login expired · Please run /login"). The chat then offers a
// sign-in card: it types /login into the session, Claude Code's "Select login method" menu shows as
// an ordinary prompt card, and its sign-in screen (a link, then "Paste code here") becomes a link
// to open and a box for the code, which is typed back into the session. One sign-in covers every
// session, since they share Claude Code's credentials.

const loginMenuQuestion = "Select login method:"

var loginURLRe = regexp.MustCompile(`https://\S+/oauth/authorize\S*`)

// loginNeeded reports whether the transcript's latest turn ended on Claude Code's expired-login error.
func loginNeeded(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	const tail = 64 << 10
	if info, err := f.Stat(); err == nil && info.Size() > tail {
		f.Seek(info.Size()-tail, io.SeekStart)
	}
	data, _ := io.ReadAll(f)
	lines := bytes.Split(data, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		var e struct {
			Type    string `json:"type"`
			Error   string `json:"error"`
			Sidechn bool   `json:"isSidechain"`
		}
		if json.Unmarshal(lines[i], &e) != nil || e.Sidechn || (e.Type != "user" && e.Type != "assistant") {
			continue
		}
		return e.Type == "assistant" && e.Error == "authentication_failed"
	}
	return false
}

// loginWarning is how long before Claude Code's login runs out the page starts saying so, and
// loginAlert how long before one phone alert goes out.
const (
	loginWarning = 5 * 24 * time.Hour
	loginAlert   = 24 * time.Hour
)

// loginExpiry is when Claude Code's login runs out and needs a new sign-in, or the zero time when
// its credentials file doesn't say (on macOS they're in the Keychain).
func loginExpiry() time.Time {
	data, err := os.ReadFile(filepath.Join(filepath.Dir(claudeSettingsPath()), ".credentials.json"))
	if err != nil {
		return time.Time{}
	}
	var c struct {
		OAuth struct {
			Expires int64 `json:"refreshTokenExpiresAt"`
		} `json:"claudeAiOauth"`
	}
	if json.Unmarshal(data, &c) != nil || c.OAuth.Expires == 0 {
		return time.Time{}
	}
	return time.UnixMilli(c.OAuth.Expires)
}

// loginExpiring is loginExpiry in milliseconds once the login has less than within left, or 0.
func loginExpiring(within time.Duration) int64 {
	if at := loginExpiry(); time.Until(at) > 0 && time.Until(at) <= within {
		return at.UnixMilli()
	}
	return 0
}

// watchLogin sends one phone alert when Claude Code's login is about to run out. The login it was
// sent for is kept on disk, so a restart doesn't send it again.
func watchLogin(ctx context.Context) {
	tick := time.NewTicker(10 * time.Minute)
	defer tick.Stop()
	for {
		alertLogin()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func alertLogin() {
	at, cfg := loginExpiring(loginAlert), pushConfig()
	if at == 0 || !pushWanted(pushLogin) {
		return
	}
	sent := filepath.Join(stateDir(), "login-alerted")
	id := strconv.FormatInt(at, 10)
	if data, _ := os.ReadFile(sent); string(data) == id {
		return
	}
	msg := pushMsg(cfg, pushLogin, "", "Claude login expires soon", "It runs out in "+hoursLeft(time.Until(time.UnixMilli(at)))+". Open Tether and tap Sign in to renew it.")
	if err := publish(cfg, msg); err != nil {
		log.Printf("login expiry alert: %v", err)
		return // tried again on the next tick
	}
	if err := writeAtomic(sent, []byte(id)); err != nil {
		log.Printf("login expiry alert: %v", err)
	}
}

func hoursLeft(d time.Duration) string {
	switch h := int(d.Round(time.Hour).Hours()); h {
	case 0:
		return "less than an hour"
	case 1:
		return "1 hour"
	default:
		return strconv.Itoa(h) + " hours"
	}
}

// loginScreen is what Claude Code's /login shows at the bottom of the pane: the sign-in link with
// the box for the code, the method menu, or the result of a code.
type loginScreen struct {
	URL    string  `json:"url,omitempty"`   // the sign-in link, while it waits for the code
	Error  string  `json:"error,omitempty"` // "That code wasn't accepted…", with Enter to retry
	Menu   *Prompt `json:"-"`
	Signed bool    `json:"-"` // "Login successful."
}

// addLogin puts Claude Code's sign-in on a chat response: its screen while /login runs, or the
// offer to sign in when the last turn failed on an expired login. It reports whether it did.
func addLogin(resp map[string]any, name, path string) bool {
	if isQwen(name) {
		return false
	}
	if sc, ok := readLoginScreen(name); ok && !sc.Signed {
		resp["state"] = "waiting"
		if sc.Menu != nil {
			resp["prompt"] = *sc.Menu
		} else {
			resp["login"] = sc
		}
		return true
	}
	if path != "" && loginNeeded(path) {
		resp["state"], resp["login"] = "waiting", loginScreen{}
		return true
	}
	return false
}

// readLoginScreen reads the pane, joining wrapped lines so a long link stays whole.
func readLoginScreen(name string) (loginScreen, bool) {
	out, err := tmux("capture-pane", "-p", "-J", "-t", "="+name+":")
	if err != nil {
		return loginScreen{}, false
	}
	return parseLoginScreen(strings.Split(strings.TrimRight(out, "\n"), "\n"))
}

func parseLoginScreen(lines []string) (loginScreen, bool) {
	// only the bottom of the screen counts, so the same words in the conversation above can't fake it
	var tail []string
	for i := len(lines) - 1; i >= 0 && len(tail) < 14; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			tail = append([]string{t}, tail...)
		}
	}
	has := func(prefix string) bool {
		for _, t := range tail {
			if strings.HasPrefix(t, prefix) {
				return true
			}
		}
		return false
	}
	if has("Paste code here") {
		for _, t := range tail {
			if u := loginURLRe.FindString(t); u != "" {
				return loginScreen{URL: u}, true
			}
		}
		return loginScreen{}, false
	}
	if has(loginMenuQuestion) {
		if p, ok := parsePrompt(lines); ok && p.Question == loginMenuQuestion {
			p.Title = "Sign in to Claude" // its own title has no rule above it to be found by
			return loginScreen{Menu: &p}, true
		}
	}
	for i, t := range tail {
		if after, ok := strings.CutPrefix(t, "✘ OAuth error:"); ok {
			msg := strings.TrimSpace(after)
			for _, more := range tail[i+1:] { // the message wraps onto the lines under it
				if strings.HasPrefix(more, "Press Enter") || strings.HasPrefix(more, "esc to") {
					break
				}
				msg += " " + more
			}
			return loginScreen{Error: msg}, true
		}
	}
	if has("Login successful") {
		return loginScreen{Signed: true}, true
	}
	return loginScreen{}, false
}

// handleClaudeLogin starts Claude Code's /login in the session and waits for its method menu or
// sign-in link to show; the chat poll picks either up from there.
func (s *server) handleClaudeLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if _, ok := s.hookSessionNamed(req.Name); !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	if sc, ok := readLoginScreen(req.Name); ok && (sc.URL != "" || sc.Menu != nil) {
		writeJSON(w, map[string]bool{"ok": true}) // already on it
		return
	}
	if err := sendText(req.Name, "/login", false); err != nil {
		httpError(w, err, http.StatusBadGateway)
		return
	}
	if !waitCleared(8*time.Second, func() bool { sc, ok := readLoginScreen(req.Name); return ok && (sc.URL != "" || sc.Menu != nil) }) {
		httpError(w, errors.New("claude code didn't open its sign-in: open the terminal and run /login"), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// handleClaudeLoginCode types the code from the sign-in page into Claude Code's "Paste code here"
// box and reports how it went.
func (s *server) handleClaudeLoginCode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		Code string `json:"code"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if _, ok := s.hookSessionNamed(req.Name); !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	code := strings.TrimSpace(req.Code)
	if code == "" || len(code) > 512 || strings.ContainsAny(code, "\r\n\t ") {
		httpError(w, errors.New("paste the code from the sign-in page"), http.StatusBadRequest)
		return
	}
	if sc, ok := readLoginScreen(req.Name); !ok || sc.URL == "" {
		httpError(w, errors.New("claude code isn't waiting for a code anymore"), http.StatusConflict)
		return
	}
	if err := sendKeys(req.Name, []string{"lit:" + code, "Enter"}); err != nil {
		httpError(w, err, http.StatusBadGateway)
		return
	}
	var sc loginScreen
	waitCleared(20*time.Second, func() bool {
		sc, _ = readLoginScreen(req.Name)
		return sc.Signed || sc.Error != "" // the code is checked with Anthropic first, which takes a moment
	})
	switch {
	case sc.URL != "":
		httpError(w, errors.New("claude code is still checking the code: open the terminal to see it"), http.StatusGatewayTimeout)
	case sc.Error != "":
		sendKeys(req.Name, []string{"Enter"}) // retry: Claude Code shows a fresh sign-in link
		httpError(w, errors.New(sc.Error), http.StatusBadRequest)
	default:
		if sc.Signed {
			sendKeys(req.Name, []string{"Enter"}) // past "Login successful" back to the prompt
		}
		startUnpush(req.Name) // its "sign in" alert is old news
		writeJSON(w, map[string]bool{"ok": true})
	}
}
