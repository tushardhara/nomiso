package entrycheck

import (
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/store"
)

func TestCheckTrims(t *testing.T) {
	got, err := Check(store.NewEntry{Kind: " finding ", Evidence: "tested\n", Title: "  CDN   cache\nhit rate ",
		Body: "\n It went up. \n", Detail: "  numbers  "})
	if err != nil {
		t.Fatal(err)
	}
	want := store.NewEntry{Kind: "finding", Evidence: "tested", Title: "CDN cache hit rate", Body: "It went up.", Detail: "numbers"}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestCheckRefuses(t *testing.T) {
	ok := store.NewEntry{Kind: "finding", Evidence: "tested", Title: "t", Body: "b"}
	with := func(f func(*store.NewEntry)) store.NewEntry { e := ok; f(&e); return e }
	fakeKey := "ghp_" + strings.Repeat("a1", 18)
	for name, tc := range map[string]struct {
		e     store.NewEntry
		extra []string
		want  string
	}{
		"kind":         {with(func(e *store.NewEntry) { e.Kind = "rumour" }), nil, `kind "rumour" is not one of`},
		"evidence":     {with(func(e *store.NewEntry) { e.Evidence = "approved" }), nil, `evidence "approved" is not one of`},
		"empty title":  {with(func(e *store.NewEntry) { e.Title = "  " }), nil, "title is empty"},
		"empty body":   {with(func(e *store.NewEntry) { e.Body = "\n" }), nil, "body is empty"},
		"long title":   {with(func(e *store.NewEntry) { e.Title = strings.Repeat("é", MaxTitle+1) }), nil, "title is longer than 140"},
		"long body":    {with(func(e *store.NewEntry) { e.Body = strings.Repeat("b", MaxBody+1) }), nil, "body is longer than 1500"},
		"long detail":  {with(func(e *store.NewEntry) { e.Detail = strings.Repeat("d", MaxDetail+1) }), nil, "detail is longer than 8000"},
		"key in body":  {with(func(e *store.NewEntry) { e.Body = "token " + fakeKey }), nil, "credential (GitHub token)"},
		"key in extra": {ok, []string{fakeKey}, "credential (GitHub token)"},
	} {
		_, err := Check(tc.e, tc.extra...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
		if err != nil && strings.Contains(err.Error(), fakeKey) {
			t.Errorf("%s: the error quotes the key", name)
		}
	}
}

func TestCheckAcceptsLimits(t *testing.T) {
	e := store.NewEntry{Kind: "decision", Evidence: "ai_suggestion", Title: strings.Repeat("é", MaxTitle),
		Body: strings.Repeat("b", MaxBody), Detail: strings.Repeat("d", MaxDetail)}
	if _, err := Check(e); err != nil {
		t.Fatal(err)
	}
	// "risk-free" is not a key (PRD 10.3).
	if _, err := Check(store.NewEntry{Kind: "finding", Evidence: "observation", Title: "risk-free", Body: "a risk-free rollout"}); err != nil {
		t.Fatal(err)
	}
}
