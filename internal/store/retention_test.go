package store

import (
	"context"
	"testing"
	"time"
)

func auditRows(t *testing.T, s *Store, action string) []string {
	t.Helper()
	rows, err := s.DB.Query(`SELECT target FROM audit WHERE action = ? AND via = 'job' AND person_id IS NULL ORDER BY id`, action)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var target string
		if err := rows.Scan(&target); err != nil {
			t.Fatal(err)
		}
		out = append(out, target)
	}
	return out
}

func TestPurgeDrafts(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	shared := insertEntry(t, s, "kept shared finding", "body", "")
	old := insertEntry(t, s, "stale draft finding", "body", "")
	fresh := insertEntry(t, s, "fresh draft finding", "body", "")
	cut := testNow.Add(-time.Hour)
	if _, err := s.DB.Exec(`UPDATE entries SET status = 'draft', created = ? WHERE id = ?`, fmtTime(cut.Add(-time.Millisecond)), old); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE entries SET status = 'draft', created = ? WHERE id = ?`, fmtTime(cut), fresh); err != nil {
		t.Fatal(err)
	}
	// The shared entry is old too, and points at the old draft as its replacement.
	if _, err := s.DB.Exec(`UPDATE entries SET created = ?, superseded_by = ? WHERE id = ?`,
		fmtTime(cut.Add(-24*time.Hour)), old, shared); err != nil {
		t.Fatal(err)
	}

	n, err := s.PurgeDrafts(ctx, cut)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("deleted %d drafts, want 1", n)
	}
	var left []int64
	rows, _ := s.DB.Query(`SELECT id FROM entries ORDER BY id`)
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		left = append(left, id)
	}
	rows.Close()
	if len(left) != 2 || left[0] != shared || left[1] != fresh {
		t.Fatalf("entries left = %v, want [%d %d]", left, shared, fresh)
	}
	if ids := ftsMatch(t, s, "stale"); len(ids) != 0 {
		t.Fatalf("deleted draft still in the search index: %v", ids)
	}
	if ids := ftsMatch(t, s, "fresh"); len(ids) != 1 {
		t.Fatalf("fresh draft missing from the index: %v", ids)
	}
	var sup *int64
	if err := s.DB.QueryRow(`SELECT superseded_by FROM entries WHERE id = ?`, shared).Scan(&sup); err != nil || sup != nil {
		t.Fatalf("superseded_by = %v, %v; want NULL", sup, err)
	}
	var captures int
	s.DB.QueryRow(`SELECT COUNT(*) FROM captures`).Scan(&captures)
	if captures != 3 {
		t.Fatalf("captures = %d, want 3: capture rows stay", captures)
	}
	if got := auditRows(t, s, "retention.drafts"); len(got) != 1 || got[0] != "1 rows before "+fmtTime(cut) {
		t.Fatalf("audit = %q", got)
	}

	// Again: nothing to do, no audit row.
	if n, err := s.PurgeDrafts(ctx, cut); err != nil || n != 0 {
		t.Fatalf("second purge = %d, %v", n, err)
	}
	if got := auditRows(t, s, "retention.drafts"); len(got) != 1 {
		t.Fatalf("audit rows after an empty run = %d, want 1", len(got))
	}
}

// Links to and from a deleted draft go with it; foreign keys would refuse
// the delete otherwise. Other links stay.
func TestPurgeDraftsDeletesItsLinks(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ada := addPeople(t, s, "ada")[0]
	asAda := Actor{ada.ID, "web"}
	a := saveOne(t, s, ada, "a", true, finding("Shared one", "x"))
	b := saveOne(t, s, ada, "b", true, finding("Shared two", "x"))
	draft := saveOne(t, s, ada, "d", false, finding("Old draft", "x"))
	cut := testNow.Add(time.Hour) // everything above is older
	link := func(from, to int64, rel string) int64 {
		l, err := s.CreateLink(ctx, asAda, NewLink{From: from, To: to, Relation: rel, Origin: OriginHuman})
		if err != nil {
			t.Fatal(err)
		}
		return l.ID
	}
	link(draft, a, RelSupports)
	link(b, draft, RelRelated)
	keep := link(a, b, RelSupports)

	n, err := s.PurgeDrafts(ctx, cut)
	if err != nil {
		t.Fatalf("purge with links: %v", err)
	}
	if n != 1 {
		t.Fatalf("deleted %d drafts, want 1", n)
	}
	var left []int64
	rows, _ := s.DB.Query(`SELECT id FROM links ORDER BY id`)
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		left = append(left, id)
	}
	rows.Close()
	if len(left) != 1 || left[0] != keep {
		t.Fatalf("links left = %v, want [%d]", left, keep)
	}
	if got := auditRows(t, s, "retention.drafts"); len(got) != 1 || got[0] != "1 rows before "+fmtTime(cut) {
		t.Fatalf("audit = %q: the count is entries, not links", got)
	}
	integrityOK(t, s)
}

func TestPurgeRawTextKeepsTheCapture(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	p, err := s.AddPerson(ctx, "ada", "ada@example.com")
	if err != nil {
		t.Fatal(err)
	}
	cut := testNow.Add(-24 * time.Hour)
	add := func(key string, created time.Time) {
		if _, err := s.DB.Exec(`INSERT INTO captures (person_id, source, consent, idempotency_key, raw_text, created)
			VALUES (?, 'web-paste', 'explicit', ?, 'a pasted chat', ?)`, p.ID, key, fmtTime(created)); err != nil {
			t.Fatal(err)
		}
	}
	add("old", cut.Add(-time.Millisecond))
	add("new", cut)
	n, err := s.PurgeRawText(ctx, cut)
	if err != nil || n != 1 {
		t.Fatalf("purge = %d, %v; want 1", n, err)
	}
	for key, want := range map[string]bool{"old": false, "new": true} {
		var raw *string
		if err := s.DB.QueryRow(`SELECT raw_text FROM captures WHERE idempotency_key = ?`, key).Scan(&raw); err != nil {
			t.Fatalf("capture %s: %v", key, err)
		}
		if (raw != nil) != want {
			t.Errorf("capture %s raw_text kept = %v, want %v", key, raw != nil, want)
		}
	}
	if got := auditRows(t, s, "retention.raw_text"); len(got) != 1 {
		t.Fatalf("audit = %q", got)
	}
}
