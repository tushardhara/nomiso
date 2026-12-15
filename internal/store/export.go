package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Export and import (open-source PRD section 3: "explicit export of
// user/team data ... JSON/Markdown plus documented schema"). The format is
// documented in docs/export-format.md; change both together and raise
// ExportVersion for any change an older importer would misread.

const (
	ExportFormat  = "nomiso-export"
	ExportVersion = 1
	ScopeTeam     = "team"
	ScopePersonal = "personal"
)

// ErrNotEmpty refuses an import into a database that has people or entries.
var ErrNotEmpty = errors.New("the database is not empty")

// Export is the team export: everything the team can see, no drafts, and
// nothing that signs anyone in.
type Export struct {
	Format          string           `json:"format"`
	Version         int              `json:"version"`
	Scope           string           `json:"scope"`
	ExportedAt      string           `json:"exported_at"`
	SchemaVersion   int              `json:"schema_version"`
	People          []ExportPerson   `json:"people"`
	Captures        []ExportCapture  `json:"captures"`
	Entries         []ExportEntry    `json:"entries"`
	Threads         []ExportThread   `json:"threads"`
	ThreadRevisions []ExportRevision `json:"thread_revisions"`
	Links           []ExportLink     `json:"links"`
	Insights        []ExportInsight  `json:"insights"`
	InstallSettings []ExportSetting  `json:"install_settings"`
}

// PersonalExport is one person's own entries, drafts included, with the
// captures and threads they belong to.
type PersonalExport struct {
	Format        string          `json:"format"`
	Version       int             `json:"version"`
	Scope         string          `json:"scope"`
	ExportedAt    string          `json:"exported_at"`
	SchemaVersion int             `json:"schema_version"`
	Person        ExportPerson    `json:"person"`
	Captures      []ExportCapture `json:"captures"`
	Entries       []ExportEntry   `json:"entries"`
	Threads       []ExportThread  `json:"threads"`
}

type ExportPerson struct {
	ID       int64   `json:"id"`
	Name     string  `json:"name"`
	Email    string  `json:"email"`
	Disabled bool    `json:"disabled"`
	LastSeen *string `json:"last_seen"`
	Created  string  `json:"created"`
	// IsAdmin and InviteExpires came with schema 13; an older export has
	// neither, so its people import as members with no pending invitation.
	IsAdmin bool `json:"is_admin"`
	// InviteExpires is set while an invitation is unused. Kept, so an
	// expired invitation does not become a member who can sign in.
	InviteExpires *string `json:"invite_expires"`
}

type ExportCapture struct {
	ID              int64   `json:"id"`
	Author          string  `json:"author"` // people.name
	Source          string  `json:"source"`
	SourceRef       *string `json:"source_ref"`
	Consent         string  `json:"consent"`
	ConversationKey *string `json:"conversation_key"`
	Created         string  `json:"created"`
}

type ExportEntry struct {
	ID           int64   `json:"id"`
	CaptureID    int64   `json:"capture_id"`
	Author       string  `json:"author"` // people.name
	Kind         string  `json:"kind"`
	Evidence     string  `json:"evidence"`
	Title        string  `json:"title"` // "" once withdrawn
	Body         string  `json:"body"`  // "" once withdrawn
	Detail       *string `json:"detail"`
	Status       string  `json:"status"`
	ConfirmedBy  *string `json:"confirmed_by"` // people.name
	Resolved     bool    `json:"resolved"`
	SupersededBy *int64  `json:"superseded_by"`
	ThreadID     *int64  `json:"thread_id"`
	Created      string  `json:"created"`
	SharedAt     *string `json:"shared_at"`
	PlacedAt     *string `json:"placed_at"`
	// The withdrawal guard of an entry saved under a conversation key
	// (migrations 0006 and 0009): a random per-row salt and SHA-256 of it
	// followed by the entry's dedupe key (kind and normalised title), first
	// and corrected wording. It is what keeps a later sync from the same
	// chat from saving a withdrawn entry again. Not a credential; null in a
	// personal export and for entries saved without a conversation key.
	DedupeSalt          []byte `json:"dedupe_salt"`
	DedupeHash          []byte `json:"dedupe_hash"`
	DedupeHashCorrected []byte `json:"dedupe_hash_corrected"`
}

type ExportThread struct {
	ID            int64  `json:"id"`
	Title         string `json:"title"`
	Objective     string `json:"objective"`
	State         string `json:"state"`
	Understanding string `json:"understanding_md"`
	Stale         bool   `json:"stale"`
	LastActivity  string `json:"last_activity"`
	Created       string `json:"created"`
}

type ExportRevision struct {
	ThreadID      int64  `json:"thread_id"`
	Rev           int    `json:"rev"`
	Understanding string `json:"understanding_md"`
	Created       string `json:"created"`
}

type ExportLink struct {
	ID        int64   `json:"id"`
	FromEntry int64   `json:"from_entry"`
	ToEntry   int64   `json:"to_entry"`
	Relation  string  `json:"relation"`
	Origin    string  `json:"origin"`
	State     string  `json:"state"`
	Note      *string `json:"note"`
	Created   string  `json:"created"`
}

type ExportInsight struct {
	ID        int64   `json:"id"`
	Kind      string  `json:"kind"`
	Body      string  `json:"body"`
	EntryIDs  []int64 `json:"entry_ids"`
	ThreadIDs []int64 `json:"thread_ids"`
	Feedback  *string `json:"feedback"`
	Dismissed bool    `json:"dismissed"`
	Created   string  `json:"created"`
}

type ExportSetting struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	Note  string `json:"note"`
	SetAt string `json:"set_at"`
}

// teamExported is the entries (aliased e) the team export holds: shared
// ones, and every withdrawn one as a text-free tombstone, a draft its author
// deleted included, so that its withdrawal guard moves with it. Live drafts
// are only their author's and stay out.
const teamExported = `(e.status IN ('shared', 'withdrawn'))`

// teamVisible is the entries the team has seen: shared ones, and withdrawn
// ones that had been shared. Links, insights, supersessions and chat titles
// go into the team export only through these.
const teamVisible = `(e.status = 'shared' OR (e.status = 'withdrawn' AND e.shared_at IS NOT NULL))`

// entryCols blanks a withdrawn entry's text once more, whatever is stored.
const entryCols = `e.id, e.capture_id, a.name, e.kind, e.evidence,
	CASE WHEN e.status = 'withdrawn' THEN '' ELSE e.title END,
	CASE WHEN e.status = 'withdrawn' THEN '' ELSE e.body END,
	CASE WHEN e.status = 'withdrawn' THEN NULL ELSE e.detail END,
	e.status, cb.name, e.resolved, %s, e.thread_id, e.created, e.shared_at, e.placed_at, %s
	FROM entries e JOIN people a ON a.id = e.author_id LEFT JOIN people cb ON cb.id = e.confirmed_by`

// ExportTeam reads the team export in one read transaction, so it is
// consistent while nomisod writes.
func (s *Store) ExportTeam(ctx context.Context) (Export, error) {
	x := Export{Format: ExportFormat, Version: ExportVersion, Scope: ScopeTeam, ExportedAt: s.Now()}
	err := s.readTx(ctx, func(tx *sql.Tx) error {
		var err error
		if x.SchemaVersion, err = schemaVersion(ctx, tx); err != nil {
			return err
		}
		if x.People, err = queryAll(ctx, tx, `SELECT id, name, email, disabled, last_seen, created, is_admin, invite_expires FROM people ORDER BY id`,
			func(sc scanner, p *ExportPerson) error {
				return sc.Scan(&p.ID, &p.Name, &p.Email, &p.Disabled, &p.LastSeen, &p.Created, &p.IsAdmin, &p.InviteExpires)
			}); err != nil {
			return fmt.Errorf("people: %w", err)
		}
		// A capture with no entry the team has seen keeps its conversation
		// key (the guard needs it) but not its chat title.
		sourceRef := `CASE WHEN EXISTS (SELECT 1 FROM entries e WHERE e.capture_id = c.id AND ` + teamVisible + `) THEN c.source_ref END`
		if x.Captures, err = queryAll(ctx, tx, captureQuery(sourceRef, `EXISTS (SELECT 1 FROM entries e WHERE e.capture_id = c.id AND `+teamExported+`)`),
			scanCapture); err != nil {
			return fmt.Errorf("captures: %w", err)
		}
		// A supersession by an entry the export leaves out (a draft) is not
		// one the team sees (team.go's teamCurrent), so it goes as none.
		superseded := `(SELECT s.id FROM entries s WHERE s.id = e.superseded_by AND ` + strings.ReplaceAll(teamVisible, "e.", "s.") + `)`
		if x.Entries, err = queryAll(ctx, tx, `SELECT `+fmt.Sprintf(entryCols, superseded, dedupeCols)+`
			WHERE `+teamExported+` ORDER BY e.id`, scanEntry); err != nil {
			return fmt.Errorf("entries: %w", err)
		}
		if x.Threads, err = queryAll(ctx, tx, threadQuery("1"), scanExportThread); err != nil {
			return fmt.Errorf("threads: %w", err)
		}
		if x.ThreadRevisions, err = queryAll(ctx, tx, `SELECT thread_id, rev, understanding_md, created FROM thread_revisions ORDER BY thread_id, rev`,
			func(sc scanner, r *ExportRevision) error {
				return sc.Scan(&r.ThreadID, &r.Rev, &r.Understanding, &r.Created)
			}); err != nil {
			return fmt.Errorf("thread revisions: %w", err)
		}
		if x.Links, err = queryAll(ctx, tx, `SELECT l.id, l.from_entry, l.to_entry, l.relation, l.origin, l.state, l.note, l.created
			FROM links l WHERE EXISTS (SELECT 1 FROM entries e WHERE e.id = l.from_entry AND `+teamVisible+`)
				AND EXISTS (SELECT 1 FROM entries e WHERE e.id = l.to_entry AND `+teamVisible+`) ORDER BY l.id`,
			func(sc scanner, l *ExportLink) error {
				return sc.Scan(&l.ID, &l.FromEntry, &l.ToEntry, &l.Relation, &l.Origin, &l.State, &l.Note, &l.Created)
			}); err != nil {
			return fmt.Errorf("links: %w", err)
		}
		if x.Insights, err = queryAll(ctx, tx, `SELECT i.id, i.kind, i.body, i.entry_ids, i.thread_ids, i.feedback, i.dismissed, i.created
			FROM insights i WHERE NOT EXISTS (SELECT 1 FROM json_each(i.entry_ids) j LEFT JOIN entries e ON e.id = j.value
				WHERE e.id IS NULL OR NOT `+teamVisible+`) ORDER BY i.id`, scanInsight); err != nil {
			return fmt.Errorf("insights: %w", err)
		}
		if x.InstallSettings, err = queryAll(ctx, tx, `SELECT key, value, note, set_at FROM install_settings ORDER BY key`,
			func(sc scanner, st *ExportSetting) error { return sc.Scan(&st.Key, &st.Value, &st.Note, &st.SetAt) }); err != nil {
			return fmt.Errorf("install settings: %w", err)
		}
		return nil
	})
	if err != nil {
		return Export{}, fmt.Errorf("store: export: %w", err)
	}
	return x, nil
}

// ExportPersonal reads one person's own entries, drafts and withdrawn ones
// included, with their captures and threads. It is the person's own
// authorized private export, so drafts belong in it.
func (s *Store) ExportPersonal(ctx context.Context, personID int64) (PersonalExport, error) {
	x := PersonalExport{Format: ExportFormat, Version: ExportVersion, Scope: ScopePersonal, ExportedAt: s.Now()}
	err := s.readTx(ctx, func(tx *sql.Tx) error {
		var err error
		if x.SchemaVersion, err = schemaVersion(ctx, tx); err != nil {
			return err
		}
		p := &x.Person
		err = tx.QueryRowContext(ctx, `SELECT id, name, email, disabled, last_seen, created, is_admin, invite_expires FROM people WHERE id = ?`, personID).
			Scan(&p.ID, &p.Name, &p.Email, &p.Disabled, &p.LastSeen, &p.Created, &p.IsAdmin, &p.InviteExpires)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("person: %w", err)
		}
		id := strconv.FormatInt(personID, 10)
		if x.Captures, err = queryAll(ctx, tx, captureQuery("c.source_ref", `c.person_id = `+id+` AND EXISTS (SELECT 1 FROM entries e WHERE e.capture_id = c.id AND e.author_id = `+id+`)`),
			scanCapture); err != nil {
			return fmt.Errorf("captures: %w", err)
		}
		if x.Entries, err = queryAll(ctx, tx, `SELECT `+fmt.Sprintf(entryCols, "e.superseded_by", "NULL, NULL, NULL")+`
			WHERE e.author_id = `+id+` ORDER BY e.id`, scanEntry); err != nil {
			return fmt.Errorf("entries: %w", err)
		}
		if x.Threads, err = queryAll(ctx, tx, threadQuery(`t.id IN (SELECT thread_id FROM entries WHERE author_id = `+id+`)`),
			scanExportThread); err != nil {
			return fmt.Errorf("threads: %w", err)
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return PersonalExport{}, ErrNotFound
		}
		return PersonalExport{}, fmt.Errorf("store: personal export: %w", err)
	}
	return x, nil
}

// ImportTeam loads a team export into an empty database, in one
// transaction, keeping every id, time, author, status and withdrawal. The
// FTS5 triggers index the entries as they go in; a withdrawn entry has no
// text, so nothing of it is searchable. The withdrawal guards and the
// captures' person and conversation key go in unchanged, so a later sync
// from an old chat is deduplicated as it was before the export. No
// credential is in the file, so everyone signs in again. The counts are
// checked against the file before the commit.
func (s *Store) ImportTeam(ctx context.Context, x Export) (Counts, error) {
	switch {
	case x.Format != ExportFormat:
		return Counts{}, fmt.Errorf("store: import: format %q is not %q", x.Format, ExportFormat)
	case x.Version != ExportVersion:
		return Counts{}, fmt.Errorf("store: import: version %d; this binary reads version %d", x.Version, ExportVersion)
	case x.Scope != ScopeTeam:
		return Counts{}, fmt.Errorf("store: import: a %q export cannot be imported; only a team export can", x.Scope)
	}
	var got Counts
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM people) + (SELECT COUNT(*) FROM entries)`).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return ErrNotEmpty
		}
		// superseded_by may name a later entry; foreign keys are checked at
		// the commit. The pragma ends with the transaction.
		if _, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys = ON`); err != nil {
			return err
		}
		people := map[string]int64{}
		for _, p := range x.People {
			if _, err := tx.ExecContext(ctx, `INSERT INTO people (id, name, email, disabled, last_seen, created, is_admin, invite_expires) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				p.ID, p.Name, p.Email, p.Disabled, p.LastSeen, p.Created, p.IsAdmin, p.InviteExpires); err != nil {
				return fmt.Errorf("person %s: %w", p.Name, err)
			}
			people[p.Name] = p.ID
		}
		person := func(name string) (int64, error) {
			id, ok := people[name]
			if !ok {
				return 0, fmt.Errorf("no person %q in the file", name)
			}
			return id, nil
		}
		for _, c := range x.Captures {
			pid, err := person(c.Author)
			if err != nil {
				return fmt.Errorf("capture %d: %w", c.ID, err)
			}
			// The original idempotency key is not exported (it can be a hash
			// of the request's text); this one cannot match a client's.
			if _, err := tx.ExecContext(ctx, `INSERT INTO captures (id, person_id, source, source_ref, consent, idempotency_key, conversation_key, created)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, c.ID, pid, c.Source, c.SourceRef, c.Consent, "import:"+strconv.FormatInt(c.ID, 10),
				c.ConversationKey, c.Created); err != nil {
				return fmt.Errorf("capture %d: %w", c.ID, err)
			}
		}
		for _, t := range x.Threads {
			if _, err := tx.ExecContext(ctx, `INSERT INTO threads (id, title, objective, state, understanding_md, stale, last_activity, created)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, t.ID, t.Title, t.Objective, t.State, t.Understanding, t.Stale, t.LastActivity, t.Created); err != nil {
				return fmt.Errorf("thread %d: %w", t.ID, err)
			}
		}
		for _, e := range x.Entries {
			switch {
			case e.Status != StatusShared && e.Status != StatusWithdrawn:
				return fmt.Errorf("entry %d: status %q; a team export holds shared and withdrawn entries only", e.ID, e.Status)
			case e.Status == StatusWithdrawn && (e.Title != "" || e.Body != "" || e.Detail != nil):
				return fmt.Errorf("entry %d: withdrawn but has text", e.ID)
			}
			author, err := person(e.Author)
			if err != nil {
				return fmt.Errorf("entry %d: %w", e.ID, err)
			}
			var confirmed *int64
			if e.ConfirmedBy != nil {
				id, err := person(*e.ConfirmedBy)
				if err != nil {
					return fmt.Errorf("entry %d confirmed_by: %w", e.ID, err)
				}
				confirmed = &id
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO entries (id, capture_id, author_id, kind, evidence, title, body, detail, status,
				confirmed_by, resolved, superseded_by, thread_id, created, shared_at, placed_at, dedupe_salt, dedupe_hash, dedupe_hash_corrected)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, e.ID, e.CaptureID, author, e.Kind, e.Evidence, e.Title, e.Body,
				e.Detail, e.Status, confirmed, e.Resolved, e.SupersededBy, e.ThreadID, e.Created, e.SharedAt, e.PlacedAt,
				nilIfEmpty(e.DedupeSalt), nilIfEmpty(e.DedupeHash), nilIfEmpty(e.DedupeHashCorrected)); err != nil {
				return fmt.Errorf("entry %d: %w", e.ID, err)
			}
		}
		for _, r := range x.ThreadRevisions {
			if _, err := tx.ExecContext(ctx, `INSERT INTO thread_revisions (thread_id, rev, understanding_md, created) VALUES (?, ?, ?, ?)`,
				r.ThreadID, r.Rev, r.Understanding, r.Created); err != nil {
				return fmt.Errorf("thread %d revision %d: %w", r.ThreadID, r.Rev, err)
			}
		}
		for _, l := range x.Links {
			if _, err := tx.ExecContext(ctx, `INSERT INTO links (id, from_entry, to_entry, relation, origin, state, note, created)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, l.ID, l.FromEntry, l.ToEntry, l.Relation, l.Origin, l.State, l.Note, l.Created); err != nil {
				return fmt.Errorf("link %d: %w", l.ID, err)
			}
		}
		for _, in := range x.Insights {
			entries, err := json.Marshal(nonNil(in.EntryIDs))
			if err != nil {
				return err
			}
			threads, err := json.Marshal(nonNil(in.ThreadIDs))
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO insights (id, kind, body, entry_ids, thread_ids, feedback, dismissed, created)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, in.ID, in.Kind, in.Body, string(entries), string(threads), in.Feedback, in.Dismissed, in.Created); err != nil {
				return fmt.Errorf("insight %d: %w", in.ID, err)
			}
		}
		for _, st := range x.InstallSettings {
			if _, err := tx.ExecContext(ctx, `INSERT INTO install_settings (key, value, note, set_at) VALUES (?, ?, ?, ?)`,
				st.Key, st.Value, st.Note, st.SetAt); err != nil {
				return fmt.Errorf("install setting %s: %w", st.Key, err)
			}
		}
		var err error
		if got, err = tally(ctx, tx); err != nil {
			return err
		}
		want := Counts{Schema: got.Schema, People: len(x.People), Threads: len(x.Threads), Links: len(x.Links)}
		for _, e := range x.Entries {
			if e.Status == StatusShared {
				want.Shared++
			} else {
				want.Withdrawn++
			}
		}
		if got != want {
			return fmt.Errorf("after import the database holds %s; the file holds %s", got, want)
		}
		return nil
	})
	if errors.Is(err, ErrNotEmpty) {
		return Counts{}, ErrNotEmpty
	}
	if err != nil {
		return Counts{}, fmt.Errorf("store: import: %w", err)
	}
	return got, nil
}

// dedupeCols is the withdrawal guard, as the team export reads it.
const dedupeCols = `e.dedupe_salt, e.dedupe_hash, e.dedupe_hash_corrected`

// nilIfEmpty binds an absent guard as NULL, never as an empty blob, which
// the columns' length checks would refuse.
func nilIfEmpty(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

func nonNil(ids []int64) []int64 {
	if ids == nil {
		return []int64{}
	}
	return ids
}

// readTx runs fn in a read transaction: a deferred BEGIN, so it takes no
// write lock, and in WAL mode it reads one snapshot while others write.
func (s *Store) readTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	return fn(tx)
}

func schemaVersion(ctx context.Context, tx *sql.Tx) (int, error) {
	var v int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v); err != nil {
		return 0, fmt.Errorf("schema version: %w", err)
	}
	return v, nil
}

type scanner interface{ Scan(...any) error }

// queryAll runs q and scans every row with scan; never nil, so an empty
// list is [] in JSON.
func queryAll[T any](ctx context.Context, tx *sql.Tx, q string, scan func(scanner, *T) error) ([]T, error) {
	rows, err := tx.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		var v T
		if err := scan(rows, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func captureQuery(sourceRef, where string) string {
	return `SELECT c.id, p.name, c.source, ` + sourceRef + `, c.consent, c.conversation_key, c.created
		FROM captures c JOIN people p ON p.id = c.person_id WHERE ` + where + ` ORDER BY c.id`
}

func scanCapture(sc scanner, c *ExportCapture) error {
	return sc.Scan(&c.ID, &c.Author, &c.Source, &c.SourceRef, &c.Consent, &c.ConversationKey, &c.Created)
}

func scanEntry(sc scanner, e *ExportEntry) error {
	return sc.Scan(&e.ID, &e.CaptureID, &e.Author, &e.Kind, &e.Evidence, &e.Title, &e.Body, &e.Detail, &e.Status,
		&e.ConfirmedBy, &e.Resolved, &e.SupersededBy, &e.ThreadID, &e.Created, &e.SharedAt, &e.PlacedAt,
		&e.DedupeSalt, &e.DedupeHash, &e.DedupeHashCorrected)
}

func threadQuery(where string) string {
	return `SELECT ` + threadCols + ` FROM threads t WHERE ` + where + ` ORDER BY t.id`
}

func scanExportThread(sc scanner, t *ExportThread) error {
	return sc.Scan(&t.ID, &t.Title, &t.Objective, &t.State, &t.Understanding, &t.Stale, &t.LastActivity, &t.Created)
}

func scanInsight(sc scanner, in *ExportInsight) error {
	var entries, threads string
	if err := sc.Scan(&in.ID, &in.Kind, &in.Body, &entries, &threads, &in.Feedback, &in.Dismissed, &in.Created); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(entries), &in.EntryIDs); err != nil {
		return fmt.Errorf("insight %d entry_ids: %w", in.ID, err)
	}
	if err := json.Unmarshal([]byte(threads), &in.ThreadIDs); err != nil {
		return fmt.Errorf("insight %d thread_ids: %w", in.ID, err)
	}
	return nil
}
