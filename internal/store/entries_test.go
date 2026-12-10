package store

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func addPeople(t *testing.T, s *Store, names ...string) []Person {
	t.Helper()
	var out []Person
	for _, n := range names {
		p, err := s.AddPerson(context.Background(), n, n+"@example.com")
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func lowerTitle(kind, title string) string {
	return kind + "|" + strings.ToLower(strings.TrimSpace(title))
}

func capture(p Person, key string, share bool, entries ...NewEntry) NewCapture {
	consent := ConsentNone
	if share {
		consent = ConsentExplicit
	}
	return NewCapture{PersonID: p.ID, Via: "mcp", Source: "claude-chat", SourceRef: "test chat", Consent: consent,
		Share: share, IdempotencyKey: key, Entries: entries, DedupeKey: lowerTitle}
}

func finding(title, body string) NewEntry {
	return NewEntry{Kind: "finding", Evidence: "observation", Title: title, Body: body}
}

func countRows(t *testing.T, s *Store, q string, args ...any) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRowContext(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSaveCaptureSharedAndDraft(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ada := addPeople(t, s, "ada")[0]

	shared, err := s.SaveCapture(ctx, capture(ada, "k1", true, finding("Pricing confuses users", "Two made-up users got lost.")))
	if err != nil {
		t.Fatal(err)
	}
	draft, err := s.SaveCapture(ctx, capture(ada, "k2", false, NewEntry{Kind: "decision", Evidence: "ai_suggestion",
		Title: "Keep a free tier", Body: "Proposed: keep it.", Detail: "Method: none"}))
	if err != nil {
		t.Fatal(err)
	}
	if shared.Repeated || len(shared.Entries) != 1 || shared.Entries[0].Status != StatusShared {
		t.Fatalf("shared result = %+v", shared)
	}
	if draft.Entries[0].Status != StatusDraft || draft.Entries[0].Kind != "decision" {
		t.Fatalf("draft result = %+v", draft)
	}
	// Every entry that becomes shared has shared_at (the digest lists by it);
	// a draft has none. A decision is never stored as confirmed.
	var sharedAt, draftAt *string
	var confirmed *int64
	if err := s.DB.QueryRow(`SELECT shared_at FROM entries WHERE id = ?`, shared.Entries[0].ID).Scan(&sharedAt); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.QueryRow(`SELECT shared_at, confirmed_by FROM entries WHERE id = ?`, draft.Entries[0].ID).Scan(&draftAt, &confirmed); err != nil {
		t.Fatal(err)
	}
	if sharedAt == nil || *sharedAt != s.Now() || draftAt != nil || confirmed != nil {
		t.Fatalf("shared_at = %v, draft shared_at = %v, confirmed_by = %v", sharedAt, draftAt, confirmed)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM captures WHERE consent = 'explicit' AND source = 'claude-chat' AND source_ref = 'test chat'`); n != 1 {
		t.Fatalf("explicit captures = %d", n)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM captures WHERE consent = 'none'`); n != 1 {
		t.Fatalf("consent none captures = %d", n)
	}
	// Audited with ids only: no entry text.
	var target string
	if err := s.DB.QueryRow(`SELECT target FROM audit WHERE action = 'capture.save' AND person_id = ? ORDER BY id LIMIT 1`, ada.ID).Scan(&target); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(target, "Pricing") || !strings.Contains(target, "shared") {
		t.Fatalf("audit target = %q", target)
	}
}

// The time a save is stamped with is read inside its write transaction. A
// digest whose period ends at time T commits while the save waits for the
// write lock; the save must then be stamped at T or later, so the next
// period (which starts at T) has it. Stamped before the wait, it would fall
// in a period that is already closed, and no digest would ever list it.
func TestSaveCaptureTimeTakenInsideTransaction(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	clock := testNow
	read := make(chan struct{}, 1)
	s, err := Open(ctx, t.TempDir()+"/n.db", WithClock(func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		select {
		case read <- struct{}{}:
		default:
		}
		return clock
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ada := addPeople(t, s, "ada")[0]
	select {
	case <-read:
	default:
	}

	// _txlock=immediate: this holds the write lock, like a digest being made.
	blocker, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	type saved struct {
		res CaptureResult
		err error
	}
	done := make(chan saved, 1)
	go func() {
		r, err := s.SaveCapture(ctx, capture(ada, "race", true, finding("Shared while a digest runs", "b")))
		done <- saved{r, err}
	}()
	// Before the fix the save reads the clock at once, before it waits for the
	// lock; after it, the clock is not read until the lock is won.
	select {
	case <-read:
	case <-time.After(200 * time.Millisecond):
	}
	mu.Lock()
	clock = clock.Add(time.Minute)
	mu.Unlock()
	if err := blocker.Commit(); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil {
		t.Fatal(got.err)
	}
	want := fmtTime(testNow.Add(time.Minute))
	if n := countRows(t, s, `SELECT COUNT(*) FROM entries e JOIN captures c ON c.id = e.capture_id
		WHERE e.id = ? AND e.shared_at = ? AND e.created = ? AND c.created = ?`, got.res.Entries[0].ID, want, want, want); n != 1 {
		var sharedAt string
		_ = s.DB.QueryRow(`SELECT shared_at FROM entries WHERE id = ?`, got.res.Entries[0].ID).Scan(&sharedAt)
		t.Fatalf("shared_at = %s, want %s (the time the save won the write lock)", sharedAt, want)
	}
}

func TestSaveCaptureRepeatedKey(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]
	nc := capture(ada, "same-key", true, finding("One", "b"), finding("Two", "b"))
	first, err := s.SaveCapture(ctx, nc)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.SaveCapture(ctx, nc)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Repeated || again.CaptureID != first.CaptureID || len(again.Entries) != 2 ||
		again.Entries[0].ID != first.Entries[0].ID || again.Entries[1].ID != first.Entries[1].ID {
		t.Fatalf("repeat = %+v, first = %+v", again, first)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM entries`); n != 2 {
		t.Fatalf("entries = %d, want 2", n)
	}
	// Another person's key is never answered from.
	other := nc
	other.PersonID = bo.ID
	if _, err := s.SaveCapture(ctx, other); !errors.Is(err, ErrKeyInUse) {
		t.Fatalf("other person's key: err = %v", err)
	}
	// After a withdrawal the replay reports today's status, and no text.
	if _, err := s.WithdrawEntry(ctx, ada.ID, first.Entries[0].ID, "mcp"); err != nil {
		t.Fatal(err)
	}
	again, err = s.SaveCapture(ctx, nc)
	if err != nil {
		t.Fatal(err)
	}
	if e := again.Entries[0]; e.Status != StatusWithdrawn || e.Title != "" {
		t.Fatalf("replay after withdrawal = %+v", e)
	}
}

func TestSaveCaptureConversationDuplicates(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]

	c1 := capture(ada, "c1", true, finding("Pricing confuses users", "first"))
	c1.ConversationKey = "chat-1"
	r1, err := s.SaveCapture(ctx, c1)
	if err != nil {
		t.Fatal(err)
	}

	// Same kind and title (by DedupeKey) plus one new entry, twice in the
	// same call: the first is a duplicate of r1, the new one is saved once.
	c2 := capture(ada, "c2", true, finding("  PRICING confuses users ", "second"), finding("New", "x"), finding("new", "y"))
	c2.ConversationKey = "chat-1"
	r2, err := s.SaveCapture(ctx, c2)
	if err != nil {
		t.Fatal(err)
	}
	if !r2.Entries[0].Duplicate || r2.Entries[0].ID != r1.Entries[0].ID || r2.Entries[0].Status != StatusShared {
		t.Fatalf("entry 1 = %+v, want duplicate of %d", r2.Entries[0], r1.Entries[0].ID)
	}
	if r2.Entries[1].Duplicate || !r2.Entries[2].Duplicate || r2.Entries[2].ID != r2.Entries[1].ID {
		t.Fatalf("entries 2 and 3 = %+v %+v", r2.Entries[1], r2.Entries[2])
	}
	// Its replay returns the same ids and flags.
	again, err := s.SaveCapture(ctx, c2)
	if err != nil {
		t.Fatal(err)
	}
	for i := range r2.Entries {
		if again.Entries[i].ID != r2.Entries[i].ID || again.Entries[i].Duplicate != r2.Entries[i].Duplicate {
			t.Fatalf("replay entry %d = %+v, want %+v", i, again.Entries[i], r2.Entries[i])
		}
	}

	// A call where every entry is a duplicate stores nothing new.
	c3 := capture(ada, "c3", true, finding("pricing confuses users", "third"))
	c3.ConversationKey = "chat-1"
	r3, err := s.SaveCapture(ctx, c3)
	if err != nil {
		t.Fatal(err)
	}
	if !r3.Entries[0].Duplicate {
		t.Fatalf("all-duplicate call = %+v", r3)
	}

	// Another conversation, or another person with the same key, is not a
	// duplicate: B never learns what A saved.
	c4 := capture(ada, "c4", true, finding("Pricing confuses users", "other chat"))
	c4.ConversationKey = "chat-2"
	c5 := capture(bo, "c5", true, finding("Pricing confuses users", "bo's"))
	c5.ConversationKey = "chat-1"
	for _, c := range []NewCapture{c4, c5} {
		r, err := s.SaveCapture(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		if r.Entries[0].Duplicate {
			t.Fatalf("%s: marked duplicate: %+v", c.IdempotencyKey, r)
		}
	}

	// Withdrawn stays withdrawn: the next cumulative sync from the chat sends
	// it again, and it is reported as the withdrawn entry, not saved again,
	// while the new entry beside it is saved.
	if _, err := s.WithdrawEntry(ctx, ada.ID, r1.Entries[0].ID, "mcp"); err != nil {
		t.Fatal(err)
	}
	c6 := capture(ada, "c6", true, finding("Pricing confuses users", "after withdrawal"), finding("Newer", "z"),
		finding(" PRICING confuses users", "twice in one call"))
	c6.ConversationKey = "chat-1"
	r6, err := s.SaveCapture(ctx, c6)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{0, 2} {
		if e := r6.Entries[i]; !e.Duplicate || e.ID != r1.Entries[0].ID || e.Status != StatusWithdrawn || e.Title != "" {
			t.Fatalf("entry %d after withdrawal = %+v, want the withdrawn entry %d", i+1, e, r1.Entries[0].ID)
		}
	}
	if r6.Entries[1].Duplicate || r6.Entries[1].Status != StatusShared {
		t.Fatalf("new entry beside it = %+v", r6.Entries[1])
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM entries`); n != 5 {
		t.Fatalf("entries = %d, want 5", n)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM entries WHERE body = 'after withdrawal' OR body = 'twice in one call'`); n != 0 {
		t.Fatal("withdrawn entry saved again")
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM captures WHERE conversation_key = 'chat-1'`); n != 5 {
		t.Fatalf("captures with the key = %d", n)
	}
	// Only this person's withdrawals in this chat count: bo's entry and
	// ada's entry from chat-2 with the same title are untouched by it.
	for _, c := range []NewCapture{c4, c5} {
		c.IdempotencyKey += "-again"
		r, err := s.SaveCapture(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		if r.Entries[0].Status != StatusShared {
			t.Fatalf("%s after ada's withdrawal in chat-1 = %+v", c.IdempotencyKey, r.Entries[0])
		}
	}
}

// A call that shares now and repeats the person's own draft from the same
// conversation shares that draft, in the same transaction, with shared_at
// set to then. A draft call that repeats it changes nothing.
func TestSaveCaptureSharesOwnDraft(t *testing.T) {
	clock := testNow
	s, err := Open(context.Background(), t.TempDir()+"/n.db", WithClock(func() time.Time { return clock }))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	ada := addPeople(t, s, "ada")[0]
	save := func(key string, share bool, es ...NewEntry) CaptureResult {
		t.Helper()
		c := capture(ada, key, share, es...)
		c.ConversationKey = "chat-1"
		r, err := s.SaveCapture(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	d := save("d1", false, finding("Draft finding", "b"))
	clock = clock.Add(time.Hour)
	again := save("d2", false, finding("draft finding", "b"))
	if e := again.Entries[0]; !e.Duplicate || e.SharedNow || e.Status != StatusDraft {
		t.Fatalf("draft call repeating a draft = %+v", e)
	}
	clock = clock.Add(time.Hour)
	now := save("s1", true, finding("Draft finding", "b"), finding("DRAFT finding", "twice"), finding("Fresh", "c"))
	if e := now.Entries[0]; e.ID != d.Entries[0].ID || !e.Duplicate || !e.SharedNow || e.Status != StatusShared {
		t.Fatalf("share call repeating a draft = %+v", e)
	}
	if e := now.Entries[1]; e.ID != d.Entries[0].ID || !e.Duplicate || e.SharedNow || e.Status != StatusShared {
		t.Fatalf("second copy in the same call = %+v", e)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM entries WHERE id = ? AND status = 'shared' AND shared_at = ?`, d.Entries[0].ID, fmtTime(clock)); n != 1 {
		t.Fatal("draft not shared with shared_at = the time of the call")
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM entries`); n != 2 {
		t.Fatalf("entries = %d, want 2", n)
	}
	var target string
	if err := s.DB.QueryRow(`SELECT target FROM audit WHERE action = 'capture.save' ORDER BY id DESC LIMIT 1`).Scan(&target); err != nil {
		t.Fatal(err)
	}
	if want := "drafts shared [" + strconv.FormatInt(d.Entries[0].ID, 10) + "]"; !strings.Contains(target, want) {
		t.Fatalf("audit target = %q, want it to contain %q", target, want)
	}
	// Its replay reports the same.
	c := capture(ada, "s1", true, finding("Draft finding", "b"), finding("DRAFT finding", "twice"), finding("Fresh", "c"))
	c.ConversationKey = "chat-1"
	replay, err := s.SaveCapture(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if e := replay.Entries[0]; !replay.Repeated || !e.SharedNow || e.Status != StatusShared {
		t.Fatalf("replay = %+v", replay)
	}
}

// The tombstone that keeps a withdrawn entry withdrawn holds no text: a
// salted hash, its salt different in every row, kept by withdrawal.
func TestWithdrawalKeepsTextFreeTombstone(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ada := addPeople(t, s, "ada")[0]
	var ids []int64
	for _, key := range []string{"t1", "t2"} {
		c := capture(ada, key, true, finding("Churn secret plan", "b"))
		c.ConversationKey = "chat-" + key
		r, err := s.SaveCapture(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.Entries[0].ID)
	}
	plain := capture(ada, "t3", true, finding("No chat key", "b"))
	r, err := s.SaveCapture(ctx, plain)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.WithdrawEntry(ctx, ada.ID, ids[0], "mcp"); err != nil {
		t.Fatal(err)
	}
	var salts, hashes [2][]byte
	for i, id := range ids {
		if err := s.DB.QueryRow(`SELECT dedupe_salt, dedupe_hash FROM entries WHERE id = ?`, id).Scan(&salts[i], &hashes[i]); err != nil {
			t.Fatal(err)
		}
		if len(salts[i]) != 16 || len(hashes[i]) != 32 {
			t.Fatalf("entry %d: salt %d bytes, hash %d bytes", id, len(salts[i]), len(hashes[i]))
		}
		if strings.Contains(strings.ToLower(string(salts[i])+string(hashes[i])), "churn") {
			t.Fatalf("entry %d: tombstone holds the title", id)
		}
	}
	if string(salts[0]) == string(salts[1]) || string(hashes[0]) == string(hashes[1]) {
		t.Fatal("two rows with the same title share a salt or a hash")
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM entries WHERE id = ? AND dedupe_salt IS NULL AND dedupe_hash IS NULL`, r.Entries[0].ID); n != 1 {
		t.Fatal("entry saved without a conversation key has a tombstone")
	}
}

func TestConversationKeyLengthChecked(t *testing.T) {
	s := openTest(t)
	ada := addPeople(t, s, "ada")[0]
	c := capture(ada, "long", true, finding("t", "b"))
	c.ConversationKey = strings.Repeat("k", 129)
	if _, err := s.SaveCapture(context.Background(), c); err == nil {
		t.Fatal("129-character conversation key stored")
	}
}

func TestWithdrawEntry(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]
	r, err := s.SaveCapture(ctx, capture(ada, "w1", true, NewEntry{Kind: "finding", Evidence: "tested",
		Title: "Cache cuts latency", Body: "p95 under 300 ms", Detail: "Method: toy load test"}))
	if err != nil {
		t.Fatal(err)
	}
	id := r.Entries[0].ID

	// B cannot withdraw A's entry, and it answers like a missing id.
	if _, err := s.WithdrawEntry(ctx, bo.ID, id, "mcp"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other person's entry: err = %v", err)
	}
	if _, err := s.WithdrawEntry(ctx, bo.ID, 9999, "mcp"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing entry: err = %v", err)
	}
	if got := ftsMatch(t, s, "latency"); len(got) != 1 {
		t.Fatalf("entry gone from the index after a refused withdrawal: %v", got)
	}

	changed, err := s.WithdrawEntry(ctx, ada.ID, id, "mcp")
	if err != nil || !changed {
		t.Fatalf("withdraw = %v, %v", changed, err)
	}
	var status, title, body string
	var detail *string
	if err := s.DB.QueryRow(`SELECT status, title, body, detail FROM entries WHERE id = ?`, id).Scan(&status, &title, &body, &detail); err != nil {
		t.Fatal(err)
	}
	if status != StatusWithdrawn || title != "" || body != "" || detail != nil {
		t.Fatalf("after withdrawal: %s %q %q %v", status, title, body, detail)
	}
	for _, w := range []string{"latency", "p95", "method"} {
		if got := ftsMatch(t, s, w); len(got) != 0 {
			t.Fatalf("%q still in the index: %v", w, got)
		}
	}
	if changed, err := s.WithdrawEntry(ctx, ada.ID, id, "mcp"); err != nil || changed {
		t.Fatalf("second withdrawal = %v, %v", changed, err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM audit WHERE action = 'entry.withdraw' AND target LIKE ?`, "entry "+strconv.FormatInt(id, 10)+": %"); n != 1 {
		t.Fatalf("withdraw audit rows = %d, want 1", n)
	}
}

// searchSetup stores entries for ada and bo, shared and draft, one of them
// withdrawn, and returns the people.
func searchSetup(t *testing.T, s *Store, clock *time.Time) (ada, bo Person) {
	t.Helper()
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo = ps[0], ps[1]
	save := func(p Person, key string, share bool, e NewEntry) int64 {
		r, err := s.SaveCapture(ctx, capture(p, key, share, e))
		if err != nil {
			t.Fatal(err)
		}
		*clock = clock.Add(time.Hour)
		return r.Entries[0].ID
	}
	save(ada, "a1", true, finding("Pricing page confuses users", "Funnel drop-off at the pricing step."))
	save(ada, "a2", false, finding("Secret pricing draft", "Only ada sees this pricing draft."))
	save(bo, "b1", true, NewEntry{Kind: "experiment", Evidence: "tested", Title: "Pricing A/B test", Body: "Annual-first variant won on pricing."})
	save(bo, "b2", false, finding("Bo pricing draft", "Only bo sees this pricing draft."))
	w := save(bo, "b3", true, finding("Withdrawn pricing note", "Gone soon pricing."))
	if _, err := s.WithdrawEntry(ctx, bo.ID, w, "mcp"); err != nil {
		t.Fatal(err)
	}
	save(bo, "b4", true, NewEntry{Kind: "question", Evidence: "observation", Title: "Seat or usage billing?", Body: "Open question."})
	save(ada, "a3", true, NewEntry{Kind: "decision", Evidence: "observation", Title: "Keep a free tier", Body: "Proposed."})
	return ada, bo
}

func titles(hs []Hit) []string {
	var out []string
	for _, h := range hs {
		out = append(out, h.Title)
	}
	return out
}

func TestSearchVisibility(t *testing.T) {
	clock := testNow
	s, err := Open(context.Background(), t.TempDir()+"/n.db", WithClock(func() time.Time { return clock }))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	ada, bo := searchSetup(t, s, &clock)

	hits, err := s.Search(ctx, SearchQuery{ReaderID: ada.ID, Text: "pricing", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(titles(hits), "; ")
	for _, want := range []string{"Pricing page confuses users", "Secret pricing draft", "Pricing A/B test"} {
		if !strings.Contains(got, want) {
			t.Errorf("ada's search misses %q: %s", want, got)
		}
	}
	for _, never := range []string{"Bo pricing draft", "Withdrawn"} {
		if strings.Contains(got, never) {
			t.Errorf("ada's search shows %q: %s", never, got)
		}
	}
	for _, h := range hits {
		if h.Status == StatusDraft && h.Author != "ada" {
			t.Errorf("another person's draft returned: %+v", h)
		}
		if h.Snippet == "" || !strings.Contains(strings.ToLower(h.Snippet), "[pricing]") {
			t.Errorf("snippet = %q", h.Snippet)
		}
	}

	// The empty query lists, newest first, with the same visibility.
	recent, err := s.Search(ctx, SearchQuery{ReaderID: bo.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if got := titles(recent); len(got) != 5 || got[0] != "Keep a free tier" || got[1] != "Seat or usage billing?" ||
		strings.Contains(strings.Join(got, ";"), "Secret") {
		t.Fatalf("bo's recent = %v", got)
	}
	for i := 1; i < len(recent); i++ {
		if recent[i].Date > recent[i-1].Date {
			t.Fatalf("not newest first: %v", recent)
		}
	}

	// Filters: person, kind, only, since.
	byBo, _ := s.Search(ctx, SearchQuery{ReaderID: ada.ID, AuthorID: bo.ID, Limit: 10})
	if got := titles(byBo); len(got) != 2 || got[0] != "Seat or usage billing?" || got[1] != "Pricing A/B test" {
		t.Fatalf("ada asks what bo did: %v", got)
	}
	open, _ := s.Search(ctx, SearchQuery{ReaderID: ada.ID, Only: "open_questions", Limit: 10})
	unconfirmed, _ := s.Search(ctx, SearchQuery{ReaderID: ada.ID, Only: "unconfirmed_decisions", Limit: 10})
	exps, _ := s.Search(ctx, SearchQuery{ReaderID: ada.ID, Kind: "experiment", Text: "pricing", Limit: 10})
	if len(open) != 1 || len(unconfirmed) != 1 || len(exps) != 1 || exps[0].Evidence != "tested" {
		t.Fatalf("open %v, unconfirmed %v, experiments %v", titles(open), titles(unconfirmed), titles(exps))
	}
	since, _ := s.Search(ctx, SearchQuery{ReaderID: ada.ID, Since: testNow.Add(5 * time.Hour), Limit: 10})
	if got := titles(since); len(got) != 2 {
		t.Fatalf("since: %v", got)
	}
	if one, _ := s.Search(ctx, SearchQuery{ReaderID: ada.ID, Limit: 1}); len(one) != 1 {
		t.Fatalf("limit 1: %v", titles(one))
	}
	if _, err := s.Search(ctx, SearchQuery{ReaderID: ada.ID, Only: "conflicts", Limit: 1}); err == nil {
		t.Fatal("unknown filter accepted")
	}
}

// A combining mark is part of its word: "résumé" typed in decomposed form
// (NFD, e + U+0301) is one word, not "re" and "sume", and "aͅb" (U+0345
// between two letters) is one word, not two one-letter words that are
// dropped.
func TestSearchCombiningMarks(t *testing.T) {
	const nfd, ypo = "résumé", "aͅb"
	// The one-character rule counts letters and digits, not marks: "é" is
	// dropped whether it is typed composed or as e + U+0301, and marks alone
	// are no word.
	for in, want := range map[string]string{nfd: `"` + nfd + `"*`, ypo: `"` + ypo + `"*`, "Résumé": `"résumé"*`,
		"\u00e9": "", "e\u0301": "", "\u0345\u0345": "", "\u0301\u0301": "", "e\u0301 x": ""} {
		if got := FTSQuery(in); got != want {
			t.Errorf("FTSQuery(%q) = %q, want %q", in, got, want)
		}
	}
	clock := testNow
	s, err := Open(context.Background(), t.TempDir()+"/n.db", WithClock(func() time.Time { return clock }))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	ada := addPeople(t, s, "ada")[0]
	for i, e := range []NewEntry{
		finding("Résumé screening takes hours", "Made-up hiring notes."),
		finding("Protocol "+ypo+" is flaky", "Made-up."),
		finding("Research results", "Retention rebounds in week two."),
	} {
		if _, err := s.SaveCapture(ctx, capture(ada, "m"+strconv.Itoa(i), true, e)); err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(time.Hour)
	}
	for q, want := range map[string]string{nfd: "Résumé screening takes hours", "résumé": "Résumé screening takes hours", ypo: "Protocol " + ypo + " is flaky"} {
		hits, err := s.Search(ctx, SearchQuery{ReaderID: ada.ID, Text: q, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		if got := titles(hits); len(got) != 1 || got[0] != want || hits[0].Snippet == "" {
			t.Errorf("Search(%q) = %q, want only %q", q, got, want)
		}
	}
}

// Free text is never read as FTS5 syntax.
func TestSearchTextIsNotSyntax(t *testing.T) {
	clock := testNow
	s, err := Open(context.Background(), t.TempDir()+"/n.db", WithClock(func() time.Time { return clock }))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ada, _ := searchSetup(t, s, &clock)
	for _, q := range []string{`risk-free`, `title:pricing`, `"unbalanced`, `pricing AND`, `NOT pricing`, `*`, `pric*`,
		`NEAR(a b)`, `a OR`, `^pricing`, `(`, `'; DROP TABLE entries; --`, `ü ñ 日本`, `a`,
		"e\u0301", "\u0345\u0345", "\u0301\u0301", "x\u0301\u0301\u0301"} {
		if _, err := s.Search(context.Background(), SearchQuery{ReaderID: ada.ID, Text: q, Limit: 5}); err != nil {
			t.Errorf("Search(%q): %v", q, err)
		}
	}
	if got := FTSQuery(`pricing AND title:x "y`); got != `"pricing"* OR "and"* OR "title"*` {
		t.Fatalf("FTSQuery = %s", got)
	}
}
