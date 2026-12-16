package admin

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/seed"
	"github.com/tushardhara/nomiso/internal/store"
)

func runAt(t *testing.T, now time.Time, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := runWith(context.Background(), args, &out, &errOut, func() time.Time { return now }, os.Getenv)
	return code, out.String(), errOut.String()
}

func exec(t *testing.T, s *store.Store, q string, args ...any) {
	t.Helper()
	if _, err := s.DB.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func scalar[T any](t *testing.T, s *store.Store, q string, args ...any) T {
	t.Helper()
	var v T
	if err := s.DB.QueryRow(q, args...).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// teamDB is a database with the m2 dataset (one draft, one withdrawn entry,
// threads, links, a confirmed decision) and what the dataset lacks: a thread
// revision, insights, an install setting, a credential, and a link and an
// insight that touch the draft, which the team export must leave out.
func teamDB(t *testing.T) (db string, draft, withdrawn int64) {
	t.Helper()
	ctx := context.Background()
	db = filepath.Join(t.TempDir(), "src.db")
	s, err := store.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := seed.Load(ctx, s, seed.M2(), seed.Options{}); err != nil {
		t.Fatal(err)
	}
	draft = scalar[int64](t, s, `SELECT id FROM entries WHERE status = 'draft'`)
	withdrawn = scalar[int64](t, s, `SELECT id FROM entries WHERE status = 'withdrawn'`)
	shared := func(n int) int64 {
		return scalar[int64](t, s, `SELECT id FROM entries WHERE status = 'shared' ORDER BY id LIMIT 1 OFFSET ?`, n)
	}
	job := store.Actor{Via: "job"}
	for _, md := range []string{"First understanding [#1].", "Second understanding [#1] [#2]."} {
		if _, err := s.SetUnderstanding(ctx, job, 1, md); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.CreateInsight(ctx, job, store.NewInsight{Kind: store.InsightOverlap, Body: "Two people looked at the same page.",
		EntryIDs: []int64{shared(0), shared(1)}, ThreadIDs: []int64{1}}); err != nil {
		t.Fatal(err)
	}
	exec(t, s, `INSERT INTO insights (kind, body, entry_ids, thread_ids, created) VALUES ('gap', 'Cites the draft.', json_array(?), '[]', ?)`, draft, s.Now())
	exec(t, s, `INSERT INTO links (from_entry, to_entry, relation, origin, created) VALUES (?, ?, 'related', 'ai', ?)`, shared(2), draft, s.Now())
	exec(t, s, `INSERT INTO install_settings (key, value, note, set_at) VALUES ('profile', 'playable', 'test', ?)`, s.Now())
	exec(t, s, `INSERT INTO credentials (person_id, kind, token_hash, scope, created) VALUES (1, 'cli', 'feedfacefeedface', 'read write', ?)`, s.Now())
	// An entry replaced by a later one (import inserts it first), and one
	// replaced by the draft, which the team does not see as replaced.
	exec(t, s, `UPDATE entries SET superseded_by = ? WHERE id = ?`, shared(4), shared(3))
	exec(t, s, `UPDATE entries SET superseded_by = ? WHERE id = ?`, draft, shared(5))
	// A disabled person, and feedback on the exported insight.
	exec(t, s, `UPDATE people SET disabled = 1 WHERE id = 2`)
	exec(t, s, `UPDATE insights SET feedback = 'useful', dismissed = 1 WHERE id = 1`)
	return db, draft, withdrawn
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func TestBackupRestore(t *testing.T) {
	ctx := context.Background()
	src, _, _ := teamDB(t)
	dir := t.TempDir()
	bak := filepath.Join(dir, "nomiso.bak")
	// nomisod is running: a connection stays open, and its last write is
	// still in the WAL when the backup is taken.
	live, err := store.Open(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	exec(t, live, `UPDATE threads SET objective = 'Written while the server runs.' WHERE id = 2`)
	code, stdout, errOut := run(t, src, "backup", "-out", bak)
	counts := "people 3; entries 58 shared, 1 drafts, 1 withdrawn; threads 8; links 11"
	if code != 0 || !strings.Contains(stdout, counts) || !strings.Contains(stdout, "verified") {
		t.Fatalf("backup: %d %q %q", code, stdout, errOut)
	}
	if m := mode(t, bak); m != 0o600 {
		t.Errorf("backup mode %v", m)
	}
	if code, _, errOut := run(t, src, "backup", "-out", bak); code != 1 || !strings.Contains(errOut, "already exists") {
		t.Errorf("backup over a file: %d %q", code, errOut)
	}
	if code, _, errOut := run(t, filepath.Join(dir, "missing.db"), "backup", "-out", filepath.Join(dir, "x.bak")); code != 1 || !strings.Contains(errOut, "database") {
		t.Errorf("backup of a missing database: %d %q", code, errOut)
	}

	// Into a clean place: the same counts, the same credentials row count
	// (a backup is the whole database), and no marker left.
	target := filepath.Join(dir, "restored.db")
	t0 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	code, stdout, errOut = runAt(t, t0, "restore", "-from", bak, "-db", target)
	if code != 0 || !strings.Contains(stdout, counts) || !strings.Contains(stdout, "repeat them by hand") {
		t.Fatalf("restore: %d %q %q", code, stdout, errOut)
	}
	if err := CheckRestore(target); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if n := scalar[int](t, s, `SELECT COUNT(*) FROM credentials`); n != 1 {
		t.Errorf("credentials after restore: %d", n)
	}
	// Account lifecycle, configuration, citations and the write made while
	// the source was open all came back.
	for q, want := range map[string]string{
		`SELECT group_concat(name) FROM people WHERE disabled = 1`:        "fictional-bo",
		`SELECT value FROM install_settings WHERE key = 'profile'`:        "playable",
		`SELECT understanding_md FROM threads WHERE id = 1`:               "Second understanding [#1] [#2].",
		`SELECT objective FROM threads WHERE id = 2`:                      "Written while the server runs.",
		`SELECT feedback || dismissed FROM insights WHERE id = 1`:         "useful1",
		`SELECT COUNT(*) || '' FROM thread_revisions WHERE thread_id = 1`: "1",
	} {
		if got := scalar[string](t, s, q); got != want {
			t.Errorf("%s: %q, want %q", q, got, want)
		}
	}
	exec(t, s, `UPDATE people SET name = 'changed' WHERE id = 1`)
	s.Close()

	// An existing database is refused without -force, and nothing changes.
	if code, _, errOut := runAt(t, t0, "restore", "-from", bak, "-db", target); code != 1 || !strings.Contains(errOut, "-force") {
		t.Fatalf("restore over a database: %d %q", code, errOut)
	}
	if _, err := os.Stat(RestoreMarker(target)); !os.IsNotExist(err) {
		t.Fatal("a refused restore left a marker")
	}
	// With -force the old database is kept beside it.
	t1 := t0.Add(time.Minute)
	if code, stdout, errOut := runAt(t, t1, "restore", "-from", bak, "-db", target, "-force"); code != 0 || !strings.Contains(stdout, "before-restore-20261215T100100Z") {
		t.Fatalf("restore -force: %d %q %q", code, stdout, errOut)
	}
	old, err := store.Open(ctx, target+".before-restore-20261215T100100Z")
	if err != nil {
		t.Fatal(err)
	}
	if n := scalar[int](t, old, `SELECT COUNT(*) FROM people WHERE name = 'changed'`); n != 1 {
		t.Error("the kept database is not the old one")
	}
	old.Close()
	s, err = store.Open(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if n := scalar[int](t, s, `SELECT COUNT(*) FROM people WHERE name = 'changed'`); n != 0 {
		t.Error("the restored database is not the backup")
	}
	s.Close()

	// A stale -wal with no database beside it never meets the restored one.
	lone := filepath.Join(dir, "lone.db")
	if err := os.WriteFile(lone+"-wal", []byte("not a wal"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := runAt(t, t0, "restore", "-from", bak, "-db", lone); code != 1 || !strings.Contains(errOut, "lone.db-wal") {
		t.Fatalf("restore beside a stale wal: %d %q", code, errOut)
	}
	if code, _, errOut := runAt(t, t0, "restore", "-from", bak, "-db", lone, "-force"); code != 0 {
		t.Fatalf("restore -force beside a stale wal: %q", errOut)
	}
	if b, err := os.ReadFile(lone + ".before-restore-20261215T100000Z-wal"); err != nil || string(b) != "not a wal" {
		t.Fatalf("stale wal not moved aside: %v", err)
	}
	if _, err := store.VerifyFile(ctx, lone); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreFailureBlocksStart(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "nomiso.db")
	junk := filepath.Join(dir, "junk.bak")
	if err := os.WriteFile(junk, []byte("this is not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := run(t, target, "restore", "-from", junk)
	if code != 1 || !strings.Contains(errOut, "failed its checks") {
		t.Fatalf("restore of junk: %d %q", code, errOut)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("a failed restore left a database")
	}
	b, err := os.ReadFile(RestoreMarker(target))
	if err != nil || !strings.Contains(string(b), "failed") || !strings.Contains(string(b), "was not changed") {
		t.Fatalf("marker: %q %v", b, err)
	}
	if err := CheckRestore(target); err == nil || !strings.Contains(err.Error(), "will not start") {
		t.Fatalf("start-up guard: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Errorf("left behind: %v", entries)
	}

	// A backup whose search index disagrees with its entries fails too.
	src, _, _ := teamDB(t)
	s, err := store.Open(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, s, `DROP TRIGGER entries_fts_au`)
	exec(t, s, `UPDATE entries SET title = 'Changed behind the index' WHERE id = 1`)
	s.Close()
	bad := filepath.Join(dir, "bad.bak")
	if code, _, errOut := run(t, src, "backup", "-out", bad); code != 1 || !strings.Contains(errOut, "search index") {
		t.Fatalf("backup of a bad index: %d %q", code, errOut)
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Fatal("the bad copy was kept")
	}

	// A good restore clears the marker.
	good := filepath.Join(dir, "good.bak")
	src2, _, _ := teamDB(t)
	if code, _, errOut := run(t, src2, "backup", "-out", good); code != 0 {
		t.Fatal(errOut)
	}
	if code, _, errOut := run(t, target, "restore", "-from", good); code != 0 {
		t.Fatal(errOut)
	}
	if err := CheckRestore(target); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyFileMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "none.db")
	if _, err := store.VerifyFile(context.Background(), path); err == nil {
		t.Fatal("no error")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("VerifyFile created the file")
	}
}

// A restore over an existing database carries over what that database
// withdrew, disabled and revoked since the backup: withdrawn text never
// comes back, and access taken away stays taken away.
func TestRestoreCarriesOverRevocations(t *testing.T) {
	ctx := context.Background()
	src, _, _ := teamDB(t)
	bak := filepath.Join(t.TempDir(), "nomiso.bak")
	if code, _, errOut := run(t, src, "backup", "-out", bak); code != 0 {
		t.Fatalf("backup: %q", errOut)
	}
	// After the backup: a withdrawal, a person disabled, a token revoked.
	s, err := store.Open(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	gone := scalar[int64](t, s, `SELECT id FROM entries WHERE status = 'shared' ORDER BY id LIMIT 1`)
	author := scalar[int64](t, s, `SELECT author_id FROM entries WHERE id = ?`, gone)
	if _, err := s.Withdraw(ctx, author, gone, "web"); err != nil {
		t.Fatal(err)
	}
	name := scalar[string](t, s, `SELECT name FROM people WHERE disabled = 0 AND is_admin = 0 AND id <> 1 ORDER BY id LIMIT 1`)
	if _, err := s.DisablePerson(ctx, name); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeCredential(ctx, "feedfacefeedface"); err != nil {
		t.Fatal(err)
	}
	s.Close()

	t0 := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	code, stdout, errOut := runAt(t, t0, "-db", src, "restore", "-from", bak, "-force")
	if code != 0 || !strings.Contains(stdout, "carried over from the database it replaced: 1 entries withdrawn, 1 people disabled, 1 sign-ins revoked") {
		t.Fatalf("restore: %d %q %q", code, stdout, errOut)
	}
	if s, err = store.Open(ctx, src); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if st, title := scalar[string](t, s, `SELECT status FROM entries WHERE id = ?`, gone), scalar[string](t, s, `SELECT title FROM entries WHERE id = ?`, gone); st != "withdrawn" || title != "" {
		t.Errorf("entry %d after restore: %s %q", gone, st, title)
	}
	if !scalar[bool](t, s, `SELECT disabled FROM people WHERE name = ?`, name) {
		t.Errorf("%s enabled again", name)
	}
	if !scalar[bool](t, s, `SELECT revoked FROM credentials WHERE token_hash = 'feedfacefeedface'`) {
		t.Error("revoked token valid again")
	}
	// A second restore of the same backup over it changes nothing more
	// than the first: the same three are carried over again.
	s.Close()
	if code, stdout, _ := runAt(t, t0.Add(time.Minute), "-db", src, "restore", "-from", bak, "-force"); code != 0 || !strings.Contains(stdout, "1 entries withdrawn, 1 people disabled, 1 sign-ins revoked") {
		t.Fatalf("second restore: %d %q", code, stdout)
	}
}

// A current database that cannot be read stops the restore before anything
// changes, unless -no-reconcile says to restore anyway.
func TestRestoreRefusesUnreadableCurrent(t *testing.T) {
	src, _, _ := teamDB(t)
	bak := filepath.Join(t.TempDir(), "nomiso.bak")
	if code, _, errOut := run(t, src, "backup", "-out", bak); code != 0 {
		t.Fatalf("backup: %q", errOut)
	}
	target := filepath.Join(t.TempDir(), "nomiso.db")
	if err := os.WriteFile(target, []byte("not a database, and long enough to look like a damaged one"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := run(t, target, "restore", "-from", bak, "-force")
	if code != 1 || !strings.Contains(errOut, "nothing changed") || !strings.Contains(errOut, "-no-reconcile") {
		t.Fatalf("restore over a damaged database: %d %q", code, errOut)
	}
	if _, err := os.Stat(RestoreMarker(target)); !os.IsNotExist(err) {
		t.Fatalf("marker after a refused restore: %v", err)
	}
	code, stdout, errOut := run(t, target, "restore", "-from", bak, "-force", "-no-reconcile")
	if code != 0 || !strings.Contains(stdout, "-no-reconcile: withdrawals") {
		t.Fatalf("restore -no-reconcile: %d %q %q", code, stdout, errOut)
	}
}

// A restore over an empty database (one a stray command created on a new
// server, docs/BACKUP.md) carries nothing over: it would otherwise revoke
// every sign-in in the backup.
func TestRestoreOverEmptyDatabase(t *testing.T) {
	ctx := context.Background()
	src, _, _ := teamDB(t)
	bak := filepath.Join(t.TempDir(), "nomiso.bak")
	if code, _, errOut := run(t, src, "backup", "-out", bak); code != 0 {
		t.Fatalf("backup: %q", errOut)
	}
	target := filepath.Join(t.TempDir(), "nomiso.db")
	empty, err := store.Open(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	empty.Close()
	code, stdout, errOut := run(t, target, "restore", "-from", bak, "-force")
	if code != 0 || !strings.Contains(stdout, "only an empty one") {
		t.Fatalf("restore over an empty database: %d %q %q", code, stdout, errOut)
	}
	s, err := store.Open(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if scalar[bool](t, s, `SELECT revoked FROM credentials WHERE token_hash = 'feedfacefeedface'`) {
		t.Error("the backup's sign-in was revoked")
	}
}
