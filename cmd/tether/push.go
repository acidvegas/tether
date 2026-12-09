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
	"time"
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

// startPush sends the alert from a detached child, so the hook returns at once and a slow or
// unreachable ntfy server never holds up Claude.
func startPush(name, title, body string) {
	if pushConfig() == nil {
		return
	}
	self, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(self, "push", name, title, body)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() == nil {
		cmd.Process.Release()
	}
}

// cmdPush posts one alert to ntfy; tapping it opens the session in the web UI.
func cmdPush(args []string) {
	cfg := pushConfig()
	if cfg == nil || len(args) != 3 || (args[0] != "" && !validName(args[0])) { // no name: opens the home screen
		return
	}
	req, err := http.NewRequest("POST", strings.TrimRight(cfg["NTFY_URL"], "/")+"/"+cfg["NTFY_TOPIC"], strings.NewReader(args[2]))
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", pushUA)
	req.Header.Set("Title", args[1])
	req.Header.Set("Priority", "high")
	req.Header.Set("Tags", "robot")
	if cfg["NTFY_TOKEN"] != "" {
		req.Header.Set("Authorization", "Bearer "+cfg["NTFY_TOKEN"])
	}
	if cfg["TETHER_URL"] != "" {
		click := strings.TrimRight(cfg["TETHER_URL"], "/") + "/"
		if args[0] != "" {
			click += "#/s/" + args[0]
		}
		req.Header.Set("Click", click)
		req.Header.Set("Icon", strings.TrimRight(cfg["TETHER_URL"], "/")+"/icons/icon-192.png")
	}
	client := &http.Client{Timeout: 15 * time.Second}
	if resp, err := client.Do(req); err == nil {
		resp.Body.Close()
	}
}
