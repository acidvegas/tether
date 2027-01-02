// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/settings.go

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The settings page's server side: the voice, transcription and ntfy servers, kept in the same .env
// files that can be written by hand, and the setup checks with the Claude Code hooks. Keys are
// never sent to the page, only whether one is saved, and with a PIN set every change or test asks for it.

// envGroup is one server's .env file. addr is where its secrets are sent: they never follow a change of it.
type envGroup struct {
	path    func() string
	keys    []string
	secrets []string
	addr    func(cfg map[string]string) string
	check   func(cfg map[string]string) error
}

func sessionsConfigPath() string {
	return filepath.Join(filepath.Dir(pushConfigPath()), "sessions.env")
}

var envGroups = map[string]envGroup{
	"sessions": {sessionsConfigPath, []string{"DEFAULT_AGENT"}, nil, nil,
		func(cfg map[string]string) error {
			switch cfg["DEFAULT_AGENT"] {
			case "", "claude", "qwen", "codex":
				return nil
			}
			return errors.New("unknown default agent")
		}},
	"tts": {ttsConfigPath, []string{"TTS_PROVIDER", "TTS_URL", "TTS_KEY", "TTS_MODEL", "TTS_VOICE", "TTS_NAME"}, []string{"TTS_KEY"},
		func(cfg map[string]string) string {
			c := ttsDefaults(maps.Clone(cfg))
			return c["TTS_PROVIDER"] + " " + c["TTS_URL"]
		},
		func(cfg map[string]string) error {
			if p := cfg["TTS_PROVIDER"]; p != "" && p != "openai" && p != "elevenlabs" {
				return errors.New("unknown voice provider")
			}
			if cfg["TTS_VOICE"] == "" {
				return errors.New("enter a voice")
			}
			if cfg["TTS_URL"] == "" && cfg["TTS_KEY"] == "" {
				return errors.New("enter your API key")
			}
			return checkURL(cfg["TTS_URL"])
		}},
	"stt": {sttConfigPath, []string{"STT_URL", "STT_KEY", "STT_MODEL"}, []string{"STT_KEY"},
		func(cfg map[string]string) string { return sttDefaults(maps.Clone(cfg))["STT_URL"] },
		func(cfg map[string]string) error {
			if cfg["STT_URL"] == "" && cfg["STT_KEY"] == "" {
				return errors.New("enter a server address or an API key")
			}
			return checkURL(cfg["STT_URL"])
		}},
	"ntfy": {pushConfigPath, []string{"NTFY_URL", "NTFY_TOPIC", "NTFY_TOKEN", "TETHER_URL", "NTFY_REPLY_TOPIC", "NTFY_REPLY_TOKEN"}, []string{"NTFY_TOKEN", "NTFY_REPLY_TOKEN"},
		func(cfg map[string]string) string { return cfg["NTFY_URL"] },
		func(cfg map[string]string) error {
			if cfg["NTFY_URL"] == "" || cfg["NTFY_TOPIC"] == "" {
				return errors.New("enter a server address and a topic")
			}
			if (cfg["NTFY_REPLY_TOPIC"] == "") != (cfg["NTFY_REPLY_TOKEN"] == "") {
				return errors.New("answer buttons need both a reply topic and its token")
			}
			return errors.Join(checkURL(cfg["NTFY_URL"]), checkURL(cfg["TETHER_URL"]))
		}},
}

func checkURL(v string) error {
	if v == "" {
		return nil
	}
	if u, err := url.Parse(v); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%s isn't a web address: it should start with http:// or https://", clip(v, 80))
	}
	return nil
}

// readEnv reads a file of KEY=value lines, nil when there is none.
func readEnv(path string) map[string]string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	cfg := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if k, v, ok := envLine(sc.Text()); ok {
			cfg[k] = v
		}
	}
	return cfg
}

func envLine(line string) (k, v string, ok bool) {
	k, v, ok = strings.Cut(strings.TrimSpace(line), "=")
	return strings.TrimSpace(k), strings.Trim(strings.TrimSpace(v), `"'`), ok && !strings.HasPrefix(k, "#")
}

// editEnv sets values in the text of an .env file, dropping the empty ones, and leaves its comments
// and other lines as they are. New keys go at the end, in the order of keys.
func editEnv(text string, keys []string, values map[string]string) string {
	var out []string
	done := map[string]bool{}
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		if k, _, ok := envLine(line); ok {
			if v, set := values[k]; set {
				if v != "" && !done[k] {
					out = append(out, k+"="+v)
				}
				done[k] = true
				continue
			}
		}
		out = append(out, line)
	}
	for _, k := range keys {
		if values[k] != "" && !done[k] {
			out = append(out, k+"="+values[k])
		}
	}
	return strings.TrimLeft(strings.Join(out, "\n"), "\n") + "\n"
}

// merge is the saved settings with the page's values over them. A saved key the page didn't send is
// kept only while it still goes to the same server.
func (g envGroup) merge(values map[string]string) (map[string]string, error) {
	old := readEnv(g.path())
	if old == nil {
		old = map[string]string{}
	}
	next := maps.Clone(old)
	for k, v := range values {
		if !slices.Contains(g.keys, k) {
			return nil, errors.New("unknown setting")
		}
		if len(v) > 2000 || strings.ContainsFunc(v, func(r rune) bool { return r < ' ' || r == 0x7f }) || strings.Trim(v, `"' `) != v {
			return nil, errors.New("a value has quotes, spaces or line breaks around it: remove them")
		}
		next[k] = v
	}
	if g.addr != nil && g.addr(next) != g.addr(old) {
		for _, k := range g.secrets {
			if _, sent := values[k]; !sent && old[k] != "" {
				return nil, errors.New("the server changed, so the saved key wasn't used: enter the key for the new one, or clear it")
			}
		}
	}
	return next, nil
}

// saveFile replaces a file's text, following a symlink to the real file and keeping its mode.
func saveFile(path string, data []byte) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	info, statErr := os.Stat(path)
	if err := writeAtomic(path, data); err != nil {
		return err
	}
	if statErr == nil {
		return os.Chmod(path, info.Mode().Perm())
	}
	return nil
}

// pinOK checks the PIN sent with a change, when one is set. Being signed in isn't enough: a phone left
// unlocked could otherwise send your voice and alerts to another server.
func (s *server) pinOK(w http.ResponseWriter, pin string) bool {
	p := s.pin.current()
	if p == nil {
		return true
	}
	if len(p.Keys) > 0 { // a passkey used just now, see handleKeyLogin
		if proof, _ := base64.RawURLEncoding.DecodeString(pin); !unseal("proof", proof, proofLife) {
			httpError(w, errors.New("use your passkey again"), http.StatusForbidden)
			return false
		}
		return true
	}
	if err := s.pin.check(p, pin); err != nil {
		httpError(w, err, http.StatusForbidden) // not 401, which makes the page sign in again
		return false
	}
	return true
}

// handleSettings returns the saved server settings, with only the length of each saved key, for its dots.
func (s *server) handleSettings(w http.ResponseWriter, r *http.Request) {
	p := s.pin.current()
	out := map[string]any{"pin": p != nil, "key": p != nil && len(p.Keys) > 0}
	for name, g := range envGroups {
		cfg, values, set := readEnv(g.path()), map[string]string{}, map[string]int{}
		for _, k := range g.keys {
			if !slices.Contains(g.secrets, k) {
				values[k] = cfg[k]
			} else if cfg[k] != "" {
				set[k] = len(cfg[k])
			}
		}
		out[name] = map[string]any{"on": cfg != nil && g.check(cfg) == nil, "values": values, "set": set}
	}
	writeJSON(w, out)
}

type settingsChange struct {
	Group  string            `json:"group"`
	Values map[string]string `json:"values"`
	Remove bool              `json:"remove"`
	PIN    string            `json:"pin"`
	Audio  []byte            `json:"audio"` // a transcription test: what you said, as base64
	Ext    string            `json:"ext"`
}

// handleSaveSettings writes one server's settings, or removes its file.
func (s *server) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	var req settingsChange
	if !readJSON(w, r, &req) {
		return
	}
	g, ok := envGroups[req.Group]
	if !ok {
		httpError(w, errors.New("unknown setting"), http.StatusBadRequest)
		return
	}
	if !s.pinOK(w, req.PIN) {
		return
	}
	if req.Remove {
		if err := os.Remove(g.path()); err != nil && !os.IsNotExist(err) {
			httpError(w, err, http.StatusInternalServerError)
			return
		}
	} else {
		next, err := g.merge(req.Values)
		if err == nil {
			err = g.check(next)
		}
		if err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
		text, err := os.ReadFile(g.path())
		if err != nil && !os.IsNotExist(err) {
			httpError(w, err, http.StatusInternalServerError)
			return
		}
		if err := saveFile(g.path(), []byte(editEnv(string(text), g.keys, req.Values))); err != nil {
			httpError(w, err, http.StatusInternalServerError)
			return
		}
	}
	if stop := s.stopReplies.Load(); req.Group == "ntfy" && stop != nil {
		(*stop)() // it reconnects with the new settings
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// handleTestSettings tries a server with the page's values before they are saved: the voice says a
// line, which is sent back to play, transcription gets what you said, and ntfy an alert.
func (s *server) handleTestSettings(w http.ResponseWriter, r *http.Request) {
	var req settingsChange
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*sttMaxAudio)).Decode(&req); err != nil { // room for a recording
		httpError(w, errors.New("bad request"), http.StatusBadRequest)
		return
	}
	g, ok := envGroups[req.Group]
	if !ok || g.addr == nil {
		httpError(w, errors.New("unknown setting"), http.StatusBadRequest)
		return
	}
	if !s.pinOK(w, req.PIN) {
		return
	}
	cfg, err := g.merge(req.Values)
	if err == nil {
		err = g.check(cfg)
	}
	if err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	switch req.Group {
	case "tts":
		var audio []byte
		if audio, err = ttsFetch(r.Context(), ttsDefaults(cfg), "This is how I sound in car mode."); err == nil {
			w.Header().Set("Content-Type", "audio/mpeg")
			w.Write(audio)
			return
		}
	case "stt":
		if len(req.Audio) == 0 || !slices.Contains([]string{"mp4", "webm", "ogg"}, req.Ext) {
			httpError(w, errors.New("no recording to test with"), http.StatusBadRequest)
			return
		}
		var text string
		if text, err = transcribe(r.Context(), sttDefaults(cfg), req.Audio, req.Ext); err == nil {
			writeJSON(w, map[string]string{"text": text})
			return
		}
	case "ntfy":
		err = publish(cfg, map[string]any{"title": "Tether", "message": "Phone alerts work.", "tags": []string{"robot"}})
	}
	if err != nil {
		httpError(w, err, http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// handleVoices lists the voices of the ElevenLabs account whose key is on the page or saved. It needs
// no PIN: the key only goes to ElevenLabs, and only voice names come back.
func (s *server) handleVoices(w http.ResponseWriter, r *http.Request) {
	var req settingsChange
	if !readJSON(w, r, &req) {
		return
	}
	cfg, err := envGroups["tts"].merge(req.Values)
	if err == nil && cfg["TTS_PROVIDER"] != "elevenlabs" {
		err = errors.New("only ElevenLabs lists its voices")
	}
	if err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	voices, err := elevenVoices(r.Context(), ttsDefaults(cfg))
	if err != nil {
		httpError(w, err, http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"voices": voices})
}

// hookEvents are the Claude Code hooks `tether hook` has to be in.
var hookEvents = []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "Notification", "PreCompact", "Stop", "StopFailure"}

var tetherHookRe = regexp.MustCompile(`(^|[/\s'"])tether[^/\s'"]*['"]?\s+hook\b`) // also tether-linux-amd64, as downloaded

func claudeSettingsPath() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "settings.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "settings.json")
}

// missingHooks lists the events without `tether hook`. An entry limited to some tools doesn't count.
func missingHooks(data []byte) ([]string, error) {
	var in struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &in); err != nil {
			return nil, fmt.Errorf("Claude Code's settings.json can't be read: %w", err)
		}
	}
	missing := []string{}
	for _, ev := range hookEvents {
		found := false
		for _, e := range in.Hooks[ev] {
			for _, h := range e.Hooks {
				found = found || (e.Matcher == "" || e.Matcher == "*") && tetherHookRe.MatchString(h.Command)
			}
		}
		if !found {
			missing = append(missing, ev)
		}
	}
	return missing, nil
}

// thisBin is the path of the running tether.
func thisBin() string {
	self, err := os.Executable()
	if err != nil {
		return "tether"
	}
	return strings.TrimSuffix(self, " (deleted)") // Linux says so once an upgrade has replaced the file
}

// hookEntry is what goes into each event's list, running the tether at self.
func hookEntry(self, prefix, indent string) string {
	if strings.ContainsFunc(self, func(r rune) bool {
		return !strings.ContainsRune("/._-+", r) && (r < '0' || r > '9') && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z')
	}) {
		self = "'" + strings.ReplaceAll(self, "'", `'\''`) + "'"
	}
	type hook struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	b, _ := json.MarshalIndent(map[string][]hook{"hooks": {{"command", self + " hook", 5}}}, prefix, indent)
	return string(b)
}

// addHooks adds `tether hook`, run from bin, to the events missing it. It only inserts text, so the rest of the
// file keeps its order, spacing and secrets exactly as they were.
func addHooks(data []byte, bin string) ([]byte, error) {
	missing, err := missingHooks(data)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		data = []byte("{}\n")
	}
	indent := "  "
	if m := regexp.MustCompile(`\n([ \t]+)"`).FindSubmatch(data); m != nil {
		indent = string(m[1])
	}
	pad := func(n int) string { return strings.Repeat(indent, n) }
	insert := func(at, level int, text string) {
		head := bytes.TrimRight(data[:at], " \t\r\n")
		comma := ","
		if c := head[len(head)-1]; c == '{' || c == '[' {
			comma = ""
		}
		data = slices.Concat(head, []byte(comma+"\n"+pad(level+1)+text+"\n"+pad(level)), data[at:])
	}
	for _, ev := range missing {
		if at, ok := jsonClose(data, "hooks", ev); ok {
			insert(at, 2, hookEntry(bin, pad(3), indent))
			continue
		}
		if _, ok := jsonClose(data, "hooks"); !ok {
			at, _ := jsonClose(data)
			insert(at, 0, `"hooks": {}`)
		}
		at, ok := jsonClose(data, "hooks")
		if !ok {
			break
		}
		insert(at, 1, `"`+ev+`": [`+"\n"+pad(3)+hookEntry(bin, pad(3), indent)+"\n"+pad(2)+"]")
	}
	if left, err := missingHooks(data); err != nil || len(left) > 0 {
		return nil, errors.New("settings.json has an unusual layout, so the hooks have to be added by hand")
	}
	return data, nil
}

// jsonClose finds the closing bracket of the object or array at a path of keys.
func jsonClose(data []byte, keys ...string) (int, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	for _, key := range keys {
		if t, err := dec.Token(); err != nil || t != json.Delim('{') {
			return 0, false
		}
		for {
			if !dec.More() {
				return 0, false
			}
			if t, err := dec.Token(); err != nil {
				return 0, false
			} else if t == key {
				break
			}
			var skip json.RawMessage
			if dec.Decode(&skip) != nil {
				return 0, false
			}
		}
	}
	for depth := 0; ; {
		t, err := dec.Token()
		if err != nil {
			return 0, false
		}
		switch t {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
		if depth == 0 {
			_, isDelim := t.(json.Delim)
			return int(dec.InputOffset()) - 1, isDelim
		}
	}
}

func fileSum(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// tmuxCheck says whether tmux is there and new enough, with its version or what's wrong.
func tmuxCheck(ctx context.Context) (bool, string) {
	out, err := exec.CommandContext(ctx, "tmux", "-V").Output()
	if err != nil {
		return false, "Not found: install tmux 3.4 or newer"
	}
	text := strings.TrimSpace(string(out))
	if m := regexp.MustCompile(`(\d+)\.(\d+)`).FindStringSubmatch(text); m != nil {
		major, _ := strconv.Atoi(m[1])
		minor, _ := strconv.Atoi(m[2])
		if major > 3 || major == 3 && minor >= 4 {
			return true, text
		}
	}
	return false, text + " is too old: tether needs 3.4 or newer"
}

// handleSetup checks what tether needs on this machine.
func (s *server) handleSetup(w http.ResponseWriter, r *http.Request) {
	type check struct {
		OK   bool   `json:"ok"`
		Text string `json:"text"`
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	var tm check
	tm.OK, tm.Text = tmuxCheck(ctx)

	if len(s.claude) == 0 {
		writeJSON(w, map[string]any{"tmux": tm})
		return
	}

	cl := check{Text: "Couldn't check the sign-in"}
	cmd := exec.CommandContext(ctx, s.claude[0], "auth", "status")
	cmd.Env = cleanEnv()
	cmd.WaitDelay = time.Second
	out, _ := cmd.Output() // it fails when signed out, but still prints the status
	var auth struct {
		LoggedIn *bool `json:"loggedIn"`
	}
	if json.Unmarshal(out, &auth) == nil && auth.LoggedIn != nil {
		if cl.OK = *auth.LoggedIn; cl.OK {
			cl.Text = "Signed in"
		} else {
			cl.Text = "Not signed in: start a session and follow the Sign in card"
		}
	}

	hooks := map[string]any{"ok": false, "path": claudeSettingsPath(), "entry": hookEntry(thisBin(), "", "  ")}
	data, err := os.ReadFile(claudeSettingsPath())
	if err == nil || os.IsNotExist(err) {
		var missing []string
		if missing, err = missingHooks(data); err == nil {
			hooks["ok"], hooks["missing"], hooks["sum"] = len(missing) == 0, missing, fileSum(data)
		}
	}
	if err != nil {
		hooks["error"] = err.Error()
	}
	writeJSON(w, map[string]any{"tmux": tm, "claude": cl, "hooks": hooks})
}

// handleAddHooks adds the missing hooks the page showed, unless settings.json changed since.
func (s *server) handleAddHooks(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Sum string `json:"sum"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	data, err := os.ReadFile(claudeSettingsPath())
	if err != nil && !os.IsNotExist(err) {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	if fileSum(data) != req.Sum {
		httpError(w, errors.New("settings.json changed in the meantime: check again and retry"), http.StatusConflict)
		return
	}
	if data, err = addHooks(data, thisBin()); err == nil {
		err = saveFile(claudeSettingsPath(), data)
	}
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}
