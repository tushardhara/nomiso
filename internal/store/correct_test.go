package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/entrycheck"
)

func ptr(s string) *string { return &s }

func correction(p Person, id int64) Correction {
	return Correction{PersonID: p.ID, EntryID: id, Via: "mcp"}
}

func TestCorrectEntryRules(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]
	q := saveOne(t, s, ada, "q", true, NewEntry{Kind: "question", Evidence: "observation", Title: "Does it evict?", Body: "Asked twice."})
	if _, err := s.DB.ExecContext(ctx, `UPDATE entries SET resolved = 1, body = 'Asked twice.  ' WHERE id = ?`, q); err != nil {
		t.Fatal(err)
	}

	// Only the given fields change; the stored body keeps its spaces even
	// though Check would trim it.
	c := correction(ada, q)
	c.Title = ptr("  Does iOS evict the cache? ")
	res, err := s.CorrectEntry(ctx, c)
	if err != nil || len(res.Changed) != 1 || res.Changed[0] != "title" || res.ThreadStale {
		t.Fatalf("title = %+v, %v", res, err)
	}
	var title, body string
	var resolved bool
	if err := s.DB.QueryRowContext(ctx, `SELECT title, body, resolved FROM entries WHERE id = ?`, q).Scan(&title, &body, &resolved); err != nil {
		t.Fatal(err)
	}
	if title != "Does iOS evict the cache?" || body != "Asked twice.  " || !resolved {
		t.Fatalf("after title: %q %q resolved=%v", title, body, resolved)
	}
	// A question that stops being one is no longer resolved.
	c = correction(ada, q)
	c.Kind = ptr("finding")
	if _, err := s.CorrectEntry(ctx, c); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM entries WHERE id = ? AND kind = 'finding' AND resolved = 0`, q); n != 1 {
		t.Fatal("resolved kept on a finding")
	}

	// Refusals change nothing and are told apart: another person's entry is
	// not found, like a missing one.
	for name, tc := range map[string]struct {
		c    Correction
		want func(error) bool
	}{
		"other person": {with(correction(bo, q), func(c *Correction) { c.Title = ptr("Bo's now") }), func(err error) bool { return errors.Is(err, ErrNotFound) }},
		"missing":      {with(correction(ada, 999), func(c *Correction) { c.Title = ptr("x") }), func(err error) bool { return errors.Is(err, ErrNotFound) }},
		"credential": {with(correction(ada, q), func(c *Correction) { c.Title = ptr("password=hunter22x9") }), func(err error) bool {
			var inv *InvalidEntryError
			return errors.As(err, &inv) && strings.Contains(inv.Error(), "credential") && !strings.Contains(inv.Error(), "hunter22x9")
		}},
		// m1-capture's rule: an escaped credential counts too.
		"escaped credential": {with(correction(ada, q), func(c *Correction) { c.Detail = ptr(`{\"password\": \"S3cret!pw9\"}`) }), func(err error) bool {
			var inv *InvalidEntryError
			return errors.As(err, &inv) && strings.Contains(inv.Error(), "credential") && !strings.Contains(inv.Error(), "S3cret")
		}},
		"empty title": {with(correction(ada, q), func(c *Correction) { c.Title = ptr("  ") }), func(err error) bool {
			var inv *InvalidEntryError
			return errors.As(err, &inv) && inv.Error() == "title is empty"
		}},
	} {
		if _, err := s.CorrectEntry(ctx, tc.c); !tc.want(err) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM entries WHERE id = ? AND title = 'Does iOS evict the cache?' AND detail IS NULL`, q); n != 1 {
		t.Fatal("a refused correction changed the entry")
	}

	// A superseded entry is history: it names its successor.
	newer := saveOne(t, s, ada, "n", true, finding("Newer finding", "Replaces it."))
	if _, err := s.DB.ExecContext(ctx, `UPDATE entries SET superseded_by = ? WHERE id = ?`, newer, q); err != nil {
		t.Fatal(err)
	}
	var sup *SupersededError
	if _, err := s.CorrectEntry(ctx, with(correction(ada, q), func(c *Correction) { c.Title = ptr("x") })); !errors.As(err, &sup) || sup.By != newer {
		t.Fatalf("superseded: err = %v", err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM audit WHERE action = 'entry.correct'`); n != 2 {
		t.Fatalf("audit rows = %d, want 2", n)
	}
	integrityOK(t, s)
}

// A correction that restores the first wording clears the corrected
// tombstone; an entry saved without a conversation key never gets one. The
// corrected tombstone is hashed from entrycheck.DedupeKey, the key every
// route gives SaveCapture, so a resend in either wording matches.
func TestCorrectionTombstone(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ada := addPeople(t, s, "ada")[0]
	save := func(key, title string) SavedEntry {
		t.Helper()
		c := capture(ada, key, true, finding(title, "b "+key))
		c.ConversationKey, c.DedupeKey = "chat", entrycheck.DedupeKey
		r, err := s.SaveCapture(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		return r.Entries[0]
	}
	c := capture(ada, "k1", true, finding("First wording", "b"))
	c.ConversationKey, c.DedupeKey = "chat", entrycheck.DedupeKey
	r, err := s.SaveCapture(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	id := r.Entries[0].ID
	corrected := func() int {
		t.Helper()
		return countRows(t, s, `SELECT COUNT(*) FROM entries WHERE id = ? AND dedupe_hash_corrected IS NOT NULL`, id)
	}
	for _, step := range []struct {
		title string
		want  int
	}{{"Second wording", 1}, {"First wording", 0}, {"Third wording", 1}} {
		if _, err := s.CorrectEntry(ctx, with(correction(ada, id), func(c *Correction) { c.Title = ptr(step.title) })); err != nil {
			t.Fatal(err)
		}
		if got := corrected(); got != step.want {
			t.Fatalf("after %q: corrected tombstone %d, want %d", step.title, got, step.want)
		}
	}
	// The body alone leaves the tombstone as it is.
	if _, err := s.CorrectEntry(ctx, with(correction(ada, id), func(c *Correction) { c.Body = ptr("new body") })); err != nil || corrected() != 1 {
		t.Fatalf("body: %v, corrected %d", err, corrected())
	}
	// Resent in its first or its latest wording, punctuation and case
	// aside, from the chat: the entry, live, then withdrawn.
	for _, title := range []string{"first WORDING", "Third wording!"} {
		if got := save("r-"+title, title); got.ID != id || !got.Duplicate || got.Status != StatusShared {
			t.Fatalf("resend %q = %+v", title, got)
		}
	}
	if _, err := s.WithdrawEntry(ctx, ada.ID, id, "mcp"); err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"First wording", "third  wording"} {
		if got := save("w-"+title, title); got.ID != id || !got.Duplicate || got.Status != StatusWithdrawn {
			t.Fatalf("resend %q after withdrawal = %+v", title, got)
		}
	}
	if got := save("x", "Second wording"); got.Duplicate {
		t.Fatalf("an intermediate wording matched: %+v", got)
	}

	plain := saveOne(t, s, ada, "k2", true, finding("No key", "b"))
	if _, err := s.CorrectEntry(ctx, Correction{PersonID: ada.ID, EntryID: plain, Via: "mcp", Title: ptr("Still no key")}); err != nil {
		t.Fatalf("entry without a tombstone: %v", err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM entries WHERE id = ? AND dedupe_salt IS NULL AND dedupe_hash_corrected IS NULL`, plain); n != 1 {
		t.Fatal("an entry without a key got a tombstone")
	}
	// The schema refuses a corrected tombstone without a salt.
	if _, err := s.DB.ExecContext(ctx, `UPDATE entries SET dedupe_hash_corrected = zeroblob(32) WHERE id = ?`, plain); err == nil {
		t.Fatal("corrected tombstone without a salt accepted")
	}
}

func with(c Correction, f func(*Correction)) Correction {
	f(&c)
	return c
}
