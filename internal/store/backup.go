package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Counts is what a database holds, as backup, restore, export and import
// print it.
type Counts struct {
	Schema                    int // highest applied migration
	People                    int
	Shared, Drafts, Withdrawn int // entries by status
	Threads, Links            int
}

func (c Counts) String() string {
	return fmt.Sprintf("schema %d; people %d; entries %d shared, %d drafts, %d withdrawn; threads %d; links %d",
		c.Schema, c.People, c.Shared, c.Drafts, c.Withdrawn, c.Threads, c.Links)
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func tally(ctx context.Context, q rowQuerier) (Counts, error) {
	var c Counts
	err := q.QueryRowContext(ctx, `SELECT
		(SELECT COALESCE(MAX(version), 0) FROM schema_migrations),
		(SELECT COUNT(*) FROM people),
		(SELECT COUNT(*) FROM entries WHERE status = 'shared'),
		(SELECT COUNT(*) FROM entries WHERE status = 'draft'),
		(SELECT COUNT(*) FROM entries WHERE status = 'withdrawn'),
		(SELECT COUNT(*) FROM threads),
		(SELECT COUNT(*) FROM links)`).
		Scan(&c.Schema, &c.People, &c.Shared, &c.Drafts, &c.Withdrawn, &c.Threads, &c.Links)
	if err != nil {
		return Counts{}, fmt.Errorf("count rows: %w", err)
	}
	return c, nil
}

// Counts returns what the database holds.
func (s *Store) Counts(ctx context.Context) (Counts, error) {
	c, err := tally(ctx, s.DB)
	if err != nil {
		return Counts{}, fmt.Errorf("store: %w", err)
	}
	return c, nil
}

// BackupFile writes a consistent copy of the database at src to out with
// VACUUM INTO, which is safe while nomisod runs: "the generated output
// database is a consistent snapshot", the file "must not previously exist,
// or else it must be an empty file", and with synchronous NORMAL or FULL
// SQLite fsyncs it once written (https://sqlite.org/lang_vacuum.html#vacuuminto,
// checked 15 Dec 2026). A VACUUM leaves no free pages, so nothing withdrawn
// before the backup is in it. src is not migrated, and a missing src is an
// error, not a new database. The caller creates out empty, with its mode.
func BackupFile(ctx context.Context, src, out string) error {
	db, err := openFile(src)
	if err != nil {
		return fmt.Errorf("store: backup: %w", err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, out); err != nil {
		return fmt.Errorf("store: backup %s to %s: %w", src, out, err)
	}
	return nil
}

// VerifyFile checks the database file at path without migrating it: SQLite's
// integrity_check and foreign_key_check, the FTS5 integrity-check of the
// entries index against the entries table, and a schema version this binary
// knows. It returns what the file holds. It opens the file read-write (the
// FTS5 check is an INSERT, though it changes nothing), so point it at a copy
// or at a database no nomisod is running on.
func VerifyFile(ctx context.Context, path string) (Counts, error) {
	db, err := openFile(path)
	if err != nil {
		return Counts{}, fmt.Errorf("store: verify: %w", err)
	}
	defer db.Close()
	c, err := verify(ctx, db)
	if err != nil {
		return Counts{}, fmt.Errorf("store: verify %s: %w", path, err)
	}
	return c, nil
}

// openFile opens an existing database file on one connection, with no
// migration. mode=rw, not rwc ("read-write and created if it does not
// exist", https://sqlite.org/uri.html, checked 15 Dec 2026): a missing file
// is an error rather than a new empty database (TestVerifyFileMissing).
func openFile(path string) (*sql.DB, error) {
	if path == "" || strings.ContainsAny(path, "?#%") || strings.HasPrefix(path, "file:") {
		return nil, fmt.Errorf("database path %q must be a plain file name", path)
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func verify(ctx context.Context, db *sql.DB) (Counts, error) {
	rows, err := db.QueryContext(ctx, `PRAGMA integrity_check`)
	if err != nil {
		return Counts{}, fmt.Errorf("integrity_check: %w", err)
	}
	var problems []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			rows.Close()
			return Counts{}, fmt.Errorf("integrity_check: %w", err)
		}
		if line != "ok" {
			problems = append(problems, line)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return Counts{}, fmt.Errorf("integrity_check: %w", err)
	}
	if len(problems) > 0 {
		return Counts{}, fmt.Errorf("integrity_check: %s", strings.Join(problems, "; "))
	}
	var fk int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&fk); err != nil {
		return Counts{}, fmt.Errorf("foreign_key_check: %w", err)
	}
	if fk > 0 {
		return Counts{}, fmt.Errorf("foreign_key_check: %d rows point at rows that do not exist", fk)
	}
	// With rank 1, "the contents of the index are only compared to the
	// contents of the external content table"; a discrepancy fails with
	// SQLITE_CORRUPT_VTAB (https://sqlite.org/fts5.html, the integrity-check
	// command, checked 15 Dec 2026).
	if _, err := db.ExecContext(ctx, `INSERT INTO entries_fts (entries_fts, rank) VALUES ('integrity-check', 1)`); err != nil {
		return Counts{}, fmt.Errorf("search index integrity-check: %w", err)
	}
	c, err := tally(ctx, db)
	if err != nil {
		return Counts{}, err
	}
	ms, err := loadMigrations()
	if err != nil {
		return Counts{}, err
	}
	if latest := ms[len(ms)-1].version; c.Schema < 1 || c.Schema > latest {
		return Counts{}, fmt.Errorf("schema version %d: this binary knows 1 to %d", c.Schema, latest)
	}
	return c, nil
}
