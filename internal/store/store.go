// Package store holds all SQL for nomisod: the SQLite connection, the
// numbered migrations and the queries (PRD section 6).
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// TimeLayout is how every time is stored: UTC, fixed width, so that times
// compare correctly as strings in SQL.
const TimeLayout = "2006-01-02T15:04:05.000Z"

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Store is the nomisod database.
type Store struct {
	DB  *sql.DB
	now func() time.Time
	// upTo stops migration at that version (0: apply all), so tests can
	// build a database as an older binary left it.
	upTo int
	// digestRender renders the template digest again when a withdrawal
	// corrects a written digest (WithDigestRender).
	digestRender func(DigestInput) string
	// maxPeople caps the enabled people (SetMaxPeople); 0 is no limit.
	maxPeople int
}

// Option changes how Open sets up a Store.
type Option func(*Store)

// WithClock replaces time.Now, for tests.
func WithClock(now func() time.Time) Option {
	return func(s *Store) { s.now = now }
}

// WithDigestRender sets how a written (LLM) digest is rendered again, as
// the template, when an entry it listed is withdrawn (PRD 10.5 step 4). The
// template lives in internal/jobs, which imports the store; nomisod passes
// it here. Without it such a digest's stored copy becomes a fixed line
// saying it was corrected.
func WithDigestRender(render func(DigestInput) string) Option {
	return func(s *Store) { s.digestRender = render }
}

// Open opens (creating if needed) the SQLite file at path, applies any
// pending migrations and returns the Store.
//
// Every connection gets the settings Litestream asks for
// (https://litestream.io/tips/, checked 9 Dec 2026): WAL mode, a 5-second
// busy timeout and foreign keys on. synchronous=NORMAL is safe in WAL mode.
// The settings go in the DSN because modernc.org/sqlite runs each _pragma on
// every new connection (go doc modernc.org/sqlite.Driver.Open, v1.64.0).
// _txlock=immediate makes write transactions take the write lock at BEGIN,
// so two writers wait on busy_timeout instead of failing to upgrade a lock.
//
// secure_delete(1) makes SQLite overwrite deleted content with zeros rather
// than leave it in the file (PRD 10.5: a withdrawn entry's text must not
// stay behind; "fast" would leave forensic traces on freelist pages:
// https://sqlite.org/pragma.html#pragma_secure_delete, checked 10 Dec 2026).
// The WAL keeps old page images until they are overwritten, and Litestream's
// replica keeps them for its retention (PRD 10.6, backups 30 days): that
// copy is out of this process's reach.
func Open(ctx context.Context, dbPath string, opts ...Option) (*Store, error) {
	if dbPath == "" || strings.ContainsAny(dbPath, "?#") || strings.HasPrefix(dbPath, "file:") {
		return nil, fmt.Errorf("store: database path %q must be a plain file name", dbPath)
	}
	dsn := dbPath + "?" + strings.Join([]string{
		"_pragma=journal_mode(WAL)",
		"_pragma=busy_timeout(5000)",
		"_pragma=foreign_keys(1)",
		"_pragma=synchronous(NORMAL)",
		"_pragma=secure_delete(1)",
		"_txlock=immediate",
	}, "&")
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", dbPath, err)
	}
	s := &Store{DB: db, now: time.Now}
	for _, o := range opts {
		o(s)
	}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Clocked returns a Store on the same database whose clock is now. Writes
// through it are stamped with that clock's times; the seeder (internal/seed)
// uses it to write a dataset at fixed times. Close the original, not the copy.
func (s *Store) Clocked(now func() time.Time) *Store {
	c := *s
	c.now = now
	return &c
}

// Close closes the database.
func (s *Store) Close() error { return s.DB.Close() }

// Now returns the store's current time in TimeLayout.
func (s *Store) Now() string { return s.now().UTC().Format(TimeLayout) }

type migration struct {
	version int
	name    string
	sql     string
}

func loadMigrations() ([]migration, error) {
	names, err := fs.Glob(migrationFiles, "migrations/*.sql")
	if err != nil {
		return nil, fmt.Errorf("store: list migrations: %w", err)
	}
	var out []migration
	seen := map[int]string{}
	for _, n := range names {
		base := path.Base(n)
		num, _, ok := strings.Cut(base, "_")
		v, err := strconv.Atoi(num)
		if !ok || err != nil || v <= 0 {
			return nil, fmt.Errorf("store: migration %s: name must start with a positive number and _", base)
		}
		if prev, dup := seen[v]; dup {
			return nil, fmt.Errorf("store: migrations %s and %s share number %d", prev, base, v)
		}
		seen[v] = base
		b, err := migrationFiles.ReadFile(n)
		if err != nil {
			return nil, fmt.Errorf("store: read %s: %w", base, err)
		}
		out = append(out, migration{version: v, name: base, sql: string(b)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	return out, nil
}

// migrationHooks run Go code after a migration's SQL, in its transaction,
// for what SQL alone cannot do.
var migrationHooks = map[int]func(*Store, context.Context, *sql.Tx) error{
	// 0011: entries withdrawn before PR 23 leave nothing behind either
	// (PRD 10.5).
	11: (*Store).backfillWithdrawals,
	// 0012: an upgraded database keeps the Playable profile.
	12: (*Store).markPlayableUpgrade,
}

// migrate applies every migration newer than the database's version, each in
// its own transaction, and records it in schema_migrations.
func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.DB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied TEXT NOT NULL)`); err != nil {
		return fmt.Errorf("store: create schema_migrations: %w", err)
	}
	ms, err := loadMigrations()
	if err != nil {
		return err
	}
	var current int
	if err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return fmt.Errorf("store: read schema version: %w", err)
	}
	if n := len(ms); n > 0 && current > ms[n-1].version {
		return fmt.Errorf("store: database schema version %d is newer than this binary (%d)", current, ms[n-1].version)
	}
	for _, m := range ms {
		if m.version <= current || (s.upTo > 0 && m.version > s.upTo) {
			continue
		}
		if err := s.inTx(ctx, func(tx *sql.Tx) error {
			// Re-check inside the write transaction: another process may
			// have applied it since the version was read above.
			var done int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, m.version).Scan(&done); err != nil {
				return fmt.Errorf("check: %w", err)
			}
			if done > 0 {
				return nil
			}
			if _, err := tx.ExecContext(ctx, m.sql); err != nil {
				return fmt.Errorf("apply: %w", err)
			}
			if hook := migrationHooks[m.version]; hook != nil {
				if err := hook(s, ctx, tx); err != nil {
					return fmt.Errorf("apply: %w", err)
				}
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, name, applied) VALUES (?, ?, ?)`,
				m.version, m.name, s.Now())
			return err
		}); err != nil {
			return fmt.Errorf("store: migration %s: %w", m.name, err)
		}
	}
	return nil
}

// SchemaVersion returns the highest applied migration number.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v)
	if err != nil {
		return 0, fmt.Errorf("store: read schema version: %w", err)
	}
	return v, nil
}

// inTx runs fn in a transaction, committing on success.
func (s *Store) inTx(ctx context.Context, fn func(*sql.Tx) error) (err error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, rollback(tx))
		}
	}()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func rollback(tx *sql.Tx) error {
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		return fmt.Errorf("rollback: %w", err)
	}
	return nil
}
