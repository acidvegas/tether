// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/private.go

package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// A private session shows nothing of itself on the glasses or in a phone alert, which the glasses' app
// can read too: only that Claude needs you or has finished. You read and answer it in tether.

// privateDir holds one empty file per private session, which goes away with it.
func privateDir() string { return filepath.Join(stateDir(), "private") }

// privateChatsDir holds one empty file per private chat, by Claude Code's ID for it, so that it's still
// private when it's resumed.
func privateChatsDir() string { return filepath.Join(stateDir(), "private-chats") }

// isPrivate says whether a session is private, and yes when it can't tell.
func isPrivate(name string) bool { return marked(filepath.Join(privateDir(), name)) }

func marked(path string) bool {
	_, err := os.Stat(path)
	return !errors.Is(err, os.ErrNotExist)
}

func setMark(path string, on bool) error {
	if on {
		return writeAtomic(path, nil)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// setPrivate makes a session and its chat private, or not.
func setPrivate(name, chat string, on bool) error {
	if uuidRe.MatchString(chat) {
		if err := setMark(filepath.Join(privateChatsDir(), chat), on); err != nil {
			return err
		}
	}
	return setMark(filepath.Join(privateDir(), name), on)
}

// keepPrivate makes a private chat's session private when it's resumed, and a private session's chat
// when it gets another one, like after /clear.
func keepPrivate(name, chat string) {
	if uuidRe.MatchString(chat) && marked(filepath.Join(privateChatsDir(), chat)) != isPrivate(name) {
		setPrivate(name, chat, true)
	}
}

// privateAlert is a private session's phone alert: that there is something, not what or where.
func privateAlert(name, title, body string) (string, string) {
	if rest, ok := strings.CutPrefix(title, name+" "); ok {
		return "A private session " + rest, "Open Tether to read it."
	}
	return title, body // it says nothing about the session, like "tether is back online"
}

func (s *server) handlePrivate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		On   bool   `json:"on"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	l, ok := s.liveSessionNamed(req.Name)
	if !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	if err := setPrivate(l.Name, l.SessionID, req.On); err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	s.forgetLive()
	writeJSON(w, map[string]bool{"ok": true})
}
