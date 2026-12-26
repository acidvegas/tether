// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/icon.go

package main

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// A repo's icon: one in .git (local, never committed), else the best name (see iconRank) in the repo
// root and iconDirs, a wide or tall banner only when there is nothing squarer. The file comes from the repo, so it is checked before it is served:
// a regular file (not a symlink), at most iconMax bytes, whose bytes match its extension, and for
// raster images no larger than iconMaxSide pixels a side.
const (
	iconMax     = 512 << 10
	iconMaxSide = 2048
)

var iconExts = []string{".png", ".svg", ".jpg", ".webp"}

// iconDirs are the folders searched after the root, both in the root and one level down
// (static, app/static, static/icons).
var iconDirs = []string{".screens", ".github", ".assets", "assets", "docs", "static", "public", "web", "www", "icons", "icon", "img", "images", "media", "include"}

// iconNames are the file names taken as an icon, best first. icon-# is a web app icon named by its
// size (icon-512, icon-512x512), largest first; other icon-* files are mostly buttons.
var iconNames = []string{"logo", "icon-#", "icon", "app-icon", "apple-touch-icon", "favicon"}

var (
	iconSized = regexp.MustCompile(`^icon-(\d{1,4})(x\d{1,4})?$`)
	svgBox    = regexp.MustCompile(`<svg[^>]*\sviewBox=["'][-\d.]+[\s,]+[-\d.]+[\s,]+([\d.]+)[\s,]+([\d.]+)`)
)

// iconRank places a file name (without its extension) among a repo's icons, lowest best, with the
// size an icon-# names. Last come x-app-icon, x-logo and a file named after the repo.
func iconRank(stem, repo string) (rank, size int, ok bool) {
	if m := iconSized.FindStringSubmatch(stem); m != nil {
		stem = "icon-#"
		size, _ = strconv.Atoi(m[1])
	}
	if i := slices.Index(iconNames, stem); i >= 0 {
		return i, size, true
	}
	for i, ok := range []bool{strings.HasSuffix(stem, "-app-icon"), strings.HasSuffix(stem, "-logo"), strings.EqualFold(stem, repo)} {
		if ok {
			return len(iconNames) + i, 0, true
		}
	}
	return 0, 0, false
}

var iconTypes = map[string]string{".png": "image/png", ".svg": "image/svg+xml", ".jpg": "image/jpeg", ".webp": "image/webp"}

// iconCache remembers each checked file by size and modification time, so the session list
// can look icons up on every poll without reading them again.
var iconCache = struct {
	sync.Mutex
	m map[string]iconCheck
}{m: map[string]iconCheck{}}

type iconCheck struct {
	size int64
	mod  time.Time
	ok   bool
	wide bool // a banner: over 1.5 times as wide as tall, or the reverse
}

// repoIcon returns the icon file for the git repo holding dir, and a version that changes when
// the file does. ok is false outside a repo or when the repo has no usable icon.
func repoIcon(dir string) (path, version string, ok bool) {
	root, gitDir, found := gitRoot(dir)
	if !found {
		return "", "", false
	}
	p, st := bestIcon(iconFiles(root, gitDir))
	if st == nil {
		p, st = bestIcon(iconFiles(root, iconFolders(root)...))
	}
	if st == nil {
		return "", "", false
	}
	return p, fmt.Sprintf("%x-%x", st.ModTime().UnixNano(), st.Size()), true
}

// bestIcon returns the first usable file in paths, passing over banners unless there is nothing
// else, or a nil info for none.
func bestIcon(paths []string) (path string, info os.FileInfo) {
	for _, p := range paths {
		st, err := os.Lstat(p)
		if err != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.Size() > iconMax {
			continue
		}
		ok, wide := checkIcon(p, st)
		if ok && !wide {
			return p, st
		}
		if ok && info == nil {
			path, info = p, st
		}
	}
	return path, info
}

// iconFolders returns root, then the iconDirs in it, then those one level down.
func iconFolders(root string) []string {
	dirs, deeper := []string{root}, []string{}
	entries, _ := os.ReadDir(root)
	for _, d := range iconDirs {
		dirs = append(dirs, filepath.Join(root, d))
	}
	for _, e := range entries {
		if !e.IsDir() || e.Name() == ".git" || e.Name() == "node_modules" {
			continue
		}
		subs, _ := os.ReadDir(filepath.Join(root, e.Name()))
		for _, sub := range subs {
			if sub.IsDir() && slices.Contains(iconDirs, sub.Name()) {
				deeper = append(deeper, filepath.Join(root, e.Name(), sub.Name()))
			}
		}
	}
	return append(dirs, deeper...)
}

// iconFiles returns the files in dirs named like an icon of the repo at root, best first: by name,
// then size, then the order of dirs, then extension.
func iconFiles(root string, dirs ...string) []string {
	type file struct {
		path                 string
		rank, size, dir, ext int
	}
	var files []file
	for i, dir := range dirs {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			ext := slices.Index(iconExts, filepath.Ext(e.Name()))
			if ext < 0 {
				continue
			}
			if rank, size, ok := iconRank(strings.TrimSuffix(e.Name(), iconExts[ext]), filepath.Base(root)); ok {
				files = append(files, file{filepath.Join(dir, e.Name()), rank, size, i, ext})
			}
		}
	}
	slices.SortStableFunc(files, func(a, b file) int {
		return cmp.Or(a.rank-b.rank, b.size-a.size, a.dir-b.dir, a.ext-b.ext)
	})
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.path
	}
	return paths
}

// gitRoot walks up from dir to the folder holding .git and returns it with the git directory. A
// .git file (a worktree or submodule) names the git directory; a worktree's shared one is used,
// so every worktree of a repo shows the same icon.
func gitRoot(dir string) (root, gitDir string, ok bool) {
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		p := filepath.Join(d, ".git")
		if st, err := os.Lstat(p); err == nil {
			if st.IsDir() {
				return d, p, true
			}
			if st.Mode().IsRegular() && st.Size() < 4096 {
				data, _ := os.ReadFile(p)
				g, found := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
				if !found {
					return "", "", false
				}
				if !filepath.IsAbs(g) {
					g = filepath.Join(d, g)
				}
				if c, err := os.ReadFile(filepath.Join(g, "commondir")); err == nil {
					if c := strings.TrimSpace(string(c)); filepath.IsAbs(c) {
						g = c
					} else {
						g = filepath.Join(g, c)
					}
				}
				return d, filepath.Clean(g), true
			}
			return "", "", false
		}
		if d == filepath.Dir(d) {
			return "", "", false
		}
	}
}

// checkIcon reports whether the file at p (already known to be a small regular file) is a real
// image of the type its name says, and whether it is a banner, using the cache when the file
// hasn't changed.
func checkIcon(p string, st os.FileInfo) (ok, wide bool) {
	iconCache.Lock()
	c, hit := iconCache.m[p]
	iconCache.Unlock()
	if hit && c.size == st.Size() && c.mod.Equal(st.ModTime()) {
		return c.ok, c.wide
	}
	data, err := readIcon(p)
	c = iconCheck{st.Size(), st.ModTime(), err == nil, err == nil && iconWide(filepath.Ext(p), data)}
	iconCache.Lock()
	iconCache.m[p] = c
	iconCache.Unlock()
	return c.ok, c.wide
}

// iconWide reports whether a valid image is a banner. An SVG without a viewBox counts as square.
func iconWide(ext string, data []byte) bool {
	var w, h float64
	switch ext {
	case ".svg":
		if m := svgBox.FindSubmatch(data); m != nil {
			w, _ = strconv.ParseFloat(string(m[1]), 64)
			h, _ = strconv.ParseFloat(string(m[2]), 64)
		}
	case ".webp":
		iw, ih, _ := webpSize(data)
		w, h = float64(iw), float64(ih)
	default:
		cfg, _, _ := image.DecodeConfig(bytes.NewReader(data))
		w, h = float64(cfg.Width), float64(cfg.Height)
	}
	return w > 1.5*h || h > 1.5*w
}

// readIcon reads and checks an icon file without following a symlink, even one swapped in after
// the lookup.
func readIcon(p string) ([]byte, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, iconMax+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > iconMax {
		return nil, fmt.Errorf("icon must be 1 byte to %d KB", iconMax>>10)
	}
	if !iconBytesOK(filepath.Ext(p), data) {
		return nil, fmt.Errorf("not a valid %s image", filepath.Ext(p))
	}
	return data, nil
}

// iconBytesOK checks that data is the image type ext names and, for raster images, that it isn't
// too large once decoded.
func iconBytesOK(ext string, data []byte) bool {
	var w, h int
	switch ext {
	case ".png", ".jpg":
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || format != map[string]string{".png": "png", ".jpg": "jpeg"}[ext] {
			return false
		}
		w, h = cfg.Width, cfg.Height
	case ".webp":
		var ok bool
		if w, h, ok = webpSize(data); !ok {
			return false
		}
	case ".svg":
		s := strings.TrimLeft(strings.TrimPrefix(string(data[:min(len(data), 4096)]), "\ufeff"), " \t\r\n")
		return strings.HasPrefix(s, "<") && strings.Contains(string(data), "<svg")
	default:
		return false
	}
	return w > 0 && h > 0 && w <= iconMaxSide && h <= iconMaxSide
}

// webpSize reads a WebP's dimensions from its first chunk: VP8 (lossy), VP8L (lossless) or VP8X
// (extended).
func webpSize(b []byte) (w, h int, ok bool) {
	if len(b) < 30 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		return 0, 0, false
	}
	switch string(b[12:16]) {
	case "VP8 ":
		if b[23] != 0x9d || b[24] != 0x01 || b[25] != 0x2a {
			return 0, 0, false
		}
		return int(binary.LittleEndian.Uint16(b[26:]) & 0x3fff), int(binary.LittleEndian.Uint16(b[28:]) & 0x3fff), true
	case "VP8L":
		if b[20] != 0x2f {
			return 0, 0, false
		}
		v := binary.LittleEndian.Uint32(b[21:])
		return int(v&0x3fff) + 1, int(v>>14&0x3fff) + 1, true
	case "VP8X":
		return int(uint32(b[24])|uint32(b[25])<<8|uint32(b[26])<<16) + 1, int(uint32(b[27])|uint32(b[28])<<8|uint32(b[29])<<16) + 1, true
	}
	return 0, 0, false
}
