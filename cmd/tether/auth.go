// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/auth.go

package main

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

// The optional PIN lock. Off until `tether pin` sets one; then every page, API call and socket
// needs a sign-in cookie, which lasts 30 days from the last use on that device. Five wrong PINs
// lock sign-in for 15 minutes, and twice as long each time it happens again before the right one,
// up to 4 hours. `tether pin --clear` removes the PIN, `tether pin --signout` signs
// every device out.
const (
	pinIter      = 600_000
	authCookie   = "tether_auth"
	authLife     = 30 * 24 * time.Hour
	authRenew    = 24 * time.Hour // a cookie older than this is renewed on use
	pinTries     = 5
	pinLockout   = 15 * time.Minute
	pinLockMax   = 4 * time.Hour
	pinMinDigits = 4
	pinMaxDigits = 12
)

var pinRe = regexp.MustCompile(fmt.Sprintf(`^[0-9]{%d,%d}$`, pinMinDigits, pinMaxDigits))

func pinPath() string {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "tether", "pin")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "tether", "pin")
}

// movePIN moves a PIN set by an older tether, which kept it in the state folder.
func movePIN() {
	if _, err := os.Stat(pinPath()); os.IsNotExist(err) {
		os.MkdirAll(filepath.Dir(pinPath()), 0o700)
		os.Rename(filepath.Join(stateDir(), "pin"), pinPath())
	}
}

// pinFile is the PIN's salted hash and the key that signs sign-in cookies. A new key signs every
// device out.
type pinFile struct {
	Salt []byte `json:"salt"`
	Hash []byte `json:"hash"`
	Iter int    `json:"iter"`
	Key  []byte `json:"key"`

	Keys []passkey `json:"keys,omitempty"` // with any, the PIN no longer signs in; there may be none then
}

// pinLock is the PIN file as last read, reloaded when it is replaced on disk, and the wrong-PIN count.
type pinLock struct {
	mu     sync.Mutex
	try    sync.Mutex  // one PIN check at a time, so a burst of guesses can't outrun the lockout
	info   os.FileInfo // the file pin was read from; tether pin writes a new file (see writeAtomic)
	pin    *pinFile
	fails  int
	locks  int // lockouts since the last right PIN
	locked time.Time
}

// brokenPIN stands in for a PIN file that is there but can't be read: nobody signs in until it is
// fixed, rather than the lock silently turning off.
var brokenPIN = &pinFile{Key: func() []byte { k := make([]byte, 32); rand.Read(k); return k }()}

// current returns the PIN file, nil when no PIN is set, or brokenPIN when the file can't be read.
func (l *pinLock) current() *pinFile {
	l.mu.Lock()
	defer l.mu.Unlock()
	info, err := os.Stat(pinPath())
	if os.IsNotExist(err) {
		l.pin, l.info = nil, nil
		return nil
	}
	if err != nil {
		l.pin, l.info = nil, nil
		return brokenPIN
	}
	if l.pin != nil && os.SameFile(info, l.info) && info.ModTime().Equal(l.info.ModTime()) {
		return l.pin
	}
	data, err := os.ReadFile(pinPath())
	p := new(pinFile)
	if err != nil || json.Unmarshal(data, p) != nil || (len(p.Hash) == 0 && len(p.Keys) == 0) || len(p.Key) == 0 {
		p = brokenPIN
	}
	if l.pin != nil { // set again on the machine, the way out of a lockout
		l.fails, l.locks, l.locked = 0, 0, time.Time{}
	}
	l.pin, l.info = p, info
	return l.pin
}

// check compares pin to the stored hash, counting wrong tries toward the lockout.
func (l *pinLock) check(p *pinFile, pin string) error {
	if p == brokenPIN {
		log.Printf("sign-in refused: %s can't be read; run tether pin again", pinPath())
		return errors.New("the PIN file can't be read: run tether pin on the machine")
	}
	l.try.Lock()
	defer l.try.Unlock()
	l.mu.Lock()
	if time.Now().Before(l.locked) {
		wait := time.Until(l.locked).Round(time.Minute)
		l.mu.Unlock()
		return fmt.Errorf("too many wrong PINs: try again in %s", lockText(max(wait, time.Minute)))
	}
	l.mu.Unlock()
	h, err := pbkdf2.Key(sha256.New, pin, p.Salt, p.Iter, len(p.Hash))
	l.mu.Lock()
	defer l.mu.Unlock()
	if err != nil || subtle.ConstantTimeCompare(h, p.Hash) != 1 {
		l.fails++
		log.Printf("wrong PIN (%d of %d)", l.fails, pinTries)
		if l.fails >= pinTries {
			wait := min(pinLockout<<min(l.locks, 10), pinLockMax)
			l.fails, l.locks, l.locked = 0, l.locks+1, time.Now().Add(wait)
			log.Printf("sign-in is locked for %v", wait)
			startPush(pushPIN, "", "Wrong PINs", fmt.Sprintf("Someone entered %d wrong PINs in a row. Signing in is locked for %s.", pinTries, lockText(wait)), false)
		}
		return errors.New("wrong PIN")
	}
	l.fails, l.locks = 0, 0
	return nil
}

// lockText is a wait in words, like "15 minutes" or "2 hours".
func lockText(d time.Duration) string {
	n, unit := int(d.Minutes()), "minute"
	if d >= time.Hour && d%time.Hour == 0 {
		n, unit = int(d.Hours()), "hour"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

// savePIN stores a new PIN with a new signing key, or removes the PIN when pin is "". Passkeys stay.
func savePIN(pin string) error {
	var keys []passkey
	if p := new(pinLock).current(); p != nil {
		keys = p.Keys
	}
	if pin == "" && len(keys) > 0 {
		p := *new(pinLock).current()
		p.Salt, p.Hash = nil, nil
		return p.save()
	}
	if pin == "" {
		if err := os.Remove(pinPath()); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	p := pinFile{Salt: make([]byte, 16), Iter: pinIter, Key: make([]byte, 32), Keys: keys}
	rand.Read(p.Salt)
	rand.Read(p.Key)
	var err error
	if p.Hash, err = pbkdf2.Key(sha256.New, pin, p.Salt, p.Iter, 32); err != nil {
		return err
	}
	data, _ := json.Marshal(p)
	if err := writeAtomic(pinPath(), data); err != nil {
		return fmt.Errorf("could not save the PIN: %w", err)
	}
	return nil
}

// newKey replaces the cookie signing key, which signs every device out.
func newKey(p *pinFile) error {
	q := *p
	q.Key = make([]byte, 32)
	rand.Read(q.Key)
	data, _ := json.Marshal(q)
	return writeAtomic(pinPath(), data)
}

// cookieValue is the cookie's issue time and its signature.
func cookieValue(key []byte, issued time.Time) string {
	b := binary.BigEndian.AppendUint64(nil, uint64(issued.Unix()))
	m := hmac.New(sha256.New, key)
	m.Write(b)
	return base64.RawURLEncoding.EncodeToString(b) + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// cookieIssued returns when a valid, unexpired cookie was issued.
func cookieIssued(key []byte, v string) (time.Time, bool) {
	ts, sig, ok := strings.Cut(v, ".")
	b, err1 := base64.RawURLEncoding.DecodeString(ts)
	s, err2 := base64.RawURLEncoding.DecodeString(sig)
	if !ok || err1 != nil || err2 != nil || len(b) != 8 {
		return time.Time{}, false
	}
	m := hmac.New(sha256.New, key)
	m.Write(b)
	if !hmac.Equal(s, m.Sum(nil)) {
		return time.Time{}, false
	}
	issued := time.Unix(int64(binary.BigEndian.Uint64(b)), 0)
	return issued, time.Since(issued) < authLife && time.Until(issued) < time.Minute
}

func setAuthCookie(w http.ResponseWriter, r *http.Request, key []byte) {
	http.SetCookie(w, &http.Cookie{
		Name: authCookie, Value: cookieValue(key, time.Now()), Path: "/", MaxAge: int(authLife.Seconds()),
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" || strings.HasPrefix(r.Header.Get("Origin"), "https://"),
	})
}

// signedIn reports whether the request carries a valid cookie for p.
func signedIn(r *http.Request, p *pinFile) (time.Time, bool) {
	c, err := r.Cookie(authCookie)
	if err != nil {
		return time.Time{}, false
	}
	return cookieIssued(p.Key, c.Value)
}

// mayStay reports whether an open socket's sign-in is still good: no PIN, or the cookie it came with
// hasn't been signed out since.
func (s *server) mayStay(r *http.Request) bool {
	p := s.pin.current()
	if p == nil {
		return !s.exposed
	}
	_, ok := signedIn(r, p)
	return ok
}

// openPaths are served without signing in: the sign-in page's own files.
func openPath(p string) bool {
	return p == "/login.js" || p == "/keys.js" || p == "/api/login" || p == "/api/key/challenge" || p == "/api/key/login" || p == "/offline.html" || p == "/sw.js" || p == "/manifest.webmanifest" ||
		strings.HasPrefix(p, "/fonts/") || strings.HasPrefix(p, "/icons/")
}

//go:embed assets/login.html
var loginHTML string

var loginTmpl = template.Must(template.New("login").Parse(loginHTML))

// auth asks for the PIN when one is set: API calls and sockets get 401, pages the sign-in page.
func (s *server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := s.pin.current()
		if p == nil && s.exposed { // removed while running
			errorPage(w, http.StatusForbidden, "No PIN is set", "tether is open to the network, so it needs one. Run tether pin on the machine.")
			return
		}
		if p == nil || openPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		issued, ok := signedIn(r, p)
		if !ok {
			if isAPI(r) {
				httpError(w, errors.New("sign in"), http.StatusUnauthorized)
				return
			}
			css, _ := webFS.ReadFile("assets/web/error.css")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			loginTmpl.Execute(w, struct {
				CSS template.CSS
				Key bool
			}{template.CSS(css), len(p.Keys) > 0})
			return
		}
		if time.Since(issued) > authRenew { // in use: another 30 days from now
			setAuthCookie(w, r, p.Key)
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PIN string `json:"pin"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	p := s.pin.current()
	if p == nil {
		writeJSON(w, map[string]bool{"ok": true})
		return
	}
	if len(p.Keys) > 0 {
		httpError(w, errors.New("the PIN is off, as there's a passkey: reload the page to use it"), http.StatusUnauthorized)
		return
	}
	if err := s.pin.check(p, req.PIN); err != nil {
		httpError(w, err, http.StatusUnauthorized)
		return
	}
	setAuthCookie(w, r, p.Key)
	writeJSON(w, map[string]bool{"ok": true})
}

// cmdPin sets the PIN, asked for on the terminal, or with --clear removes it, or with --signout
// signs every device out. A running tether picks up the change at once.
func cmdPin(args []string) error {
	switch {
	case len(args) == 0:
		pin, err := readPIN(fmt.Sprintf("New PIN (%d-%d digits): ", pinMinDigits, pinMaxDigits))
		if err != nil {
			return err
		}
		if !pinRe.MatchString(pin) {
			return fmt.Errorf("the PIN must be %d to %d digits", pinMinDigits, pinMaxDigits)
		}
		again, err := readPIN("Again: ")
		if err != nil {
			return err
		}
		if again != pin {
			return errors.New("the PINs don't match")
		}
		if err := savePIN(pin); err != nil {
			return err
		}
		if p := new(pinLock).current(); p != nil && len(p.Keys) > 0 {
			fmt.Println("PIN set, and every device is signed out. It isn't used while there's a passkey: see tether key")
			return nil
		}
		fmt.Println("PIN set: every device must enter it to use the web UI")
	case len(args) == 1 && args[0] == "--clear":
		if err := savePIN(""); err != nil {
			return err
		}
		if p := new(pinLock).current(); p != nil && len(p.Keys) > 0 {
			fmt.Println("PIN removed. Signing in still needs a passkey: see tether key")
			return nil
		}
		fmt.Println("PIN removed: the web UI no longer asks for one")
	case len(args) == 1 && args[0] == "--signout":
		p := new(pinLock).current()
		if p == nil {
			return errors.New("no PIN is set")
		}
		if p == brokenPIN {
			return fmt.Errorf("%s can't be read: run tether pin to set the PIN again", pinPath())
		}
		if err := newKey(p); err != nil {
			return fmt.Errorf("could not sign devices out: %w", err)
		}
		fmt.Println("Every device is signed out")
	default:
		return errors.New("usage: tether pin [--clear | --signout]")
	}
	return nil
}

// readPIN reads a line from the terminal without echoing it.
func readPIN(prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("tether pin asks for the PIN, so run it in a terminal")
	}
	fmt.Print(prompt)
	b, err := term.ReadPassword(fd)
	fmt.Println()
	return strings.TrimSpace(string(b)), err
}
