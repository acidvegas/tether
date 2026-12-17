// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/passkey_test.go

package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testOrigin = "https://tether.example.com:8443"

// fakeKey signs like a security key and the browser in front of it do.
type fakeKey struct {
	id    []byte
	priv  *ecdsa.PrivateKey
	count uint32
}

func newFakeKey(id string) *fakeKey {
	priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	return &fakeKey{id: []byte(id), priv: priv}
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (k *fakeKey) answer(purpose, challenge, origin, rp string) map[string]any {
	client, _ := json.Marshal(map[string]any{"type": purpose, "challenge": challenge, "origin": origin})
	sum := sha256.Sum256([]byte(rp))
	k.count++
	flags := byte(1)
	if purpose == "webauthn.create" {
		flags |= 0x40
	}
	auth := binary.BigEndian.AppendUint32(append(sum[:], flags), k.count)
	out := map[string]any{"id": b64(k.id), "client": b64(client)}
	if purpose == "webauthn.create" {
		auth = append(auth, make([]byte, 16)...)
		auth = append(binary.BigEndian.AppendUint16(auth, uint16(len(k.id))), k.id...)
		public, _ := x509.MarshalPKIXPublicKey(&k.priv.PublicKey)
		out["public"], out["name"], out["transports"] = b64(public), "Test key", []string{"usb", "nonsense"}
	} else {
		sum := sha256.Sum256(client)
		digest := sha256.Sum256(append(bytes.Clone(auth), sum[:]...))
		sig, _ := ecdsa.SignASN1(rand.Reader, k.priv, digest[:])
		out["sig"] = b64(sig)
	}
	out["auth"] = b64(auth)
	return out
}

func TestPasskeys(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := &server{unix: true}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("GET /api/keys", s.handleKeys)
	mux.HandleFunc("POST /api/key/challenge", s.handleKeyChallenge)
	mux.HandleFunc("POST /api/key/login", s.handleKeyLogin)
	mux.HandleFunc("POST /api/key/add", s.handleKeyAdd)
	mux.HandleFunc("POST /api/key/remove", s.handleKeyRemove)
	mux.HandleFunc("POST /api/key/code", s.handleKeyCode)
	h := s.guard(s.auth(mux))
	cookie := ""
	do := func(method, path string, body any) (int, map[string]any, string) {
		data, _ := json.Marshal(body)
		r := httptest.NewRequest(method, path, bytes.NewReader(data))
		r.Host = "tether.example.com:8443"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", testOrigin)
		if cookie != "" {
			r.Header.Set("Cookie", cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		got, _, _ := strings.Cut(w.Header().Get("Set-Cookie"), ";")
		return w.Code, out, got
	}
	challenge := func() string {
		_, out, _ := do("POST", "/api/key/challenge", map[string]any{})
		return out["challenge"].(string)
	}
	with := func(m map[string]any, k string, v any) map[string]any { m[k] = v; return m }
	must := func(what string, code, want int, out map[string]any) {
		t.Helper()
		if code != want {
			t.Fatalf("%s: %d %v, want %d", what, code, out, want)
		}
	}

	savePIN("1234")
	key := newFakeKey("first-key")
	code, out, _ := do("POST", "/api/key/add", with(key.answer("webauthn.create", challenge(), testOrigin, "tether.example.com"), "pin", "1234"))
	must("adding a key without being signed in", code, http.StatusUnauthorized, out)
	_, _, cookie = do("POST", "/api/login", map[string]any{"pin": "1234"})
	code, out, _ = do("POST", "/api/key/add", with(key.answer("webauthn.create", challenge(), testOrigin, "tether.example.com"), "pin", "0000"))
	must("adding a key with a wrong PIN", code, http.StatusForbidden, out)
	code, out, _ = do("POST", "/api/key/add", with(key.answer("webauthn.create", challenge(), "https://evil.example.com", "tether.example.com"), "pin", "1234"))
	must("adding a key from another address", code, http.StatusBadRequest, out)
	code, out, _ = do("POST", "/api/key/add", with(key.answer("webauthn.create", challenge(), testOrigin, "tether.example.com"), "pin", "1234"))
	must("adding a key", code, http.StatusOK, out)
	if p := s.pin.current(); len(p.Keys) != 1 || len(p.Keys[0].Transports) != 1 || len(p.Hash) == 0 {
		t.Fatalf("stored %+v", p)
	}
	signedIn := cookie
	cookie = ""

	code, out, _ = do("POST", "/api/login", map[string]any{"pin": "1234"})
	must("the PIN with a key set up", code, http.StatusUnauthorized, out)
	login := func(m map[string]any) (int, map[string]any, string) { return do("POST", "/api/key/login", m) }
	for what, m := range map[string]map[string]any{
		"another address":         key.answer("webauthn.get", challenge(), "https://evil.example.com", "evil.example.com"),
		"another port":            key.answer("webauthn.get", challenge(), "https://tether.example.com", "tether.example.com"),
		"a made up challenge":     key.answer("webauthn.get", b64(make([]byte, 56)), testOrigin, "tether.example.com"),
		"an unknown key":          newFakeKey("other").answer("webauthn.get", challenge(), testOrigin, "tether.example.com"),
		"another key, same ID":    newFakeKey("first-key").answer("webauthn.get", challenge(), testOrigin, "tether.example.com"),
		"an answer to making one": key.answer("webauthn.create", challenge(), testOrigin, "tether.example.com"),
		"nothing":                 {},
	} {
		if code, out, got := login(m); code != http.StatusForbidden || got != "" {
			t.Errorf("%s signed in: %d %v", what, code, out)
		}
	}
	good := key.answer("webauthn.get", challenge(), testOrigin, "tether.example.com")
	code, out, got := login(good)
	must("signing in", code, http.StatusOK, out)
	if code, _, _ := login(good); code != http.StatusForbidden {
		t.Fatal("the same answer signed in twice")
	}
	cookie = got
	code, out, _ = do("GET", "/api/keys", nil)
	must("the cookie from a key", code, http.StatusOK, out)
	cookie = signedIn
	if code, _, _ := do("GET", "/api/keys", nil); code != http.StatusOK {
		t.Fatal("adding a key signed the device out that did it")
	}
	key.count = 1
	if code, _, _ := login(key.answer("webauthn.get", challenge(), testOrigin, "tether.example.com")); code != http.StatusForbidden {
		t.Fatal("a copied key signed in")
	}
	key.count = 100

	// changes need a key used just now, not the PIN
	code, out, _ = do("POST", "/api/key/code", map[string]any{"pin": "1234"})
	must("a code with the PIN", code, http.StatusForbidden, out)
	_, out, _ = login(with(key.answer("webauthn.get", challenge(), testOrigin, "tether.example.com"), "proof", true))
	proof := out["proof"]
	_, out, _ = login(with(map[string]any{"code": "x"}, "proof", true))
	if out["proof"] != nil {
		t.Fatal("a proof without a key")
	}
	code, out, _ = do("POST", "/api/key/code", map[string]any{"pin": proof})
	must("a code", code, http.StatusOK, out)
	once := out["code"].(string)
	cookie = ""
	if code, _, _ := login(map[string]any{"code": "AAAA-BBBB-CCCC"}); code != http.StatusForbidden {
		t.Fatal("a wrong code signed in")
	}
	code, out, got = login(map[string]any{"code": strings.ToLower(strings.ReplaceAll(once, "-", " "))})
	must("signing in with a code", code, http.StatusOK, out)
	if code, _, _ := login(map[string]any{"code": once}); code != http.StatusForbidden {
		t.Fatal("a code worked twice")
	}

	// taking the PIN out leaves the key, and taking both out removes the lock
	savePIN("")
	if p := s.pin.current(); p == nil || p == brokenPIN || len(p.Keys) != 1 {
		t.Fatal("clearing the PIN took the key along")
	}
	cookie = got
	code, out, _ = do("POST", "/api/key/remove", map[string]any{"id": b64(key.id), "pin": proof})
	must("removing the key", code, http.StatusOK, out)
	if _, err := os.Stat(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "tether", "pin")); !os.IsNotExist(err) || s.pin.current() != nil {
		t.Fatal("still locked with no PIN and no key")
	}
}
