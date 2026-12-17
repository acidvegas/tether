// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/passkey.go

package main

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Signing in with a passkey: a YubiKey or another security key, or a phone's or computer's own, like
// Face ID (WebAuthn). Once there is one, the PIN no longer signs anyone in. A one-time code does: from
// Settings on a device that's signed in, for adding another, or from `tether key --code` on the
// machine, for when the key is lost.
//
// The browser only uses a key on the address it was made for, and signs that address along with a
// random challenge from here, so a copy of the sign-in page elsewhere gets nothing it can use. What a
// key signs is checked with the public key it gave when it was added. A key is only added by someone
// already signed in, so what make of key it is isn't asked or checked (attestation).

// passkey is a key that can sign in, kept with the PIN.
type passkey struct {
	ID         []byte    `json:"id"`
	Name       string    `json:"name"`
	RP         string    `json:"rp"`     // the hostname it's for
	Origin     string    `json:"origin"` // and the whole address: other ports can be other apps
	Public     []byte    `json:"public"` // PKIX
	Count      uint32    `json:"count"`  // how often it has signed, for keys that count
	Transports []string  `json:"transports,omitempty"`
	Added      time.Time `json:"added"`
	Used       time.Time `json:"used,omitzero"`
}

const (
	challengeLife = 5 * time.Minute
	proofLife     = 10 * time.Minute // how long a key used in Settings counts for changes there
	codeLife      = 10 * time.Minute
	passkeysMax   = 50
)

// passkeys holds what signing in with keys needs to remember: the secret its challenges are signed
// with, and the ones already used.
var passkeys = struct {
	sync.Mutex
	secret []byte
	used   map[string]time.Time
}{secret: func() []byte { k := make([]byte, 32); rand.Read(k); return k }(), used: map[string]time.Time{}}

// seal signs kind and the time along with something random; unseal checks it and how old it is. So
// nothing is stored for someone who only asks for challenges.
func seal(kind string) []byte {
	b := make([]byte, 16, 56)
	rand.Read(b)
	b = binary.BigEndian.AppendUint64(b, uint64(time.Now().Unix()))
	m := hmac.New(sha256.New, passkeys.secret)
	m.Write(append([]byte(kind), b...))
	return m.Sum(b)
}

func unseal(kind string, b []byte, life time.Duration) bool {
	if len(b) != 56 {
		return false
	}
	m := hmac.New(sha256.New, passkeys.secret)
	m.Write(append([]byte(kind), b[:24]...))
	at := time.Unix(int64(binary.BigEndian.Uint64(b[16:24])), 0)
	return hmac.Equal(m.Sum(nil), b[24:]) && time.Since(at) < life && time.Until(at) < time.Minute
}

// signed is what a browser sends for a key: base64url of the key's data, the browser's and, for
// signing in, the signature.
type signed struct {
	ID     string `json:"id"`
	Auth   string `json:"auth"`
	Client string `json:"client"`
	Sig    string `json:"sig"`
}

// checkClient checks the browser's and the key's side of it: made for this purpose, with one of our
// challenges that's used for the first time, on this very address, and with a touch. It returns the
// key's data.
func (c signed) checkClient(purpose, rp, origin string) (auth, client []byte, err error) {
	auth, err1 := base64.RawURLEncoding.DecodeString(c.Auth)
	client, err2 := base64.RawURLEncoding.DecodeString(c.Client)
	var said struct {
		Type      string `json:"type"`
		Challenge string `json:"challenge"`
		Origin    string `json:"origin"`
		Cross     bool   `json:"crossOrigin"`
	}
	if errors.Join(err1, err2, json.Unmarshal(client, &said)) != nil || len(auth) < 37 {
		return nil, nil, errors.New("the key's answer can't be read")
	}
	challenge, _ := base64.RawURLEncoding.DecodeString(said.Challenge)
	if said.Type != purpose || said.Cross || !unseal("challenge", challenge, challengeLife) {
		return nil, nil, errors.New("that took too long: try again")
	}
	if origin == "" || said.Origin != origin {
		return nil, nil, errors.New("the key was used on another address")
	}
	if want := sha256.Sum256([]byte(rp)); !bytes.Equal(auth[:32], want[:]) || auth[32]&1 == 0 {
		return nil, nil, errors.New("the key wasn't touched, or is for another address")
	}
	passkeys.Lock()
	defer passkeys.Unlock()
	for k, at := range passkeys.used {
		if time.Since(at) > challengeLife {
			delete(passkeys.used, k)
		}
	}
	if _, again := passkeys.used[said.Challenge]; again {
		return nil, nil, errors.New("that was used before: try again")
	}
	passkeys.used[said.Challenge] = time.Now()
	return auth, client, nil
}

// verify checks a signature made with the key.
func (k passkey) verify(data, sig []byte) bool {
	pub, err := x509.ParsePKIXPublicKey(k.Public)
	if err != nil {
		return false
	}
	sum := sha256.Sum256(data)
	switch pub := pub.(type) {
	case *ecdsa.PublicKey:
		return ecdsa.VerifyASN1(pub, sum[:], sig)
	case *rsa.PublicKey:
		return rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig) == nil
	case ed25519.PublicKey:
		return ed25519.Verify(pub, data, sig)
	}
	return false
}

// rpOf is the hostname a page was opened with, which keys belong to.
func rpOf(r *http.Request) string {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(host)
}

// useKey checks an answer from one of p's keys and remembers it was used.
func (l *pinLock) useKey(p *pinFile, c signed) error {
	l.try.Lock()
	defer l.try.Unlock()
	if now := l.current(); now != nil { // one at a time, with the counts as they are now
		p = now
	}
	id, _ := base64.RawURLEncoding.DecodeString(c.ID)
	i := slices.IndexFunc(p.Keys, func(k passkey) bool { return bytes.Equal(k.ID, id) })
	if i < 0 {
		return errors.New("tether doesn't know that key")
	}
	k := p.Keys[i]
	auth, client, err := c.checkClient("webauthn.get", k.RP, k.Origin)
	if err != nil {
		return err
	}
	sig, _ := base64.RawURLEncoding.DecodeString(c.Sig)
	sum := sha256.Sum256(client)
	if !k.verify(append(slices.Clone(auth), sum[:]...), sig) {
		return errors.New("that key's signature is wrong")
	}
	count := binary.BigEndian.Uint32(auth[33:37])
	if k.Count > 0 && count <= k.Count { // it has signed more often than it says: a copy
		log.Printf("the key %q was refused: its counter went back from %d to %d", k.Name, k.Count, count)
		return errors.New("that key looks like a copy: remove it on the computer with tether key")
	}
	q := *p
	q.Keys = slices.Clone(p.Keys)
	q.Keys[i].Count, q.Keys[i].Used = count, time.Now()
	return q.save()
}

// save writes the PIN file.
func (p *pinFile) save() error {
	data, _ := json.Marshal(p)
	return writeAtomic(pinPath(), data)
}

func codePath() string { return filepath.Join(filepath.Dir(pinPath()), "signin-code") }

// newCode makes a one-time sign-in code, which replaces the last one. Only its hash is kept.
func newCode() (string, error) {
	const letters = "ABCDEFGHJKMNPQRSTUVWXYZ23456789" // none that look alike
	b := make([]byte, 12)
	for i := range b {
		for {
			var r [1]byte
			rand.Read(r[:])
			if int(r[0]) < 256/len(letters)*len(letters) {
				b[i] = letters[int(r[0])%len(letters)]
				break
			}
		}
	}
	sum := sha256.Sum256(b)
	data := fmt.Sprintf("%d %x", time.Now().Add(codeLife).Unix(), sum)
	if err := writeAtomic(codePath(), []byte(data)); err != nil {
		return "", err
	}
	return string(b[:4]) + "-" + string(b[4:8]) + "-" + string(b[8:]), nil
}

// useCode takes a one-time code, once.
func (l *pinLock) useCode(code string) error {
	l.try.Lock()
	defer l.try.Unlock()
	bad := errors.New("that code is wrong, used or too old: get a new one")
	data, err := os.ReadFile(codePath())
	var until int64
	var want string
	if n, _ := fmt.Sscanf(string(data), "%d %64s", &until, &want); err != nil || n != 2 || time.Now().Unix() > until {
		return bad
	}
	code = strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToUpper(code))
	if sum := fmt.Sprintf("%x", sha256.Sum256([]byte(code))); subtle.ConstantTimeCompare([]byte(sum), []byte(want)) != 1 {
		log.Print("wrong sign-in code")
		return bad
	}
	return os.Remove(codePath()) // or it isn't used up: then it doesn't count
}

// handleKeyChallenge gives a page what it needs to use or add a key: a challenge, and the keys there
// are for its address. Open to anyone, as signing in starts with it.
func (s *server) handleKeyChallenge(w http.ResponseWriter, r *http.Request) {
	type known struct {
		ID         string   `json:"id"`
		Transports []string `json:"transports,omitempty"`
	}
	ids := []known{}
	if p := s.pin.current(); p != nil {
		for _, k := range p.Keys {
			if k.RP == rpOf(r) {
				ids = append(ids, known{base64.RawURLEncoding.EncodeToString(k.ID), k.Transports})
			}
		}
	}
	writeJSON(w, map[string]any{"challenge": base64.RawURLEncoding.EncodeToString(seal("challenge")), "rp": rpOf(r), "keys": ids})
}

// handleKeyLogin signs a device in with a key or a one-time code. With proof set, for someone who is
// signed in, it answers with what settings changes take in place of the PIN instead.
func (s *server) handleKeyLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		signed
		Code  string `json:"code"`
		Proof bool   `json:"proof"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	p := s.pin.current()
	if p == nil || len(p.Keys) == 0 {
		httpError(w, errors.New("no key is set up"), http.StatusForbidden)
		return
	}
	var err error
	if req.Code != "" && !req.Proof {
		err = s.pin.useCode(req.Code)
	} else {
		err = s.pin.useKey(p, req.signed)
	}
	if err != nil {
		httpError(w, err, http.StatusForbidden)
		return
	}
	if req.Proof {
		writeJSON(w, map[string]string{"proof": base64.RawURLEncoding.EncodeToString(seal("proof"))})
		return
	}
	setAuthCookie(w, r, p.Key)
	writeJSON(w, map[string]bool{"ok": true})
}

// handleKeys lists the keys.
func (s *server) handleKeys(w http.ResponseWriter, r *http.Request) {
	type entry struct {
		ID    string    `json:"id"`
		Name  string    `json:"name"`
		RP    string    `json:"rp"`
		Added time.Time `json:"added"`
		Used  time.Time `json:"used,omitzero"`
	}
	list := []entry{}
	p := s.pin.current()
	if p != nil {
		for _, k := range p.Keys {
			list = append(list, entry{base64.RawURLEncoding.EncodeToString(k.ID), k.Name, k.RP, k.Added, k.Used})
		}
	}
	writeJSON(w, map[string]any{"keys": list, "pin": p != nil && len(p.Hash) > 0, "rp": rpOf(r)})
}

// handleKeyAdd adds a key, for someone signed in who also gives the PIN or a key there already is.
func (s *server) handleKeyAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		signed
		Name       string   `json:"name"`
		Public     string   `json:"public"`
		Transports []string `json:"transports"`
		PIN        string   `json:"pin"`
	}
	if !readJSON(w, r, &req) || !s.pinOK(w, req.PIN) {
		return
	}
	rp, origin := rpOf(r), r.Header.Get("Origin") // guard made sure it's this address
	auth, _, err := req.checkClient("webauthn.create", rp, origin)
	if err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	id, _ := base64.RawURLEncoding.DecodeString(req.ID)
	public, _ := base64.RawURLEncoding.DecodeString(req.Public)
	k := passkey{ID: id, Name: clip(strings.TrimSpace(req.Name), 60), RP: rp, Origin: origin, Public: public, Count: binary.BigEndian.Uint32(auth[33:37]), Added: time.Now()}
	// the new key's ID is in its own data too: 16 bytes of model, 2 of length, then the ID
	if auth[32]&0x40 == 0 || len(auth) < 55+len(id) || len(id) == 0 || int(binary.BigEndian.Uint16(auth[53:55])) != len(id) || !bytes.Equal(auth[55:55+len(id)], id) {
		httpError(w, errors.New("the key's answer can't be read"), http.StatusBadRequest)
		return
	}
	pub, err := x509.ParsePKIXPublicKey(public)
	switch pub.(type) {
	case *ecdsa.PublicKey, *rsa.PublicKey, ed25519.PublicKey:
	default:
		err = errors.New("unknown kind")
	}
	if err != nil {
		httpError(w, errors.New("tether can't use that kind of key"), http.StatusBadRequest)
		return
	}
	for _, t := range req.Transports {
		if slices.Contains([]string{"ble", "hybrid", "internal", "nfc", "usb"}, t) {
			k.Transports = append(k.Transports, t)
		}
	}
	if k.Name == "" {
		k.Name = "Key"
	}
	s.pin.try.Lock()
	defer s.pin.try.Unlock()
	q := pinFile{Key: make([]byte, 32)}
	rand.Read(q.Key)
	if p := s.pin.current(); p == brokenPIN {
		httpError(w, errors.New("the PIN file can't be read"), http.StatusInternalServerError)
		return
	} else if p != nil {
		q = *p
	}
	if len(q.Keys) >= passkeysMax || slices.ContainsFunc(q.Keys, func(o passkey) bool { return bytes.Equal(o.ID, k.ID) }) {
		httpError(w, errors.New("that key was added before"), http.StatusConflict)
		return
	}
	q.Keys = append(slices.Clone(q.Keys), k)
	if err := q.save(); err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	log.Printf("sign-in key %q added", k.Name)
	setAuthCookie(w, r, q.Key) // without a PIN before, this is the first thing that locks tether
	writeJSON(w, map[string]bool{"ok": true})
}

// removeKey takes a key out. Without keys and a PIN, the lock is gone.
func (l *pinLock) removeKey(id []byte) error {
	l.try.Lock()
	defer l.try.Unlock()
	p := l.current()
	if p == nil || p == brokenPIN {
		return errors.New("no key is set up")
	}
	q := *p
	q.Keys = slices.DeleteFunc(slices.Clone(p.Keys), func(k passkey) bool { return bytes.Equal(k.ID, id) })
	if len(q.Keys) == len(p.Keys) {
		return errors.New("tether doesn't know that key")
	}
	if len(q.Keys) == 0 && len(q.Hash) == 0 {
		return os.Remove(pinPath())
	}
	return q.save()
}

func (s *server) handleKeyRemove(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID  string `json:"id"`
		PIN string `json:"pin"`
	}
	if !readJSON(w, r, &req) || !s.pinOK(w, req.PIN) {
		return
	}
	id, _ := base64.RawURLEncoding.DecodeString(req.ID)
	if err := s.pin.removeKey(id); err != nil {
		httpError(w, err, http.StatusConflict)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// handleKeyCode makes a one-time code for signing in another device.
func (s *server) handleKeyCode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PIN string `json:"pin"`
	}
	if !readJSON(w, r, &req) || !s.pinOK(w, req.PIN) {
		return
	}
	code, err := newCode()
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"code": code, "minutes": int(codeLife.Minutes())})
}

// cmdKey lists the sign-in keys, removes one, or makes a one-time code to sign in without one.
func cmdKey(args []string) error {
	l := new(pinLock)
	p := l.current()
	if p == brokenPIN {
		return fmt.Errorf("%s can't be read: run tether pin to set the PIN again", pinPath())
	}
	if p == nil || len(p.Keys) == 0 {
		return errors.New("no sign-in key is set up: add one in the web UI, under Settings, Security")
	}
	switch {
	case len(args) == 0:
		for i, k := range p.Keys {
			fmt.Printf("%d  %s  (%s, added %s)\n", i+1, k.Name, k.RP, k.Added.Format("Jan 2 2006"))
		}
		fmt.Println("\nLost a key? tether key --code signs a device in without one, and tether key --remove <number> takes one out.")
		return nil
	case len(args) == 1 && args[0] == "--code":
		code, err := newCode()
		if err != nil {
			return err
		}
		fmt.Printf("%s\n\nEnter it on the sign-in page under \"Use a one-time code\". It works once, in the next %d minutes.\n", code, int(codeLife.Minutes()))
		return nil
	case len(args) == 2 && args[0] == "--remove":
		var n int
		if _, err := fmt.Sscan(args[1], &n); err != nil || n < 1 || n > len(p.Keys) {
			return fmt.Errorf("there's no key number %s: tether key lists them", args[1])
		}
		if err := l.removeKey(p.Keys[n-1].ID); err != nil {
			return err
		}
		fmt.Printf("Removed %s\n", p.Keys[n-1].Name)
		if len(p.Keys) == 1 && len(p.Hash) > 0 {
			fmt.Println("That was the last one: the PIN signs in again")
		} else if len(p.Keys) == 1 {
			fmt.Println("That was the last one and no PIN is set: the web UI no longer asks to sign in")
		}
		return nil
	}
	return errors.New("usage: tether key [--code | --remove <number>]")
}
