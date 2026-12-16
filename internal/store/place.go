package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// What job place (PRD 7.2) reads and writes. Everything here reads shared
// entries only, never through visibleTo: a draft is visible to its author,
// and job place must never send one to a model, as the entry to place or as
// a candidate for another (PRD 7.1, 10.4).

// PlaceJobKind is job place's kind in the jobs table (jobs.KindPlace).
const PlaceJobKind = "place"

// PlaceHintRunes caps a thread hint, like a thread title.
const PlaceHintRunes = 140

// placePayload is a place job's payload as the store queues it; jobs.
// PlacePayload reads it.
type placePayload struct {
	EntryID    int64  `json:"entry_id"`
	ThreadHint string `json:"thread_hint,omitempty"`
}

// entryShared is the one hook for an entry that has just become shared, in
// the transaction that shared it, whichever way: SaveCapture (a new shared
// entry, or the person's own draft that "nomiso sync" shares), SharePaste,
// ShareDraft and ShareAllDrafts. An entry already in a thread (a draft a
// person put there) marks that thread stale and moves its last_activity, as
// joining it shared would have (SetEntryThread). Any other entry gets its
// job place, due at once, with the hint folded to one line and cut to
// PlaceHintRunes. Queuing in the same transaction means no way of sharing
// can forget it and no stop can lose it.
func entryShared(ctx context.Context, tx *sql.Tx, now string, entryID int64, hint string) error {
	var thread sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT thread_id FROM entries WHERE id = ?`, entryID).Scan(&thread); err != nil {
		return fmt.Errorf("entry %d shared: %w", entryID, err)
	}
	if thread.Valid {
		if _, err := tx.ExecContext(ctx, `UPDATE threads SET stale = 1, last_activity = MAX(last_activity, ?) WHERE id = ?`,
			now, thread.Int64); err != nil {
			return fmt.Errorf("entry %d shared: %w", entryID, err)
		}
		return nil
	}
	hint = threadTitle(hint)
	if utf8.RuneCountInString(hint) > PlaceHintRunes {
		hint = strings.TrimSpace(string([]rune(hint)[:PlaceHintRunes]))
	}
	b, err := json.Marshal(placePayload{EntryID: entryID, ThreadHint: hint})
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO jobs (kind, payload, run_after, created) VALUES (?, ?, ?, ?)`,
		PlaceJobKind, string(b), now, now); err != nil {
		return fmt.Errorf("entry %d shared: queue job place: %w", entryID, err)
	}
	return nil
}

// PlaceSubject is an entry as job place sees it before deciding: what it
// says, and whether it is still waiting to be placed.
type PlaceSubject struct {
	ID       int64
	AuthorID int64
	Author   string
	Kind     string
	Evidence string
	Status   string
	Title    string
	Body     string
	Detail   string
	ThreadID int64  // 0: in no thread
	PlacedAt string // "": job place has not decided yet
}

// Waiting reports whether job place should place the entry: it is shared,
// in no thread and not yet decided. A draft or withdrawn entry never is; an
// entry a person or the seeder put in a thread is left alone.
func (e PlaceSubject) Waiting() bool {
	return e.Status == StatusShared && e.ThreadID == 0 && e.PlacedAt == ""
}

// PlaceSubject returns one entry for job place, whatever its status, or
// ErrNotFound. It is a server read: callers must check Waiting before any of
// its text goes anywhere.
func (s *Store) PlaceSubject(ctx context.Context, entryID int64) (PlaceSubject, error) {
	var e PlaceSubject
	err := s.DB.QueryRowContext(ctx, `SELECT e.id, e.author_id, p.name, e.kind, e.evidence, e.status, e.title, e.body,
			COALESCE(e.detail, ''), COALESCE(e.thread_id, 0), COALESCE(e.placed_at, '')
		FROM entries e JOIN people p ON p.id = e.author_id WHERE e.id = ?`, entryID).
		Scan(&e.ID, &e.AuthorID, &e.Author, &e.Kind, &e.Evidence, &e.Status, &e.Title, &e.Body, &e.Detail, &e.ThreadID, &e.PlacedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return PlaceSubject{}, ErrNotFound
	}
	if err != nil {
		return PlaceSubject{}, fmt.Errorf("store: place subject %d: %w", entryID, err)
	}
	return e, nil
}

// PlaceThread is a thread offered to job place: its id, title, objective and
// the start of its understanding (PRD 7.2).
type PlaceThread struct {
	ID            int64
	Title         string
	Objective     string
	State         string
	Understanding string // at most PlaceUnderstandingRunes characters
}

// PlaceUnderstandingRunes is how much of a thread's understanding job place
// sees (PRD 7.2: "first 300 characters of understanding").
const PlaceUnderstandingRunes = 300

// PlaceThreads returns the threads job place offers the model, in id order
// so the list reads the same from one call to the next: the limit most
// recently active open threads (active or blocked; PRD 7.2 says "active
// threads", and a blocked thread still takes new entries), plus the threads
// named in include whatever their state (the thread a hint names, the
// threads of the candidate entries). Unknown ids in include are ignored.
func (s *Store) PlaceThreads(ctx context.Context, limit int, include ...int64) ([]PlaceThread, error) {
	if limit <= 0 {
		return nil, errors.New("store: place threads: limit must be positive")
	}
	ids := map[int64]bool{}
	rows, err := s.DB.QueryContext(ctx, `SELECT id FROM threads WHERE state IN ('active', 'blocked')
		ORDER BY last_activity DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("store: place threads: %w", err)
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("store: place threads: %w", err)
		}
		ids[id] = true
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("store: place threads: %w", err)
	}
	for _, id := range include {
		if id > 0 {
			ids[id] = true
		}
	}
	out := []PlaceThread{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(ids))
	marks := make([]string, 0, len(ids))
	for id := range ids {
		args, marks = append(args, id), append(marks, "?")
	}
	rows, err = s.DB.QueryContext(ctx, `SELECT id, title, objective, state, substr(understanding_md, 1, ?)
		FROM threads WHERE id IN (`+strings.Join(marks, ",")+`) ORDER BY id`, append([]any{PlaceUnderstandingRunes}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("store: place threads: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var t PlaceThread
		if err := rows.Scan(&t.ID, &t.Title, &t.Objective, &t.State, &t.Understanding); err != nil {
			return nil, fmt.Errorf("store: place threads: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: place threads: %w", err)
	}
	return out, nil
}

// Match is another shared entry whose words match an entry's: a candidate
// for job place's links and a clue to the thread it belongs in, and a
// related entry in sync_research's answer.
type Match struct {
	ID       int64
	AuthorID int64
	Author   string
	Kind     string
	Evidence string
	Title    string
	Body     string // at most MatchBodyRunes characters
	ThreadID int64  // 0: in no thread
}

// MatchBodyRunes is how much of a match's body is returned.
const MatchBodyRunes = 300

// EntryMatches returns up to limit other shared entries that match entry
// entryID's title and body, best first (PRD 7.2: "the top 8 FTS matches from
// other entries"). Ranking is FTS5 bm25 as in Search (title 4, body 1,
// detail 0.5), over the entry's own words with common English words left
// out (MatchQuery), ties broken by id. Drafts and withdrawn entries are never
// returned, whoever wrote them. An unknown entry is ErrNotFound; an entry
// with no usable words has no matches.
func (s *Store) EntryMatches(ctx context.Context, entryID int64, limit int) ([]Match, error) {
	if limit <= 0 {
		return nil, errors.New("store: entry matches: limit must be positive")
	}
	var title, body string
	err := s.DB.QueryRowContext(ctx, `SELECT title, body FROM entries WHERE id = ?`, entryID).Scan(&title, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: entry matches: %w", err)
	}
	out := []Match{}
	q := MatchQuery(title + "\n" + body)
	if q == "" {
		return out, nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT e.id, e.author_id, p.name, e.kind, e.evidence, e.title,
			substr(e.body, 1, ?), COALESCE(e.thread_id, 0)
		FROM entries_fts JOIN entries e ON e.id = entries_fts.rowid JOIN people p ON p.id = e.author_id
		WHERE entries_fts MATCH ? AND e.status = 'shared' AND e.id != ?
		ORDER BY bm25(entries_fts, 4.0, 1.0, 0.5), e.id
		LIMIT ?`, MatchBodyRunes, q, entryID, limit)
	if err != nil {
		return nil, fmt.Errorf("store: entry matches: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var m Match
		if err := rows.Scan(&m.ID, &m.AuthorID, &m.Author, &m.Kind, &m.Evidence, &m.Title, &m.Body, &m.ThreadID); err != nil {
			return nil, fmt.Errorf("store: entry matches: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: entry matches: %w", err)
	}
	return out, nil
}

// stopWords are common English words left out of MatchQuery: they match
// nearly every entry, and FTSQuery keeps only 16 words.
var stopWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`about after all also an and any are as at be been before but by can could
		did do does each for from had has have he her his how if in into is it its just may might more most
		my no not of on one only or our out over per she should so some than that the their them then there
		these they this those to two under up us was we were what when which who why will with would you your`) {
		stopWords[w] = true
	}
}

// MatchQuery turns an entry's text into an FTS5 query for EntryMatches:
// FTSQuery's form (quoted prefix terms, ORed), over the text's words in
// order, each once, without stopWords, at most 16.
func MatchQuery(text string) string {
	return FTSQuery(strings.Join(ContentWords(text, 16), " "))
}

// ContentWords returns text's words in order, in lower case, each once,
// without stopWords and words of fewer than two letters or digits: the
// words MatchQuery searches for. max > 0 keeps at most max of them.
func ContentWords(text string, max int) []string {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	seen := map[string]bool{}
	var keep []string
	for _, w := range words {
		if utf8.RuneCountInString(w) < 2 || stopWords[w] || seen[w] {
			continue
		}
		seen[w] = true
		keep = append(keep, w)
		if len(keep) == max {
			break
		}
	}
	return keep
}

// ThreadByHint finds the thread a hint names (sync_research's thread_hint):
// an id, with or without a leading #, or a title in any case with runs of
// space ignored. No such thread is ErrNotFound.
func (s *Store) ThreadByHint(ctx context.Context, hint string) (Thread, error) {
	hint = threadTitle(hint)
	if hint == "" {
		return Thread{}, ErrNotFound
	}
	if id, err := strconv.ParseInt(strings.TrimPrefix(hint, "#"), 10, 64); err == nil && id > 0 {
		t, err := s.Thread(ctx, id)
		if err == nil || !errors.Is(err, ErrNotFound) {
			return t, err
		}
	}
	return s.ThreadByTitle(ctx, hint)
}

// Suggestion is what sync_research reports about an entry it saved (PRD 8:
// "the thread each entry was provisionally matched to, and up to 3 related
// entries from other people").
type Suggestion struct {
	// Thread is the entry's thread or, before job place has run, the one
	// it probably belongs in; nil for none.
	Thread *Thread
	// Provisional: Thread is a guess, not yet the entry's thread.
	Provisional bool
	// Related are shared entries by other people that match the entry.
	Related []Match
}

// Suggest answers for a shared entry, without a model and at once, since job
// place runs a moment later: the entry's thread if it has one; otherwise the
// thread a hint names, or else the thread of its best match that is in one,
// marked provisional. Related are its best matches by people other than its
// author, at most n. A draft or withdrawn entry gets an empty Suggestion,
// since job place never places it. An unknown entry is ErrNotFound.
func (s *Store) Suggest(ctx context.Context, entryID int64, hint string, n int) (Suggestion, error) {
	var sg Suggestion
	e, err := s.PlaceSubject(ctx, entryID)
	if err != nil {
		return sg, err
	}
	if e.Status != StatusShared {
		return sg, nil
	}
	matches, err := s.EntryMatches(ctx, entryID, PlaceMatchLimit)
	if err != nil {
		return sg, err
	}
	var threadID int64
	switch {
	case e.ThreadID != 0:
		threadID = e.ThreadID
	case e.PlacedAt != "":
		// Decided: in no thread.
	default:
		if t, err := s.ThreadByHint(ctx, hint); err == nil {
			threadID = t.ID
		} else if !errors.Is(err, ErrNotFound) {
			return sg, err
		}
		for _, m := range matches {
			if threadID == 0 && m.ThreadID != 0 {
				threadID = m.ThreadID
			}
		}
		sg.Provisional = threadID != 0
	}
	if threadID != 0 {
		t, err := s.Thread(ctx, threadID)
		if err != nil {
			return Suggestion{}, err
		}
		sg.Thread = &t
	}
	for _, m := range matches {
		if m.AuthorID != e.AuthorID && len(sg.Related) < n {
			sg.Related = append(sg.Related, m)
		}
	}
	return sg, nil
}

// PlaceMatchLimit is how many matches job place offers (PRD 7.2: "the top 8
// FTS matches from other entries"); Suggest picks related entries from as
// many.
const PlaceMatchLimit = 8

// Placement is job place's decision for one entry, already checked against
// what the job offered the model.
type Placement struct {
	EntryID int64
	// ThreadID is an existing thread to put the entry in. With NewThread
	// set, or for no thread, it is 0.
	ThreadID int64
	// NewThread is a thread to create for the entry. If a thread with that
	// title exists, in any case, the entry joins it instead: titles are
	// unique (get_thread finds a thread by title).
	NewThread *NewThread
	// Links are proposed from the entry to other entries. Each is stored
	// as origin ai, state proposed (PRD 7.2), with Note on one line.
	Links []NewLink
}

// PlaceResult is what ApplyPlacement did.
type PlaceResult struct {
	// Applied is false when the entry was no longer waiting (Waiting): it
	// was withdrawn, or placed by a person or another run, while the model
	// worked. Nothing was written then.
	Applied  bool
	ThreadID int64 // 0: the entry is in no thread
	Created  bool  // NewThread was created
	Reused   bool  // NewThread's title was taken, and that thread was used
	Links    []Link
	// Skipped counts links not stored: the other entry was withdrawn or is
	// not shared, or the same link exists already, in any state (a
	// dismissed proposal is never proposed again).
	Skipped int
}

// ApplyPlacement writes job place's decision in one transaction (PRD 7.2,
// "Effect"): the new thread if any, the entry's thread_id (which marks the
// thread stale and moves its last_activity, as SetEntryThread does), the
// proposed links, and placed_at, which is also set when the entry belongs in
// no thread, so it is not sent to the model again. An entry that is not
// waiting any more changes nothing (Applied false). An unknown entry or
// thread is ErrNotFound.
func (s *Store) ApplyPlacement(ctx context.Context, by Actor, p Placement) (PlaceResult, error) {
	now := s.Now()
	var res PlaceResult
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		res = PlaceResult{}
		var e PlaceSubject
		err := tx.QueryRowContext(ctx, `SELECT status, COALESCE(thread_id, 0), COALESCE(placed_at, '') FROM entries WHERE id = ?`,
			p.EntryID).Scan(&e.Status, &e.ThreadID, &e.PlacedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("entry %d: %w", p.EntryID, ErrNotFound)
		}
		if err != nil {
			return err
		}
		if !e.Waiting() {
			return nil
		}
		res.Applied = true
		res.ThreadID = p.ThreadID
		if p.NewThread != nil {
			var id int64
			err := tx.QueryRowContext(ctx, `SELECT id FROM threads WHERE title = ? COLLATE NOCASE`, threadTitle(p.NewThread.Title)).Scan(&id)
			switch {
			case err == nil:
				res.ThreadID, res.Reused = id, true
			case errors.Is(err, sql.ErrNoRows):
				t, err := createThread(ctx, tx, now, by, *p.NewThread)
				if err != nil {
					return fmt.Errorf("new thread: %w", err)
				}
				res.ThreadID, res.Created = t.ID, true
			default:
				return err
			}
		}
		if res.ThreadID != 0 {
			if err := setEntryThread(ctx, tx, now, by, p.EntryID, res.ThreadID); err != nil {
				return err
			}
		} else if err := audit(ctx, tx, now, by.person(), by.Via, "entry.place", fmt.Sprintf("entry %d: no thread", p.EntryID)); err != nil {
			return err
		}
		for _, nl := range p.Links {
			nl.From, nl.Origin, nl.State = p.EntryID, OriginAI, LinkProposed
			l, err := newLink(nl, now)
			if err != nil {
				return fmt.Errorf("link to entry %d: %w", nl.To, err)
			}
			err = createLink(ctx, tx, by, &l)
			switch {
			case err == nil:
				res.Links = append(res.Links, l)
			case errors.Is(err, ErrNotFound), errors.Is(err, ErrWithdrawn), errors.Is(err, ErrNotShared), errors.Is(err, ErrExists):
				res.Skipped++
			default:
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE entries SET placed_at = ? WHERE id = ?`, now, p.EntryID)
		return err
	})
	if errors.Is(err, ErrNotFound) {
		return PlaceResult{}, err
	}
	if err != nil {
		return PlaceResult{}, fmt.Errorf("store: apply placement of entry %d: %w", p.EntryID, err)
	}
	return res, nil
}

// UnplacedEntries lists the shared entries still waiting for job place (in
// no thread, not decided) that no job of kind jobKind is queued or running
// for, oldest first. A done or failed job does not count: an entry whose job
// failed, say because no model was configured then, is listed again.
func (s *Store) UnplacedEntries(ctx context.Context, jobKind, skipFailedWith string) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT e.id FROM entries e
		WHERE e.status = 'shared' AND e.thread_id IS NULL AND e.placed_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.kind = ?1 AND (j.state IN ('queued', 'running')
				OR (?2 <> '' AND j.state = 'failed' AND instr(j.last_error, ?2) > 0))
			AND CASE WHEN json_valid(j.payload) THEN json_extract(j.payload, '$.entry_id') END = e.id)
		ORDER BY e.id`, jobKind, skipFailedWith)
	if err != nil {
		return nil, fmt.Errorf("store: unplaced entries: %w", err)
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: unplaced entries: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: unplaced entries: %w", err)
	}
	return out, nil
}
