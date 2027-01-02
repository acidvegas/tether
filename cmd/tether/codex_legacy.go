// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/codex_legacy.go

package main

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Older pane processes only expose the original action RPCs. Read their native
// menus under the session lock, as we do for Claude.
const (
	codexModelTitle    = "Select Model and Effort"
	codexEffortTitle   = "Select Reasoning Level for "
	codexPermTitle     = "Update Model Permissions"
	codexAdvancedTitle = "Advanced Reasoning"
	codexMoreEffort    = "More reasoning…"
	codexFullTitle     = "Enable full access?"
)

var codexOption = regexp.MustCompile(`^([ ›]) (?:[1-9]\. |    )(.+?)(?: {2,}.*)?$`)

type codexMenuRow struct {
	label    string
	selected bool
}

func codexMenuRows(lines []string, title string) []codexMenuRow {
	var rows []codexMenuRow
	menu := false
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), title) {
			rows, menu = nil, true
			continue
		}
		m := codexOption.FindStringSubmatch(line)
		if menu && m != nil {
			rows = append(rows, codexMenuRow{strings.TrimSpace(m[2]), m[1] == "›"})
		}
	}
	return rows
}

func codexMenuHas(lines []string, title string) bool {
	return slices.ContainsFunc(lines, func(line string) bool {
		return strings.HasPrefix(strings.TrimSpace(line), title)
	})
}

func withLegacyCodexMenu(name, thread, command, title string, fn func() error) error {
	defer lockScreen(name)()
	st := readStates()[name]
	if st.State != "idle" || st.SessionID == "" || (thread != "" && st.SessionID != thread) {
		return errors.New("wait until Codex is idle")
	}
	screen, _ := tmux("capture-pane", "-e", "-p", "-t", "="+name+":")
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	if !slices.ContainsFunc(lines[max(0, len(lines)-6):], func(line string) bool {
		return hintRe.MatchString(line) && terminalRe.ReplaceAllString(line, "") == "› Ask Codex to do anything"
	}) {
		return errors.New("Codex has an open menu or a draft in the terminal")
	}
	if err := pressKeys(name, []string{"lit:" + command}); err != nil {
		return err
	}
	if !waitCleared(time.Second, func() bool {
		lines := paneLines(name)
		return slices.Contains(lines[max(0, len(lines)-6):], "› "+command)
	}) {
		return errors.New("could not open the Codex picker")
	}
	if err := pressKeys(name, []string{"Enter"}); err != nil {
		return err
	}
	defer func() {
		for range 3 {
			lines := paneLines(name)
			if !codexMenuHas(lines, title) && !codexMenuHas(lines, codexEffortTitle) && !codexMenuHas(lines, codexFullTitle) &&
				!codexMenuHas(lines, codexAdvancedTitle) {
				break
			}
			pressKeys(name, []string{"Escape"})
			waitCleared(time.Second, func() bool { return !slices.Equal(lines, paneLines(name)) })
		}
	}()
	if !waitCleared(time.Second, func() bool { return codexMenuHas(paneLines(name), title) }) {
		return errors.New("could not read the Codex picker")
	}
	return fn()
}

// Walk the highlighted row to read models below the visible part of the menu.
func walkCodexModels(name, target string) ([]codexModel, error) {
	if err := pressKeys(name, []string{"Home"}); err != nil {
		return nil, err
	}
	if !waitCleared(time.Second, func() bool {
		return slices.ContainsFunc(paneLines(name), func(line string) bool { return strings.HasPrefix(line, "› 1. ") })
	}) {
		return nil, errors.New("could not reach the start of the Codex model picker")
	}
	var list []codexModel
	var previous string
	for range 50 {
		var row codexMenuRow
		found := waitCleared(time.Second, func() bool {
			for _, r := range codexMenuRows(paneLines(name), codexModelTitle) {
				if r.selected && r.label != previous {
					row = r
					return true
				}
			}
			return false
		})
		if !found {
			break
		}
		label := strings.TrimSuffix(row.label, " (current)")
		if target == label {
			return list, nil
		}
		list = append(list, codexModel{Model: label, DisplayName: label, Current: label != row.label})
		previous = row.label
		lines := paneLines(name)
		rows := codexMenuRows(lines, codexModelTitle)
		if len(rows) > 0 && rows[len(rows)-1].label == row.label && !codexMenuHas(lines, "↓") {
			break
		}
		if err := pressKeys(name, []string{"Down"}); err != nil {
			return nil, err
		}
	}
	if target != "" || len(list) == 0 {
		return nil, errors.New("could not find the model in Codex's picker")
	}
	return list, nil
}

func legacyCodexModels(name, model string) (map[string]any, error) {
	var list []codexModel
	err := withLegacyCodexMenu(name, "", "/model", codexModelTitle, func() error {
		var err error
		list, err = walkCodexModels(name, model)
		if err != nil || model == "" {
			return err
		}
		if err := pressKeys(name, []string{"Enter"}); err != nil {
			return err
		}
		m := codexModel{Model: model, DisplayName: model}
		if !waitCleared(time.Second, func() bool { return codexMenuHas(paneLines(name), codexEffortTitle) }) {
			return errors.New("could not read reasoning levels")
		}
		readLevels := func(title string) bool {
			more := false
			for _, r := range codexMenuRows(paneLines(name), title) {
				label := strings.TrimSuffix(r.label, " (current)")
				if label == codexMoreEffort {
					more = true
					continue
				}
				if strings.HasSuffix(label, " (default)") {
					label = strings.TrimSuffix(label, " (default)")
					m.DefaultReasoningEffort = label
				}
				m.SupportedReasoningEfforts = append(m.SupportedReasoningEfforts, struct {
					ReasoningEffort string `json:"reasoningEffort"`
				}{label})
			}
			return more
		}
		if readLevels(codexEffortTitle) {
			if err := selectCodexRow(name, codexEffortTitle, codexMoreEffort, "Enter"); err != nil {
				return err
			}
			if !codexMenuHas(paneLines(name), codexAdvancedTitle) {
				return errors.New("could not read advanced reasoning levels")
			}
			readLevels(codexAdvancedTitle)
		}
		list = []codexModel{m}
		return nil
	})
	return map[string]any{"models": list}, err
}

func legacyCodexUpdate(name string, a codexAction) error {
	if a.ThreadID == "" {
		return errors.New("open a Codex conversation first")
	}
	if a.Kind == "mode" {
		label := map[string]string{"workspace": "Ask for approval", "review": "Approve for me", "full": "Full Access", "readonly": "Read Only"}[a.Mode]
		if label == "" || a.Mode == "full" && !a.Confirmed {
			return errors.New("choose and confirm a Codex permission mode")
		}
		return withLegacyCodexMenu(name, a.ThreadID, "/permissions", codexPermTitle, func() error {
			if err := selectCodexRow(name, codexPermTitle, label, "Enter"); err != nil {
				return err
			}
			if a.Mode == "full" && waitCleared(time.Second, func() bool { return codexMenuHas(paneLines(name), codexFullTitle) }) {
				lines := paneLines(name)
				if !slices.ContainsFunc(lines, func(line string) bool {
					return strings.Contains(line, "› 1. Yes, continue anyway")
				}) {
					return errors.New("could not verify Codex's Full Access confirmation")
				}
				if err := pressKeys(name, []string{"Enter"}); err != nil {
					return err
				}
				if !waitCleared(time.Second, func() bool { return !codexMenuHas(paneLines(name), codexFullTitle) }) {
					return errors.New("Codex did not confirm Full Access")
				}
			}
			return nil
		})
	}
	return withLegacyCodexMenu(name, a.ThreadID, "/model", codexModelTitle, func() error {
		if a.Model == "" || a.Effort == "" {
			return errors.New("choose a Codex model and reasoning level")
		}
		if _, err := walkCodexModels(name, a.Model); err != nil {
			return err
		}
		if err := pressKeys(name, []string{"Enter"}); err != nil {
			return err
		}
		if !waitCleared(time.Second, func() bool { return codexMenuHas(paneLines(name), codexEffortTitle) }) {
			return errors.New("could not read reasoning levels")
		}
		if a.Effort == "Max" || a.Effort == "Ultra" {
			if err := selectCodexRow(name, codexEffortTitle, codexMoreEffort, "Enter"); err != nil {
				return err
			}
			return selectCodexRow(name, codexAdvancedTitle, a.Effort, "s")
		}
		if a.Effort == codexMoreEffort {
			return errors.New("choose a reasoning level")
		}
		return selectCodexRow(name, codexEffortTitle, a.Effort, "s")
	})
}

func selectCodexRow(name, title, label, key string) error {
	for range 12 {
		lines := paneLines(name)
		rows := codexMenuRows(lines, title)
		match := func(r codexMenuRow) bool {
			return strings.TrimSuffix(strings.TrimSuffix(r.label, " (current)"), " (default)") == label
		}
		to := slices.IndexFunc(rows, match)
		at := slices.IndexFunc(rows, func(r codexMenuRow) bool { return r.selected })
		if to < 0 || at < 0 || !codexMenuHas(lines, title) {
			break
		}
		if at == to {
			if key == "s" && !screenHas(lines, "s session · esc back") {
				return errors.New("could not verify Codex's session-only model switch")
			}
			if err := pressKeys(name, []string{key}); err != nil {
				return err
			}
			if !waitCleared(time.Second, func() bool { return !codexMenuHas(paneLines(name), title) }) {
				return errors.New("Codex did not accept the selection")
			}
			return nil
		}
		step := "Down"
		if to < at {
			step = "Up"
		}
		if err := pressKeys(name, []string{step}); err != nil {
			return err
		}
		if !waitCleared(time.Second, func() bool { return !slices.Equal(lines, paneLines(name)) }) {
			break
		}
	}
	return errors.New("could not select the requested option in Codex")
}
