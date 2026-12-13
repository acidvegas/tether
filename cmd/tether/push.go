// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/push.go

package main

import (
	"bufio"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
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
	f, err := os.Open(pushConfigPath())
	if err != nil {
		return nil
	}
	defer f.Close()
	cfg := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if ok && !strings.HasPrefix(k, "#") {
			cfg[k] = strings.Trim(v, `"'`)
		}
	}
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

// handlePushState says whether ntfy is set up and whether alerts are on.
func (s *server) handlePushState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]bool{"ready": pushConfig() != nil, "on": !pushOff()})
}

// handlePush turns phone alerts on or off for every session.
func (s *server) handlePush(w http.ResponseWriter, r *http.Request) {
	var req struct {
		On bool `json:"on"`
	}
	if !readJSON(w, r, &req) {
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
// prompt the session is waiting on.
func startPush(name, title, body string, buttons bool) {
	if pushConfig() == nil || pushOff() {
		return
	}
	self, err := os.Executable()
	if err != nil {
		return
	}
	args := []string{"push", name, title, body}
	if buttons {
		args = append(args, "buttons")
	}
	cmd := exec.Command(self, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() == nil {
		cmd.Process.Release()
	}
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

// cmdPush posts one alert to ntfy; tapping it opens the session in the web UI. "--delete name"
// deletes the session's alert instead (ntfy 2.16 or later; older servers ignore it).
func cmdPush(args []string) {
	cfg := pushConfig()
	if cfg != nil && len(args) == 2 && args[0] == "--delete" && validName(args[1]) {
		os.Remove(filepath.Join(pushedDir(), args[1]))
		unpublish(cfg, pushSeq(args[1]))
		return
	}
	if cfg == nil || len(args) < 3 || len(args) > 4 || (args[0] != "" && !validName(args[0])) { // no name: opens the home screen
		return
	}
	msg := map[string]any{"title": args[1], "message": args[2], "priority": 4, "tags": []string{"robot"}}
	if cfg["TETHER_URL"] != "" {
		click := strings.TrimRight(cfg["TETHER_URL"], "/") + "/"
		if args[0] != "" {
			click += "#/s/" + args[0]
		}
		msg["click"] = click
		msg["icon"] = strings.TrimRight(cfg["TETHER_URL"], "/") + "/icons/icon-192.png"
	}
	if len(args) == 4 && args[3] == "buttons" && args[0] != "" {
		if acts := pushActions(cfg, args[0]); len(acts) > 0 {
			msg["actions"] = acts
		}
		msg["sequence_id"] = pushSeq(args[0]) // a "needs you" alert: deleted once answered
		os.MkdirAll(pushedDir(), 0o700)
		os.WriteFile(filepath.Join(pushedDir(), args[0]), nil, 0o600)
	}
	publish(cfg, msg)
}
