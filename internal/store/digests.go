package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
)

// DigestDaily is the kind of the daily digest (PRD sections 6 and 14).
const DigestDaily = "daily"

// ErrDigestCovered is returned when a digest of the same kind with a later
// period end already exists: that one covered this period's entries.
var ErrDigestCovered = errors.New("a later digest already covers this period")

// Digest is one row of digests.
type Digest struct {
	ID          int64
	Kind        string // daily, meeting
	PeriodStart string
	PeriodEnd   string
	BodyMD      string
	EntryIDs    []int64 // ascending; never nil
	Synthesis   string  // llm, template
	Corrected   bool
	DeliveredAt string // "" until it was sent to every recipient
	Created     string
}

// DigestEntry is a shared entry as a digest lists it. It carries no detail
// and nothing from the capture: a digest shows title and body only.
type DigestEntry struct {
	ID        int64
	Author    string // people.name
	Kind      string
	Evidence  string
	Title     string
	Body      string
	Confirmed bool // a decision confirmed by a person
	Resolved  bool // a question marked resolved
	SharedAt  string
}

// SourceCapture is a person's last capture from one source.
type SourceCapture struct {
	Source string
	Last   string
}

// CaptureStatus is one enabled person's last capture per source before the
// period end, by source name, not counting captures with consent 'none'.
// Sources is empty if there are none.
type CaptureStatus struct {
	Person  string
	Sources []SourceCapture
}

// DigestInput is what a digest is rendered from, read in the same
// transaction that stores the digest.
type DigestInput struct {
	Kind       string
	Start, End time.Time
	Entries    []DigestEntry   // by author name, then shared_at, then id
	Captures   []CaptureStatus // enabled people, by name
}

// NewDigest describes the digest CreateDigest makes.
type NewDigest struct {
	Kind string
	End  time.Time
	// FirstPeriod is how far back the first digest of its kind reaches.
	FirstPeriod time.Duration
	Synthesis   string
	// Render turns the input into body_md. It runs inside the write
	// transaction, so it must not call the store.
	Render func(DigestInput) (string, error)
}

const digestCols = `id, kind, period_start, period_end, body_md, entry_ids, synthesis, corrected, COALESCE(delivered_at, ''), created`

func scanDigest(row interface{ Scan(...any) error }) (Digest, error) {
	var d Digest
	var ids string
	if err := row.Scan(&d.ID, &d.Kind, &d.PeriodStart, &d.PeriodEnd, &d.BodyMD, &ids, &d.Synthesis,
		&d.Corrected, &d.DeliveredAt, &d.Created); err != nil {
		return Digest{}, err
	}
	if err := json.Unmarshal([]byte(ids), &d.EntryIDs); err != nil {
		return Digest{}, fmt.Errorf("digest %d entry_ids: %w", d.ID, err)
	}
	if d.EntryIDs == nil {
		d.EntryIDs = []int64{}
	}
	return d, nil
}

// DigestByEnd returns the digest of kind whose period ends at end, or
// ErrNotFound.
func (s *Store) DigestByEnd(ctx context.Context, kind string, end time.Time) (Digest, error) {
	d, err := scanDigest(s.DB.QueryRowContext(ctx, `SELECT `+digestCols+` FROM digests WHERE kind = ? AND period_end = ?`,
		kind, fmtTime(end)))
	if errors.Is(err, sql.ErrNoRows) {
		return Digest{}, ErrNotFound
	}
	if err != nil {
		return Digest{}, fmt.Errorf("store: digest %s %s: %w", kind, fmtTime(end), err)
	}
	return d, nil
}

// CreateDigest returns the digest of nd.Kind ending at nd.End, creating it
// first if there is none (created reports which). A new digest's period
// starts where the previous digest of its kind ended, delivered or not, or
// nd.FirstPeriod before nd.End if it is the first. It lists the entries
// whose shared_at is in [start, end): an entry shared exactly at a period's
// end belongs to the next period, so it is in exactly one digest.
//
// Only shared entries are listed, so drafts and withdrawn entries never are.
// An entry must have shared_at set when it becomes shared; one without it is
// in no digest.
//
// If a later digest of the kind exists, nothing is created and
// ErrDigestCovered is returned: that digest's period already took these
// entries. Reading the period, rendering and inserting share one write
// transaction (_txlock=immediate), so two runs cannot build overlapping
// periods. A new digest is audited as digest.create.
func (s *Store) CreateDigest(ctx context.Context, nd NewDigest) (d Digest, created bool, err error) {
	if nd.Render == nil || nd.FirstPeriod <= 0 {
		return Digest{}, false, fmt.Errorf("store: create digest: Render and FirstPeriod are required")
	}
	end := fmtTime(nd.End)
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		d, err = scanDigest(tx.QueryRowContext(ctx, `SELECT `+digestCols+` FROM digests WHERE kind = ? AND period_end = ?`,
			nd.Kind, end))
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var later int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM digests WHERE kind = ? AND period_end > ?`,
			nd.Kind, end).Scan(&later); err != nil {
			return err
		}
		if later > 0 {
			return ErrDigestCovered
		}

		in, err := digestInput(ctx, tx, nd)
		if err != nil {
			return err
		}
		body, err := nd.Render(in)
		if err != nil {
			return fmt.Errorf("render: %w", err)
		}

		ids := make([]int64, 0, len(in.Entries))
		for _, e := range in.Entries {
			ids = append(ids, e.ID)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		idsJSON, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		now := s.Now()
		d = Digest{Kind: nd.Kind, PeriodStart: fmtTime(in.Start), PeriodEnd: end, BodyMD: body, EntryIDs: ids,
			Synthesis: nd.Synthesis, Created: now}
		res, err := tx.ExecContext(ctx, `INSERT INTO digests (kind, period_start, period_end, body_md, entry_ids, synthesis, created)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, d.Kind, d.PeriodStart, d.PeriodEnd, d.BodyMD, string(idsJSON), d.Synthesis, now)
		if err != nil {
			return err
		}
		if d.ID, err = res.LastInsertId(); err != nil {
			return err
		}
		created = true
		return audit(ctx, tx, now, nil, "job", "digest.create",
			fmt.Sprintf("digest %d %s %s: %d entries", d.ID, d.Kind, d.PeriodEnd, len(ids)))
	})
	if errors.Is(err, ErrDigestCovered) {
		return Digest{}, false, fmt.Errorf("store: create %s digest %s: %w", nd.Kind, end, ErrDigestCovered)
	}
	if err != nil {
		return Digest{}, false, fmt.Errorf("store: create %s digest %s: %w", nd.Kind, end, err)
	}
	return d, created, nil
}

// queryer is what the digest reads need: a *sql.Tx inside CreateDigest, the
// *sql.DB in PeekDigest.
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// digestInput reads what the digest of nd.Kind ending at nd.End covers: its
// period, which starts at the previous digest's end (or nd.FirstPeriod
// before nd.End for the first), its entries and the capture status.
func digestInput(ctx context.Context, q queryer, nd NewDigest) (DigestInput, error) {
	in := DigestInput{Kind: nd.Kind, End: nd.End.UTC(), Start: nd.End.Add(-nd.FirstPeriod).UTC()}
	var prev sql.NullString
	if err := q.QueryRowContext(ctx, `SELECT MAX(period_end) FROM digests WHERE kind = ? AND period_end < ?`,
		nd.Kind, fmtTime(nd.End)).Scan(&prev); err != nil {
		return DigestInput{}, err
	}
	var err error
	if prev.Valid {
		if in.Start, err = time.Parse(TimeLayout, prev.String); err != nil {
			return DigestInput{}, fmt.Errorf("previous period_end: %w", err)
		}
	}
	if in.Entries, err = digestEntries(ctx, q, in.Start, in.End); err != nil {
		return DigestInput{}, err
	}
	if in.Captures, err = captureStatus(ctx, q, in.End); err != nil {
		return DigestInput{}, err
	}
	return in, nil
}

// PeekDigest reads, and writes nothing, the input a new digest of nd.Kind
// ending at nd.End would be rendered from. The LLM digest (PR 21) is written
// from it outside CreateDigest's write transaction, because a model call
// takes minutes and records its own llm_usage row, which would wait on that
// transaction's lock. CreateDigest reads the input again inside its
// transaction; a Render that finds it changed returns an error, and the
// caller falls back to the template.
//
// It returns ErrDigestCovered if a later digest of the kind exists. It does
// not look for a digest ending at nd.End: check DigestByEnd first.
func (s *Store) PeekDigest(ctx context.Context, nd NewDigest) (DigestInput, error) {
	if nd.FirstPeriod <= 0 {
		return DigestInput{}, fmt.Errorf("store: peek digest: FirstPeriod is required")
	}
	end := fmtTime(nd.End)
	var later int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM digests WHERE kind = ? AND period_end > ?`,
		nd.Kind, end).Scan(&later); err != nil {
		return DigestInput{}, fmt.Errorf("store: peek %s digest %s: %w", nd.Kind, end, err)
	}
	if later > 0 {
		return DigestInput{}, fmt.Errorf("store: peek %s digest %s: %w", nd.Kind, end, ErrDigestCovered)
	}
	in, err := digestInput(ctx, s.DB, nd)
	if err != nil {
		return DigestInput{}, fmt.Errorf("store: peek %s digest %s: %w", nd.Kind, end, err)
	}
	return in, nil
}

func digestEntries(ctx context.Context, tx queryer, start, end time.Time) ([]DigestEntry, error) {
	rows, err := tx.QueryContext(ctx, `SELECT e.id, p.name, e.kind, e.evidence, e.title, e.body,
			e.confirmed_by IS NOT NULL, e.resolved, e.shared_at
		FROM entries e JOIN people p ON p.id = e.author_id
		WHERE e.status = 'shared' AND e.shared_at >= ? AND e.shared_at < ?
		ORDER BY p.name, e.shared_at, e.id`, fmtTime(start), fmtTime(end))
	if err != nil {
		return nil, fmt.Errorf("digest entries: %w", err)
	}
	defer rows.Close()
	var out []DigestEntry
	for rows.Next() {
		var e DigestEntry
		if err := rows.Scan(&e.ID, &e.Author, &e.Kind, &e.Evidence, &e.Title, &e.Body, &e.Confirmed, &e.Resolved,
			&e.SharedAt); err != nil {
			return nil, fmt.Errorf("digest entries: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("digest entries: %w", err)
	}
	return out, nil
}

// captureStatus reads each enabled person's last capture per source before
// end. It reads only the source and the time: never source_ref or raw_text.
// Captures with consent 'none' (things an assistant saved unasked, which
// become drafts) are not counted: the digest goes to everyone, and their
// time would tell the team a draft exists (PRD 10.1).
func captureStatus(ctx context.Context, tx queryer, end time.Time) ([]CaptureStatus, error) {
	rows, err := tx.QueryContext(ctx, `SELECT p.name, c.source, MAX(c.created)
		FROM people p LEFT JOIN captures c ON c.person_id = p.id AND c.created < ? AND c.consent != 'none'
		WHERE p.disabled = 0
		GROUP BY p.id, c.source
		ORDER BY p.name, c.source`, fmtTime(end))
	if err != nil {
		return nil, fmt.Errorf("capture status: %w", err)
	}
	defer rows.Close()
	var out []CaptureStatus
	for rows.Next() {
		var name string
		var source, last sql.NullString
		if err := rows.Scan(&name, &source, &last); err != nil {
			return nil, fmt.Errorf("capture status: %w", err)
		}
		if len(out) == 0 || out[len(out)-1].Person != name {
			out = append(out, CaptureStatus{Person: name})
		}
		if source.Valid && last.Valid {
			cs := &out[len(out)-1]
			cs.Sources = append(cs.Sources, SourceCapture{Source: source.String, Last: last.String})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("capture status: %w", err)
	}
	return out, nil
}

// MarkDigestDelivered sets delivered_at once the digest went to every
// recipient, and audits it as digest.deliver. It reports false, and changes
// nothing, if the digest was already marked.
func (s *Store) MarkDigestDelivered(ctx context.Context, id int64, at time.Time, recipients int) (bool, error) {
	var marked bool
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE digests SET delivered_at = ? WHERE id = ? AND delivered_at IS NULL`,
			fmtTime(at), id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		marked = true
		return audit(ctx, tx, s.Now(), nil, "job", "digest.deliver", fmt.Sprintf("digest %d: %d recipients", id, recipients))
	})
	if err != nil {
		return false, fmt.Errorf("store: mark digest %d delivered: %w", id, err)
	}
	return marked, nil
}
