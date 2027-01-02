// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/glassesdoor_test.go

package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"testing"
	"time"
)

func TestGlassesDoor(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const phone, other, proxy = "100.101.1.1", "100.101.2.2", "127.0.0.1"
	try := func(d *glassesDoor, from, code string) int {
		r, _ := http.NewRequest("GET", "http://x/api/sessions", nil)
		r.RemoteAddr = netip.AddrPortFrom(netip.MustParseAddr(from), 5000).String()
		at := net.IPv4(100, 101, 102, 103)
		if from == proxy {
			at = net.IPv4(127, 0, 0, 1)
		}
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: at, Port: 3457}))
		if code != "" {
			r.Header.Set("Authorization", "Bearer "+code)
		}
		if err := d.enter(r); err != nil {
			return err.status
		}
		return 200
	}
	want := func(what string, got, code int) {
		t.Helper()
		if got != code {
			t.Errorf("%s: %d, want %d", what, got, code)
		}
	}

	d := newGlassesDoor("right")
	want("no code", try(d, other, ""), 401)
	want("a wrong code", try(d, other, "wrong"), 401)
	want("the first phone", try(d, phone, "right"), 200)
	want("the same phone", try(d, phone, "right"), 200)
	want("another device", try(d, other, "right"), 403)
	if got := pairedPhone("right"); got != phone {
		t.Errorf("paired with %q", got)
	}

	d = newGlassesDoor("right") // tether restarted
	want("another device after a restart", try(d, other, "right"), 403)
	want("the phone after a restart", try(d, phone, "right"), 200)

	// an app that keeps trying an old code isn't guessing, and doesn't lock itself out of the new one
	d = newGlassesDoor("new")
	if got := pairedPhone("new"); got != "" {
		t.Errorf("a new code is paired with %q", got)
	}
	for range 3 * pinTries {
		want("the old code", try(d, phone, "right"), 401)
	}
	want("the new code", try(d, phone, "new"), 200)

	for i := range pinTries {
		want("a guess", try(d, other, fmt.Sprint("guess", i)), 401)
	}
	want("one guess too many", try(d, other, "guess"), 429)
	want("the right code while locked", try(d, other, "new"), 429)
	want("the phone meanwhile", try(d, phone, "new"), 200)
	d.tries[netip.MustParseAddr(other)].until = time.Now().Add(-time.Second)
	want("later", try(d, other, "guess"), 401)

	// behind a proxy everything comes from this machine, so it can't tell devices apart or lock one out
	d = newGlassesDoor("proxied")
	for i := range 2 * pinTries {
		want("a guess through the proxy", try(d, proxy, fmt.Sprint("guess", i)), 401)
	}
	want("the phone through the proxy", try(d, proxy, "proxied"), 200)
	if got := pairedPhone("proxied"); got != "" {
		t.Errorf("the proxy is paired: %q", got)
	}

	// Linux also answers on the Tailscale address for a device on the home network that sends it there
	d = newGlassesDoor("new")
	for _, from := range []string{"192.168.1.20", "10.0.0.5", "fe80::1", "8.8.8.8", "::ffff:192.168.1.20"} {
		want("not over Tailscale, "+from, try(d, from, "new"), 403)
	}
	r, _ := http.NewRequest("GET", "http://x/api/sessions?token=new", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.IPv4(100, 101, 102, 103), Port: 3457}))
	if err := d.enter(r); err == nil || err.status != 403 {
		t.Errorf("this machine on the Tailscale address: %v", err)
	}
	want("the phone after all that", try(d, phone, "new"), 200)

	// nobody gets in on a file that says nothing
	os.WriteFile(glassesPhonePath(), []byte("garbage"), 0o600)
	want("a broken file", try(newGlassesDoor("new"), phone, "new"), 403)
}
