// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/redact.go

package main

import (
	"os"
	"regexp"
	"strings"
)

// What leaves for the glasses goes through Even's app, so passwords and keys are taken out first. This
// knows the usual shapes of them and can't know all: it makes an accident less likely, no more than that.

const hiddenText = "[hidden]"

// A value ends where a shell would end the word or run something. That way the hidden part of a command
// you're asked to allow is never a command itself.
const (
	secretBare  = `[^\s"'` + "`" + `;&|<>(){}\[\]$\\,-][^\s"'` + "`" + `;&|<>(){}\[\]$\\,]{3,}`
	secretInTwo = `"(?:[^"$` + "`" + `\\\n]|\$[^("` + "`" + `\n])+"`
	secretInOne = `'(?:[^'$` + "`" + `\n]|\$[^('` + "`" + `\n])+'`
	secretName  = `[\w-]*(?:passw(?:or)?d|passphrase|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|credential|authorization)s?[\w-]*`
)

var (
	// keys that say what they are
	secretShape = regexp.MustCompile(`\b(?:` + strings.Join([]string{
		`sk-[\w-]{16,}`, `(?:sk|rk|pk)_(?:live|test)_\w{10,}`, // Anthropic, OpenAI and others, Stripe
		`gh[pousr]_\w{20,}`, `github_pat_\w{20,}`, `glpat-[\w-]{16,}`,
		`(?:AKIA|ASIA)[0-9A-Z]{16}`, `AIza[\w-]{30,}`, `ya29\.[\w-]{20,}`,
		`xox[a-z]-[\w-]{10,}`, `tskey-[\w-]{10,}`, `xai-[\w-]{20,}`, `gsk_\w{20,}`, `hf_\w{20,}`, `npm_\w{20,}`,
		`dop_v1_\w{20,}`, `shp[a-z]{2}_\w{20,}`, `SG\.[\w-]{16,}\.[\w-]{16,}`,
		`eyJ[\w-]{6,}\.[\w-]{6,}\.[\w-]{6,}`, // a JSON web token
	}, `|`) + `)`)
	secretHeader = regexp.MustCompile(`(?i)(authorization["']?\s*[:=]\s*["']?(?:bearer|basic|token)\s+)` + secretBare)
	secretBearer = regexp.MustCompile(`(?i)(\bbearer\s+)[\w.~+/=-]{20,}`)
	secretValue  = regexp.MustCompile(`(?i)(` + secretName + `["']?\s*[:=]\s*)(` + secretInTwo + `|` + secretInOne + `|["']?` + secretBare + `)`)
	secretNot    = regexp.MustCompile(`(?i)(?:authorization["']?\s*[:=]\s*["']?(?:bearer|basic|token)|tokens["']?\s*[:=]\s*\d+)$`) // the kind that comes before the key, or a count
	secretFlag   = regexp.MustCompile(`(?i)(\s--?` + secretName + `[ \t]+)(` + secretInTwo + `|` + secretInOne + `|["']?` + secretBare + `)`)
	secretUser   = regexp.MustCompile(`(\s(?:-u|--user)[ =]?["']?[\w.@-]+:)(\d*[^\s\d"'` + "`" + `;&|<>()$\\][^\s"'` + "`" + `;&|<>()$\\]*)`)
	secretURL    = regexp.MustCompile(`(://[^\s/:@"'` + "`" + `;&|<>()$\\]*:)[^\s/@"'` + "`" + `;&|<>()$\\]+@`)
	secretBlock  = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END|$)`)
	secretLine   = regexp.MustCompile(`[A-Za-z0-9+/=]{16,}`)
)

// redact puts [hidden] where a password, a key or a token is.
func redact(s string) string {
	s = secretBlock.ReplaceAllStringFunc(s, func(b string) string { return secretLine.ReplaceAllString(b, hiddenText) })
	s = secretShape.ReplaceAllString(s, hiddenText)
	s = secretHeader.ReplaceAllString(s, "${1}"+hiddenText)
	s = secretBearer.ReplaceAllString(s, "${1}"+hiddenText)
	s = secretURL.ReplaceAllString(s, "${1}"+hiddenText+"@")
	s = secretUser.ReplaceAllString(s, "${1}"+hiddenText)
	for _, re := range []*regexp.Regexp{secretValue, secretFlag} {
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			part := re.FindStringSubmatch(m)
			if secretNot.MatchString(m) {
				return m
			}
			quote, end := "", ""
			if v := part[2]; v[0] == '"' || v[0] == '\'' {
				if quote = v[:1]; strings.HasSuffix(v, quote) {
					end = quote
				}
			}
			return part[1] + quote + hiddenText + end
		})
	}
	return s
}

// tildeHome writes the home folder as ~, like a shell does, which also leaves the user's name out.
func tildeHome(s string) string {
	home, _ := os.UserHomeDir()
	if len(home) < 2 || !strings.Contains(s, home) {
		return s
	}
	re, err := regexp.Compile(`(^|[^\w./~-])` + regexp.QuoteMeta(home) + `($|[^\w-])`)
	if err != nil {
		return s
	}
	return re.ReplaceAllString(re.ReplaceAllString(s, "${1}~${2}"), "${1}~${2}") // twice, as two in a row share the character between them
}
