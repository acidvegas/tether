// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/glasses.go

package main

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
	"rsc.io/qr"
)

// Even Realities G2 glasses. Their phone app has a Terminal Mode, which connects to a computer that
// answers a small HTTP API (Even's own program for it is even-terminal). tether answers the same API for
// its live sessions, on a port of its own, so the app needs nothing else. Off until `tether glasses`
// makes the token the app pairs with. The app connects to a plain HTTP address, so tether only listens
// where that's safe: on this machine's Tailscale address, which encrypts what goes over it, or on
// loopback with something else in front.
//
// Even's app reads everything that is sent, so it gets no more than the glasses need: no output of
// commands, no full paths, nothing about the computer, passwords and keys hidden (see redact.go), and
// next to nothing of a private session (see private.go). Only the phone that is paired gets in (see
// glassesdoor.go), and it can allow things once, not for good.

const (
	glassesPort   = "3457" // even-terminal has 3456, and both can run
	glassesAgent  = "claude"
	glassesBody   = 1 << 20 // most a request may send
	glassesFollow = 3 * time.Second
	glassesName   = "Tether" // what the app calls this computer, unless it's given another name
)

// glassesConfigPath holds GLASSES_TOKEN, and GLASSES_LISTEN, GLASSES_URL and GLASSES_NAME when they were set.
func glassesConfigPath() string { return filepath.Join(filepath.Dir(pushConfigPath()), "glasses.env") }

// tailscaleIP is this machine's Tailscale IPv4 address. Other networks use the same range, so it has to be on
// the interface that also has one of Tailscale's own IPv6 addresses or its name, or be what tailscale says.
func tailscaleIP() (netip.Addr, bool) {
	ifaces, _ := net.Interfaces()
	var found []netip.Addr
	for _, i := range ifaces {
		addrs, _ := i.Addrs()
		var ips []netip.Addr
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				ips = append(ips, p.Addr().Unmap())
			}
		}
		if ip, ok := tailscaleAddr(i.Name, ips); ok {
			return ip, true
		}
		found = append(found, ips...)
	}
	if !slices.ContainsFunc(found, isTailscale) {
		return netip.Addr{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second) // IPv6 is off, and on macOS the interface is just a number
	defer cancel()
	out, _ := exec.CommandContext(ctx, "tailscale", "ip", "-4").Output()
	ip, err := netip.ParseAddr(strings.TrimSpace(string(out)))
	return ip, err == nil && slices.Contains(found, ip)
}

var (
	tailscaleV4 = netip.MustParsePrefix("100.64.0.0/10")
	tailscaleV6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
)

func isTailscale(ip netip.Addr) bool { return tailscaleV4.Contains(ip) || tailscaleV6.Contains(ip) }

// tailscaleAddr returns the IPv4 address among an interface's, if that is Tailscale's.
func tailscaleAddr(name string, ips []netip.Addr) (netip.Addr, bool) {
	if !strings.HasPrefix(name, "tailscale") && !slices.ContainsFunc(ips, tailscaleV6.Contains) {
		return netip.Addr{}, false
	}
	i := slices.IndexFunc(ips, tailscaleV4.Contains)
	if i < 0 {
		return netip.Addr{}, false
	}
	return ips[i], true
}

// checkGlassesListen refuses an address where the token would cross a network unencrypted.
func checkGlassesListen(addr string) error {
	a, err := netip.ParseAddrPort(addr)
	if err != nil || a.Port() == 0 {
		return fmt.Errorf("%s: give an IP address and a port, like 127.0.0.1:%s", addr, glassesPort)
	}
	if !a.Addr().IsLoopback() && !isTailscale(a.Addr()) {
		return fmt.Errorf("%s: other machines could read what goes to the glasses there, so it has to be this machine's Tailscale address or 127.0.0.1", addr)
	}
	return nil
}

// glassesListen is the address to listen on: the one that was set, or this machine's Tailscale one.
func glassesListen(cfg map[string]string) (string, error) {
	if addr := cfg["GLASSES_LISTEN"]; addr != "" {
		return addr, checkGlassesListen(addr)
	}
	ip, ok := tailscaleIP()
	if !ok {
		return "", errors.New("this machine has no Tailscale address: install Tailscale and sign in with \"tailscale up\"")
	}
	return net.JoinHostPort(ip.String(), glassesPort), nil
}

// pairingURL is what the QR code says: where the app connects, the token and a name for the computer.
func pairingURL(base, token, name string) string {
	q := "/?token=" + url.QueryEscape(token)
	if name = strings.TrimSpace(name); name != "" {
		r := []rune(name) // the app takes 30 characters
		q += "&name=" + strings.ReplaceAll(url.QueryEscape(string(r[:min(30, len(r))])), "+", "%20")
	}
	return strings.TrimRight(base, "/") + q
}

// qrText draws a QR code with half blocks, dark on light whatever the terminal's colors are.
func qrText(text string) (string, error) {
	code, err := qr.Encode(text, qr.L)
	if err != nil {
		return "", err
	}
	const margin = 4 // scanners need it
	var b strings.Builder
	for y := -margin; y < code.Size+margin; y += 2 {
		b.WriteString("\x1b[38;5;16;48;5;231m")
		for x := -margin; x < code.Size+margin; x++ {
			switch top, bottom := code.Black(x, y), code.Black(x, y+1); {
			case top && bottom:
				b.WriteString("█")
			case top:
				b.WriteString("▀")
			case bottom:
				b.WriteString("▄")
			default:
				b.WriteString(" ")
			}
		}
		b.WriteString("\x1b[0m\n")
	}
	return b.String(), nil
}

// cmdGlasses pairs glasses: it makes the token once, and shows the QR code. With --new it makes another
// token, which unpairs the glasses paired so far, and with --off it removes it. A running tether picks up
// the change by itself.
func cmdGlasses(args []string) error {
	fs := flag.NewFlagSet("glasses", flag.ContinueOnError)
	fresh := fs.Bool("new", false, "make a new token, which unpairs the glasses paired so far")
	off := fs.Bool("off", false, "turn it off and unpair every pair of glasses")
	listen := fs.String("listen", "", "listen here, not on the Tailscale address: 127.0.0.1:"+glassesPort+" with a proxy in front, or \"tailscale\" to go back")
	base := fs.String("url", "", "the address the phone connects to, if it isn't the one tether listens on")
	name := fs.String("name", "", "what the app calls this computer, when you pair more than one (default "+glassesName+")")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("usage: tether glasses [--new | --off] [-listen addr] [-url address] [-name name]")
	}
	if *off {
		if err := os.Remove(glassesConfigPath()); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := forgetPhone(); err != nil {
			return err
		}
		fmt.Println("Off: glasses can't connect any more. Run tether glasses to pair them again")
		return nil
	}

	cfg := readEnv(glassesConfigPath())
	if cfg == nil {
		cfg = map[string]string{}
	}
	if *listen == "tailscale" {
		delete(cfg, "GLASSES_LISTEN")
		delete(cfg, "GLASSES_URL")
	} else if *listen != "" {
		cfg["GLASSES_LISTEN"] = *listen
	}
	if *base != "" {
		u, err := url.Parse(*base)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.User != nil {
			return fmt.Errorf("-url %s: give just an address, like http://100.101.102.103:%s", *base, glassesPort)
		}
		cfg["GLASSES_URL"] = u.Scheme + "://" + u.Host
	}
	if n := strings.Join(strings.Fields(*name), " "); n != "" {
		cfg["GLASSES_NAME"] = n
	}
	if cfg["GLASSES_TOKEN"] == "" || *fresh {
		if err := forgetPhone(); err != nil {
			return err
		}
		k := make([]byte, 16)
		rand.Read(k)
		cfg["GLASSES_TOKEN"] = hex.EncodeToString(k)
	}
	addr, err := glassesListen(cfg)
	if err != nil {
		return err
	}
	at := cfg["GLASSES_URL"]
	if at == "" {
		if netip.MustParseAddrPort(addr).Addr().IsLoopback() {
			return errors.New("the phone can't reach " + addr + ": add -url with the address it connects to")
		}
		at = "http://" + addr
	}
	text := "# written by tether glasses\n"
	for _, k := range []string{"GLASSES_TOKEN", "GLASSES_LISTEN", "GLASSES_URL", "GLASSES_NAME"} {
		if cfg[k] != "" {
			text += k + "=" + cfg[k] + "\n"
		}
	}
	if err := writeAtomic(glassesConfigPath(), []byte(text)); err != nil {
		return err
	}

	link := pairingURL(at, cfg["GLASSES_TOKEN"], cmp.Or(cfg["GLASSES_NAME"], glassesName))
	switch phone := pairedPhone(cfg["GLASSES_TOKEN"]); {
	case phone == brokenPhone:
		return fmt.Errorf("%s can't be read: run tether glasses --new, and scan the new code", glassesPhonePath())
	case phone != "":
		fmt.Printf("A phone is paired already: %s. This code works on that one only. For another phone, run tether glasses --new\n\n", phone)
	}
	fmt.Println("Pair your Even Realities G2 glasses with this computer:")
	fmt.Println()
	fmt.Println("  1. Turn on Tailscale on your phone, signed in to the same account as this computer.")
	fmt.Println("  2. In the Even Realities app, turn on Terminal Mode in Settings.")
	fmt.Println("  3. Scan this there, and pick Claude as the agent:")
	fmt.Println()
	if term.IsTerminal(int(os.Stdout.Fd())) {
		if code, err := qrText(link); err == nil {
			fmt.Println(code)
		}
	}
	fmt.Println("  Or type it in:  address", at)
	fmt.Println("                  token  ", cfg["GLASSES_TOKEN"])
	fmt.Println()
	if netip.MustParseAddrPort(addr).Addr().IsLoopback() {
		fmt.Println("Every device comes through this computer here, so tether can't tell them apart: whoever is on your")
		fmt.Println("Tailscale network and has this code can type into Claude. Don't share it. tether glasses --off turns it off.")
	} else {
		fmt.Println("The first phone to connect with this code is the only one that can. Until then, don't share it: it can")
		fmt.Println("type into Claude. tether glasses --off turns it off.")
	}
	fmt.Println()
	if !glassesAnswer(addr, 10*time.Second) {
		return fmt.Errorf("nothing answers on %s yet: start the web UI, or restart it if it was running before this version was installed, and look in its log", addr)
	}
	fmt.Println("Ready: tether answers on", addr)
	return nil
}

// glassesAnswer waits for the running web UI to listen for glasses.
func glassesAnswer(addr string, wait time.Duration) bool {
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{}} // no proxy: it's this machine
	return waitCleared(wait, func() bool {
		resp, err := client.Get("http://" + addr + "/health")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		return resp.StatusCode == http.StatusOK && resp.Header.Get("Server") == "tether"
	})
}

// runGlasses listens for glasses while they're turned on. It looks at the settings every few seconds, so
// `tether glasses` takes effect in a running tether, and so does Tailscale coming up after it.
func (s *server) runGlasses(ctx context.Context) {
	var stop func()
	running, said := "", ""
	say := func(msg string) { // once, not every few seconds
		if msg != said {
			said = msg
			log.Print(msg)
		}
	}
	tick := time.NewTicker(glassesFollow)
	defer tick.Stop()
	for {
		want, token, addr, name := "", "", "", ""
		if cfg := readEnv(glassesConfigPath()); cfg["GLASSES_TOKEN"] != "" {
			var err error
			if addr, err = glassesListen(cfg); err != nil {
				say("glasses: " + err.Error())
			} else {
				token, name = cfg["GLASSES_TOKEN"], cmp.Or(cfg["GLASSES_NAME"], glassesName)
				want = addr + " " + token + " " + name
			}
		}
		if want != running {
			if stop != nil {
				stop()
				stop, running = nil, ""
				log.Print("glasses: stopped listening")
			}
			if want != "" {
				if ln, err := net.Listen("tcp", addr); err != nil {
					say("glasses: " + err.Error())
				} else {
					stop, running, said = s.serveGlasses(ctx, ln, token, name), want, ""
					log.Printf("glasses: listening on %s", addr)
				}
			}
		}
		select {
		case <-ctx.Done():
			if stop != nil {
				stop()
			}
			return
		case <-tick.C:
		}
	}
}

// serveGlasses answers the app on ln until the function it returns is called, which also ends its streams.
func (s *server) serveGlasses(ctx context.Context, ln net.Listener, token, name string) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	g := &glasses{s: s, ctx: ctx, name: name, door: newGlassesDoor(token), salt: []byte(token), feeds: map[string]*glassesFeed{}}
	srv := &http.Server{Handler: stalled(g), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}
	go srv.Serve(ln)
	return func() {
		cancel()
		srv.Close()
	}
}

// glasses is the API the Even Realities app talks to. A session's ID in it is its tether name, which stays
// the same when /clear or a resume gives the session another transcript. A private session has one that
// says nothing.
type glasses struct {
	s    *server
	ctx  context.Context
	name string // what it calls this computer
	door *glassesDoor
	salt []byte // for the IDs of private sessions

	mu    sync.Mutex
	feeds map[string]*glassesFeed
}

// glassesError is an error with the HTTP status the app expects for it.
type glassesError struct {
	status int
	text   string
}

func (e glassesError) Error() string { return e.text }

func (g *glasses) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Server", "tether")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	refuse := func(status int, code, text string) {
		h.Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": text}})
	}
	if !g.s.allowedHost(r.Host) {
		refuse(http.StatusForbidden, "unknown_host", "Unknown host")
		return
	}
	if _, _, err := glassesSender(r); err != nil { // it doesn't get to know what is here either
		refuse(err.status, "auth_failed", err.text)
		return
	}
	switch r.URL.Path {
	case "/":
		h.Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, "tether answers glasses here. Scan the code from \"tether glasses\" in the Even Realities app.\n")
		return
	case "/health":
		writeJSON(w, map[string]string{"status": "ok"})
		return
	}
	if err := g.door.enter(r); err != nil {
		if err.status == http.StatusUnauthorized {
			h.Set("WWW-Authenticate", "Bearer")
		}
		refuse(err.status, "auth_failed", err.text)
		return
	}

	method, run := http.MethodGet, (func(http.ResponseWriter, *http.Request) error)(nil)
	switch r.URL.Path {
	case "/api/providers":
		run = g.providers
	case "/api/info":
		run = g.info
	case "/api/sessions":
		run = g.sessions
	case "/api/status":
		run = g.status
	case "/api/messages":
		run = g.messages
	case "/api/events":
		run = g.events
	case "/api/prompt":
		method, run = http.MethodPost, g.prompt
	case "/api/interrupt":
		method, run = http.MethodPost, g.interrupt
	case "/api/permission-response":
		method, run = http.MethodPost, g.permission
	case "/api/question-response":
		method, run = http.MethodPost, g.question
	default:
		if id, ok := strings.CutPrefix(r.URL.Path, "/api/sessions/"); ok {
			if id, ok = strings.CutSuffix(id, "/history"); ok {
				run = func(w http.ResponseWriter, r *http.Request) error { return g.history(w, r, id) }
			}
		}
	}
	if run == nil {
		refuse(http.StatusNotFound, "not_found", "Not found")
		return
	}
	if r.Method != method {
		h.Set("Allow", method)
		httpError(w, errors.New("Method not allowed"), http.StatusMethodNotAllowed)
		return
	}
	err := glassesQuery(r)
	if err == nil {
		err = run(w, r)
	}
	if err != nil {
		var e glassesError
		if !errors.As(err, &e) {
			e.status = http.StatusInternalServerError
		}
		httpError(w, errors.New(glassesText(err.Error())), e.status)
	}
}

// glassesText is a text the way the glasses get it.
func glassesText(s string) string { return tildeHome(redact(s)) }

// glassesQuery refuses a value given twice, and another agent than Claude.
func glassesQuery(r *http.Request) error {
	for k, v := range r.URL.Query() {
		if len(v) > 1 {
			return glassesError{http.StatusBadRequest, "Duplicate " + k}
		}
	}
	return glassesProvider(r.URL.Query().Get("provider"))
}

func glassesProvider(id string) error {
	if id != "" && id != glassesAgent {
		return glassesError{http.StatusBadRequest, "Supported providers: " + glassesAgent}
	}
	return nil
}

// glassesNumber reads a whole number from the address.
func glassesNumber(r *http.Request, key string, def int64) (int64, error) {
	v := r.URL.Query().Get(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, glassesError{http.StatusBadRequest, key + " must be a nonnegative integer"}
	}
	return n, nil
}

// glassesInput is what the app posts; each request uses its own part of it.
type glassesInput struct {
	SessionID string          `json:"sessionId"`
	Provider  string          `json:"provider"`
	Text      string          `json:"text"`
	Cwd       string          `json:"cwd"`
	Decision  string          `json:"decision"`
	Answer    string          `json:"answer"`
	RequestID json.RawMessage `json:"requestId"`
}

func readGlassesInput(w http.ResponseWriter, r *http.Request) (in glassesInput, err error) {
	if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != "application/json" {
		return in, glassesError{http.StatusUnsupportedMediaType, "Content-Type must be application/json"}
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, glassesBody))
	if big := (*http.MaxBytesError)(nil); errors.As(err, &big) {
		return in, glassesError{http.StatusRequestEntityTooLarge, "Request body exceeds 1 MiB"}
	}
	if err != nil || json.Unmarshal(data, &in) != nil {
		return in, glassesError{http.StatusBadRequest, "Invalid JSON body"}
	}
	return in, glassesProvider(in.Provider)
}

func (g *glasses) providers(w http.ResponseWriter, r *http.Request) error {
	writeJSON(w, map[string]any{
		"providers":         []any{map[string]string{"id": glassesAgent, "displayName": "Claude"}},
		"extra":             map[string]string{"expose": "off"},
		"preferredProvider": glassesAgent,
		"hostName":          clip(g.name, 30),
	})
	return nil
}

// info says which model the newest session runs. The account and Claude Code's version stay out of it.
func (g *glasses) info(w http.ResponseWriter, r *http.Request) error {
	model := "Claude"
	if live, _, err := g.s.live(); err == nil && len(live) > 0 && g.s.sw != nil {
		if m := g.s.sw.model(newestSession(live).Name); m != nil {
			model = cmp.Or(m.Name, modelName(m.ID))
		}
	}
	writeJSON(w, map[string]any{"account": map[string]string{}, "model": model, "provider": glassesAgent, "version": "Unknown", "extra": map[string]string{"expose": "off"}})
	return nil
}

// id is what the app calls a session.
func (g *glasses) id(name string) string {
	if !isPrivate(name) {
		return name
	}
	mac := hmac.New(sha256.New, g.salt)
	mac.Write([]byte(name))
	return "private-" + hex.EncodeToString(mac.Sum(nil)[:8])
}

// glassesProject is the name of a session's project: its repo's folder, or the one it's in.
func glassesProject(l liveSession) string {
	dir := l.Cwd
	if root, _, ok := gitRoot(dir); ok {
		dir = root
	}
	if home, _ := os.UserHomeDir(); dir == home {
		return "home" // its name is the user's
	}
	return filepath.Base(dir)
}

// glassesFolder is what the app gets as a session's folder: the project's name, written like the full
// path it expects. It comes back in the app's requests.
func glassesFolder(l liveSession) string { return "/" + glassesProject(l) }

// sessionTime is when something was last said in a session, or when it started.
func sessionTime(l liveSession) time.Time {
	if l.Updated.IsZero() {
		return l.Created
	}
	return l.Updated
}

func newestSession(live []liveSession) liveSession {
	return slices.MaxFunc(live, func(a, b liveSession) int { return sessionTime(a).Compare(sessionTime(b)) })
}

// sessions lists the live sessions, the newest first.
func (g *glasses) sessions(w http.ResponseWriter, r *http.Request) error {
	limit, err := glassesNumber(r, "limit", 10)
	if err != nil {
		return err
	}
	live, _, err := g.s.live()
	if err != nil {
		return err
	}
	live = slices.Clone(live) // it's the shared list
	slices.SortStableFunc(live, func(a, b liveSession) int { return sessionTime(b).Compare(sessionTime(a)) })
	cwd := r.URL.Query().Get("cwd")
	list := []any{}
	for _, l := range live {
		if int64(len(list)) >= limit {
			break
		}
		id, title, folder := g.id(l.Name), glassesPrivate, "/private"
		if id == l.Name {
			title = strings.Join(strings.Fields(glassesText(cmp.Or(l.Title, l.Prompt))), " ")
			title, folder = glassesProject(l)+": "+clip(cmp.Or(title, "New session"), 100), glassesFolder(l)
		}
		if cwd != "" && filepath.Clean(cwd) != folder {
			continue
		}
		state := map[string]string{"working": "busy", "waiting": "awaiting"}[l.State]
		list = append(list, map[string]any{
			"id": id, "title": title, "timestamp": sessionTime(l).UTC().Format("2006-01-02T15:04:05.000Z"),
			"cwd": folder, "provider": glassesAgent, "status": cmp.Or(state, "idle"),
		})
	}
	writeJSON(w, map[string]any{"sessions": list})
	return nil
}

// history returns the last things said in a session, at most 10.
func (g *glasses) history(w http.ResponseWriter, r *http.Request, id string) error {
	limit, err := glassesNumber(r, "limit", 10)
	if err != nil {
		return err
	}
	said := []map[string]string{}
	l, ok := g.session(id)
	if !ok {
		writeJSON(w, map[string]any{"history": said, "error": "Session not found"})
		return nil
	}
	if id != l.Name {
		said = append(said, map[string]string{"role": "assistant", "text": glassesPrivate + ". " + glassesElsewhere})
	} else if path, ok := sessionTranscript(l.Name); ok {
		events, _, err := readChat(path, -1)
		if err != nil {
			writeJSON(w, map[string]any{"history": said, "error": "History unavailable"})
			return nil
		}
		for _, e := range events {
			if role := map[string]string{"user": "user", "text": "assistant"}[e.K]; role != "" && strings.TrimSpace(e.Text) != "" {
				said = append(said, map[string]string{"role": role, "text": glassesText(e.Text)})
			}
		}
	}
	writeJSON(w, map[string]any{"history": said[max(0, len(said)-int(min(limit, 10))):]})
	return nil
}

// session finds the live session the app calls id. Unlike liveSessionNamed it doesn't count as using it: a
// stream stays open while nobody looks.
func (g *glasses) session(id string) (liveSession, bool) {
	live, _, err := g.s.live()
	if err != nil || id == "" {
		return liveSession{}, false
	}
	i := slices.IndexFunc(live, func(l liveSession) bool { return g.id(l.Name) == id })
	if i < 0 {
		return liveSession{}, false
	}
	return live[i], true
}

// feed returns the messages of a live session, and starts to follow it if nobody did yet.
func (g *glasses) feed(id string) (*glassesFeed, error) {
	if id == "" {
		return nil, glassesError{http.StatusBadRequest, "sessionId must be a nonempty string"}
	}
	g.mu.Lock()
	f := g.feeds[id]
	if f != nil && f.use() {
		g.mu.Unlock()
		return f, nil
	}
	l, ok := g.session(id)
	if !ok {
		g.mu.Unlock()
		return nil, glassesError{http.StatusNotFound, "Session not found"}
	}
	f = newGlassesFeed(l.Name, id)
	g.feeds[id] = f
	g.mu.Unlock()
	f.follow(g)
	<-f.ready // so what it says first is right
	return f, nil
}

func (g *glasses) forget(f *glassesFeed) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.feeds[f.id] == f {
		delete(g.feeds, f.id)
	}
}

func (g *glasses) status(w http.ResponseWriter, r *http.Request) error {
	f, err := g.feed(r.URL.Query().Get("sessionId"))
	if err != nil {
		return err
	}
	writeJSON(w, map[string]string{"state": f.state(), "provider": glassesAgent, "sessionId": f.id})
	return nil
}

func (g *glasses) messages(w http.ResponseWriter, r *http.Request) error {
	after, err := glassesNumber(r, "after", 0)
	if err != nil {
		return err
	}
	f, err := g.feed(r.URL.Query().Get("sessionId"))
	if err != nil {
		return err
	}
	writeJSON(w, map[string]any{"messages": f.after(after), "state": f.state(), "provider": glassesAgent, "sessionId": f.id})
	return nil
}

// events streams a session's messages as they come, after the ones from before when it's asked to.
func (g *glasses) events(w http.ResponseWriter, r *http.Request) error {
	f, err := g.feed(r.URL.Query().Get("sessionId"))
	if err != nil {
		return err
	}
	sub := f.subscribe(r.URL.Query().Get("needReplay") == "true")
	defer f.unsubscribe(sub)
	w.Header().Set("Content-Type", "text/event-stream")
	conn := http.NewResponseController(w)
	send := func(data []byte) bool {
		conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		if _, err := w.Write(data); err != nil {
			return false
		}
		return conn.Flush() == nil
	}
	if !send([]byte(":ok\n\n")) {
		return nil
	}
	beat := time.NewTicker(15 * time.Second)
	defer beat.Stop()
	for {
		data, open := f.take(sub)
		if len(data) > 0 && !send(data) || !open {
			return nil
		}
		select {
		case <-g.ctx.Done():
			return nil
		case <-r.Context().Done():
			return nil
		case <-sub.wake:
		case <-beat.C:
			if !send([]byte(":heartbeat\n\n")) {
				return nil
			}
		}
	}
}

// prompt sends a message to a session, or starts one with it when none is named.
func (g *glasses) prompt(w http.ResponseWriter, r *http.Request) error {
	in, err := readGlassesInput(w, r)
	if err != nil {
		return err
	}
	if in.Text = typed(in.Text); strings.TrimSpace(in.Text) == "" {
		return glassesError{http.StatusBadRequest, "text must be a nonempty string"}
	}
	if strings.HasPrefix(strings.TrimSpace(in.Text), "!") { // Claude Code runs what follows without asking
		return glassesError{http.StatusBadRequest, "Commands that start with ! can't be run from the glasses"}
	}
	name := in.SessionID
	if name == "" {
		if name, err = g.startSession(in.Cwd, in.Text); err != nil {
			return err
		}
		if f, err := g.feed(name); err == nil {
			f.submitted()
		}
	} else {
		f, err := g.feed(name)
		if err != nil {
			return err
		}
		if f.private() {
			return glassesError{http.StatusConflict, glassesPrivate + ". " + glassesElsewhere}
		}
		if f.state() == "awaiting" { // the text would land in the menu
			return glassesError{http.StatusConflict, "Claude is waiting for an answer first"}
		}
		g.s.liveSessionNamed(f.name) // it's in use, so alerts for it go out
		if _, status, err := g.s.sendMessage(f.name, in.Text, false); err != nil {
			return glassesError{status, err.Error()}
		}
		f.submitted()
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "sessionId": name, "provider": glassesAgent})
	return nil
}

// startSession starts Claude on a first message. Without a folder it's the one of the newest session that
// isn't private, and it has to be one the web UI can start sessions in too.
func (g *glasses) startSession(cwd, text string) (string, error) {
	dir := g.s.newRoot
	live, _, err := g.s.live()
	if err != nil {
		return "", err
	}
	live = slices.DeleteFunc(slices.Clone(live), func(l liveSession) bool {
		return isPrivate(l.Name) || cwd != "" && glassesFolder(l) != filepath.Clean(cwd)
	})
	if len(live) > 0 {
		if d := newestSession(live).Cwd; d != "" {
			if _, err := checkDir(d, g.s.newRoot); err == nil || cwd != "" {
				dir = d
			}
		}
	} else if cwd != "" {
		if dir = cwd; !filepath.IsAbs(dir) || filepath.Dir(dir) == "/" { // one the app was given, whose session has ended
			dir = filepath.Join(g.s.newRoot, dir)
		}
	}
	dir, err = checkDir(dir, g.s.newRoot)
	if err != nil {
		return "", glassesError{http.StatusBadRequest, err.Error()}
	}
	return g.s.launch(dir, append(slices.Clone(g.s.claude), "--", text)) // with "--" it can start with a dash
}

// interrupt stops Claude, also when it's asking something. An idle session is left alone: there, Esc
// does something else.
func (g *glasses) interrupt(w http.ResponseWriter, r *http.Request) error {
	in, err := readGlassesInput(w, r)
	if err != nil {
		return err
	}
	f, err := g.feed(in.SessionID)
	if err != nil {
		return err
	}
	if err := g.stop(f); err != nil {
		return err
	}
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func (g *glasses) stop(f *glassesFeed) error {
	path, started := sessionTranscript(f.name)
	var err error
	switch st := f.state(); {
	case st == "awaiting" || st == "busy" && !started:
		err = sendKeys(f.name, []string{"Escape"})
	case st == "busy":
		err = stopClaude(f.name, path)
	default:
		return nil
	}
	if err != nil {
		return err
	}
	f.interrupted()
	markInterrupted(f.name) // Claude Code runs no hook for it
	g.s.forgetLive()
	return nil
}

// permission answers a permission prompt with one of the choices that were offered.
func (g *glasses) permission(w http.ResponseWriter, r *http.Request) error {
	in, err := readGlassesInput(w, r)
	if err != nil {
		return err
	}
	f, err := g.feed(in.SessionID)
	if err != nil {
		return err
	}
	ask, err := f.answer("permission_request", in.RequestID)
	if err != nil {
		return err
	}
	n := ask.keys[in.Decision]
	if n == 0 {
		f.answered(ask, "", nil)
		return glassesError{http.StatusBadRequest, "Unknown permission choice"}
	}
	if err := g.pick(f, ask, n); err != nil {
		f.answered(ask, "", nil)
		return err
	}
	f.answered(ask, map[string]string{"allow": "allowed", "deny": "denied"}[in.Decision], nil)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

// pick presses an option of the menu, once it's sure that is still the one on screen.
func (g *glasses) pick(f *glassesFeed, ask *glassesAsk, n int) error {
	if now := glassesAsking(f.name); now == nil || now.id != ask.id {
		return glassesError{http.StatusConflict, "That prompt is no longer showing"}
	}
	g.s.liveSessionNamed(f.name) // it's in use
	if err := g.s.pickOption(f.name, ask.prompt, n); err != nil {
		return glassesError{http.StatusBadGateway, err.Error()}
	}
	return nil
}

// question answers Claude's questions, or a menu that has other choices than yes and no.
func (g *glasses) question(w http.ResponseWriter, r *http.Request) error {
	in, err := readGlassesInput(w, r)
	if err != nil {
		return err
	}
	if strings.TrimSpace(in.Answer) == "" {
		return glassesError{http.StatusBadRequest, "answer must be a nonempty string"}
	}
	f, err := g.feed(in.SessionID)
	if err != nil {
		return err
	}
	ask, err := f.answer("user_question", in.RequestID)
	if err != nil {
		return err
	}
	said, err := g.reply(f, ask, in.Answer)
	if err != nil {
		f.answered(ask, "", nil)
		return err
	}
	f.answered(ask, "resolved", said)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

// reply types the answer into the session, and returns what it was for each question.
func (g *glasses) reply(f *glassesFeed, ask *glassesAsk, answer string) (map[string]string, error) {
	answers, said, err := glassesAnswers(ask.questions, answer)
	if err != nil {
		return nil, glassesError{http.StatusBadRequest, err.Error()}
	}
	if answers == nil { // skipped
		if now := glassesAsking(f.name); now == nil || now.id != ask.id {
			return nil, glassesError{http.StatusConflict, "That question is no longer waiting"}
		}
		return map[string]string{}, g.stop(f)
	}
	if ask.event == nil { // a menu
		if text := strings.Join(strings.Fields(answers[0].Text), " "); text != "" && ask.typed > 0 {
			ask.prompt.Options[ask.typed-1].keys = []string{strconv.Itoa(ask.typed), "lit:" + text, "Enter"}
			return said, g.pick(f, ask, ask.typed)
		}
		if len(answers[0].Choices) != 1 {
			return nil, glassesError{http.StatusBadRequest, "Pick one of the options"}
		}
		n := ask.picks[answers[0].Choices[0]-1]
		if n == ask.typed {
			return nil, glassesError{http.StatusBadRequest, "Say what to change"}
		}
		return said, g.pick(f, ask, n)
	}
	path, _ := sessionTranscript(f.name)
	if now, ok := pendingAsk(path); !ok || now.ID != ask.event.ID {
		return nil, glassesError{http.StatusConflict, "That question is no longer waiting"}
	}
	keys, err := answerKeys(ask.questions, answers)
	if err != nil {
		return nil, glassesError{http.StatusBadRequest, err.Error()}
	}
	g.s.liveSessionNamed(f.name) // it's in use
	if err := g.s.answerAsk(f.name, path, ask.event.ID, keys); err != nil {
		return nil, glassesError{http.StatusBadGateway, err.Error()}
	}
	return said, nil
}

// glassesAnswers reads the app's answer: a JSON object with an answer for each question, by its text or its
// header, or one answer for all of them. An answer is an option's label, several of them, or text of the
// person's own. No answers and no error means they skipped it.
func glassesAnswers(qs []Question, text string) ([]Answer, map[string]string, error) {
	var parsed any
	if json.Unmarshal([]byte(text), &parsed) != nil {
		parsed = strings.TrimSpace(text)
	}
	byName, each := parsed.(map[string]any)
	answers, said, skipped := make([]Answer, len(qs)), map[string]string{}, 0
	for i, q := range qs {
		v := parsed
		if each {
			var ok bool
			if v, ok = byName[q.Question]; !ok {
				v = byName[q.Header]
			}
		}
		var parts []string
		switch v := v.(type) {
		case nil:
		case []any:
			for _, p := range v {
				parts = append(parts, strings.TrimSpace(fmt.Sprint(p)))
			}
		case string:
			parts = []string{strings.TrimSpace(v)}
		default:
			parts = []string{strings.TrimSpace(fmt.Sprint(v))}
		}
		whole := strings.Join(parts, ", ")
		option := func(label string) int {
			return 1 + slices.IndexFunc(q.Options, func(o struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			}) bool {
				return strings.EqualFold(strings.TrimSpace(o.Label), label)
			})
		}
		if n := option(whole); n > 0 {
			answers[i].Choices = []int{n}
		} else if whole == "" || whole == "skip" {
			skipped++
			continue
		} else {
			if len(parts) == 1 && q.MultiSelect { // several labels in one text
				parts = strings.Split(whole, ",")
			}
			for _, p := range parts {
				if n := option(strings.TrimSpace(p)); n > 0 && !slices.Contains(answers[i].Choices, n) {
					answers[i].Choices = append(answers[i].Choices, n)
				}
			}
			if len(answers[i].Choices) != len(parts) || !q.MultiSelect {
				answers[i] = Answer{Text: whole}
			}
		}
		said[q.Question] = whole
	}
	if skipped == len(qs) {
		return nil, nil, nil
	}
	if skipped > 0 {
		return nil, nil, errors.New("answer every question, or skip them all")
	}
	return answers, said, nil
}
