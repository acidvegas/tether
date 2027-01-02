// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/codex_settings.go

package main

import (
	"cmp"
	"errors"
)

type codexModel struct {
	Model                     string `json:"model"`
	DisplayName               string `json:"displayName"`
	Current                   bool   `json:"current,omitempty"`
	Hidden                    bool   `json:"hidden,omitempty"`
	DefaultReasoningEffort    string `json:"defaultReasoningEffort"`
	SupportedReasoningEfforts []struct {
		ReasoningEffort string `json:"reasoningEffort"`
	} `json:"supportedReasoningEfforts"`
}

// Thread start/resume use reasoningEffort and sandbox, settings updates use effort and sandboxPolicy.
type codexThreadSettings struct {
	Model, ModelProvider, ReasoningEffort, Effort string
	ApprovalPolicy                                any // granular policies are objects
	ApprovalsReviewer                             string
	ActivePermissionProfile                       struct{ ID string }
	Sandbox, SandboxPolicy                        struct{ Type string }
}

var codexModes = map[string]struct{ profile, policy, reviewer string }{
	"workspace": {":workspace", "on-request", "user"},
	"review":    {":workspace", "on-request", "auto_review"},
	"full":      {":danger-full-access", "never", "user"},
	"readonly":  {":read-only", "on-request", "user"},
}

func (s codexThreadSettings) mode() string {
	profile := s.ActivePermissionProfile.ID
	if profile == "" {
		switch cmp.Or(s.Sandbox.Type, s.SandboxPolicy.Type) {
		case "readOnly":
			profile = ":read-only"
		case "workspaceWrite":
			profile = ":workspace"
		case "dangerFullAccess":
			profile = ":danger-full-access"
		}
	}
	for mode, p := range codexModes {
		if profile == p.profile && s.ApprovalPolicy == p.policy && s.ApprovalsReviewer == p.reviewer {
			return mode
		}
	}
	return "custom"
}

func (b *codexBridge) settingsUpdate(a codexAction, params map[string]string) error {
	if a.Kind == "mode" {
		p, ok := codexModes[a.Mode]
		if !ok {
			return errors.New("unknown Codex permission mode")
		}
		if a.Mode == "full" && !a.Confirmed {
			return errors.New("confirm Full Access first")
		}
		params["permissions"], params["approvalPolicy"], params["approvalsReviewer"] = p.profile, p.policy, p.reviewer
		return nil
	}
	for _, m := range b.models {
		if m.Model != a.Model {
			continue
		}
		params["model"] = m.Model
		if len(m.SupportedReasoningEfforts) == 0 && a.Effort == "" {
			return nil
		}
		for _, e := range m.SupportedReasoningEfforts {
			if e.ReasoningEffort == a.Effort {
				params["effort"] = a.Effort
				return nil
			}
		}
	}
	return errors.New("choose a listed Codex model and effort")
}
