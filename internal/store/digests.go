package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Digest kinds (PRD sections 6 and 14): the daily digest and the meeting
// brief.
const (
	DigestDaily   = "daily"
	DigestMeeting = "meeting"
)

// Limits on what a digest's input carries besides the period's entries, so
// one digest call stays small (PRD 7.3: "No job reads the whole database").
const (
	digestMaxThreads  = 20 // the threads with most entries in the period
	digestMaxLinks    = 40 // the oldest first
	digestMaxInsights = 20 // the newest
)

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
	// SupersededBy is the newer entry that replaced this one, 0 if none.
	SupersededBy int64
	// ThreadID is the thread the entry is in, 0 if none.
	ThreadID int64
}

// DigestThread is a thread a digest covers: one with entries shared in the
// period, or, for a meeting brief, one a person marked blocked.
type DigestThread struct {
	ID    int64
	Title string
	State string // active, blocked, resolved, dormant
	// Understanding is understanding_md as stored. It can still cite an
	// entry withdrawn since the thread's last refresh, so a reader drops the
	// sentences that cite an entry in neither Entries nor Context.
	Understanding string
	EntryIDs      []int64 // the period's entries in it, ascending; never nil
}

// DigestLink is a contradiction, duplicate or supersession between two shared
// entries, proposed or confirmed, that touches the period: an end shared in
// it, or the link made in it.
type DigestLink struct {
	From, To int64
	Relation string // contradicts, duplicates, supersedes
	State    string // proposed, confirmed
	Origin   string // human, ai
	Note     string
}

// DigestInsight is an open insight from job review made in the period: not
// dismissed, not marked not useful, and citing shared entries only.
type DigestInsight struct {
	ID        int64
	Kind      string
	Body      string
	EntryIDs  []int64
	ThreadIDs []int64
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
// transaction that stores the digest. Everything in it is shared: never a
// draft, never a withdrawn entry.
type DigestInput struct {
	Kind       string
	Start, End time.Time
	Entries    []DigestEntry   // by author name, then shared_at, then id
	Captures   []CaptureStatus // enabled people, by name
	Threads    []DigestThread  // by id; never nil
	Links      []DigestLink    // by link id; never nil
	Insights   []DigestInsight // by id; never nil
	// Context are the shared entries from before the period that Threads'
	// understandings, Links or Insights cite, by id; never nil. A written
	// digest may cite these and Entries, nothing else.
	Context []DigestEntry
}

// Cites reports whether a digest of this input may cite entry id: it is one
// of Entries or Context.
func (in DigestInput) Cites(id int64) bool {
	has := func(es []DigestEntry) bool {
		return slices.ContainsFunc(es, func(e DigestEntry) bool { return e.ID == id })
	}
	return has(in.Entries) || has(in.Context)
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

// DigestByID returns one stored digest or brief, or ErrNotFound.
func (s *Store) DigestByID(ctx context.Context, id int64) (Digest, error) {
	d, err := scanDigest(s.DB.QueryRowContext(ctx, `SELECT `+digestCols+` FROM digests WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Digest{}, ErrNotFound
	}
	if err != nil {
		return Digest{}, fmt.Errorf("store: digest %d: %w", id, err)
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

		ids := digestEntryIDs(in, body)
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

// digestEntryIDs is what digests.entry_ids records: the period's entries, and
// the entries from before it (Context) that the body cites, so that a
// withdrawal (PRD 10.5 step 4) finds every digest that shows the entry.
func digestEntryIDs(in DigestInput, body string) []int64 {
	ids := make([]int64, 0, len(in.Entries))
	for _, e := range in.Entries {
		ids = append(ids, e.ID)
	}
	for _, id := range CitedIDs(body) {
		if slices.ContainsFunc(in.Context, func(e DigestEntry) bool { return e.ID == id }) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// citeGroup is a citation as digests and understandings write it: [#12] or
// [#12, #40].
var citeGroup = regexp.MustCompile(`\[#\d+(?:, #\d+)*\]`)

// CitedIDs returns the entry ids cited in md as [#12] or [#12, #40], each
// once, ascending.
func CitedIDs(md string) []int64 {
	var ids []int64
	for _, g := range citeGroup.FindAllString(md, -1) {
		for _, part := range strings.Split(strings.Trim(g, "[]"), ", ") {
			if id, err := strconv.ParseInt(strings.TrimPrefix(part, "#"), 10, 64); err == nil {
				ids = append(ids, id)
			}
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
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
	return periodInput(ctx, q, in.Kind, in.Start, in.End)
}

// periodInput reads what a digest of kind for the period [start, end)
// covers, as the database reads now: its shared entries, the capture status
// at its end, and Threads, Links, Insights and Context. A withdrawal renders
// a stored digest again from it (PRD 10.5 step 4).
func periodInput(ctx context.Context, q queryer, kind string, start, end time.Time) (DigestInput, error) {
	in := DigestInput{Kind: kind, Start: start.UTC(), End: end.UTC()}
	var err error
	if in.Entries, err = digestEntries(ctx, q, in.Start, in.End); err != nil {
		return DigestInput{}, err
	}
	if in.Captures, err = captureStatus(ctx, q, in.End); err != nil {
		return DigestInput{}, err
	}
	if err := digestContext(ctx, q, &in); err != nil {
		return DigestInput{}, err
	}
	return in, nil
}

// digestContext reads what a digest covers besides the period's entries:
// Threads, Links and Insights, and the shared entries from before the period
// that they cite (Context).
func digestContext(ctx context.Context, q queryer, in *DigestInput) error {
	start, end := fmtTime(in.Start), fmtTime(in.End)
	period := map[int64]bool{}
	byThread := map[int64][]int64{}
	for _, e := range in.Entries {
		period[e.ID] = true
		if e.ThreadID != 0 {
			byThread[e.ThreadID] = append(byThread[e.ThreadID], e.ID)
		}
	}

	// Threads: those with the period's entries, most entries first, and for
	// a meeting brief every blocked thread (PRD 14, "Blocked threads").
	rows, err := q.QueryContext(ctx, `SELECT id, title, state, understanding_md FROM threads
		WHERE (state = 'blocked' AND ?) OR id IN (SELECT thread_id FROM entries
			WHERE status = 'shared' AND shared_at >= ? AND shared_at < ? AND thread_id IS NOT NULL)`,
		in.Kind == DigestMeeting, start, end)
	if err != nil {
		return fmt.Errorf("digest threads: %w", err)
	}
	var threads []DigestThread
	for rows.Next() {
		var t DigestThread
		if err := rows.Scan(&t.ID, &t.Title, &t.State, &t.Understanding); err != nil {
			rows.Close()
			return fmt.Errorf("digest threads: %w", err)
		}
		t.EntryIDs = slices.Sorted(slices.Values(byThread[t.ID]))
		if t.EntryIDs == nil {
			t.EntryIDs = []int64{}
		}
		threads = append(threads, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("digest threads: %w", err)
	}
	sort.Slice(threads, func(i, j int) bool {
		if a, b := len(threads[i].EntryIDs), len(threads[j].EntryIDs); a != b {
			return a > b
		}
		return threads[i].ID < threads[j].ID
	})
	if len(threads) > digestMaxThreads {
		threads = threads[:digestMaxThreads]
	}
	sort.Slice(threads, func(i, j int) bool { return threads[i].ID < threads[j].ID })
	in.Threads = append([]DigestThread{}, threads...)

	// Contradictions, duplicates and supersessions between shared entries
	// that touch the period.
	rows, err = q.QueryContext(ctx, `SELECT l.from_entry, l.to_entry, l.relation, l.state, l.origin, COALESCE(l.note, '')
		FROM links l JOIN entries a ON a.id = l.from_entry JOIN entries b ON b.id = l.to_entry
		WHERE l.relation IN ('contradicts', 'duplicates', 'supersedes') AND l.state IN ('proposed', 'confirmed')
			AND a.status = 'shared' AND b.status = 'shared'
			AND ((a.shared_at >= ? AND a.shared_at < ?) OR (b.shared_at >= ? AND b.shared_at < ?)
				OR (l.created >= ? AND l.created < ?))
		ORDER BY l.id LIMIT ?`, start, end, start, end, start, end, digestMaxLinks)
	if err != nil {
		return fmt.Errorf("digest links: %w", err)
	}
	in.Links = []DigestLink{}
	for rows.Next() {
		var l DigestLink
		if err := rows.Scan(&l.From, &l.To, &l.Relation, &l.State, &l.Origin, &l.Note); err != nil {
			rows.Close()
			return fmt.Errorf("digest links: %w", err)
		}
		in.Links = append(in.Links, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("digest links: %w", err)
	}

	// Open insights made in the period, the newest digestMaxInsights: not
	// dismissed, not marked not useful, and, as InsightQuery.OnlyShared has
	// it, none citing an entry no longer shared, since its words may come
	// from that entry.
	rows, err = q.QueryContext(ctx, `SELECT i.id, i.kind, i.body, i.entry_ids, i.thread_ids FROM insights i
		WHERE i.dismissed = 0 AND (i.feedback IS NULL OR i.feedback = 'useful') AND i.created >= ? AND i.created < ?
			AND `+insightOnlyShared+`
		ORDER BY i.id DESC LIMIT ?`, start, end, digestMaxInsights)
	if err != nil {
		return fmt.Errorf("digest insights: %w", err)
	}
	in.Insights = []DigestInsight{}
	for rows.Next() {
		var ins DigestInsight
		var eids, tids string
		if err := rows.Scan(&ins.ID, &ins.Kind, &ins.Body, &eids, &tids); err != nil {
			rows.Close()
			return fmt.Errorf("digest insights: %w", err)
		}
		if err := errors.Join(json.Unmarshal([]byte(eids), &ins.EntryIDs), json.Unmarshal([]byte(tids), &ins.ThreadIDs)); err != nil {
			rows.Close()
			return fmt.Errorf("digest insight %d: %w", ins.ID, err)
		}
		if ins.ThreadIDs == nil {
			ins.ThreadIDs = []int64{}
		}
		in.Insights = append(in.Insights, ins)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("digest insights: %w", err)
	}
	slices.Reverse(in.Insights)

	// The entries from before the period these cite, those still shared.
	want := map[int64]bool{}
	for _, t := range in.Threads {
		for _, id := range CitedIDs(t.Understanding) {
			want[id] = true
		}
	}
	for _, l := range in.Links {
		want[l.From], want[l.To] = true, true
	}
	for _, ins := range in.Insights {
		for _, id := range ins.EntryIDs {
			want[id] = true
		}
	}
	for id := range period {
		delete(want, id)
	}
	in.Context, err = sharedEntries(ctx, q, slices.Sorted(maps.Keys(want)))
	if err != nil {
		return err
	}
	if in.Context == nil {
		in.Context = []DigestEntry{}
	}
	return nil
}

// sharedEntries reads the entries among ids that are shared, by id.
func sharedEntries(ctx context.Context, q queryer, ids []int64) ([]DigestEntry, error) {
	var out []DigestEntry
	for chunk := range slices.Chunk(ids, 500) {
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := q.QueryContext(ctx, `SELECT `+digestEntryCols+`
			FROM entries e JOIN people p ON p.id = e.author_id
			WHERE e.status = 'shared' AND e.id IN (?`+strings.Repeat(", ?", len(chunk)-1)+`)
			ORDER BY e.id`, args...)
		if err != nil {
			return nil, fmt.Errorf("digest context entries: %w", err)
		}
		got, err := scanDigestEntries(rows)
		if err != nil {
			return nil, fmt.Errorf("digest context entries: %w", err)
		}
		out = append(out, got...)
	}
	return out, nil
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

const digestEntryCols = `e.id, p.name, e.kind, e.evidence, e.title, e.body, e.confirmed_by IS NOT NULL, e.resolved,
	e.shared_at, COALESCE(e.superseded_by, 0), COALESCE(e.thread_id, 0)`

func digestEntries(ctx context.Context, tx queryer, start, end time.Time) ([]DigestEntry, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+digestEntryCols+`
		FROM entries e JOIN people p ON p.id = e.author_id
		WHERE e.status = 'shared' AND e.shared_at >= ? AND e.shared_at < ?
		ORDER BY p.name, e.shared_at, e.id`, fmtTime(start), fmtTime(end))
	if err != nil {
		return nil, fmt.Errorf("digest entries: %w", err)
	}
	out, err := scanDigestEntries(rows)
	if err != nil {
		return nil, fmt.Errorf("digest entries: %w", err)
	}
	return out, nil
}

func scanDigestEntries(rows *sql.Rows) ([]DigestEntry, error) {
	defer rows.Close()
	var out []DigestEntry
	for rows.Next() {
		var e DigestEntry
		if err := rows.Scan(&e.ID, &e.Author, &e.Kind, &e.Evidence, &e.Title, &e.Body, &e.Confirmed, &e.Resolved,
			&e.SharedAt, &e.SupersededBy, &e.ThreadID); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// captureStatus reads each member's (Person.Member) last capture per source
// before end. It reads only the source and the time: never source_ref or raw_text.
// Captures with consent 'none' (things an assistant saved unasked, which
// become drafts) are not counted: the digest goes to everyone, and their
// time would tell the team a draft exists (PRD 10.1).
func captureStatus(ctx context.Context, tx queryer, end time.Time) ([]CaptureStatus, error) {
	rows, err := tx.QueryContext(ctx, `SELECT p.name, c.source, MAX(c.created)
		FROM people p LEFT JOIN captures c ON c.person_id = p.id AND c.created < ? AND c.consent != 'none'
		WHERE p.disabled = 0 AND p.invite_expires IS NULL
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

// LatestDigest returns the digest of kind with the latest period end, or
// ErrNotFound.
func (s *Store) LatestDigest(ctx context.Context, kind string) (Digest, error) {
	d, err := scanDigest(s.DB.QueryRowContext(ctx, `SELECT `+digestCols+` FROM digests WHERE kind = ?
		ORDER BY period_end DESC LIMIT 1`, kind))
	if errors.Is(err, sql.ErrNoRows) {
		return Digest{}, ErrNotFound
	}
	if err != nil {
		return Digest{}, fmt.Errorf("store: latest %s digest: %w", kind, err)
	}
	return d, nil
}

// AllShared reports whether every entry in ids exists and is shared: false if
// any is a draft, withdrawn or unknown.
func (s *Store) AllShared(ctx context.Context, ids []int64) (bool, error) {
	ids = slices.Compact(slices.Sorted(slices.Values(ids)))
	got, err := sharedEntries(ctx, s.DB, ids)
	if err != nil {
		return false, fmt.Errorf("store: %w", err)
	}
	return len(got) == len(ids), nil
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
