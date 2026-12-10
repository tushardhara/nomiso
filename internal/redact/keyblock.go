package redact

import (
	"regexp"
	"strings"
)

// A private key is a block of base64 lines between a BEGIN and an END line.
// Find (and so Kinds, which refuses an entry on the server) needs only one
// of those lines. Redact must remove the key itself, or `cat id_rsa` in a
// coding session would send its base64 body to the summariser with only
// the BEGIN line gone. keyBlocks finds what Redact removes:
//
//   - BEGIN to END, or to the end of the text when the block was cut short;
//   - an END line with no BEGIN before it (the text starts inside the
//     block), with the base64 lines just above it;
//   - a run of PEM body lines (64 base64 characters each, at least three,
//     then the short last line) with neither BEGIN nor END.
//
// Lines may carry a line-number prefix, as a file viewer shows them
// ("     2→MIIE…").
var (
	keyBegin = regexp.MustCompile(`-----BEGIN[A-Z0-9 ]* PRIVATE KEY(?: BLOCK)?-----[\s\S]*?(?:-----END[A-Z0-9 ]* PRIVATE KEY(?: BLOCK)?-----|\z)`)
	keyEnd   = regexp.MustCompile(`-----END[A-Z0-9 ]* PRIVATE KEY(?: BLOCK)?-----`)
)

const keyKind = "private key"

func keyBlocks(text string) []Finding {
	var out []Finding
	inside := func(i int) bool {
		for _, f := range out {
			if i >= f.Start && i < f.End {
				return true
			}
		}
		return false
	}
	for _, m := range keyBegin.FindAllStringIndex(text, -1) {
		out = append(out, Finding{Kind: keyKind, Start: m[0], End: m[1]})
	}
	for _, m := range keyEnd.FindAllStringIndex(text, -1) {
		if inside(m[0]) {
			continue
		}
		start := lineStart(text, m[0])
		if p := strings.TrimSpace(stripLineNumber(text[start:m[0]])); p != "" && !isBase64(p, 1) {
			start = m[0] // other text before END on its line
		}
		for start > 0 {
			prev := lineStart(text, start-1)
			if !isBase64(strings.TrimSpace(stripLineNumber(text[prev:start-1])), 16) {
				break
			}
			start = prev
		}
		out = append(out, Finding{Kind: keyKind, Start: start, End: m[1]})
	}
	// Runs of 64-character base64 lines.
	runStart, full := -1, 0
	for pos := 0; pos < len(text); {
		end := strings.IndexByte(text[pos:], '\n')
		next := len(text)
		if end >= 0 {
			end += pos
			next = end + 1
		} else {
			end = len(text)
		}
		line := strings.TrimSpace(stripLineNumber(text[pos:end]))
		switch {
		case len(line) == 64 && isBase64(line, 64) && !inside(pos):
			if runStart < 0 {
				runStart = pos
			}
			full++
		case runStart >= 0 && full >= 3 && line != "" && len(line) < 64 && isBase64(line, 1):
			// the short last line closes the body
			out = append(out, Finding{Kind: keyKind, Start: runStart, End: end})
			runStart, full = -1, 0
		default:
			if runStart >= 0 && full >= 3 {
				out = append(out, Finding{Kind: keyKind, Start: runStart, End: pos - 1})
			}
			runStart, full = -1, 0
		}
		pos = next
	}
	if runStart >= 0 && full >= 3 {
		out = append(out, Finding{Kind: keyKind, Start: runStart, End: len(text)})
	}
	return out
}

func lineStart(text string, i int) int { return strings.LastIndexByte(text[:i], '\n') + 1 }

// stripLineNumber drops a viewer's line-number prefix ("  12→", "12\t",
// "12: ").
func stripLineNumber(s string) string {
	t := strings.TrimLeft(s, " \t")
	d := 0
	for d < len(t) && t[d] >= '0' && t[d] <= '9' {
		d++
	}
	if d == 0 {
		return s
	}
	rest := t[d:]
	for _, sep := range []string{"→", "\t", ": ", "|", " "} {
		if strings.HasPrefix(rest, sep) {
			return rest[len(sep):]
		}
	}
	return s
}

// isBase64 reports whether s is at least min characters of the base64
// alphabet, padding included.
func isBase64(s string, min int) bool {
	if len(s) < min {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/' || c == '=') {
			return false
		}
	}
	return true
}
