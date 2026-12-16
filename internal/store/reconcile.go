package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Revocations is what the database a restore replaces says must stay
// withdrawn, disabled or revoked. A backup is older than that database:
// without carrying these over, a restore would bring back text its author
// withdrew since the backup (PRD 10.5, withdrawn stays withdrawn) and access
// an admin took away (docs/backup-restore.md, "Withdrawals and restores").
type Revocations struct {
	Withdrawn []WithdrawnRef
	// Disabled names the people disabled there.
	Disabled []string
	// Live holds the token hashes of the credentials there that are not
	// revoked. Any other credential in the restored database was revoked,
	// signed out or removed since the backup, or never existed there.
	Live map[string]bool // People counts the people there; 0 means an empty database, which
	// has nothing to carry over.
	People int
}

// WithdrawnRef identifies a withdrawn entry: its id, author and creation
// time, which a withdrawal keeps. All three must match in the restored
// database, so a backup from another installation, whose ids mean other
// entries, never has an unrelated entry withdrawn.
type WithdrawnRef struct {
	ID, AuthorID int64
	Created      string
}

// ReadRevocations reads the Revocations of the database file at path
// without migrating or changing it.
func ReadRevocations(ctx context.Context, path string) (Revocations, error) {
	db, err := openFile(path)
	if err != nil {
		return Revocations{}, fmt.Errorf("store: read revocations: %w", err)
	}
	defer db.Close()
	r := Revocations{Live: map[string]bool{}}
	rows, err := db.QueryContext(ctx, `SELECT id, author_id, created FROM entries WHERE status = 'withdrawn' ORDER BY id`)
	if err != nil {
		return Revocations{}, fmt.Errorf("store: read revocations of %s: %w", path, err)
	}
	for rows.Next() {
		var w WithdrawnRef
		if err := rows.Scan(&w.ID, &w.AuthorID, &w.Created); err != nil {
			rows.Close()
			return Revocations{}, fmt.Errorf("store: read revocations of %s: %w", path, err)
		}
		r.Withdrawn = append(r.Withdrawn, w)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Revocations{}, fmt.Errorf("store: read revocations of %s: %w", path, err)
	}
	if r.Disabled, err = column(ctx, db, `SELECT name FROM people WHERE disabled = 1 ORDER BY name`); err != nil {
		return Revocations{}, fmt.Errorf("store: read revocations of %s: %w", path, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM people`).Scan(&r.People); err != nil {
		return Revocations{}, fmt.Errorf("store: read revocations of %s: %w", path, err)
	}
	live, err := column(ctx, db, `SELECT token_hash FROM credentials WHERE revoked = 0`)
	if err != nil {
		return Revocations{}, fmt.Errorf("store: read revocations of %s: %w", path, err)
	}
	for _, h := range live {
		r.Live[h] = true
	}
	return r, nil
}

// Carried is what CarryOver changed in the restored database.
type Carried struct {
	Withdrawn, Disabled, Revoked int
	// Mismatched are withdrawn entries whose id is another entry in the
	// restored database (another author or creation time): left alone.
	Mismatched []int64
	// Kept are people CarryOver could not disable: the restored database's
	// last admin. An admin must disable them by hand.
	Kept []string
}

// CarryOver applies r to s, the restored database: it withdraws each entry
// r lists that s holds unwithdrawn (with everything a withdrawal does:
// search index, embeddings, links, insights, understandings, digests),
// disables each person r lists (which revokes their credentials), and
// revokes every credential not live in r. Each step is the store's own
// operation, audited as admin; running it twice changes nothing more.
func (s *Store) CarryOver(ctx context.Context, r Revocations) (Carried, error) {
	var c Carried
	for _, w := range r.Withdrawn {
		var author int64
		var created, status string
		err := s.DB.QueryRowContext(ctx, `SELECT author_id, created, status FROM entries WHERE id = ?`, w.ID).Scan(&author, &created, &status)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			continue // made after the backup: not in it
		case err != nil:
			return c, fmt.Errorf("store: carry over withdrawal of entry %d: %w", w.ID, err)
		case author != w.AuthorID || created != w.Created:
			c.Mismatched = append(c.Mismatched, w.ID)
			continue
		case status == StatusWithdrawn:
			continue
		}
		if _, err := s.Withdraw(ctx, author, w.ID, "admin"); err != nil {
			return c, fmt.Errorf("store: carry over withdrawal of entry %d: %w", w.ID, err)
		}
		c.Withdrawn++
	}
	for _, name := range r.Disabled {
		var disabled bool
		err := s.DB.QueryRowContext(ctx, `SELECT disabled FROM people WHERE name = ?`, name).Scan(&disabled)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && disabled) {
			continue
		}
		if err != nil {
			return c, fmt.Errorf("store: carry over disabling %q: %w", name, err)
		}
		if _, err := s.DisablePerson(ctx, name); errors.Is(err, ErrLastAdmin) {
			c.Kept = append(c.Kept, name)
			continue
		} else if err != nil {
			return c, fmt.Errorf("store: carry over disabling %q: %w", name, err)
		}
		c.Disabled++
	}
	live, err := column(ctx, s.DB, `SELECT token_hash FROM credentials WHERE revoked = 0`)
	if err != nil {
		return c, fmt.Errorf("store: carry over revocations: %w", err)
	}
	for _, h := range live {
		if r.Live[h] {
			continue
		}
		if err := s.RevokeCredential(ctx, h); err != nil {
			return c, err
		}
		c.Revoked++
	}
	return c, nil
}

// column reads a one-column query of text.
func column(ctx context.Context, db *sql.DB, q string) ([]string, error) {
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
