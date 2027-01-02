// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/server.go

package main

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"tether/docs"

	"github.com/coder/websocket"
	"github.com/creack/pty"
)

//go:embed assets/web
var webFS embed.FS

//go:embed assets/error.html
var errorHTML string

var errorTmpl = template.Must(template.New("error").Parse(errorHTML))

const (
	recentWindow = 7 * 24 * time.Hour
	pingEvery    = 20 * time.Second
	pingTimeout  = 25 * time.Second
	writeTimeout = 10 * time.Second
)

type server struct {
	claude   []string // claude binary plus any flags for web-launched sessions
	newRoot  string   // the only tree new sessions can be started in from the web UI
	hostname string
	unix     bool            // listening on a private socket: only the HTTPS proxy in front can connect
	exposed  bool            // listening where other machines can connect, so a PIN has to be set
	root     context.Context // canceled on shutdown, ends every viewer
	bin      string          // the binary this runs from
	restart  func()          // shuts down and starts bin in place of this process
	viewers  sync.WaitGroup

	// The live list is reused for a second: every chat poll (each 0.8s per open tab while Claude
	// works) needs it, and building it runs tmux and reads every state file.
	liveMu   sync.Mutex
	liveAt   time.Time
	liveList []liveSession
	liveIDs  map[string]bool

	pin         pinLock                            // the optional PIN lock, see auth.go
	stopReplies atomic.Pointer[context.CancelFunc] // drops the ntfy reply stream, so it reconnects with new settings

	car  sync.Map  // session name: when a page in car mode last fetched its chat
	left sync.Map  // session name: when a page last stopped looking at it
	sw   *switcher // per-chat model, effort and ultracode switches, see switch.go

	rewinds       sync.Map // session name: a rewind its transcript doesn't show yet, see rewind.go
	codexContexts sync.Map // thread and working directory: cached Codex context settings

	startFn func(agent, dir string, argv []string) (string, error) // nil means newSession
}

func serve(listen string, skipPermissions, insecure bool, newRoot string) error {
	claude, err := claudePath()
	if err != nil {
		_, codexErr := codexPath()
		_, qwenErr := qwenPath()
		if codexErr != nil && qwenErr != nil {
			return fmt.Errorf("install Claude Code, Qwen Code or Codex: %w", errors.Join(err, qwenErr, codexErr))
		}
	}
	if home, _ := os.UserHomeDir(); newRoot == "~" || strings.HasPrefix(newRoot, "~/") {
		newRoot = home + newRoot[1:]
	}
	if info, err := os.Stat(newRoot); err != nil || !info.IsDir() || !filepath.IsAbs(newRoot) {
		return fmt.Errorf("-root %s: not an existing absolute directory", newRoot)
	}
	hostname, _ := os.Hostname()
	root, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	var argv []string
	if claude != "" {
		argv = claudeArgv(claude)
		if skipPermissions {
			argv = append(argv, "--dangerously-skip-permissions")
		}
	}
	go checkUpdates(root)
	movePIN()
	exposed := !insecure && openToNetwork(listen)
	if exposed && new(pinLock).current() == nil {
		return errNoPIN(listen)
	}
	bin, _ := ownBinary() // now: once it's replaced, the system no longer says
	var again atomic.Bool
	s := &server{bin: bin, restart: func() { again.Store(true); stop() }, exposed: exposed, claude: argv, newRoot: filepath.Clean(newRoot), hostname: strings.ToLower(hostname), root: root, unix: strings.HasPrefix(listen, "unix:")}
	go s.watchReplies(root)
	if len(argv) != 0 {
		go watchLogin(root)
	}
	s.sw = newSwitcher(s)
	s.sw.recover()
	go s.sw.run(root)

	static, _ := fs.Sub(webFS, "assets/web")
	mux := http.NewServeMux()
	files := http.FileServerFS(static)
	app := appPage(static, files)
	mux.HandleFunc("GET /", app)
	mux.HandleFunc("GET /share", app) // another app's share lands here; the page reads what was shared from the address
	mux.HandleFunc("GET /sw.js", func(w http.ResponseWriter, r *http.Request) {
		data, _ := fs.ReadFile(static, "sw.js")
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write(bytes.Replace(data, []byte("BUILD_ID"), []byte(buildID()), 1))
	})
	mux.HandleFunc("GET /icons/", handleAppIcon(files))
	mux.HandleFunc("GET /manifest.webmanifest", handleAppIcon(files))
	mux.HandleFunc("GET /offline.html", func(w http.ResponseWriter, r *http.Request) {
		errorPage(w, http.StatusOK, "Can't reach tether", "This device can't reach the server. tether may be restarting, or this device is off the network.")
	})
	mux.HandleFunc("GET /api/sessions", s.handleSessions)
	mux.HandleFunc("GET /api/docs", handleDocs)
	mux.HandleFunc("GET /api/hotkeys", handleHotkeys)
	mux.HandleFunc("GET /api/shells", s.handleShells)
	mux.HandleFunc("GET /api/agent", s.handleAgent)
	mux.HandleFunc("POST /api/rewind", once(claudeOnly(s.handleRewind)))
	mux.HandleFunc("POST /api/side", once(claudeOnly(s.handleSide)))
	mux.HandleFunc("POST /api/mode", once(claudeOnly(s.handleMode)))
	mux.HandleFunc("POST /api/shells/stop", s.handleShellStop)
	mux.HandleFunc("GET /api/models", claudeOnly(s.handleModels))
	mux.HandleFunc("POST /api/model", claudeOnly(s.handleModel))
	mux.HandleFunc("POST /api/update", s.handleUpdate)
	mux.HandleFunc("GET /api/releases", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, changelog()) })
	mux.HandleFunc("GET /api/keys", s.handleKeys)
	mux.HandleFunc("POST /api/key/challenge", s.handleKeyChallenge)
	mux.HandleFunc("POST /api/key/login", s.handleKeyLogin)
	mux.HandleFunc("POST /api/key/add", s.handleKeyAdd)
	mux.HandleFunc("POST /api/key/remove", s.handleKeyRemove)
	mux.HandleFunc("POST /api/key/code", s.handleKeyCode)
	mux.HandleFunc("GET /api/files", s.withFiles(handleFiles))
	mux.HandleFunc("GET /api/files/changes", s.withFiles(handleFileChanges))
	mux.HandleFunc("GET /api/files/find", s.withFiles(handleFileFind))
	mux.HandleFunc("GET /api/files/log", s.withFiles(handleFileLog))
	mux.HandleFunc("GET /api/files/commit", s.withFiles(handleFileCommit))
	mux.HandleFunc("GET /api/file", s.withFiles(handleFile))
	mux.HandleFunc("GET /api/file/diff", s.withFiles(handleFileDiff))
	mux.HandleFunc("GET /api/file/raw", s.withFiles(handleFileRaw))
	mux.HandleFunc("GET /api/dirs", s.handleDirs)
	mux.HandleFunc("GET /api/icon", s.handleIcon)
	mux.HandleFunc("GET /api/ls", s.handleLs)
	mux.HandleFunc("POST /api/new", once(s.handleNew))
	mux.HandleFunc("POST /api/resume", once(s.handleResume))
	mux.HandleFunc("POST /api/kill", s.handleKill)
	mux.HandleFunc("GET /ws", s.handleWS)
	mux.HandleFunc("GET /api/events", s.handleEvents)
	mux.HandleFunc("GET /api/search", s.handleSearch)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("GET /api/chat", s.handleChat)
	mux.HandleFunc("GET /api/commands", s.handleCommands)
	mux.HandleFunc("POST /api/send", once(s.handleSend))
	mux.HandleFunc("POST /api/switch", claudeOnly(s.handleSwitch))
	mux.HandleFunc("POST /api/switch/cancel", s.handleSwitchCancel)
	mux.HandleFunc("POST /api/switch/now", s.handleSwitchNow)
	mux.HandleFunc("POST /api/switch/dismiss", s.handleSwitchDismiss)
	mux.HandleFunc("POST /api/unsent/dismiss", s.handleUnsentDismiss)
	mux.HandleFunc("POST /api/online", s.handleOnline)
	mux.HandleFunc("POST /api/rename", s.handleRename)
	mux.HandleFunc("POST /api/answer", once(s.handleAnswer))
	mux.HandleFunc("POST /api/key", s.handleKey)
	mux.HandleFunc("POST /api/prompt", once(s.handlePrompt))
	mux.HandleFunc("POST /api/claude-login", claudeOnly(s.handleClaudeLogin))
	mux.HandleFunc("POST /api/claude-login-code", claudeOnly(s.handleClaudeLoginCode))
	mux.HandleFunc("POST /api/transcribe", s.handleTranscribe)
	mux.HandleFunc("GET /api/push", s.handlePushState)
	mux.HandleFunc("POST /api/push", s.handlePush)
	mux.HandleFunc("GET /api/settings", s.handleSettings)
	mux.HandleFunc("POST /api/settings", s.handleSaveSettings)
	mux.HandleFunc("POST /api/settings/test", s.handleTestSettings)
	mux.HandleFunc("POST /api/settings/voices", s.handleVoices)
	mux.HandleFunc("GET /api/setup", s.handleSetup)
	mux.HandleFunc("POST /api/setup/hooks", s.handleAddHooks)
	mux.HandleFunc("POST /api/explain", claudeOnly(s.handleExplain))
	mux.HandleFunc("GET /api/speech", claudeOnly(s.handleSpeech))
	mux.HandleFunc("GET /api/voice", s.handleVoice)
	mux.HandleFunc("GET /api/voice/info", s.handleVoiceInfo)
	mux.HandleFunc("GET /api/say", s.handleSay)
	mux.HandleFunc("POST /api/unwatch", s.handleUnwatch)
	mux.HandleFunc("POST /api/carlog", s.handleCarLog)
	mux.HandleFunc("GET /api/image", s.handleImage)
	mux.HandleFunc("GET /api/image/file", s.handleImageFile)
	mux.HandleFunc("POST /api/upload", s.handleUpload)
	mux.HandleFunc("GET /api/upload", s.handleUploadImage)

	srv := &http.Server{Handler: s.handler(mux), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}
	ln, err := listenOn(listen)
	if err != nil {
		return err
	}
	log.Printf("tether listening on %s", listen)

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		return err
	case <-root.Done():
	}
	log.Print("shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.Shutdown(ctx)
	s.viewers.Wait()
	if again.Load() { // the same process, so whatever started it still has it
		return fmt.Errorf("restart: %w", syscall.Exec(bin, append([]string{bin}, os.Args[1:]...), os.Environ()))
	}
	return nil
}

// openToNetwork reports whether other machines can connect to a listen address: a TCP one that isn't
// only this machine's.
func openToNetwork(listen string) bool {
	host, _, err := net.SplitHostPort(listen)
	if strings.HasPrefix(listen, "unix:") || err != nil || host == "localhost" {
		return false // an address that can't be read fails to listen
	}
	ip := net.ParseIP(host)
	return ip == nil || !ip.IsLoopback()
}

func errNoPIN(listen string) error {
	return fmt.Errorf("%s is open to the network, and anyone who can reach it could control this computer: set a PIN first with \"%s pin\", or add -insecure if you're sure", listen, os.Args[0])
}

// listenOn opens a TCP address, or a Unix socket for "unix:/path". The socket is made private to
// this user (a proxy running as root can still reach it), so no other local process or
// container can talk to tether the way it could to a loopback port.
func listenOn(addr string) (net.Listener, error) {
	path, ok := strings.CutPrefix(addr, "unix:")
	if !ok {
		return net.Listen("tcp", addr)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	os.Remove(path) // left behind by a previous run
	old := syscall.Umask(0o177)
	ln, err := net.Listen("unix", path)
	syscall.Umask(old)
	return ln, err
}

// buildID is a hash of the web UI's files: a page keeps its own copy of them, and gets new ones when
// this changes.
var buildID = sync.OnceValue(func() string {
	h := sha256.New()
	fs.WalkDir(webFS, "assets/web", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			data, _ := webFS.ReadFile(path)
			fmt.Fprintf(h, "%s %d\n", path, len(data))
			h.Write(data)
		}
		return nil
	})
	fmt.Fprint(h, errorHTML)
	return hex.EncodeToString(h.Sum(nil)[:8])
})

// handler wraps the routes in what every request goes through, outermost first: the limit on stalled
// ones, the host and cross-site checks, the share gate (before the sign-in, so a link from another
// site never gets even the sign-in page), the sign-in, then compression and caching.
func (s *server) handler(mux http.Handler) http.Handler {
	return stalled(s.guard(shareGate(s.auth(slim(mux)))))
}

// bodyIdle is how long a request may take to send more of its body. A variable for the tests.
var bodyIdle = 30 * time.Second

// stalled gives up on a request that stops sending halfway, which would otherwise hold its connection
// for good, also without signing in. A slow upload that's still coming in can take as long as it needs.
func stalled(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength != 0 {
			b := &idleBody{r.Body, http.NewResponseController(w)}
			b.conn.SetReadDeadline(time.Now().Add(bodyIdle)) // also when nothing reads it: the server does, afterwards
			r.Body = b
		}
		next.ServeHTTP(w, r)
	})
}

type idleBody struct {
	io.ReadCloser
	conn *http.ResponseController
}

func (b *idleBody) Read(p []byte) (int, error) {
	b.conn.SetReadDeadline(time.Now().Add(bodyIdle))
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF { // all there: the answer may take longer
		b.conn.SetReadDeadline(time.Time{})
	}
	return n, err
}

// guard rejects requests for unknown Host names (DNS rebinding) and cross-site writes,
// and sets the security headers.
func (s *server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// On the Unix socket only the HTTPS proxy can connect, and its certificate already pins the
		// name, so the host it forwards is trusted. It may send "Host: localhost" and the real name in
		// X-Forwarded-Host.
		if s.unix {
			if fh := r.Header.Get("X-Forwarded-Host"); fh != "" {
				r.Host = fh
			}
		} else if !s.allowedHost(r.Host) {
			if isAPI(r) {
				http.Error(w, "unknown host", http.StatusForbidden)
			} else {
				errorPage(w, http.StatusForbidden, "Unknown address", "tether only answers on this machine's own name or IP address.")
			}
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			ct := r.Header.Get("Content-Type")
			upload := (r.URL.Path == "/api/upload" || r.URL.Path == "/api/transcribe") && ct == "application/octet-stream"
			if !sameOrigin(r) || (ct != "application/json" && !upload) {
				if isAPI(r) {
					http.Error(w, "forbidden", http.StatusForbidden)
				} else {
					errorPage(w, http.StatusForbidden, "Request refused", "That request came from another site or in an unexpected form, so tether refused it.")
				}
				return
			}
		}
		// The API only for tether's own pages, so another site, even a sibling on the same domain, can't
		// run up a voice server or Haiku, or mark car mode or the active device, with an <img> pointed here
		if sfs := r.Header.Get("Sec-Fetch-Site"); isAPI(r) && sfs != "" && sfs != "same-origin" && sfs != "none" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self' data: blob:; font-src 'self'; connect-src 'self' ws://"+r.Host+" wss://"+r.Host+"; manifest-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cache-Control", "no-cache")
		next.ServeHTTP(w, r)
	})
}

// allowedHost accepts IP literals, localhost, this machine's own hostname, and Tailscale's names, which
// `tailscale serve` passes on: nobody can point one of those at this machine, the way DNS rebinding does.
func (s *server) allowedHost(hostport string) bool {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	} else if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return false
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if net.ParseIP(host) != nil || host == "localhost" || strings.HasSuffix(host, ".ts.net") {
		return true
	}
	return s.hostname != "" && host == s.hostname
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	return origin == "http://"+r.Host || origin == "https://"+r.Host
}

type liveSession struct {
	Name       string    `json:"name"`
	State      string    `json:"state"`
	Cwd        string    `json:"cwd"`
	Title      string    `json:"title"`
	Renaming   bool      `json:"renaming"`   // Title is a rename still waiting for Claude to go idle
	Replies    []int64   `json:"replies"`    // unix ms of Claude's last replies, for the unread count
	Background string    `json:"background"` // background work Claude reports, like "2 shells"
	Prompt     string    `json:"prompt"`
	SessionID  string    `json:"session_id"`
	Updated    time.Time `json:"updated"` // last transcript write: new messages
	Created    time.Time `json:"created"`
	Activity   time.Time `json:"activity"`
	Attached   int       `json:"attached"`
	Icon       string    `json:"icon,omitempty"` // version of the repo's icon, for /api/icon
	Project    string    `json:"project"`        // the repo's folder name, or the folder's outside a repo
	Repo       bool      `json:"repo"`           // Cwd is inside a git repo
}

func (s *server) live() ([]liveSession, map[string]bool, error) {
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	if s.liveList != nil && time.Since(s.liveAt) < time.Second {
		return s.liveList, s.liveIDs, nil
	}
	list, ids, err := scanLive(s.keepState)
	if err != nil {
		return nil, nil, err
	}
	s.liveList, s.liveIDs, s.liveAt = list, ids, time.Now()
	return list, ids, nil
}

// forgetLive drops the cached live list after tether itself changed a session.
func (s *server) forgetLive() {
	s.liveMu.Lock()
	s.liveList = nil
	s.liveMu.Unlock()
}

// keepState says whether a session's state files must outlive it for now: a model switch is
// restarting it.
func (s *server) keepState(name string) bool {
	return s.sw != nil && s.sw.busy(name)
}

// scanLive lists the live sessions with their state and transcript summary. keep is passed on to
// reapStates.
func scanLive(keep func(string) bool) ([]liveSession, map[string]bool, error) {
	list, err := listSessions()
	if err != nil {
		return nil, nil, err
	}
	reapStates(list, keep)
	states := readStates()
	ids := map[string]bool{}
	out := make([]liveSession, 0, len(list))
	for _, l := range list {
		st := states[l.Name]
		ls := liveSession{Name: l.Name, State: sessionState(l, st), Cwd: l.Cwd, SessionID: st.SessionID, Created: l.Created, Attached: l.Attached}
		_, ls.Icon, _ = repoIcon(l.Cwd)
		ls.Project = projectName(l.Cwd)
		_, _, ls.Repo = gitRoot(l.Cwd)
		if t, ok := transcripts.byPath(st.Transcript); ok {
			ls.Title, ls.Prompt, ls.Updated = t.Title, t.Prompt, t.Modified
			ls.Replies = followTranscript(st.Transcript)
			// stopped from the terminal: no hook says so, only the transcript
			if at, last := lastInterrupt(st.Transcript); !isCodex(l.Name) && last && at > st.At && (ls.State == "working" || ls.State == "waiting") {
				markInterrupted(l.Name)
				st.State, ls.State = "idle", "idle"
			}
		}
		if isCodex(l.Name) {
			ls.State = cmp.Or(st.State, "running")
			if st.SessionID != "" {
				ids[st.SessionID] = true
			}
			out = append(out, ls)
			continue
		}
		if isQwen(l.Name) && ls.State != "running" { // no hook says that a prompt was answered in its terminal, or that the next one came up
			if qwenMenu(l.Name) {
				ls.State = "waiting"
			} else if ls.State == "waiting" && paneActivity(l.Name) != "" {
				ls.State = "working"
			}
		}
		if ls.State == "idle" {
			if b := paneBackground(l.Name); b != "" {
				ls.State, ls.Background = "background", b // Claude's turn is over but shells or agents it started still run
			}
		} else if ls.State == "working" {
			ls.Background = paneBackground(l.Name)
		}
		if title, ok := pendingRename(l.Name); ok {
			ls.Title, ls.Renaming = title, true
			if st.State == "idle" && ls.State != "waiting" { // e.g. Claude went idle after tether interrupted it, which fires no hook
				go flushRename(l.Name)
			}
		}
		if st.SessionID != "" {
			ids[st.SessionID] = true
		}
		out = append(out, ls)
	}
	return out, ids, nil
}

func (s *server) handleSessions(w http.ResponseWriter, r *http.Request) {
	live, ids, err := s.live()
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	recent := []Transcript{}
	for _, t := range transcripts.recent(recentWindow) {
		if !ids[t.ID] {
			_, t.Icon, _ = repoIcon(t.Cwd)
			recent = append(recent, t)
		}
	}
	writeJSON(w, map[string]any{"live": live, "recent": recent, "limits": planLimits(), "version": version, "build": buildID(), "updates": availableUpdates(), "loginExpires": loginExpiring(loginWarning), "unsent": listUnsent()})
}

// handleDocs returns the contents list and text of the website's documentation page, for the page's own.
func handleDocs(w http.ResponseWriter, r *http.Request) {
	_, text, _ := strings.Cut(docs.HTML, `<div class="wrap docs">`)
	text, _, _ = strings.Cut(text, "</article>")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.WriteString(w, text+"</article>")
}

// handleHotkeys sends the keyboard shortcuts set in ~/.config/tether/hotkeys.env; the page keeps
// its own default for each one the file doesn't set.
func handleHotkeys(w http.ResponseWriter, r *http.Request) {
	cfg := readEnv(filepath.Join(filepath.Dir(pushConfigPath()), "hotkeys.env"))
	if cfg == nil {
		cfg = map[string]string{}
	}
	writeJSON(w, cfg)
}

// handleDirs lists what the new session sheet offers, as paths relative to the root: folders with
// recent transcripts (newest first) and every git repo under the root, for search.
func (s *server) handleDirs(w http.ResponseWriter, r *http.Request) {
	recent := []string{}
	for _, d := range transcripts.dirs() {
		if _, err := checkDir(d, s.newRoot); err == nil {
			if rel, err := filepath.Rel(s.newRoot, d); err == nil {
				recent = append(recent, filepath.ToSlash(rel))
			}
		}
	}
	repos := findRepos(s.newRoot)
	icons := map[string]string{} // relative path -> icon version, for folders whose repo has an icon
	for _, rel := range append(repos, recent...) {
		if _, v, ok := repoIcon(filepath.Join(s.newRoot, rel)); ok {
			icons[rel] = v
		}
	}
	_, codexErr := codexPath()
	_, qwenErr := qwenPath()
	writeJSON(w, map[string]any{"root": s.newRoot, "recent": recent, "repos": repos, "icons": icons, "claude": len(s.claude) > 0, "codex": codexErr == nil, "qwen": qwenErr == nil, "defaultAgent": readEnv(sessionsConfigPath())["DEFAULT_AGENT"]})
}

// handleIcon serves the icon of the git repo holding dir (see repoIcon). The file is checked again
// as it is read, and served under a policy that lets nothing in it run or load, so even an SVG
// opened on its own can't act as a page.
func (s *server) handleIcon(w http.ResponseWriter, r *http.Request) {
	dir := r.URL.Query().Get("dir")
	if !filepath.IsAbs(dir) {
		http.Error(w, "dir must be an absolute path", http.StatusBadRequest)
		return
	}
	path, _, ok := repoIcon(dir)
	if !ok {
		http.Error(w, "no icon", http.StatusNotFound)
		return
	}
	data, err := readIcon(path)
	if err != nil {
		http.Error(w, "no icon", http.StatusNotFound)
		return
	}
	h := w.Header()
	h.Set("Content-Type", iconTypes[filepath.Ext(path)])
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	h.Set("Cache-Control", "private, max-age=86400") // the page asks with the icon's version, so a change is a new URL
	w.Write(data)
}

// repoDepth is how deep under the root findRepos looks: ~/dev/git/<owner>/<repo> is three.
const repoDepth = 4

// findRepos returns the git repos under root, relative to it. It doesn't look inside a repo, a
// hidden folder or past repoDepth, and doesn't follow symlinks.
func findRepos(root string) []string {
	repos := []string{}
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || p == root {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(root, p)
		if isRepo(p) {
			repos = append(repos, filepath.ToSlash(rel))
			return filepath.SkipDir
		}
		if strings.Count(rel, string(filepath.Separator))+1 >= repoDepth {
			return filepath.SkipDir
		}
		return nil
	})
	return repos
}

func isRepo(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// FolderEntry is one sub-folder in the new session sheet's browser.
type FolderEntry struct {
	Name    string `json:"name"`
	Repo    bool   `json:"repo"`
	Icon    string `json:"icon,omitempty"` // version of the repo's icon, for /api/icon
	Folders int    `json:"folders"`        // its own sub-folders, so the sheet knows whether it opens
}

// handleLs lists the sub-folders of a folder under the root (dir is relative to it), skipping
// hidden ones and links that lead outside the root.
func (s *server) handleLs(w http.ResponseWriter, r *http.Request) {
	dir, err := checkDir(filepath.Join(s.newRoot, filepath.FromSlash(r.URL.Query().Get("dir"))), s.newRoot)
	if err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	entries := []FolderEntry{}
	list, _ := os.ReadDir(dir)
	for _, e := range list {
		p := filepath.Join(dir, e.Name())
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if _, err := checkDir(p, s.newRoot); err != nil {
			continue
		}
		f := FolderEntry{Name: e.Name(), Repo: isRepo(p)}
		if f.Repo {
			_, f.Icon, _ = repoIcon(p)
		}
		sub, _ := os.ReadDir(p)
		for _, x := range sub {
			if !strings.HasPrefix(x.Name(), ".") && (x.IsDir() || x.Type()&fs.ModeSymlink != 0) {
				f.Folders++
			}
		}
		entries = append(entries, f)
	}
	writeJSON(w, map[string]any{"entries": entries})
}

func (s *server) handleNew(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Dir    string `json:"dir"`
		Agent  string `json:"agent"`
		Resume bool   `json:"resume"` // open Codex's picker
		Qwen   bool   `json:"qwen"`   // older Qwen clients
	}
	if !readJSON(w, r, &req) {
		return
	}
	dir, err := checkDir(req.Dir, s.newRoot)
	if err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	if req.Agent == "" && req.Qwen {
		req.Agent = "qwen"
	}
	switch req.Agent {
	case "", "claude":
		if req.Resume {
			httpError(w, errors.New("use the recent session list to resume Claude Code"), http.StatusBadRequest)
			return
		}
		if len(s.claude) == 0 {
			httpError(w, errors.New("Claude Code is not installed"), http.StatusBadRequest)
			return
		}
		s.start(w, "claude", dir, slices.Clone(s.claude))
	case "qwen":
		argv, err := s.qwenArgv()
		if err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
		s.start(w, "qwen", dir, argv)
	case "codex":
		bin, err := codexPath()
		if err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
		var args []string
		if req.Resume {
			args = []string{"resume"}
		}
		argv, err := codexPaneArgv(bin, args...)
		if err != nil {
			httpError(w, err, http.StatusInternalServerError)
			return
		}
		s.start(w, "codex", dir, argv)
	default:
		httpError(w, errors.New("unknown session agent"), http.StatusBadRequest)
	}
}

func (s *server) handleResume(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	t, ok := transcripts.find(req.ID)
	if !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	// Resuming a transcript that is already open would run two claudes on one session.
	live, _, err := s.live()
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	for _, l := range live {
		if l.SessionID == t.ID {
			writeJSON(w, map[string]string{"name": l.Name})
			return
		}
	}
	home, _ := os.UserHomeDir()
	dir, err := checkDir(t.Cwd, home)
	if err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	if t.Codex {
		lock := sessionLock("codex-resume-" + t.ID)
		lock.Lock()
		defer lock.Unlock()
		if name := liveCodexThread(t.ID); name != "" {
			writeJSON(w, map[string]string{"name": name})
			return
		}
		bin, err := codexPath()
		if err == nil {
			var argv []string
			argv, err = codexPaneArgv(bin, "resume", t.ID)
			if err == nil {
				s.start(w, "codex", dir, argv)
				return
			}
		}
		httpError(w, err, http.StatusBadRequest)
		return
	}
	if t.Qwen {
		var argv []string
		if argv, err = s.qwenArgv("--resume", t.ID); err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
		s.start(w, "qwen", dir, argv)
		return
	}
	if len(s.claude) == 0 {
		httpError(w, errors.New("Claude Code is not installed"), http.StatusBadRequest)
		return
	}
	argv := append(slices.Clone(s.claude), "--resume", t.ID)
	if c, ok := loadChoice(t.ID); ok {
		argv = append(argv, choiceFlags(c)...)
	}
	s.start(w, "claude", dir, argv)
}

// start launches a session and answers with its name; ok says whether it started.
func (s *server) start(w http.ResponseWriter, agent, dir string, argv []string) (name string, ok bool) {
	spawn := newSession
	if s.startFn != nil {
		spawn = s.startFn
	}
	name, err := spawn(agent, dir, argv)
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return "", false
	}
	s.forgetLive()
	log.Printf("started %s in %s", name, dir)
	writeJSON(w, map[string]string{"name": name})
	return name, true
}

func (s *server) handleKill(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if validName(req.Name) && s.sw != nil {
		s.sw.drop(req.Name) // ending a chat cancels its switch first, so the switcher can't start it again
	}
	if !validName(req.Name) || !sessionExists(req.Name) {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	if err := killSession(req.Name); err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	s.forgetLive()
	log.Printf("killed %s", req.Name)
	writeJSON(w, map[string]string{"name": req.Name})
}

// liveSessionNamed returns the live session with this name.
func (s *server) liveSessionNamed(name string) (liveSession, bool) {
	if !validName(name) {
		return liveSession{}, false
	}
	live, _, err := s.live()
	if err != nil {
		return liveSession{}, false
	}
	for _, l := range live {
		if l.Name == name {
			touchWebUse(name) // every chat poll, message, answer and key goes through here
			return l, true
		}
	}
	return liveSession{}, false
}

// hookSessionNamed is for routes that use Claude or Qwen hooks or interpret their terminals.
func (s *server) hookSessionNamed(name string) (liveSession, bool) {
	if isCodex(name) {
		return liveSession{}, false
	}
	return s.liveSessionNamed(name)
}

// handleChat returns chat events from a session's transcript, from offset onward (or the recent
// tail when offset is missing). The transcript id lets the client notice /clear or a resume
// switching the session to a new transcript.
func (s *server) handleChat(w http.ResponseWriter, r *http.Request) {
	began := time.Now()
	l, ok := s.liveSessionNamed(r.URL.Query().Get("name"))
	if !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	if idle, err := strconv.ParseFloat(r.URL.Query().Get("idle"), 64); err == nil && idle >= 0 { // seconds since the last touch, scroll or key, so the phone's clock does not matter
		at := time.Now().Add(-time.Duration(idle * float64(time.Second)))
		markSeen(l.Name, at)
		markClient(r.UserAgent(), at)
	}
	if r.URL.Query().Get("car") == "1" {
		s.car.Store(l.Name, time.Now())
	}
	if r.URL.Query().Get("focus") == "1" { // you're looking at it: no phone alerts for it meanwhile
		markWatching(l.Name, true)
		if at, ok := s.left.Load(l.Name); ok && began.Before(at.(time.Time)) { // but the page left while this was on its way
			markWatching(l.Name, false)
		}
	}
	var codex HookState
	var path string
	if isCodex(l.Name) {
		codex = readStates()[l.Name]
		l.SessionID, l.State = codex.SessionID, cmp.Or(codex.State, "running")
		path = codex.Transcript
		if t, found := transcripts.byPath(path); found && t.Codex {
			l.Title, ok = t.Title, true
		} else {
			ok = false
		}
	} else {
		path, ok = sessionTranscript(l.Name)
	}
	if !ok {
		resp := map[string]any{"events": []ChatEvent{}, "offset": -1, "transcript": "", "state": l.State, "model": s.modelInfo(l.Name)}
		if isCodex(l.Name) {
			resp["model"] = nil
			if codex.CodexPrompt != nil {
				resp["prompt"] = codex.CodexPrompt
			} else {
				resp["notice"] = "Open the terminal to sign in, trust the workspace, or select a saved Codex session."
			}
			writeJSON(w, resp)
			return
		}
		if isQwen(l.Name) {
			resp["model"] = nil
		}
		if !addLogin(resp, l.Name, "") { // a first run with no login shows Claude Code's sign-in
			if p, ok := panePrompt(l.Name); ok { // before the first hook: Claude may be asking to trust the folder
				resp["state"], resp["prompt"] = "waiting", p
			}
		}
		writeJSON(w, resp)
		return
	}
	if b, err := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64); err == nil && b >= 0 { // scrolled back: older history
		if r.URL.Query().Get("transcript") != l.SessionID {
			httpError(w, errors.New("unknown transcript"), http.StatusNotFound)
			return
		}
		events, start, _, err := readChatFrom(path, -1, b, chatPageBytes)
		if err != nil {
			httpError(w, err, http.StatusInternalServerError)
			return
		}
		linkFiles(events, l.Cwd)
		if events == nil {
			events = []ChatEvent{}
		}
		writeJSON(w, map[string]any{"events": events, "start": start})
		return
	}
	offset := int64(-1)
	if o, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64); err == nil && r.URL.Query().Get("transcript") == l.SessionID {
		offset = o
	}
	events, start, next, err := readChatFrom(path, offset, -1, chatPageBytes)
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	linkFiles(events, l.Cwd)
	if events == nil {
		events = []ChatEvent{}
	}
	resp := map[string]any{"events": events, "start": start, "offset": next, "more": moreChat(path, offset, next), "transcript": l.SessionID, "state": l.State, "title": l.Title, "model": s.modelInfo(l.Name)}
	if isCodex(l.Name) {
		resp["prompt"], resp["error"] = codex.CodexPrompt, codex.Error
		if !codex.CodexAsync {
			question := legacyCodexQuestion(l.Name, codex)
			resp["legacyQuestion"] = question
			resp["events"] = slices.DeleteFunc(events, func(e ChatEvent) bool {
				return (e.K == "user" && len(parseCodexAsyncReplies(e.Text)) > 0) ||
					(question != nil && e.K == "text" && e.Text == question.Text)
			})
		}
		settings := codexMenuSettings{id: codex.CodexModel, effort: codex.CodexEffort, mode: codex.CodexMode}
		legacy := codex.CodexModel == ""
		if legacy {
			settings = legacyCodexSettings(l.Name, l.SessionID, nil)
		}
		resp["context"] = s.codexContext(l.Name, l.SessionID, l.Cwd, settings.id)
		resp["model"] = map[string]any{"id": settings.id, "name": settings.name, "effort": settings.effort, "legacy": legacy}
		resp["mode"] = settings.mode
		if codex.State == "waiting" && codex.CodexAsk == nil && codex.CodexPrompt == nil {
			resp["notice"] = "Codex is waiting for an answer in the terminal."
		}
		if g := gitStatus(l.Cwd); g != nil {
			resp["git"] = g
		}
		writeJSON(w, resp)
		return
	}
	if c := sessionContext(l.Name); c != nil {
		resp["context"] = c
	}
	resp["usage"], resp["cache"] = sessionUsage(path)
	if isQwen(l.Name) { // its model can't be switched from here, and it has no prompt cache to lose
		resp["model"], resp["cache"], resp["context"] = nil, nil, qwenContext(path)
		if e := readStates()[l.Name].Error; e != "" {
			resp["error"] = e
		}
	}
	if g := gitStatus(l.Cwd); g != nil {
		resp["git"] = g
	}
	if t := sessionTodos(path); len(t) > 0 {
		resp["todos"] = t
	}
	if m := screenMode(paneLines(l.Name)); m != "" {
		resp["mode"] = m
	}
	if id := s.rewoundTo(l.Name, path); id != "" {
		resp["rewound"] = id
	}
	if addLogin(resp, l.Name, path) {
		writeJSON(w, resp)
		return
	}
	switch l.State {
	case "idle", "background": // a menu that comes up between turns, like the offer to install a language plugin
		if p, ok := panePrompt(l.Name); ok && p.cancel {
			// Claude Code's idle_prompt notification also fires while a question waits unanswered, so the
			// menu on screen may be that question, which already has its own card
			if _, asking := sessionAsk(l.Name, path); asking {
				resp["state"] = "waiting"
				break
			}
			resp["state"], resp["prompt"] = "waiting", p
		}
	case "working":
		// a permission menu shows before Claude Code's "waiting" notification, which lags ~6s: show it now.
		// Not a question in the transcript: it already has its own card, and a second one read off the
		// screen would answer Claude's menu behind that card's back.
		if p, ok := panePrompt(l.Name); ok && p.cancel {
			if _, asking := sessionAsk(l.Name, path); asking {
				resp["state"] = "waiting"
				break
			}
			p.Tool = promptTool(p, path, readStates()[l.Name].Tool)
			p.Key = p.key()
			resp["state"], resp["prompt"] = "waiting", p
			break
		}
		resp["activity"] = paneActivity(l.Name)
	case "waiting":
		if _, asking := sessionAsk(l.Name, path); !asking {
			if p, ok := panePrompt(l.Name); ok {
				p.Tool = promptTool(p, path, readStates()[l.Name].Tool)
				p.Key = p.key()
				resp["prompt"] = p
			} else if readStates()[l.Name].Event == "PreToolUse" {
				// the question or plan was just answered and Claude carries on; the hook saying so lags
				// a moment behind, and "waiting" with nothing to show would flash the open-terminal bar
				resp["state"], resp["activity"] = "working", paneActivity(l.Name)
			}
		}
	}
	writeJSON(w, resp)
}

// carLogPath is the steering wheel controls' debug log: what a phone in car mode saw (car buttons,
// its audio, the mic), sent while the controls are on, since a phone's audio state can't be watched
// from anywhere else. Kept under carLogMax; the older half moves to carlog.1.
func carLogPath() string { return filepath.Join(stateDir(), "carlog") }

const carLogMax = 512 << 10

var carLogMu sync.Mutex

func (s *server) handleCarLog(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Lines []string `json:"lines"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.Lines) > 200 {
		req.Lines = req.Lines[:200]
	}
	var b strings.Builder
	for _, l := range req.Lines {
		b.WriteString(clip(strings.ReplaceAll(l, "\n", " "), 500) + "\n")
	}
	carLogMu.Lock()
	defer carLogMu.Unlock()
	if info, err := os.Stat(carLogPath()); err == nil && info.Size() > carLogMax {
		os.Rename(carLogPath(), carLogPath()+".1")
	}
	os.MkdirAll(stateDir(), 0o700)
	if f, err := os.OpenFile(carLogPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		f.WriteString(b.String())
		f.Close()
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// handleUnwatch is sent by a page that stopped looking at a session (hidden, or its window lost
// focus), so its "needs you" alerts go out again at once.
func (s *server) handleUnwatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if validName(req.Name) {
		s.left.Store(req.Name, time.Now())
		markWatching(req.Name, false)
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// readyForText gets a chat ready for a typed message: before the first hook the folder trust screen
// must be answered (Enter would pick its "No, exit"), and the plugin prompt, which would swallow the
// message, is closed. Messages from the page and those a model switch held go through it.
func readyForText(name string) error {
	if _, started := sessionTranscript(name); !started { // the trust screen shows before the first hook
		if p, ok := panePrompt(name); ok && p.trust { // Enter would pick its "No, exit"
			return errors.New("answer the folder trust prompt first")
		}
	}
	if isQwen(name) && qwenMenu(name) {
		return errQwenMenu
	}
	if p, ok := panePrompt(name); ok && p.Title == pluginPrompt { // it would swallow the message
		sendKeys(name, []string{"Escape"})
		waitCleared(2*time.Second, func() bool { p, ok := panePrompt(name); return !ok || p.Title != pluginPrompt })
	}
	return nil
}

func (s *server) handleSend(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		Text string `json:"text"`
		Now  bool   `json:"now"` // send now instead of queueing behind Claude's turn
	}
	if !readJSON(w, r, &req) {
		return
	}
	if isCodex(req.Name) {
		s.handleCodexAction(w, r, req.Name, codexAction{Kind: "send", Text: req.Text, Now: req.Now})
		return
	}
	if _, ok := s.hookSessionNamed(req.Name); !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	defer lockScreen(req.Name)() // a screen tether has open would take the text
	if err := readyForText(req.Name); err != nil {
		httpError(w, err, http.StatusConflict)
		return
	}
	// during a model switch the message waits in tether and goes in right after it
	if req.Text != "" && s.sw != nil && s.sw.hold(req.Name, req.Text) {
		writeJSON(w, map[string]bool{"ok": true, "held": true})
		return
	}
	if err := sendText(req.Name, req.Text, req.Now); err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	if s.sw != nil {
		s.sw.noteSent(req.Name, req.Text)
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// once runs a request a page may have to repeat, because it lost the answer on a bad connection, only
// one time: the page gives each one an ID, and a repeat gets the answer of the first, also while that
// one is still going. One that failed can be tried again.
func once(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Once")
		if id == "" || len(id) > 64 {
			next(w, r)
			return
		}
		id = r.URL.Path + " " + id
		onces.Lock()
		for k, c := range onces.m {
			if time.Since(c.at) > onceKept {
				delete(onces.m, k)
			}
		}
		c, again := onces.m[id]
		if !again {
			c = &onceCall{at: time.Now(), done: make(chan struct{}), status: http.StatusInternalServerError}
			onces.m[id] = c
		}
		onces.Unlock()
		if again {
			w.Header().Set("X-Repeat", "1")
			select {
			case <-c.done:
			case <-r.Context().Done():
				return
			}
		} else {
			func() {
				defer func() { // also when it panics
					if c.status != http.StatusOK {
						onces.Lock()
						delete(onces.m, id)
						onces.Unlock()
					}
					close(c.done)
				}()
				b := &buffered{ResponseWriter: w, status: http.StatusOK}
				next(b, r)
				c.status, c.body = b.status, b.body.Bytes()
			}()
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(c.status)
		w.Write(c.body)
	}
}

const onceKept = 24 * time.Hour // a phone can be without signal for a while

type onceCall struct {
	at     time.Time
	done   chan struct{}
	status int
	body   []byte
}

var onces = struct {
	sync.Mutex
	m map[string]*onceCall
}{m: map[string]*onceCall{}}

// handleOnline is called by a browser that just reconnected. After 3 minutes or more without a
// connection it sends an ntfy alert, so a phone left in a pocket says it's back.
func (s *server) handleOnline(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name   string `json:"name"`   // the session that was open, for the alert's tap target
		Away   int    `json:"away"`   // seconds without a connection
		Queued int    `json:"queued"` // messages waiting to be sent
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Away >= 180 {
		if !validName(req.Name) {
			req.Name = ""
		}
		body := fmt.Sprintf("Reconnected after %dm.", req.Away/60)
		if req.Queued == 1 {
			body += " Sending 1 queued message."
		} else if req.Queued > 1 {
			body += fmt.Sprintf(" Sending %d queued messages.", req.Queued)
		}
		startPush(pushOnline, req.Name, "tether is back online", body, false)
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// handleRename renames a session with Claude's /rename: right away when Claude is idle (or no hook
// has reported yet), otherwise queued for the hook to send when the turn ends.
func (s *server) handleRename(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name  string `json:"name"`
		Title string `json:"title"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	title := strings.Join(strings.Fields(req.Title), " ")
	if title == "" || len(title) > 100 {
		httpError(w, errors.New("bad name"), http.StatusBadRequest)
		return
	}
	if isCodex(req.Name) {
		s.handleCodexAction(w, r, req.Name, codexAction{Kind: "rename", Text: title})
		return
	}
	if _, ok := s.hookSessionNamed(req.Name); !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	if err := queueRename(req.Name, title); err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	if st := readStates()[req.Name].State; st == "idle" || st == "" {
		flushRename(req.Name)
	}
	s.forgetLive()
	writeJSON(w, map[string]bool{"ok": true})
}

// handleAnswer answers the session's pending AskUserQuestion. The id must match the question that
// is actually waiting, so a stale page can't type keys into a different prompt.
func (s *server) handleAnswer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name    string   `json:"name"`
		ID      string   `json:"id"`
		Answers []Answer `json:"answers"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if isCodex(req.Name) {
		s.handleCodexAction(w, r, req.Name, codexAction{Kind: "answer", Key: req.ID, Answers: req.Answers})
		return
	}
	if _, ok := s.hookSessionNamed(req.Name); !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	path, ok := sessionTranscript(req.Name)
	if !ok {
		httpError(w, errors.New("no transcript for this session"), http.StatusConflict)
		return
	}
	ask, ok := pendingAsk(path)
	if !ok || ask.ID != req.ID {
		httpError(w, errors.New("that question is no longer waiting"), http.StatusConflict)
		return
	}
	keys, err := sessionAnswerKeys(req.Name, ask.Questions, req.Answers)
	if err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	if err := s.answerAsk(req.Name, path, req.ID, keys); err != nil {
		httpError(w, err, http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// answerAsk types the keys that answer the pending AskUserQuestion with this id, and checks it closed.
func (s *server) answerAsk(name, path, id string, keys []string) error {
	// the question is in the transcript a moment before its menu is on screen, and keys sent before that are lost
	waitCleared(3*time.Second, func() bool {
		_, shown := panePrompt(name)
		_, asking := sessionAsk(name, path)
		return shown && asking
	})
	if _, asking := sessionAsk(name, path); !asking {
		return errQwenMenu
	}
	focusMenu(name)
	if err := sendFirstKey(name, keys[0]); err != nil {
		return err
	}
	if len(keys) > 1 {
		time.Sleep(keyGap)
	}
	if err := sendKeys(name, keys[1:]); err != nil {
		return err
	}
	undo := markAnswered(name) // before the question closes, so no poll sees "waiting" with nothing to show
	s.forgetLive()
	// The keys only work if Claude's menu behaves as measured; check the question really closed.
	if !waitCleared(6*time.Second, func() bool { p, ok := sessionAsk(name, path); return !ok || p.ID != id }) {
		undo()
		s.forgetLive()
		return errors.New(agentName(name) + " did not take the answer: open the terminal and answer there")
	}
	s.qwenNext(name, undo)
	return nil
}

// handlePrompt picks an option of the numbered menu Claude is showing (permission prompt, plan
// approval). The question must still match what the pane shows, so a stale page can't press keys
// into a different menu.
func (s *server) handlePrompt(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string `json:"name"`
		Question string `json:"question"`
		Key      string `json:"key"`
		N        int    `json:"n"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if isCodex(req.Name) {
		s.handleCodexAction(w, r, req.Name, codexAction{Kind: "prompt", Key: req.Key, N: req.N})
		return
	}
	if _, ok := s.hookSessionNamed(req.Name); !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	p, ok := panePrompt(req.Name)
	if !ok || p.Question != req.Question || req.N < 1 || req.N > len(p.Options) {
		httpError(w, errors.New("that prompt is no longer showing"), http.StatusConflict)
		return
	}
	// every command asks the same question, so it also has to be about the same one
	if path, ok := sessionTranscript(req.Name); ok && req.Key != "" && req.Key != p.key() {
		if p.Tool = promptTool(p, path, readStates()[req.Name].Tool); req.Key != p.key() {
			httpError(w, errors.New(agentName(req.Name)+" is asking about something else now"), http.StatusConflict)
			return
		}
	}
	if err := s.pickOption(req.Name, p, req.N); err != nil {
		httpError(w, err, http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// pickOption presses option n of the menu p the pane is showing, and checks the menu closed.
func (s *server) pickOption(name string, p Prompt, n int) error {
	keys := p.Options[n-1].keys
	if keys == nil {
		keys = []string{strconv.Itoa(n)}
	}
	focusMenu(name)
	if err := sendFirstKey(name, keys[0]); err != nil {
		return err
	}
	if len(keys) > 1 {
		time.Sleep(keyGap)
	}
	if err := sendKeys(name, keys[1:]); err != nil {
		return err
	}
	undo := markAnswered(name) // before the menu closes, so no poll sees "waiting" with nothing to show
	s.forgetLive()
	if !waitCleared(4*time.Second, func() bool {
		q, ok := panePrompt(name)
		return !ok || q.Question != p.Question || q.qwen && q.key() != p.key()
	}) {
		undo()
		s.forgetLive()
		return errors.New(agentName(name) + " did not take the choice: open the terminal and answer there")
	}
	s.qwenNext(name, undo)
	return nil
}

// handleImage serves an image from the session's current transcript.
func (s *server) handleImage(w http.ResponseWriter, r *http.Request) {
	l, ok := s.hookSessionNamed(r.URL.Query().Get("name"))
	if !ok {
		http.Error(w, "unknown session", http.StatusNotFound)
		return
	}
	path, ok := sessionTranscript(l.Name)
	if !ok || r.URL.Query().Get("transcript") != l.SessionID {
		http.Error(w, "unknown transcript", http.StatusNotFound)
		return
	}
	mediaType, data, err := transcriptImage(path, r.URL.Query().Get("ref"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Write(data)
}

// handleImageFile serves a picture Claude put in a reply by its path. That can be anywhere, as
// screenshots are often in a temporary folder, but only pictures are sent.
func (s *server) handleImageFile(w http.ResponseWriter, r *http.Request) {
	l, ok := s.hookSessionNamed(r.URL.Query().Get("name"))
	path := r.URL.Query().Get("path")
	mediaType := imageFiles[strings.ToLower(filepath.Ext(path))]
	if !ok || mediaType == "" {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(l.Cwd, path)
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() { // a pipe could block
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	file, err := os.Open(path)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	defer file.Close()
	h := w.Header()
	h.Set("Content-Type", mediaType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox") // an SVG can carry scripts
	h.Set("Cache-Control", "private, no-cache")                                                // the file can change
	http.ServeContent(w, r, "", info.ModTime(), file)
}

// handleKey sends one of a few named keys: Esc interrupts Claude, Shift-Tab cycles its mode.
func (s *server) handleKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		Key  string `json:"key"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	key, ok := map[string]string{"escape": "Escape", "shift-tab": "BTab", "enter": "Enter", "ctrl-c": "C-c", "background": "C-b"}[req.Key]
	if !ok {
		httpError(w, errors.New("unknown key"), http.StatusBadRequest)
		return
	}
	if isCodex(req.Name) {
		if req.Key != "escape" && req.Key != "ctrl-c" {
			httpError(w, errors.New("use the Codex terminal for that key"), http.StatusBadRequest)
			return
		}
		s.handleCodexAction(w, r, req.Name, codexAction{Kind: "stop"})
		return
	}
	l, ok := s.hookSessionNamed(req.Name)
	if !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	if req.Key == "background" && l.State != "working" { // the key means something else in the message box
		httpError(w, errors.New("nothing is running"), http.StatusConflict)
		return
	}
	var err error
	if path, ok := sessionTranscript(req.Name); ok && key == "Escape" && l.State == "working" {
		err = stopClaude(req.Name, path)
	} else {
		err = sendKeys(req.Name, []string{key})
	}
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	// Esc and Ctrl-C interrupt Claude, and Claude Code runs no hook on an interrupt, so the session
	// would stay "working" or "waiting" (on a question that's gone) until its next turn.
	if key == "Escape" || key == "C-c" {
		markInterrupted(req.Name)
		s.forgetLive()
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// checkDir accepts an existing directory at or below root. Symlinks are resolved first, so a
// link inside root that points elsewhere (like ~/dev/scratch -> /tmp) is rejected.
func checkDir(dir, root string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", errors.New("directory must be an absolute path")
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", errors.New("no such directory")
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", errors.New("no such directory: " + root)
	}
	if real != realRoot && !strings.HasPrefix(real, realRoot+string(filepath.Separator)) {
		return "", errors.New("directory must be inside " + root)
	}
	if st, err := os.Stat(real); err != nil || !st.IsDir() {
		return "", errors.New("not a directory")
	}
	return filepath.Clean(dir), nil
}

// handleEvents tells an open page when to fetch, instead of it polling: "live" when the session
// list changed, "chat" when the named session's transcript, state, context use, activity or prompt did. The
// list is checked every 2s (a scan costs ~30ms), the session every 500ms, its screen only while
// Claude works or waits. The page still fetches every 15s in case a change slips past.
func (s *server) handleEvents(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name != "" && !validName(name) {
		http.Error(w, "unknown session", http.StatusNotFound)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	ctx := c.CloseRead(s.root)
	defer c.CloseNow()
	send := func(msg string) bool {
		wctx, cancel := context.WithTimeout(ctx, writeTimeout)
		defer cancel()
		return c.Write(wctx, websocket.MessageText, []byte(msg)) == nil
	}
	liveSig := func() string {
		list, _, _ := s.live()
		b, _ := json.Marshal(list)
		return string(b)
	}
	chatSig := func() string {
		st := readStates()[name]
		sig := fmt.Sprint(st.State, st.Event, st.Updated, st.Transcript)
		if s.sw != nil {
			sig += s.sw.mark(name) // a model switch moved along
		}
		for _, path := range []string{st.Transcript, filepath.Join(contextDir(), name+".json"), filepath.Join(modelDir(), name+".json")} {
			if info, err := os.Stat(path); err == nil {
				sig += fmt.Sprint(info.Size(), info.ModTime().UnixNano())
			}
		}
		if isCodex(name) {
			return sig + strconv.FormatInt(st.At, 10)
		}
		// what the screen says, not its spinner or seconds, which the page counts itself
		out, _ := tmux("capture-pane", "-p", "-t", "="+name+":")
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		if isQwen(name) {
			p, _ := qwenPrompt(lines)
			words, _, _ := strings.Cut(qwenActivity(lines), " (")
			return sig + p.Question + p.key() + words
		}
		for i := len(lines) - 1; i >= 0 && i >= len(lines)-20 && st.State != "idle"; i-- {
			if m := activityRe.FindStringSubmatch(strings.TrimSpace(lines[i])); m != nil {
				sig += m[1] + " (" // the time has come up
				break
			}
			if a := cmp.Or(activityText(lines[i]), retryText(lines[i:])); a != "" {
				sig += a
				break
			}
		}
		if p, ok := screenPrompt(lines); ok {
			sig += fmt.Sprint(p.Question, p.cancel)
		}
		return sig
	}
	lastLive, lastChat, lastState := liveSig(), "", ""
	watchChat := name != ""
	if watchChat {
		lastChat = chatSig()
		lastState = readStates()[name].State
	}
	tick, ping := time.NewTicker(500*time.Millisecond), time.NewTicker(pingEvery)
	defer tick.Stop()
	defer ping.Stop()
	for n := 1; ; n++ {
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, pingTimeout)
			err := c.Ping(pctx)
			cancel()
			if err != nil || !send("ping") { // a page can't see the ping itself, and has to notice a dead connection too
				return
			}
		case <-tick.C:
			if n%4 == 0 {
				if !s.mayStay(r) {
					c.Close(websocket.StatusPolicyViolation, "signed out")
					return
				}
				if sig := liveSig(); sig != lastLive {
					lastLive = sig
					if !send("live") {
						return
					}
				}
			}
			if watchChat {
				if st := readStates()[name].State; st != lastState { // a turn ended: car mode's speech gets a head start
					if st == "idle" && lastState == "working" && s.carRecently(name) {
						go s.prepareSpeech(name)
					}
					lastState = st
				}
				if sig := chatSig(); sig != lastChat {
					lastChat = sig
					s.forgetLive() // the page asks at once, and a kept list may still have the state from before
					if !send("chat") {
						return
					}
				}
			}
		}
	}
}

// handleWS attaches a tmux client on a PTY to the session and relays it over a WebSocket.
// Binary frames carry terminal bytes both ways; text frames carry JSON control messages.
func (s *server) handleWS(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	cols, _ := strconv.Atoi(r.URL.Query().Get("cols"))
	rows, _ := strconv.Atoi(r.URL.Query().Get("rows"))
	if !validName(name) || !sessionExists(name) {
		http.Error(w, "unknown session", http.StatusNotFound)
		return
	}

	// Accept rejects any Origin whose host differs from the request Host.
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	c.SetReadLimit(1 << 20)
	touchWebUse(name)

	s.viewers.Add(1)
	defer s.viewers.Done()
	ctx, cancel := context.WithCancel(s.root)
	defer cancel()

	cmd := exec.Command("tmux", tmuxArgs("attach-session", "-t", "="+name)...)
	cmd.Env = append(cleanEnv(), "TERM=xterm-256color", "COLORTERM=truecolor")
	ptmx, err := pty.StartWithAttrs(cmd, winsize(cols, rows), attachAttrs())
	if err != nil {
		c.Close(websocket.StatusInternalError, "attach failed")
		return
	}
	log.Printf("viewer attached to %s", name)
	defer func() {
		cmd.Process.Signal(syscall.SIGHUP) // tmux client detaches cleanly on hangup
		ptmx.Close()
		done := make(chan struct{})
		go func() { cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			cmd.Process.Kill()
			<-done
		}
		log.Printf("viewer detached from %s", name)
	}()

	// PTY -> browser. EOF means the tmux client exited: session ended or was killed.
	go func() {
		defer cancel()
		buf := make([]byte, 32<<10)
		for {
			n, err := ptmx.Read(buf)
			if n > 0 {
				wctx, wcancel := context.WithTimeout(ctx, writeTimeout)
				werr := c.Write(wctx, websocket.MessageBinary, buf[:n])
				wcancel()
				if werr != nil {
					return
				}
			}
			if err != nil {
				wctx, wcancel := context.WithTimeout(ctx, time.Second)
				c.Write(wctx, websocket.MessageText, []byte(`{"t":"exit"}`))
				wcancel()
				c.Close(websocket.StatusNormalClosure, "session ended")
				return
			}
		}
	}()

	// Keepalive: a phone that sleeps leaves a dead socket; this notices and frees the viewer.
	go func() {
		t, signin := time.NewTicker(pingEvery), time.NewTicker(2*time.Second)
		defer t.Stop()
		defer signin.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-signin.C:
				if !s.mayStay(r) {
					c.Close(websocket.StatusPolicyViolation, "signed out")
					cancel()
					return
				}
			case <-t.C:
				pctx, pcancel := context.WithTimeout(ctx, pingTimeout)
				err := c.Ping(pctx)
				if err == nil {
					err = c.Write(pctx, websocket.MessageText, []byte(`{"t":"ping"}`)) // for the page, which can't see the ping itself
				}
				pcancel()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()

	// Browser -> PTY.
	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			c.CloseNow()
			return
		}
		if typ == websocket.MessageBinary {
			if _, err := ptmx.Write(data); err != nil {
				return
			}
			continue
		}
		var msg struct {
			T    string `json:"t"`
			Cols int    `json:"cols"`
			Rows int    `json:"rows"`
		}
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		if msg.T == "resize" {
			pty.Setsize(ptmx, winsize(msg.Cols, msg.Rows))
		}
	}
}

func winsize(cols, rows int) *pty.Winsize {
	return &pty.Winsize{Cols: uint16(clamp(cols, 20, 500, 80)), Rows: uint16(clamp(rows, 5, 300, 24))}
}

func clamp(v, lo, hi, def int) int {
	if v == 0 {
		return def
	}
	return min(max(v, lo), hi)
}

// handleUploadImage serves an image uploaded to a session. A message sent while Claude works
// reaches the transcript as text with the upload's path rather than as an image, so the chat shows
// the image from here.
func (s *server) handleUploadImage(w http.ResponseWriter, r *http.Request) {
	name, file := r.URL.Query().Get("name"), r.URL.Query().Get("file")
	types := map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp"}
	mediaType, ok := types[strings.ToLower(filepath.Ext(file))]
	if _, live := s.liveSessionNamed(name); !live || !ok || file != filepath.Base(file) || strings.HasPrefix(file, ".") {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	data, err := os.ReadFile(filepath.Join(uploadsDir(), name, file))
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Write(data)
}

// handleUpload saves a file sent from the page (a photo, a log) for a session and returns its path,
// which the page puts into the message so Claude can read the file.
func (s *server) handleUpload(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if _, ok := s.liveSessionNamed(name); !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	dir := filepath.Join(uploadsDir(), name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	f, err := os.CreateTemp(dir, time.Now().Format("150405")+"-*-"+uploadName(r.URL.Query().Get("filename")))
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	_, err = io.Copy(f, http.MaxBytesReader(w, r.Body, 50<<20))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		httpError(w, errors.New("upload failed (the limit is 50 MB)"), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]string{"path": f.Name()})
}

// uploadName keeps a short, safe file name: letters, digits, dot, dash and underscore only.
func uploadName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 128 && (r == '.' || r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return r
		}
		return '_'
	}, filepath.Base(s))
	s = strings.TrimLeft(s, "._")
	if len(s) > 80 {
		s = s[len(s)-80:]
	}
	if s == "" {
		return "file"
	}
	return s
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(v); err != nil {
		httpError(w, errors.New("bad request"), http.StatusBadRequest)
		return false
	}
	return true
}

// buffered holds a response back so slim can look at it whole.
type buffered struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (b *buffered) WriteHeader(status int)      { b.status = status }
func (b *buffered) Write(p []byte) (int, error) { return b.body.Write(p) }

// slim saves phones data: text is gzipped, and a browser that already has the current copy of
// something gets an empty 304. Images are left alone: they don't compress, and have a max-age.
func slim(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if r.Method != http.MethodGet || r.Header.Get("Range") != "" || p == "/ws" || p == "/api/events" || p == "/api/image" || p == "/api/image/file" || p == "/api/file/raw" || p == "/api/upload" {
			next.ServeHTTP(w, r)
			return
		}
		b := &buffered{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(b, r)
		h, body := w.Header(), b.body.Bytes()
		h.Set("Vary", "Accept-Encoding")
		if b.status == http.StatusOK && p == "/api/chat" {
			h.Set("Cache-Control", "no-store") // every poll has its own URL, so a kept copy is never used
		} else if b.status == http.StatusOK {
			etag := fmt.Sprintf(`W/"%x"`, sha256.Sum256(body))
			h.Set("ETag", etag)
			if strings.Contains(r.Header.Get("If-None-Match"), etag) {
				h.Del("Content-Type")
				h.Del("Content-Length")
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		ct := h.Get("Content-Type")
		text := strings.HasPrefix(ct, "text/") || strings.Contains(ct, "json") || strings.Contains(ct, "svg")
		if text && len(body) >= 1024 && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			var z bytes.Buffer
			gz := gzip.NewWriter(&z)
			gz.Write(body)
			gz.Close()
			body = z.Bytes()
			h.Set("Content-Encoding", "gzip")
		}
		h.Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(b.status)
		w.Write(body)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// isAPI reports whether the request is for the API or the terminal socket, which keep plain errors
// for the app's own code to read instead of the HTML error page.
func isAPI(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/ws"
}

// errorPage answers a browser with the styled error page. The offline page is the same page with
// status 200, so the service worker can cache it; it shows "offline" in place of the code.
func errorPage(w http.ResponseWriter, code int, title, text string) {
	css, _ := webFS.ReadFile("assets/web/error.css")
	page := struct {
		Code, Title, Text, Action string
		CSS                       template.CSS
	}{strconv.Itoa(code), title, text, "Back to sessions", template.CSS(css)}
	if code == http.StatusOK {
		page.Code, page.Action = "offline", "Try again"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	errorTmpl.Execute(w, page)
}

func httpError(w http.ResponseWriter, err error, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

// appPage serves the app's files, and the app itself at /share too, behind the same sign-in as /.
func appPage(static fs.FS, files http.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/share" {
			r = r.Clone(r.Context())
			r.URL.Path, r.URL.RawQuery = "/", ""
			w.Header().Set("Cache-Control", "no-store") // what was shared is in the address: kept nowhere
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name == "" {
			name = "."
		}
		if name == "." {
			w.Header().Set("X-Tether-App", buildID()) // the app itself, not the sign-in page or a proxy's
		}
		if _, err := fs.Stat(static, name); err != nil && !isAPI(r) {
			errorPage(w, http.StatusNotFound, "Page not found", "There's nothing at this address.")
			return
		}
		files.ServeHTTP(w, r)
	}
}

// shareGate lets /share through only when the browser itself opened it: a share from another app or
// the home screen (Sec-Fetch-Site: none), or this app's own reload after signing in (same-origin).
// A link from any site, or a browser that doesn't say, is sent to / without the query, before the
// sign-in page can keep it: what's shared goes into a message box for an agent that runs commands.
func shareGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/share" {
			if site := r.Header.Get("Sec-Fetch-Site"); site != "none" && site != "same-origin" {
				http.Redirect(w, r, "/", http.StatusSeeOther)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
