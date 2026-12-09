package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// SupersededError means the entry was replaced by a newer one (PRD 7.1,
// correct_entry's supersede): it stays as history and is not corrected
// again. By is the entry that replaced it.
type SupersededError struct{ EntryID, By int64 }

func (e *SupersededError) Error() string {
	return fmt.Sprintf("entry %d is superseded by entry %d", e.EntryID, e.By)
}

// InvalidEntryError means the corrected entry breaks a rule a new entry must
// pass (Correction.Check). Its text says which rule, never the entry's text.
type InvalidEntryError struct{ Err error }

func (e *InvalidEntryError) Error() string { return e.Err.Error() }
func (e *InvalidEntryError) Unwrap() error { return e.Err }

// Correction is one person's correction of one of their own entries
// (correct_entry, PRD section 8). Nil fields are left as they are. Author
// and status are not correctable: the author is always who wrote it, and
// withdrawal is WithdrawEntry.
type Correction struct {
	PersonID, EntryID int64
	Via               string // audit channel: mcp, cli, web
	Kind, Evidence    *string
	Title, Body       *string
	Detail            *string // "" removes it
	// Check validates and normalises the corrected entry with the rules a
	// new one passes (entrycheck.Check: kinds, lengths, credentials). It is
	// passed in because entrycheck imports this package.
	Check func(NewEntry) (NewEntry, error)
	// DedupeKey is sync_research's (NewCapture.DedupeKey). It is needed for
	// an entry with a tombstone whose kind or title changes.
	DedupeKey func(kind, title string) string
}

// CorrectResult is what CorrectEntry did.
type CorrectResult struct {
	ID        int64
	Status    string // draft or shared
	Kind      string // after the correction
	Confirmed bool   // a decision confirmed by a person, after the correction
	// Changed names the fields that changed, in the order kind, evidence,
	// title, body, detail. Empty: the entry already read like that, and
	// nothing was written.
	Changed []string
	// Unconfirmed: the entry was a confirmed decision, and the correction
	// made it a proposed decision again.
	Unconfirmed bool
	ThreadID    int64 // the entry's thread, 0 for none
	// ThreadStale: the correction marked ThreadID stale (a shared entry in
	// a thread). A draft's correction leaves its thread alone.
	ThreadStale bool
}

// CorrectEntry edits one of the person's own entries in place, in one
// transaction: the id stays, so citations still resolve; the FTS triggers
// reindex the new text; a shared entry's thread becomes stale; and the
// change is audited with the field names only, never the text.
//
//   - Another person's entry, or none, is ErrNotFound: the same answer.
//   - A withdrawn entry is ErrWithdrawn: withdrawn stays withdrawn.
//   - A superseded entry is a *SupersededError: it is history now.
//   - A correction that fails Check is an *InvalidEntryError.
//   - A correction that changes nothing writes nothing, not even an audit
//     row, so repeating one is harmless.
//   - A confirmed decision whose correction changes anything goes back to
//     proposed (confirmed_by NULL): a confirmation is for the words a person
//     confirmed, and an assistant must not be able to change them under it
//     (PRD section 6).
//   - A question that stops being a question is no longer resolved.
//   - The dedupe tombstone keeps the first wording and records the latest
//     (migration 0009), so a chat that sends either again is answered with
//     this entry, and after withdrawal with "withdrawn".
func (s *Store) CorrectEntry(ctx context.Context, c Correction) (CorrectResult, error) {
	if c.Check == nil {
		return CorrectResult{}, errors.New("store: correct entry: no Check")
	}
	var res CorrectResult
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var cur NewEntry
		var status string
		var supersededBy, thread, confirmed sql.NullInt64
		var salt, first []byte
		err := tx.QueryRowContext(ctx, `SELECT kind, evidence, title, body, COALESCE(detail, ''), status, superseded_by,
				thread_id, confirmed_by, dedupe_salt, dedupe_hash
			FROM entries WHERE id = ? AND author_id = ?`, c.EntryID, c.PersonID).
			Scan(&cur.Kind, &cur.Evidence, &cur.Title, &cur.Body, &cur.Detail, &status, &supersededBy, &thread, &confirmed, &salt, &first)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return err
		case status == StatusWithdrawn:
			return ErrWithdrawn
		case supersededBy.Valid:
			return &SupersededError{EntryID: c.EntryID, By: supersededBy.Int64}
		}
		next, changed, err := c.apply(cur)
		if err != nil {
			return err
		}
		res = CorrectResult{ID: c.EntryID, Status: status, Kind: next.Kind, Confirmed: confirmed.Valid, ThreadID: thread.Int64}
		if len(changed) == 0 {
			return nil
		}
		res.Changed, res.Unconfirmed, res.Confirmed = changed, confirmed.Valid, false
		if _, err := tx.ExecContext(ctx, `UPDATE entries SET kind = ?, evidence = ?, title = ?, body = ?, detail = ?,
				confirmed_by = NULL, resolved = CASE WHEN ? = 'question' THEN resolved ELSE 0 END
			WHERE id = ?`, next.Kind, next.Evidence, next.Title, next.Body, nullIfEmpty(next.Detail), next.Kind, c.EntryID); err != nil {
			return err
		}
		if len(salt) > 0 && (next.Kind != cur.Kind || next.Title != cur.Title) {
			if c.DedupeKey == nil {
				return errors.New("no DedupeKey for an entry with a tombstone")
			}
			var latest any // NULL: the first wording again
			if h := tombstoneHash(salt, c.DedupeKey(next.Kind, next.Title)); !bytes.Equal(h, first) {
				latest = h
			}
			if _, err := tx.ExecContext(ctx, `UPDATE entries SET dedupe_hash_corrected = ? WHERE id = ?`, latest, c.EntryID); err != nil {
				return err
			}
		}
		if status == StatusShared && thread.Valid {
			if _, err := tx.ExecContext(ctx, `UPDATE threads SET stale = 1 WHERE id = ?`, thread.Int64); err != nil {
				return err
			}
			res.ThreadStale = true
		}
		target := fmt.Sprintf("entry %d: %s", c.EntryID, strings.Join(changed, ", "))
		if res.Unconfirmed {
			target += "; decision back to proposed"
		}
		return audit(ctx, tx, s.Now(), &c.PersonID, c.Via, "entry.correct", target)
	})
	var inv *InvalidEntryError
	var sup *SupersededError
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrWithdrawn), errors.As(err, &inv), errors.As(err, &sup):
		return CorrectResult{}, err
	case err != nil:
		return CorrectResult{}, fmt.Errorf("store: correct entry %d: %w", c.EntryID, err)
	}
	return res, nil
}

// apply returns cur with the correction's fields, checked, and the names of
// the fields that differ. A field the correction leaves out keeps its stored
// value exactly, even where Check would normalise it.
func (c Correction) apply(cur NewEntry) (NewEntry, []string, error) {
	next := cur
	fields := []struct {
		name string
		in   *string
		dst  *string
	}{
		{"kind", c.Kind, &next.Kind}, {"evidence", c.Evidence, &next.Evidence}, {"title", c.Title, &next.Title},
		{"body", c.Body, &next.Body}, {"detail", c.Detail, &next.Detail},
	}
	for _, f := range fields {
		if f.in != nil {
			*f.dst = *f.in
		}
	}
	checked, err := c.Check(next)
	if err != nil {
		return NewEntry{}, nil, &InvalidEntryError{Err: err}
	}
	out := cur
	stored := []*string{&out.Kind, &out.Evidence, &out.Title, &out.Body, &out.Detail}
	fresh := []string{checked.Kind, checked.Evidence, checked.Title, checked.Body, checked.Detail}
	before := []string{cur.Kind, cur.Evidence, cur.Title, cur.Body, cur.Detail}
	var changed []string
	for i, f := range fields {
		if f.in == nil || fresh[i] == before[i] {
			continue
		}
		*stored[i] = fresh[i]
		changed = append(changed, f.name)
	}
	return out, changed, nil
}
