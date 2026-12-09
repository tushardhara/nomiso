package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// SourceWebPaste is captures.source for a chat pasted into the web page
// (route B, PRD section 5).
const SourceWebPaste = "web-paste"

// A pasted chat goes through these steps (PRD sections 5, 10.4 and 13):
//
//  1. CreatePaste stores the capture with its raw text and no entries. Its
//     consent is 'none' until the person ticks items and shares them, so a
//     paste nobody shares never shows in the digest's capture status, which
//     counts only captures with consent.
//  2. Extraction runs. ClearRawText then removes the text whatever the
//     outcome; retention (PurgeRawText) is the backstop for a crash.
//  3. If extraction failed or found nothing, DeletePaste removes the row.
//  4. SharePaste stores the ticked entries as shared, sets consent
//     'explicit' (given by the tick) and clears the raw text again, in one
//     transaction. Sharing the same paste twice returns the first outcome.

// CreatePaste stores a pasted chat as a capture with no entries yet, and
// returns its id. key must be unique (captures.idempotency_key).
func (s *Store) CreatePaste(ctx context.Context, personID int64, rawText, key string) (int64, error) {
	if rawText == "" || key == "" {
		return 0, errors.New("store: create paste: empty text or key")
	}
	var id int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.Now()
		r, err := tx.ExecContext(ctx, `INSERT INTO captures (person_id, source, consent, idempotency_key, raw_text, created)
			VALUES (?, ?, ?, ?, ?, ?)`, personID, SourceWebPaste, ConsentNone, key, rawText, now)
		if err != nil {
			return err
		}
		if id, err = r.LastInsertId(); err != nil {
			return err
		}
		return audit(ctx, tx, now, &personID, "web", "capture.paste", fmt.Sprintf("capture %d", id))
	})
	if err != nil {
		return 0, fmt.Errorf("store: create paste: %w", err)
	}
	return id, nil
}

// ClearRawText removes a capture's pasted text. Clearing it twice is not an
// error.
func (s *Store) ClearRawText(ctx context.Context, captureID int64) error {
	if _, err := s.DB.ExecContext(ctx, `UPDATE captures SET raw_text = NULL WHERE id = ? AND raw_text IS NOT NULL`, captureID); err != nil {
		return fmt.Errorf("store: clear raw text of capture %d: %w", captureID, err)
	}
	return nil
}

// DeletePaste removes one of the person's pasted captures that has nothing
// shared from it: extraction failed or proposed nothing. A capture with
// entries, or another person's, is left alone and reported as ErrNotFound.
func (s *Store) DeletePaste(ctx context.Context, personID, captureID int64) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `DELETE FROM captures WHERE id = ? AND person_id = ? AND source = ? AND result IS NULL
			AND NOT EXISTS (SELECT 1 FROM entries WHERE capture_id = captures.id)`, captureID, personID, SourceWebPaste)
		if err != nil {
			return err
		}
		if n, err := r.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return ErrNotFound
		}
		return audit(ctx, tx, s.Now(), &personID, "web", "capture.discard", fmt.Sprintf("capture %d", captureID))
	})
	if errors.Is(err, ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("store: delete paste %d: %w", captureID, err)
	}
	return nil
}

// SharePaste stores the entries the person ticked from one of their pasted
// chats, shared now with shared_at set, and marks the capture's consent
// explicit. Callers validate the entries first (internal/entrycheck). A
// capture that is not the person's pasted chat is ErrNotFound. A capture
// already shared returns its first outcome with Repeated set, and stores
// nothing new, so a form sent twice does not share twice.
func (s *Store) SharePaste(ctx context.Context, personID, captureID int64, entries []NewEntry) (CaptureResult, error) {
	if len(entries) == 0 {
		return CaptureResult{}, errors.New("store: share paste: no entries")
	}
	res := CaptureResult{CaptureID: captureID}
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var owner int64
		var source string
		var prior sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT person_id, source, result FROM captures WHERE id = ?`, captureID).
			Scan(&owner, &source, &prior)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && (owner != personID || source != SourceWebPaste)) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if prior.Valid {
			res.Repeated = true
			res.Entries, err = repeatedResult(ctx, tx, captureID, personID, prior.String)
			return err
		}
		// Read under the write lock, as in SaveCapture.
		now := s.Now()
		outs := make([]outcome, len(entries))
		ids := make([]string, len(entries))
		for i, e := range entries {
			// No conversation key, so no tombstone (migration 0006).
			id, err := addEntry(ctx, tx, captureID, personID, e, StatusShared, now, now, nil, nil)
			if err != nil {
				return fmt.Errorf("entry %d: %w", i+1, err)
			}
			if err := entryShared(ctx, tx, now, id, ""); err != nil {
				return fmt.Errorf("entry %d: %w", i+1, err)
			}
			outs[i], ids[i] = outcome{ID: id}, strconv.FormatInt(id, 10)
		}
		if err := recordResult(ctx, tx, captureID, outs); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE captures SET consent = ?, raw_text = NULL WHERE id = ?`, ConsentExplicit, captureID); err != nil {
			return err
		}
		target := fmt.Sprintf("capture %d: shared [%s]", captureID, strings.Join(ids, ","))
		if err := audit(ctx, tx, now, &personID, "web", "capture.save", target); err != nil {
			return err
		}
		res.Entries, err = describe(ctx, tx, personID, outs)
		return err
	})
	if errors.Is(err, ErrNotFound) {
		return CaptureResult{}, ErrNotFound
	}
	if err != nil {
		return CaptureResult{}, fmt.Errorf("store: share paste %d: %w", captureID, err)
	}
	return res, nil
}

// OwnEntry is one of a person's entries, as their own page shows it.
type OwnEntry struct {
	ID                     int64
	Kind, Evidence, Status string
	Title, Body, Detail    string
	Source                 string // the capture's source
	Created                string
	SharedAt               string // "" for a draft
	Confirmed              bool   // a decision confirmed by a person
}

// OwnEntries returns the person's entries with this status (draft or
// shared), newest first, at most limit. Only the author's own entries are
// ever read here.
func (s *Store) OwnEntries(ctx context.Context, personID int64, status string, limit int) ([]OwnEntry, error) {
	if status != StatusDraft && status != StatusShared {
		return nil, fmt.Errorf("store: own entries: status %q", status)
	}
	if limit <= 0 {
		return nil, errors.New("store: own entries: limit must be positive")
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT e.id, e.kind, e.evidence, e.status, e.title, e.body, COALESCE(e.detail, ''),
		c.source, e.created, COALESCE(e.shared_at, ''), e.confirmed_by IS NOT NULL
		FROM entries e JOIN captures c ON c.id = e.capture_id
		WHERE e.author_id = ? AND e.status = ?
		ORDER BY COALESCE(e.shared_at, e.created) DESC, e.id DESC LIMIT ?`, personID, status, limit)
	if err != nil {
		return nil, fmt.Errorf("store: own entries: %w", err)
	}
	defer rows.Close()
	out := []OwnEntry{}
	for rows.Next() {
		var e OwnEntry
		if err := rows.Scan(&e.ID, &e.Kind, &e.Evidence, &e.Status, &e.Title, &e.Body, &e.Detail,
			&e.Source, &e.Created, &e.SharedAt, &e.Confirmed); err != nil {
			return nil, fmt.Errorf("store: own entries: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: own entries: %w", err)
	}
	return out, nil
}

// ShareDraft shares one of the person's drafts now, with shared_at set: the
// person's click is the consent (PRD 10.2). It reports whether anything
// changed: an entry of theirs that is not a draft is left alone. Another
// person's entry answers exactly like an id that does not exist
// (ErrNotFound).
func (s *Store) ShareDraft(ctx context.Context, personID, entryID int64, via string) (bool, error) {
	changed := false
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.Now()
		r, err := tx.ExecContext(ctx, `UPDATE entries SET status = 'shared', shared_at = ?
			WHERE id = ? AND author_id = ? AND status = 'draft'`, now, entryID, personID)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			var one int
			err := tx.QueryRowContext(ctx, `SELECT 1 FROM entries WHERE id = ? AND author_id = ?`, entryID, personID).Scan(&one)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		changed = true
		if err := entryShared(ctx, tx, now, entryID, ""); err != nil {
			return err
		}
		return audit(ctx, tx, now, &personID, via, "entry.share", fmt.Sprintf("entry %d", entryID))
	})
	if errors.Is(err, ErrNotFound) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("store: share draft %d: %w", entryID, err)
	}
	return changed, nil
}

// ShareAllDrafts shares every draft of the person now ("share all", PRD
// 10.2) and returns how many it shared.
func (s *Store) ShareAllDrafts(ctx context.Context, personID int64, via string) (int, error) {
	var ids []string
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		ids = nil
		var nums []int64
		rows, err := tx.QueryContext(ctx, `SELECT id FROM entries WHERE author_id = ? AND status = 'draft' ORDER BY id`, personID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids, nums = append(ids, strconv.FormatInt(id, 10)), append(nums, id)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		now := s.Now()
		if _, err := tx.ExecContext(ctx, `UPDATE entries SET status = 'shared', shared_at = ?
			WHERE author_id = ? AND status = 'draft'`, now, personID); err != nil {
			return err
		}
		for _, id := range nums {
			if err := entryShared(ctx, tx, now, id, ""); err != nil {
				return err
			}
		}
		return audit(ctx, tx, now, &personID, via, "entry.share", "entries ["+strings.Join(ids, ",")+"]")
	})
	if err != nil {
		return 0, fmt.Errorf("store: share all drafts: %w", err)
	}
	return len(ids), nil
}

// CaptureStatusOf returns the person's last capture per source, by source
// name, by the digest's rule: captures with consent 'none' do not count. It
// is what the team sees of this person's capture status.
func (s *Store) CaptureStatusOf(ctx context.Context, personID int64) ([]SourceCapture, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT source, MAX(created) FROM captures
		WHERE person_id = ? AND consent != 'none' GROUP BY source ORDER BY source`, personID)
	if err != nil {
		return nil, fmt.Errorf("store: capture status: %w", err)
	}
	defer rows.Close()
	var out []SourceCapture
	for rows.Next() {
		var sc SourceCapture
		if err := rows.Scan(&sc.Source, &sc.Last); err != nil {
			return nil, fmt.Errorf("store: capture status: %w", err)
		}
		out = append(out, sc)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: capture status: %w", err)
	}
	return out, nil
}
