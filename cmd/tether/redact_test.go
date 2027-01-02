// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/redact_test.go

package main

import (
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	// made up, and put together here so that no scanner takes them for real ones
	long := strings.Repeat("aB3dE6gH9", 5)
	for _, c := range []struct{ in, want string }{
		{"key sk-ant-api03-" + long + " here", "key [hidden] here"},
		{"ghp_" + long, hiddenText},
		{"github_pat_" + long, hiddenText},
		{"AKIA" + "ABCDEFGHIJKLMNOP", hiddenText},
		{"xoxb-" + long, hiddenText},
		{"tskey-auth-" + long, hiddenText},
		{"xai-" + long, hiddenText},
		{"eyJhbGciOi." + "eyJzdWIiOi." + long, hiddenText},
		{"Authorization: Bearer " + long, "Authorization: Bearer [hidden]"},
		{"authorization: Basic dXNlcjpwYXNz", "authorization: Basic [hidden]"},
		{"Authorization: abcdef123", "Authorization: [hidden]"},
		{"Authorization: Bearer $TOKEN", "Authorization: Bearer $TOKEN"},
		{"max_tokens=4096, \"input_tokens\": 12345", "max_tokens=4096, \"input_tokens\": 12345"},
		{`curl -H "X-Api-Key: abc123def" https://x.example`, `curl -H "X-Api-Key: [hidden]" https://x.example`},
		{"DB_PASSWORD=hunter2 ./run", "DB_PASSWORD=[hidden] ./run"},
		{`{"client_secret": "s3cr3t", "id": 4}`, `{"client_secret": "[hidden]", "id": 4}`},
		{"password = 'two words'", "password = '[hidden]'"},
		{"mysql --password hunter22 -h db", "mysql --password [hidden] -h db"},
		{"curl -u ann:hunter2 https://x.example", "curl -u ann:[hidden] https://x.example"},
		{"postgres://ann:hunter2@db.example/x", "postgres://ann:[hidden]@db.example/x"},
		{"-----BEGIN OPENSSH PRIVATE KEY-----\n" + long + "\n" + long + "\n-----END OPENSSH PRIVATE KEY-----", "-----BEGIN OPENSSH PRIVATE KEY-----\n[hidden]\n[hidden]\n-----END OPENSSH PRIVATE KEY-----"},
		// what isn't a secret stays
		{"The bearer of bad news has basic authentication in mind", "The bearer of bad news has basic authentication in mind"},
		{"commit 3fa21ccab4de5f60718293a4b5c6d7e8f9012345", "commit 3fa21ccab4de5f60718293a4b5c6d7e8f9012345"},
		{"docker run -u 1000:1000 web", "docker run -u 1000:1000 web"},
		{"I fixed the token check in main.go", "I fixed the token check in main.go"},
		{"see https://x.example/a?b=c", "see https://x.example/a?b=c"},
		{"gh auth login --with-token < file", "gh auth login --with-token < file"},
	} {
		got := redact(c.in)
		if got != c.want {
			t.Errorf("redact(%q) = %q, want %q", c.in, got, c.want)
		}
		if again := redact(got); again != got {
			t.Errorf("twice: %q = %q", got, again)
		}
	}
}

// What is hidden in a command you're asked to allow can't be something it runs.
func TestRedactKeepsCommands(t *testing.T) {
	for _, in := range []string{
		"password=x;rm -rf ~",
		"password=abcd;rm -rf ~",
		"password=abcd&&rm -rf ~",
		"token=abcd|rm -rf ~",
		"TOKEN=$(rm -rf ~) ls",
		`TOKEN="$(rm -rf ~)" ls`,
		"TOKEN=\"`rm -rf ~`\" ls",
		`bash -c "TOKEN='$(rm -rf ~)'"`,
		"curl -u a:b;rm -rf ~",
		"curl --password abcd\nrm -rf ~",
		"curl x://a:b;rm -rf ~;@c",
		"echo -----BEGIN PRIVATE KEY-----\nrm -rf ~\necho -----END PRIVATE KEY-----",
		"echo -----BEGIN PRIVATE KEY-----;rm -rf ~",
		"token=abcd>~/.bashrc;rm -rf ~",
	} {
		if got := redact(in); !strings.Contains(got, "rm -rf ~") {
			t.Errorf("redact(%q) = %q", in, got)
		}
	}
}

func TestTildeHome(t *testing.T) {
	t.Setenv("HOME", "/home/ann")
	for in, want := range map[string]string{
		"/home/ann":                         "~",
		"see /home/ann/dev/x.go.":           "see ~/dev/x.go.",
		"cp /home/ann/a /home/ann/b":        "cp ~/a ~/b",
		"PATH=/home/ann/bin:/home/ann/.bin": "PATH=~/bin:~/.bin",
		"`/home/ann/x`":                     "`~/x`",
		"/home/anna/x":                      "/home/anna/x",
		"/mnt/home/ann/x":                   "/mnt/home/ann/x",
		"/srv/x":                            "/srv/x",
	} {
		if got := tildeHome(in); got != want {
			t.Errorf("tildeHome(%q) = %q, want %q", in, got, want)
		}
	}
	t.Setenv("HOME", "/")
	if got := tildeHome("/etc/hosts"); got != "/etc/hosts" {
		t.Error(got)
	}
}
