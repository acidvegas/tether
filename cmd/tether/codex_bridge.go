// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/codex_bridge.go

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

// Each Codex pane runs the native TUI against its own app server. The Unix socket
// relays the TUI's JSON-RPC and lets tether observe or respond to the same thread.
type codexWire struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type codexBridge struct {
	mu           sync.Mutex
	name         string
	up           io.Writer
	tui          *websocket.Conn
	ctx          context.Context
	calls        map[string]string
	waiters      map[string]chan codexWire
	sides        map[string]*codexSide
	next         uint64
	thread       string
	settings     codexThreadSettings
	models       []codexModel
	resume       *Prompt
	attach       func(string) bool
	asyncAsks    map[string]ChatEvent
	asyncReplies map[string]map[string][]string
	cwd          string
	title        string
	turn         string
	busy         bool
	err          string
	queue        []string
	queueWait    chan codexWire
	queueCount   int
	requests     []codexRequest
	edits        map[string][]string
}

func codexSocketDir() string { return filepath.Join(stateDir(), "codex", "panes") }
func codexLogDir() string    { return filepath.Join(stateDir(), "codex", "threads") }

func codexLogPath(id string) string     { return filepath.Join(codexLogDir(), id+".jsonl") }
func codexSocketRef(name string) string { return filepath.Join(codexSocketDir(), name) }

func codexPaneArgv(bin string, args ...string) ([]string, error) {
	tether, err := ownBinary()
	if err != nil {
		return nil, err
	}
	return append([]string{tether, "codex-pane", bin}, args...), nil
}

const codexAttachFlag = "--attach-client="

func codexPaneArgs(args []string) ([]string, string) {
	if len(args) > 0 {
		if pid, ok := strings.CutPrefix(args[0], codexAttachFlag); ok {
			return args[1:], pid
		}
	}
	return args, ""
}

func cmdCodexPane(args []string) error {
	args, clientPID := codexPaneArgs(args)
	name := os.Getenv("TETHER_SESSION")
	if len(args) == 0 || !validName(name) || !isCodex(name) {
		return errors.New("codex-pane must run inside a Codex tmux session")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Keep the socket path short on macOS and give only this user access.
	dir, err := os.MkdirTemp("/tmp", "tether-codex-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "rpc")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer listener.Close()

	app := exec.CommandContext(ctx, args[0], "app-server", "--listen", "stdio://")
	app.Stderr = os.Stderr
	up, err := app.StdinPipe()
	if err != nil {
		return err
	}
	down, err := app.StdoutPipe()
	if err != nil {
		return err
	}
	if err := app.Start(); err != nil {
		return err
	}
	defer func() {
		stop()
		up.Close()
		app.Wait()
	}()
	b := &codexBridge{name: name, up: up, ctx: ctx, calls: map[string]string{}, waiters: map[string]chan codexWire{}}
	if clientPID != "" {
		b.attach = func(id string) bool {
			target := liveCodexThread(id)
			if target == "" || target == name {
				return false
			}
			clients, _ := tmux("list-clients", "-t", "="+name, "-F", "#{client_pid}\t#{client_name}")
			for _, line := range strings.Split(clients, "\n") {
				pid, client, _ := strings.Cut(line, "\t")
				if pid == clientPID && client != "" {
					if _, err := tmux("switch-client", "-c", client, "-t", "="+target); err == nil {
						stop()
						return true
					}
				}
			}
			return false
		}
	}
	b.saveState()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", b.relayTUI)
	mux.HandleFunc("POST /action", b.handleAction)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	defer srv.Close()
	go srv.Serve(listener)
	go b.readApp(down, stop)

	ref := codexSocketRef(name)
	if err := writeAtomic(ref, []byte(socket)); err != nil {
		return err
	}
	defer os.Remove(ref)
	tui := exec.CommandContext(ctx, args[0], append([]string{"--remote", "unix://" + socket}, args[1:]...)...)
	tui.Stdin, tui.Stdout, tui.Stderr = os.Stdin, os.Stdout, os.Stderr
	return tui.Run()
}

func (b *codexBridge) relayTUI(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(64 << 20)
	b.mu.Lock()
	if b.tui != nil {
		b.mu.Unlock()
		c.Close(websocket.StatusPolicyViolation, "a terminal is already connected")
		return
	}
	b.tui = c
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.tui = nil
		b.mu.Unlock()
	}()
	for {
		_, data, err := c.Read(b.ctx)
		if err != nil {
			return
		}
		b.mu.Lock()
		err = b.fromTUI(data)
		b.mu.Unlock()
		if err != nil {
			return
		}
	}
}

func (b *codexBridge) fromTUI(data []byte) error {
	var m codexWire
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	key := string(m.ID)
	if m.Method == "thread/resume" && b.thread == "" && b.attach != nil {
		var p struct{ ThreadID string }
		if json.Unmarshal(m.Params, &p) == nil && uuidRe.MatchString(p.ThreadID) && b.attach(p.ThreadID) {
			return nil
		}
	}
	switch m.Method {
	case "thread/start", "thread/resume", "thread/fork":
		b.calls[key] = m.Method
	case "":
		// The terminal can still have a dialog open momentarily after the browser answers.
		// Forward only the first answer to each known app-server request.
		for i := range b.requests {
			p := &b.requests[i]
			if p.rpcID == key && p.sent {
				return nil
			}
			if p.rpcID == key {
				p.sent = true
				break
			}
		}
	}
	if err := b.writeWire(data); err != nil {
		return err
	}
	b.trackAsyncReply(m.Method, key, m.Params)
	return nil
}

func (b *codexBridge) readApp(down io.Reader, stop func()) {
	defer stop()
	scan := bufio.NewScanner(down)
	scan.Buffer(make([]byte, 64<<10), 64<<20)
	for scan.Scan() {
		data := scan.Bytes()
		var m codexWire
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		b.mu.Lock()
		key := string(m.ID)
		if m.Method == "" {
			b.finishAsyncReplies(key, m.Error == nil)
		}
		if waiter := b.waiters[key]; m.Method == "" && waiter != nil {
			delete(b.waiters, key)
			if waiter == b.queueWait {
				b.queueWait = nil
				if m.Error == nil {
					b.removeQueued(b.queueCount)
				}
				if m.Error != nil && b.busy && b.turn == "" {
					b.busy = false // the queued turn failed to start
					b.saveState()
				} else {
					b.sendNextQueued()
				}
			}
			waiter <- m
			b.mu.Unlock()
			continue
		}
		if b.observeSide(m) {
			b.mu.Unlock()
			continue
		}
		b.observe(m)
		tui := b.tui
		b.mu.Unlock()
		if tui != nil {
			ctx, cancel := context.WithTimeout(b.ctx, 5*time.Second)
			err := tui.Write(ctx, websocket.MessageText, data)
			cancel()
			if err != nil && b.ctx.Err() != nil {
				return
			}
		}
	}
}

func (b *codexBridge) writeWire(data []byte) error {
	_, err := b.up.Write(append(data, '\n'))
	return err
}

// Caller holds mu. A nil waiter means the result is consumed by readApp.
func (b *codexBridge) call(method string, params any, waiter chan codexWire) error {
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	b.next++
	id := strconv.Quote(fmt.Sprintf("tether-%d", b.next))
	if waiter == nil {
		waiter = make(chan codexWire, 1)
	}
	b.waiters[id] = waiter
	if err := b.writeMessage(codexWire{ID: json.RawMessage(id), Method: method, Params: data}); err != nil {
		delete(b.waiters, id)
		return err
	}
	b.trackAsyncReply(method, id, data)
	return nil
}

func (b *codexBridge) writeMessage(m codexWire) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return b.writeWire(data)
}

func (b *codexBridge) saveState() {
	st := HookState{State: "running", SessionID: b.thread, Cwd: b.cwd, Updated: time.Now().Unix(), At: time.Now().UnixMilli(), Error: b.err, CodexAsync: true}
	if b.thread != "" {
		st.State, st.Transcript = "idle", codexLogPath(b.thread)
		st.CodexModel, st.CodexEffort, st.CodexMode = b.settings.Model, b.settings.Effort, b.settings.mode()
		if b.busy {
			st.State = "working"
		}
		for _, pending := range b.requests {
			if pending.sent {
				continue
			}
			st.State = "waiting"
			st.CodexPrompt, st.CodexAsk = pending.prompt, pending.ask
			break
		}
	}
	if b.resume != nil {
		st.State, st.CodexPrompt, st.CodexAsk = "waiting", b.resume, nil
	}
	writeState(b.name, st)
}
