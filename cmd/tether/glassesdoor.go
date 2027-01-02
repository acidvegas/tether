// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/glassesdoor.go

package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// glassesDoor decides who gets in: the one phone that is paired. The code alone isn't enough, as it's in
// the app's settings and in whatever picture was taken of it. The first device to come with a new code is
// the phone, and Tailscale makes sure that an address stays the same device's.
type glassesDoor struct {
	code [32]byte // its hash

	mu    sync.Mutex
	phone string // the paired phone's address, empty until there is one
	tries map[netip.Addr]*glassesTries
}

// glassesTries is what one address got wrong.
type glassesTries struct {
	last  [32]byte // the code it came with, so that an app repeating an old one counts once
	fails int
	locks int
	until time.Time
	told  bool // you know that it has the right code
}

// glassesPhonePath holds the paired phone's address, and the hash of the code it paired with.
func glassesPhonePath() string { return filepath.Join(filepath.Dir(pushConfigPath()), "glasses-phone") }

const brokenPhone = "nobody"

// pairedPhone returns the address of the phone that paired with a code, empty when none did, and
// brokenPhone when the file can't be read: then nobody gets in, rather than whoever comes first.
func pairedPhone(code string) string {
	if _, err := os.Stat(glassesPhonePath()); os.IsNotExist(err) {
		return ""
	}
	cfg := readEnv(glassesPhonePath())
	ip, err := netip.ParseAddr(cfg["GLASSES_PHONE"])
	if err != nil || cfg["GLASSES_CODE"] == "" {
		return brokenPhone
	}
	if cfg["GLASSES_CODE"] != codeHash(sha256.Sum256([]byte(code))) {
		return "" // it's from an older code
	}
	return ip.String()
}

func codeHash(sum [32]byte) string { return hex.EncodeToString(sum[:]) }

func newGlassesDoor(code string) *glassesDoor {
	d := &glassesDoor{code: sha256.Sum256([]byte(code)), phone: pairedPhone(code), tries: map[netip.Addr]*glassesTries{}}
	if d.phone == brokenPhone {
		log.Printf("glasses: nobody gets in, as %s can't be read: run tether glasses --new", glassesPhonePath())
	}
	return d
}

// glassesToken is the code a request came with.
func glassesToken(r *http.Request) string {
	if auth := r.Header.Get("Authorization"); auth != "" { // a wrong one isn't made up for by the address
		if kind, t, ok := strings.Cut(auth, " "); ok && strings.EqualFold(kind, "bearer") {
			return t
		}
		return ""
	}
	if t := r.URL.Query()["token"]; len(t) == 1 {
		return t[0]
	}
	return ""
}

// glassesSender is the address a request came from, and whether it's a device's own. It isn't when tether
// listens on loopback: then every device comes through a proxy on this machine. Anything else that isn't
// Tailscale is refused, as Linux also takes what a device on the home network sends to the Tailscale address.
func glassesSender(r *http.Request) (ip netip.Addr, known bool, err *glassesError) {
	from, bad := netip.ParseAddrPort(r.RemoteAddr)
	ip = from.Addr().Unmap().WithZone("")
	at, _ := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	switch {
	case bad == nil && isTailscale(ip):
		return ip, true, nil
	case bad == nil && ip.IsLoopback() && at != nil && at.IP.IsLoopback():
		return ip, false, nil
	}
	return ip, false, &glassesError{http.StatusForbidden, "Connect over Tailscale"}
}

// enter lets a request in, or says why not.
func (d *glassesDoor) enter(r *http.Request) *glassesError {
	ip, known, refused := glassesSender(r)
	if refused != nil {
		return refused
	}
	token := glassesToken(r)
	if token == "" {
		return &glassesError{http.StatusUnauthorized, "Unauthorized"}
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	t := d.tries[ip]
	if t == nil {
		t = &glassesTries{}
		d.tries[ip] = t
	}
	locked := time.Until(t.until)
	if known && locked > 0 {
		return &glassesError{http.StatusTooManyRequests, "Too many wrong codes: try again in " + lockText(max(locked.Round(time.Minute), time.Minute))}
	}
	sum := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare(sum[:], d.code[:]) != 1 {
		if sum != t.last && locked <= 0 {
			t.last = sum
			t.fails++
			log.Printf("glasses: wrong code from %s (%d of %d)", ip, t.fails, pinTries)
			if t.fails >= pinTries {
				wait := min(pinLockout<<min(t.locks, 10), pinLockMax)
				t.fails, t.locks, t.until = 0, t.locks+1, time.Now().Add(wait)
				what := "It can't try again for " + lockText(wait) + "."
				if !known {
					what = "The computer's log says when."
				}
				startPush(pushPIN, "", "Wrong glasses codes", fmt.Sprintf("A device on your Tailscale network tried %d wrong codes for your glasses. %s", pinTries, what), false)
			}
		}
		return &glassesError{http.StatusUnauthorized, "Unauthorized"}
	}
	if known && d.phone == "" {
		d.pair(ip)
	}
	if known && d.phone != ip.String() {
		if !t.told && d.phone != brokenPhone {
			t.told = true
			log.Printf("glasses: %s has the code, but isn't the phone that is paired: refused", ip)
			startPush(pushPIN, "", "Another device has your glasses code", "It was refused, as your phone is paired already. If it's your new phone, or you don't know it, run tether glasses --new.", false)
		}
		return &glassesError{http.StatusForbidden, "Another phone is paired: run tether glasses --new on the computer, and scan the new code"}
	}
	delete(d.tries, ip)
	return nil
}

// pair makes a device the phone.
func (d *glassesDoor) pair(ip netip.Addr) {
	d.phone = ip.String()
	log.Printf("glasses: paired with %s", ip)
	if err := savePhone(d.code, d.phone); err != nil {
		log.Printf("glasses: the phone isn't remembered after a restart: %v", err)
	}
	startPush(pushPIN, "", "Glasses paired", "A phone can now use Tether through Even Realities glasses, and no other device can. If it isn't yours, run tether glasses --off.", false)
}

func savePhone(code [32]byte, phone string) error {
	return writeAtomic(glassesPhonePath(), []byte("# written by tether: the one phone that glasses can connect through\nGLASSES_CODE="+codeHash(code)+"\nGLASSES_PHONE="+phone+"\n"))
}

// forgetPhone unpairs the phone.
func forgetPhone() error {
	if err := os.Remove(glassesPhonePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
