// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/screens.go

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Two of Claude Code's own screens, worked from the chat: /tasks to stop a command that runs in the
// background, and /model to switch this session's model. Claude is told about both the way it would
// be from the terminal. Reading what's running needs no screen: it's in the transcript.

// shellTask is a command running in the background.
type shellTask struct {
	ID      string    `json:"id"`
	Command string    `json:"command"`
	About   string    `json:"about,omitempty"` // Claude's description of it
	Since   time.Time `json:"since"`
	Tail    string    `json:"tail"` // the end of what it printed
	tool    string    // the tool call that started it
	out     string    // the file it prints to
}

const shellTailMax = 8 << 10

var (
	taskOutRe  = regexp.MustCompile(`Output is being written to: (\S+\.output)`)
	taskEndRe  = regexp.MustCompile(`<task-id>([A-Za-z0-9_-]+)</task-id>(?s:.*?)<status>`)
	terminalRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-_]`)
)

// runningShells lists a transcript's background commands that haven't ended, the newest first.
func runningShells(path string) []shellTask {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var tasks []shellTask
	ended := map[string]bool{}
	for line := range bytes.Lines(data) {
		switch {
		case bytes.Contains(line, []byte(`"backgroundTaskId":"`)):
			var l struct {
				Sidechain bool      `json:"isSidechain"`
				Timestamp time.Time `json:"timestamp"`
				Result    struct {
					ID  string `json:"backgroundTaskId"`
					Out string `json:"backgroundOutputPath"`
				} `json:"toolUseResult"`
				Message struct {
					Content []struct {
						Tool    string          `json:"tool_use_id"`
						Content json.RawMessage `json:"content"`
					} `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(line, &l) != nil || l.Sidechain || l.Result.ID == "" || len(l.Message.Content) == 0 {
				continue
			}
			t := shellTask{ID: l.Result.ID, Since: l.Timestamp, tool: l.Message.Content[0].Tool, out: l.Result.Out}
			if m := taskOutRe.FindSubmatch(l.Message.Content[0].Content); t.out == "" && m != nil { // older Claude Code
				t.out = string(m[1])
			}
			tasks = append(tasks, t)
		case bytes.Contains(line, []byte("<task-id>")) && bytes.Contains(line, []byte("<status>")):
			// only Claude Code's own notices, not a reply or a file that quotes one
			var l struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(line, &l) == nil && (l.Type == "queue-operation" || l.Type == "attachment") {
				for _, m := range taskEndRe.FindAllSubmatch(line, -1) {
					ended[string(m[1])] = true
				}
			}
		}
	}
	tasks = slices.DeleteFunc(tasks, func(t shellTask) bool { return ended[t.ID] })
	slices.Reverse(tasks)
	for i := range tasks {
		tasks[i].Command, tasks[i].About = toolCommand(data, tasks[i].tool)
		tasks[i].Tail = shellTail(tasks[i])
	}
	return tasks
}

// toolCommand finds the command and description of a Bash call.
func toolCommand(data []byte, id string) (command, about string) {
	for line := range bytes.Lines(data) {
		if !bytes.Contains(line, []byte(`"`+id+`"`)) || !bytes.Contains(line, []byte(`"tool_use"`)) {
			continue
		}
		var l struct {
			Message struct {
				Content []struct {
					ID    string `json:"id"`
					Input struct {
						Command     string `json:"command"`
						Description string `json:"description"`
					} `json:"input"`
				} `json:"content"`
			} `json:"message"`
		}
		json.Unmarshal(line, &l)
		for _, b := range l.Message.Content {
			if b.ID == id {
				return b.Input.Command, b.Input.Description
			}
		}
	}
	return "", ""
}

// shellTail is the end of a command's output, as a terminal would show it: without colours, and with
// a progress line only as it was last.
func shellTail(t shellTask) string {
	info, err := os.Lstat(t.out)
	if err != nil || !info.Mode().IsRegular() || filepath.Base(t.out) != t.ID+".output" {
		return ""
	}
	f, err := os.Open(t.out)
	if err != nil {
		return ""
	}
	defer f.Close()
	if info.Size() > shellTailMax {
		f.Seek(-shellTailMax, io.SeekEnd)
	}
	data, _ := io.ReadAll(io.LimitReader(f, shellTailMax))
	text := terminalRe.ReplaceAllString(strings.ToValidUTF8(string(data), ""), "")
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if info.Size() > shellTailMax && len(lines) > 1 {
		lines = lines[1:] // cut in the middle
	}
	for i, l := range lines {
		l = strings.TrimRight(l, "\r")
		lines[i] = l[strings.LastIndexByte(l, '\r')+1:]
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n ")
}

var screenLocks sync.Map // session name -> *sync.Mutex, so two of these never share the terminal

func paneLines(name string) []string {
	out, _ := tmux("capture-pane", "-p", "-t", "="+name+":")
	return strings.Split(strings.TrimRight(out, "\n"), "\n")
}

// screenHas reports whether one of Claude Code's screens is open, by the key hints on its last line.
func screenHas(lines []string, hint string) bool {
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-3; i-- {
		if strings.Contains(lines[i], hint) {
			return true
		}
	}
	return false
}

// hintRe is dim text, which Claude Code's message box uses for its own hints.
var hintRe = regexp.MustCompile(`\x1b\[(?:0;)?2m`)

// hasDraft reports whether someone left text in Claude Code's message box.
func hasDraft(name string) bool {
	out, _ := tmux("capture-pane", "-e", "-p", "-t", "="+name+":")
	return boxDraft(out)
}

func boxDraft(screen string) bool {
	i := strings.LastIndex(screen, "❯")
	if i < 0 {
		return false
	}
	box, _, _ := strings.Cut(screen[i+len("❯"):], "\n")
	return !hintRe.MatchString(box) && strings.Trim(terminalRe.ReplaceAllString(box, ""), "  ") != ""
}

// withScreen opens a screen with a slash command, hands it over once hint shows, and closes it again.
// A draft in the message box is set aside meanwhile and put back after.
func (s *server) withScreen(name, command, hint string, use func() error) error {
	m, _ := screenLocks.LoadOrStore(name, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	if s.switchTyping(name) { // a switch got the terminal first: it restarted the chat or types into it (switch.go)
		return errSwitchUnderWay
	}
	if _, ok := panePrompt(name); ok {
		return errors.New("answer the prompt on screen first")
	}
	if hasDraft(name) {
		sendKeys(name, []string{"C-s"})
		if !waitCleared(2*time.Second, func() bool { return !hasDraft(name) }) {
			return errors.New("there's text in Claude's message box: open the terminal and clear it first")
		}
		defer sendKeys(name, []string{"C-s"}) // the same key gives it back
	}
	if err := sendText(name, command, false); err != nil {
		return err
	}
	if !waitCleared(5*time.Second, func() bool { return screenHas(paneLines(name), hint) }) {
		return errors.New("claude code didn't open its " + command + " screen: try it in the terminal")
	}
	defer func() { // Esc anywhere else would stop Claude, so only while a screen is up
		closed := func() bool {
			l := paneLines(name)
			return !screenHas(l, "esc to close") && !screenHas(l, "esc to cancel")
		}
		for range 3 {
			if closed() {
				return
			}
			sendKeys(name, []string{"Escape"})
			waitCleared(2*time.Second, closed) // a busy computer takes a while to draw it
		}
	}()
	return use()
}

var taskRowRe = regexp.MustCompile(`^\s*(❯\s+)?●\s+(.+?)\s{2,}running\s*$`)

// cutOf reports whether shown is command's first line as a screen has it, cut at the end if it's long.
func cutOf(shown, command string) bool {
	first := strings.Join(strings.Fields(strings.SplitN(strings.TrimSpace(command), "\n", 2)[0]), " ")
	shown = strings.Join(strings.Fields(shown), " ")
	if cut, ok := strings.CutSuffix(shown, "…"); ok {
		return cut != "" && strings.HasPrefix(strings.Join(strings.Fields(command), " "), strings.TrimSpace(cut))
	}
	return shown != "" && (shown == first || shown == strings.Join(strings.Fields(command), " "))
}

// taskRow finds a task in the list on screen: how many rows down it is from the marked one. Commands
// that look the same are told apart by their order, newest first in both.
func taskRow(lines []string, tasks []shellTask, id string) (down int, ok bool) {
	at := slices.IndexFunc(tasks, func(t shellTask) bool { return t.ID == id })
	if at < 0 {
		return 0, false
	}
	var rows []string
	marked := -1
	for _, l := range lines {
		if m := taskRowRe.FindStringSubmatch(l); m != nil {
			if m[1] != "" {
				marked = len(rows)
			}
			rows = append(rows, m[2])
		}
	}
	same := 0 // newer ones that look alike
	for _, t := range tasks[:at] {
		for _, r := range rows {
			if cutOf(r, t.Command) && cutOf(r, tasks[at].Command) {
				same++
				break
			}
		}
	}
	for i, r := range rows {
		if cutOf(r, tasks[at].Command) {
			if same == 0 {
				return i - marked, marked >= 0
			}
			same--
		}
	}
	return 0, false
}

// stopShell stops one background command with x on the /tasks screen.
func (s *server) stopShell(name, path, id string) error {
	running := func() (tasks []shellTask, on bool) {
		tasks = runningShells(path)
		return tasks, slices.ContainsFunc(tasks, func(t shellTask) bool { return t.ID == id })
	}
	if _, on := running(); !on {
		return nil // it just ended
	}
	const hint = "x to stop"
	return s.withScreen(name, "/tasks", hint, func() error {
		lost := errors.New("that command isn't on Claude Code's task list: open the terminal and type /tasks")
		lines := paneLines(name)
		tasks, on := running()
		if !on {
			return nil
		}
		if i := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(strings.TrimSpace(l), "Command:") }); i >= 0 { // only one runs: it's open already
			shown := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[i]), "Command:"))
			first, _, _ := strings.Cut(strings.TrimSpace(tasks[0].Command), "\n")
			if len(tasks) != 1 || shown == "" || !cutOf(shown, tasks[0].Command) && !strings.HasPrefix(strings.Join(strings.Fields(first), " "), strings.Join(strings.Fields(shown), " ")) { // a long one wraps
				return lost
			}
		} else {
			down, ok := taskRow(lines, tasks, id)
			if !ok {
				return lost
			}
			key := "Down"
			if down < 0 {
				key, down = "Up", -down
			}
			for range down {
				if err := sendKeys(name, []string{key}); err != nil {
					return err
				}
				time.Sleep(keyGap)
			}
			if down, ok := taskRow(paneLines(name), tasks, id); !ok || down != 0 { // the list moved: never stop another one
				return lost
			}
		}
		if err := sendKeys(name, []string{"x"}); err != nil {
			return err
		}
		if !waitCleared(5*time.Second, func() bool { _, on := running(); return !on }) {
			return errors.New("claude code didn't stop it: open the terminal and type /tasks")
		}
		return nil
	})
}

// handleShells lists a session's background commands.
func (s *server) handleShells(w http.ResponseWriter, r *http.Request) {
	l, ok := s.liveSessionNamed(r.URL.Query().Get("name"))
	if !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	shells := []shellTask{}
	if path, ok := sessionTranscript(l.Name); ok && (l.State != "idle" || l.Background != "") { // idle: Claude Code's footer says nothing runs
		shells = append(shells, runningShells(path)...)
	}
	writeJSON(w, map[string]any{"shells": shells, "background": l.Background})
}

func (s *server) handleShellStop(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		ID   string `json:"id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if s.switchTyping(req.Name) { // a pending switch may be waiting for this very command, so only then
		httpError(w, errSwitchUnderWay, http.StatusConflict)
		return
	}
	l, ok := s.liveSessionNamed(req.Name)
	path, started := sessionTranscript(req.Name)
	if !ok || !started {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	if err := s.stopShell(l.Name, path, req.ID); err != nil {
		code := http.StatusBadGateway
		if errors.Is(err, errSwitchUnderWay) { // a switch got the terminal after the check above
			code = http.StatusConflict
		}
		httpError(w, err, code)
		return
	}
	s.forgetLive()
	writeJSON(w, map[string]bool{"ok": true})
}

// modelChoice is a line of the /model screen.
type modelChoice struct {
	Label   string `json:"label"`
	About   string `json:"about"`
	Current bool   `json:"current,omitempty"`
	marked  bool   // the cursor is on it
}

var modelRowRe = regexp.MustCompile(`^\s*(❯\s+)?\d+\.\s+(\S.*?)(\s+✔)?\s{2,}(\S.*)$`)

// parseModels reads the choices of the /model screen; a narrow pane wraps what's said about one.
func parseModels(lines []string) []modelChoice {
	var list []modelChoice
	for _, l := range lines {
		if m := modelRowRe.FindStringSubmatch(l); m != nil {
			list = append(list, modelChoice{Label: m[2], About: m[4], Current: m[3] != "", marked: m[1] != ""})
		} else if t := strings.TrimSpace(l); len(list) > 0 && t != "" && strings.HasPrefix(l, strings.Repeat(" ", 12)) {
			list[len(list)-1].About += " " + t
		} else if len(list) > 0 {
			break
		}
	}
	return list
}

const modelHint = "s to use this session only"

var modelCache struct {
	sync.Mutex
	at   time.Time
	list []modelChoice
}

// handleModels returns what /model offers, without the entry that only stands for another one.
func (s *server) handleModels(w http.ResponseWriter, r *http.Request) {
	l, ok := s.liveSessionNamed(r.URL.Query().Get("name"))
	if !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	if s.switchBusy(l.Name) {
		httpError(w, errSwitchUnderWay, http.StatusConflict)
		return
	}
	modelCache.Lock()
	defer modelCache.Unlock()
	if len(modelCache.list) == 0 || time.Since(modelCache.at) > 10*time.Minute {
		var list []modelChoice
		err := s.withScreen(l.Name, "/model", modelHint, func() error {
			list = parseModels(paneLines(l.Name))
			return nil
		})
		if err != nil {
			httpError(w, err, http.StatusBadGateway)
			return
		}
		list = slices.DeleteFunc(list, func(m modelChoice) bool { return strings.HasPrefix(m.Label, "Default") })
		if len(list) == 0 {
			httpError(w, errors.New("claude code's model list can't be read: use /model in the terminal"), http.StatusBadGateway)
			return
		}
		for i := range list {
			list[i].Current = false // another session's
		}
		modelCache.at, modelCache.list = time.Now(), list
	}
	writeJSON(w, map[string]any{"models": modelCache.list})
}

// handleModel switches the session to a model, for this session only: Enter on that screen would make
// it the default for every new one.
func (s *server) handleModel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name  string `json:"name"`
		Label string `json:"label"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	l, ok := s.liveSessionNamed(req.Name)
	if !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	if l.State == "working" || l.State == "waiting" {
		httpError(w, errors.New("wait until Claude is done"), http.StatusConflict)
		return
	}
	if s.switchBusy(l.Name) { // the chip's switch: it restarts the chat with its own model
		httpError(w, errSwitchUnderWay, http.StatusConflict)
		return
	}
	err := s.withScreen(l.Name, "/model", modelHint, func() error {
		list := parseModels(paneLines(l.Name))
		from := slices.IndexFunc(list, func(m modelChoice) bool { return m.marked })
		to := slices.IndexFunc(list, func(m modelChoice) bool { return m.Label == req.Label })
		if from < 0 || to < 0 {
			return errors.New("that model isn't on Claude Code's list anymore")
		}
		for ; from != to; time.Sleep(keyGap) {
			key := "Down"
			if from++; from > to {
				key, from = "Up", from-2
			}
			if err := sendKeys(l.Name, []string{key}); err != nil {
				return err
			}
		}
		if list = parseModels(paneLines(l.Name)); to >= len(list) || !list[to].marked || list[to].Label != req.Label {
			return errors.New("the model list moved: try again")
		}
		if err := sendKeys(l.Name, []string{"s"}); err != nil {
			return err
		}
		asks := func() (Prompt, bool) { // "Switch model?", when the chat so far has to be read again
			p, ok := parsePrompt(paneLines(l.Name))
			return p, ok && len(p.Options) == 2 && strings.HasPrefix(p.Options[0].Label, "Yes, switch")
		}
		done := waitCleared(5*time.Second, func() bool {
			if p, ok := asks(); ok {
				sendKeys(l.Name, []string{"1"})
				return waitCleared(3*time.Second, func() bool { q, ok := asks(); return !ok || q.Question != p.Question })
			}
			return !screenHas(paneLines(l.Name), "esc to cancel")
		})
		if !done {
			return errors.New("claude code didn't switch: use /model in the terminal")
		}
		if s.sw != nil {
			s.sw.yield(l.Name) // a switch asked for while this ran would undo the pick
		}
		return nil
	})
	if err != nil {
		httpError(w, err, http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}
