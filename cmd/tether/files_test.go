// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/files_test.go

package main

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// testTree makes a repo with a session in its app folder, and a secret beside the repo.
func testTree(t *testing.T) (dir string, f *sessionFiles) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	top := t.TempDir()
	dir = filepath.Join(top, "repo")
	write := func(path, text string) {
		p := filepath.Join(top, path)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	write("secret.txt", "outside")
	write("repo/.gitignore", "build/\n*.log\n")
	write("repo/app/main.go", "package main\n\nfunc main() {}\n")
	write("repo/app/old name.txt", "one\ntwo\nthree\nfour\nfive\n")
	write("repo/gone.txt", "bye\n")
	write("repo/README.md", "# hi\n")
	git("init", "-q")
	git("add", ".")
	git("commit", "-qm", "x")
	write("repo/app/main.go", "package main\n\nfunc main() { run() }\n")
	write("repo/app/new été.txt", "a\nb\n")
	write("repo/build/out.bin", "a\x00b")
	write("repo/x.log", "log")
	write("repo/.env", "KEY=1")
	git("mv", "app/old name.txt", "app/renamed.txt")
	os.Remove(filepath.Join(dir, "gone.txt"))
	os.Symlink("../secret.txt", filepath.Join(dir, "leak"))
	os.Symlink("..", filepath.Join(dir, "up"))
	os.Symlink("app/main.go", filepath.Join(dir, "inside"))
	f, err := openSessionFiles(filepath.Join(dir, "app"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return dir, f
}

func TestFilesStayInside(t *testing.T) {
	dir, f := testTree(t)
	if f.dir != dir || f.start != "app" || !f.repo {
		t.Fatalf("browses %s from %s, repo %v", f.dir, f.start, f.repo)
	}
	for _, p := range []string{"..", "../secret.txt", "app/../../secret.txt", "/etc/passwd", filepath.Dir(dir) + "/secret.txt", dir + "-other/x"} {
		if got, err := f.rel(p); err == nil {
			t.Errorf("rel(%q) = %q", p, got)
		}
	}
	if got, err := f.rel(dir + "/app/main.go"); err != nil || got != filepath.Join("app", "main.go") {
		t.Errorf("an absolute path inside: %q, %v", got, err)
	}
	for _, p := range []string{"leak", "up/secret.txt"} {
		if text, _, _, err := f.text(p); err == nil {
			t.Errorf("read %s through a symlink: %q", p, text)
		}
		w := httptest.NewRecorder()
		handleFileRaw(w, httptest.NewRequest("GET", "/", nil), f, p)
		if w.Code == 200 || strings.Contains(w.Body.String(), "outside\n") {
			t.Errorf("downloaded %s through a symlink: %d", p, w.Code)
		}
		if h, _ := f.diff(p); h != nil && strings.Contains(strings.Join(h[0].Lines, ""), "outside") {
			t.Errorf("diffed %s through a symlink", p)
		}
	}
	if _, _, _, err := f.list("up", true); err == nil {
		t.Error("listed the folder above through a symlink")
	}
	if text, _, _, err := f.text("inside"); err != nil || !strings.HasPrefix(text, "package main") {
		t.Errorf("a symlink that stays inside: %q, %v", text, err)
	}
	syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600)
	if _, _, _, err := f.text("pipe"); err == nil { // opening it would hang
		t.Error("opened a pipe")
	}

	// outside a repo, only the session's own folder
	plain := t.TempDir()
	os.MkdirAll(filepath.Join(plain, "sub"), 0o755)
	os.WriteFile(filepath.Join(plain, "above.txt"), nil, 0o644)
	p, err := openSessionFiles(filepath.Join(plain, "sub"))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := p.rel("../above.txt"); err == nil || p.repo || p.start != "." {
		t.Errorf("a folder outside a repo can be left (repo %v, start %s)", p.repo, p.start)
	}
}

func TestFilesList(t *testing.T) {
	_, f := testTree(t)
	names := func(path string, all bool) (string, int) {
		list, hidden, _, err := f.list(path, all)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range list {
			n := e.Name
			if e.Dir {
				n += "/"
			}
			if e.Hidden {
				n += "~"
			}
			if e.Outside {
				n += "!"
			}
			out = append(out, n)
		}
		return strings.Join(out, " "), hidden
	}
	if got, hidden := names(".", false); got != "app/ inside leak! README.md up!" || hidden != 5 {
		t.Errorf("list = %q, %d hidden", got, hidden)
	}
	if got, hidden := names(".", true); got != ".git/~ app/ build/~ .env~ .gitignore~ inside leak! README.md up! x.log~" || hidden != 0 {
		t.Errorf("list all = %q, %d hidden", got, hidden)
	}
}

func TestFileChanges(t *testing.T) {
	_, f := testTree(t)
	got := map[string]fileChange{}
	for _, c := range f.changes() {
		got[c.Path] = c
	}
	if c := got["app/main.go"]; c.Kind != "M" || c.Add != 1 || c.Del != 1 {
		t.Errorf("modified: %+v", c)
	}
	if got["app/new été.txt"].Kind != "A" || got["gone.txt"].Kind != "D" || got["app/renamed.txt"].Kind != "R" || got["app/renamed.txt"].Old != "app/old name.txt" {
		t.Errorf("changes = %+v", got)
	}
	if _, ok := got["x.log"]; ok {
		t.Error("an ignored file counts as changed")
	}
	lines := func(path string) string {
		hunks, _ := f.diff(path)
		var out []string
		for _, h := range hunks {
			out = append(out, h.Lines...)
		}
		return strings.Join(out, "|")
	}
	for path, want := range map[string]string{
		"app/main.go":     " package main| |-func main() {}|+func main() { run() }",
		"app/new été.txt": "+a|+b",
		"gone.txt":        "-bye",
		"README.md":       "",
	} {
		if got := lines(path); got != want {
			t.Errorf("diff %s = %q, want %q", path, got, want)
		}
	}
}

func TestFileKinds(t *testing.T) {
	dir, f := testTree(t)
	os.WriteFile(filepath.Join(dir, "a.svg"), []byte("<svg><script>alert(1)</script></svg>"), 0o644)
	os.WriteFile(filepath.Join(dir, "p.html"), []byte("<script>alert(1)</script>"), 0o644)
	os.WriteFile(filepath.Join(dir, "big.txt"), []byte(strings.Repeat("x", fileTextMax+5)), 0o644)
	for path, want := range map[string]string{"app/main.go": "text", "build/out.bin": "binary", "a.svg": "image", "big.txt": "text"} {
		if _, kind, _, err := f.text(path); kind != want || err != nil {
			t.Errorf("%s is %q, %v, want %s", path, kind, err, want)
		}
	}
	raw := func(path, query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handleFileRaw(w, httptest.NewRequest("GET", "/?"+query, nil), f, path)
		return w
	}
	if w := raw("a.svg", ""); w.Header().Get("Content-Type") != "image/svg+xml" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("an SVG isn't sandboxed: %v", w.Header())
	}
	if w := raw("p.html", ""); w.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
		t.Errorf("HTML is served as a page: %v", w.Header())
	}
	if w := raw("app/new été.txt", "dl=1"); w.Body.String() != "a\nb\n" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
		t.Errorf("download: %v", w.Header())
	}
}

func TestFindFiles(t *testing.T) {
	files := []string{"docs/main.md", "cmd/app/main.go", "main/other.txt", "cmd/domain.go", "README.md"}
	if got := findFiles(files, "main"); !slices.Equal(got, []string{"docs/main.md", "cmd/app/main.go", "cmd/domain.go", "main/other.txt"}) {
		t.Errorf("main: %v", got)
	}
	if got := findFiles(files, "cmd MAIN.go"); !slices.Equal(got, []string{"cmd/app/main.go", "cmd/domain.go"}) {
		t.Errorf("two words: %v", got)
	}
	if got := findFiles(files, " "); len(got) != 0 {
		t.Errorf("nothing asked: %v", got)
	}
	_, f := testTree(t)
	if got := f.names(false); slices.Contains(got, ".env") || slices.Contains(got, "x.log") || !slices.Contains(got, "app/new été.txt") {
		t.Errorf("names = %v", got)
	}
	if got := f.names(true); !slices.Contains(got, ".env") || !slices.Contains(got, "build/out.bin") || slices.ContainsFunc(got, func(p string) bool { return strings.HasPrefix(p, ".git/") }) {
		t.Errorf("all names = %v", got)
	}
}

func TestLinkFiles(t *testing.T) {
	dir, _ := testTree(t)
	events := []ChatEvent{{K: "text"}, {K: "tool", File: dir + "/app/main.go"}, {K: "tool", File: "/etc/passwd"}, {K: "tool", File: dir + "/README.md"}}
	linkFiles(events, filepath.Join(dir, "app"))
	if events[1].File != "app/main.go" || events[2].File != "" || events[3].File != "README.md" {
		t.Errorf("files = %q %q %q", events[1].File, events[2].File, events[3].File)
	}
}
