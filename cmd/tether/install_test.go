// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/install_test.go

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRemoveHooks(t *testing.T) {
	const bin = "/home/u/.local/bin/tether"
	parse := func(s string) any {
		var v any
		json.Unmarshal([]byte(s), &v)
		return v
	}
	// taking the hooks out again gives back what was there before they went in
	for name, in := range map[string]string{
		"empty":       "{}",
		"no hooks":    "{\n\t\"model\": \"x\",\n\t\"env\": {\"A\": \"<b> & c\"}\n}\n",
		"other hooks": "{\n  \"hooks\": {\n    \"Stop\": [\n      {\"hooks\": [{\"type\": \"command\", \"command\": \"mine ]}\"}]}\n    ],\n    \"Custom\": []\n  },\n  \"a\": [1, {\"b\": null}]\n}",
	} {
		with, err := addHooks([]byte(in), bin)
		if err != nil {
			t.Fatal(err)
		}
		out, err := removeHooks(with)
		if err != nil || strings.Contains(string(out), bin) || !reflect.DeepEqual(parse(string(out)), parse(in)) {
			t.Errorf("%s: %v\n%s\nwant\n%s", name, err, out, in)
		}
	}
	// only tether's part of a shared entry goes
	in := `{"x": 1.50, "hooks": {"Stop": [{"hooks": [{"command": "a"}, {"command": "tether hook"}, {"command": "b"}]}], "PreToolUse": [{"matcher": "", "hooks": [{"command": "/x/tether hook"}]}, {"hooks": [{"command": "c"}]}]}}`
	want := `{"x": 1.50, "hooks": {"Stop": [{"hooks": [{"command": "a"}, {"command": "b"}]}], "PreToolUse": [ {"hooks": [{"command": "c"}]}]}}`
	if out, err := removeHooks([]byte(in)); err != nil || string(out) != want {
		t.Errorf("shared entry: %v\n%s\nwant\n%s", err, out, want)
	}
	for _, same := range []string{"", "{}", `{"hooks": {"Stop": [{"hooks": [{"command": "mytether-hook"}]}]}}`} {
		if out, err := removeHooks([]byte(same)); err != nil || string(out) != same {
			t.Errorf("%q changed to %q (%v)", same, out, err)
		}
	}
}

func TestServiceFile(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	t.Setenv("SHELL", "/usr/bin/zsh")
	text, err := serviceFile("/home/u/.local/bin/tether", []string{"-listen", "127.0.0.1:3000", "-root", "/home/u/dev"})
	if err != nil || strings.Contains(text, "@") || !strings.Contains(text, "exec /home/u/.local/bin/tether serve -listen 127.0.0.1:3000 -root /home/u/dev") {
		t.Fatalf("service = %v\n%s", err, text)
	}
	if m := listenRe.FindStringSubmatch(text); m == nil || m[1] != "127.0.0.1:3000" {
		t.Fatalf("listen = %v", m)
	}
	if m := listenRe.FindStringSubmatch(`ExecStart=zsh -lic 'exec tether serve -listen unix:$HOME/x.sock'`); m == nil || m[1] != "unix:$HOME/x.sock" {
		t.Fatalf("listen by hand = %v", m)
	}
	if _, err := serviceFile("/home/u/.local/bin/tether", []string{"-root", "/home/u/it's; rm"}); err == nil {
		t.Fatal("took a folder that breaks the quoting")
	}
}

func TestNeedsNoSession(t *testing.T) {
	for args, want := range map[string]bool{
		"": false, "--resume": false, "-c": false, "--model opus": false, "fix the login bug": false,
		"update": true, "mcp list": true, "-p hi": true, "--version": true, "--model opus -p hi": true, "--bg hi": true, "-- -p": false,
	} {
		if got := needsNoSession(strings.Fields(args)); got != want {
			t.Errorf("claude %s: %v, want %v", args, got, want)
		}
	}
	if needsNoSession([]string{"update the docs"}) {
		t.Error("a prompt that starts with a command's name was taken for the command")
	}
}

func TestShellLine(t *testing.T) {
	for _, before := range []string{"", "export A=1\n", "export A=1"} {
		with := addShellLine([]byte(before))
		if !strings.HasSuffix(string(with), "\n"+shellLine+"\n") && string(with) != shellLine+"\n" {
			t.Errorf("%q: got %q", before, with)
		}
		if got := string(removeShellLine(with)); strings.TrimSuffix(got, "\n") != strings.TrimSuffix(before, "\n") {
			t.Errorf("%q came back as %q", before, got)
		}
		if ownClaudeRe.Match(with) {
			t.Error("tether's own line was taken for someone else's")
		}
	}
	for text, want := range map[string]bool{"function claude {\n": true, "  claude() {\n": true, "alias claude='x'\n": true, "# function claude {\n": false, "alias claudex=1\n": false, "function claude-x {\n": true} {
		if ownClaudeRe.MatchString(text) != want {
			t.Errorf("%q: want %v", text, want)
		}
	}
	// the line has to work in both shells: it passes arguments on whole, and does nothing without tether
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "tether"), []byte("#!/bin/sh\nfor a; do echo \"[$a]\"; done\n"), 0o755)
	rc := filepath.Join(t.TempDir(), "rc")
	os.WriteFile(rc, addShellLine(nil), 0o600)
	for _, shell := range []string{"bash", "zsh"} {
		path, err := exec.LookPath(shell)
		if err != nil {
			continue
		}
		cmd := exec.Command(path, "-c", `. "$1" && claude "two words" -c`, "x", rc)
		cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin"}
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != "[claude]\n[two words]\n[-c]\n" {
			t.Errorf("%s: %v %q", shell, err, out)
		}
		cmd = exec.Command(path, "-c", `. "$1"; type claude`, "x", rc)
		cmd.Env = []string{"PATH=" + t.TempDir()}
		if out, _ := cmd.CombinedOutput(); strings.Contains(string(out), "function") && !strings.Contains(string(out), "not found") {
			t.Errorf("%s without tether: %q", shell, out)
		}
	}
}
