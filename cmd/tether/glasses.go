// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/glasses.go

package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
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

const (
	glassesPort   = "3457" // even-terminal has 3456, and both can run
	glassesAgent  = "claude"
	glassesBody   = 1 << 20 // most a request may send
	glassesFollow = 3 * time.Second
)

// glassesConfigPath holds GLASSES_TOKEN, and GLASSES_LISTEN and GLASSES_URL when they were set.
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
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("usage: tether glasses [--new | --off] [-listen addr] [-url address]")
	}
	if *off {
		if err := os.Remove(glassesConfigPath()); err != nil && !os.IsNotExist(err) {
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
	if cfg["GLASSES_TOKEN"] == "" || *fresh {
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
	for _, k := range []string{"GLASSES_TOKEN", "GLASSES_LISTEN", "GLASSES_URL"} {
		if cfg[k] != "" {
			text += k + "=" + cfg[k] + "\n"
		}
	}
	if err := writeAtomic(glassesConfigPath(), []byte(text)); err != nil {
		return err
	}

	host, _ := os.Hostname()
	link := pairingURL(at, cfg["GLASSES_TOKEN"], host)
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
	fmt.Println("Whoever has this code can type into Claude, so don't share it. tether glasses --off turns it off.")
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
		want, token, addr := "", "", ""
		if cfg := readEnv(glassesConfigPath()); cfg["GLASSES_TOKEN"] != "" {
			var err error
			if addr, err = glassesListen(cfg); err != nil {
				say("glasses: " + err.Error())
			} else {
				token = cfg["GLASSES_TOKEN"]
				want = addr + " " + token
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
					stop, running, said = s.serveGlasses(ctx, ln, token), want, ""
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
func (s *server) serveGlasses(ctx context.Context, ln net.Listener, token string) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	g := &glasses{s: s, ctx: ctx, token: sha256.Sum256([]byte(token)), feeds: map[string]*glassesFeed{}}
	srv := &http.Server{Handler: stalled(g), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}
	go srv.Serve(ln)
	return func() {
		cancel()
		srv.Close()
	}
}

// glasses is the API the Even Realities app talks to. A session's ID in it is its tether name, which stays
// the same when /clear or a resume gives the session another transcript.
type glasses struct {
	s     *server
	ctx   context.Context
	token [32]byte // its hash

	mu    sync.Mutex
	feeds map[string]*glassesFeed
}

// glassesError is an error with the HTTP status the app expects for it.
type glassesError struct {
	status int
	text   string
}

func (e glassesError) Error() string { return e.text }

func (g *glasses) allowed(r *http.Request) bool {
	token := ""
	if auth := r.Header.Get("Authorization"); auth != "" { // a wrong one isn't made up for by the address
		if kind, t, ok := strings.Cut(auth, " "); ok && strings.EqualFold(kind, "bearer") {
			token = t
		}
	} else if t := r.URL.Query()["token"]; len(t) == 1 {
		token = t[0]
	}
	sum := sha256.Sum256([]byte(token))
	return token != "" && subtle.ConstantTimeCompare(sum[:], g.token[:]) == 1
}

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
	switch r.URL.Path {
	case "/":
		h.Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, "tether answers glasses here. Scan the code from \"tether glasses\" in the Even Realities app.\n")
		return
	case "/health":
		writeJSON(w, map[string]string{"status": "ok"})
		return
	}
	if !g.allowed(r) {
		h.Set("WWW-Authenticate", "Bearer")
		refuse(http.StatusUnauthorized, "auth_failed", "Unauthorized")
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
		httpError(w, err, e.status)
	}
}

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
	host, _ := os.Hostname()
	writeJSON(w, map[string]any{
		"providers":         []any{map[string]string{"id": glassesAgent, "displayName": "Claude"}},
		"extra":             map[string]string{"expose": "off"},
		"preferredProvider": glassesAgent,
		"hostName":          clip(host, 30),
	})
	return nil
}

// info says which model the newest session runs and Claude Code's version. The account stays out of it.
func (g *glasses) info(w http.ResponseWriter, r *http.Request) error {
	model := "Claude"
	if live, _, err := g.s.live(); err == nil && len(live) > 0 && g.s.sw != nil {
		if m := g.s.sw.model(newestSession(live).Name); m != nil {
			model = cmp.Or(m.Name, modelName(m.ID))
		}
	}
	ver := "Unknown"
	if len(g.s.claude) > 0 {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(ctx, g.s.claude[0], "--version").Output(); err == nil {
			ver, _, _ = strings.Cut(strings.TrimSpace(string(out)), " ")
		}
	}
	writeJSON(w, map[string]any{"account": map[string]string{}, "model": model, "provider": glassesAgent, "version": ver, "extra": map[string]string{"expose": "off"}})
	return nil
}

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
		if cwd != "" && filepath.Clean(cwd) != l.Cwd {
			continue
		}
		title := clip(strings.Join(strings.Fields(cmp.Or(l.Title, l.Prompt)), " "), 100)
		if title == "" {
			title = "New session"
		}
		state := map[string]string{"working": "busy", "waiting": "awaiting"}[l.State]
		list = append(list, map[string]any{
			"id": l.Name, "title": l.Project + ": " + title, "timestamp": sessionTime(l).UTC().Format("2006-01-02T15:04:05.000Z"),
			"cwd": l.Cwd, "provider": glassesAgent, "status": cmp.Or(state, "idle"),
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
	if _, ok := g.session(id); !ok {
		writeJSON(w, map[string]any{"history": said, "error": "Session not found"})
		return nil
	}
	if path, ok := sessionTranscript(id); ok {
		events, _, err := readChat(path, -1)
		if err != nil {
			writeJSON(w, map[string]any{"history": said, "error": "History unavailable"})
			return nil
		}
		for _, e := range events {
			if role := map[string]string{"user": "user", "text": "assistant"}[e.K]; role != "" && strings.TrimSpace(e.Text) != "" {
				said = append(said, map[string]string{"role": role, "text": e.Text})
			}
		}
	}
	writeJSON(w, map[string]any{"history": said[max(0, len(said)-int(min(limit, 10))):]})
	return nil
}

// session finds a live session. Unlike liveSessionNamed it doesn't count as using it: a stream stays
// open while nobody looks.
func (g *glasses) session(name string) (liveSession, bool) {
	live, _, err := g.s.live()
	if err != nil || !validName(name) {
		return liveSession{}, false
	}
	i := slices.IndexFunc(live, func(l liveSession) bool { return l.Name == name })
	if i < 0 {
		return liveSession{}, false
	}
	return live[i], true
}

// feed returns the messages of a live session, and starts to follow it if nobody did yet.
func (g *glasses) feed(name string) (*glassesFeed, error) {
	if name == "" {
		return nil, glassesError{http.StatusBadRequest, "sessionId must be a nonempty string"}
	}
	g.mu.Lock()
	f := g.feeds[name]
	if f != nil && f.use() {
		g.mu.Unlock()
		return f, nil
	}
	if _, ok := g.session(name); !ok {
		g.mu.Unlock()
		return nil, glassesError{http.StatusNotFound, "Session not found"}
	}
	f = newGlassesFeed(name)
	g.feeds[name] = f
	g.mu.Unlock()
	f.follow(g)
	<-f.ready // so what it says first is right
	return f, nil
}

func (g *glasses) forget(f *glassesFeed) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.feeds[f.name] == f {
		delete(g.feeds, f.name)
	}
}

func (g *glasses) status(w http.ResponseWriter, r *http.Request) error {
	f, err := g.feed(r.URL.Query().Get("sessionId"))
	if err != nil {
		return err
	}
	writeJSON(w, map[string]string{"state": f.state(), "provider": glassesAgent, "sessionId": f.name})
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
	writeJSON(w, map[string]any{"messages": f.after(after), "state": f.state(), "provider": glassesAgent, "sessionId": f.name})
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
	if strings.TrimSpace(in.Text) == "" || strings.Contains(in.Text, "\x00") {
		return glassesError{http.StatusBadRequest, "text must be a nonempty string"}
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
		if f.state() == "awaiting" { // the text would land in the menu
			return glassesError{http.StatusConflict, "Claude is waiting for an answer first"}
		}
		g.s.liveSessionNamed(name) // it's in use, so alerts for it go out
		if _, status, err := g.s.sendMessage(name, in.Text, false); err != nil {
			return glassesError{status, err.Error()}
		}
		f.submitted()
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "sessionId": name, "provider": glassesAgent})
	return nil
}

// startSession starts Claude on a first message. Without a folder it's the one of the newest session, and
// it has to be one the web UI can start sessions in too.
func (g *glasses) startSession(cwd, text string) (string, error) {
	dir := g.s.newRoot
	if cwd != "" {
		if dir = cwd; !filepath.IsAbs(dir) {
			dir = filepath.Join(g.s.newRoot, dir)
		}
	} else if live, _, err := g.s.live(); err == nil && len(live) > 0 {
		if d := newestSession(live).Cwd; d != "" {
			if _, err := checkDir(d, g.s.newRoot); err == nil {
				dir = d
			}
		}
	}
	dir, err := checkDir(dir, g.s.newRoot)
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
	f.answered(ask, map[string]string{"allow": "allowed", "allowAlways": "always", "deny": "denied"}[in.Decision], nil)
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
		if answers[0].Choices[0] == ask.typed {
			return nil, glassesError{http.StatusBadRequest, "Say what to change"}
		}
		return said, g.pick(f, ask, answers[0].Choices[0])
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
