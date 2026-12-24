// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/rewind.go

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Going back to an earlier message, with Claude Code's own /rewind screen. Claude Code writes nothing
// about it until the next message, which then carries on from before the ones that were undone: that is
// how the chat tells, also for a rewind done in the terminal.

// chainLine is what links a transcript's lines: each has the one it follows.
type chainLine struct {
	UUID      string `json:"uuid"`
	Parent    string `json:"parentUuid"`
	Logical   string `json:"logicalParentUuid"` // a compaction starts over, but follows this one
	Sidechain bool   `json:"isSidechain"`
}

// sentPrompt is a message of yours that Claude Code can go back to.
type sentPrompt struct{ id, text string }

// linePromptID is the message a transcript line is, or a zero one.
func linePromptID(line []byte) sentPrompt {
	if !bytes.Contains(line, []byte(`"type":"user"`)) {
		return sentPrompt{}
	}
	for _, e := range lineEvents(line, 0) {
		if e.K == "user" && e.ID != "" {
			return sentPrompt{e.ID, strings.TrimSpace(pasteTagRe.ReplaceAllString(e.Text, "\n"))}
		}
	}
	return sentPrompt{}
}

// undoneBy returns the first message that the one at offset at left behind by following parent, or "".
func undoneBy(f io.ReaderAt, at int64, parent string) string {
	if parent == "" {
		return ""
	}
	mark := []byte(`"uuid":"` + parent + `"`)
	for window := int64(256 << 10); ; window *= 4 {
		start := max(0, at-window)
		buf := make([]byte, at-start)
		if n, err := f.ReadAt(buf, start); err != nil && n < len(buf) {
			return ""
		}
		if i := bytes.LastIndex(buf, mark); i >= 0 {
			_, rest, _ := bytes.Cut(buf[i:], []byte("\n"))
			for line := range bytes.Lines(rest) {
				if p := linePromptID(line); p.id != "" {
					return p.id
				}
			}
			return ""
		}
		if start == 0 {
			return ""
		}
	}
}

// activePrompts lists the messages still in Claude's conversation, oldest first. undone is the first one
// of a rewind the transcript doesn't show yet, or "".
func activePrompts(path, undone string) []sentPrompt {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	parents, prompts := map[string]string{}, map[string]sentPrompt{}
	last := ""
	for line := range bytes.Lines(data) {
		var l chainLine
		if json.Unmarshal(line, &l) != nil || l.UUID == "" || l.Sidechain {
			continue
		}
		parents[l.UUID] = l.Parent
		if l.Parent == "" {
			parents[l.UUID] = l.Logical
		}
		if p := linePromptID(line); p.id != "" {
			prompts[l.UUID] = p
		}
		last = l.UUID
	}
	if undone != "" {
		last = parents[undone]
	}
	var list []sentPrompt
	for n := 0; last != "" && n <= len(parents); n++ {
		if p, ok := prompts[last]; ok {
			list = append(list, p)
		}
		last = parents[last]
	}
	slices.Reverse(list)
	return list
}

// rewound is a rewind Claude Code hasn't written down yet.
type rewound struct {
	id         string // the first message undone
	transcript string
	size       int64 // of the transcript then: a message after it ends this
	at         time.Time
}

// rewoundTo returns the first message a rewind undid, until the transcript shows it itself.
func (s *server) rewoundTo(name, path string) string {
	v, ok := s.rewinds.Load(name)
	if !ok {
		return ""
	}
	r := v.(rewound)
	st := readStates()[name]
	over := r.transcript != path || st.Event == "SessionStart" && st.when().After(r.at) // restarted: it resumes from the end again
	if !over {
		events, _, err := readChat(path, r.size)
		over = err != nil || slices.ContainsFunc(events, func(e ChatEvent) bool { return e.K == "user" })
	}
	if over {
		s.rewinds.CompareAndDelete(name, v)
		return ""
	}
	return r.id
}

const (
	rewindList = "Restore the code and/or conversation to the point before…"
	rewindAsk  = "Restore to the point before you sent this message:"
)

var (
	rewindRowRe    = regexp.MustCompile(`^\s*❯\s+(\S.*?)\s*$`)
	rewindOptionRe = regexp.MustCompile(`^\s*[❯↑↓]?\s*(\d)\.\s+(\S.*?)\s*$`)
	rewindModes    = map[string]string{"both": "Restore code and conversation", "chat": "Restore conversation", "code": "Restore code"}
)

// screenAfter returns the lines under the last title, which wraps on a narrow screen, or nil.
func screenAfter(lines []string, title string) []string {
	for i := len(lines) - 1; i >= 0; i-- {
		said := ""
		for j := i; j < len(lines) && len(said) < len(title); j++ {
			said = strings.TrimSpace(said + " " + strings.TrimSpace(lines[j]))
			if said == title {
				return lines[j+1:]
			}
		}
	}
	return nil
}

// rewindRow is the message the cursor is on, or "".
func rewindRow(lines []string) string {
	for _, l := range screenAfter(lines, rewindList) {
		if m := rewindRowRe.FindStringSubmatch(l); m != nil {
			return m[1]
		}
	}
	return ""
}

// rewindOffer is what Claude Code says before it goes back to a message.
type rewindOffer struct {
	Text  string   `json:"text"`           // the message
	Files string   `json:"files"`          // what happens to the files, in Claude Code's words
	Warn  string   `json:"warn,omitempty"` // what it can't undo
	Modes []string `json:"modes"`          // both, chat, code
	quote string   // the message as the screen has it
	keys  map[string]string
}

func parseRewind(lines []string) (o rewindOffer, ok bool) {
	lines = screenAfter(lines, rewindAsk)
	if lines == nil {
		return o, false
	}
	o.Modes, o.keys = []string{}, map[string]string{}
	var quote []string
	var into *string
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "enter to confirm") {
			break
		}
		m := rewindOptionRe.FindStringSubmatch(l)
		switch {
		case t == "":
			into = nil
		case strings.HasPrefix(t, "│"):
			quote = append(quote, strings.TrimSpace(strings.TrimPrefix(t, "│")))
		case m != nil:
			into = nil
			for _, mode := range []string{"both", "chat", "code"} {
				if rewindModes[mode] == m[2] {
					o.Modes, o.keys[mode] = append(o.Modes, mode), m[1]
				}
			}
		case strings.HasPrefix(t, "The code "):
			o.Files, into = t, &o.Files
		case strings.HasPrefix(t, "⚠"):
			o.Warn = strings.TrimSpace(strings.TrimPrefix(t, "⚠"))
			into = &o.Warn
		case into != nil:
			*into += " " + t
		}
	}
	if len(quote) > 0 {
		o.quote = strings.Join(quote[:len(quote)-1], " ") // the last one says how long ago
	}
	return o, len(o.Modes) > 0 && o.quote != ""
}

// sameMessage reports whether the screen's quote, which can be cut, is the start of text.
func sameMessage(quote, text string) bool {
	quote, text = strings.Join(strings.Fields(quote), ""), strings.Join(strings.Fields(text), "") // it wraps anywhere
	quote, _, _ = strings.Cut(quote, "…")
	return quote != "" && strings.HasPrefix(text, quote)
}

// rewind finds a message on the /rewind screen and says what going back to it does. With a mode it goes
// back: the message is then out of Claude's message box again, for the page to put in its own.
func (s *server) rewind(name, path, id, mode string) (offer rewindOffer, err error) {
	prompts := activePrompts(path, s.rewoundTo(name, path))
	at := slices.IndexFunc(prompts, func(p sentPrompt) bool { return p.id == id })
	if at < 0 {
		return offer, errors.New("that message isn't part of the conversation anymore")
	}
	text := prompts[at].text
	err = s.withScreen(name, "/rewind", "enter to continue", func() error {
		lost := errors.New("claude code doesn't list that message: try /rewind in the terminal")
		screen := func() string { return strings.Join(screenAfter(paneLines(name), rewindList), "\n") }
		seen, now := 0, screen()
		for deadline := time.Now().Add(40 * time.Second); ; {
			if time.Now().After(deadline) {
				return lost
			}
			if err := sendKeys(name, []string{"Up"}); err != nil {
				return err
			}
			next := now
			for end := time.Now().Add(1500 * time.Millisecond); next == now && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				next = screen()
			}
			if next == now {
				return lost // the top
			}
			now = next
			row := rewindRow(paneLines(name))
			if !cutOf(row, text) {
				continue
			}
			seen++
			later := 0 // newer ones that look the same
			for _, p := range prompts[at+1:] {
				if cutOf(row, p.text) {
					later++
				}
			}
			if seen > later {
				break
			}
		}
		if err := sendKeys(name, []string{"Enter"}); err != nil {
			return err
		}
		ok := false
		waitCleared(5*time.Second, func() bool { offer, ok = parseRewind(paneLines(name)); return ok })
		if !ok || !sameMessage(offer.quote, text) {
			return lost
		}
		offer.Text = text
		if mode == "" {
			return nil
		}
		key := offer.keys[mode]
		if key == "" {
			return errors.New("claude code doesn't offer that for this message anymore")
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if err := sendKeys(name, []string{key}); err != nil {
			return err
		}
		if !waitCleared(30*time.Second, func() bool {
			lines := paneLines(name)
			return !screenHas(lines, "esc to go back") && !screenHas(lines, "enter to continue")
		}) {
			return errors.New("claude code didn't go back: look at the terminal")
		}
		if mode == "code" {
			return nil
		}
		s.rewinds.Store(name, rewound{id: id, transcript: path, size: info.Size(), at: time.Now()})
		waitCleared(2*time.Second, func() bool { return hasDraft(name) }) // Claude Code puts the message back in its box
		for range 100 {
			if !hasDraft(name) {
				break
			}
			if err := sendKeys(name, []string{"C-u"}); err != nil { // a line at a time
				return err
			}
			time.Sleep(50 * time.Millisecond)
		}
		return nil
	})
	return offer, err
}

func (s *server) handleRewind(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		ID   string `json:"id"`
		Mode string `json:"mode"` // both, chat or code; empty only asks what it would do
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Mode != "" && rewindModes[req.Mode] == "" {
		httpError(w, errors.New("bad request"), http.StatusBadRequest)
		return
	}
	l, ok := s.liveSessionNamed(req.Name)
	path, started := sessionTranscript(req.Name)
	if !ok || !started {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	if l.State == "working" || l.State == "waiting" {
		httpError(w, errors.New("wait until Claude is done, or stop it first"), http.StatusConflict)
		return
	}
	if s.switchBusy(l.Name) {
		httpError(w, errSwitchUnderWay, http.StatusConflict)
		return
	}
	offer, err := s.rewind(l.Name, path, req.ID, req.Mode)
	if err != nil {
		httpError(w, err, http.StatusBadGateway)
		return
	}
	s.forgetLive()
	writeJSON(w, offer)
}
