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
	// Supersede saves the corrected entry as a new one that replaces this
	// one (PRD 7.1 and 8: "the finding changed"), instead of editing it in
	// place. Only a shared entry is superseded: a draft, which nobody else
	// has seen, is edited in place.
	Supersede bool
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
	// NewID is the entry that supersedes ID (Correction.Supersede), with
	// Kind and Confirmed its own; 0 when ID was edited in place.
	NewID int64
	// DraftEdited: Supersede was asked for a draft, which was edited in
	// place instead.
	DraftEdited bool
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
//
// With Supersede, a shared entry is not changed: see supersede.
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
			if c.Supersede {
				return c.repeatedSupersede(ctx, tx, cur, supersededBy.Int64, &res)
			}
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
		if c.Supersede && status == StatusShared {
			return s.supersede(ctx, tx, c, next, changed, len(salt) > 0, &res)
		}
		res.DraftEdited = c.Supersede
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

// supersede saves next, the corrected entry, as a new shared entry that
// replaces c.EntryID (PRD 7.1, 8: "creates a new entry that supersedes the
// old one"), in CorrectEntry's transaction. History is kept: the old entry
// is not changed but for superseded_by, so it still reads as it did, stays
// in its thread and in search, and its citations still resolve. The new
// entry:
//
//   - is by the same person, in the same capture (a correction is not a
//     new capture, so capture status and the digest's "last capture" are
//     not moved), shared now, with shared_at now, so the next digest lists
//     it;
//   - is in the old entry's thread, with its placed_at, so job place leaves
//     it there, and entryShared marks that thread stale and moves its
//     last_activity; an old entry in no thread gets its job place instead;
//   - has a tombstone of its own if the old one has one (it was saved under
//     a conversation key), so its chat finds it, and withdrawn stays
//     withdrawn for it too;
//   - is a proposed decision if it is a decision: confirmation is for the
//     words confirmed, and the old entry keeps its own;
//   - is linked to the old one by a confirmed human supersedes link, since
//     its author made it.
func (s *Store) supersede(ctx context.Context, tx *sql.Tx, c Correction, next NewEntry, changed []string, tombstoned bool,
	res *CorrectResult) error {
	now := s.Now()
	var captureID int64
	var thread sql.NullInt64
	var placed sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT capture_id, thread_id, placed_at FROM entries WHERE id = ?`, c.EntryID).
		Scan(&captureID, &thread, &placed); err != nil {
		return err
	}
	var salt, hash any
	if tombstoned {
		if c.DedupeKey == nil {
			return errors.New("no DedupeKey for an entry with a tombstone")
		}
		var err error
		if salt, hash, err = newTombstone(c.DedupeKey(next.Kind, next.Title)); err != nil {
			return err
		}
	}
	id, err := addEntry(ctx, tx, captureID, c.PersonID, next, StatusShared, now, now, salt, hash)
	if err != nil {
		return fmt.Errorf("new entry: %w", err)
	}
	if thread.Valid {
		if _, err := tx.ExecContext(ctx, `UPDATE entries SET thread_id = ?, placed_at = ? WHERE id = ?`, thread.Int64, placed, id); err != nil {
			return err
		}
	}
	if err := entryShared(ctx, tx, now, id, ""); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE entries SET superseded_by = ? WHERE id = ?`, id, c.EntryID); err != nil {
		return err
	}
	by := Actor{PersonID: c.PersonID, Via: c.Via}
	l, err := newLink(NewLink{From: id, To: c.EntryID, Relation: RelSupersedes, Origin: OriginHuman, State: LinkConfirmed}, now)
	if err != nil {
		return err
	}
	if err := createLink(ctx, tx, by, &l); err != nil {
		return fmt.Errorf("supersedes link: %w", err)
	}
	*res = CorrectResult{ID: c.EntryID, Status: StatusShared, Kind: next.Kind, Changed: changed, ThreadID: thread.Int64,
		ThreadStale: thread.Valid, NewID: id}
	return audit(ctx, tx, now, by.person(), c.Via, "entry.supersede",
		fmt.Sprintf("entry %d by entry %d: %s", c.EntryID, id, strings.Join(changed, ", ")))
}

// repeatedSupersede answers a supersede of an entry already superseded: if
// its successor reads exactly as this correction would make it, the call is
// a repeat and changes nothing (correct_entry is idempotent); otherwise it is
// a *SupersededError naming the successor, which is the entry to correct.
func (c Correction) repeatedSupersede(ctx context.Context, tx *sql.Tx, cur NewEntry, by int64, res *CorrectResult) error {
	next, _, err := c.apply(cur)
	if err != nil {
		return err
	}
	var succ NewEntry
	var status string
	var thread sql.NullInt64
	var confirmed bool
	err = tx.QueryRowContext(ctx, `SELECT kind, evidence, title, body, COALESCE(detail, ''), status, thread_id, confirmed_by IS NOT NULL
		FROM entries WHERE id = ? AND author_id = ?`, by, c.PersonID).
		Scan(&succ.Kind, &succ.Evidence, &succ.Title, &succ.Body, &succ.Detail, &status, &thread, &confirmed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err != nil || status != StatusShared || succ != next {
		return &SupersededError{EntryID: c.EntryID, By: by}
	}
	*res = CorrectResult{ID: c.EntryID, Status: StatusShared, Kind: succ.Kind, Confirmed: confirmed, ThreadID: thread.Int64, NewID: by}
	return nil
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
