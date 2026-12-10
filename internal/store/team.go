package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// The team context (PRD 8 get_team_context, PRD 13 team page) reads shared
// entries only, whoever asks: never a draft, the reader's own included, and
// never a withdrawn entry. None of these queries takes a reader, so every
// reader gets the same answer. Nothing here reads the audit rows a search
// writes, or people.last_seen, which moves whenever a credential is issued:
// a search, a sign-in or a connector's token refresh is not team activity
// (PRD 10.1).

// TeamFilter narrows the team context to one person's work, to work matching
// a topic, or both. The zero value is the whole team.
type TeamFilter struct {
	AuthorID int64  // 0 for everyone
	Match    string // an FTS5 query from FTSQuery; "" for any
}

// IsZero reports whether the filter narrows nothing.
func (f TeamFilter) IsZero() bool { return f.AuthorID == 0 && f.Match == "" }

// cond is the filter on entries aliased alias, shared ones only, and its
// arguments.
func (f TeamFilter) cond(alias string) (string, []any) {
	parts := []string{alias + `.status = 'shared'`}
	var args []any
	if f.AuthorID != 0 {
		parts, args = append(parts, alias+`.author_id = ?`), append(args, f.AuthorID)
	}
	if f.Match != "" {
		parts = append(parts, alias+`.id IN (SELECT rowid FROM entries_fts WHERE entries_fts MATCH ?)`)
		args = append(args, f.Match)
	}
	return "(" + strings.Join(parts, " AND ") + ")", args
}

// TeamEntry is a shared entry as the team context lists it: no body, no
// detail, nothing from its capture.
type TeamEntry struct {
	ID          int64
	Author      string // people.name
	Kind        string
	Evidence    string
	Title       string
	SharedAt    string
	Confirmed   bool   // a decision a person confirmed
	ConfirmedBy string // who confirmed it, "" if nobody
	Resolved    bool   // a question marked resolved
	// SupersededBy is the newer entry that replaced this one, 0 if none.
	SupersededBy int64
	ThreadID     int64  // 0: in no thread
	ThreadTitle  string // "" in no thread
}

const teamEntryCols = `e.id, p.name, e.kind, e.evidence, e.title, e.shared_at, e.confirmed_by IS NOT NULL,
	COALESCE(c.name, ''), e.resolved, COALESCE(e.superseded_by, 0), COALESCE(e.thread_id, 0), COALESCE(t.title, '')`

// teamCurrent holds for an entry that has not been replaced: no successor,
// or one that is no longer shared (withdrawn since), so the replaced entry
// counts again.
const teamCurrent = `(e.superseded_by IS NULL OR NOT EXISTS (SELECT 1 FROM entries s WHERE s.id = e.superseded_by AND s.status = 'shared'))`

const teamEntryFrom = `entries e JOIN people p ON p.id = e.author_id LEFT JOIN people c ON c.id = e.confirmed_by
	LEFT JOIN threads t ON t.id = e.thread_id`

func scanTeamEntry(sc interface{ Scan(...any) error }, e *TeamEntry, extra ...any) error {
	return sc.Scan(append([]any{&e.ID, &e.Author, &e.Kind, &e.Evidence, &e.Title, &e.SharedAt, &e.Confirmed, &e.ConfirmedBy,
		&e.Resolved, &e.SupersededBy, &e.ThreadID, &e.ThreadTitle}, extra...)...)
}

// ThreadTouch is a thread one person shared entries in during a window.
type ThreadTouch struct {
	ID      int64
	Title   string
	State   string
	Entries int    // the person's shared entries in it in the window
	Last    string // when the latest of them was shared
}

// TeamWork is each person's shared work in a window, by person name.
type TeamWork struct {
	// Entries are the newest shared entries of each person, at most the
	// limit asked for, newest first.
	Entries map[string][]TeamEntry
	// Shared counts each person's shared entries in the window, listed or not.
	Shared map[string]int
	// Threads are the threads each person shared entries in, the most
	// recently touched first.
	Threads map[string][]ThreadTouch
}

// TeamWork reads the entries shared in [since, until) that match f: per
// author the newest perAuthor of them and their number, and the threads they
// are in. A person who shared nothing in the window has no key.
func (s *Store) TeamWork(ctx context.Context, f TeamFilter, since, until time.Time, perAuthor int) (TeamWork, error) {
	if perAuthor <= 0 {
		return TeamWork{}, fmt.Errorf("store: team work: perAuthor must be positive")
	}
	w := TeamWork{Entries: map[string][]TeamEntry{}, Shared: map[string]int{}, Threads: map[string][]ThreadTouch{}}
	cond, args := f.cond("e")
	window := []any{fmtTime(since), fmtTime(until)}
	rows, err := s.DB.QueryContext(ctx, `SELECT * FROM (
			SELECT `+teamEntryCols+`,
				ROW_NUMBER() OVER (PARTITION BY e.author_id ORDER BY e.shared_at DESC, e.id DESC) AS rn,
				COUNT(*) OVER (PARTITION BY e.author_id) AS total
			FROM `+teamEntryFrom+`
			WHERE `+cond+` AND e.shared_at >= ? AND e.shared_at < ?)
		WHERE rn <= ? ORDER BY 2, 6 DESC, 1 DESC`, append(append(args, window...), perAuthor)...)
	if err != nil {
		return TeamWork{}, fmt.Errorf("store: team work: %w", err)
	}
	for rows.Next() {
		var e TeamEntry
		var rn, total int
		if err := scanTeamEntry(rows, &e, &rn, &total); err != nil {
			rows.Close()
			return TeamWork{}, fmt.Errorf("store: team work: %w", err)
		}
		w.Entries[e.Author] = append(w.Entries[e.Author], e)
		w.Shared[e.Author] = total
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return TeamWork{}, fmt.Errorf("store: team work: %w", err)
	}

	rows, err = s.DB.QueryContext(ctx, `SELECT p.name, t.id, t.title, t.state, COUNT(*), MAX(e.shared_at)
		FROM entries e JOIN people p ON p.id = e.author_id JOIN threads t ON t.id = e.thread_id
		WHERE `+cond+` AND e.shared_at >= ? AND e.shared_at < ?
		GROUP BY p.id, t.id
		ORDER BY p.name, MAX(e.shared_at) DESC, t.id DESC`, append(args, window...)...)
	if err != nil {
		return TeamWork{}, fmt.Errorf("store: team threads touched: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var tt ThreadTouch
		if err := rows.Scan(&name, &tt.ID, &tt.Title, &tt.State, &tt.Entries, &tt.Last); err != nil {
			return TeamWork{}, fmt.Errorf("store: team threads touched: %w", err)
		}
		w.Threads[name] = append(w.Threads[name], tt)
	}
	if err := rows.Err(); err != nil {
		return TeamWork{}, fmt.Errorf("store: team threads touched: %w", err)
	}
	return w, nil
}

// TeamThread is an open thread as the team context lists it.
type TeamThread struct {
	Thread
	// NewEntries counts its shared entries matching the filter that were
	// shared in the window.
	NewEntries int
}

// TeamThreads lists the active and blocked threads that hold a shared entry
// matching f shared in [since, until), and every blocked thread that holds a
// shared entry matching f at any time (with no filter, every blocked
// thread): a blocked thread needs attention however quiet it is. Most
// recently active first, at most limit, with the number there are in all.
// Understanding is as stored; a reader removes the sentences that cite an
// entry that is not a shared entry of the thread.
func (s *Store) TeamThreads(ctx context.Context, f TeamFilter, since, until time.Time, limit int) ([]TeamThread, int, error) {
	if limit <= 0 {
		return nil, 0, fmt.Errorf("store: team threads: limit must be positive")
	}
	cond, condArgs := f.cond("e")
	args := append(append([]any{}, condArgs...), fmtTime(since), fmtTime(until))
	blocked := "1"
	if !f.IsZero() {
		blocked = `EXISTS (SELECT 1 FROM entries e WHERE e.thread_id = t.id AND ` + cond + `)`
		args = append(args, condArgs...)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+threadCols+`, t.n, COUNT(*) OVER () FROM (
			SELECT th.*, (SELECT COUNT(*) FROM entries e WHERE e.thread_id = th.id AND `+cond+`
				AND e.shared_at >= ? AND e.shared_at < ?) AS n
			FROM threads th WHERE th.state IN ('active', 'blocked')) t
		WHERE t.n > 0 OR (t.state = 'blocked' AND `+blocked+`)
		ORDER BY t.last_activity DESC, t.id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, 0, fmt.Errorf("store: team threads: %w", err)
	}
	defer rows.Close()
	out := []TeamThread{}
	total := 0
	for rows.Next() {
		var tt TeamThread
		if err := scanThread(rows, &tt.Thread, &tt.NewEntries, &total); err != nil {
			return nil, 0, fmt.Errorf("store: team threads: %w", err)
		}
		out = append(out, tt)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("store: team threads: %w", err)
	}
	return out, total, nil
}

// TeamDecisions lists the shared decisions matching f that are current (not
// superseded by a shared entry: teamCurrent) and either still proposed, however old, or shared or
// confirmed at or after since: proposed ones first, then confirmed, each
// newest first, at most limit, with the number there are in all. When a
// decision was confirmed is its decision.confirm audit row.
func (s *Store) TeamDecisions(ctx context.Context, f TeamFilter, since time.Time, limit int) ([]TeamEntry, int, error) {
	cond, args := f.cond("e")
	from := fmtTime(since)
	return s.teamEntries(ctx, "decisions", `WHERE `+cond+` AND e.kind = 'decision' AND `+teamCurrent+`
			AND (e.confirmed_by IS NULL OR e.shared_at >= ? OR EXISTS (SELECT 1 FROM audit a
				WHERE a.action = 'decision.confirm' AND a.target = 'entry ' || e.id AND a.created >= ?))
		ORDER BY e.confirmed_by IS NOT NULL, e.shared_at DESC, e.id DESC`, limit, append(args, from, from)...)
}

// TeamQuestions lists the shared questions matching f that are open (not
// resolved, not superseded by a shared entry), however old, newest first, at most limit, with
// the number there are in all.
func (s *Store) TeamQuestions(ctx context.Context, f TeamFilter, limit int) ([]TeamEntry, int, error) {
	cond, args := f.cond("e")
	return s.teamEntries(ctx, "questions", `WHERE `+cond+` AND e.kind = 'question' AND e.resolved = 0 AND `+teamCurrent+`
		ORDER BY e.shared_at DESC, e.id DESC`, limit, args...)
}

// teamEntries runs one TeamEntry query: where is its WHERE and ORDER BY
// clauses, args their arguments; the limit goes last.
func (s *Store) teamEntries(ctx context.Context, what, where string, limit int, args ...any) ([]TeamEntry, int, error) {
	if limit <= 0 {
		return nil, 0, fmt.Errorf("store: team %s: limit must be positive", what)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+teamEntryCols+`, COUNT(*) OVER () FROM `+teamEntryFrom+` `+where+` LIMIT ?`,
		append(args, limit)...)
	if err != nil {
		return nil, 0, fmt.Errorf("store: team %s: %w", what, err)
	}
	defer rows.Close()
	out := []TeamEntry{}
	total := 0
	for rows.Next() {
		var e TeamEntry
		if err := scanTeamEntry(rows, &e, &total); err != nil {
			return nil, 0, fmt.Errorf("store: team %s: %w", what, err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("store: team %s: %w", what, err)
	}
	return out, total, nil
}

// TeamLink is a proposed contradiction or duplicate between two shared
// entries, with what a reader needs to show it.
type TeamLink struct {
	Link
	FromTitle, ToTitle   string
	FromAuthor, ToAuthor string
	FromThread, ToThread int64 // 0: in no thread
}

// TeamConflicts lists the proposed contradicts and duplicates links between
// two shared entries, at least one of them matching f, however old: work
// that may disagree or be done twice, which nobody has confirmed or
// dismissed yet. Newest first, at most limit, with the number there are in
// all.
func (s *Store) TeamConflicts(ctx context.Context, f TeamFilter, limit int) ([]TeamLink, int, error) {
	if limit <= 0 {
		return nil, 0, fmt.Errorf("store: team conflicts: limit must be positive")
	}
	ca, aArgs := f.cond("a")
	cb, bArgs := f.cond("b")
	rows, err := s.DB.QueryContext(ctx, `SELECT l.id, l.from_entry, l.to_entry, l.relation, l.origin, l.state,
			COALESCE(l.note, ''), l.created, a.title, b.title, pa.name, pb.name, COALESCE(a.thread_id, 0),
			COALESCE(b.thread_id, 0), COUNT(*) OVER ()
		FROM links l JOIN entries a ON a.id = l.from_entry JOIN entries b ON b.id = l.to_entry
			JOIN people pa ON pa.id = a.author_id JOIN people pb ON pb.id = b.author_id
		WHERE l.state = 'proposed' AND l.relation IN ('contradicts', 'duplicates')
			AND a.status = 'shared' AND b.status = 'shared' AND (`+ca+` OR `+cb+`)
		ORDER BY l.id DESC LIMIT ?`, append(append(aArgs, bArgs...), limit)...)
	if err != nil {
		return nil, 0, fmt.Errorf("store: team conflicts: %w", err)
	}
	defer rows.Close()
	out := []TeamLink{}
	total := 0
	for rows.Next() {
		var l TeamLink
		if err := rows.Scan(&l.ID, &l.From, &l.To, &l.Relation, &l.Origin, &l.State, &l.Note, &l.Created,
			&l.FromTitle, &l.ToTitle, &l.FromAuthor, &l.ToAuthor, &l.FromThread, &l.ToThread, &total); err != nil {
			return nil, 0, fmt.Errorf("store: team conflicts: %w", err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("store: team conflicts: %w", err)
	}
	return out, total, nil
}

// CaptureStatusAt is the digest's capture status (captureStatus) at end:
// each enabled person's last capture per source before end, by name, not
// counting captures with consent 'none', whose time would tell the team a
// draft exists.
func (s *Store) CaptureStatusAt(ctx context.Context, end time.Time) ([]CaptureStatus, error) {
	out, err := captureStatus(ctx, s.DB, end)
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	return out, nil
}

// SharedMatching reports which of ids are shared entries matching the FTS5
// query match (from FTSQuery).
func (s *Store) SharedMatching(ctx context.Context, match string, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	ids = sortedIDs(ids)
	for len(ids) > 0 {
		chunk := ids[:min(len(ids), 500)]
		ids = ids[len(chunk):]
		args := make([]any, 0, len(chunk)+1)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := s.DB.QueryContext(ctx, `SELECT e.id FROM entries e WHERE e.status = 'shared'
			AND e.id IN (?`+strings.Repeat(", ?", len(chunk)-1)+`)
			AND e.id IN (SELECT rowid FROM entries_fts WHERE entries_fts MATCH ?)`, append(args, match)...)
		if err != nil {
			return nil, fmt.Errorf("store: shared matching: %w", err)
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, fmt.Errorf("store: shared matching: %w", err)
			}
			out[id] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("store: shared matching: %w", err)
		}
	}
	return out, nil
}
