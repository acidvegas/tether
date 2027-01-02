// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/install.go

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/term"
)

// `tether install` sets tether up for this user: the binary in ~/.local/bin, a service that runs the
// web UI from boot, the Claude Code hooks, and a line in the shell's startup file (see shell.go).
// `tether uninstall` takes them out again. Neither touches running sessions, or a service file that
// is already there.

const systemdUnit = `# tether web UI, written by "tether install"

[Unit]
Description=tether - Claude Code sessions in tmux, web UI

[Service]
# A login shell gives web-launched sessions the same PATH and environment as a terminal.
ExecStart=@SHELL@ -lic 'exec @COMMAND@'
Restart=on-failure
RestartSec=5
# Only stop tether itself: the tmux server holding the Claude sessions may live in this cgroup and must survive restarts.
KillMode=process

[Install]
WantedBy=default.target
`

const launchdPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!-- tether web UI, written by "tether install" -->
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>tether</string>
	<!-- A login shell gives web-launched sessions the same PATH and environment as a terminal. -->
	<key>ProgramArguments</key>
	<array>
		<string>@SHELL@</string>
		<string>-lic</string>
		<string>exec @COMMAND@</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<!-- restart only if it fails, like Restart=on-failure -->
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ThrottleInterval</key>
	<integer>5</integer>
	<!-- Only stop tether itself: the tmux server holding the Claude sessions must survive restarts. -->
	<key>AbandonProcessGroup</key>
	<true/>
	<key>StandardOutPath</key>
	<string>@HOME@/Library/Logs/tether.log</string>
	<key>StandardErrorPath</key>
	<string>@HOME@/Library/Logs/tether.log</string>
</dict>
</plist>
`

func installedBin() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "bin", "tether")
}

func servicePath() string {
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "LaunchAgents", "tether.plist")
	}
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "systemd", "user", "tether.service")
	}
	return filepath.Join(home, ".config", "systemd", "user", "tether.service")
}

// plainRe is what can go into the service file as it is: the command passes through systemd's or
// launchd's own quoting and then a shell's.
var plainRe = regexp.MustCompile(`^[A-Za-z0-9/._:@+=,\[\]-]+$`)

// serviceFile is the service that runs tether with these serve arguments.
func serviceFile(bin string, args []string) (string, error) {
	shell := os.Getenv("SHELL")
	if b := filepath.Base(shell); b != "zsh" && b != "bash" { // other shells take other flags
		shell = "/bin/bash"
		if runtime.GOOS == "darwin" {
			shell = "/bin/zsh"
		}
	}
	home, _ := os.UserHomeDir()
	for _, a := range append([]string{shell, bin, home}, args...) {
		if !plainRe.MatchString(a) {
			return "", fmt.Errorf("%q has characters a service file can't take", a)
		}
	}
	text := systemdUnit
	if runtime.GOOS == "darwin" {
		text = launchdPlist
	}
	return strings.NewReplacer("@SHELL@", shell, "@COMMAND@", strings.Join(append([]string{bin, "serve"}, args...), " "), "@HOME@", home).Replace(text), nil
}

// listenRe finds the address in a service file, also one written by hand.
var listenRe = regexp.MustCompile(`-listen[ =]([^\s'"<]+)`)

// ask asks a yes or no question on the terminal; Enter is yes.
func ask(question string) bool {
	fmt.Print("\n" + question + " [Y/n] ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	a := strings.ToLower(strings.TrimSpace(line))
	return line != "" && (a == "" || a == "y" || a == "yes")
}

// confirm asks whether to go on, unless yes was given already.
func confirm(yes bool) error {
	if yes {
		return nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("run it in a terminal, or add -yes")
	}
	if !ask("Continue?") {
		return errors.New("nothing was changed")
	}
	return nil
}

// runShown runs a command with its output and questions on this terminal.
func runShown(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func cmdInstall(args []string) error {
	fs := flag.NewFlagSet("install", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:3000", "address to listen on, or unix:/path for a private socket behind a proxy")
	root := fs.String("root", "", "the folder new sessions can be started in (default ~/dev if it exists, else your home folder)")
	skip := fs.Bool("skip-permissions", false, "start web-launched sessions with --dangerously-skip-permissions")
	insecure := fs.Bool("insecure", false, "let other machines connect without a PIN")
	yes := fs.Bool("yes", false, "don't ask first")
	fs.Parse(args)
	if os.Geteuid() == 0 {
		return errors.New("run it as your own user, not as root: tether runs as you")
	}

	// everything that can be wrong, before anything changes
	if ok, text := tmuxCheck(context.Background()); !ok {
		return errors.New("tmux: " + text)
	}
	if _, err := claudePath(); err != nil {
		return errors.New("Claude Code isn't installed: get it from https://claude.com/claude-code first")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if *root == "" {
		*root = filepath.Join(home, "dev")
		if info, err := os.Stat(*root); err != nil || !info.IsDir() {
			*root = home
		}
	}
	if *root, err = filepath.Abs(*root); err != nil {
		return err
	}
	if info, err := os.Stat(*root); err != nil || !info.IsDir() {
		return fmt.Errorf("-root %s: no such folder", *root)
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(self); err == nil {
		self = real
	}
	bin, service := installedBin(), servicePath()
	copyBin := true
	if real, err := filepath.EvalSymlinks(bin); err == nil && real == self {
		copyBin = false
	}
	serve := []string{"-listen", *listen, "-root", *root}
	if *skip {
		serve = append(serve, "-skip-permissions")
	}
	if *insecure {
		serve = append(serve, "-insecure")
	}
	unit, err := serviceFile(bin, serve)
	if err != nil {
		return err
	}
	old, oldErr := os.ReadFile(service)
	hasService := oldErr == nil
	if hasService { // someone's own setup: it stays as it is
		if m := listenRe.FindSubmatch(old); m != nil {
			*listen = string(m[1])
		}
		*insecure = strings.Contains(string(old), "-insecure")
	} else if !strings.HasPrefix(*listen, "unix:") {
		ln, err := net.Listen("tcp", *listen)
		if err != nil {
			return fmt.Errorf("can't listen on %s (%v): pick another address with -listen", *listen, err)
		}
		ln.Close()
	}
	movePIN()
	if !*insecure && openToNetwork(*listen) && new(pinLock).current() == nil {
		return errNoPIN(*listen)
	}
	settings := claudeSettingsPath()
	data, err := os.ReadFile(settings)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	missing, err := missingHooks(data)
	if err != nil {
		return err
	}
	noStatus, err := missingStatusLine(data)
	if err != nil {
		return err
	}
	withHooks, err := addHooks(data, bin)
	if err == nil && noStatus {
		withHooks, err = addStatusLine(withHooks, bin)
	}
	if err != nil {
		return err
	}
	rc := shellFile(os.Getenv("SHELL"))
	rcData, err := os.ReadFile(rc)
	if err != nil && rc != "" && !os.IsNotExist(err) {
		return err
	}

	fmt.Println("This will:")
	if copyBin {
		fmt.Printf("  - copy tether to %s\n", bin)
	}
	if hasService {
		fmt.Printf("  - restart the service you already have, %s (not changed)\n", service)
	} else {
		fmt.Printf("  - run the web UI on %s from boot, with %s\n", *listen, service)
	}
	if len(missing) > 0 {
		fmt.Printf("  - add this to the %s hooks in %s:\n\n      %s\n", strings.Join(missing, ", "), settings, hookEntry(bin, "      ", "  "))
	}
	if noStatus {
		fmt.Printf("  - set Claude Code's status line in %s to %s, which tells tether each chat's model, effort and usage\n", settings, statusLineCommand(bin))
	}
	if err := confirm(*yes); err != nil {
		return err
	}
	withShell := rcData
	var shellMessages []string
	for _, wrapper := range []struct {
		name, line string
		own        *regexp.Regexp
	}{
		{"claude", shellLine, ownClaudeRe},
		{"codex", codexShellLine, ownCodexRe},
	} {
		if rc == "" || strings.Contains(string(rcData), wrapper.line) {
			continue
		}
		if wrapper.own.Match(rcData) {
			shellMessages = append(shellMessages, fmt.Sprintf("%s already defines %s. To use Tether's wrapper, use:\n\n  %s\n", rc, wrapper.name, wrapper.line))
			continue
		}
		if *yes || ask(fmt.Sprintf("Should typing %s in a terminal open it in Tether? That adds this line to %s:\n\n      %s\n\nAdd it?", wrapper.name, rc, wrapper.line)) {
			withShell = addShellLine(withShell, wrapper.line)
			shellMessages = append(shellMessages, fmt.Sprintf("Typing %s in a new terminal now opens it in Tether.", wrapper.name))
		}
	}
	fmt.Println()

	if copyBin {
		program, err := os.ReadFile(self)
		if err != nil {
			return err
		}
		if err := writeAtomic(bin, program); err != nil { // a new file, so a running tether isn't disturbed
			return err
		}
		if err := os.Chmod(bin, 0o755); err != nil {
			return err
		}
	}
	if len(missing) > 0 || noStatus {
		if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
			return err
		}
		if err := saveFile(settings, withHooks); err != nil {
			return err
		}
	}
	if !bytes.Equal(withShell, rcData) {
		if err := saveFile(rc, withShell); err != nil {
			return err
		}
	}
	if !hasService {
		if err := os.MkdirAll(filepath.Dir(service), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(service, []byte(unit), 0o644); err != nil {
			return err
		}
	}
	if err := startService(service, hasService); err != nil {
		return fmt.Errorf("the service didn't start (%w). You can run the web UI yourself with: tether serve %s", err, strings.Join(serve, " "))
	}
	if !answers(*listen) {
		where := "journalctl --user -u tether"
		if runtime.GOOS == "darwin" {
			where = "~/Library/Logs/tether.log"
		}
		return fmt.Errorf("the service started but doesn't answer on %s: see %s", *listen, where)
	}

	if path, ok := strings.CutPrefix(*listen, "unix:"); ok {
		fmt.Printf("Tether is running on %s. Point your HTTPS proxy at it.\n", path)
	} else {
		fmt.Printf("Tether is running: open http://%s\n", *listen)
	}
	if !slices.Contains(filepath.SplitList(os.Getenv("PATH")), filepath.Dir(bin)) {
		fmt.Printf("Add %s to your PATH to use the tether command.\n", filepath.Dir(bin))
	}
	for _, message := range shellMessages {
		fmt.Println(message)
	}
	fmt.Println("To open it on your phone: https://tether.acid.vegas/docs.html#phone")
	return nil
}

// startService starts the service now and at boot, or restarts one that was there.
func startService(service string, existed bool) error {
	if runtime.GOOS == "darwin" {
		if existed {
			exec.Command("launchctl", "unload", service).Run() // not loaded is fine
		}
		return runShown("launchctl", "load", "-w", service)
	}
	if err := runShown("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	if err := runShown("systemctl", "--user", "enable", "tether"); err != nil {
		return err
	}
	if err := runShown("systemctl", "--user", "restart", "tether"); err != nil {
		return err
	}
	// without lingering, systemd only runs a user's services while they are logged in
	if out, err := exec.Command("loginctl", "show-user", fmt.Sprint(os.Getuid()), "-p", "Linger").Output(); err != nil || !bytes.Contains(out, []byte("Linger=yes")) {
		if runShown("loginctl", "enable-linger") != nil {
			fmt.Println("It only runs while you're logged in. To start it at boot: sudo loginctl enable-linger " + os.Getenv("USER"))
		}
	}
	return nil
}

// answers waits for the web UI to come up on an address.
func answers(listen string) bool {
	client := &http.Client{Timeout: 2 * time.Second}
	url := "http://" + listen + "/offline.html" // served without signing in
	if path, ok := strings.CutPrefix(listen, "unix:"); ok {
		path = strings.NewReplacer("$HOME", os.Getenv("HOME")).Replace(path)
		url = "http://localhost/offline.html"
		client.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", path)
		}}
	} else if host, port, err := net.SplitHostPort(listen); err == nil && (host == "" || host == "0.0.0.0" || host == "::") {
		url = "http://127.0.0.1:" + port + "/offline.html"
	}
	return waitCleared(15*time.Second, func() bool {
		resp, err := client.Get(url)
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
}

func cmdUninstall(args []string) error {
	fs := flag.NewFlagSet("uninstall", flag.ExitOnError)
	yes := fs.Bool("yes", false, "don't ask first")
	fs.Parse(args)
	if os.Geteuid() == 0 {
		return errors.New("run it as your own user, not as root")
	}
	bin, service, settings := installedBin(), servicePath(), claudeSettingsPath()
	data, err := os.ReadFile(settings)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	without, err := removeHooks(data)
	if err != nil {
		return err
	}
	rcs := map[string][]byte{} // startup files with tether's line, and their text without it
	for _, shell := range []string{"zsh", "bash"} {
		rc := shellFile(shell)
		if text, err := os.ReadFile(rc); err == nil && !bytes.Equal(removeShellLine(text), text) {
			rcs[rc] = removeShellLine(text)
		}
	}
	_, binErr := os.Lstat(bin)
	_, serviceErr := os.Stat(service)
	if binErr != nil && serviceErr != nil && bytes.Equal(without, data) && len(rcs) == 0 {
		return errors.New("tether isn't installed")
	}

	fmt.Println("This will:")
	if serviceErr == nil {
		fmt.Printf("  - stop the web UI and delete %s\n", service)
	}
	if !bytes.Equal(without, data) && installedStatusLine(statusLineOf(data)) {
		fmt.Printf("  - take tether's hooks and status line out of %s\n", settings)
	} else if !bytes.Equal(without, data) {
		fmt.Printf("  - take tether's hooks out of %s\n", settings)
	}
	for rc := range rcs {
		fmt.Printf("  - take Tether's shell wrappers out of %s\n", rc)
	}
	if binErr == nil {
		fmt.Printf("  - delete %s\n", bin)
	}
	fmt.Println("Your sessions keep running, and your settings stay in ~/.config/tether and ~/.local/state/tether.")
	if err := confirm(*yes); err != nil {
		return err
	}

	if serviceErr == nil {
		if runtime.GOOS == "darwin" {
			runShown("launchctl", "unload", "-w", service)
		} else {
			runShown("systemctl", "--user", "disable", "--now", "tether")
		}
		if err := os.Remove(service); err != nil {
			return err
		}
		if runtime.GOOS != "darwin" {
			exec.Command("systemctl", "--user", "daemon-reload").Run()
		}
	}
	if !bytes.Equal(without, data) {
		if err := saveFile(settings, without); err != nil {
			return err
		}
	}
	for rc, text := range rcs {
		if err := saveFile(rc, text); err != nil {
			return err
		}
	}
	if binErr == nil {
		if err := os.Remove(bin); err != nil {
			return err
		}
	}
	fmt.Println("Tether is uninstalled.")
	return nil
}

// removeHooks takes `tether hook` out of settings.json, and the lists it leaves empty. Like addHooks
// it only cuts text, so the rest of the file stays exactly as it was.
func removeHooks(data []byte) ([]byte, error) {
	if _, err := missingHooks(data); err != nil {
		return nil, err
	}
	for _, ev := range jsonItems(data, "hooks") {
		at := func() []jsonItem { return jsonItems(data, "hooks", ev.key) }
		for i := len(at()) - 1; i >= 0; i-- {
			inner := func() []jsonItem { return jsonItems(data, "hooks", ev.key, i, "hooks") }
			had := len(inner())
			for j := had - 1; j >= 0; j-- {
				var h struct {
					Command string `json:"command"`
				}
				if x := inner()[j]; json.Unmarshal(data[x.value:x.end], &h) == nil && tetherHookRe.MatchString(h.Command) {
					data = x.cut(data)
				}
			}
			if had > 0 && len(inner()) == 0 {
				data = at()[i].cut(data)
				if len(at()) == 0 {
					for _, x := range jsonItems(data, "hooks") {
						if x.key == ev.key {
							data = x.cut(data)
							break
						}
					}
				}
			}
		}
	}
	if len(jsonItems(data, "hooks")) == 0 {
		for _, x := range jsonItems(data) {
			if x.key == "hooks" {
				data = x.cut(data)
				break
			}
		}
	}
	for _, x := range jsonItems(data) { // the status line install set, not one of your own
		var sl struct {
			Command string `json:"command"`
		}
		if x.key == "statusLine" && json.Unmarshal(data[x.value:x.end], &sl) == nil && installedStatusLine(sl.Command) {
			data = x.cut(data)
			break
		}
	}
	if len(bytes.TrimSpace(data)) > 0 && !json.Valid(data) {
		return nil, errors.New("settings.json has an unusual layout, so the hooks have to be removed by hand")
	}
	return data, nil
}

// The status line is how Claude Code tells tether each chat's model and effort, and the plan and
// context use (see cmdLimits). Install sets it to `tether limits` only when there is none: a status
// line of your own stays as it is, and passes the JSON on to tether itself (see the docs).

// installedStatusLine says whether a status line command is the one install writes: a tether
// binary, quoted as statusLineCommand does or not at all, then limits, and nothing else. A line of
// your own that ends in `tether limits`, like "cat | tether limits", isn't.
func installedStatusLine(cmd string) bool {
	bin, ok := strings.CutSuffix(strings.TrimSpace(cmd), " limits")
	if !ok || bin == "" {
		return false
	}
	if inner, quoted := strings.CutPrefix(bin, "'"); quoted {
		if bin, ok = strings.CutSuffix(inner, "'"); !ok || strings.Contains(strings.ReplaceAll(bin, `'\''`, ""), "'") {
			return false
		}
		bin = strings.ReplaceAll(bin, `'\''`, "'")
	} else if strings.ContainsFunc(bin, func(r rune) bool {
		return !strings.ContainsRune("/._-+", r) && (r < '0' || r > '9') && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z')
	}) {
		return false // statusLineCommand quotes anything else
	}
	return strings.HasPrefix(filepath.Base(bin), "tether")
}

// statusLineOf is the status line command in settings.json, "" without one.
func statusLineOf(data []byte) string {
	var in struct {
		StatusLine struct {
			Command string `json:"command"`
		} `json:"statusLine"`
	}
	json.Unmarshal(data, &in)
	return in.StatusLine.Command
}

// missingStatusLine tells whether settings.json has no status line at all.
func missingStatusLine(data []byte) (bool, error) {
	var in map[string]json.RawMessage
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &in); err != nil {
			return false, fmt.Errorf("Claude Code's settings.json can't be read: %w", err)
		}
	}
	_, ok := in["statusLine"]
	return !ok, nil
}

// statusLineCommand is the status line command that runs the tether at self.
func statusLineCommand(self string) string {
	if strings.ContainsFunc(self, func(r rune) bool {
		return !strings.ContainsRune("/._-+", r) && (r < '0' || r > '9') && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z')
	}) {
		self = "'" + strings.ReplaceAll(self, "'", `'\''`) + "'"
	}
	return self + " limits"
}

// addStatusLine sets the status line to `tether limits`, run from bin, when there is none. Like
// addHooks it only inserts text, so the rest of the file stays exactly as it was.
func addStatusLine(data []byte, bin string) ([]byte, error) {
	if missing, err := missingStatusLine(data); err != nil || !missing {
		return data, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		data = []byte("{}\n")
	}
	indent := "  "
	if m := regexp.MustCompile(`\n([ \t]+)"`).FindSubmatch(data); m != nil {
		indent = string(m[1])
	}
	at, ok := jsonClose(data)
	if !ok {
		return nil, errors.New("settings.json has an unusual layout, so the status line has to be set by hand")
	}
	cmd, _ := json.Marshal(statusLineCommand(bin))
	head := bytes.TrimRight(data[:at], " \t\r\n")
	comma := ","
	if head[len(head)-1] == '{' {
		comma = ""
	}
	data = slices.Concat(head, []byte(comma+"\n"+indent+`"statusLine": {"type": "command", "command": `+string(cmd)+"}\n"), data[at:])
	if missing, err := missingStatusLine(data); err != nil || missing {
		return nil, errors.New("settings.json has an unusual layout, so the status line has to be set by hand")
	}
	return data, nil
}

// jsonItem is where one element of a JSON object or array sits in the text: from start (its key, in
// an object) over value to end.
type jsonItem struct {
	key               string
	start, value, end int
}

// cut takes the element out of the text with the comma that goes with it.
func (x jsonItem) cut(data []byte) []byte {
	const space = " \t\r\n"
	head, tail := bytes.TrimRight(data[:x.start], space), data[x.end:]
	if bytes.HasSuffix(head, []byte(",")) {
		head = head[:len(head)-1]
	} else if next := bytes.TrimLeft(tail, space); bytes.HasPrefix(next, []byte(",")) {
		tail = next[1:]
	}
	return slices.Concat(head, tail)
}

// jsonItems lists the elements of the object or array at a path of keys and indexes, none when there
// is no such thing.
func jsonItems(data []byte, path ...any) []jsonItem {
	from := 0
	for {
		dec := json.NewDecoder(bytes.NewReader(data[from:]))
		t, err := dec.Token()
		if err != nil || (t != json.Delim('{') && t != json.Delim('[')) {
			return nil
		}
		var items []jsonItem
		for dec.More() {
			var x jsonItem
			if t == json.Delim('{') {
				before := from + int(dec.InputOffset())
				k, err := dec.Token()
				if err != nil {
					return nil
				}
				x.key, _ = k.(string)
				x.start = before + bytes.IndexByte(data[before:], '"')
			}
			var raw json.RawMessage
			if dec.Decode(&raw) != nil {
				return nil
			}
			x.end = from + int(dec.InputOffset())
			x.value = x.end - len(raw)
			if t == json.Delim('[') {
				x.start = x.value
			}
			items = append(items, x)
		}
		if len(path) == 0 {
			return items
		}
		i := -1
		switch p := path[0].(type) {
		case string:
			i = slices.IndexFunc(items, func(x jsonItem) bool { return x.key == p })
		case int:
			i = p
		}
		if i < 0 || i >= len(items) {
			return nil
		}
		from, path = items[i].value, path[1:]
	}
}
