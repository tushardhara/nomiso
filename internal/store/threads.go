package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Thread states (PRD section 6).
const (
	ThreadActive   = "active"
	ThreadBlocked  = "blocked"
	ThreadResolved = "resolved"
	ThreadDormant  = "dormant"
)

// ErrWithdrawn means the entry was withdrawn (PRD 10.5), so it cannot be
// placed in a thread or linked.
var ErrWithdrawn = errors.New("entry withdrawn")

// ErrNotShared means an entry is a draft where only shared entries are
// allowed: anything an LLM job writes cites shared entries only (PRD 7.1,
// 7.2).
var ErrNotShared = errors.New("entry not shared")

// Actor is who makes a change, for the audit log: a person, or the server
// itself (PersonID 0) for jobs and the admin command.
type Actor struct {
	PersonID int64
	Via      string // mcp, cli, web, job or admin
}

func (a Actor) person() *int64 {
	if a.PersonID == 0 {
		return nil
	}
	return &a.PersonID
}

// Thread is one research thread (PRD section 7).
type Thread struct {
	ID            int64
	Title         string
	Objective     string
	State         string
	Understanding string // understanding_md; "" until the first refresh
	Stale         bool
	LastActivity  string // when a shared entry last joined it
	Created       string
}

// NewThread is a thread about to be created, by job place or the seeder.
type NewThread struct {
	Title, Objective string
}

const threadCols = `t.id, t.title, t.objective, t.state, t.understanding_md, t.stale, t.last_activity, t.created`

func scanThread(sc interface{ Scan(...any) error }, t *Thread, extra ...any) error {
	return sc.Scan(append([]any{&t.ID, &t.Title, &t.Objective, &t.State, &t.Understanding, &t.Stale,
		&t.LastActivity, &t.Created}, extra...)...)
}

// CreateThread creates an active thread with no understanding. A title
// already in use, in any case, is ErrExists: get_thread finds a thread by its
// title (PRD section 8).
func (s *Store) CreateThread(ctx context.Context, by Actor, nt NewThread) (Thread, error) {
	var t Thread
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		t, err = createThread(ctx, tx, s.Now(), by, nt)
		return err
	})
	if err != nil {
		return Thread{}, fmt.Errorf("store: create thread: %w", err)
	}
	return t, nil
}

// threadTitle is how a title is stored: one line, runs of space folded.
func threadTitle(s string) string { return strings.Join(strings.Fields(s), " ") }

// createThread is CreateThread inside a transaction.
func createThread(ctx context.Context, tx *sql.Tx, now string, by Actor, nt NewThread) (Thread, error) {
	t := Thread{Title: threadTitle(nt.Title), Objective: strings.TrimSpace(nt.Objective),
		State: ThreadActive, Created: now, LastActivity: now}
	if t.Title == "" || t.Objective == "" {
		return Thread{}, errors.New("title and objective are required")
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM threads WHERE title = ? COLLATE NOCASE`, t.Title).Scan(&n); err != nil {
		return Thread{}, err
	}
	if n > 0 {
		return Thread{}, fmt.Errorf("thread %q: %w", t.Title, ErrExists)
	}
	r, err := tx.ExecContext(ctx, `INSERT INTO threads (title, objective, last_activity, created) VALUES (?, ?, ?, ?)`,
		t.Title, t.Objective, t.LastActivity, t.Created)
	if err != nil {
		return Thread{}, err
	}
	if t.ID, err = r.LastInsertId(); err != nil {
		return Thread{}, err
	}
	return t, audit(ctx, tx, t.Created, by.person(), by.Via, "thread.create", fmt.Sprintf("thread %d", t.ID))
}

// Thread returns one thread, or ErrNotFound.
func (s *Store) Thread(ctx context.Context, id int64) (Thread, error) {
	var t Thread
	err := scanThread(s.DB.QueryRowContext(ctx, `SELECT `+threadCols+` FROM threads t WHERE t.id = ?`, id), &t)
	if errors.Is(err, sql.ErrNoRows) {
		return Thread{}, ErrNotFound
	}
	if err != nil {
		return Thread{}, fmt.Errorf("store: thread %d: %w", id, err)
	}
	return t, nil
}

// ThreadQuery selects threads for one reader.
type ThreadQuery struct {
	ReaderID  int64  // whose own drafts count towards Entries and Contributors
	State     string // "" for any
	StaleOnly bool
}

// ThreadSummary is a thread with what the reader may see of its entries.
type ThreadSummary struct {
	Thread
	Entries      int      // entries in it the reader may see (visibleTo)
	Contributors []string // their authors' names, sorted
}

// Threads lists threads, most recently active first. Counts and
// contributors follow visibleTo: another person's draft and any withdrawn
// entry are never counted, so neither shows through a listing.
func (s *Store) Threads(ctx context.Context, q ThreadQuery) ([]ThreadSummary, error) {
	where, args := []string{"1"}, []any{q.ReaderID}
	if q.State != "" {
		where, args = append(where, `t.state = ?`), append(args, q.State)
	}
	if q.StaleOnly {
		where = append(where, `t.stale = 1`)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+threadCols+`, COUNT(e.id), COALESCE(GROUP_CONCAT(DISTINCT p.name), '')
		FROM threads t
		LEFT JOIN entries e ON e.thread_id = t.id AND `+visibleTo+`
		LEFT JOIN people p ON p.id = e.author_id
		WHERE `+strings.Join(where, " AND ")+`
		GROUP BY t.id
		ORDER BY t.last_activity DESC, t.id DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: threads: %w", err)
	}
	defer rows.Close()
	out := []ThreadSummary{}
	for rows.Next() {
		var ts ThreadSummary
		var names string
		if err := scanThread(rows, &ts.Thread, &ts.Entries, &names); err != nil {
			return nil, fmt.Errorf("store: threads: %w", err)
		}
		if names != "" {
			ts.Contributors = strings.Split(names, ",")
			sort.Strings(ts.Contributors)
		}
		out = append(out, ts)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: threads: %w", err)
	}
	return out, nil
}

// ThreadEntry is one entry of a thread as a reader sees it.
type ThreadEntry struct {
	ID           int64
	Author       string
	Kind         string
	Evidence     string
	Status       string // shared, or draft for the reader's own drafts
	Title        string
	Body         string
	Detail       string
	Date         string // shared_at, or created for a draft
	Confirmed    bool   // a decision confirmed by a person
	Resolved     bool   // a question marked resolved
	SupersededBy int64  // 0 if not superseded
}

// ThreadEntries lists the entries of a thread the reader may see (visibleTo:
// shared ones and the reader's own drafts, never a withdrawn entry), oldest
// first. An unknown thread is ErrNotFound.
func (s *Store) ThreadEntries(ctx context.Context, readerID, threadID int64) ([]ThreadEntry, error) {
	if _, err := s.Thread(ctx, threadID); err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT e.id, p.name, e.kind, e.evidence, e.status, e.title, e.body,
			COALESCE(e.detail, ''), COALESCE(e.shared_at, e.created), e.confirmed_by IS NOT NULL, e.resolved,
			COALESCE(e.superseded_by, 0)
		FROM entries e JOIN people p ON p.id = e.author_id
		WHERE e.thread_id = ? AND `+visibleTo+`
		ORDER BY COALESCE(e.shared_at, e.created), e.id`, threadID, readerID)
	if err != nil {
		return nil, fmt.Errorf("store: thread entries: %w", err)
	}
	defer rows.Close()
	out := []ThreadEntry{}
	for rows.Next() {
		var e ThreadEntry
		if err := rows.Scan(&e.ID, &e.Author, &e.Kind, &e.Evidence, &e.Status, &e.Title, &e.Body, &e.Detail,
			&e.Date, &e.Confirmed, &e.Resolved, &e.SupersededBy); err != nil {
			return nil, fmt.Errorf("store: thread entries: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: thread entries: %w", err)
	}
	return out, nil
}

// ThreadByTitle returns the thread with this title, in any case and with
// runs of space ignored (titles are unique that way, migration 0007), or
// ErrNotFound.
func (s *Store) ThreadByTitle(ctx context.Context, title string) (Thread, error) {
	title = threadTitle(title)
	if title == "" {
		return Thread{}, ErrNotFound
	}
	var t Thread
	err := scanThread(s.DB.QueryRowContext(ctx, `SELECT `+threadCols+` FROM threads t WHERE t.title = ? COLLATE NOCASE`, title), &t)
	if errors.Is(err, sql.ErrNoRows) {
		return Thread{}, ErrNotFound
	}
	if err != nil {
		return Thread{}, fmt.Errorf("store: thread by title: %w", err)
	}
	return t, nil
}

// ThreadView is one thread as one reader sees it: what get_thread returns
// and the thread page shows (PRD sections 8 and 13), so both follow the same
// visibility rule. Nothing in it comes from another person's draft or from a
// withdrawn entry.
type ThreadView struct {
	Thread
	Entries      []ThreadEntry // visibleTo the reader, oldest first
	Contributors []string      // the authors of Entries, sorted
	// Links are the links with an end in this thread whose two ends the
	// reader may both see, proposed or confirmed (a dismissed link is not
	// shown), oldest first.
	Links []ThreadLink
	// Revisions are when the last RevisionsShown understandings were
	// replaced, newest first (PRD 8: "the last 3 revisions' dates"). Their
	// texts are not part of the view.
	Revisions []string
}

// RevisionsShown is how many revision dates a ThreadView carries.
const RevisionsShown = 3

// ThreadLink is a link with what a reader needs to read it without another
// lookup: each end's title and thread (0: in no thread).
type ThreadLink struct {
	Link
	FromTitle, ToTitle   string
	FromThread, ToThread int64
}

// OpenQuestions returns the ids of the view's questions not marked resolved,
// oldest first.
func (v ThreadView) OpenQuestions() []int64 {
	var out []int64
	for _, e := range v.Entries {
		if e.Kind == "question" && !e.Resolved {
			out = append(out, e.ID)
		}
	}
	return out
}

// ViewThread returns a thread as the reader sees it. An unknown thread is
// ErrNotFound.
func (s *Store) ViewThread(ctx context.Context, readerID, threadID int64) (ThreadView, error) {
	t, err := s.Thread(ctx, threadID)
	if err != nil {
		return ThreadView{}, err
	}
	v := ThreadView{Thread: t, Contributors: []string{}, Revisions: []string{}}
	if v.Entries, err = s.ThreadEntries(ctx, readerID, threadID); err != nil {
		return ThreadView{}, err
	}
	seen := map[string]bool{}
	for _, e := range v.Entries {
		if !seen[e.Author] {
			seen[e.Author] = true
			v.Contributors = append(v.Contributors, e.Author)
		}
	}
	sort.Strings(v.Contributors)
	if v.Links, err = s.threadLinks(ctx, readerID, threadID); err != nil {
		return ThreadView{}, err
	}
	revs, err := s.ThreadRevisions(ctx, threadID, RevisionsShown)
	if err != nil {
		return ThreadView{}, err
	}
	for _, r := range revs {
		v.Revisions = append(v.Revisions, r.Created)
	}
	return v, nil
}

// threadLinks lists the proposed and confirmed links with an end in the
// thread, both ends visibleTo the reader (as Links does), oldest first.
func (s *Store) threadLinks(ctx context.Context, readerID, threadID int64) ([]ThreadLink, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT l.id, l.from_entry, l.to_entry, l.relation, l.origin, l.state,
			COALESCE(l.note, ''), l.created, a.title, b.title, COALESCE(a.thread_id, 0), COALESCE(b.thread_id, 0)
		FROM links l JOIN entries a ON a.id = l.from_entry JOIN entries b ON b.id = l.to_entry
		WHERE `+visibleAs("a")+` AND `+visibleAs("b")+` AND (a.thread_id = ? OR b.thread_id = ?) AND l.state != 'dismissed'
		ORDER BY l.id`, readerID, readerID, threadID, threadID)
	if err != nil {
		return nil, fmt.Errorf("store: thread links: %w", err)
	}
	defer rows.Close()
	out := []ThreadLink{}
	for rows.Next() {
		var l ThreadLink
		if err := rows.Scan(&l.ID, &l.From, &l.To, &l.Relation, &l.Origin, &l.State, &l.Note, &l.Created,
			&l.FromTitle, &l.ToTitle, &l.FromThread, &l.ToThread); err != nil {
			return nil, fmt.Errorf("store: thread links: %w", err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: thread links: %w", err)
	}
	return out, nil
}

// SetEntryThread puts an entry in a thread: job place (PRD 7.2), a person
// moving an entry (PR 16), or the seeder. A withdrawn entry cannot be placed
// (ErrWithdrawn); an unknown entry or thread is ErrNotFound. For a shared
// entry the thread becomes stale and its last_activity moves to now, and the
// thread it left, if any, becomes stale too. A draft changes neither, since
// drafts never reach synthesis and must not show through a thread's
// activity (PRD 7.1). Placing an entry where it already is changes nothing.
func (s *Store) SetEntryThread(ctx context.Context, by Actor, entryID, threadID int64) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		return setEntryThread(ctx, tx, s.Now(), by, entryID, threadID)
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrWithdrawn) {
		return err
	}
	if err != nil {
		return fmt.Errorf("store: set entry thread: %w", err)
	}
	return nil
}

// setEntryThread is SetEntryThread inside a transaction.
func setEntryThread(ctx context.Context, tx *sql.Tx, now string, by Actor, entryID, threadID int64) error {
	var status string
	var old sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT status, thread_id FROM entries WHERE id = ?`, entryID).Scan(&status, &old)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("entry %d: %w", entryID, ErrNotFound)
	case err != nil:
		return err
	case status == StatusWithdrawn:
		return fmt.Errorf("entry %d: %w", entryID, ErrWithdrawn)
	}
	var one int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM threads WHERE id = ?`, threadID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("thread %d: %w", threadID, ErrNotFound)
	}
	if err != nil {
		return err
	}
	if old.Valid && old.Int64 == threadID {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE entries SET thread_id = ? WHERE id = ?`, threadID, entryID); err != nil {
		return err
	}
	if status == StatusShared {
		if _, err := tx.ExecContext(ctx, `UPDATE threads SET stale = 1, last_activity = MAX(last_activity, ?) WHERE id = ?`,
			now, threadID); err != nil {
			return err
		}
		if old.Valid {
			if _, err := tx.ExecContext(ctx, `UPDATE threads SET stale = 1 WHERE id = ?`, old.Int64); err != nil {
				return err
			}
		}
	}
	return audit(ctx, tx, now, by.person(), by.Via, "entry.place", fmt.Sprintf("entry %d: thread %d", entryID, threadID))
}

// MarkThreadStale flags a thread for the next refresh (PRD 7.2): an entry in
// it was corrected, superseded or withdrawn. An unknown thread is
// ErrNotFound.
func (s *Store) MarkThreadStale(ctx context.Context, threadID int64) error {
	r, err := s.DB.ExecContext(ctx, `UPDATE threads SET stale = 1 WHERE id = ?`, threadID)
	if err != nil {
		return fmt.Errorf("store: mark thread %d stale: %w", threadID, err)
	}
	if n, err := r.RowsAffected(); err != nil {
		return fmt.Errorf("store: mark thread %d stale: %w", threadID, err)
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetUnderstanding writes a thread's new understanding (job refresh, PRD
// 7.2). In one transaction it saves the old text to thread_revisions as the
// thread's next rev, writes the new text and clears stale. An empty old text
// (before the first refresh) is not saved, nor is one equal to the new text,
// so every revision is an understanding that was actually replaced. It
// returns the rev saved, or 0 if none was. An unknown thread is ErrNotFound.
func (s *Store) SetUnderstanding(ctx context.Context, by Actor, threadID int64, md string) (int, error) {
	now := s.Now()
	rev := 0
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		if rev, err = setUnderstanding(ctx, tx, now, threadID, md, false); err != nil {
			return err
		}
		return audit(ctx, tx, now, by.person(), by.Via, "thread.understanding", fmt.Sprintf("thread %d: rev %d saved", threadID, rev))
	})
	if errors.Is(err, ErrNotFound) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("store: set understanding of thread %d: %w", threadID, err)
	}
	return rev, nil
}

// setUnderstanding is SetUnderstanding inside a transaction, without the
// audit row: it saves the old text as the next rev unless it is empty or
// equal to md, writes md, and sets stale to keepStale. It returns the rev
// saved, or 0. An unknown thread is ErrNotFound.
func setUnderstanding(ctx context.Context, tx *sql.Tx, now string, threadID int64, md string, keepStale bool) (int, error) {
	var old string
	err := tx.QueryRowContext(ctx, `SELECT understanding_md FROM threads WHERE id = ?`, threadID).Scan(&old)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	rev := 0
	if old != "" && old != md {
		// The write lock is held from BEGIN (_txlock=immediate), so
		// MAX(rev)+1 cannot race another writer; the primary key would
		// refuse a duplicate anyway.
		if err := tx.QueryRowContext(ctx, `INSERT INTO thread_revisions (thread_id, rev, understanding_md, created)
			SELECT ?, COALESCE(MAX(rev), 0) + 1, ?, ? FROM thread_revisions WHERE thread_id = ?
			RETURNING rev`, threadID, old, now, threadID).Scan(&rev); err != nil {
			return 0, fmt.Errorf("save revision: %w", err)
		}
	}
	stale := 0
	if keepStale {
		stale = 1
	}
	if _, err := tx.ExecContext(ctx, `UPDATE threads SET understanding_md = ?, stale = ? WHERE id = ?`,
		md, stale, threadID); err != nil {
		return 0, err
	}
	return rev, nil
}

// Revision is one replaced understanding of a thread.
type Revision struct {
	Rev           int
	Understanding string
	Created       string // when it was replaced
}

// ThreadRevisions returns a thread's saved understandings, newest first, at
// most limit of them (get_thread shows the last 3, PRD section 8).
func (s *Store) ThreadRevisions(ctx context.Context, threadID int64, limit int) ([]Revision, error) {
	if limit <= 0 {
		return nil, errors.New("store: thread revisions: limit must be positive")
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT rev, understanding_md, created FROM thread_revisions
		WHERE thread_id = ? ORDER BY rev DESC LIMIT ?`, threadID, limit)
	if err != nil {
		return nil, fmt.Errorf("store: thread revisions: %w", err)
	}
	defer rows.Close()
	out := []Revision{}
	for rows.Next() {
		var r Revision
		if err := rows.Scan(&r.Rev, &r.Understanding, &r.Created); err != nil {
			return nil, fmt.Errorf("store: thread revisions: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: thread revisions: %w", err)
	}
	return out, nil
}
