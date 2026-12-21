// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/git.go

package main

import (
	"context"
	"fmt"
	"os"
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

// gitCmd is a read-only git command in a repo. A repo's own config can name programs for git to run,
// and tether looks at every repo a session is in, so those are off: the file monitor, the filters
// files go through, checking the signatures of commits, and fetching what a partial clone left out. A
// status or diff also has to leave submodules alone (--ignore-submodules=dirty), as they have a config
// of their own.
// --no-optional-locks: a read must never take the index lock from a git command Claude runs.
func gitCmd(ctx context.Context, dir string, args ...string) *exec.Cmd {
	base := []string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "log.showSignature=false", "-c", "core.quotePath=false", "-C", dir}
	env := append(os.Environ(), "GIT_NO_LAZY_FETCH=1")
	out, _ := exec.CommandContext(ctx, "git", append(base, "config", "--includes", "--show-scope", "--name-only", "-z", "--get-regexp", `^filter\..*\.(clean|smudge|process|required)$`)...).Output() // none is an error too
	set := strings.Split(string(out), "\x00")
	n := 0
	for i := 0; i+1 < len(set); i += 2 {
		if scope := set[i]; scope == "local" || scope == "worktree" { // your own, like Git LFS, are fine
			env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", n, set[i+1]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=", n))
			n++
		}
	}
	cmd := exec.CommandContext(ctx, "git", append(base, args...)...)
	cmd.Env = append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", n))
	return cmd
}

func readGitStatus(dir string) *gitInfo {
	if _, _, ok := gitRoot(dir); !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := gitCmd(ctx, dir, "status", "--porcelain=v2", "--branch", "--ignore-submodules=dirty").Output()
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
