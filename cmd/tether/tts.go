// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/tts.go

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A server voice for car mode, as an option next to the phone's own voices: any OpenAI-compatible
// speech endpoint (OpenAI, or a local server such as Kokoro-FastAPI or LocalAI) or ElevenLabs.
// tether calls it, so the key never reaches the browser, and plays back the MP3 it returns.

const (
	ttsTimeout  = 60 * time.Second
	ttsMaxText  = 2000
	ttsCacheMax = 200 // in memory
	ttsDiskMax  = 1000
)

// Every clip is also kept on disk, so a restart doesn't make the voice server say it again. The
// least recently said are removed past ttsDiskMax.
func ttsDiskPath(key [32]byte) string {
	return filepath.Join(stateDir(), "voice", hex.EncodeToString(key[:16])+".mp3")
}

func ttsDiskSave(key [32]byte, audio []byte) {
	writeAtomic(ttsDiskPath(key), audio)
	dir := filepath.Dir(ttsDiskPath(key))
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) <= ttsDiskMax {
		return
	}
	type clip struct {
		name string
		at   time.Time
	}
	var clips []clip
	for _, e := range entries {
		if info, err := e.Info(); err == nil && strings.HasSuffix(e.Name(), ".mp3") {
			clips = append(clips, clip{e.Name(), info.ModTime()})
		}
	}
	slices.SortFunc(clips, func(a, b clip) int { return a.at.Compare(b.at) })
	for _, c := range clips[:max(0, len(clips)-ttsDiskMax)] {
		os.Remove(filepath.Join(dir, c.name))
	}
}

func ttsConfigPath() string {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "tether", "tts.env")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "tether", "tts.env")
}

// ttsConfig reads TTS_PROVIDER (openai or elevenlabs), TTS_URL, TTS_KEY, TTS_MODEL and TTS_VOICE;
// no file, or no voice, means no server voice.
func ttsConfig() map[string]string {
	cfg := readEnv(ttsConfigPath())
	if cfg == nil {
		return nil
	}
	cfg = ttsDefaults(cfg)
	if p := cfg["TTS_PROVIDER"]; (p != "openai" && p != "elevenlabs") || cfg["TTS_VOICE"] == "" {
		return nil
	}
	return cfg
}

func ttsDefaults(cfg map[string]string) map[string]string {
	if cfg["TTS_PROVIDER"] == "" {
		cfg["TTS_PROVIDER"] = "openai"
	}
	switch cfg["TTS_PROVIDER"] {
	case "openai":
		if cfg["TTS_URL"] == "" {
			cfg["TTS_URL"] = "https://api.openai.com/v1"
		}
		if cfg["TTS_MODEL"] == "" {
			cfg["TTS_MODEL"] = "tts-1"
		}
	case "elevenlabs":
		if cfg["TTS_URL"] == "" {
			cfg["TTS_URL"] = "https://api.elevenlabs.io/v1"
		}
		if cfg["TTS_MODEL"] == "" {
			cfg["TTS_MODEL"] = "eleven_flash_v2_5"
		}
	}
	return cfg
}

// ttsRequest builds the provider's request for text.
func ttsRequest(ctx context.Context, cfg map[string]string, text string) (*http.Request, error) {
	base := strings.TrimRight(cfg["TTS_URL"], "/")
	var u string
	var body any
	if cfg["TTS_PROVIDER"] == "elevenlabs" {
		u = base + "/text-to-speech/" + url.PathEscape(cfg["TTS_VOICE"]) + "?output_format=mp3_44100_128"
		body = map[string]string{"text": text, "model_id": cfg["TTS_MODEL"]}
	} else {
		u = base + "/audio/speech"
		body = map[string]string{"model": cfg["TTS_MODEL"], "voice": cfg["TTS_VOICE"], "input": text, "response_format": "mp3"}
	}
	data, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, "POST", u, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", pushUA)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "audio/mpeg")
	if k := cfg["TTS_KEY"]; k != "" {
		if cfg["TTS_PROVIDER"] == "elevenlabs" {
			req.Header.Set("xi-api-key", k)
		} else {
			req.Header.Set("Authorization", "Bearer "+k)
		}
	}
	return req, nil
}

type elevenVoice struct {
	ID   string `json:"voice_id"`
	Name string `json:"name"`
}

// elevenVoices lists the voices in an ElevenLabs account.
func elevenVoices(ctx context.Context, cfg map[string]string) ([]elevenVoice, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(cfg["TTS_URL"], "/")+"/voices", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", pushUA)
	req.Header.Set("xi-api-key", cfg["TTS_KEY"])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, errors.New("can't reach ElevenLabs")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, errors.New("ElevenLabs won't list voices with that key")
	}
	var out struct {
		Voices []elevenVoice `json:"voices"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out); err != nil || resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ElevenLabs: %s", resp.Status)
	}
	return out.Voices, nil
}

var ttsCache = struct {
	sync.Mutex
	m map[[32]byte][]byte
}{m: map[[32]byte][]byte{}}

// ttsSay returns the MP3 of text in the server voice, from the cache when it was said before.
func ttsSay(ctx context.Context, cfg map[string]string, text string) ([]byte, error) {
	key := sha256.Sum256([]byte("loud\x00" + cfg["TTS_PROVIDER"] + "\x00" + cfg["TTS_URL"] + "\x00" + cfg["TTS_MODEL"] + "\x00" + cfg["TTS_VOICE"] + "\x00" + text))
	ttsCache.Lock()
	audio, ok := ttsCache.m[key]
	ttsCache.Unlock()
	if ok {
		return audio, nil
	}
	if audio, err := os.ReadFile(ttsDiskPath(key)); err == nil && len(audio) > 0 {
		now := time.Now()
		os.Chtimes(ttsDiskPath(key), now, now) // said again: kept longer
		ttsRemember(key, audio)
		return audio, nil
	}
	return ttsRuns.do(ctx, key, func() ([]byte, error) { return ttsRun(key, cfg, text) })
}

var ttsRuns flights[[]byte]

func ttsRun(key [32]byte, cfg map[string]string, text string) ([]byte, error) {
	audio, err := ttsFetch(context.Background(), cfg, text)
	if err != nil {
		return nil, err
	}
	audio, ok := louder(audio)
	ttsRemember(key, audio)
	if ok { // a clip left quiet by an ffmpeg failure isn't kept on disk, so it's made again later
		ttsDiskSave(key, audio)
	}
	return audio, nil
}

// ttsFetch asks the voice server for the MP3 of text.
func ttsFetch(ctx context.Context, cfg map[string]string, text string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, ttsTimeout)
	defer cancel()
	req, err := ttsRequest(ctx, cfg, text)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	audio, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("voice server: %s: %s", resp.Status, clip(strings.TrimSpace(string(audio)), 200))
	}
	return audio, nil
}

// louder brings a clip up to about the loudness of other audio on a phone, when ffmpeg is installed:
// voice models often come out quiet (around -20 LUFS). It measures the clip, raises it to
// ttsLoudness and limits the peaks so they don't clip. ok is false when ffmpeg timed out or failed
// on a clip it could read, and the clip is returned as it was.
func louder(audio []byte) (out []byte, ok bool) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		return audio, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	measure := exec.CommandContext(ctx, ff, "-hide_banner", "-nostats", "-i", "pipe:0", "-af", "ebur128", "-f", "null", "-")
	measure.Stdin = bytes.NewReader(audio)
	report, _ := measure.CombinedOutput()
	if ctx.Err() != nil {
		return audio, false
	}
	m := loudnessRe.FindAllSubmatch(report, -1)
	if len(m) == 0 { // not audio ffmpeg can read: it won't be any different next time
		return audio, true
	}
	now, err := strconv.ParseFloat(string(m[len(m)-1][1]), 64)
	if err != nil {
		return audio, false
	}
	gain := ttsLoudness - now
	if gain < 1 || gain > 20 { // loud enough already, or silence
		return audio, true
	}
	raise := exec.CommandContext(ctx, ff, "-hide_banner", "-loglevel", "error", "-i", "pipe:0",
		"-af", fmt.Sprintf("volume=%.1fdB,alimiter=limit=0.89:attack=1:release=40:level=false", gain),
		"-c:a", "libmp3lame", "-b:a", "128k", "-f", "mp3", "pipe:1")
	raise.Stdin = bytes.NewReader(audio)
	if out, err := raise.Output(); err == nil && len(out) > 0 {
		return out, true
	}
	return audio, false
}

// The level clips are raised to; the limiter takes about 2 LU back, so they land near -15 LUFS.
const ttsLoudness = -13.0

var loudnessRe = regexp.MustCompile(`I:\s+(-?[0-9.]+) LUFS`)

func ttsRemember(key [32]byte, audio []byte) {
	ttsCache.Lock()
	if len(ttsCache.m) >= ttsCacheMax {
		clear(ttsCache.m)
	}
	ttsCache.m[key] = audio
	ttsCache.Unlock()
}

// handleVoiceInfo tells the page whether a server voice is set up, and its name, and whether
// server transcription is.
func (s *server) handleVoiceInfo(w http.ResponseWriter, r *http.Request) {
	cfg := ttsConfig()
	if cfg == nil {
		writeJSON(w, map[string]any{"server": false, "stt": sttConfig() != nil, "sttLive": sttLive(sttConfig())})
		return
	}
	name := cfg["TTS_NAME"]
	if name == "" {
		name = cfg["TTS_VOICE"]
	}
	writeJSON(w, map[string]any{"server": true, "name": name, "stt": sttConfig() != nil, "sttLive": sttLive(sttConfig())})
}

// handleSay is the text a phone voice should say for text (see sayText).
func (s *server) handleSay(w http.ResponseWriter, r *http.Request) {
	text := r.URL.Query().Get("text")
	if len(text) > ttsMaxText {
		httpError(w, errors.New("bad text"), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]string{"text": sayText(text)})
}

// handleVoice speaks text in the server voice. The player asks for byte ranges, so ServeContent answers.
func (s *server) handleVoice(w http.ResponseWriter, r *http.Request) {
	cfg := ttsConfig()
	if cfg == nil {
		httpError(w, errors.New("no server voice set up"), http.StatusNotFound)
		return
	}
	text := strings.TrimSpace(r.URL.Query().Get("text"))
	if text == "" || len(text) > ttsMaxText {
		httpError(w, errors.New("bad text"), http.StatusBadRequest)
		return
	}
	audio, err := ttsSay(r.Context(), cfg, sayText(text))
	if err != nil {
		httpError(w, err, http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, "voice.mp3", time.Time{}, bytes.NewReader(audio))
}
