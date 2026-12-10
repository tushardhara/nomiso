package redact

import (
	"slices"
	"strings"
	"testing"
)

// pemBody is made-up base64 in PEM's 64-column lines, assembled at run time.
func pemBody(lines int) []string {
	out := make([]string, lines)
	for i := range out {
		out[i] = strings.Repeat("Qk"+string(rune('a'+i%26))+"7x", 13)[:64]
	}
	return out
}

func pemBlock(kind string, lines int) string {
	return "-----BEGIN " + kind + "PRIVATE KEY-----\n" + strings.Join(pemBody(lines), "\n") + "\nQkZ7xQ==\n-----END " + kind + "PRIVATE KEY-----"
}

// Redact removes the key, not only its BEGIN line: `cat id_rsa` must not
// send the base64 body on (PRD 10.3).
func TestRedactsPrivateKeyBody(t *testing.T) {
	body := pemBody(12)
	for name, c := range map[string]struct {
		text      string
		keep      []string // text that must survive
		wantKinds bool     // Kinds (server refusal) finds it
	}{
		"whole block": {"$ cat ~/.ssh/id_rsa\n" + pemBlock("RSA ", 12) + "\n$ echo done", []string{"$ cat ~/.ssh/id_rsa", "$ echo done"}, true},
		"openssh":     {pemBlock("OPENSSH ", 12) + " trailing words", []string{" trailing words"}, true},
		"cut before END": {"Result: -----BEGIN PRIVATE KEY-----\n" + strings.Join(body[:6], "\n") + "\n" + body[6][:20],
			[]string{"Result: "}, true},
		"starts inside the block": {strings.Join(body[3:], "\n") + "\n-----END RSA PRIVATE KEY-----\nnext line",
			[]string{"next line"}, true},
		"numbered lines": {"     1→-----BEGIN EC PRIVATE KEY-----\n     2→" + body[0] + "\n     3→" + body[1] + "\n     4→-----END EC PRIVATE KEY-----\n     5→",
			[]string{"     5→"}, true},
		"body alone": {"key material:\n" + strings.Join(body[:5], "\n") + "\nQkZ7xQ==\nend of output", []string{"key material:", "end of output"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			got := Redact(c.text)
			for _, line := range body {
				if strings.Contains(got, line[:24]) {
					t.Fatalf("key body survived:\n%s", got)
				}
			}
			if strings.Contains(got, "PRIVATE KEY") || !strings.Contains(got, "[redacted private key]") {
				t.Fatalf("Redact = %q", got)
			}
			for _, k := range c.keep {
				if !strings.Contains(got, k) {
					t.Fatalf("lost %q: %q", k, got)
				}
			}
			if has := slices.Contains(Kinds(c.text), "private key"); has != c.wantKinds {
				t.Fatalf("Kinds = %v", Kinds(c.text))
			}
		})
	}
}

// The server refuses a key whose BEGIN line was cut off: its END line is
// enough.
func TestFindsPrivateKeyEndLine(t *testing.T) {
	text := strings.Join(pemBody(3), "\n") + "\n-----END OPENSSH PRIVATE KEY-----"
	if k := Kinds(text); !slices.Equal(k, []string{"private key"}) {
		t.Fatalf("Kinds = %v", k)
	}
	if k := Kinds("-----END CERTIFICATE-----"); len(k) != 0 {
		t.Fatalf("a certificate's END line: %v", k)
	}
}

// Ordinary base64 and short lines are not a key body.
func TestKeepsOrdinaryBase64(t *testing.T) {
	for _, text := range []string{
		"sha256: 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
		"data:image/png;base64," + strings.Repeat("iVBORw0KGgo", 30),
		strings.Repeat("short base64 line QkZ7xQ==\n", 5),
	} {
		if got := Redact(text); got != text {
			t.Errorf("Redact changed %q to %q", text[:30], got)
		}
	}
}
