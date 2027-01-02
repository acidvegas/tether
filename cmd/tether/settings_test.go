// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/settings_test.go

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEditEnv(t *testing.T) {
	in := "# my voice\nTTS_KEY=\"old\"\nOTHER=1\nTTS_MODEL=a\nTTS_KEY=dup\n"
	got := editEnv(in, envGroups["tts"].keys, map[string]string{"TTS_KEY": "new", "TTS_MODEL": "", "TTS_VOICE": "v"})
	if want := "# my voice\nTTS_KEY=new\nOTHER=1\nTTS_VOICE=v\n"; got != want {
		t.Fatalf("editEnv = %q, want %q", got, want)
	}
	if got := editEnv("", []string{"A"}, map[string]string{"A": "1"}); got != "A=1\n" {
		t.Fatalf("new file = %q", got)
	}
}

func post(h http.HandlerFunc, body any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest("POST", "/", strings.NewReader(string(b))))
	return w
}

func TestSettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	var auth, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, path = r.Header.Get("Authorization"), r.URL.Path
		io.Copy(io.Discard, r.Body)
		if strings.HasSuffix(r.URL.Path, "/transcriptions") {
			w.Write([]byte(`{"text":"hello there"}`))
			return
		}
		w.Write([]byte("mp3"))
	}))
	defer srv.Close()
	s := &server{}
	save := func(group, pin string, v map[string]string) *httptest.ResponseRecorder {
		return post(s.handleSaveSettings, settingsChange{Group: group, Values: v, PIN: pin})
	}

	for _, agent := range []string{"codex", "claude", "qwen", ""} {
		if w := save("sessions", "", map[string]string{"DEFAULT_AGENT": agent}); w.Code != 200 {
			t.Fatalf("save default agent %q: %d %s", agent, w.Code, w.Body)
		}
		if got := readEnv(sessionsConfigPath())["DEFAULT_AGENT"]; got != agent {
			t.Fatalf("default agent = %q, want %q", got, agent)
		}
	}

	if w := save("tts", "", map[string]string{"TTS_URL": srv.URL, "TTS_VOICE": "v", "TTS_KEY": "secret1"}); w.Code != 200 {
		t.Fatalf("save = %d %s", w.Code, w.Body)
	}
	if info, _ := os.Stat(ttsConfigPath()); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", info.Mode())
	}
	w := httptest.NewRecorder()
	s.handleSettings(w, httptest.NewRequest("GET", "/", nil))
	if b := w.Body.String(); strings.Contains(b, "secret1") || !strings.Contains(b, `"set":{"TTS_KEY":7}`) {
		t.Fatalf("settings = %s, want the key's length only", b)
	}
	// the saved key is used for the same server, and never for another one
	if w := post(s.handleTestSettings, settingsChange{Group: "tts", Values: map[string]string{"TTS_VOICE": "w"}}); w.Code != 200 || w.Body.String() != "mp3" || auth != "Bearer secret1" {
		t.Fatalf("test = %d %q auth %q", w.Code, w.Body, auth)
	}
	auth = ""
	for _, v := range []map[string]string{{"TTS_URL": srv.URL + "/other"}, {"TTS_PROVIDER": "elevenlabs"}} {
		for _, h := range []http.HandlerFunc{s.handleTestSettings, s.handleSaveSettings} {
			if w := post(h, settingsChange{Group: "tts", Values: v}); w.Code != 400 || auth != "" {
				t.Fatalf("new server %v with the old key = %d auth %q", v, w.Code, auth)
			}
		}
	}
	if w := save("tts", "", map[string]string{"TTS_URL": srv.URL + "/other", "TTS_KEY": ""}); w.Code != 200 || ttsConfig()["TTS_KEY"] != "" {
		t.Fatalf("new server, key cleared = %d %v", w.Code, ttsConfig())
	}

	for _, c := range []settingsChange{
		{Group: "sessions", Values: map[string]string{"DEFAULT_AGENT": "resume"}},
		{Group: "tts", Values: map[string]string{"TTS_VOICE": "a\nTTS_URL=http://x"}},
		{Group: "tts", Values: map[string]string{"PATH": "x"}},
		{Group: "tts", Values: map[string]string{"TTS_VOICE": ""}},
		{Group: "stt", Values: map[string]string{"STT_URL": "file:///etc/passwd"}},
		{Group: "stt", Values: map[string]string{}},
		{Group: "ntfy", Values: map[string]string{"NTFY_URL": srv.URL, "NTFY_TOPIC": "t", "NTFY_REPLY_TOPIC": "r"}},
		{Group: "nope"},
	} {
		if w := post(s.handleSaveSettings, c); w.Code != 400 {
			t.Errorf("save %+v = %d, want 400", c, w.Code)
		}
	}
	if w := post(s.handleTestSettings, settingsChange{Group: "stt", Values: map[string]string{"STT_URL": srv.URL}}); w.Code != 400 {
		t.Fatalf("stt test without a recording = %d", w.Code)
	}
	if w := post(s.handleTestSettings, settingsChange{Group: "stt", Values: map[string]string{"STT_URL": srv.URL}, Audio: make([]byte, 200<<10), Ext: "webm"}); w.Code != 200 || path != "/audio/transcriptions" || !strings.Contains(w.Body.String(), "hello there") {
		t.Fatalf("stt test = %d %s", w.Code, w.Body)
	}
	if w := post(s.handleTestSettings, settingsChange{Group: "ntfy", Values: map[string]string{"NTFY_URL": srv.URL, "NTFY_TOPIC": "t"}}); w.Code != 200 || pushConfig() != nil {
		t.Fatalf("ntfy test = %d %s, want sent and nothing saved", w.Code, w.Body)
	}

	// with a PIN, being signed in isn't enough
	savePIN("1234")
	v := map[string]string{"STT_URL": srv.URL}
	if w := save("stt", "", v); w.Code != 403 || sttConfig() != nil {
		t.Fatalf("no PIN = %d", w.Code)
	}
	if w := post(s.handleTestSettings, settingsChange{Group: "stt", Values: v, PIN: "9999"}); w.Code != 403 {
		t.Fatalf("test with a wrong PIN = %d", w.Code)
	}
	if w := save("stt", "1234", v); w.Code != 200 || sttConfig()["STT_URL"] != srv.URL {
		t.Fatalf("right PIN = %d %s", w.Code, w.Body)
	}
	if w := post(s.handleSaveSettings, settingsChange{Group: "stt", Remove: true, PIN: "1234"}); w.Code != 200 || sttConfig() != nil {
		t.Fatalf("remove = %d", w.Code)
	}
}

func TestVoices(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Path + " " + r.Header.Get("xi-api-key")
		if r.Header.Get("xi-api-key") != "k" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`{"voices":[{"voice_id":"x1","name":"Sarah","labels":{"a":"b"}}]}`))
	}))
	defer srv.Close()
	s := &server{}
	ask := func(provider, key string) *httptest.ResponseRecorder {
		return post(s.handleVoices, settingsChange{Values: map[string]string{"TTS_PROVIDER": provider, "TTS_URL": srv.URL + "/v1", "TTS_KEY": key}})
	}
	if w := ask("elevenlabs", "k"); w.Code != 200 || asked != "/v1/voices k" || !strings.Contains(w.Body.String(), `{"voice_id":"x1","name":"Sarah"}`) {
		t.Fatalf("voices = %d %s, asked %q", w.Code, w.Body, asked)
	}
	if w := ask("elevenlabs", "bad"); w.Code != http.StatusBadGateway {
		t.Fatalf("wrong key = %d", w.Code)
	}
	asked = ""
	if w := ask("openai", "k"); w.Code != 400 || asked != "" {
		t.Fatalf("a custom server was asked: %d %q", w.Code, asked)
	}
}

func TestAddHooks(t *testing.T) {
	for name, in := range map[string]string{
		"no file":    "",
		"empty":      "{}",
		"no hooks":   "{\n\t\"model\": \"x\",\n\t\"env\": {\"A\": \"<b> & c\"}\n}\n",
		"some hooks": "{\n  \"z\": 1.50,\n  \"hooks\": {\n    \"Stop\": [\n      {\"hooks\": [{\"type\": \"command\", \"command\": \"mine ]}\"}]}\n    ],\n    \"PreToolUse\": [],\n    \"Notification\": [{\"hooks\": [{\"type\": \"command\", \"command\": \"/x/tether hook\"}]}]\n  },\n  \"a\": [1, {\"b\": null}]\n}",
		"tools only": `{"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "tether hook"}]}]}}`,
	} {
		out, err := addHooks([]byte(in), "/home/u/.local/bin/tether")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if left, err := missingHooks(out); err != nil || len(left) != 0 {
			t.Errorf("%s: still missing %v %v", name, left, err)
		}
		// nothing but insertions: what was there is all still there, in order
		rest := strings.Join(strings.Fields(string(out)), "")
		for _, c := range strings.Join(strings.Fields(in), "") {
			i := strings.IndexRune(rest, c)
			if i < 0 {
				t.Errorf("%s: lost text\n%s", name, out)
				break
			}
			rest = rest[i+1:]
		}
		if again, _ := addHooks(out, "/home/u/.local/bin/tether"); string(again) != string(out) {
			t.Errorf("%s: adding twice changed it", name)
		}
	}
	if m, _ := missingHooks([]byte(`{"hooks":{"Stop":[{"hooks":[{"command":"tether hook"}]}]}}`)); len(m) != len(hookEvents)-1 {
		t.Errorf("missing = %v", m)
	}
	for _, bad := range []string{`{"hooks": `, `{"hooks": null}`, `{"hooks": {"Stop": null}}`, "// c\n{}"} {
		if out, err := addHooks([]byte(bad), "tether"); err == nil && !json.Valid(out) {
			t.Errorf("%q gave broken JSON: %s", bad, out)
		}
	}
}

func TestHandleAddHooks(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	real := filepath.Join(dir, "real.json")
	os.WriteFile(real, []byte(`{"a": 1}`), 0o644)
	os.Symlink(real, claudeSettingsPath())
	s := &server{}
	if w := post(s.handleAddHooks, map[string]string{"sum": "old"}); w.Code != http.StatusConflict {
		t.Fatalf("changed file = %d", w.Code)
	}
	if w := post(s.handleAddHooks, map[string]string{"sum": fileSum([]byte(`{"a": 1}`))}); w.Code != 200 {
		t.Fatalf("add = %d %s", w.Code, w.Body)
	}
	data, _ := os.ReadFile(real)
	info, _ := os.Stat(real)
	link, _ := os.Lstat(claudeSettingsPath())
	if m, _ := missingHooks(data); len(m) != 0 || info.Mode().Perm() != 0o644 || link.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("missing %v, mode %v, link %v", m, info.Mode(), link.Mode())
	}
}

func TestSTTLive(t *testing.T) {
	for url, want := range map[string]bool{"http://127.0.0.1:8000/v1": true, "https://stt.example.net/v1": true, "https://api.openai.com/v1": false, "https://api.groq.com/openai/v1": false, "https://myopenai.example.com/v1": true} {
		if got := sttLive(map[string]string{"STT_URL": url}); got != want {
			t.Errorf("%s: %v, want %v", url, got, want)
		}
	}
	if sttLive(nil) {
		t.Error("live without a server")
	}
}
