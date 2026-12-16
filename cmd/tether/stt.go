// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/stt.go

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Server speech-to-text for car mode's mic, the backup for when the browser's own recognition
// fails: any OpenAI-compatible transcription endpoint (OpenAI, or a local Whisper server). The page
// records what you say and tether sends it on, so the key never reaches the browser.

const (
	sttTimeout  = 60 * time.Second
	sttMaxAudio = 10 << 20
)

func sttConfigPath() string {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "tether", "stt.env")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "tether", "stt.env")
}

// sttConfig reads STT_URL, STT_KEY and STT_MODEL; no file means no server transcription.
func sttConfig() map[string]string {
	cfg := readEnv(sttConfigPath())
	if cfg == nil {
		return nil
	}
	return sttDefaults(cfg)
}

func sttDefaults(cfg map[string]string) map[string]string {
	if cfg["STT_URL"] == "" {
		cfg["STT_URL"] = "https://api.openai.com/v1"
	}
	if cfg["STT_MODEL"] == "" {
		cfg["STT_MODEL"] = "whisper-1"
	}
	return cfg
}

// sttPaidRe finds the services that charge for every minute sent.
var sttPaidRe = regexp.MustCompile(`(?i)^https?://([^/]+\.)?(openai|groq|deepgram|assemblyai|elevenlabs|mistral|together|fireworks|azure|googleapis|deepinfra|lemonfox)\.(com|ai|io|xyz)\b`)

// sttLive reports whether the server may transcribe a recording again and again while it's still going,
// to show the words: one of your own, not a paid service.
func sttLive(cfg map[string]string) bool { return cfg != nil && !sttPaidRe.MatchString(cfg["STT_URL"]) }

// transcribe sends a recording to the server and returns its text. ext names the format (mp4, webm).
func transcribe(ctx context.Context, cfg map[string]string, audio []byte, ext string) (string, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	mw.WriteField("model", cfg["STT_MODEL"])
	mw.WriteField("response_format", "json")
	fw, _ := mw.CreateFormFile("file", "speech."+ext)
	fw.Write(audio)
	mw.Close()
	ctx, cancel := context.WithTimeout(ctx, sttTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(cfg["STT_URL"], "/")+"/audio/transcriptions", &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", pushUA)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if k := cfg["STT_KEY"]; k != "" {
		req.Header.Set("Authorization", "Bearer "+k)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("transcription server: %s: %s", resp.Status, clip(strings.TrimSpace(string(data)), 200))
	}
	var out struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", errors.New("transcription server sent no text")
	}
	return strings.TrimSpace(out.Text), nil
}

// handleTranscribe turns a recording from car mode's mic into text (POST /api/transcribe?ext=mp4).
func (s *server) handleTranscribe(w http.ResponseWriter, r *http.Request) {
	cfg := sttConfig()
	if cfg == nil {
		httpError(w, errors.New("no transcription server set up"), http.StatusNotFound)
		return
	}
	ext := r.URL.Query().Get("ext")
	if ext != "mp4" && ext != "webm" && ext != "ogg" && ext != "wav" {
		httpError(w, errors.New("unknown audio format"), http.StatusBadRequest)
		return
	}
	audio, err := io.ReadAll(http.MaxBytesReader(w, r.Body, sttMaxAudio))
	if err != nil || len(audio) == 0 {
		httpError(w, errors.New("no audio, or over 10 MB"), http.StatusBadRequest)
		return
	}
	text, err := transcribe(r.Context(), cfg, audio, ext)
	if err != nil {
		httpError(w, err, http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]string{"text": text})
}
