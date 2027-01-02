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

// Claude Code's own screens, worked from the chat: /tasks to stop a command that runs in the background,
// /model to switch this session's model, /btw for a side question, and /rewind (rewind.go). Claude is
// told about them the way it would be from the terminal. Reading what's running needs no screen: it's in
// the transcript.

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
	return strings.Contains(strings.Join(strings.Fields(strings.Join(lines[max(0, len(lines)-3):], " ")), " "), hint) // it can wrap
}

// hintRe is dim text, which Claude Code's message box uses for its own hints.
var hintRe = regexp.MustCompile(`\x1b\[(?:0;)?2m`)

// hasDraft reports whether someone left text in Claude Code's message box.
func hasDraft(name string) bool {
	out, _ := tmux("capture-pane", "-e", "-p", "-t", "="+name+":")
	if isQwen(name) {
		return qwenDraft(out)
	}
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
	defer lockScreen(name)()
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
	typed := command
	if slash, text, ok := strings.Cut(command, " "); ok { // on its own, or Claude Code folds a long paste and doesn't see the command
		if err := leaveScroll(name); err != nil {
			return err
		}
		if err := pasteText(name, slash+" ", "-p"); err != nil {
			return err
		}
		typed = text
	}
	if err := sendText(name, typed, false); err != nil {
		return err
	}
	if !waitCleared(5*time.Second, func() bool { return screenHas(paneLines(name), hint) }) {
		return errors.New("claude code didn't open its " + strings.Fields(command)[0] + " screen: try it in the terminal")
	}
	defer func() { // Esc anywhere else would stop Claude, so only while a screen is up
		closed := func() bool {
			l := paneLines(name)
			return !screenHas(l, "esc to close") && !screenHas(l, "esc to cancel") && !screenHas(l, "esc to go back")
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
	l, ok := s.hookSessionNamed(r.URL.Query().Get("name"))
	if !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	shells, agents := []shellTask{}, []agentInfo{}
	if path, ok := sessionTranscript(l.Name); ok && (l.State != "idle" || l.Background != "") { // idle: Claude Code's footer says nothing runs
		shells = append(shells, runningShells(path)...)
		agents = append(agents, runningAgents(path, l.Created)...)
	}
	writeJSON(w, map[string]any{"shells": shells, "agents": agents, "background": l.Background})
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
	l, ok := s.hookSessionNamed(req.Name)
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
	name := r.URL.Query().Get("name")
	if isCodex(name) {
		s.handleCodexAction(w, r, name, codexAction{Kind: "models", Model: r.URL.Query().Get("model")})
		return
	}
	l, ok := s.hookSessionNamed(name)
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
		Name                    string `json:"name"`
		Label                   string `json:"label"`
		ThreadID, Model, Effort string
	}
	if !readJSON(w, r, &req) {
		return
	}
	if isCodex(req.Name) {
		s.handleCodexAction(w, r, req.Name, codexAction{Kind: "model", ThreadID: req.ThreadID, Model: req.Model, Effort: req.Effort})
		return
	}
	l, ok := s.hookSessionNamed(req.Name)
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

const sideWait = 60 * time.Second // for the answer to a side question

// sideQuestion asks Claude something with /btw, which stays out of the conversation and doesn't
// interrupt it. The answer is only on that screen; its "c to copy" gives it whole, as a tmux buffer.
func (s *server) sideQuestion(name, text string) (answer string, err error) {
	err = s.withScreen(name, "/btw "+strings.Join(strings.Fields(text), " "), "esc to close", func() error {
		if !waitCleared(sideWait, func() bool { return screenHas(paneLines(name), "c to copy") }) {
			return errors.New("no answer yet: try again, or type /btw in the terminal")
		}
		buffers := func() string { out, _ := tmux("list-buffers", "-F", "#{buffer_name}"); return out }
		before := strings.Fields(buffers())
		if err := sendKeys(name, []string{"c"}); err != nil {
			return err
		}
		waitCleared(3*time.Second, func() bool {
			for _, b := range strings.Fields(buffers()) {
				if !slices.Contains(before, b) && !strings.HasPrefix(b, "tether-") { // not a message on its way into a session
					answer, _ = tmux("show-buffer", "-b", b)
					tmux("delete-buffer", "-b", b)
					return true
				}
			}
			return false
		})
		if strings.TrimSpace(answer) == "" {
			return errors.New("the answer can't be read: type /btw in the terminal to see it")
		}
		return nil
	})
	return answer, err
}

func (s *server) handleSide(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		Text string `json:"text"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		httpError(w, errors.New("type a question"), http.StatusBadRequest)
		return
	}
	if isCodex(req.Name) {
		if _, ok := s.liveSessionNamed(req.Name); !ok {
			httpError(w, errors.New("unknown session"), http.StatusNotFound)
			return
		}
		var reply struct{ Answer, Error string }
		err := codexControl(r.Context(), req.Name, codexAction{Kind: "side", Text: req.Text}, &reply)
		if err == nil && reply.Error != "" {
			err = errors.New(reply.Error)
		}
		if err != nil {
			httpError(w, err, http.StatusBadGateway)
			return
		}
		writeJSON(w, map[string]string{"answer": reply.Answer})
		return
	}
	if _, ok := s.hookSessionNamed(req.Name); !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	if s.switchBusy(req.Name) {
		httpError(w, errSwitchUnderWay, http.StatusConflict)
		return
	}
	answer, err := s.sideQuestion(req.Name, req.Text)
	if err != nil {
		httpError(w, err, http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]string{"answer": answer})
}

// permModes are Claude Code's permission modes by what its footer says; Shift+Tab goes through those the
// session has.
var permModes = map[string]string{"manual mode on": "manual", "accept edits on": "accept", "plan mode on": "plan", "auto mode on": "auto", "bypass permissions on": "bypass"}

// screenMode reads the permission mode off Claude Code's footer, or "" while something covers it.
func screenMode(lines []string) string {
	for i := len(lines) - 1; i >= 0 && !promptRuleRe.MatchString(lines[i]); i-- { // the footer is what's under the message box
		for says, mode := range permModes {
			if t := strings.TrimSpace(lines[i]); (strings.HasPrefix(t, "⏸") || strings.HasPrefix(t, "⏵⏵")) && strings.Contains(t, says) {
				return mode
			}
		}
	}
	return ""
}

// handleMode switches the permission mode. Only while Claude isn't working: on the way there Shift+Tab
// passes other modes, and one of them could let something through.
func (s *server) handleMode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name      string `json:"name"`
		Mode      string `json:"mode"`
		ThreadID  string
		Confirmed bool
	}
	if !readJSON(w, r, &req) {
		return
	}
	if isCodex(req.Name) {
		s.handleCodexAction(w, r, req.Name, codexAction{Kind: "mode", ThreadID: req.ThreadID, Mode: req.Mode, Confirmed: req.Confirmed})
		return
	}
	l, ok := s.hookSessionNamed(req.Name)
	if !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	agents := false
	if path, ok := sessionTranscript(l.Name); ok && l.State == "background" {
		agents = len(runningAgents(path, l.Created)) > 0
	}
	if l.State != "idle" && l.State != "background" || agents {
		httpError(w, errors.New("wait until Claude and its agents are done"), http.StatusConflict)
		return
	}
	defer lockScreen(l.Name)()
	if s.switchTyping(l.Name) {
		httpError(w, errSwitchUnderWay, http.StatusConflict)
		return
	}
	mode := func() string { return screenMode(paneLines(l.Name)) }
	first := mode()
	if _, asks := panePrompt(l.Name); asks || first == "" {
		httpError(w, errors.New("claude code's mode can't be read right now: look at the terminal"), http.StatusConflict)
		return
	}
	for now := first; now != req.Mode; {
		if err := sendKeys(l.Name, []string{"BTab"}); err != nil {
			httpError(w, err, http.StatusInternalServerError)
			return
		}
		was := now
		waitCleared(2*time.Second, func() bool { now = mode(); return now != was && now != "" })
		if now == was || now == "" || now == first {
			httpError(w, errors.New("this session doesn't have that mode"), http.StatusConflict)
			return
		}
	}
	writeJSON(w, map[string]string{"mode": req.Mode})
}
