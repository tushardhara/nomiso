package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// PRD 10.5 step 5: "If the entry was in a delivered digest, offers to send a
// one-line correction notice." Withdrawal reports those digests
// (Withdrawal.EmailedDigests); the author then asks for the notice, or not.
// It is never sent by itself: the author decides whether a correction draws
// more attention to the entry than it is worth.

// CorrectionJobKind is the job that emails a correction notice
// (jobs.KindCorrection). Its payload names the entry: {"entry_id": N}.
const CorrectionJobKind = "correction"

// ErrNotWithdrawn is a correction notice asked for an entry that is not
// withdrawn.
var ErrNotWithdrawn = errors.New("the entry is not withdrawn")

// ErrNotEmailed is a correction notice asked for an entry that was in no
// delivered digest or brief: there is nothing to correct.
var ErrNotEmailed = errors.New("the entry was in no digest that was emailed")

// CorrectionNotice is what RequestCorrectionNotice did.
type CorrectionNotice struct {
	// Digests are the delivered digests and briefs that listed the entry.
	Digests []DigestRef
	// Queued: the notice was queued now. False: it was queued (or sent)
	// before, and is not sent twice.
	Queued bool
}

// RequestCorrectionNotice queues the one-line correction notice for one of
// the person's own withdrawn entries that was in a delivered digest or brief
// (PRD 10.5 step 5), once per entry: asking again changes nothing. Another
// person's entry, or none, is ErrNotFound; an entry not withdrawn is
// ErrNotWithdrawn; one in no delivered digest is ErrNotEmailed. The notice
// names the entry's id and the digests' dates, nothing of its text. Queuing
// is audited as entry.correction_notice.
func (s *Store) RequestCorrectionNotice(ctx context.Context, personID, entryID int64, via string) (CorrectionNotice, error) {
	var cn CorrectionNotice
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		cn = CorrectionNotice{}
		var status string
		err := tx.QueryRowContext(ctx, `SELECT status FROM entries WHERE id = ? AND author_id = ?`, entryID, personID).Scan(&status)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return err
		case status != StatusWithdrawn:
			return ErrNotWithdrawn
		}
		if cn.Digests, err = emailedDigests(ctx, tx, entryID); err != nil {
			return err
		}
		if len(cn.Digests) == 0 {
			return ErrNotEmailed
		}
		now := s.Now()
		n, err := execCount(ctx, tx, `INSERT INTO jobs (kind, payload, run_after, created)
			SELECT ?1, json_object('entry_id', ?2), ?3, ?3
			WHERE NOT EXISTS (SELECT 1 FROM jobs WHERE kind = ?1
				AND CASE WHEN json_valid(payload) THEN json_extract(payload, '$.entry_id') END = ?2)`,
			CorrectionJobKind, entryID, now)
		if err != nil || n == 0 {
			return err
		}
		cn.Queued = true
		return audit(ctx, tx, now, &personID, via, "entry.correction_notice",
			fmt.Sprintf("entry %d: %d digests", entryID, len(cn.Digests)))
	})
	for _, sentinel := range []error{ErrNotFound, ErrNotWithdrawn, ErrNotEmailed} {
		if errors.Is(err, sentinel) {
			return CorrectionNotice{}, sentinel
		}
	}
	if err != nil {
		return CorrectionNotice{}, fmt.Errorf("store: correction notice for entry %d: %w", entryID, err)
	}
	return cn, nil
}

// CorrectionDigests lists the delivered digests and briefs that listed
// withdrawn entry id, oldest first: what its correction notice names. It
// returns nothing for an entry that is not withdrawn.
func (s *Store) CorrectionDigests(ctx context.Context, id int64) ([]DigestRef, error) {
	var status string
	err := s.DB.QueryRowContext(ctx, `SELECT status FROM entries WHERE id = ?`, id).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && status != StatusWithdrawn) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: correction digests for entry %d: %w", id, err)
	}
	ds, err := emailedDigests(ctx, s.DB, id)
	if err != nil {
		return nil, fmt.Errorf("store: correction digests for entry %d: %w", id, err)
	}
	return ds, nil
}
