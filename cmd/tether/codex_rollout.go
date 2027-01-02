// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/codex_rollout.go

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type codexMenuSettings struct {
	id, name, effort, mode string
}

type codexRolloutSettings struct {
	mu       sync.Mutex
	path     string
	offset   int64
	menu     codexMenuSettings
	ask      ChatEvent
	answered string
}

var codexRollouts sync.Map // conversation ID -> *codexRolloutSettings

// Older Codex panes cannot report their settings over Tether's bridge. Use
// the native settings records and keep reading from the last complete line.
func legacyCodexSettings(name, id string, change *codexAction) codexMenuSettings {
	r := codexRollout(name, id)
	r.mu.Lock()
	defer r.mu.Unlock()
	if change != nil {
		if change.Kind == "model" {
			r.menu.id, r.menu.name, r.menu.effort = "", change.Model, strings.ToLower(change.Effort)
		} else {
			r.menu.mode = change.Mode
		}
	}
	return r.menu
}

func codexRollout(name, id string) *codexRolloutSettings {
	if !uuidRe.MatchString(id) {
		return &codexRolloutSettings{}
	}
	entry, _ := codexRollouts.LoadOrStore(id, &codexRolloutSettings{})
	r := entry.(*codexRolloutSettings)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.path == "" {
		paths, _ := filepath.Glob(filepath.Join(codexSessionHome(name), "sessions", "*", "*", "*", "rollout-*-"+id+".jsonl"))
		if len(paths) != 0 {
			r.path = paths[0]
		}
	}
	if r.path != "" {
		r.read(id)
	}
	return r
}

func codexSessionHome(name string) string {
	env, _ := tmux("show-environment", "-t", "="+name, "CODEX_HOME")
	home, _ := strings.CutPrefix(strings.TrimSuffix(env, "\n"), "CODEX_HOME=")
	if !filepath.IsAbs(home) {
		home = os.Getenv("CODEX_HOME")
	}
	if !filepath.IsAbs(home) {
		user, _ := os.UserHomeDir()
		home = filepath.Join(user, ".codex")
	}
	return home
}

func (r *codexRolloutSettings) read(id string) {
	f, err := os.Open(r.path)
	if err != nil {
		return
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.Size() == r.offset {
		return
	} else if info.Size() < r.offset {
		r.offset, r.menu, r.ask = 0, codexMenuSettings{}, ChatEvent{}
	}
	if _, err := f.Seek(r.offset, 0); err != nil {
		return
	}
	eachLine(f, func(line []byte) bool {
		if line[len(line)-1] != '\n' {
			return false
		}
		r.offset += int64(len(line))
		if bytes.Contains(line, []byte(`"item_completed"`)) &&
			(bytes.Contains(line, []byte(`"async"`)) || bytes.Contains(line, []byte(codexAsyncQuestion))) {
			var record struct {
				Type    string
				Payload struct {
					Type   string
					Thread string `json:"thread_id"`
					Item   codexItem
				}
			}
			if json.Unmarshal(line, &record) == nil && record.Type == "event_msg" &&
				record.Payload.Type == "item_completed" && record.Payload.Thread == id {
				item := record.Payload.Item
				if item.Type == "AgentMessage" && item.Delivery == "async" && item.ID != "" && len(item.Questions) > 0 {
					r.ask = codexQuestionCard(item)
					for _, part := range item.Content {
						if part.Type == "text" {
							r.ask.Text += part.Text
						}
					}
				}
				if item.Type == "UserMessage" {
					for _, part := range item.Content {
						for _, reply := range parseCodexAsyncReplies(part.Text) {
							key, index, ok := reply.target()
							if ok && key == r.ask.ID && index < len(r.ask.Questions) &&
								reply.Question == r.ask.Questions[index].Question {
								r.answered = key
							}
						}
					}
				}
			}
		}
		if !bytes.Contains(line, []byte("thread_settings_applied")) {
			return true
		}
		var record struct {
			Type    string
			Payload struct {
				Type     string
				Thread   string `json:"thread_id"`
				Settings struct {
					Model    string
					Effort   string              `json:"reasoning_effort"`
					Policy   any                 `json:"approval_policy"`
					Reviewer string              `json:"approvals_reviewer"`
					Active   struct{ ID string } `json:"active_permission_profile"`
					Profile  struct {
						Type       string
						Network    string
						FileSystem struct {
							Type    string
							Entries []struct{ Access string }
						} `json:"file_system"`
					} `json:"permission_profile"`
				} `json:"thread_settings"`
			}
		}
		if json.Unmarshal(line, &record) != nil || record.Type != "event_msg" ||
			record.Payload.Type != "thread_settings_applied" || record.Payload.Thread != id {
			return true
		}
		v := record.Payload.Settings
		if v.Model == "" {
			return true
		}
		s := codexThreadSettings{ApprovalPolicy: v.Policy, ApprovalsReviewer: v.Reviewer}
		s.ActivePermissionProfile.ID = v.Active.ID
		if s.ActivePermissionProfile.ID == "" {
			switch {
			case v.Profile.Type == "disabled":
				s.Sandbox.Type = "dangerFullAccess"
			case v.Profile.Type == "managed" && v.Profile.Network == "restricted" &&
				v.Profile.FileSystem.Type == "restricted" && len(v.Profile.FileSystem.Entries) == 1 &&
				v.Profile.FileSystem.Entries[0].Access == "read":
				s.Sandbox.Type = "readOnly"
			}
		}
		r.menu = codexMenuSettings{id: v.Model, effort: v.Effort, mode: s.mode()}
		return true
	})
}
