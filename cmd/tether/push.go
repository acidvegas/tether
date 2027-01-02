// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/push.go

package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// Desktop Chrome User-Agent, so pushes don't announce the tool sending them.
const pushUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/154.0.0.0 Safari/537.36"

func pushConfigPath() string {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "tether", "ntfy.env")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "tether", "ntfy.env")
}

// pushConfig reads NTFY_URL, NTFY_TOPIC, NTFY_TOKEN and TETHER_URL; no file means pushes are off.
func pushConfig() map[string]string {
	cfg := readEnv(pushConfigPath())
	if cfg["NTFY_URL"] == "" || cfg["NTFY_TOPIC"] == "" {
		return nil
	}
	return cfg
}

// pushOffPath exists while phone alerts are turned off in Settings.
func pushOffPath() string { return filepath.Join(stateDir(), "push-off") }

func pushOff() bool {
	_, err := os.Stat(pushOffPath())
	return err == nil
}

// The kinds of phone alert, each with its own switch in Settings.
const (
	pushNeeds  = "needs"  // Claude asks something
	pushDone   = "done"   // Claude finished its turn
	pushError  = "error"  // an API error or the safeguards stopped Claude
	pushLogin  = "login"  // Claude Code's login expired or is about to
	pushOnline = "online" // tether can be reached again
	pushPIN    = "pin"    // wrong PINs locked sign-in, or something about who uses the glasses
)

var pushKinds = []string{pushNeeds, pushDone, pushError, pushLogin, pushOnline, pushPIN}

// pushMutedPath lists the kinds turned off in Settings, separated by spaces.
func pushMutedPath() string { return filepath.Join(stateDir(), "push-muted") }

func pushMuted() []string {
	data, _ := os.ReadFile(pushMutedPath())
	return append([]string{}, strings.Fields(string(data))...)
}

// pushWanted reports whether alerts of a kind go out: ntfy is set up, and neither is switched off.
func pushWanted(kind string) bool {
	return pushConfig() != nil && !pushOff() && !slices.Contains(pushMuted(), kind)
}

// handlePushState says whether ntfy is set up and whether alerts are on.
func (s *server) handlePushState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"ready": pushConfig() != nil, "on": !pushOff(), "muted": pushMuted()})
}

// handlePush turns phone alerts on or off for every session: all of them, or one kind.
func (s *server) handlePush(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind string `json:"kind"`
		On   bool   `json:"on"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Kind != "" {
		if !slices.Contains(pushKinds, req.Kind) {
			httpError(w, errors.New("unknown kind of alert"), http.StatusBadRequest)
			return
		}
		muted := slices.DeleteFunc(pushMuted(), func(k string) bool { return k == req.Kind })
		if !req.On {
			muted = append(muted, req.Kind)
		}
		if err := writeAtomic(pushMutedPath(), []byte(strings.Join(muted, " "))); err != nil {
			httpError(w, err, http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"on": !pushOff(), "muted": muted})
		return
	}
	if req.On {
		os.Remove(pushOffPath())
	} else {
		writeAtomic(pushOffPath(), nil)
	}
	writeJSON(w, map[string]bool{"on": !pushOff()})
}

// startPush sends the alert from a detached child, so the hook returns at once and a slow or
// unreachable ntfy server never holds up Claude. With buttons, it carries answer buttons for the
// prompt the session is waiting on. The body goes in on stdin, as every user of the machine can see a
// command's arguments and it can be Claude's reply.
func startPush(kind, name, title, body string, buttons bool) {
	if !pushWanted(kind) {
		return
	}
	self, err := os.Executable()
	if err != nil {
		return
	}
	args := []string{"push", "--kind", kind, name, title, "-"}
	if buttons {
		args = append(args, "buttons")
	}
	r, w, err := os.Pipe()
	if err != nil {
		return
	}
	defer w.Close()
	cmd := exec.Command(self, args...)
	cmd.Stdin = r
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Start()
	r.Close()
	if err == nil {
		w.WriteString(body) // short enough for the pipe to hold, so this doesn't wait for the child
		cmd.Process.Release()
	}
}

// turnPush is the alert for a turn that just ended, from what the Stop or StopFailure hook says: the
// transcript doesn't have the last line yet. kind is the API error that stopped it, or empty.
func turnPush(name string, kind json.RawMessage, text string) (push, title, body string) {
	var k string
	json.Unmarshal(kind, &k)
	switch {
	case k == "authentication_failed":
		return pushLogin, name + " needs you to sign in", "Claude Code's login expired. Open the session in Tether to sign in again."
	case k != "" && (strings.Contains(text, "anthropic.com/legal/aup") || strings.Contains(text, "'s safeguards flagged")):
		return pushError, name + " stopped", blockedText(text)
	case k != "":
		return pushError, name + " stopped", errorText(kind, text)
	}
	return pushDone, name + " finished", clip(cmp.Or(strings.TrimSpace(text), "Claude finished its turn."), 300)
}

// pushedDir holds one file per session whose "needs you" alert is still on the phone.
func pushedDir() string { return filepath.Join(stateDir(), "pushed") }

// pushSeq is the ntfy sequence ID of a session's "needs you" alert. A newer alert for the session
// replaces the old one on the phone, and deleting it by this ID takes it off once answered.
func pushSeq(name string) string { return "tether-" + name }

// startUnpush deletes a session's "needs you" alert from a detached child, when one was sent.
func startUnpush(name string) {
	if _, err := os.Stat(filepath.Join(pushedDir(), name)); err != nil || pushConfig() == nil {
		return
	}
	self, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(self, "push", "--delete", name)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() == nil {
		cmd.Process.Release()
	}
}

// pushPriority is the ntfy priority for an alert kind: 3 (default) for a finished turn, which can
// wait, and 4 (high) for everything else.
func pushPriority(kind string) int {
	if kind == pushDone {
		return 3
	}
	return 4
}

// pushTags are the ntfy tags (emoji shortcodes) for an alert kind.
func pushTags(kind string) []string {
	switch kind {
	case pushNeeds:
		return []string{"robot", "raising_hand"}
	case pushError:
		return []string{"robot", "warning"}
	case pushDone:
		return []string{"robot", "white_check_mark"}
	}
	return []string{"robot"}
}

// pushMsg is an ntfy alert; tapping it opens the named session, or the home screen with no name.
func pushMsg(cfg map[string]string, kind, name, title, body string) map[string]any {
	msg := map[string]any{"title": title, "message": body, "priority": pushPriority(kind), "tags": pushTags(kind)}
	if cfg["TETHER_URL"] != "" {
		click := strings.TrimRight(cfg["TETHER_URL"], "/") + "/"
		if name != "" {
			click += "#/s/" + name
		}
		msg["click"] = click
		msg["icon"] = strings.TrimRight(cfg["TETHER_URL"], "/") + "/icons/icon-192.png"
	}
	return msg
}

// cmdPush posts one alert to ntfy; tapping it opens the session in the web UI. "--delete name"
// deletes the session's alert instead (ntfy 2.16 or later; older servers ignore it).
func cmdPush(args []string) {
	cfg := pushConfig()
	kind := ""
	if len(args) >= 2 && args[0] == "--kind" { // startPush says which kind of alert this is
		kind, args = args[1], args[2:]
	}
	if cfg != nil && len(args) == 2 && args[0] == "--delete" && validName(args[1]) {
		os.Remove(filepath.Join(pushedDir(), args[1]))
		unpublish(cfg, pushSeq(args[1]))
		return
	}
	if cfg == nil || len(args) < 3 || len(args) > 4 || (args[0] != "" && !validName(args[0])) { // no name: opens the home screen
		return
	}
	body := args[2]
	if body == "-" { // see startPush
		data, _ := io.ReadAll(io.LimitReader(os.Stdin, 64<<10))
		body = string(data)
	}
	title, private := args[1], args[0] != "" && isPrivate(args[0])
	if private {
		title, body = privateAlert(args[0], title, body)
	}
	msg := pushMsg(cfg, kind, args[0], title, body)
	if len(args) == 4 && args[3] == "buttons" && args[0] != "" {
		if acts := pushActions(cfg, args[0]); len(acts) > 0 && !private { // they say what it asks
			msg["actions"] = acts
		}
		msg["sequence_id"] = pushSeq(args[0]) // a "needs you" alert: deleted once answered
		os.MkdirAll(pushedDir(), 0o700)
		os.WriteFile(filepath.Join(pushedDir(), args[0]), nil, 0o600)
	}
	publish(cfg, msg)
}
