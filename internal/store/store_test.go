package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "nomiso.db"), WithClock(func() time.Time { return testNow }))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestMigrationsApplyToEmptyDatabase(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ms, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.SchemaVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := ms[len(ms)-1].version; v != want {
		t.Fatalf("schema version = %d, want %d", v, want)
	}
	for _, table := range []string{"people", "signins", "credentials", "oauth_clients", "oauth_codes",
		"captures", "entries", "entries_fts", "digests", "jobs", "llm_usage", "audit",
		"threads", "thread_revisions", "links", "insights"} {
		var n int
		if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name = ?`, table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("table %s missing", table)
		}
	}
}

func TestReopenIsIdempotent(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "nomiso.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddPerson(ctx, "ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err = Open(ctx, path)
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	defer s.Close()
	var applied int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&applied); err != nil {
		t.Fatal(err)
	}
	ms, _ := loadMigrations()
	if applied != len(ms) {
		t.Fatalf("schema_migrations rows = %d, want %d", applied, len(ms))
	}
	if ps, err := s.People(ctx); err != nil || len(ps) != 1 {
		t.Fatalf("people after reopen = %v, %v", ps, err)
	}
}

func TestNewerSchemaRefused(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "nomiso.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO schema_migrations (version, name, applied) VALUES (9999, 'future', 'x')`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(ctx, path); err == nil || !strings.Contains(err.Error(), "newer than this binary") {
		t.Fatalf("Open on newer schema: err = %v", err)
	}
}

func TestConnectionSettings(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	// Several connections, since each must get the settings.
	s.DB.SetMaxIdleConns(0)
	for range 3 {
		var mode string
		var fk, timeout, secure int
		if err := s.DB.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&mode); err != nil {
			t.Fatal(err)
		}
		if err := s.DB.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
			t.Fatal(err)
		}
		if err := s.DB.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&timeout); err != nil {
			t.Fatal(err)
		}
		if err := s.DB.QueryRowContext(ctx, `PRAGMA secure_delete`).Scan(&secure); err != nil {
			t.Fatal(err)
		}
		if mode != "wal" || fk != 1 || timeout != 5000 || secure != 1 {
			t.Fatalf("journal_mode=%s foreign_keys=%d busy_timeout=%d secure_delete=%d", mode, fk, timeout, secure)
		}
	}
}

func TestOpenRejectsURIs(t *testing.T) {
	for _, p := range []string{"", "file:x.db", "x.db?mode=ro"} {
		if _, err := Open(context.Background(), p); err == nil {
			t.Errorf("Open(%q) succeeded", p)
		}
	}
}

// insertEntry adds a person, a capture and one entry, returning the entry id.
func insertEntry(t *testing.T, s *Store, title, body, detail string) int64 {
	t.Helper()
	ctx := context.Background()
	p, err := s.AddPerson(ctx, "bo", "bo@example.com")
	if err != nil && !errors.Is(err, ErrExists) {
		t.Fatal(err)
	}
	if p.ID == 0 {
		if err := s.DB.QueryRowContext(ctx, `SELECT id FROM people WHERE name = 'bo'`).Scan(&p.ID); err != nil {
			t.Fatal(err)
		}
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO captures (person_id, source, consent, idempotency_key, created)
		VALUES (?, 'cli', 'explicit', ?, ?)`, p.ID, title, s.Now())
	if err != nil {
		t.Fatal(err)
	}
	capID, _ := res.LastInsertId()
	res, err = s.DB.ExecContext(ctx, `INSERT INTO entries (capture_id, author_id, kind, evidence, title, body, detail, status, created)
		VALUES (?, ?, 'finding', 'observation', ?, ?, ?, 'shared', ?)`, capID, p.ID, title, body, detail, s.Now())
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func ftsMatch(t *testing.T, s *Store, q string) []int64 {
	t.Helper()
	rows, err := s.DB.QueryContext(context.Background(), `SELECT rowid FROM entries_fts WHERE entries_fts MATCH ? ORDER BY rowid`, q)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func TestFTSStaysInStep(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	id := insertEntry(t, s, "Pricing page confuses users", "Two dummy interviewees misread the annual plan", "")

	if got := ftsMatch(t, s, "pricing"); len(got) != 1 || got[0] != id {
		t.Fatalf("after insert: match pricing = %v", got)
	}

	if _, err := s.DB.ExecContext(ctx, `UPDATE entries SET title = 'Checkout flow confuses users' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if got := ftsMatch(t, s, "pricing"); len(got) != 0 {
		t.Fatalf("after update: old word still matches: %v", got)
	}
	if got := ftsMatch(t, s, "checkout"); len(got) != 1 {
		t.Fatalf("after update: new word not found: %v", got)
	}

	// A status-only change must not disturb the index.
	if _, err := s.DB.ExecContext(ctx, `UPDATE entries SET resolved = 1 WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if got := ftsMatch(t, s, "checkout"); len(got) != 1 {
		t.Fatalf("after non-text update: %v", got)
	}

	// Withdrawal blanks the text (PRD 10.5), which removes it from search.
	if _, err := s.DB.ExecContext(ctx, `UPDATE entries SET status = 'withdrawn', title = '', body = '', detail = NULL WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"checkout", "interviewees", "annual"} {
		if got := ftsMatch(t, s, w); len(got) != 0 {
			t.Fatalf("after withdrawal: %q still matches %v", w, got)
		}
	}

	// The index agrees with its content table.
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO entries_fts (entries_fts, rank) VALUES ('integrity-check', 1)`); err != nil {
		t.Fatalf("FTS integrity check: %v", err)
	}
}

func TestFTSDelete(t *testing.T) {
	s := openTest(t)
	id := insertEntry(t, s, "SQLite enough for three users", "Write rate is tiny", "Numbers: 50 writes a day")
	if got := ftsMatch(t, s, "numbers"); len(got) != 1 {
		t.Fatalf("detail not indexed: %v", got)
	}
	if _, err := s.DB.ExecContext(context.Background(), `DELETE FROM entries WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if got := ftsMatch(t, s, "sqlite"); len(got) != 0 {
		t.Fatalf("after delete: %v", got)
	}
	if _, err := s.DB.ExecContext(context.Background(), `INSERT INTO entries_fts (entries_fts, rank) VALUES ('integrity-check', 1)`); err != nil {
		t.Fatalf("FTS integrity check: %v", err)
	}
}

func TestConstraintsRejectBadValues(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	id := insertEntry(t, s, "ok", "ok", "")
	var capID, authorID int64
	if err := s.DB.QueryRowContext(ctx, `SELECT capture_id, author_id FROM entries WHERE id = ?`, id).Scan(&capID, &authorID); err != nil {
		t.Fatal(err)
	}
	ins := func(kind, evidence, title, body, status string) error {
		_, err := s.DB.ExecContext(ctx, `INSERT INTO entries (capture_id, author_id, kind, evidence, title, body, status, created)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, capID, authorID, kind, evidence, title, body, status, s.Now())
		return err
	}
	bad := map[string]error{
		"unknown kind":      ins("rumour", "observation", "t", "b", "shared"),
		"unknown evidence":  ins("finding", "approved", "t", "b", "shared"),
		"unknown status":    ins("finding", "observation", "t", "b", "public"),
		"title over 140":    ins("finding", "observation", strings.Repeat("x", 141), "b", "shared"),
		"body over 1500":    ins("finding", "observation", "t", strings.Repeat("x", 1501), "shared"),
		"empty live title":  ins("finding", "observation", "", "b", "draft"),
		"empty shared body": ins("finding", "observation", "t", "", "shared"),
	}
	for name, err := range bad {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := ins("question", "ai_suggestion", strings.Repeat("x", 140), "b", "draft"); err != nil {
		t.Errorf("valid entry rejected: %v", err)
	}

	// Foreign keys are enforced.
	_, err := s.DB.ExecContext(ctx, `INSERT INTO captures (person_id, source, consent, idempotency_key, created)
		VALUES (9999, 'cli', 'explicit', 'k-fk', ?)`, s.Now())
	if err == nil {
		t.Error("capture for a missing person accepted")
	}
	// Other CHECKs.
	for name, q := range map[string]string{
		"capture source":  `INSERT INTO captures (person_id, source, consent, idempotency_key, created) VALUES (1, 'email', 'explicit', 'k1', 'x')`,
		"capture consent": `INSERT INTO captures (person_id, source, consent, idempotency_key, created) VALUES (1, 'cli', 'maybe', 'k2', 'x')`,
		"credential kind": `INSERT INTO credentials (person_id, kind, token_hash, scope, created) VALUES (1, 'password', 'h', 'read', 'x')`,
		"signin state":    `INSERT INTO signins (email, link_hash, code_hash, state, expires, created) VALUES ('a@example.com', 'l', 'c', 'open', 'x', 'x')`,
		"job state":       `INSERT INTO jobs (kind, payload, state, run_after, created) VALUES ('k', '{}', 'stuck', 'x', 'x')`,
		"digest kind":     `INSERT INTO digests (kind, period_start, period_end, body_md, entry_ids, synthesis, created) VALUES ('weekly', 'a', 'b', '', '[]', 'llm', 'x')`,
		"audit via":       `INSERT INTO audit (via, action, target, created) VALUES ('email', 'a', 't', 'x')`,
	} {
		if _, err := s.DB.ExecContext(ctx, q); err == nil {
			t.Errorf("%s: bad value accepted", name)
		}
	}
	// Idempotency keys and digest periods are unique.
	dup := `INSERT INTO digests (kind, period_start, period_end, body_md, entry_ids, synthesis, created) VALUES ('daily', 'a', 'b', '', '[]', 'template', 'x')`
	if _, err := s.DB.ExecContext(ctx, dup); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, dup); err == nil {
		t.Error("second digest for the same period accepted")
	}
}

func TestTimeLayoutSortsAsText(t *testing.T) {
	a := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).Format(TimeLayout)
	b := time.Date(2026, 1, 2, 3, 4, 5, 10_000_000, time.UTC).Format(TimeLayout)
	c := time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC).Format(TimeLayout)
	if !(a < b && b < c) || len(a) != len(b) || len(b) != len(c) {
		t.Fatalf("not fixed width or not ordered: %s %s %s", a, b, c)
	}
}
