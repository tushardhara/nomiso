// Package redact finds credentials in text (PRD 10.3). The server rejects
// any entry or pasted chat that matches; the CLI (PR 9) will replace the
// matches before transcript text reaches the summariser.
//
// Every pattern is anchored and matches the shape of a whole credential,
// not a bare prefix: a bare "sk-" would match ordinary words such as
// "risk-free" (docs/M0-notes.md, PRD correction 10). Where a shape alone is
// too loose (kebab-case words after "sk-", prose after "password:"), the
// match must also look like a secret, for example by containing a digit.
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
	// OpenAI and Anthropic keys: sk-, sk-proj-, sk-ant-api03-... A run of
	// letters and hyphens with no digit is a word, not a key.
	{"API key (sk-)", regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`), hasDigit},
	{"Stripe secret key", regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}`), nil},
	{"GitHub token", regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,})`), nil},
	{"AWS access key ID", regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`), nil},
	{"private key", regexp.MustCompile(`-----BEGIN[A-Z0-9 ]* PRIVATE KEY(?: BLOCK)?-----`), nil},
	{"Slack token", regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`), hasDigit},
	{"Google API key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`), nil},
	{"JSON Web Token", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`), nil},
	{"bearer token", regexp.MustCompile(`(?i)\bbearer\s+([A-Za-z0-9._~+/-]{20,}=*)`), hasDigit},
	// password=value in code, config and URLs. A placeholder such as
	// $DB_PASSWORD or <your-password> is not a secret.
	{"password", regexp.MustCompile(`(?i)\b(?:password|passwd|pwd)["']?\s*=\s*["']?([^\s"'&,;]{3,})`), notPlaceholder},
	// password: value in YAML or JSON. Prose ("password: rotate it monthly")
	// has the same shape, so the value must hold a digit or a symbol.
	{"password", regexp.MustCompile(`(?i)\b(?:password|passwd|pwd)["']?\s*:\s*["']?([^\s"',;]{6,})`),
		func(s string) bool { return notPlaceholder(s) && (hasDigit(s) || strings.ContainsAny(s, "!@#$%^&*")) }},
	// scheme://user:secret@host
	{"password in a URL", regexp.MustCompile(`\b[a-zA-Z][a-zA-Z0-9+.-]*://[^\s/:@]+:([^\s/@]{3,})@`), notPlaceholder},
}

func hasDigit(s string) bool { return strings.ContainsAny(s, "0123456789") }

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

// Redact returns text with every credential-shaped span replaced by
// "[redacted <kind>]". Overlapping spans are replaced once, as one.
func Redact(text string) string {
	fs := Find(text)
	if len(fs) == 0 {
		return text
	}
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
