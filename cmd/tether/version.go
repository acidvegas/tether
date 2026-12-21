// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/version.go

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// version is the release this build is, bumped with each release tag.
const version = "v1.20.0"

const releasesURL = "https://api.github.com/repos/acidvegas/tether/releases?per_page=30"

// changelogMax is how many releases the changelog lists.
const changelogMax = 25

// Release is a published GitHub release.
type Release struct {
	Tag  string `json:"tag"`
	Name string `json:"name"`
	Body string `json:"body"`
	URL  string `json:"url"`
	Date string `json:"date"`
}

var updates struct {
	sync.Mutex
	list []Release // newer than the running version
	all  []Release
}

// semver parses "v1.2.3" into its numbers; ok is false for anything else.
func semver(tag string) (v [3]int, ok bool) {
	parts := strings.Split(strings.TrimPrefix(tag, "v"), ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

func newer(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

// publishedReleases reads GitHub's list without drafts and prereleases, newest first as GitHub has it.
func publishedReleases(data []byte) ([]Release, error) {
	var all []struct {
		Tag        string `json:"tag_name"`
		Name       string `json:"name"`
		Body       string `json:"body"`
		URL        string `json:"html_url"`
		Date       string `json:"published_at"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, err
	}
	out := []Release{}
	for _, r := range all {
		if _, ok := semver(r.Tag); !ok || r.Draft || r.Prerelease {
			continue
		}
		out = append(out, Release{Tag: r.Tag, Name: r.Name, Body: r.Body, URL: r.URL, Date: r.Date})
	}
	return out, nil
}

// newerReleases keeps the published releases newer than current, newest first.
func newerReleases(data []byte, current string) ([]Release, error) {
	all, err := publishedReleases(data)
	cur, _ := semver(current)
	return slices.DeleteFunc(all, func(r Release) bool {
		v, _ := semver(r.Tag)
		return !newer(v, cur)
	}), err
}

// checkUpdates asks GitHub for newer releases at start and every 6 hours until ctx ends.
// A failed check keeps the last answer.
func checkUpdates(ctx context.Context) {
	client := &http.Client{Timeout: 10 * time.Second}
	for {
		if req, err := http.NewRequestWithContext(ctx, "GET", releasesURL, nil); err == nil {
			req.Header.Set("User-Agent", pushUA)
			req.Header.Set("Accept", "application/vnd.github+json")
			if res, err := client.Do(req); err == nil {
				data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
				res.Body.Close()
				if err == nil && res.StatusCode == http.StatusOK {
					if list, err := newerReleases(data, version); err == nil {
						updates.Lock()
						updates.list = list
						updates.all, _ = publishedReleases(data)
						updates.Unlock()
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(6 * time.Hour):
		}
	}
}

func availableUpdates() []Release {
	updates.Lock()
	defer updates.Unlock()
	return updates.list
}

// changelog is the last releases, installed or not. Empty until GitHub has answered once.
func changelog() []Release {
	updates.Lock()
	defer updates.Unlock()
	return append([]Release{}, updates.all[:min(len(updates.all), changelogMax)]...)
}
