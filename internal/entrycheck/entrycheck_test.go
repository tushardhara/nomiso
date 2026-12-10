package entrycheck

import (
	"encoding/json"
	"strings"
	"testing"
)

// The tests use Entry, not store.NewEntry: store imports this package (its
// NewEntry is an alias of Entry), so importing store here would be a cycle.

func TestCheckTrims(t *testing.T) {
	got, err := Check(Entry{Kind: " finding ", Evidence: "tested\n", Title: "  CDN   cache\nhit rate ",
		Body: "\n It went up. \n", Detail: "  numbers  "})
	if err != nil {
		t.Fatal(err)
	}
	want := Entry{Kind: "finding", Evidence: "tested", Title: "CDN cache hit rate", Body: "It went up.", Detail: "numbers"}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestCheckRefuses(t *testing.T) {
	ok := Entry{Kind: "finding", Evidence: "tested", Title: "t", Body: "b"}
	with := func(f func(*Entry)) Entry { e := ok; f(&e); return e }
	fakeKey := "ghp_" + strings.Repeat("a1", 18)
	for name, tc := range map[string]struct {
		e     Entry
		extra []string
		want  string
	}{
		"kind":         {with(func(e *Entry) { e.Kind = "rumour" }), nil, `kind "rumour" is not one of`},
		"evidence":     {with(func(e *Entry) { e.Evidence = "approved" }), nil, `evidence "approved" is not one of`},
		"empty title":  {with(func(e *Entry) { e.Title = "  " }), nil, "title is empty"},
		"empty body":   {with(func(e *Entry) { e.Body = "\n" }), nil, "body is empty"},
		"long title":   {with(func(e *Entry) { e.Title = strings.Repeat("é", MaxTitle+1) }), nil, "title is longer than 140"},
		"long body":    {with(func(e *Entry) { e.Body = strings.Repeat("b", MaxBody+1) }), nil, "body is longer than 1500"},
		"long detail":  {with(func(e *Entry) { e.Detail = strings.Repeat("d", MaxDetail+1) }), nil, "detail is longer than 8000"},
		"key in body":  {with(func(e *Entry) { e.Body = "token " + fakeKey }), nil, "credential (GitHub token)"},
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
	e := Entry{Kind: "decision", Evidence: "ai_suggestion", Title: strings.Repeat("é", MaxTitle),
		Body: strings.Repeat("b", MaxBody), Detail: strings.Repeat("d", MaxDetail)}
	if _, err := Check(e); err != nil {
		t.Fatal(err)
	}
	// "risk-free" is not a key (PRD 10.3).
	if _, err := Check(Entry{Kind: "finding", Evidence: "observation", Title: "risk-free", Body: "a risk-free rollout"}); err != nil {
		t.Fatal(err)
	}
}

// A credential written as an escaped JSON string (\"password\": \"…\") is
// refused like an unescaped one.
func TestCheckRefusesEscapedCredentials(t *testing.T) {
	for _, detail := range []string{
		`{\"password\": \"S3cret!pw9\"}`,
		`export API_TOKEN=\"tok_8Hq2Lz9Xw4Rm\"`,
		`{\'client_secret\': \'Zk3x9Qp2Lm7vB4nW\'}`,
	} {
		_, err := Check(Entry{Kind: "finding", Evidence: "observation", Title: "t", Body: "b", Detail: detail})
		if err == nil || !strings.Contains(err.Error(), "credential") {
			t.Errorf("%s: err = %v", detail, err)
		}
	}
	// Escaped quotes around ordinary text are fine.
	if _, err := Check(Entry{Kind: "finding", Evidence: "observation", Title: "t", Body: `she said \"ship it\"`}); err != nil {
		t.Fatal(err)
	}
}

// CheckAll refuses the whole request on one bad entry, naming it. A
// credential in the thread hint counts, and the hint is kept as sent.
func TestCheckAll(t *testing.T) {
	ok := Entry{Kind: "finding", Evidence: "tested", Title: " t ", Body: "b", ThreadHint: " Cache work "}
	got, err := CheckAll([]Entry{ok, ok})
	if err != nil || len(got) != 2 || got[0].Title != "t" || got[1].ThreadHint != " Cache work " {
		t.Fatalf("got %+v, %v", got, err)
	}
	key := "gh" + "p_" + strings.Repeat("aB3dE6", 6)
	bad := ok
	bad.ThreadHint = key
	if _, err := CheckAll([]Entry{ok, bad}); err == nil || !strings.Contains(err.Error(), "entry 2: ") ||
		!strings.Contains(err.Error(), "GitHub token") || !strings.Contains(err.Error(), "Nothing was saved") || strings.Contains(err.Error(), key) {
		t.Fatalf("err = %v", err)
	}
	if _, err := CheckAll(nil); err == nil || !strings.Contains(err.Error(), "1 to 10") {
		t.Fatalf("no entries: %v", err)
	}
	if _, err := CheckAll(make([]Entry, MaxPerCapture+1)); err == nil || !strings.Contains(err.Error(), "1 to 10") {
		t.Fatalf("11 entries: %v", err)
	}
}

// The thread hint is not part of an entry's identity: it is left out of
// JSON (which request idempotency keys hash) and DedupeKey never sees it.
func TestThreadHintLeftOutOfKeys(t *testing.T) {
	e := Entry{Kind: "finding", Evidence: "tested", Title: "Cache cuts p95", Body: "b", Detail: "d"}
	h := e
	h.ThreadHint = "Latency work"
	a, err := json.Marshal([]Entry{e})
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal([]Entry{h})
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) || strings.Contains(string(b), "Latency") {
		t.Fatalf("JSON differs with a hint:\n%s\n%s", a, b)
	}
	want := `[{"Kind":"finding","Evidence":"tested","Title":"Cache cuts p95","Body":"b","Detail":"d"}]`
	if string(a) != want {
		t.Fatalf("JSON = %s, want %s (idempotency keys hash it)", a, want)
	}
}

func TestMetaFields(t *testing.T) {
	if got := SourceRef("  a\n b  " + strings.Repeat("x", 300)); len([]rune(got)) != MaxSourceRef || !strings.HasPrefix(got, "a b ") {
		t.Fatalf("SourceRef = %q", got)
	}
	if k, err := ConversationKey("  abc "); err != nil || k != "abc" {
		t.Fatalf("ConversationKey = %q, %v", k, err)
	}
	if _, err := ConversationKey(strings.Repeat("k", MaxConversationKey+1)); err == nil {
		t.Fatal("long key accepted")
	}
	if _, err := ConversationKey("a\x00b"); err == nil {
		t.Fatal("control character accepted")
	}
	if err := Credentials("source_ref", "repo session 1"); err != nil {
		t.Fatal(err)
	}
	if err := Credentials("source_ref", "postgres://app:Xk29fq@db.example.com/x"); err == nil || !strings.Contains(err.Error(), "source_ref") {
		t.Fatalf("credential in source_ref: %v", err)
	}
	if DedupeKey("finding", "Cache, cuts!") != DedupeKey("finding", " cache cuts ") {
		t.Fatal("dedupe key depends on case or punctuation")
	}
	if Cut("héllo", 2) != "hé" {
		t.Fatal("Cut counts bytes")
	}
}

// DedupeKey must never change (withdrawn tombstones hold a hash of it).
func TestDedupeKeyIsStable(t *testing.T) {
	for in, want := range map[[2]string]string{
		{"finding", "Cache cuts p95 latency!"}: "finding\x00cache cuts p95 latency",
		{"question", "  Naïve   café? "}:       "question\x00naïve café",
		{"decision", "éclair"}:                "decision\x00e clair", // a combining mark splits, unlike store.FTSQuery
	} {
		if got := DedupeKey(in[0], in[1]); got != want {
			t.Errorf("DedupeKey(%q, %q) = %q, want %q", in[0], in[1], got, want)
		}
	}
}
