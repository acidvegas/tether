// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/codex_context.go

package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type codexContextConfig struct {
	Limit  int64  `json:"model_auto_compact_token_limit"`
	Scope  string `json:"model_auto_compact_token_limit_scope"`
	Window int64  `json:"model_context_window"`
	models map[string]int64
}

func (s *server) codexContext(name, thread, cwd, model string) *Context {
	usage := sessionContext(name)
	if usage == nil || usage.Compact > 0 {
		return usage
	}
	entry, _ := s.codexContexts.LoadOrStore([3]string{name, thread, cwd}, sync.OnceValue(func() *codexContextConfig {
		return readCodexContextConfig(name, cwd, codexSessionHome(name))
	}))
	c := entry.(func() *codexContextConfig)()
	if c == nil || c.Scope == "body_after_prefix" {
		return usage
	}
	window := c.Window
	// Codex reports usable tokens in the bar; its auto-compact cap uses the
	// model's full window before reserving headroom.
	if pct := c.models[model]; pct > 0 && pct <= 100 {
		window = (usage.Size*100 + pct - 1) / pct
	}
	usage.Compact = codexCompactAt(usage.Size, window, c.Limit)
	return usage
}

func codexModelWindowPercents(home string) map[string]int64 {
	var catalog struct {
		Models []struct {
			Slug    string
			Percent int64 `json:"effective_context_window_percent"`
		}
	}
	data, err := os.ReadFile(filepath.Join(home, "models_cache.json"))
	if err != nil || json.Unmarshal(data, &catalog) != nil {
		return nil
	}
	out := make(map[string]int64, len(catalog.Models))
	for _, m := range catalog.Models {
		out[m.Slug] = m.Percent
	}
	return out
}

func codexCompactAt(usable, window, limit int64) int64 {
	if window > 0 {
		cap := window * 9 / 10
		if limit > 0 {
			return min(limit, cap)
		}
		return cap
	}
	// A configured limit below 90% of the usable window is also below the
	// native cap, even if the model's full window is unavailable.
	if limit > 0 && limit <= usable*9/10 {
		return limit
	}
	return 0
}

// Use Codex's read-only config RPC so workspace layers and CLI config
// overrides are resolved by Codex itself, including on already-open panes.
func readCodexContextConfig(name, cwd, home string) *codexContextConfig {
	argv, err := sessionArgv(name)
	if err != nil || len(argv) < 3 || argv[1] != "codex-pane" {
		return nil
	}
	args, _ := codexPaneArgs(argv[2:])
	if len(args) == 0 {
		return nil
	}
	var overrides []string
	for i := 1; i < len(args) && args[i] != "--"; i++ {
		flag, value, inline := strings.Cut(args[i], "=")
		switch flag {
		case "-p", "--profile":
			// The app-server config RPC cannot load a runtime profile.
			return nil
		case "-c", "--config":
			if !inline && i+1 < len(args) {
				i++
				value = args[i]
			}
			overrides = append(overrides, "-c", value)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], append(overrides, "app-server", "--listen", "stdio://")...)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "CODEX_HOME="+home)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil
	}
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return nil
	}
	defer func() {
		cancel()
		cmd.Wait()
	}()
	enc := json.NewEncoder(in)
	for _, message := range []map[string]any{
		{"id": 0, "method": "initialize", "params": map[string]any{"clientInfo": map[string]string{"name": "tether", "version": version}}},
		{"method": "initialized"},
		{"id": 1, "method": "config/read", "params": map[string]any{"cwd": cwd, "excludeOrigins": true}},
	} {
		if enc.Encode(message) != nil {
			return nil
		}
	}
	dec := json.NewDecoder(out)
	for {
		var wire codexWire
		if dec.Decode(&wire) != nil {
			return nil
		}
		if string(wire.ID) == "1" {
			var result struct{ Config *codexContextConfig }
			if json.Unmarshal(wire.Result, &result) != nil || result.Config == nil {
				return nil
			}
			result.Config.models = codexModelWindowPercents(home)
			return result.Config
		}
	}
}
