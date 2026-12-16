// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/files.go

package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The file browser of a session: the repo it runs in, or only its own folder outside one. It reads
// and never writes. os.Root keeps every path inside that folder, symlinks included.

const (
	filesListMax = 3000    // entries of one folder sent to the page
	fileTextMax  = 1 << 20 // bytes of a text file shown
	changesMax   = 500     // changed files listed
	diffLinesMax = 6000    // lines of one file's diff
	findWalkMax  = 50000   // files looked through by name
	findShow     = 100     // matches sent
	findKeep     = 10 * time.Second
	filesGitTime = 5 * time.Second
)

// imageFiles are the types the page can draw. Anything else is only ever sent as a download, so a
// file can't run as a page of tether's own.
var imageFiles = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
	".avif": "image/avif", ".bmp": "image/bmp", ".ico": "image/x-icon", ".svg": "image/svg+xml"}

type fileEntry struct {
	Name    string    `json:"name"`
	Dir     bool      `json:"dir,omitempty"`
	Size    int64     `json:"size,omitempty"`
	Mod     time.Time `json:"mod"`
	Hidden  bool      `json:"hidden,omitempty"`  // a dotfile, or ignored by git
	Outside bool      `json:"outside,omitempty"` // a symlink that leads out, or nowhere
}

// fileChange is one uncommitted change. Kind is M, A, D, R or U (conflict).
type fileChange struct {
	Path string `json:"path"`
	Old  string `json:"old,omitempty"` // where a renamed file was
	Kind string `json:"kind"`
	Add  int    `json:"add,omitempty"`
	Del  int    `json:"del,omitempty"`
}

// sessionFiles is the folder a session's files can be browsed in.
type sessionFiles struct {
	*os.Root
	dir   string // the repo, or the session's folder outside one
	start string // the session's folder inside dir, "." when it's the same
	repo  bool
}

func openSessionFiles(cwd string) (*sessionFiles, error) {
	dir, _, repo := gitRoot(cwd)
	if !repo {
		dir = filepath.Clean(cwd)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errors.New("the session's folder can't be opened")
	}
	start, err := filepath.Rel(dir, cwd)
	if err != nil {
		start = "."
	}
	return &sessionFiles{root, dir, start, repo}, nil
}

// rel turns a path from the page, absolute or inside the folder, into one inside it.
func (f *sessionFiles) rel(path string) (string, error) {
	if filepath.IsAbs(path) {
		r, err := filepath.Rel(f.dir, path)
		if err != nil {
			return "", errOutside
		}
		path = r
	}
	path = filepath.Clean(path)
	if !filepath.IsLocal(path) {
		return "", errOutside
	}
	return path, nil
}

var errOutside = errors.New("that's outside this session's folder")

// git runs a read-only git command in the repo. A repo's own config can name programs for git to
// run, so the ones a status or diff would start are off (see readGitStatus).
func (f *sessionFiles) git(stdin string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), filesGitTime)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.quotePath=false", "-C", f.dir}, args...)...)
	cmd.Stdin = strings.NewReader(stdin)
	return cmd.Output()
}

// list reads one folder: folders first, then by name. Hidden entries are left out unless all is
// set, and counted.
func (f *sessionFiles) list(path string, all bool) (entries []fileEntry, hidden, more int, err error) {
	d, err := f.Open(path)
	if err != nil {
		return nil, 0, 0, err
	}
	defer d.Close()
	found, err := d.ReadDir(-1)
	if err != nil {
		return nil, 0, 0, err
	}
	ignored := map[string]bool{}
	if f.repo && len(found) > 0 {
		var names strings.Builder
		for _, e := range found {
			names.WriteString(filepath.Join(path, e.Name()) + "\x00")
		}
		out, _ := f.git(names.String(), "check-ignore", "-z", "--stdin") // no match is an error too
		for name := range strings.SplitSeq(string(out), "\x00") {
			ignored[filepath.Base(name)] = true
		}
	}
	entries = []fileEntry{}
	for _, e := range found {
		en := fileEntry{Name: e.Name(), Dir: e.IsDir(), Hidden: strings.HasPrefix(e.Name(), ".") || ignored[e.Name()]}
		if en.Hidden && !all {
			hidden++
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue // deleted meanwhile
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			if to, err := f.Stat(filepath.Join(path, e.Name())); err != nil {
				en.Outside = true
			} else {
				info, en.Dir = to, to.IsDir()
			}
		}
		en.Mod = info.ModTime()
		if !en.Dir {
			en.Size = info.Size()
		}
		entries = append(entries, en)
	}
	slices.SortFunc(entries, func(a, b fileEntry) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.Name, b.Name))
	})
	if len(entries) > filesListMax {
		more = len(entries) - filesListMax
		entries = entries[:filesListMax]
	}
	return entries, hidden, more, nil
}

// changes lists what isn't committed, with the lines added and removed.
func (f *sessionFiles) changes() []fileChange {
	list := []fileChange{}
	if !f.repo {
		return list
	}
	out, err := f.git("", "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return list
	}
	fields := strings.Split(string(out), "\x00")
	for i := 0; i < len(fields) && len(list) < changesMax; i++ {
		if len(fields[i]) < 4 {
			continue
		}
		xy, c := fields[i][:2], fileChange{Path: fields[i][3:]}
		switch {
		case strings.Contains(xy, "U") || xy == "AA" || xy == "DD":
			c.Kind = "U"
		case strings.ContainsAny(xy, "RC"):
			c.Kind = "R"
			if i++; i < len(fields) { // where it was comes next
				c.Old = fields[i]
			}
		case strings.Contains(xy, "D"):
			c.Kind = "D"
		case xy == "??" || strings.Contains(xy, "A"):
			c.Kind = "A"
		default:
			c.Kind = "M"
		}
		list = append(list, c)
	}
	if out, err = f.git("", "diff", "HEAD", "--numstat", "-z", "--no-renames", "--no-ext-diff", "--no-textconv"); err == nil {
		counts := map[string][2]int{}
		for line := range strings.SplitSeq(string(out), "\x00") {
			if p := strings.SplitN(line, "\t", 3); len(p) == 3 {
				add, _ := strconv.Atoi(p[0])
				del, _ := strconv.Atoi(p[1])
				counts[p[2]] = [2]int{add, del}
			}
		}
		for i := range list {
			list[i].Add, list[i].Del = counts[list[i].Path][0], counts[list[i].Path][1]
		}
	}
	return list
}

var hunkRe = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

// diff is one file's uncommitted change. A file git doesn't know yet is all new lines.
func (f *sessionFiles) diff(path string) (hunks []Hunk, cut bool) {
	if !f.repo {
		return nil, false
	}
	args := []string{"diff", "HEAD", "-M", "--no-color", "--no-ext-diff", "--no-textconv", "--"}
	for _, c := range f.changes() {
		if c.Path == path && c.Old != "" {
			args = append(args, ":(literal)"+c.Old)
		}
	}
	out, err := f.git("", append(args, ":(literal)"+path)...)
	if err != nil || len(out) == 0 {
		if tracked, err := f.git("", "ls-files", "--error-unmatch", "--", ":(literal)"+path); err == nil && len(tracked) > 0 {
			if _, err := f.git("", "rev-parse", "--verify", "-q", "HEAD"); err == nil {
				return nil, false // nothing changed
			}
		}
		text, kind, _, err := f.text(path)
		if err != nil || kind != "text" || text == "" {
			return nil, false
		}
		h := Hunk{NewStart: 1}
		for line := range strings.Lines(text) {
			if len(h.Lines) == diffLinesMax {
				return []Hunk{h}, true
			}
			h.Lines = append(h.Lines, "+"+strings.TrimRight(line, "\r\n"))
		}
		return []Hunk{h}, false
	}
	n := 0
	for line := range strings.Lines(strings.ToValidUTF8(string(out), "�")) {
		line = strings.TrimRight(line, "\r\n")
		if m := hunkRe.FindStringSubmatch(line); m != nil {
			from, _ := strconv.Atoi(m[1])
			to, _ := strconv.Atoi(m[2])
			hunks = append(hunks, Hunk{OldStart: from, NewStart: to})
			continue
		}
		if len(hunks) == 0 || line == "" || !strings.ContainsRune(" +-", rune(line[0])) {
			if strings.HasPrefix(line, "diff --git ") && len(hunks) > 0 {
				break // a rename git split in two: the new file is first
			}
			continue // the header, or "\ No newline at end of file"
		}
		if n++; n > diffLinesMax {
			return hunks, true
		}
		h := &hunks[len(hunks)-1]
		h.Lines = append(h.Lines, line)
	}
	return hunks, false
}

// openRegular opens a plain file. Anything else, like a pipe, could block or never end.
func (f *sessionFiles) openRegular(path string) (*os.File, os.FileInfo, error) {
	info, err := f.Stat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errors.New("that isn't a file")
	}
	file, err := f.Open(path)
	return file, info, err
}

// text reads the start of a file: kind is "text", "image" or "binary".
func (f *sessionFiles) text(path string) (text, kind string, info os.FileInfo, err error) {
	file, info, err := f.openRegular(path)
	if err != nil {
		return "", "", nil, err
	}
	defer file.Close()
	ext := strings.ToLower(filepath.Ext(path))
	if imageFiles[ext] != "" && ext != ".svg" {
		return "", "image", info, nil
	}
	data, err := io.ReadAll(io.LimitReader(file, fileTextMax))
	if err != nil {
		return "", "", nil, err
	}
	if bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 {
		return "", "binary", info, nil
	}
	if ext == ".svg" {
		return strings.ToValidUTF8(string(data), "�"), "image", info, nil
	}
	return strings.ToValidUTF8(string(data), "�"), "text", info, nil
}

var findCache = struct {
	sync.Mutex
	key   string
	at    time.Time
	files []string
}{}

// names lists every file, for finding one by name: without hidden ones unless all is set.
func (f *sessionFiles) names(all bool) []string {
	key := f.dir + "\x00" + strconv.FormatBool(all)
	findCache.Lock()
	defer findCache.Unlock()
	if findCache.key == key && time.Since(findCache.at) < findKeep {
		return findCache.files
	}
	var files []string
	dotted := func(p string) bool { return strings.HasPrefix(p, ".") || strings.Contains(p, "/.") }
	if out, err := f.git("", "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--deduplicate"); f.repo && err == nil && !all {
		for p := range strings.SplitSeq(string(out), "\x00") {
			if p != "" && !dotted(p) && len(files) < findWalkMax {
				files = append(files, p)
			}
		}
	} else {
		fs.WalkDir(f.FS(), ".", func(p string, d fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return nil // unreadable: the rest still counts
			case len(files) >= findWalkMax:
				return fs.SkipAll
			case d.IsDir() && p != "." && (d.Name() == ".git" || !all && dotted(p)):
				return fs.SkipDir
			case !d.IsDir() && (all || !dotted(p)):
				files = append(files, p)
			}
			return nil
		})
	}
	findCache.key, findCache.at, findCache.files = key, time.Now(), files
	return files
}

// findFiles picks the paths with every word of query in them, the best first: words in the file's own
// name count before ones in its folders, then shorter paths.
func findFiles(files []string, query string) []string {
	words := strings.Fields(strings.ToLower(query))
	type match struct {
		path string
		rank int
	}
	var found []match
	for _, p := range files {
		low := strings.ToLower(p)
		base, rank := low[strings.LastIndexByte(low, '/')+1:], 0
		for _, w := range words {
			switch {
			case strings.HasPrefix(base, w):
			case strings.Contains(base, w):
				rank++
			case strings.Contains(low, w):
				rank += 3
			default:
				rank = -1
			}
			if rank < 0 {
				break
			}
		}
		if rank >= 0 && len(words) > 0 {
			found = append(found, match{p, rank})
		}
	}
	slices.SortFunc(found, func(a, b match) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(len(a.path), len(b.path)), cmp.Compare(a.path, b.path))
	})
	paths := []string{}
	for _, m := range found[:min(len(found), findShow)] {
		paths = append(paths, m.path)
	}
	return paths
}

// withFiles opens the files of the session a request names and the path it asks for.
func (s *server) withFiles(handle func(w http.ResponseWriter, r *http.Request, f *sessionFiles, path string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l, ok := s.liveSessionNamed(r.URL.Query().Get("name"))
		if !ok {
			httpError(w, errors.New("unknown session"), http.StatusNotFound)
			return
		}
		f, err := openSessionFiles(l.Cwd)
		if err != nil {
			httpError(w, err, http.StatusNotFound)
			return
		}
		defer f.Close()
		path := f.start
		if r.URL.Query().Has("path") {
			if path, err = f.rel(r.URL.Query().Get("path")); err != nil {
				httpError(w, err, http.StatusForbidden)
				return
			}
		}
		handle(w, r, f, path)
	}
}

// fileError answers a path that can't be read, without the server's own wording.
func fileError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		httpError(w, errors.New("that file is gone"), http.StatusNotFound)
	case errors.Is(err, fs.ErrPermission):
		httpError(w, errors.New("tether isn't allowed to read that"), http.StatusForbidden)
	case strings.Contains(err.Error(), "escapes"): // os.Root: a symlink that leads out
		httpError(w, errOutside, http.StatusForbidden)
	default:
		httpError(w, err, http.StatusBadRequest)
	}
}

// handleFiles returns a folder's entries, or says the path is a file.
func handleFiles(w http.ResponseWriter, r *http.Request, f *sessionFiles, path string) {
	info, err := f.Stat(path)
	if err != nil {
		fileError(w, err)
		return
	}
	resp := map[string]any{"root": filepath.Base(f.dir), "repo": f.repo, "path": slashRel(path), "abs": filepath.Join(f.dir, path), "start": slashRel(f.start)}
	if !info.IsDir() {
		resp["file"] = true
		writeJSON(w, resp)
		return
	}
	entries, hidden, more, err := f.list(path, r.URL.Query().Get("all") == "1")
	if err != nil {
		fileError(w, err)
		return
	}
	resp["entries"], resp["hidden"], resp["more"] = entries, hidden, more
	writeJSON(w, resp)
}

// slashRel is a path as the page has it: "" for the folder itself.
func slashRel(path string) string {
	if path == "." {
		return ""
	}
	return filepath.ToSlash(path)
}

func handleFileChanges(w http.ResponseWriter, r *http.Request, f *sessionFiles, _ string) {
	writeJSON(w, map[string]any{"changes": f.changes()})
}

func handleFileFind(w http.ResponseWriter, r *http.Request, f *sessionFiles, _ string) {
	writeJSON(w, map[string]any{"files": findFiles(f.names(r.URL.Query().Get("all") == "1"), r.URL.Query().Get("q"))})
}

// handleFile returns a file's text and what it is. An SVG has both: it's drawn, and its source can be read.
func handleFile(w http.ResponseWriter, r *http.Request, f *sessionFiles, path string) {
	text, kind, info, err := f.text(path)
	if err != nil {
		fileError(w, err)
		return
	}
	writeJSON(w, map[string]any{"path": slashRel(path), "abs": filepath.Join(f.dir, path), "kind": kind, "text": text, "cut": kind != "binary" && info.Size() > fileTextMax && text != "",
		"size": info.Size(), "mod": info.ModTime(), "lang": langForPath(path)})
}

func handleFileDiff(w http.ResponseWriter, r *http.Request, f *sessionFiles, path string) {
	hunks, cut := f.diff(path)
	writeJSON(w, map[string]any{"path": slashRel(path), "abs": filepath.Join(f.dir, path), "hunks": hunks, "cut": cut, "lang": langForPath(path)})
}

// handleFileRaw sends a file itself: an image to draw, or with dl=1 and for any other type a download.
func handleFileRaw(w http.ResponseWriter, r *http.Request, f *sessionFiles, path string) {
	file, info, err := f.openRegular(path)
	if err != nil {
		fileError(w, err)
		return
	}
	defer file.Close()
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox") // an SVG can carry scripts
	if t := imageFiles[strings.ToLower(filepath.Ext(path))]; t != "" && r.URL.Query().Get("dl") != "1" {
		h.Set("Content-Type", t)
	} else {
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", cmp.Or(mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(path)}), "attachment"))
	}
	http.ServeContent(w, r, "", info.ModTime(), file)
}

// linkFiles keeps the file of a tool call only when the session's file browser can open it, as a path
// inside its folder.
func linkFiles(events []ChatEvent, cwd string) {
	var f *sessionFiles
	for i, e := range events {
		if e.File == "" {
			continue
		}
		if f == nil {
			var err error
			if f, err = openSessionFiles(cwd); err != nil {
				f = &sessionFiles{dir: "\x00"} // nothing is inside it
			} else {
				defer f.Close()
			}
		}
		path, err := f.rel(e.File)
		if err != nil || path == "." {
			path = ""
		}
		events[i].File = filepath.ToSlash(path)
	}
}
