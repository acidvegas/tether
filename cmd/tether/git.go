// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/git.go

package main

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// projectName is what a session's folder is called: its git repo's folder, so a session started
// in a subfolder still shows the repo, or the folder itself outside a repo.
func projectName(dir string) string {
	if root, _, ok := gitRoot(dir); ok {
		dir = root
	}
	return filepath.Base(dir)
}

// gitInfo is a repo's state the way a shell prompt shows it: "main ✱ ↑2".
type gitInfo struct {
	Branch string `json:"branch"`
	Dirty  bool   `json:"dirty"` // uncommitted changes, or files git doesn't track yet
	Ahead  int    `json:"ahead"`
	Behind int    `json:"behind"`
}

var gitCache = struct {
	sync.Mutex
	m map[string]gitCached
}{m: map[string]gitCached{}}

type gitCached struct {
	at   time.Time
	info *gitInfo
}

// gitStatus returns the git state of the repo holding dir, or nil outside a repo. The chat polls
// often, so an answer is kept for a few seconds.
func gitStatus(dir string) *gitInfo {
	gitCache.Lock()
	c, ok := gitCache.m[dir]
	gitCache.Unlock()
	if ok && time.Since(c.at) < 5*time.Second {
		return c.info
	}
	info := readGitStatus(dir)
	gitCache.Lock()
	if len(gitCache.m) > 200 {
		clear(gitCache.m)
	}
	gitCache.m[dir] = gitCached{time.Now(), info}
	gitCache.Unlock()
	return info
}

func readGitStatus(dir string) *gitInfo {
	if _, _, ok := gitRoot(dir); !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// --no-optional-locks: a read must never take the index lock from a git command Claude runs.
	// core.fsmonitor off: a repo's own config can name a program for git status to run, and tether
	// runs this on its own, for every repo a session is in.
	out, err := exec.CommandContext(ctx, "git", "--no-optional-locks", "-c", "core.fsmonitor=false", "-C", dir, "status", "--porcelain=v2", "--branch").Output()
	if err != nil {
		return nil
	}
	return parseGitStatus(string(out))
}

func parseGitStatus(out string) *gitInfo {
	g := &gitInfo{}
	oid := ""
	for line := range strings.Lines(out) {
		line = strings.TrimRight(line, "\n")
		switch {
		case strings.HasPrefix(line, "# branch.oid "):
			oid = strings.TrimPrefix(line, "# branch.oid ")
		case strings.HasPrefix(line, "# branch.head "):
			g.Branch = strings.TrimPrefix(line, "# branch.head ")
		case strings.HasPrefix(line, "# branch.ab "):
			f := strings.Fields(strings.TrimPrefix(line, "# branch.ab "))
			if len(f) == 2 {
				g.Ahead, _ = strconv.Atoi(strings.TrimPrefix(f[0], "+"))
				g.Behind, _ = strconv.Atoi(strings.TrimPrefix(f[1], "-"))
			}
		case line != "" && !strings.HasPrefix(line, "#"):
			g.Dirty = true
		}
	}
	if g.Branch == "(detached)" && len(oid) >= 7 {
		g.Branch = oid[:7] // like a prompt shows a detached head
	}
	return g
}
