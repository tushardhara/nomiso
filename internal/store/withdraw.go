package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"
)

// Withdrawal (PRD 10.5). Withdrawing an entry blanks its text (step 1) and,
// in the same transaction, takes it out of everything derived from it
// (steps 2 to 4), so that once it commits no text of the entry is left in the
// database but its dedupe tombstone, a salted hash (section 8):
//
//   - its embedding, if any, is deleted (migration 0014), so hybrid search
//     and job place cannot find it by meaning;
//   - links to or from it are dismissed and lose their note, which a model or
//     a person wrote about it (step 2);
//   - insights citing it are dismissed and their body is replaced, since the
//     review job wrote every sentence of it about the cited entries together
//     (step 2);
//   - every sentence citing it leaves the current understanding of every
//     thread and every stored revision (history keeps the rest, and the
//     revision dates), and its digest in a thread's refresh_seen, a hash of
//     its fields, becomes SeenWithdrawn (step 3, and section 7's history);
//   - its thread, and every thread whose understanding lost a sentence or
//     whose last refresh read it, is marked stale with job refresh queued
//     (step 3), so the understanding is rewritten without it within one
//     refresh (PRD 17, M3); it has already lost the entry's sentences;
//   - an entry it superseded is no longer marked as superseded (section 8,
//     "Not decided here", decided by PR 23): the old entry reads as current
//     again, and Withdrawal.Unsuperseded names it so the author can withdraw
//     it too;
//   - every stored digest and meeting brief that listed or cited it is
//     flagged corrected and its stored copy rendered again, as the
//     template, without it (step 4), delivered or not, so a retry never
//     sends it;
//   - its job place loses its thread hint, its capture loses any pasted text
//     and, once no live entry of the capture is left, the chat title; a
//     thread left with no live entry gets a neutral title and objective,
//     since job place may have written them from the entry, and goes
//     dormant, so job place does not offer it.
//
// Step 5, the correction notice for a digest already emailed, is offered
// through Withdrawal.EmailedDigests and RequestCorrectionNotice: emails
// cannot be recalled.

// SeenWithdrawn replaces a withdrawn entry's digest in threads.refresh_seen:
// it is not a hash of anything, and it never equals an entry's Digest, so
// job refresh still sees that the entry left the thread.
const SeenWithdrawn = "withdrawn"

// InsightWithdrawnBody replaces the body of an insight that cited a withdrawn
// entry (insights.body must not be empty).
const InsightWithdrawnBody = "[withdrawn: this insight cited an entry its author withdrew]"

// WithdrawnObjective is the objective of a thread left with no live entry
// by a withdrawal; its title becomes WithdrawnThreadTitle.
const WithdrawnObjective = "[withdrawn: every entry of this thread was withdrawn]"

// WithdrawnThreadTitle is the title of a thread left with no live entry by a
// withdrawal.
func WithdrawnThreadTitle(id int64) string { return fmt.Sprintf("[withdrawn thread %d]", id) }

// DigestRef names one stored digest.
type DigestRef struct {
	ID        int64
	Kind      string // daily, meeting
	PeriodEnd string
}

// Withdrawal is what withdrawing an entry did (PRD 10.5).
type Withdrawal struct {
	EntryID int64
	// Changed: the entry was withdrawn now. False: it was withdrawn
	// already, and nothing changed.
	Changed bool
	// Links counts links to or from it dismissed or cleared of their note;
	// Insights the insights citing it dismissed or cleared.
	Links, Insights int
	// Understandings counts threads whose current understanding lost the
	// sentences citing it; Revisions the stored revisions that did.
	Understandings, Revisions int
	// Digests counts stored digests flagged corrected and re-rendered.
	Digests int
	// StaleThreads were marked stale, each with job refresh queued unless
	// one was queued or running already.
	StaleThreads []int64
	// Unsuperseded are the entries it had superseded: they are no longer
	// marked superseded, and read as current again.
	Unsuperseded []int64
	// EmailedDigests are the delivered digests that listed it, oldest
	// first: their emails cannot be recalled, and the author may send a
	// one-line correction notice (RequestCorrectionNotice). Set also when
	// Changed is false.
	EmailedDigests []DigestRef
}

func (w Withdrawal) auditTarget() string {
	return fmt.Sprintf("entry %d: %d links, %d insights dismissed; %d understandings, %d revisions, %d digests corrected; "+
		"%d threads stale; %d entries no longer superseded", w.EntryID, w.Links, w.Insights, w.Understandings, w.Revisions,
		w.Digests, len(w.StaleThreads), len(w.Unsuperseded))
}

// WithdrawEntry is Withdraw reporting only whether anything changed.
func (s *Store) WithdrawEntry(ctx context.Context, personID, entryID int64, via string) (bool, error) {
	w, err := s.Withdraw(ctx, personID, entryID, via)
	return w.Changed, err
}

// Withdraw withdraws one of the person's own entries, draft or shared (PRD
// 10.5), in one transaction: status withdrawn; title, body and detail
// blanked, which also takes it out of the search index (the FTS5 table has
// secure-delete set, migration 0011, so its words leave the index too); the
// id stays so citations resolve to "[withdrawn]"; and everything derived
// from it as the package comment above lists. Its tombstone (dedupe_salt,
// dedupe_hash and, after a correction, dedupe_hash_corrected) stays, so the
// same entry sent again from the same conversation, in its first or its
// corrected wording, is reported as withdrawn, not saved.
//
// Withdrawing an entry that is already withdrawn changes nothing and is not
// audited; EmailedDigests is still reported. If the person has no entry
// with that id, it returns ErrNotFound: another person's entry, draft or
// shared, answers exactly like an id that does not exist. The audit row
// (entry.withdraw) holds ids and counts, never text.
func (s *Store) Withdraw(ctx context.Context, personID, entryID int64, via string) (Withdrawal, error) {
	var w Withdrawal
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		w = Withdrawal{EntryID: entryID}
		var status string
		var thread sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT status, thread_id FROM entries WHERE id = ? AND author_id = ?`,
			entryID, personID).Scan(&status, &thread)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return err
		}
		if status != StatusWithdrawn {
			if _, err := tx.ExecContext(ctx, `UPDATE entries SET status = 'withdrawn', title = '', body = '', detail = NULL
				WHERE id = ?`, entryID); err != nil {
				return err
			}
			// Its vector (migration 0014) goes in the same transaction: no
			// search or placement may find it by meaning either.
			if _, err := tx.ExecContext(ctx, `DELETE FROM entry_embeddings WHERE entry_id = ?`, entryID); err != nil {
				return fmt.Errorf("embedding: %w", err)
			}
			// A shared entry's thread read it (step 3); a draft never
			// reached a refresh, but anything else of it is cleaned the same.
			var stale int64
			if status == StatusShared && thread.Valid {
				stale = thread.Int64
			}
			now := s.Now()
			if err := s.propagate(ctx, tx, now, entryID, stale, &w); err != nil {
				return err
			}
			w.Changed = true
			if err := audit(ctx, tx, now, &personID, via, "entry.withdraw", w.auditTarget()); err != nil {
				return err
			}
		}
		w.EmailedDigests, err = emailedDigests(ctx, tx, entryID)
		return err
	})
	if errors.Is(err, ErrNotFound) {
		return Withdrawal{}, ErrNotFound
	}
	if err != nil {
		return Withdrawal{}, fmt.Errorf("store: withdraw entry %d: %w", entryID, err)
	}
	return w, nil
}

// propagate takes withdrawn entry id out of everything derived from it (the
// package comment above), counting into w. staleThread, if not 0, is marked
// stale whatever else changed. It is safe to run again: a second run finds
// nothing to change, which is how migration 0011 catches up entries
// withdrawn before it.
func (s *Store) propagate(ctx context.Context, tx *sql.Tx, now string, id, staleThread int64, w *Withdrawal) error {
	stale := map[int64]bool{}
	if staleThread != 0 {
		stale[staleThread] = true
	}
	var err error

	// Step 2: links and insights.
	if w.Links, err = execCount(ctx, tx, `UPDATE links SET state = 'dismissed', note = NULL
		WHERE (from_entry = ?1 OR to_entry = ?1) AND (state != 'dismissed' OR note IS NOT NULL)`, id); err != nil {
		return fmt.Errorf("links: %w", err)
	}
	if w.Insights, err = execCount(ctx, tx, `UPDATE insights SET dismissed = 1, body = ?2
		WHERE EXISTS (SELECT 1 FROM json_each(insights.entry_ids) j WHERE j.value = ?1)
			AND (dismissed = 0 OR body != ?2)`, id, InsightWithdrawnBody); err != nil {
		return fmt.Errorf("insights: %w", err)
	}

	// Entries it superseded read as current again; their threads read them
	// with superseded_by, so they change.
	rows, err := tx.QueryContext(ctx, `UPDATE entries SET superseded_by = NULL WHERE superseded_by = ?
		RETURNING id, COALESCE(thread_id, 0), status`, id)
	if err != nil {
		return fmt.Errorf("superseded: %w", err)
	}
	for rows.Next() {
		var old, th int64
		var st string
		if err := rows.Scan(&old, &th, &st); err != nil {
			rows.Close()
			return fmt.Errorf("superseded: %w", err)
		}
		w.Unsuperseded = append(w.Unsuperseded, old)
		if th != 0 && st == StatusShared {
			stale[th] = true
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("superseded: %w", err)
	}
	slices.Sort(w.Unsuperseded)

	// Step 3, and the history of section 7: sentences citing it leave every
	// understanding and every revision, and the headings over them
	// (ScrubWithdrawn). The current understanding is rewritten in place, not
	// through setUnderstanding, so the text that cited it is never saved as
	// a revision.
	tag := "#" + strconv.FormatInt(id, 10)
	type text struct {
		thread int64
		rev    int
		md     string
	}
	read := func(query string, withRev bool) ([]text, error) {
		rows, err := tx.QueryContext(ctx, query, tag)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []text
		for rows.Next() {
			var t text
			dest := []any{&t.thread, &t.md}
			if withRev {
				dest = []any{&t.thread, &t.rev, &t.md}
			}
			if err := rows.Scan(dest...); err != nil {
				return nil, err
			}
			if mentions(t.md, id) {
				out = append(out, t)
			}
		}
		return out, rows.Err()
	}
	current, err := read(`SELECT id, understanding_md FROM threads WHERE instr(understanding_md, ?) > 0`, false)
	if err != nil {
		return fmt.Errorf("understandings: %w", err)
	}
	for _, t := range current {
		if _, err := tx.ExecContext(ctx, `UPDATE threads SET understanding_md = ? WHERE id = ?`,
			ScrubWithdrawn(t.md, id), t.thread); err != nil {
			return fmt.Errorf("understanding of thread %d: %w", t.thread, err)
		}
		w.Understandings++
		stale[t.thread] = true
	}
	revs, err := read(`SELECT thread_id, rev, understanding_md FROM thread_revisions WHERE instr(understanding_md, ?) > 0`, true)
	if err != nil {
		return fmt.Errorf("revisions: %w", err)
	}
	for _, t := range revs {
		// A revision left empty stays, empty: its date is history too.
		if _, err := tx.ExecContext(ctx, `UPDATE thread_revisions SET understanding_md = ? WHERE thread_id = ? AND rev = ?`,
			ScrubWithdrawn(t.md, id), t.thread, t.rev); err != nil {
			return fmt.Errorf("revision %d of thread %d: %w", t.rev, t.thread, err)
		}
		w.Revisions++
	}
	seenKey := `$."` + strconv.FormatInt(id, 10) + `"`
	rows, err = tx.QueryContext(ctx, `UPDATE threads SET refresh_seen = json_set(refresh_seen, ?1, ?2)
		WHERE refresh_seen IS NOT NULL AND json_extract(refresh_seen, ?1) IS NOT NULL AND json_extract(refresh_seen, ?1) != ?2
		RETURNING id`, seenKey, SeenWithdrawn)
	if err != nil {
		return fmt.Errorf("refresh_seen: %w", err)
	}
	for rows.Next() {
		var th int64
		if err := rows.Scan(&th); err != nil {
			rows.Close()
			return fmt.Errorf("refresh_seen: %w", err)
		}
		stale[th] = true
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("refresh_seen: %w", err)
	}

	// Step 3: stale, and job refresh queued now rather than at night.
	for th := range stale {
		w.StaleThreads = append(w.StaleThreads, th)
	}
	slices.Sort(w.StaleThreads)
	for _, th := range w.StaleThreads {
		if _, err := tx.ExecContext(ctx, `UPDATE threads SET stale = 1 WHERE id = ?`, th); err != nil {
			return fmt.Errorf("stale thread %d: %w", th, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO jobs (kind, payload, run_after, created)
			SELECT ?1, json_object('thread_id', ?2), ?3, ?3
			WHERE NOT EXISTS (SELECT 1 FROM jobs j WHERE j.kind = ?1 AND j.state IN ('queued', 'running')
				AND CASE WHEN json_valid(j.payload) THEN json_extract(j.payload, '$.thread_id') END = ?2)`,
			RefreshJobKind, th, now); err != nil {
			return fmt.Errorf("queue refresh of thread %d: %w", th, err)
		}
	}

	// Free text kept beside it: its job place's hint, its capture's pasted
	// text and chat title, and the title and objective of a thread left
	// with no live entry.
	if _, err := tx.ExecContext(ctx, `UPDATE jobs SET payload = json_remove(payload, '$.thread_hint')
		WHERE kind = ? AND json_valid(payload) AND json_extract(payload, '$.entry_id') = ?
			AND json_extract(payload, '$.thread_hint') IS NOT NULL`, PlaceJobKind, id); err != nil {
		return fmt.Errorf("place job: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE captures SET raw_text = NULL
		WHERE id = (SELECT capture_id FROM entries WHERE id = ?) AND raw_text IS NOT NULL`, id); err != nil {
		return fmt.Errorf("capture: %w", err)
	}
	// A capture's result lists the entries a request submitted, its own and
	// those it found already saved, so either kind of capture may name it.
	if _, err := tx.ExecContext(ctx, `UPDATE captures SET source_ref = NULL
		WHERE source_ref IS NOT NULL
			AND (id = (SELECT capture_id FROM entries WHERE id = ?1)
				OR (json_valid(result) AND EXISTS (SELECT 1 FROM json_each(result) j WHERE json_extract(j.value, '$.id') = ?1)))
			AND NOT EXISTS (SELECT 1 FROM entries e WHERE e.status IN ('draft', 'shared')
				AND (e.capture_id = captures.id OR (json_valid(captures.result)
					AND e.id IN (SELECT json_extract(j.value, '$.id') FROM json_each(captures.result) j))))`, id); err != nil {
		return fmt.Errorf("capture title: %w", err)
	}
	var thread sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT thread_id FROM entries WHERE id = ?`, id).Scan(&thread); err != nil {
		return fmt.Errorf("thread: %w", err)
	}
	if thread.Valid {
		title := WithdrawnThreadTitle(thread.Int64)
		// Dormant too, so job place does not offer it for new entries.
		if _, err := tx.ExecContext(ctx, `UPDATE threads SET title = ?2, objective = ?3,
				state = CASE WHEN state IN ('active', 'blocked') THEN 'dormant' ELSE state END
			WHERE id = ?1 AND title != ?2
				AND NOT EXISTS (SELECT 1 FROM entries e WHERE e.thread_id = ?1 AND e.status IN ('draft', 'shared'))
				AND NOT EXISTS (SELECT 1 FROM threads t WHERE t.title = ?2 COLLATE NOCASE)`,
			thread.Int64, title, WithdrawnObjective); err != nil {
			return fmt.Errorf("thread %d title: %w", thread.Int64, err)
		}
	}

	// Step 4: every stored digest that listed it.
	if w.Digests, err = s.correctDigests(ctx, tx, id); err != nil {
		return fmt.Errorf("digests: %w", err)
	}
	return nil
}

func execCount(ctx context.Context, tx *sql.Tx, query string, args ...any) (int, error) {
	r, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	n, err := r.RowsAffected()
	return int(n), err
}

// correctDigests flags every stored digest and meeting brief whose entry_ids
// list id (every entry it listed or cited: store.CreateDigest) as corrected,
// and replaces its stored copy with the template rendered again for its
// period from what is shared now, which leaves the withdrawn entry out
// wherever it appeared: listed, cited, in a link or an insight (PRD 10.5
// step 4, "re-renders the stored copy without it"). A written (LLM) copy is
// replaced the same way, since its sentences may speak of several entries at
// once; synthesis becomes template. The rendering is the WithDigestRender
// function's; without one the copy becomes correctedDigestBody. entry_ids
// keeps every id it had, so the digest still says what it covered, the
// subject stays as sent, and prepare_meeting builds a fresh brief rather than
// return this one; it gains the entries the new copy shows that the old one
// did not (a written brief cites fewer link ends than the template lists),
// so a later withdrawal of one of those finds this copy too. Undelivered or
// not, a retry sends the corrected copy.
func (s *Store) correctDigests(ctx context.Context, tx *sql.Tx, id int64) (int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, kind, period_start, period_end, body_md, entry_ids, synthesis, corrected FROM digests
		WHERE EXISTS (SELECT 1 FROM json_each(digests.entry_ids) j WHERE j.value = ?) ORDER BY id`, id)
	if err != nil {
		return 0, err
	}
	type row struct {
		id                   int64
		kind, start, end     string
		body, ids, synthesis string
		corrected            bool
	}
	var ds []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.kind, &r.start, &r.end, &r.body, &r.ids, &r.synthesis, &r.corrected); err != nil {
			rows.Close()
			return 0, err
		}
		ds = append(ds, r)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	n := 0
	for _, d := range ds {
		body, shown, err := s.rerenderDigest(ctx, tx, d.kind, d.start, d.end)
		if err != nil {
			return 0, fmt.Errorf("digest %d: %w", d.id, err)
		}
		var had []int64
		if err := json.Unmarshal([]byte(d.ids), &had); err != nil {
			return 0, fmt.Errorf("digest %d entry_ids: %w", d.id, err)
		}
		all := slices.Compact(slices.Sorted(slices.Values(slices.Concat(had, shown))))
		idsJSON, err := json.Marshal(all)
		if err != nil {
			return 0, err
		}
		if body == d.body && string(idsJSON) == d.ids && d.synthesis == DigestTemplate && d.corrected {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE digests SET body_md = ?, entry_ids = ?, synthesis = ?, corrected = 1 WHERE id = ?`,
			body, string(idsJSON), DigestTemplate, d.id); err != nil {
			return 0, fmt.Errorf("digest %d: %w", d.id, err)
		}
		n++
	}
	return n, nil
}

// DigestTemplate is digests.synthesis for a template digest or brief.
const DigestTemplate = "template"

// correctedDigestBody is a corrected digest's stored copy when the store has
// no WithDigestRender function to render the template again (tools and
// tests; nomisod sets one). It holds no entry's text.
const correctedDigestBody = "This Nōmiso digest was corrected: an entry in it was withdrawn by its author after it was made.\n"

// rerenderDigest renders the template digest or brief of kind for the period
// [start, end) again, as the database reads now (periodInput): the
// withdrawn entry is not shared any more, so nothing of it is read. It
// returns the entries the new copy shows, as CreateDigest records them.
func (s *Store) rerenderDigest(ctx context.Context, tx *sql.Tx, kind, start, end string) (string, []int64, error) {
	if s.digestRender == nil {
		return correctedDigestBody, nil, nil
	}
	from, err1 := time.Parse(TimeLayout, start)
	to, err2 := time.Parse(TimeLayout, end)
	if err := errors.Join(err1, err2); err != nil {
		return "", nil, fmt.Errorf("period: %w", err)
	}
	in, err := periodInput(ctx, tx, kind, from, to)
	if err != nil {
		return "", nil, err
	}
	body := s.digestRender(in)
	return body, digestEntryIDs(in, body), nil
}

// emailedDigests lists the delivered digests whose entry_ids list id,
// oldest first.
func emailedDigests(ctx context.Context, q queryer, id int64) ([]DigestRef, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, kind, period_end FROM digests
		WHERE delivered_at IS NOT NULL AND EXISTS (SELECT 1 FROM json_each(digests.entry_ids) j WHERE j.value = ?)
		ORDER BY period_end, id`, id)
	if err != nil {
		return nil, fmt.Errorf("emailed digests: %w", err)
	}
	defer rows.Close()
	var out []DigestRef
	for rows.Next() {
		var d DigestRef
		if err := rows.Scan(&d.ID, &d.Kind, &d.PeriodEnd); err != nil {
			return nil, fmt.Errorf("emailed digests: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// backfillWithdrawals runs propagate for every entry withdrawn before
// migration 0011, in its transaction, so they leave nothing behind either.
// It writes one audit row with the count, if any.
func (s *Store) backfillWithdrawals(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM entries WHERE status = 'withdrawn' ORDER BY id`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	now := s.Now()
	for _, id := range ids {
		var w Withdrawal
		if err := s.propagate(ctx, tx, now, id, 0, &w); err != nil {
			return fmt.Errorf("entry %d: %w", id, err)
		}
	}
	return audit(ctx, tx, now, nil, "job", "entry.withdraw.backfill", fmt.Sprintf("%d withdrawn entries propagated", len(ids)))
}
