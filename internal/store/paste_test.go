package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPasteLifecycle(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]

	id, err := s.CreatePaste(ctx, ada.ID, "User: made-up chat\nAssistant: made-up reply", "web-paste:1")
	if err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM captures WHERE id = ? AND source = 'web-paste' AND consent = 'none' AND raw_text IS NOT NULL`, id); n != 1 {
		t.Fatalf("pending paste rows = %d", n)
	}
	// Before Share, nothing is an entry and the team's capture status does
	// not show the paste.
	if n := countRows(t, s, `SELECT COUNT(*) FROM entries`); n != 0 {
		t.Fatalf("entries before share = %d", n)
	}
	if cs, err := s.CaptureStatusOf(ctx, ada.ID); err != nil || len(cs) != 0 {
		t.Fatalf("capture status before share = %v, %v", cs, err)
	}

	if err := s.ClearRawText(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := s.ClearRawText(ctx, id); err != nil {
		t.Fatal("clearing twice:", err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM captures WHERE raw_text IS NOT NULL`); n != 0 {
		t.Fatalf("raw text rows after clear = %d", n)
	}

	// Another person cannot share into it.
	if _, err := s.SharePaste(ctx, bo.ID, id, []NewEntry{finding("t", "b")}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bo shares ada's paste: %v", err)
	}
	res, err := s.SharePaste(ctx, ada.ID, id, []NewEntry{finding("First", "one"), {Kind: "decision", Evidence: "ai_suggestion", Title: "Second", Body: "two"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Repeated || len(res.Entries) != 2 || res.Entries[0].Status != StatusShared {
		t.Fatalf("share result = %+v", res)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM entries WHERE capture_id = ? AND author_id = ? AND status = 'shared' AND shared_at IS NOT NULL AND confirmed_by IS NULL`, id, ada.ID); n != 2 {
		t.Fatalf("shared entries = %d", n)
	}
	// A paste has no conversation key, so its entries have no tombstone
	// (migration 0006), like any entry saved without one.
	if n := countRows(t, s, `SELECT COUNT(*) FROM entries WHERE capture_id = ? AND dedupe_salt IS NULL AND dedupe_hash IS NULL`, id); n != 2 {
		t.Fatalf("pasted entries without a tombstone = %d, want 2", n)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM captures WHERE id = ? AND consent = 'explicit' AND raw_text IS NULL AND result IS NOT NULL`, id); n != 1 {
		t.Fatal("capture not marked explicit, cleared and recorded")
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM audit WHERE action = 'capture.save' AND via = 'web' AND person_id = ?`, ada.ID); n != 1 {
		t.Fatalf("share audit rows = %d", n)
	}
	if cs, err := s.CaptureStatusOf(ctx, ada.ID); err != nil || len(cs) != 1 || cs[0].Source != SourceWebPaste {
		t.Fatalf("capture status after share = %v, %v", cs, err)
	}

	// The same form sent again stores nothing new.
	again, err := s.SharePaste(ctx, ada.ID, id, []NewEntry{finding("Third", "three")})
	if err != nil {
		t.Fatal(err)
	}
	if !again.Repeated || len(again.Entries) != 2 || again.Entries[0].ID != res.Entries[0].ID {
		t.Fatalf("repeat = %+v", again)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM entries`); n != 2 {
		t.Fatalf("entries after repeat = %d", n)
	}
	// A shared paste cannot be deleted as a discarded one.
	if err := s.DeletePaste(ctx, ada.ID, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete shared paste: %v", err)
	}
}

func TestSharePasteRefusesOtherCaptures(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ada := addPeople(t, s, "ada")[0]
	// A capture from MCP is not a pasted chat.
	res, err := s.SaveCapture(ctx, capture(ada, "k1", false, finding("draft", "body")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SharePaste(ctx, ada.ID, res.CaptureID, []NewEntry{finding("t", "b")}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("share into an MCP capture: %v", err)
	}
	if _, err := s.SharePaste(ctx, ada.ID, 999, []NewEntry{finding("t", "b")}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("share into a missing capture: %v", err)
	}
	if _, err := s.SharePaste(ctx, ada.ID, res.CaptureID, nil); err == nil {
		t.Fatal("share with no entries accepted")
	}
}

func TestDeletePaste(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	id, err := s.CreatePaste(ctx, ps[0].ID, "made-up chat", "web-paste:2")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePaste(ctx, ps[1].ID, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bo deletes ada's paste: %v", err)
	}
	if err := s.DeletePaste(ctx, ps[0].ID, id); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM captures`); n != 0 {
		t.Fatalf("captures after delete = %d", n)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM audit WHERE action = 'capture.discard'`); n != 1 {
		t.Fatalf("discard audit rows = %d", n)
	}
}

func TestOwnEntriesAndSharingDrafts(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]
	mustSave := func(p Person, key string, share bool, es ...NewEntry) CaptureResult {
		t.Helper()
		r, err := s.SaveCapture(ctx, capture(p, key, share, es...))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	shared := mustSave(ada, "a1", true, finding("Ada shared", "body"))
	drafts := mustSave(ada, "a2", false, finding("Ada draft one", "body"), finding("Ada draft two", "body"))
	boDraft := mustSave(bo, "b1", false, finding("Bo draft", "body"))
	mustSave(bo, "b2", true, finding("Bo shared", "body"))

	got, err := s.OwnEntries(ctx, ada.ID, StatusShared, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != shared.Entries[0].ID || got[0].Source != "claude-chat" || got[0].SharedAt == "" {
		t.Fatalf("ada's shared = %+v", got)
	}
	got, err = s.OwnEntries(ctx, ada.ID, StatusDraft, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("ada's drafts = %+v", got)
	}
	for _, e := range got {
		if e.Title == "Bo draft" {
			t.Fatal("bo's draft on ada's page")
		}
	}
	if _, err := s.OwnEntries(ctx, ada.ID, StatusWithdrawn, 10); err == nil {
		t.Fatal("withdrawn listing accepted")
	}

	// Ada cannot share Bo's draft; it answers like a missing id.
	if _, err := s.ShareDraft(ctx, ada.ID, boDraft.Entries[0].ID, "web"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ada shares bo's draft: %v", err)
	}
	changed, err := s.ShareDraft(ctx, ada.ID, drafts.Entries[0].ID, "web")
	if err != nil || !changed {
		t.Fatalf("share draft = %v, %v", changed, err)
	}
	if changed, err := s.ShareDraft(ctx, ada.ID, drafts.Entries[0].ID, "web"); err != nil || changed {
		t.Fatalf("share again = %v, %v", changed, err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM entries WHERE id = ? AND status = 'shared' AND shared_at = ?`, drafts.Entries[0].ID, testNow.UTC().Format(TimeLayout)); n != 1 {
		t.Fatal("draft not shared with shared_at")
	}
	n, err := s.ShareAllDrafts(ctx, ada.ID, "web")
	if err != nil || n != 1 {
		t.Fatalf("share all = %d, %v", n, err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM entries WHERE author_id = ? AND status = 'draft'`, bo.ID); n != 1 {
		t.Fatal("share all touched bo's draft")
	}
	if n, err := s.ShareAllDrafts(ctx, ada.ID, "web"); err != nil || n != 0 {
		t.Fatalf("share all again = %d, %v", n, err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM audit WHERE action = 'entry.share' AND person_id = ?`, ada.ID); n != 2 {
		t.Fatalf("share audit rows = %d", n)
	}
}

func TestOwnEntriesNewestFirst(t *testing.T) {
	now := testNow
	s, err := Open(context.Background(), t.TempDir()+"/n.db", WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	ada := addPeople(t, s, "ada")[0]
	for i, key := range []string{"k1", "k2", "k3"} {
		now = testNow.Add(time.Duration(i) * time.Minute)
		if _, err := s.SaveCapture(ctx, capture(ada, key, true, finding("entry "+key, "body"))); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.OwnEntries(ctx, ada.ID, StatusShared, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Title != "entry k3" || got[1].Title != "entry k2" {
		t.Fatalf("got %+v", got)
	}
}
