// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/update.go

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// `tether update` and the Update button put the newest release in place of this binary: downloaded
// from GitHub, checked against the release's SHA256SUMS, and tried before it replaces anything.

var releaseFiles = "https://github.com/acidvegas/tether/releases/download/" // a variable for the tests

const updateMax = 100 << 20 // bytes of a download at most

var updateMu sync.Mutex

func download(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", pushUA)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, res.Status)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, updateMax+1))
	if err == nil && len(data) > updateMax {
		err = fmt.Errorf("%s is too big", url)
	}
	return data, err
}

// updateTo downloads release tag and replaces the binary at bin with it. Nothing changes unless the
// download is whole and runs.
func updateTo(ctx context.Context, tag, bin string) error {
	if _, ok := semver(tag); !ok {
		return fmt.Errorf("%q isn't a release", tag)
	}
	name := "tether-" + runtime.GOOS + "-" + runtime.GOARCH
	sums, err := download(ctx, releaseFiles+tag+"/SHA256SUMS")
	if err != nil {
		return err
	}
	want := ""
	for line := range strings.Lines(string(sums)) {
		if f := strings.Fields(line); len(f) == 2 && strings.TrimPrefix(f[1], "*") == name {
			want = f[0]
		}
	}
	if want == "" {
		return fmt.Errorf("%s has no download for %s on %s", tag, runtime.GOOS, runtime.GOARCH)
	}
	data, err := download(ctx, releaseFiles+tag+"/"+name)
	if err != nil {
		return err
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != want {
		return errors.New("the download doesn't match its checksum: nothing was changed")
	}
	tmp, err := os.CreateTemp(filepath.Dir(bin), ".tether-update-") // beside it, so it can be moved in place
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Chmod(0o755), tmp.Close()); err != nil {
		return err
	}
	if out, err := exec.CommandContext(ctx, tmp.Name(), "version").Output(); err != nil || strings.TrimSpace(string(out)) != tag {
		return fmt.Errorf("the downloaded tether doesn't run here (%v): nothing was changed", err)
	}
	return os.Rename(tmp.Name(), bin)
}

// ownBinary is the file this process was started from.
func ownBinary() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(self)
}

func cmdUpdate(args []string) error {
	if len(args) > 0 {
		return errors.New("usage: tether update")
	}
	bin, err := ownBinary()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	data, err := download(ctx, releasesURL)
	if err != nil {
		return fmt.Errorf("can't ask GitHub for the newest version: %w", err)
	}
	list, err := newerReleases(data, version)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Printf("%s is the newest version.\n", version)
		return nil
	}
	fmt.Printf("Updating from %s to %s…\n", version, list[0].Tag)
	if err := updateTo(ctx, list[0].Tag, bin); err != nil {
		return err
	}
	service := servicePath()
	if _, err := os.Stat(service); err != nil || bin != installedBin() {
		fmt.Println("Done. Restart tether serve to use it. Your sessions keep running.")
		return nil
	}
	if err := startService(service, true); err != nil {
		return fmt.Errorf("updated, but the service didn't restart: %w", err)
	}
	fmt.Println("Done, and the web UI is running it. Your sessions keep running.")
	return nil
}

// handleUpdate updates to the newest release and restarts the web UI with it.
func (s *server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	if !updateMu.TryLock() {
		httpError(w, errors.New("already updating"), http.StatusConflict)
		return
	}
	defer updateMu.Unlock()
	list := availableUpdates()
	if len(list) == 0 {
		httpError(w, errors.New("this is the newest version"), http.StatusConflict)
		return
	}
	ctx, cancel := context.WithTimeout(s.root, 5*time.Minute) // not the request's: a phone that drops off shouldn't stop it
	defer cancel()
	if err := updateTo(ctx, list[0].Tag, s.bin); err != nil {
		log.Printf("update to %s failed: %v", list[0].Tag, err)
		httpError(w, err, http.StatusBadGateway)
		return
	}
	log.Printf("updated to %s, restarting", list[0].Tag)
	writeJSON(w, map[string]string{"tag": list[0].Tag})
	time.AfterFunc(time.Second, s.restart) // the answer goes out first
}
