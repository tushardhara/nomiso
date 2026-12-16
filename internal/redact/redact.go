// Package redact finds credentials in text (PRD 10.3). The server rejects
// any entry or pasted chat that matches; the CLI (PR 9) will replace the
// matches before transcript text reaches the summariser.
//
// Every pattern is anchored and matches the shape of a whole credential,
// not a bare prefix: a bare "sk-" would match ordinary words such as
// "risk-free" (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/archive/M0-notes.md, PRD correction 10). Where a shape alone is
// too loose (hyphenated phrases after "sk-", prose after "password:",
// numbers after "max_tokens="), the match must also look like a secret: a
// digit, or a mix of letters and digits as random as a key's. An unquoted
// value that reads as code (a call, an index, a dotted path, a name with an
// underscore, or the key's own name, as in password = request.form['password'])
// is not a secret; an unquoted word is (PASSWORD=changeit in a .env file).
//
// Nothing here returns or logs the matched text: callers get the kind of
// credential and its position only.
package redact

import (
	"regexp"
	"sort"
	"strings"
)

// Finding is one credential-shaped span of a text.
type Finding struct {
	Kind       string // what it looks like, e.g. "GitHub token"
	Start, End int    // byte offsets into the text
}

type pattern struct {
	kind string
	re   *regexp.Regexp
	// secret reports whether a match is a credential rather than ordinary
	// text of the same shape. It gets the pattern's first group if it has
	// one, otherwise the whole match. Nil: every match counts.
	secret func(s string) bool
}

var patterns = []pattern{
	// OpenAI and Anthropic keys: sk-, sk-proj-, sk-ant-api03-... A
	// hyphenated phrase (sk-learn-2024-benchmark-results) is not a key: a key
	// is random, so it has a digit and changes between upper case, lower
	// case and digits many times.
	{"API key (sk-)", regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`), func(s string) bool { return hasDigit(s) && classChanges(s) >= 6 }},
	{"Stripe secret key", regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}`), nil},
	{"GitHub token", regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,})`), nil},
	{"AWS access key ID", regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`), nil},
	// The BEGIN or the END line: either is enough to refuse. Redact also
	// removes the key's body (keyblock.go).
	{"private key", regexp.MustCompile(`-----(?:BEGIN|END)[A-Z0-9 ]* PRIVATE KEY(?: BLOCK)?-----`), nil},
	{"Slack token", regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`), hasDigit},
	{"Google API key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`), nil},
	{"JSON Web Token", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`), nil},
	{"bearer token", regexp.MustCompile(`(?i)\bbearer\s+([A-Za-z0-9._~+/-]{20,}=*)`), hasDigit},
	// password=value in code, config and URLs. A placeholder such as
	// $DB_PASSWORD or <your-password> is not a secret, and neither is code.
	// The group keeps the opening quote, so a quoted value reads as a
	// literal. The name may have a prefix (DB_PASSWORD, PGPASSWORD,
	// MYSQL_ROOT_PASSWORD), as the API key pattern below allows.
	{"password", regexp.MustCompile(`(?i)\b[a-z0-9_-]*(?:password|passwd|pwd)["']?\s*=\s*(["']?[^\s"'&,;]{3,})`),
		func(s string) bool { return notPlaceholder(s) && !looksLikeCode(s) && !passwordName(s) }},
	// password: value in YAML or JSON. Prose ("password: rotate it monthly")
	// has the same shape, so the value must hold a digit or a symbol.
	{"password", regexp.MustCompile(`(?i)\b[a-z0-9_-]*(?:password|passwd|pwd)["']?\s*:\s*(["']?[^\s"',;]{6,})`),
		func(s string) bool {
			return notPlaceholder(s) && !looksLikeCode(s) && (hasDigit(s) || strings.ContainsAny(s, "!@#$%^&*"))
		}},
	// scheme://user:secret@host, or scheme://:secret@host with no user
	// (redis://:secret@cache:6379).
	{"password in a URL", regexp.MustCompile(`\b[a-zA-Z][a-zA-Z0-9+.-]*://[^\s/:@]*:([^\s/@]{3,})@`), notPlaceholder},
	// NAME=value or name: value where the name holds api_key, secret or
	// token as a whole part (RESEND_API_KEY=, AWS_SECRET_ACCESS_KEY=,
	// client_secret:, ?token=, x-api-key:), not tokens, tokenizer or
	// secretary. Even then the value may be a number or a name, so it must
	// be at least 8 characters with letters and digits mixed like a key's.
	{"API key, secret or token", regexp.MustCompile(`(?i)\b[a-z0-9_-]*(?:api[_-]?key|secret|token)(?:[_-][a-z0-9_-]*)?["']?\s*[=:]\s*(["']?[^\s"'&,;]{8,})`),
		func(s string) bool { return notPlaceholder(s) && !looksLikeCode(s) && looksRandom(s) }},
}

func hasDigit(s string) bool { return strings.ContainsAny(s, "0123456789") }

// classChanges counts how often s changes between upper case, lower case and
// digits within a run of them; any other character ends the run. A random
// key changes often; words, numbers and hyphenated phrases hardly at all
// ("learn-2024-v2" changes once, in "v2").
func classChanges(s string) int {
	n, prev := 0, 0
	for _, r := range s {
		c := 0
		switch {
		case r >= 'A' && r <= 'Z':
			c = 1
		case r >= 'a' && r <= 'z':
			c = 2
		case r >= '0' && r <= '9':
			c = 3
		}
		if c != 0 && prev != 0 && c != prev {
			n++
		}
		prev = c
	}
	return n
}

// looksRandom is true for a value with letters and digits mixed like a
// generated key's, and false for a number, a word or a model name.
func looksRandom(s string) bool {
	s = strings.Trim(s, `"'`)
	return len(s) >= 8 && hasDigit(s) && strings.IndexFunc(s, isLetter) >= 0 && classChanges(s) >= 3
}

func isLetter(r rune) bool { return (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') }

// Code names, with no digit: a dotted path (os.environ, self.password) or a
// name with an underscore (new_password, user_input).
var (
	dottedPath = regexp.MustCompile(`^[A-Za-z_]+(?:\.[A-Za-z_]+)+$`)
	snakeName  = regexp.MustCompile(`^[A-Za-z]*_[A-Za-z_]*$`)
)

// looksLikeCode is true for an unquoted value that reads as code rather than
// as a literal secret: one with a call or an index (os.getcwd(),
// request.form['password']), a dotted path or a name with an underscore. A
// quoted value is a string literal, so never code. A plain word is a
// literal too (PASSWORD=changeit in a .env file), and so are "hunter2", a
// name with a digit (my_pass_2024) and "hunter2." at the end of a sentence.
func looksLikeCode(s string) bool {
	if s == "" || s[0] == '"' || s[0] == '\'' {
		return false
	}
	return strings.ContainsAny(s, "([") || dottedPath.MatchString(s) || snakeName.MatchString(s)
}

// passwordName is true for an unquoted value that is itself one of the
// password key names, as in password = password or pwd = pwd: a variable
// holding the password, not the password.
func passwordName(s string) bool {
	switch strings.ToLower(strings.TrimRight(s, ".:!?")) {
	case "password", "passwd", "pwd":
		return true
	}
	return false
}

// notPlaceholder is false for values written in documentation in place of a
// real secret.
func notPlaceholder(s string) bool {
	s = strings.Trim(s, `"'`)
	if s == "" || strings.ContainsAny(s[:1], "<{$*[") {
		return false
	}
	switch strings.ToLower(s) {
	case "password", "pass", "secret", "changeme", "xxx", "xxxx", "xxxxxx", "redacted", "hidden":
		return false
	}
	return true
}

// Find returns every credential-shaped span of text, by start offset.
// Spans of different patterns may overlap.
func Find(text string) []Finding {
	var out []Finding
	for _, p := range patterns {
		for _, m := range p.re.FindAllStringSubmatchIndex(text, -1) {
			val := text[m[0]:m[1]]
			if len(m) >= 4 && m[2] >= 0 {
				val = text[m[2]:m[3]]
			}
			if p.secret != nil && !p.secret(val) {
				continue
			}
			out = append(out, Finding{Kind: p.kind, Start: m[0], End: m[1]})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

// Kinds returns the distinct kinds of credential found in text, in the order
// first found. Empty if there are none.
func Kinds(text string) []string {
	var kinds []string
	seen := map[string]bool{}
	for _, f := range Find(text) {
		if !seen[f.Kind] {
			seen[f.Kind] = true
			kinds = append(kinds, f.Kind)
		}
	}
	return kinds
}

var unescaper = strings.NewReplacer(`\"`, `"`, `\'`, `'`)

// Unescape turns escaped quotes (\" and \') into plain ones. A credential
// inside an escaped string, such as JSON quoted in a transcript or an entry
// ({\"password\": \"…\"}), has the shape the patterns look for only once
// unescaped; callers check both forms.
func Unescape(text string) string { return unescaper.Replace(text) }

// Redact returns text with every credential-shaped span replaced by
// "[redacted <kind>]". Overlapping spans are replaced once, as one. A
// private key goes whole, its base64 body included (keyBlocks).
func Redact(text string) string {
	fs := append(Find(text), keyBlocks(text)...)
	if len(fs) == 0 {
		return text
	}
	sort.SliceStable(fs, func(i, j int) bool { return fs[i].Start < fs[j].Start })
	var b strings.Builder
	pos := 0
	for i := 0; i < len(fs); {
		start, end, kind := fs[i].Start, fs[i].End, fs[i].Kind
		for i++; i < len(fs) && fs[i].Start < end; i++ {
			end = max(end, fs[i].End)
		}
		b.WriteString(text[pos:start])
		b.WriteString("[redacted " + kind + "]")
		pos = end
	}
	b.WriteString(text[pos:])
	return b.String()
}
