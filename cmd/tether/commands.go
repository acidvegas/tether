// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/commands.go

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"hash/fnv"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Command is one slash command a chat can use, as offered by the message box's autocomplete.
type Command struct {
	Name   string `json:"name"` // with the leading slash, like "/compact" or "/git:commit"
	Desc   string `json:"desc"`
	Source string `json:"source"`
}

const maxCommands = 2000

// builtinCommands is kept by hand from https://code.claude.com/docs/en/commands, checked against
// Claude Code 2.1.348. It leaves out commands that make no sense from a phone chat (plugin
// management, login, resume, exit, terminal setup and the like).
var builtinCommands = []Command{
	{"/access", "List the verification programs your account is in", "Claude Code"},
	{"/add-dir", "Add a working directory for file access", "Claude Code"},
	{"/advisor", "Turn the advisor model on or off", "Claude Code"},
	{"/agents", "Manage subagents", "Claude Code"},
	{"/artifacts", "List your artifacts and attach one to the chat", "Claude Code"},
	{"/auto-mode-setup", "Draft auto mode settings from your project", "Claude Code"},
	{"/autocompact", "Set how full the context gets before it compacts", "Claude Code"},
	{"/autofix-pr", "Watch this branch's pull request and push fixes", "Claude Code"},
	{"/background", "Move this chat to a background agent", "Claude Code"},
	{"/batch", "Run a large change across the codebase in parallel", "Claude Code"},
	{"/branch", "Branch the conversation to try another direction", "Claude Code"},
	{"/btw", "Ask a side question without adding to the chat", "Claude Code"},
	{"/buddy", "Hatch or pick a virtual pet", "Claude Code"},
	{"/bug", "Report a bug or share your conversation", "Claude Code"},
	{"/cd", "Move this chat to another folder", "Claude Code"},
	{"/changelog", "Browse the release notes", "Claude Code"},
	{"/chrome", "Set up Claude in Chrome", "Claude Code"},
	{"/clear", "Start a new conversation with empty context", "Claude Code"},
	{"/code-review", "Review the current changes or a pull request", "Claude Code"},
	{"/color", "Set the prompt bar color", "Claude Code"},
	{"/compact", "Summarize the conversation to free up context", "Claude Code"},
	{"/config", "Open settings", "Claude Code"},
	{"/context", "Show how much context is in use", "Claude Code"},
	{"/copy", "Copy the last reply", "Claude Code"},
	{"/cost", "Show session cost and usage", "Claude Code"},
	{"/debug", "Troubleshoot this session", "Claude Code"},
	{"/desktop", "Continue this chat in the desktop app", "Claude Code"},
	{"/diff", "Show the changes made in this chat", "Claude Code"},
	{"/doctor", "Check your Claude Code install", "Claude Code"},
	{"/effort", "Set how much effort Claude puts in", "Claude Code"},
	{"/export", "Export the conversation", "Claude Code"},
	{"/fast", "Turn fast mode on or off", "Claude Code"},
	{"/feedback", "Send feedback", "Claude Code"},
	{"/fewer-permission-prompts", "Add an allowlist from your past sessions", "Claude Code"},
	{"/focus", "Toggle the focus view", "Claude Code"},
	{"/fork", "Fork the conversation into a subagent", "Claude Code"},
	{"/goal", "Set a goal for Claude to keep working toward", "Claude Code"},
	{"/help", "Show help and available commands", "Claude Code"},
	{"/hooks", "View configured hooks", "Claude Code"},
	{"/import", "Import settings from another tool", "Claude Code"},
	{"/init", "Create a CLAUDE.md for this project", "Claude Code"},
	{"/insights", "Report on how you use Claude Code", "Claude Code"},
	{"/install-github-app", "Set up the Claude GitHub app", "Claude Code"},
	{"/install-slack-app", "Set up the Claude Slack app", "Claude Code"},
	{"/keybindings", "Edit keyboard shortcuts", "Claude Code"},
	{"/list-agents", "List running agents", "Claude Code"},
	{"/loop", "Run a prompt again and again on a schedule", "Claude Code"},
	{"/mcp", "Manage MCP servers", "Claude Code"},
	{"/memory", "Edit memory files", "Claude Code"},
	{"/mobile", "Get the Claude mobile app", "Claude Code"},
	{"/model", "Choose the model", "Claude Code"},
	{"/output-style", "Choose how Claude words its replies", "Claude Code"},
	{"/permissions", "View and change permission rules", "Claude Code"},
	{"/plan", "Switch to plan mode", "Claude Code"},
	{"/privacy-settings", "View and update privacy settings", "Claude Code"},
	{"/rate-limit-options", "Choose what to do when you hit a limit", "Claude Code"},
	{"/recap", "Recap what happened in this chat", "Claude Code"},
	{"/reload-skills", "Reload skills without restarting", "Claude Code"},
	{"/remote-control", "Let the Claude apps control this chat", "Claude Code"},
	{"/remote-env", "Choose the environment for cloud sessions", "Claude Code"},
	{"/rename", "Rename this conversation", "Claude Code"},
	{"/review", "Review a pull request", "Claude Code"},
	{"/rewind", "Go back to an earlier point in the chat", "Claude Code"},
	{"/sandbox", "Turn the command sandbox on or off", "Claude Code"},
	{"/schedule", "Create or manage scheduled cloud tasks", "Claude Code"},
	{"/security-review", "Review the pending changes for security problems", "Claude Code"},
	{"/setup-bedrock", "Set up Amazon Bedrock", "Claude Code"},
	{"/setup-vertex", "Set up Google Vertex AI", "Claude Code"},
	{"/simplify", "Clean up the changed code", "Claude Code"},
	{"/skills", "List available skills", "Claude Code"},
	{"/stats", "Show your usage stats", "Claude Code"},
	{"/status", "Show version, model and account status", "Claude Code"},
	{"/statusline", "Set up the status line", "Claude Code"},
	{"/stickers", "Order Claude Code stickers", "Claude Code"},
	{"/tasks", "List background tasks", "Claude Code"},
	{"/team-onboarding", "Make a team onboarding guide from your usage", "Claude Code"},
	{"/teleport", "Pull a cloud session into this chat", "Claude Code"},
	{"/theme", "Change the color theme", "Claude Code"},
	{"/tui", "Switch the terminal renderer", "Claude Code"},
	{"/ultrareview", "Run a deep multi-agent code review in the cloud", "Claude Code"},
	{"/update-config", "Change settings by describing what you want", "Claude Code"},
	{"/upgrade", "Open the plan upgrade page", "Claude Code"},
	{"/usage", "Show cost, plan limits and activity", "Claude Code"},
	{"/usage-credits", "Set up usage credits", "Claude Code"},
	{"/verify", "Run the app to confirm a change works", "Claude Code"},
	{"/voice", "Turn voice dictation on or off", "Claude Code"},
	{"/web-setup", "Connect GitHub for cloud sessions", "Claude Code"},
	{"/whiteboard", "Make a whiteboard artifact from a brief", "Claude Code"},
	{"/workflows", "Watch, pause or resume running workflows", "Claude Code"},
}

const (
	maxFrontmatterBytes = 32 * 1024
	maxFrontmatterLines = 100
)

// commandName is what a skill or command may be called once any plugin prefix is on it.
var commandName = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// regularFile reports whether path is a regular file. A symlink only counts when follow is set,
// and then only if what it points at is one too.
func regularFile(path string, follow bool) bool {
	st, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if st.Mode()&fs.ModeSymlink != 0 {
		if !follow {
			return false
		}
		if st, err = os.Stat(path); err != nil {
			return false
		}
	}
	return st.Mode().IsRegular()
}

// frontmatter reads the leading --- block of a markdown file: name, description and whether the
// file may be invoked by a person. ok is false when it can't be read or there is no well-formed
// block. It reads at most 32 KB and 100 lines, and only from a regular file.
func frontmatter(path string, follow bool) (name, desc string, invocable, ok bool) {
	if !regularFile(path, follow) {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(io.LimitReader(f, maxFrontmatterBytes))
	sc.Buffer(make([]byte, 0, 4096), maxFrontmatterBytes)
	if !sc.Scan() || strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\ufeff")) != "---" {
		return
	}
	invocable = true
	closed := false
	folded := false // the description value is a > or | block: take its first non-empty line
	for n := 1; n < maxFrontmatterLines && sc.Scan(); n++ {
		line := strings.TrimRight(sc.Text(), " \t\r")
		if strings.TrimSpace(line) == "---" {
			closed = true
			break
		}
		if folded {
			if t := strings.TrimSpace(line); t != "" && desc == "" {
				desc = t
			}
			if line != "" && line[0] != ' ' && line[0] != '\t' {
				folded = false
			} else {
				continue
			}
		}
		// blank, comment, indented and list lines continue the key above them
		if line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '#' || line == "-" || strings.HasPrefix(line, "- ") {
			continue
		}
		k, v, found := strings.Cut(line, ":")
		if !found {
			return "", "", false, false // not a key: value line, so not YAML we understand
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "name":
			name = unquote(v)
		case "description":
			if v == "" || strings.HasPrefix(v, ">") || strings.HasPrefix(v, "|") {
				folded = true
			} else {
				desc = unquote(v)
			}
		case "user-invocable":
			if strings.EqualFold(unquote(v), "false") {
				invocable = false
			}
		}
	}
	if !closed {
		return "", "", false, false
	}
	return name, desc, invocable, true
}

func unquote(v string) string {
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		return v[1 : len(v)-1]
	}
	return v
}

// shortDesc trims a description to its first line, at most 120 characters.
func shortDesc(d string) string {
	d = strings.TrimSpace(d)
	if i := strings.IndexByte(d, '\n'); i >= 0 {
		d = strings.TrimSpace(d[:i])
	}
	if r := []rune(d); len(r) > 120 {
		d = string(r[:119]) + "…"
	}
	return d
}

// scanner gathers commands. In probe mode it only walks the directories, so fp (a fingerprint of
// every directory's modification time, with missing ones marked) tells a cache when anything moved.
type scanner struct {
	out   []Command
	seen  map[string]bool
	probe bool
	fp    uint64
}

func (sc *scanner) mix(s string) {
	h := fnv.New64a()
	h.Write([]byte(s))
	sc.fp = sc.fp*1099511628211 ^ h.Sum64()
}

func (sc *scanner) stat(dir string) bool {
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		sc.mix(dir + "\x00missing")
		return false
	}
	sc.mix(dir + "\x00" + strconv.FormatInt(st.ModTime().UnixNano(), 10))
	return true
}

func (sc *scanner) add(name, desc, source string) {
	if !commandName.MatchString(name) || len(sc.out) >= maxCommands || sc.seen["/"+name] {
		return
	}
	sc.seen["/"+name] = true
	sc.out = append(sc.out, Command{Name: "/" + name, Desc: shortDesc(desc), Source: source})
}

// skills reads <dir>/*/SKILL.md; prefix is "plugin:" for a plugin's skills. Symlinks are only
// followed when follow is set (your own skills folder).
func (sc *scanner) skills(dir, prefix, source string, follow bool) {
	if !sc.stat(dir) {
		return
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		sub := filepath.Join(dir, e.Name())
		isDir := e.IsDir()
		if e.Type()&fs.ModeSymlink != 0 && follow {
			if st, err := os.Stat(sub); err == nil && st.IsDir() {
				isDir = true
			}
		}
		if !isDir {
			continue
		}
		sc.stat(sub)
		if sc.probe {
			continue
		}
		name, desc, inv, ok := frontmatter(filepath.Join(sub, "SKILL.md"), follow)
		if !ok || !inv {
			continue
		}
		if name == "" {
			name = e.Name()
		}
		if len(name) > 64 {
			continue
		}
		sc.add(prefix+name, desc, source)
	}
}

// commands reads <dir>/**/*.md; subfolders become colons, like git/commit.md → git:commit.
// Symlinks are never followed.
func (sc *scanner) commands(dir, prefix, source string) {
	if !sc.stat(dir) {
		return
	}
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != dir {
				sc.stat(p)
			}
			return nil
		}
		if sc.probe || !d.Type().IsRegular() || !strings.HasSuffix(d.Name(), ".md") || len(sc.out) >= maxCommands {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		name := strings.ReplaceAll(strings.TrimSuffix(rel, ".md"), string(filepath.Separator), ":")
		if len(name) > 64 {
			return nil
		}
		_, desc, inv, ok := frontmatter(p, false)
		if ok && !inv {
			return nil
		}
		sc.add(prefix+name, desc, source)
		return nil
	})
}

// enabledPlugins returns the enabled plugins as name → install path, in a stable order: when two
// marketplaces ship the same plugin name, the first "name@marketplace" key in sorted order wins.
func enabledPlugins(claudeDir string, sc *scanner) (names []string, paths map[string]string) {
	var settings struct {
		Enabled map[string]bool `json:"enabledPlugins"`
	}
	sp := filepath.Join(claudeDir, "settings.json")
	ip := filepath.Join(claudeDir, "plugins", "installed_plugins.json")
	for _, p := range []string{sp, ip} {
		if st, err := os.Stat(p); err == nil {
			sc.mix(p + "\x00" + strconv.FormatInt(st.ModTime().UnixNano(), 10))
		} else {
			sc.mix(p + "\x00missing")
		}
	}
	if b, err := os.ReadFile(sp); err == nil {
		json.Unmarshal(b, &settings)
	}
	var inst struct {
		Plugins map[string][]struct {
			InstallPath string `json:"installPath"`
		} `json:"plugins"`
	}
	if b, err := os.ReadFile(ip); err != nil || json.Unmarshal(b, &inst) != nil {
		return nil, nil
	}
	keys := make([]string, 0, len(inst.Plugins))
	for k := range inst.Plugins {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	paths = map[string]string{}
	for _, key := range keys {
		list := inst.Plugins[key]
		if !settings.Enabled[key] || len(list) == 0 {
			continue
		}
		name, _, _ := strings.Cut(key, "@")
		path := list[len(list)-1].InstallPath
		if _, dup := paths[name]; dup || !filepath.IsAbs(path) || !commandName.MatchString(name) || len(name) > 64 {
			continue
		}
		paths[name] = path
		names = append(names, name)
	}
	return names, paths
}

// scanCommands lists what a chat running in cwd can use: the built-ins, your skills and commands,
// the project's own, enabled plugins', then synced skills. That order is the priority when the
// list hits the cap; the result is sorted by name. It says nothing about where anything lives.
// claudeDir is Claude Code's own folder: ~/.claude, or CLAUDE_CONFIG_DIR.
func scanCommands(claudeDir, cwd string) []Command {
	sc := &scanner{seen: map[string]bool{}}
	sc.walk(claudeDir, cwd)
	sort.Slice(sc.out, func(i, j int) bool { return sc.out[i].Name < sc.out[j].Name })
	return sc.out
}

func (sc *scanner) walk(claudeDir, cwd string) {
	for _, c := range builtinCommands {
		sc.add(c.Name[1:], c.Desc, c.Source)
	}
	sc.skills(filepath.Join(claudeDir, "skills"), "", "your skill", true)
	sc.commands(filepath.Join(claudeDir, "commands"), "", "your command")
	if cwd != "" && filepath.IsAbs(cwd) {
		sc.skills(filepath.Join(cwd, ".claude", "skills"), "", "project", false)
		sc.commands(filepath.Join(cwd, ".claude", "commands"), "", "project")
	}
	names, paths := enabledPlugins(claudeDir, sc)
	for _, n := range names {
		sc.skills(filepath.Join(paths[n], "skills"), n+":", n, false)
		sc.commands(filepath.Join(paths[n], "commands"), n+":", n)
	}
	synced := filepath.Join(claudeDir, "plugins", "synced")
	if sc.stat(synced) {
		filepath.WalkDir(synced, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return nil
			}
			if p != synced {
				sc.stat(p)
			}
			if d.Name() == "skills" {
				sc.skills(p, "", "synced", false)
				return filepath.SkipDir
			}
			return nil
		})
	}
}

type cmdCacheEntry struct {
	fp   uint64
	cmds []Command
}

var (
	cmdCacheMu sync.Mutex
	cmdCache   = map[string]cmdCacheEntry{}
)

// handleCommands serves GET /api/commands?name=<session>: the slash commands that chat can use.
func (s *server) handleCommands(w http.ResponseWriter, r *http.Request) {
	l, ok := s.liveSessionNamed(r.URL.Query().Get("name"))
	if !ok {
		httpError(w, errors.New("unknown session"), http.StatusNotFound)
		return
	}
	if isQwen(l.Name) { // these are Claude Code's
		writeJSON(w, map[string]any{"commands": []Command{}})
		return
	}
	writeJSON(w, map[string]any{"commands": cachedCommands(filepath.Dir(claudeSettingsPath()), l.Cwd)})
}

// cachedCommands rescans only when a directory it looks in was added, removed or touched.
func cachedCommands(claudeDir, cwd string) []Command {
	key := claudeDir + "\x00" + cwd
	probe := &scanner{seen: map[string]bool{}, probe: true}
	probe.walk(claudeDir, cwd)
	cmdCacheMu.Lock()
	e, hit := cmdCache[key]
	cmdCacheMu.Unlock()
	if hit && e.fp == probe.fp {
		return e.cmds
	}
	cmds := scanCommands(claudeDir, cwd)
	cmdCacheMu.Lock()
	if len(cmdCache) >= 64 {
		cmdCache = map[string]cmdCacheEntry{}
	}
	cmdCache[key] = cmdCacheEntry{probe.fp, cmds}
	cmdCacheMu.Unlock()
	return cmds
}
