// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/state.go

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// idleAfter: a "working" session with no pane output for this long is shown as idle
// (Claude Code fires no hook when the user interrupts a turn with Esc).
const idleAfter = 45 * time.Second

// HookState is what the Claude Code hooks last reported for a session.
type HookState struct {
	State       string     `json:"state"` // working, waiting, idle
	Event       string     `json:"event"`
	Source      string     `json:"source,omitempty"` // SessionStart: startup, resume, clear, compact
	SessionID   string     `json:"session_id"`
	Transcript  string     `json:"transcript"`
	Cwd         string     `json:"cwd"`
	Updated     int64      `json:"updated"`
	At          int64      `json:"at,omitempty"`    // when it was written, in unix ms (Updated is whole seconds)
	Tool        *ChatEvent `json:"tool,omitempty"`  // the call PreToolUse reported, kept while a prompt asks about it
	Error       string     `json:"error,omitempty"` // the API error that ended Qwen Code's turn, which its transcript leaves out
	CodexPrompt *Prompt    `json:"codex_prompt,omitempty"`
	CodexAsk    *ChatEvent `json:"codex_ask,omitempty"`
	CodexAsync  bool       `json:"codex_async,omitempty"`
	CodexModel  string     `json:"codex_model,omitempty"`
	CodexEffort string     `json:"codex_effort,omitempty"`
	CodexMode   string     `json:"codex_mode,omitempty"`
}

// when is the time a state was written: At, or Updated for a state written before At existed.
func (st HookState) when() time.Time {
	if st.At > 0 {
		return time.UnixMilli(st.At)
	}
	return time.Unix(st.Updated, 0)
}

func sessionsDir() string { return filepath.Join(stateDir(), "sessions") }

func uploadsDir() string { return filepath.Join(stateDir(), "uploads") }

// limitsPath holds the plan usage last seen by `tether limits`.
func limitsPath() string { return filepath.Join(stateDir(), "limits.json") }

// contextDir holds one file per session with the context window use last seen by `tether limits`.
func contextDir() string { return filepath.Join(stateDir(), "context") }

// modelDir holds one file per session with the model and effort last seen by `tether limits`.
func modelDir() string { return filepath.Join(stateDir(), "model") }

// argvDir holds one file per session with the argv it was launched with, as a JSON string array.
func argvDir() string { return filepath.Join(stateDir(), "argv") }

// numbersDir holds one file per folder name with the last session number used for it. They stay when
// sessions end, so a name is never used again.
func numbersDir() string { return filepath.Join(stateDir(), "numbers") }

// heldDir holds one file per session with a model switch under way and the messages held for it.
func heldDir() string { return filepath.Join(stateDir(), "held") }

// webUseDir holds one empty file per session, touched whenever the web UI views or drives it.
func webUseDir() string { return filepath.Join(stateDir(), "webuse") }

// seenDir holds one empty file per session whose time is the last touch, scroll or key in its chat view.
func seenDir() string { return filepath.Join(stateDir(), "seen") }

// markSeen records the last time someone interacted with a session's chat view, for time trackers
// that count reading on the phone as presence. The mark only moves forward.
func markSeen(name string, at time.Time) {
	p := filepath.Join(seenDir(), name)
	if info, err := os.Stat(p); err == nil && !at.After(info.ModTime()) {
		return
	}
	os.MkdirAll(seenDir(), 0o700)
	if os.Chtimes(p, at, at) != nil && os.WriteFile(p, nil, 0o600) == nil {
		os.Chtimes(p, at, at)
	}
}

// clientPath holds "mobile" or "desktop": the kind of device last used in any chat view, with
// the time of that touch, scroll or key as its mtime. Alerts go out only while it says mobile.
func clientPath() string { return filepath.Join(stateDir(), "client") }

var mobileRe = regexp.MustCompile(`iPhone|iPad|iPod|Android|Mobile`)

// markClient records the device behind an interaction at time at, unless a later one is recorded.
func markClient(userAgent string, at time.Time) {
	kind := "desktop"
	if mobileRe.MatchString(userAgent) {
		kind = "mobile"
	}
	p := clientPath()
	if info, err := os.Stat(p); err == nil && !at.After(info.ModTime()) {
		return
	}
	os.MkdirAll(stateDir(), 0o700)
	if os.WriteFile(p, []byte(kind), 0o600) == nil {
		os.Chtimes(p, at, at)
	}
}

// onMobile reports whether the last device used was a phone; with none recorded yet it says yes.
func onMobile() bool {
	data, err := os.ReadFile(clientPath())
	return err != nil || string(data) != "desktop"
}

// renameDir holds one file per session whose content is a name waiting for Claude to go idle.
func renameDir() string { return filepath.Join(stateDir(), "rename") }

// queueRename saves a name to apply with /rename once Claude is idle; typed mid-turn, the command
// would be absorbed into the running turn as a prompt instead.
func queueRename(name, title string) error {
	os.MkdirAll(renameDir(), 0o700)
	return os.WriteFile(filepath.Join(renameDir(), name), []byte(title), 0o600)
}

// pendingRename returns the name queued for a session, if any.
func pendingRename(name string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(renameDir(), name))
	return string(data), err == nil
}

// flushRename sends a session's queued /rename. Removing the file first means the hook and the
// server can both try without sending it twice.
func flushRename(name string) {
	title, ok := pendingRename(name)
	if !ok || os.Remove(filepath.Join(renameDir(), name)) != nil {
		return
	}
	sendText(name, "/rename "+title, false)
}

// cmdRename is started by the hook when Claude stops with a rename queued. It gives Claude a moment
// to finish its hooks and return to the prompt, then sends the rename only if it is still idle.
func cmdRename(args []string) {
	if len(args) != 1 || !validName(args[0]) {
		return
	}
	time.Sleep(time.Second)
	if readStates()[args[0]].State == "idle" {
		flushRename(args[0])
	}
}

// pushWindow is how recently a session must have been used from the web UI to get "waiting" pushes.
const pushWindow = time.Hour

// touchWebUse records that the web UI just used this session (at most every 30s, to spare the disk).
func touchWebUse(name string) {
	p := filepath.Join(webUseDir(), name)
	if info, err := os.Stat(p); err == nil && time.Since(info.ModTime()) < 30*time.Second {
		return
	}
	os.MkdirAll(webUseDir(), 0o700)
	now := time.Now()
	if os.Chtimes(p, now, now) != nil {
		os.WriteFile(p, nil, 0o600)
	}
}

// watchDir holds one file per session open in a focused web UI page: tether on screen on a phone,
// the focused window on a desktop. Its time is the page's last fetch, at least every 15s while it
// stays focused; the page removes it when it loses focus.
func watchDir() string { return filepath.Join(stateDir(), "watching") }

// watchFresh is how long after its last fetch a focused page still counts as looking.
const watchFresh = 20 * time.Second

func markWatching(name string, on bool) {
	p := filepath.Join(watchDir(), name)
	if !on {
		os.Remove(p)
		return
	}
	os.MkdirAll(watchDir(), 0o700)
	now := time.Now()
	if os.Chtimes(p, now, now) != nil {
		os.WriteFile(p, nil, 0o600)
	}
}

// watched reports whether a focused page is looking at this session now, so a push would be noise.
func watched(name string) bool {
	info, err := os.Stat(filepath.Join(watchDir(), name))
	return err == nil && time.Since(info.ModTime()) < watchFresh
}

// usedFromWeb reports whether the web UI used this session within pushWindow.
func usedFromWeb(name string) bool {
	info, err := os.Stat(filepath.Join(webUseDir(), name))
	return err == nil && time.Since(info.ModTime()) < pushWindow
}

// picturesHint is printed when a session starts, which Claude Code passes on to Claude.
const picturesHint = "This session is shown in tether, a chat page that draws pictures in your replies. When a picture helps (a screenshot, a chart, a photo), put it in the reply as markdown with its absolute path: ![what it shows](</absolute/path.png>). PNG, JPEG, GIF, WebP and SVG files on this machine work, web addresses don't. Leave the file in place: it is read again each time the chat is opened."

// cmdHook is run by Claude Code for every configured hook event. It only prints picturesHint and never
// fails, so it cannot block Claude; outside a tether session it does nothing.
func cmdHook() {
	name := os.Getenv("TETHER_SESSION")
	if !validName(name) || isCodex(name) {
		return
	}
	var in struct {
		Event            string          `json:"hook_event_name"`
		SessionID        string          `json:"session_id"`
		Transcript       string          `json:"transcript_path"`
		Cwd              string          `json:"cwd"`
		Tool             string          `json:"tool_name"`
		ToolInput        json.RawMessage `json:"tool_input"`
		ToolUseID        string          `json:"tool_use_id"`
		ToolCallID       string          `json:"tool_call_id"` // Qwen Code: the id its transcript has
		NotificationType string          `json:"notification_type"`
		Message          string          `json:"message"`
		Source           string          `json:"source"`                 // SessionStart: startup, resume, clear, compact
		Trigger          string          `json:"trigger"`                // PreCompact: manual, auto
		Error            json.RawMessage `json:"error"`                  // StopFailure: the kind of API error
		LastText         string          `json:"last_assistant_message"` // Stop, StopFailure
	}
	data, _ := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
	if json.Unmarshal(data, &in) != nil {
		return
	}
	if in.Event == "SessionStart" {
		fmt.Println(picturesHint)
	}
	if isQwen(name) {
		in.Tool, in.ToolUseID = claudeTool(in.Tool), in.ToolCallID
		if in.NotificationType == "auth_success" { // it signed in to the provider, and asks for nothing
			return
		}
	}
	last := readStates()[name]
	prev := last.State
	st := hookToState(in.Event, in.Tool, in.NotificationType)
	if in.Event == "PreCompact" && in.Trigger != "manual" {
		return // mid-turn: already working, and its last event has to stay for the check below
	}
	if in.Event == "SessionStart" && in.Source == "compact" && last.Event != "PreCompact" {
		st = prev // Claude compacted on its own mid-turn and carries on; only /compact ends at the prompt
	}
	if st == "" {
		return
	}
	var tool *ChatEvent
	switch {
	case in.Event == "PreToolUse" && in.Tool != "AskUserQuestion":
		ev := toolEvent(in.ToolUseID, in.Tool, in.ToolInput)
		tool = &ev
	case in.Event == "Notification":
		tool = last.Tool
	}
	src := ""
	if in.Event == "SessionStart" {
		src = in.Source
	}
	failed := ""
	switch {
	case isQwen(name) && in.Event == "StopFailure":
		failed = strings.Trim(in.LastText, "[]")
	case in.Event == "Notification": // that it's idle, around the same time
		failed = last.Error
	}
	writeState(name, HookState{State: st, Event: in.Event, Source: src, SessionID: in.SessionID, Transcript: in.Transcript, Cwd: in.Cwd, Updated: time.Now().Unix(), Tool: tool, Error: failed})
	if _, ok := pendingRename(name); ok && st == "idle" {
		if self, err := os.Executable(); err == nil {
			cmd := exec.Command(self, "rename", name)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			if cmd.Start() == nil {
				cmd.Process.Release()
			}
		}
	}
	if st == "waiting" && prev != "waiting" && usedFromWeb(name) && onMobile() && !watched(name) {
		startPush(pushNeeds, name, name+" needs you", waitingText(in.Tool, in.ToolInput, in.Message), true)
	}
	if (in.Event == "Stop" || in.Event == "StopFailure") && usedFromWeb(name) && onMobile() && !watched(name) {
		kind, title, body := turnPush(name, in.Error, in.LastText)
		startPush(kind, name, title, body, false)
	}
	if prev == "waiting" && st != "waiting" { // answered, here or anywhere: its alert is old news
		startUnpush(name)
	}
}

// waitingText is the body of a "waiting on you" alert: the question being asked when there is one.
func waitingText(tool string, input json.RawMessage, message string) string {
	switch tool {
	case "AskUserQuestion":
		var in struct {
			Questions []Question `json:"questions"`
		}
		if json.Unmarshal(input, &in) == nil && len(in.Questions) > 0 {
			q := in.Questions[0]
			var opts []string
			for _, o := range q.Options {
				opts = append(opts, o.Label)
			}
			text := q.Question
			if len(opts) > 0 {
				text += "\n" + strings.Join(opts, " · ")
			}
			if len(in.Questions) > 1 {
				text += fmt.Sprintf("\n(+%d more)", len(in.Questions)-1)
			}
			return clip(text, 400)
		}
	case "ExitPlanMode":
		return "A plan is ready for your approval."
	}
	if message != "" {
		return clip(message, 400)
	}
	return "Claude is waiting for your input."
}

func hookToState(event, tool, notification string) string {
	switch event {
	case "UserPromptSubmit", "PostToolUse", "PreCompact": // /compact runs no UserPromptSubmit
		return "working"
	case "PreToolUse":
		if tool == "AskUserQuestion" || tool == "ExitPlanMode" {
			return "waiting"
		}
		return "working"
	case "Notification":
		if notification == "idle_prompt" {
			return "idle"
		}
		return "waiting"
	case "SessionStart", "Stop", "StopFailure": // StopFailure: the turn ended on an API error, like an expired login
		return "idle"
	}
	return ""
}

// markInterrupted records a session as idle after tether interrupted it; the next hook (a new
// prompt or tool call) sets the real state again.
func markInterrupted(name string) {
	st, ok := readStates()[name]
	if !ok || st.State == "idle" {
		return
	}
	st.State, st.Event, st.Updated = "idle", "Interrupt", time.Now().Unix()
	writeState(name, st)
}

// markAnswered records a waiting session as working as soon as the web UI answers its prompt or
// question: Claude carries on, but no hook says so until the approved tool finishes (a git push
// can take many seconds), and "waiting" with nothing to show would raise the open-terminal bar.
// It returns a function that puts the waiting state back, for when Claude did not take the answer.
func markAnswered(name string) (undo func()) {
	st, ok := readStates()[name]
	if !ok || st.State != "waiting" {
		return func() {}
	}
	prev := st
	st.State, st.Event, st.Updated = "working", "Answered", time.Now().Unix()
	writeState(name, st)
	return func() { writeState(name, prev) }
}

func writeState(name string, st HookState) {
	st.At = time.Now().UnixMilli()
	data, _ := json.Marshal(st)
	writeAtomic(filepath.Join(sessionsDir(), name+".json"), data)
}

// writeAtomic replaces path in one step, so a reader never sees a half-written file.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

// Limit is one of the plan's usage windows: percent used and when it resets (unix seconds).
type Limit struct {
	Pct   float64 `json:"pct"`
	Reset int64   `json:"reset"`
}

// cmdLimits reads the JSON Claude Code gives the status line on stdin and records the plan's
// 5-hour and weekly usage for the web UI. Input without rate limits (API keys) changes nothing.
func cmdLimits() {
	data, _ := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
	if l := parseLimits(data); l != nil {
		out, _ := json.Marshal(l)
		writeAtomic(limitsPath(), out)
	}
	if name := os.Getenv("TETHER_SESSION"); validName(name) {
		if c := parseContext(data); c != nil {
			out, _ := json.Marshal(c)
			os.MkdirAll(contextDir(), 0o700)
			writeAtomic(filepath.Join(contextDir(), name+".json"), out)
		}
		if m := parseSessionModel(data); m != nil {
			out, _ := json.Marshal(m)
			writeAtomic(filepath.Join(modelDir(), name+".json"), out)
		}
	}
}

// SessionModel is the model a session runs and its effort level ("" when the model has none).
type SessionModel struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Effort string `json:"effort"`
}

// parseSessionModel reads the model and effort from the status line JSON, or nil without a model id.
func parseSessionModel(data []byte) *SessionModel {
	var in struct {
		Model struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
		} `json:"model"`
		Effort struct {
			Level string `json:"level"`
		} `json:"effort"`
	}
	if json.Unmarshal(data, &in) != nil || in.Model.ID == "" {
		return nil
	}
	return &SessionModel{in.Model.ID, in.Model.DisplayName, in.Effort.Level}
}

// sessionModel returns the model and effort last recorded for a session, or nil.
func sessionModel(name string) *SessionModel {
	if !validName(name) {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(modelDir(), name+".json"))
	if err != nil {
		return nil
	}
	var m SessionModel
	if json.Unmarshal(data, &m) != nil || m.ID == "" {
		return nil
	}
	return &m
}

// Context is a session's context window use: tokens in it, the model's window, and the size
// at which Claude Code auto-compacts.
type Context struct {
	Tokens  int64 `json:"tokens"`
	Size    int64 `json:"size"`
	Compact int64 `json:"compact"`
}

// parseContext reads the status line's context_window. The auto-compact point isn't in it, so it
// comes from compactAt.
func parseContext(data []byte) *Context {
	var in struct {
		CW struct {
			Tokens int64 `json:"total_input_tokens"`
			Size   int64 `json:"context_window_size"`
		} `json:"context_window"`
	}
	if json.Unmarshal(data, &in) != nil || in.CW.Size <= 0 {
		return nil
	}
	return &Context{Tokens: in.CW.Tokens, Size: in.CW.Size, Compact: compactAt(in.CW.Size)}
}

// compactAt is where Claude Code auto-compacts: CLAUDE_AUTOCOMPACT_PCT_OVERRIDE percent (95 unset)
// of the window (autoCompactWindow in Claude Code's settings, capped at the model's) less the
// 20k it reserves for output. Past compactions at 75% of 500k landed at ~363k, which this matches.
func compactAt(size int64) int64 {
	window := size
	var st struct {
		Window int64 `json:"autoCompactWindow"`
	}
	if data, err := os.ReadFile(claudeSettingsPath()); err == nil && json.Unmarshal(data, &st) == nil && st.Window > 0 {
		window = min(st.Window, size)
	}
	return compactPoint(window, os.Getenv)
}

// compactPoint applies the auto-compact rule to a window: CLAUDE_AUTOCOMPACT_PCT_OVERRIDE percent
// (95 unset) of the window less the 20k reserved for output.
func compactPoint(window int64, env func(string) string) int64 {
	pct := int64(95)
	if n, err := strconv.ParseInt(env("CLAUDE_AUTOCOMPACT_PCT_OVERRIDE"), 10, 64); err == nil && n >= 1 && n <= 100 {
		pct = n
	}
	return max(window-20000, 0) * pct / 100
}

func parseLimits(data []byte) map[string]Limit {
	var in struct {
		RateLimits map[string]struct {
			Pct   *float64 `json:"used_percentage"`
			Reset float64  `json:"resets_at"`
		} `json:"rate_limits"`
	}
	if json.Unmarshal(data, &in) != nil {
		return nil
	}
	out := map[string]Limit{}
	for src, key := range map[string]string{"five_hour": "session", "seven_day": "week"} {
		if w, ok := in.RateLimits[src]; ok && w.Pct != nil {
			out[key] = Limit{*w.Pct, int64(w.Reset)}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// sessionContext returns the context use last recorded for a session, or nil.
func sessionContext(name string) *Context {
	data, err := os.ReadFile(filepath.Join(contextDir(), name+".json"))
	if err != nil {
		return nil
	}
	var c Context
	if json.Unmarshal(data, &c) != nil || c.Size <= 0 {
		return nil
	}
	return &c
}

// planLimits returns the usage last recorded by `tether limits`, or nil.
func planLimits() map[string]Limit {
	data, err := os.ReadFile(limitsPath())
	if err != nil {
		return nil
	}
	var l map[string]Limit
	if json.Unmarshal(data, &l) != nil || len(l) == 0 {
		return nil
	}
	return l
}

func readStates() map[string]HookState {
	states := map[string]HookState{}
	entries, _ := os.ReadDir(sessionsDir())
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !validName(name) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(sessionsDir(), e.Name()))
		if err != nil {
			continue
		}
		var st HookState
		if json.Unmarshal(data, &st) == nil {
			states[name] = st
		}
	}
	return states
}

// reapStates deletes state for sessions that no longer exist, plus temp files left by a
// hook that died mid-write. The grace period covers a session that is still starting. keep (may be
// nil) names sessions to leave alone though tmux doesn't list them: a chat a model switch is
// restarting is gone for a moment, and its files (argv, uploads, held messages) must survive it.
func reapStates(live []Session, keep func(name string) bool) {
	alive := map[string]bool{}
	for _, s := range live {
		alive[s.Name+".json"] = true
	}
	kept := func(file string) bool {
		name := strings.TrimSuffix(file, ".json")
		return keep != nil && validName(name) && keep(name)
	}
	entries, _ := os.ReadDir(sessionsDir())
	for _, e := range entries {
		if alive[e.Name()] || kept(e.Name()) {
			continue
		}
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > 30*time.Second {
			os.Remove(filepath.Join(sessionsDir(), e.Name()))
		}
	}
	// files uploaded from the page, the web-use and seen marks, queued renames and context use go away with their session
	for _, dir := range []string{uploadsDir(), webUseDir(), seenDir(), renameDir(), contextDir(), modelDir(), argvDir(), heldDir(), qwenDir()} {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if alive[e.Name()+".json"] || alive[e.Name()] || kept(e.Name()) { // context files are named like the session's
				continue
			}
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > 30*time.Second {
				os.RemoveAll(filepath.Join(dir, e.Name()))
			}
		}
	}
	pruneUploads()
}

// uploadMaxAge is how long a file uploaded from the page is kept while its session runs on.
const uploadMaxAge = 7 * 24 * time.Hour

var lastUploadPrune time.Time

// pruneUploads deletes uploads older than uploadMaxAge from live sessions, at most once an hour.
func pruneUploads() {
	if time.Since(lastUploadPrune) < time.Hour {
		return
	}
	lastUploadPrune = time.Now()
	dirs, _ := os.ReadDir(uploadsDir())
	for _, d := range dirs {
		files, _ := os.ReadDir(filepath.Join(uploadsDir(), d.Name()))
		for _, f := range files {
			if info, err := f.Info(); err == nil && time.Since(info.ModTime()) > uploadMaxAge {
				os.Remove(filepath.Join(uploadsDir(), d.Name(), f.Name()))
			}
		}
	}
}

// sessionState is the state shown for a live session.
func sessionState(s Session, st HookState) string {
	switch {
	case st.State == "":
		return "running"
	case st.State == "working" && time.Since(s.Activity) > idleAfter:
		return "idle"
	}
	return st.State
}
