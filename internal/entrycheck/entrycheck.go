// Package entrycheck holds the rules a new entry must pass before it is stored,
// whichever route it came by (PRD sections 6, 8 and 10.3): sync_research over
// MCP and the paste box on the web check entries the same way.
package entrycheck

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tushardhara/nomiso/internal/redact"
	"github.com/tushardhara/nomiso/internal/store"
)

// Limits (PRD sections 6 and 8). The entries table's CHECK constraints hold
// the same lengths.
const (
	MaxPerCapture = 10 // entries in one sync or one shared paste
	MaxTitle      = 140
	MaxBody       = 1500
	MaxDetail     = 8000
)

var (
	// Kinds are the values of entries.kind.
	Kinds = []string{"finding", "hypothesis", "experiment", "decision", "question"}
	// Evidences are the values of entries.evidence.
	Evidences = []string{"ai_suggestion", "external_claim", "observation", "tested"}
)

// Check trims an entry (the title to one line, the rest at both ends) and
// returns it, or an error that says what is wrong without quoting the text.
// extra holds other text sent with the entry, such as a thread hint, which is
// checked for credentials too (PRD 10.3: rejected on match).
func Check(e store.NewEntry, extra ...string) (store.NewEntry, error) {
	ne := store.NewEntry{Kind: strings.TrimSpace(e.Kind), Evidence: strings.TrimSpace(e.Evidence),
		Title: Clean(e.Title), Body: strings.TrimSpace(e.Body), Detail: strings.TrimSpace(e.Detail)}
	switch {
	case !slices.Contains(Kinds, ne.Kind):
		return store.NewEntry{}, fmt.Errorf("kind %q is not one of %s", ne.Kind, strings.Join(Kinds, ", "))
	case !slices.Contains(Evidences, ne.Evidence):
		return store.NewEntry{}, fmt.Errorf("evidence %q is not one of %s", ne.Evidence, strings.Join(Evidences, ", "))
	case ne.Title == "":
		return store.NewEntry{}, errors.New("title is empty")
	case ne.Body == "":
		return store.NewEntry{}, errors.New("body is empty")
	case utf8.RuneCountInString(ne.Title) > MaxTitle:
		return store.NewEntry{}, fmt.Errorf("title is longer than %d characters", MaxTitle)
	case utf8.RuneCountInString(ne.Body) > MaxBody:
		return store.NewEntry{}, fmt.Errorf("body is longer than %d characters", MaxBody)
	case utf8.RuneCountInString(ne.Detail) > MaxDetail:
		return store.NewEntry{}, fmt.Errorf("detail is longer than %d characters", MaxDetail)
	}
	text := append([]string{ne.Title, ne.Body, ne.Detail}, extra...)
	if k := redact.Kinds(strings.Join(text, "\n")); len(k) > 0 {
		return store.NewEntry{}, fmt.Errorf("it looks like it contains a credential (%s); remove it and try again", strings.Join(k, ", "))
	}
	return ne, nil
}

// Clean trims s and folds runs of white space into one space: titles and
// chat titles are one line.
func Clean(s string) string { return strings.Join(strings.Fields(s), " ") }
