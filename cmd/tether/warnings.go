// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/warnings.go

package main

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
)

// SwitchReq is what the user asked for: a model (alias or id), an effort, ultracode on or off, and
// whether to also make the choice the default for new chats.
type SwitchReq struct {
	Model       string `json:"model"`
	Effort      string `json:"effort"`
	Ultracode   bool   `json:"ultracode"`
	MakeDefault bool   `json:"makeDefault"`
}

// Warning is one thing a switch will cost or interrupt. Blocks means the switch can't go ahead.
type Warning struct {
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	Blocks bool   `json:"blocks,omitempty"`
}

// SwitchInput is everything switchWarnings needs, so it stays free of file and clock reads.
type SwitchInput struct {
	Cur          *SessionModel
	CurUltracode bool
	Req          SwitchReq
	TargetID     string
	Tokens       int64
	State        string
	Background   string
	Waiting      bool
	Queued       int // messages in Claude Code's own queue while it is idle: it takes them in next
	LimitPct     float64
	Cache        *CacheState
	Now          time.Time
	Env          func(string) string
	Settings     []byte
}

var (
	effortFull   = []string{"low", "medium", "high", "xhigh", "max"}
	effortShort  = []string{"low", "medium", "high", "max"}
	effortFullRe = regexp.MustCompile(`^claude-(fable|opus-5|sonnet-5|haiku-5-5|opus-4-8|opus-4-7)`)
	// oldModelRe: models with a 200K window and no xhigh effort (haiku 4.x has a 200K window too,
	// but no effort levels, so only the window check below uses it).
	oldModelRe  = regexp.MustCompile(`^claude-(opus|sonnet)-4-6`)
	smallWindow = regexp.MustCompile(`^claude-((opus|sonnet)-4-6|haiku-4)`)
	// cacheSafe are the models whose cache survives an effort change.
	cacheSafe = []string{"claude-fable-5-1", "claude-fable-5-2", "claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"}
)

// effortLevels lists the effort levels a model accepts; empty means it has none.
func effortLevels(modelID string) []string {
	switch {
	case effortFullRe.MatchString(modelID):
		return append([]string{}, effortFull...)
	case oldModelRe.MatchString(modelID):
		return append([]string{}, effortShort...)
	}
	return []string{}
}

// compactFor is where a model auto-compacts: modelSettings.<id>.autoCompactWindow, then the
// top-level autoCompactWindow, then the model's window, capped at the model's window.
func compactFor(modelID string, settings []byte, env func(string) string) int64 {
	if env == nil {
		env = func(string) string { return "" }
	}
	size := int64(1000000)
	if env("CLAUDE_CODE_DISABLE_1M_CONTEXT") == "1" || smallWindow.MatchString(modelID) {
		size = 200000
	}
	var st struct {
		Window int64 `json:"autoCompactWindow"`
		Models map[string]struct {
			Window int64 `json:"autoCompactWindow"`
		} `json:"modelSettings"`
	}
	window := size
	if json.Unmarshal(settings, &st) == nil {
		if w := st.Models[modelID].Window; w > 0 {
			window = min(w, size)
		} else if st.Window > 0 {
			window = min(st.Window, size)
		}
	}
	return compactPoint(window, env)
}

func modelChanged(cur *SessionModel, id string) bool {
	return id != "" && (cur == nil || !strings.EqualFold(id, cur.ID))
}

func effortChanged(cur *SessionModel, effort string) bool {
	return effort != "" && (cur == nil || effort != cur.Effort)
}

// needsRestart: a model or effort change restarts Claude Code; toggling ultracode alone doesn't.
// req.Model must be the resolved model id, not an alias. A no-op request returns true.
func needsRestart(cur *SessionModel, curUltra bool, req SwitchReq) bool {
	ultracodeOnly := !modelChanged(cur, req.Model) && !effortChanged(cur, req.Effort) && req.Ultracode != curUltra
	return !ultracodeOnly
}

func cacheResets(modelID string) bool {
	for _, p := range cacheSafe {
		if strings.HasPrefix(modelID, p) {
			return false
		}
	}
	return true
}

// switchWarnings lists what the switch will cost or interrupt, in a fixed order.
func switchWarnings(in SwitchInput) []Warning {
	var out []Warning
	add := func(kind, text string, blocks bool) { out = append(out, Warning{kind, text, blocks}) }
	target := in.TargetID
	if target == "" {
		target = in.Req.Model
	}
	mChanged := modelChanged(in.Cur, target)
	eChanged := effortChanged(in.Cur, in.Req.Effort)
	resolved := in.Req
	resolved.Model = target
	restart := switchRestarts(in.Cur, in.CurUltracode, resolved) // a request that changes nothing restarts nothing

	if in.Waiting {
		add("waiting", "Answer Claude's question first.", true)
	}
	if in.State == "working" {
		add("busy", "Claude is replying. The switch will happen when it finishes.", false)
	}
	if in.Background != "" {
		add("background", fmt.Sprintf("Waiting for background work (%s) to finish first.", in.Background), false)
	}
	if in.Queued > 0 {
		add("queued", "Waiting for queued messages to go in first.", false)
	}
	if mChanged {
		if at := compactFor(target, in.Settings, in.Env); in.Tokens > at {
			add("context", fmt.Sprintf("This chat is %dK tokens; %s compacts at about %dK, so it will compact right away.", in.Tokens/1000, target, at/1000), false)
		}
	}
	if mChanged || (eChanged && cacheResets(target)) {
		expired := false
		if c := in.Cache; c != nil && !in.Now.IsZero() {
			if t, err := time.Parse(time.RFC3339Nano, c.At); err == nil {
				expired = in.Now.After(t.Add(time.Duration(c.TTL) * time.Second))
			}
		}
		if !expired {
			add("cache", "First reply after switching will be slower and use more of your limit.", false)
		}
	}
	if restart {
		add("reset", "Permissions you allowed for this session and folders added with /add-dir will be reset.", false)
	}
	if in.Req.Ultracode && !in.CurUltracode {
		add("ultracode", fmt.Sprintf("Ultracode runs many agents and uses your limit faster. You're at %d%% of your 5-hour limit.", int(math.Round(in.LimitPct))), false)
	}
	if in.Req.MakeDefault {
		if what := defaultLabel(in.Req); what != "" {
			add("default", fmt.Sprintf("New chats will start with %s too.", what), false)
		}
	}
	return out
}

// defaultLabel names what making the choice the default saves, as makeDefault types it: the model
// as asked for (an alias stays an alias), and the effort unless ultracode is on (which /effort
// can't save). "" when nothing is saved.
func defaultLabel(r SwitchReq) string {
	effort := r.Effort != "" && !r.Ultracode
	switch {
	case r.Model != "" && effort:
		return r.Model + " · " + r.Effort
	case r.Model != "":
		return r.Model
	case effort:
		return r.Effort + " effort"
	}
	return ""
}
