// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/say.go

package main

import (
	"cmp"
	"context"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// flights runs one call per key at a time: a second caller for the same key waits for the run
// already going instead of starting another. The run outlives a caller that gives up, so the
// page asking and the server preparing ahead can share one Haiku call or one voice clip.
type flights[V any] struct {
	mu sync.Mutex
	m  map[[32]byte]*flight[V]
}

type flight[V any] struct {
	done chan struct{}
	v    V
	err  error
}

func (f *flights[V]) do(ctx context.Context, key [32]byte, fn func() (V, error)) (V, error) {
	f.mu.Lock()
	if f.m == nil {
		f.m = map[[32]byte]*flight[V]{}
	}
	c, ok := f.m[key]
	if !ok {
		c = &flight[V]{done: make(chan struct{})}
		f.m[key] = c
		go func() {
			c.v, c.err = fn()
			f.mu.Lock()
			delete(f.m, key)
			f.mu.Unlock()
			close(c.done)
		}()
	}
	f.mu.Unlock()
	select {
	case <-c.done:
		return c.v, c.err
	case <-ctx.Done():
		var zero V
		return zero, ctx.Err()
	}
}

// splitSpeech cuts a summary into sentences, so a server voice can play one while it makes the next:
// a clip takes about 2s plus a little per word to make, less than a sentence takes to say. A
// sentence under speechMinWords joins the next, since a tiny clip costs the same 2s.
func splitSpeech(say string) []string {
	var parts []string
	cur := ""
	for _, s := range sentenceRe.FindAllString(say, -1) {
		cur += s
		if len(strings.Fields(cur)) >= speechMinWords {
			parts = append(parts, strings.TrimSpace(cur))
			cur = ""
		}
	}
	if t := strings.TrimSpace(cur); t != "" {
		if len(parts) > 0 && len(strings.Fields(t)) < speechMinWords {
			parts[len(parts)-1] += " " + t
		} else {
			parts = append(parts, t)
		}
	}
	return parts
}

const speechMinWords = 5

// a sentence ends at . ! or ? before a space or the end, so "1.2" and "..." stay inside it
var sentenceRe = regexp.MustCompile(`(?s).+?(?:[.!?]+["')\]]*(?:\s+|$)|$)`)

// sayText writes s the way a voice should say it: abbreviations, symbols and tech words spelled
// out as spoken, then the numbers (see sayNumbers). Both the server voice and the phone's own
// voices are given this.
func sayText(s string) string {
	s = sayAbbrevs(s)
	s = saySymbols(s)
	s = sayPaths(s)
	s = portRe.ReplaceAllString(s, "$1 port $2") // "localhost:3000", after links lose theirs
	s = sayRead(s)
	s = hyphenRe.ReplaceAllString(s, "$1 $2") // voices garble "social-preview" but not "social preview"
	s = techRe.ReplaceAllStringFunc(s, func(m string) string { return techWords[strings.ToLower(m)] })
	s = acronymRe.ReplaceAllStringFunc(s, func(m string) string { return acronyms[m] })
	s = camelRe.ReplaceAllStringFunc(s, func(m string) string { return humpRe.ReplaceAllString(m, "$1 $2") })
	return sayNumbers(s)
}

// sayPaths says file names and links as people do, where voices swallow the dot and garble what's
// after it: "src/app.ts" "app dot T S", ".gitignore" "dot git ignore", "https://example.com/x"
// "example dot com", "/health" "slash health".
func sayPaths(s string) string {
	s = linkRe.ReplaceAllString(s, "$1")
	s = dirRe.ReplaceAllString(s, "$1")
	s = dotfileRe.ReplaceAllString(s, "${1}dot $2")
	s = extRe.ReplaceAllStringFunc(s, func(m string) string {
		ext := strings.ToLower(m[1:])
		return " dot " + cmp.Or(extWords[ext], ext)
	})
	return slashRe.ReplaceAllString(s, "${1}slash $2")
}

// sayRead tells the two ways to say "read" apart where the words around it leave no doubt.
func sayRead(s string) string {
	s = readOnlyRe.ReplaceAllString(s, "reed$1") // before "is read"
	s = redRe.ReplaceAllString(s, "$1 red")
	return reedRe.ReplaceAllString(s, "$1 reed")
}

// How the endings of file names and addresses are said; one with no word here is said as it's written.
var (
	extWords = map[string]string{
		"avif": "", "bash": "", "bat": "", "com": "", "conf": "", "config": "", "cpp": "C P P", "css": "C S S", "csv": "C S V", "db": "D B", "dev": "",
		"env": "E N V", "example": "", "gif": "", "go": "", "html": "H T M L", "ini": "", "io": "I O", "java": "", "jpg": "J P G", "js": "J S", "json": "jason",
		"jsx": "J S X", "key": "", "local": "", "lock": "", "log": "", "lua": "", "md": "M D", "mod": "", "mp3": "M P three", "mp4": "M P four", "net": "", "org": "",
		"pdf": "P D F", "pem": "", "php": "P H P", "plist": "P list", "png": "P N G", "py": "P Y", "rb": "R B", "rs": "R S", "scss": "S C S S", "service": "",
		"sh": "S H", "spec": "", "sql": "sequel", "sum": "", "svg": "S V G", "swift": "", "test": "", "toml": "tom-ull", "ts": "T S", "tsx": "T S X", "txt": "text",
		"vue": "view", "webp": "web P", "xml": "X M L", "yaml": "yammel", "yml": "Y M L", "zip": "", "zsh": "Z S H",
	}
	extAlt = func() string {
		return strings.Join(slices.SortedFunc(maps.Keys(extWords), func(a, b string) int { return len(b) - len(a) }), "|")
	}()
	extRe      = regexp.MustCompile(`\.(?:MD|` + extAlt + `)\b`)
	linkRe     = regexp.MustCompile(`\bhttps?://(?:www\.)?([\w.-]*\w)(?:[:/?#][^\s)]*[\w/])?`)
	dirRe      = regexp.MustCompile(`(?:~?/)?(?:[\w.@-]+/)+([\w.-]+\.(?:MD|` + extAlt + `))\b`)
	dotfileRe  = regexp.MustCompile(`(^|[\s(/"'])\.([a-zA-Z]\w+)`)
	slashRe    = regexp.MustCompile(`(^|[\s("'])/([a-z][\w-]+)`)
	camelRe    = regexp.MustCompile(`\b[a-z]{2,}(?:[A-Z][a-z]*)+\b`)
	humpRe     = regexp.MustCompile(`([a-z])([A-Z])`)
	portRe     = regexp.MustCompile(`(\b\d{1,3}(?:\.\d{1,3}){3}|\b[A-Za-z][\w-]*):(\d{2,5})\b(?:/[\w./-]*)?`)
	hyphenRe   = regexp.MustCompile(`([A-Za-z])-([A-Za-z0-9])`)
	redRe      = regexp.MustCompile(`(?i)\b(have|has|had|having|I've|you've|we've|was|were|been|being|is|are|gets|got|already|just) read\b`)
	reedRe     = regexp.MustCompile(`(?i)\b(to|will|I'll|can|can't|cannot|could|couldn't|should|must|may|might|would|let me|do|don't|does|doesn't|did|didn't|please) read\b`)
	readOnlyRe = regexp.MustCompile(`(?i)\bread([- ](?:only|access|permissions?|and write|write))\b`)
)

// sayAbbrevs spells out abbreviations, which also keeps the period in "e.g." from ending a sentence.
func sayAbbrevs(s string) string {
	for _, a := range abbrevs {
		s = a.re.ReplaceAllString(s, a.to)
	}
	return s
}

var abbrevs = []struct {
	re *regexp.Regexp
	to string
}{
	{regexp.MustCompile(`(?i)\be\.\s?g\.`), "for example"},
	{regexp.MustCompile(`(?i)\bi\.\s?e\.`), "that is"},
	{regexp.MustCompile(`(?i)\betc\.(\s+[A-Z]|\s*$)`), "et cetera.$1"}, // still ends the sentence it ends
	{regexp.MustCompile(`(?i)\betc\.`), "et cetera"},
	{regexp.MustCompile(`(?i)\bvs\b\.?`), "versus"},
	{regexp.MustCompile(`(?i)\bw/o\b`), "without"},
	{regexp.MustCompile(`(?i)\bw/(\s|\b)`), "with "},
	{regexp.MustCompile(`(?i)\bapprox\b\.?`), "about"},
	{regexp.MustCompile(`(?i)\baka\b`), "also known as"},
	{regexp.MustCompile(`(?i)\btl;\s?dr\b`), "T L D R"},
}

// saySymbols says symbols as words: "PR #42" "PR number 42", "$5" "5 dollars", "->" "to".
func saySymbols(s string) string {
	s = moneyRe.ReplaceAllStringFunc(s, func(m string) string {
		g := moneyRe.FindStringSubmatch(m)
		c := currencies[g[1]]
		n := strings.ReplaceAll(g[2], ",", "")
		if g[4] != "" { // "$1.5M" "1.5 million dollars"
			if g[3] != "" {
				n += "." + g[3]
			}
			return n + " " + map[string]string{"k": "thousand", "m": "million", "b": "billion"}[strings.ToLower(g[4])] + " " + c[1]
		}
		out := n + " " + c[1]
		if n == "1" {
			out = "1 " + c[0]
		}
		switch {
		case n == "0" && g[1] == "$" && len(g[3]) == 2: // "$0.99" "99 cents"
			out = strings.TrimPrefix(g[3], "0") + " cents"
			if g[3] == "01" {
				out = "1 cent"
			}
		case len(g[3]) == 2 && g[3] != "00":
			out += " " + strings.TrimPrefix(g[3], "0")
		case g[3] != "" && g[3] != "00":
			out = n + "." + g[3] + " " + c[1]
		}
		return out
	})
	s = sizeRe.ReplaceAllStringFunc(s, func(m string) string { // 1920x1080 "nineteen twenty by ten eighty", not 0x10
		g := sizeRe.FindStringSubmatch(m)
		w, _ := strconv.Atoi(g[1])
		h, _ := strconv.Atoi(g[2])
		return yearWords(w) + " by " + yearWords(h)
	})
	s = slashDateRe.ReplaceAllStringFunc(s, func(m string) string { // "12/19/2026", or "on 12/19"
		g := slashDateRe.FindStringSubmatch(m)
		mo, _ := strconv.Atoi(g[2])
		d, _ := strconv.Atoi(g[3])
		if mo < 1 || mo > 12 || d < 1 || d > 31 || g[1] == "" && g[4] == "" { // "3/12" alone is a count
			return m
		}
		out := g[1] + months[mo-1] + " " + ordinal(numWords(int64(d)))
		if y, _ := strconv.Atoi(g[4]); y > 0 {
			out += ", " + yearWords(y)
		}
		return out
	})
	for _, r := range symbols {
		s = r.re.ReplaceAllString(s, r.to)
	}
	s = fractionRe.ReplaceAllStringFunc(s, func(m string) string { // "3/4" "three quarters", "8/8" "8 out of 8"
		g := fractionRe.FindStringSubmatch(m)
		a, _ := strconv.Atoi(g[1])
		b, _ := strconv.Atoi(g[2])
		if a == 0 || a >= b || b > 4 {
			return g[1] + " out of " + g[2]
		}
		w := map[int]string{2: "half", 3: "third", 4: "quarter"}[b]
		if a > 1 {
			w += "s"
		}
		return numWords(int64(a)) + " " + w
	})
	return emojiRe.ReplaceAllString(s, "")
}

var (
	currencies  = map[string][2]string{"$": {"dollar", "dollars"}, "€": {"euro", "euros"}, "£": {"pound", "pounds"}, "¥": {"yen", "yen"}}
	moneyRe     = regexp.MustCompile(`([$€£¥])(\d{1,3}(?:,\d{3})+|\d+)(?:\.(\d+))?([kKmMbB])?\b`)
	sizeRe      = regexp.MustCompile(`\b([1-9]\d{2,3})[x×]([1-9]\d{2,3})\b`)
	slashDateRe = regexp.MustCompile(`(?i)(\b(?:on|since|until|till|by|from|before|after) |\b)(\d{1,2})/(\d{1,2})(?:/(\d{4}))?\b`)
	fractionRe  = regexp.MustCompile(`\b(\d+)/(\d+)\b`)
	emojiRe     = regexp.MustCompile(`\s*[\p{So}\x{FE0F}\x{200D}]+`)
	symbols     = []struct {
		re *regexp.Regexp
		to string
	}{
		{regexp.MustCompile(`#(\d)`), "number $1"},
		{regexp.MustCompile(`\b24/7\b`), "twenty-four seven"},
		{regexp.MustCompile(`\b50/50\b`), "fifty-fifty"},
		{regexp.MustCompile(`\s*(?:->|→|=>)\s*`), " to "},
		{regexp.MustCompile(`\s*(?:>=|≥)\s*`), " at least "},
		{regexp.MustCompile(`\s*(?:<=|≤)\s*`), " at most "},
		{regexp.MustCompile(`\s*(?:!==?|≠)\s*`), " not equal to "},
		{regexp.MustCompile(`\s*===?\s*`), " equals "},
		{regexp.MustCompile(`\s*&&\s*`), " and "},
		{regexp.MustCompile(`\s*\|\|\s*`), " or "},
		{regexp.MustCompile(`(^|\s)>\s?(\d)`), "${1}more than $2"},
		{regexp.MustCompile(`(^|\s)<\s?(\d)`), "${1}less than $2"},
		{regexp.MustCompile(`(^|\s)[~≈]\s?(\d)`), "${1}about $2"},
		{regexp.MustCompile(`(^|\s)\+(\d)`), "${1}plus $2"},
		{regexp.MustCompile(`(\d)\s?°\s?F\b`), "$1 degrees Fahrenheit"},
		{regexp.MustCompile(`(\d)\s?°\s?C\b`), "$1 degrees Celsius"},
		{regexp.MustCompile(`(\d)\s?°`), "$1 degrees"},
		{regexp.MustCompile(`\b([\w.+-]+)@([\w-]+\.)`), "$1 at $2"}, // an email address
		{regexp.MustCompile(`(^|[\s(])@(\w)`), "${1}at $2"},
		{regexp.MustCompile(`\b(\d{1,2}):(\d)\b`), "$1 by $2"}, // 16:9, not a time
		{regexp.MustCompile(`\bC\+\+`), "C plus plus"},
		{regexp.MustCompile(`\b([CF])#`), "$1 sharp"},
		{regexp.MustCompile(`(\d)\s*×\s*(\d)`), "$1 by $2"},
		{regexp.MustCompile(`\s*&\s*`), " and "},
	}
)

// Words voices say wrong, matched in any case. Acronyms said letter by letter match only in capitals.
var (
	techWords = map[string]string{
		"tmux": "tee mux", "nginx": "engine X", "readme": "reed me", "gitignore": "git ignore", "dockerfile": "docker file", "systemd": "system D", "systemctl": "system control",
		"journalctl": "journal control", "kubectl": "cube control", "zsh": "Z shell", "gofmt": "go format",
		"stdout": "standard out", "stderr": "standard error", "stdin": "standard in", "sudo": "sue do", "regex": "reg ex",
		"json": "jason", "yaml": "yammel", "k8s": "kubernetes", "i18n": "internationalization", "a11y": "accessibility",
		"sqlite": "sequel light", "postgresql": "post gress", "postgres": "post gress", "mysql": "my sequel", "oauth": "oh auth", "macos": "mac O S",
		"ios": "eye O S", "pypi": "pie P I", "venv": "vee env", "async": "ay-sink", "boolean": "boolian", "chmod": "change mod", "chown": "change owner", "cron": "kron", "deps": "dependencies",
		"enum": "ee num", "env": "E N V", "mongodb": "mongo D B", "ntfy": "notify", "redis": "reddis", "rsync": "R sync", "toml": "tom-ull",
		"vars": "variables", "vite": "veet", "vue": "view", "amd64": "A M D 64", "vlan": "vee lan", "vlans": "vee lans",
		"h.264": "H two sixty-four", "sha256": "SHA two fifty-six", "sha1": "SHA one", "h.265": "H two sixty-five",
		"geo": "jee oh", "geoip": "jee oh I P",
	}
	techRe   = wordsRe(techWords, "(?i)")
	acronyms = map[string]string{
		"CLI": "C L I", "API": "A P I", "APIs": "A P Is", "URL": "U R L", "URLs": "U R Ls", "SSH": "S S H", "CSS": "C S S",
		"HTML": "H T M L", "UI": "U I", "PR": "P R", "PRs": "P Rs", "CI": "C I", "TTS": "T T S", "STT": "S T T",
		"UUID": "U U I D", "SQL": "sequel", "GPU": "G P U", "CPU": "C P U", "VM": "V M", "DNS": "D N S", "TLS": "T L S",
		"HTTP": "H T T P", "HTTPS": "H T T P S", "GUI": "gooey", "npm": "N P M", "pnpm": "P N P M", "JWT": "J W T", "PNG": "P N G", "XML": "X M L",
		"DNSSEC": "D N S sec",
	}
	acronymRe = wordsRe(acronyms, "")
)

func wordsRe(m map[string]string, flags string) *regexp.Regexp {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, regexp.QuoteMeta(k))
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) }) // "HTTPS" before "HTTP"
	return regexp.MustCompile(flags + `\b(?:` + strings.Join(keys, "|") + `)\b`)
}

// sayNumbers writes numbers as the words to say, since some voice models misread digits: "3.7s"
// is "three point seven seconds", "1–2s" "one to two seconds", "5:30 PM" "five thirty PM", "13th"
// "thirteenth", "1990s" "nineteen nineties", "100%" "one hundred percent", "2026-12-13"
// "December thirteenth, twenty twenty-six", "127.0.0.1" "one hundred twenty-seven dot zero dot zero dot one".
func sayNumbers(s string) string {
	// a name glued to a number is said apart: "Python3" "Python three", "IPv6" "IPv six", "v2" "version two"
	s = gluedRe.ReplaceAllStringFunc(s, func(m string) string {
		g := gluedRe.FindStringSubmatch(m)
		if len(m) >= 7 && hexRe.MatchString(m) { // a commit hash, not a name
			return m
		}
		if g[1] == "v" || g[1] == "V" {
			return "version " + g[2]
		}
		return g[1] + " " + g[2]
	})
	s = thousandsRe.ReplaceAllStringFunc(s, func(m string) string { return strings.ReplaceAll(m, ",", "") })
	s = dateRe.ReplaceAllStringFunc(s, func(m string) string {
		y, _ := strconv.Atoi(m[:4])
		mo, _ := strconv.Atoi(m[5:7])
		d, _ := strconv.Atoi(m[8:])
		if mo < 1 || mo > 12 || d < 1 || d > 31 {
			return m
		}
		return months[mo-1] + " " + ordinal(numWords(int64(d))) + ", " + yearWords(y)
	})
	s = ipRe.ReplaceAllStringFunc(s, func(m string) string {
		parts := strings.Split(m, ".")
		for i, p := range parts {
			parts[i] = intWords(p)
		}
		return strings.Join(parts, " dot ")
	})
	s = timeRe.ReplaceAllStringFunc(s, func(m string) string {
		g := timeRe.FindStringSubmatch(m)
		hm := clockRe.FindStringSubmatch(g[1]) // only a lone h:mm is a time, not 10:30:45 or a host:port
		if hm == nil {
			return m
		}
		h, _ := strconv.Atoi(hm[1])
		min, _ := strconv.Atoi(hm[2])
		if h > 24 || min > 59 {
			return m
		}
		ampm := g[2]
		out := numWords(int64(h))
		switch {
		case min == 0 && ampm == "":
			out += " o'clock"
		case min == 0:
		case min < 10:
			out += " oh " + numWords(int64(min))
		default:
			out += " " + numWords(int64(min))
		}
		if ampm != "" {
			out += " " + strings.ToUpper(ampm) + "M"
		}
		return out
	})
	s = decadeRe.ReplaceAllStringFunc(s, func(m string) string {
		n, _ := strconv.Atoi(m[:len(m)-1])
		w := yearWords(n)
		if strings.HasSuffix(w, "y") {
			return w[:len(w)-1] + "ies"
		}
		return w + "s"
	})
	s = ampmRe.ReplaceAllStringFunc(s, func(m string) string {
		g := ampmRe.FindStringSubmatch(m)
		h, _ := strconv.Atoi(g[1])
		return numWords(int64(h)) + " " + strings.ToUpper(g[2]) + "M"
	})
	s = negRe.ReplaceAllString(s, "${1}minus $2")
	s = rangeRe.ReplaceAllString(s, "$1 to $2$3")
	s = dashRe.ReplaceAllString(s, "$1 to $2") // "2–4 hours"
	s = stackRe.ReplaceAllString(s, "$1 $2")   // "2h30m" "2h 30m"
	s = unitRe.ReplaceAllStringFunc(s, func(m string) string {
		g := unitRe.FindStringSubmatch(m)
		u := g[2] + g[3]
		w := units[u]
		if w == "" {
			w = units[strings.ToUpper(u)]
		}

		if g[1] == "1" && strings.HasSuffix(w, "s") && u != "%" && u != "x" { // "1x" is "one times"
			w = w[:len(w)-1]
		}
		return g[1] + " " + w
	})
	s = perSecRe.ReplaceAllString(s, "$1 per second")
	s = lettersRe.ReplaceAllStringFunc(s, func(m string) string { // "2FA" "2 F A", "4K" "4 K"
		g := lettersRe.FindStringSubmatch(m)
		return g[1] + " " + strings.ToUpper(strings.Join(strings.Split(g[2], ""), " "))
	})
	s = ordinalRe.ReplaceAllStringFunc(s, func(m string) string {
		n, err := strconv.ParseInt(m[:len(m)-2], 10, 64)
		if err != nil || n > 1e12 {
			return m
		}
		return ordinal(numWords(n))
	})
	s = dottedRe.ReplaceAllStringFunc(s, func(m string) string {
		parts := strings.Split(strings.TrimPrefix(m, "v"), ".")
		out := intWords(parts[0])
		if m[0] == 'v' {
			out = "version " + out
		}
		for _, p := range parts[1:] {
			out += " point"
			for _, d := range p {
				out += " " + ones[d-'0']
			}
		}
		return out
	})
	return intRe.ReplaceAllStringFunc(s, intWords)
}

var (
	gluedRe     = regexp.MustCompile(`\b([A-Za-z]+)(\d+(?:\.\d+)*)\b`)
	hexRe       = regexp.MustCompile(`^[0-9a-fA-F]+$`)
	thousandsRe = regexp.MustCompile(`\b\d{1,3}(?:,\d{3})+\b`)
	dateRe      = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}\b`)
	ipRe        = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	timeRe      = regexp.MustCompile(`\b((?:\d+[.:])*\d+:\d+(?:[.:]\d+)*)(?:\s*([AaPp])(?:\.[Mm]\.|[Mm]\b))?`)
	clockRe     = regexp.MustCompile(`^(\d{1,2}):(\d{2})$`)
	ampmRe      = regexp.MustCompile(`\b(\d{1,2})\s?([AaPp])(?:\.[Mm]\.|[Mm]\b)`)
	negRe       = regexp.MustCompile(`(^|[\s(])-(\d)`)
	decadeRe    = regexp.MustCompile(`\b(?:1[1-9]|20)\d0s\b`)
	rangeRe     = regexp.MustCompile(`\b(\d+(?:\.\d+)?)\s*(?:–|—|-(?:\s*)?)\s*(\d+(?:\.\d+)?)(\s?(?:%|ms|sec|min|hrs|hr|[KMGT]B|s|m|h|d|x)\b|%)`)
	dashRe      = regexp.MustCompile(`\b(\d+(?:\.\d+)?)\s*[–—]\s*(\d)`)
	stackRe     = regexp.MustCompile(`\b(\d+[hm])(\d+[ms]\b)`)
	unitRe      = regexp.MustCompile(`\b(\d+(?:\.\d+)?)(?:\s?(%|[KMGTkmgt]i?[Bb]\b|[KMGkmg]bps\b|[KMGkmg]?Hz\b|ms\b|µs|ns\b|fps\b|sec\b|min\b|hrs\b|hr\b)|(s|m|h|d|x|k|M)\b)`)
	perSecRe    = regexp.MustCompile(`(bytes|bits)/s\b`)
	lettersRe   = regexp.MustCompile(`\b(\d+)([A-Z]{1,3}|p)\b`) // "2FA", "4K", "1080p"
	ordinalRe   = regexp.MustCompile(`\b\d+(?:st|nd|rd|th)\b`)
	dottedRe    = regexp.MustCompile(`\bv?\d+(?:\.\d+)+\b`)
	intRe       = regexp.MustCompile(`\b\d+\b`)
)

var units = map[string]string{
	"%": "percent", "ms": "milliseconds", "sec": "seconds", "s": "seconds", "min": "minutes", "m": "minutes",
	"hrs": "hours", "hr": "hours", "h": "hours", "d": "days", "x": "times", "k": "thousand",
	"KB": "kilobytes", "MB": "megabytes", "GB": "gigabytes", "TB": "terabytes", "M": "million",
	"KIB": "kilobytes", "MIB": "megabytes", "GIB": "gigabytes", "TIB": "terabytes", "µs": "microseconds", "ns": "nanoseconds",
	"KBPS": "kilobits per second", "MBPS": "megabits per second", "GBPS": "gigabits per second", "fps": "frames per second",
	"HZ": "hertz", "KHZ": "kilohertz", "MHZ": "megahertz", "GHZ": "gigahertz",
}

var months = []string{"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"}

var (
	ones = []string{"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten",
		"eleven", "twelve", "thirteen", "fourteen", "fifteen", "sixteen", "seventeen", "eighteen", "nineteen"}
	tens = []string{"", "", "twenty", "thirty", "forty", "fifty", "sixty", "seventy", "eighty", "ninety"}
)

// numWords says 0 to 999 billion.
func numWords(n int64) string {
	switch {
	case n < 20:
		return ones[n]
	case n < 100:
		if n%10 == 0 {
			return tens[n/10]
		}
		return tens[n/10] + "-" + ones[n%10]
	case n < 1000:
		if n%100 == 0 {
			return ones[n/100] + " hundred"
		}
		return ones[n/100] + " hundred " + numWords(n%100)
	}
	for _, u := range []struct {
		v int64
		w string
	}{{1e9, "billion"}, {1e6, "million"}, {1e3, "thousand"}} {
		if n >= u.v {
			if n%u.v == 0 {
				return numWords(n/u.v) + " " + u.w
			}
			return numWords(n/u.v) + " " + u.w + " " + numWords(n%u.v)
		}
	}
	return ""
}

// intWords says a run of digits: a number, or digit by digit when it's long or starts with a zero.
// Four digits are said in pairs, like a year: voices garble "one thousand six hundred forty-six"
// but say "sixteen forty-six" clean.
func intWords(d string) string {
	if len(d) > 1 && d[0] == '0' || len(d) > 12 {
		w := make([]string, len(d))
		for i, c := range d {
			w[i] = ones[c-'0']
		}
		return strings.Join(w, " ")
	}
	n, _ := strconv.ParseInt(d, 10, 64)
	if len(d) == 4 {
		return yearWords(int(n))
	}
	return numWords(n)
}

// yearWords says a year the way people do: 1990 "nineteen ninety", 2005 "two thousand five".
func yearWords(n int) string {
	if n >= 2000 && n < 2010 || n%1000 == 0 {
		return numWords(int64(n))
	}
	hi, lo := n/100, n%100
	switch {
	case lo == 0:
		return numWords(int64(hi)) + " hundred"
	case lo < 10:
		return numWords(int64(hi)) + " oh " + ones[lo]
	}
	return numWords(int64(hi)) + " " + numWords(int64(lo))
}

// ordinal turns the last word of a number into its ordinal: "twenty-one" "twenty-first".
func ordinal(w string) string {
	i := strings.LastIndexAny(w, " -") + 1
	last := w[i:]
	irregular := map[string]string{"one": "first", "two": "second", "three": "third", "five": "fifth", "eight": "eighth", "nine": "ninth", "twelve": "twelfth"}
	switch {
	case irregular[last] != "":
		last = irregular[last]
	case strings.HasSuffix(last, "y"):
		last = last[:len(last)-1] + "ieth"
	default:
		last += "th"
	}
	return w[:i] + last
}
