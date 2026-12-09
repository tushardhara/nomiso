// Package entrycheck holds the rules a new entry must pass before it is stored,
// whichever route it came by (PRD sections 6, 8 and 10.3): sync_research over
// MCP, the paste box on the web, and POST /api/captures from `nomiso flush`
// check entries the same way, and the CLI checks what it uploads with the
// same rules before it sends anything.
//
// It imports only the standard library and internal/redact, so the nomiso
// CLI binary does not carry the server's SQLite. Entry is defined here and
// store.NewEntry is the same type.
package entrycheck

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tushardhara/nomiso/internal/redact"
)

// Limits (PRD sections 6 and 8). The entries table's CHECK constraints hold
// the same lengths.
const (
	MaxPerCapture      = 10 // entries in one sync, one shared paste or one CLI batch
	MaxTitle           = 140
	MaxBody            = 1500
	MaxDetail          = 8000
	MaxSourceRef       = 200 // longer chat titles are cut, not refused
	MaxConversationKey = 128
)

var (
	// Kinds are the values of entries.kind.
	Kinds = []string{"finding", "hypothesis", "experiment", "decision", "question"}
	// Evidences are the values of entries.evidence.
	Evidences = []string{"ai_suggestion", "external_claim", "observation", "tested"}
)

// Entry is one entry about to be stored (store.NewEntry is an alias of it).
type Entry struct {
	Kind, Evidence, Title, Body, Detail string
	// ThreadHint is a thread id or title an assistant suggested for the
	// entry (sync_research's thread_hint). It is not stored on the entry:
	// it goes, as a hint, with the entry's job place when the entry is
	// shared (store's entryShared). It is not part of what identifies a
	// request (json "-"), and DedupeKey never sees it.
	ThreadHint string `json:"-"`
}

// Check trims an entry (the title to one line, the rest at both ends) and
// returns it, or an error that says what is wrong without quoting the text.
// Its thread hint, and extra, other text sent with the entry, are checked for
// credentials too (PRD 10.3: rejected on match); the hint is kept as sent.
func Check(e Entry, extra ...string) (Entry, error) {
	ne := Entry{Kind: strings.TrimSpace(e.Kind), Evidence: strings.TrimSpace(e.Evidence),
		Title: Clean(e.Title), Body: strings.TrimSpace(e.Body), Detail: strings.TrimSpace(e.Detail), ThreadHint: e.ThreadHint}
	switch {
	case !slices.Contains(Kinds, ne.Kind):
		return Entry{}, fmt.Errorf("kind %q is not one of %s", ne.Kind, strings.Join(Kinds, ", "))
	case !slices.Contains(Evidences, ne.Evidence):
		return Entry{}, fmt.Errorf("evidence %q is not one of %s", ne.Evidence, strings.Join(Evidences, ", "))
	case ne.Title == "":
		return Entry{}, errors.New("title is empty")
	case ne.Body == "":
		return Entry{}, errors.New("body is empty")
	case utf8.RuneCountInString(ne.Title) > MaxTitle:
		return Entry{}, fmt.Errorf("title is longer than %d characters", MaxTitle)
	case utf8.RuneCountInString(ne.Body) > MaxBody:
		return Entry{}, fmt.Errorf("body is longer than %d characters", MaxBody)
	case utf8.RuneCountInString(ne.Detail) > MaxDetail:
		return Entry{}, fmt.Errorf("detail is longer than %d characters", MaxDetail)
	}
	text := strings.Join(append([]string{ne.Title, ne.Body, ne.Detail, ne.ThreadHint}, extra...), "\n")
	k := redact.Kinds(text)
	if u := redact.Unescape(text); len(k) == 0 && u != text {
		k = redact.Kinds(u) // {\"password\": \"…\"}
	}
	if len(k) > 0 {
		return Entry{}, fmt.Errorf("it looks like it contains a credential (%s); remove it and try again", strings.Join(k, ", "))
	}
	return ne, nil
}

// CheckAll checks one request's entries: 1 to MaxPerCapture of them, each
// passing Check. Any problem refuses the whole request, naming the entry
// (sync_research and POST /api/captures).
func CheckAll(in []Entry) ([]Entry, error) {
	if len(in) < 1 || len(in) > MaxPerCapture {
		return nil, fmt.Errorf("send 1 to %d entries in one call, not %d; nothing was saved", MaxPerCapture, len(in))
	}
	out := make([]Entry, len(in))
	for i, e := range in {
		ne, err := Check(e)
		if err != nil {
			return nil, fmt.Errorf("entry %d: %v. Nothing was saved", i+1, err)
		}
		out[i] = ne
	}
	return out, nil
}

// SourceRef cleans a chat title or other source reference and cuts it to
// MaxSourceRef characters.
func SourceRef(s string) string { return Cut(Clean(s), MaxSourceRef) }

// ConversationKey trims a conversation key and refuses one that is too long
// or holds control characters.
func ConversationKey(s string) (string, error) {
	k := strings.TrimSpace(s)
	if n := utf8.RuneCountInString(k); n > MaxConversationKey || strings.IndexFunc(k, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("conversation_key must be at most %d characters, with no control characters; nothing was saved", MaxConversationKey)
	}
	return k, nil
}

// Credentials refuses a named field (source_ref, conversation_key) that
// looks like it holds a credential, naming the kind only.
func Credentials(name, v string) error {
	if k := redact.Kinds(v); len(k) > 0 {
		return fmt.Errorf("%s looks like it contains a credential (%s); remove it and try again. Nothing was saved", name, strings.Join(k, ", "))
	}
	return nil
}

// Clean trims s and folds runs of white space into one space: titles and
// chat titles are one line.
func Clean(s string) string { return strings.Join(strings.Fields(s), " ") }

// Cut shortens s to at most n characters.
func Cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// DedupeKey is what two entries of one conversation must share to count as
// the same: the kind and the title, lower case, with punctuation and runs of
// space ignored.
//
// Do not change what it returns: withdrawn entries are matched only by a
// salted hash of it (store migration 0006), so a new key would let every
// withdrawn entry be saved again. That is also why it keeps splitting on
// combining marks, unlike store.FTSQuery.
func DedupeKey(kind, title string) string {
	words := strings.FieldsFunc(strings.ToLower(title), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	return kind + "\x00" + strings.Join(words, " ")
}
