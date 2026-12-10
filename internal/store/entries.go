package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tushardhara/nomiso/internal/entrycheck"
)

// Entry statuses (PRD section 6) and capture consents (PRD 10.1).
const (
	StatusDraft     = "draft"
	StatusShared    = "shared"
	StatusWithdrawn = "withdrawn"
	// StatusDeleted is not stored: it reports an entry that no longer
	// exists, such as a draft removed by retention.
	StatusDeleted = "deleted"

	ConsentExplicit = "explicit"
	ConsentStanding = "standing"
	ConsentNone     = "none"
)

// visibleTo is the one rule for which entries a person may read (PRD 7.1,
// 10.1): every shared entry and their own drafts, never another person's
// draft and never a withdrawn entry. It takes the reader's person id.
const visibleTo = `(e.status = 'shared' OR (e.status = 'draft' AND e.author_id = ?))`

// NewEntry is one entry of a capture about to be stored. Callers validate
// it first (entrycheck.Check); the table's CHECK constraints are the last
// line. It is entrycheck's Entry, defined there so that the nomiso CLI can
// check entries without importing the store and its SQLite; its ThreadHint
// goes with the entry's job place when it is shared (entryShared).
type NewEntry = entrycheck.Entry

// NewCapture is one capture event (a sync, a paste, a hook chunk) with its
// entries, as SaveCapture stores it.
type NewCapture struct {
	PersonID  int64
	Via       string // audit channel: mcp, cli, web
	Source    string // captures.source
	SourceRef string
	Consent   string // explicit, standing or none
	// Share stores the entries as shared, with shared_at set to the server's
	// time, so the digest lists them. Otherwise they are drafts.
	Share          bool
	IdempotencyKey string
	// ConversationKey is the assistant's opaque id for the chat, or "".
	ConversationKey string
	Entries         []NewEntry
	// DedupeKey says when two of a person's entries in one conversation are
	// the same: an entry whose key equals that of an entry already saved
	// under the same ConversationKey is not saved again, and neither is one
	// whose key matches the tombstone of an entry withdrawn from it.
	// Required when ConversationKey is set. Tombstones store a hash of it,
	// so changing what it returns orphans every existing tombstone.
	DedupeKey func(kind, title string) string
}

// SavedEntry is what became of one submitted entry.
type SavedEntry struct {
	ID int64
	// Duplicate: the entry matched one already saved in the conversation,
	// which ID names; nothing new was stored for it. With Status withdrawn,
	// it matched an entry withdrawn from the conversation: withdrawn stays
	// withdrawn, so it is never saved again.
	Duplicate bool
	// SharedNow: the entry was the person's own draft from the conversation,
	// and this call, which shares now, shared it (shared_at = the call's
	// time). Only with Duplicate.
	SharedNow bool
	Kind      string
	Title     string // "" once withdrawn
	Status    string // draft, shared, withdrawn, or deleted
}

// CaptureResult is what SaveCapture did.
type CaptureResult struct {
	CaptureID int64
	// Repeated: the idempotency key was seen before, nothing was stored now,
	// and Entries is the original request's outcome as it stands today.
	Repeated bool
	Entries  []SavedEntry // one per submitted entry, in order
}

// ErrKeyInUse means the idempotency key is already taken by a capture that
// is not this person's, or not from a route that records its result.
var ErrKeyInUse = errors.New("idempotency key already used")

type outcome struct {
	ID        int64 `json:"id"`
	Duplicate bool  `json:"duplicate,omitempty"`
	SharedNow bool  `json:"shared_now,omitempty"`
}

// SaveCapture stores a capture and its entries in one write transaction, in
// this order: a repeated idempotency key returns the original outcome; an
// entry that duplicates one already saved in the same conversation, or one
// withdrawn from it, is reported, not stored, except that a call that shares
// now shares a duplicate that is the person's own draft; the rest are stored
// as drafts or as shared with shared_at = now; the capture's outcome is
// recorded; and the write is audited, with ids only. A decision is stored
// unconfirmed (confirmed_by is set only by a person, PRD section 6).
func (s *Store) SaveCapture(ctx context.Context, nc NewCapture) (CaptureResult, error) {
	switch {
	case len(nc.Entries) == 0:
		return CaptureResult{}, errors.New("store: save capture: no entries")
	case nc.IdempotencyKey == "":
		return CaptureResult{}, errors.New("store: save capture: no idempotency key")
	case nc.ConversationKey != "" && nc.DedupeKey == nil:
		return CaptureResult{}, errors.New("store: save capture: a conversation key needs DedupeKey")
	}
	var res CaptureResult
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		// The time is read once the write lock is held (_txlock=immediate),
		// not before: a digest that commits while this save waits for the
		// lock has closed its period, and an entry stamped earlier than
		// that would fall in no digest at all.
		now := s.Now()
		status, sharedAt := StatusDraft, any(nil)
		if nc.Share {
			status, sharedAt = StatusShared, now
		}
		var owner int64
		var prior sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT id, person_id, result FROM captures WHERE idempotency_key = ?`, nc.IdempotencyKey).
			Scan(&res.CaptureID, &owner, &prior)
		switch {
		case err == nil:
			if owner != nc.PersonID || !prior.Valid {
				return ErrKeyInUse
			}
			res.Repeated = true
			res.Entries, err = repeatedResult(ctx, tx, res.CaptureID, nc.PersonID, prior.String)
			return err
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}

		seen := map[string]int64{}
		drafts := map[int64]bool{}
		var tombs []tombstone
		if nc.ConversationKey != "" {
			if tombs, err = conversationEntries(ctx, tx, nc, seen, drafts); err != nil {
				return err
			}
		}
		r, err := tx.ExecContext(ctx, `INSERT INTO captures (person_id, source, source_ref, consent, idempotency_key, conversation_key, created)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, nc.PersonID, nc.Source, nullIfEmpty(nc.SourceRef), nc.Consent, nc.IdempotencyKey,
			nullIfEmpty(nc.ConversationKey), now)
		if err != nil {
			return err
		}
		if res.CaptureID, err = r.LastInsertId(); err != nil {
			return err
		}
		outs := make([]outcome, len(nc.Entries))
		var added, dups, sharedDrafts []string
		for i, e := range nc.Entries {
			var key string
			var salt, hash any // NULL without a conversation key
			if nc.ConversationKey != "" {
				key = nc.DedupeKey(e.Kind, e.Title)
				id, ok := seen[key]
				if !ok {
					if id, ok = tombstoneMatch(tombs, key); ok {
						seen[key] = id
					}
				}
				if ok {
					outs[i] = outcome{ID: id, Duplicate: true}
					dups = append(dups, strconv.FormatInt(id, 10))
					// "nomiso sync" after an unasked save in the same chat:
					// the person now asks to share, so their draft is shared.
					// Its capture keeps consent none; this call's capture,
					// explicit, lists it in its result.
					if nc.Share && drafts[id] {
						if _, err := tx.ExecContext(ctx, `UPDATE entries SET status = 'shared', shared_at = ?
							WHERE id = ? AND author_id = ? AND status = 'draft'`, now, id, nc.PersonID); err != nil {
							return fmt.Errorf("share draft %d: %w", id, err)
						}
						if err := entryShared(ctx, tx, now, id, e.ThreadHint); err != nil {
							return fmt.Errorf("share draft %d: %w", id, err)
						}
						delete(drafts, id)
						outs[i].SharedNow = true
						sharedDrafts = append(sharedDrafts, strconv.FormatInt(id, 10))
					}
					continue
				}
				if salt, hash, err = newTombstone(key); err != nil {
					return err
				}
			}
			id, err := addEntry(ctx, tx, res.CaptureID, nc.PersonID, e, status, now, sharedAt, salt, hash)
			if err != nil {
				return fmt.Errorf("entry %d: %w", i+1, err)
			}
			if nc.Share {
				if err := entryShared(ctx, tx, now, id, e.ThreadHint); err != nil {
					return fmt.Errorf("entry %d: %w", i+1, err)
				}
			}
			outs[i] = outcome{ID: id}
			added = append(added, strconv.FormatInt(id, 10))
			if nc.ConversationKey != "" {
				seen[key] = id
			}
		}
		if err := recordResult(ctx, tx, res.CaptureID, outs); err != nil {
			return err
		}
		target := fmt.Sprintf("capture %d: %s [%s]; duplicates [%s]", res.CaptureID, status,
			strings.Join(added, ","), strings.Join(dups, ","))
		if len(sharedDrafts) > 0 {
			target += "; drafts shared [" + strings.Join(sharedDrafts, ",") + "]"
		}
		if err := audit(ctx, tx, now, &nc.PersonID, nc.Via, "capture.save", target); err != nil {
			return err
		}
		res.Entries, err = describe(ctx, tx, nc.PersonID, outs)
		return err
	})
	if errors.Is(err, ErrKeyInUse) {
		return CaptureResult{}, ErrKeyInUse
	}
	if err != nil {
		return CaptureResult{}, fmt.Errorf("store: save capture: %w", err)
	}
	return res, nil
}

// addEntry stores one entry of a capture, as a draft (sharedAt nil) or
// shared (sharedAt the time), and returns its id. salt and hash are its
// tombstone (newTombstone), set for an entry saved under a conversation key,
// or nil: an entry saved without one, such as a pasted chat's, has none.
// They are any, not []byte, so that nil binds as NULL.
func addEntry(ctx context.Context, tx *sql.Tx, captureID, personID int64, e NewEntry, status, now string,
	sharedAt, salt, hash any) (int64, error) {
	r, err := tx.ExecContext(ctx, `INSERT INTO entries (capture_id, author_id, kind, evidence, title, body, detail, status, created, shared_at,
			dedupe_salt, dedupe_hash)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, captureID, personID, e.Kind, e.Evidence, e.Title, e.Body,
		nullIfEmpty(e.Detail), status, now, sharedAt, salt, hash)
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

// recordResult stores what a capture's request produced, ids only, so a
// repeated request answers from it.
func recordResult(ctx context.Context, tx *sql.Tx, captureID int64, outs []outcome) error {
	js, err := json.Marshal(outs)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE captures SET result = ? WHERE id = ?`, string(js), captureID)
	return err
}

// repeatedResult answers a repeated request from a capture's stored result,
// with each entry as it stands now.
func repeatedResult(ctx context.Context, tx *sql.Tx, captureID, personID int64, prior string) ([]SavedEntry, error) {
	var outs []outcome
	if err := json.Unmarshal([]byte(prior), &outs); err != nil {
		return nil, fmt.Errorf("capture %d result: %w", captureID, err)
	}
	return describe(ctx, tx, personID, outs)
}

// tombstone is what matches an entry by the wording it was saved with, even
// once withdrawal has blanked its title: no text, only SHA-256 of a per-row
// salt and a dedupe key (migration 0006). hashes holds the first wording's
// hash and, after a correction changed the kind or title, the latest
// wording's (migration 0009).
type tombstone struct {
	id     int64
	salt   []byte
	hashes [][]byte
}

func newTombstone(key string) (salt, hash []byte, err error) {
	salt = make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, nil, fmt.Errorf("tombstone salt: %w", err)
	}
	return salt, tombstoneHash(salt, key), nil
}

func tombstoneHash(salt []byte, key string) []byte {
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte(key))
	return h.Sum(nil)
}

// tombstoneMatch returns the first entry with a tombstone hash that matches
// key.
func tombstoneMatch(tombs []tombstone, key string) (int64, bool) {
	for _, t := range tombs {
		h := tombstoneHash(t.salt, key)
		for _, th := range t.hashes {
			if bytes.Equal(h, th) {
				return t.id, true
			}
		}
	}
	return 0, false
}

// conversationEntries fills seen with the dedupe key of every live entry the
// person already saved under nc.ConversationKey and drafts with the ids of
// those that are drafts, and returns the tombstones of every entry saved
// under it, live or withdrawn: a withdrawn entry is matched only by its
// tombstone, and a corrected one by its tombstone too, under the wording the
// chat first sent (migration 0009).
func conversationEntries(ctx context.Context, tx *sql.Tx, nc NewCapture, seen map[string]int64, drafts map[int64]bool) ([]tombstone, error) {
	rows, err := tx.QueryContext(ctx, `SELECT e.id, e.kind, e.title, e.status, e.dedupe_salt, e.dedupe_hash, e.dedupe_hash_corrected
		FROM entries e JOIN captures c ON c.id = e.capture_id
		WHERE c.person_id = ? AND c.conversation_key = ? AND e.author_id = ?
		ORDER BY e.id`, nc.PersonID, nc.ConversationKey, nc.PersonID)
	if err != nil {
		return nil, fmt.Errorf("conversation entries: %w", err)
	}
	defer rows.Close()
	var tombs []tombstone
	for rows.Next() {
		var t tombstone
		var kind, title, status string
		var first, corrected []byte
		if err := rows.Scan(&t.id, &kind, &title, &status, &t.salt, &first, &corrected); err != nil {
			return nil, fmt.Errorf("conversation entries: %w", err)
		}
		for _, h := range [][]byte{first, corrected} {
			if len(h) > 0 {
				t.hashes = append(t.hashes, h)
			}
		}
		if len(t.salt) > 0 && len(t.hashes) > 0 {
			tombs = append(tombs, t)
		}
		if status == StatusWithdrawn {
			continue
		}
		drafts[t.id] = status == StatusDraft
		if k := nc.DedupeKey(kind, title); seen[k] == 0 {
			seen[k] = t.id
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("conversation entries: %w", err)
	}
	return tombs, nil
}

// describe reads the current kind, title and status of each outcome's entry,
// among the person's own entries only.
func describe(ctx context.Context, tx *sql.Tx, personID int64, outs []outcome) ([]SavedEntry, error) {
	out := make([]SavedEntry, len(outs))
	for i, o := range outs {
		se := SavedEntry{ID: o.ID, Duplicate: o.Duplicate, SharedNow: o.SharedNow, Status: StatusDeleted}
		err := tx.QueryRowContext(ctx, `SELECT kind, title, status FROM entries WHERE id = ? AND author_id = ?`, o.ID, personID).
			Scan(&se.Kind, &se.Title, &se.Status)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("entry %d: %w", o.ID, err)
		}
		out[i] = se
	}
	return out, nil
}

// WithdrawEntry withdraws one of the person's own entries (PRD 10.5 step 1):
// status withdrawn; title, body and detail blanked, which also takes it out
// of the search index; the id stays so citations resolve to "[withdrawn]".
// Its tombstone (dedupe_salt, dedupe_hash and, after a correction,
// dedupe_hash_corrected) stays too, so the same entry sent again from the
// same conversation, in its first or its corrected wording, is reported as
// withdrawn, not saved.
// A shared entry's thread becomes stale, so the next refresh (job refresh,
// PRD 7.2) rewrites its understanding without the entry (PRD 17, M3: "within
// one refresh"); a draft never reached it. Links, insights, queuing the
// refresh at once and digests (the rest of steps 2 to 5) come in PR 23.
//
// It reports whether anything changed: withdrawing an entry that is already
// withdrawn changes nothing and is not audited. If the person has no entry
// with that id, it returns ErrNotFound: another person's entry, draft or
// shared, answers exactly like an id that does not exist.
func (s *Store) WithdrawEntry(ctx context.Context, personID, entryID int64, via string) (bool, error) {
	changed := false
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var status string
		var thread sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT status, thread_id FROM entries WHERE id = ? AND author_id = ?`,
			entryID, personID).Scan(&status, &thread)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return err
		case status == StatusWithdrawn:
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE entries SET status = 'withdrawn', title = '', body = '', detail = NULL
			WHERE id = ?`, entryID); err != nil {
			return err
		}
		if status == StatusShared && thread.Valid {
			if _, err := tx.ExecContext(ctx, `UPDATE threads SET stale = 1 WHERE id = ?`, thread.Int64); err != nil {
				return err
			}
		}
		changed = true
		return audit(ctx, tx, s.Now(), &personID, via, "entry.withdraw", fmt.Sprintf("entry %d", entryID))
	})
	if errors.Is(err, ErrNotFound) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("store: withdraw entry %d: %w", entryID, err)
	}
	return changed, nil
}

// ConfirmDecision records that a person confirmed a proposed decision (PRD
// section 6: confirmed_by is set only by a human action). Any team member
// may confirm a shared decision (everything shared is visible to all, PRD
// 10.1). It reports false if the decision was already confirmed. An id that
// is not a shared decision is ErrNotFound.
func (s *Store) ConfirmDecision(ctx context.Context, by Actor, entryID int64) (bool, error) {
	if by.PersonID == 0 {
		return false, errors.New("store: confirm decision: only a person confirms a decision")
	}
	changed := false
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var confirmed sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT confirmed_by FROM entries WHERE id = ? AND kind = 'decision' AND status = 'shared'`,
			entryID).Scan(&confirmed)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil || confirmed.Valid {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE entries SET confirmed_by = ? WHERE id = ?`, by.PersonID, entryID); err != nil {
			return err
		}
		changed = true
		return audit(ctx, tx, s.Now(), by.person(), by.Via, "decision.confirm", fmt.Sprintf("entry %d", entryID))
	})
	if errors.Is(err, ErrNotFound) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("store: confirm decision %d: %w", entryID, err)
	}
	return changed, nil
}

// Search filters (PRD section 8, search_brain "only").
var onlyFilters = map[string]string{
	"open_questions":        `e.kind = 'question' AND e.resolved = 0`,
	"decisions":             `e.kind = 'decision'`,
	"unconfirmed_decisions": `e.kind = 'decision' AND e.confirmed_by IS NULL`,
}

// OnlyFilters lists the values SearchQuery.Only accepts besides "".
func OnlyFilters() []string {
	return []string{"open_questions", "decisions", "unconfirmed_decisions"}
}

// SearchQuery is a search over the entries one person may read.
type SearchQuery struct {
	ReaderID int64  // whose drafts may be returned
	Text     string // words to look for; "" lists the most recent entries
	Kind     string // "" for any
	AuthorID int64  // 0 for anyone
	ThreadID int64  // 0 for any thread or none
	Since    time.Time
	Only     string // "" or one of OnlyFilters
	Limit    int
	// RecentFrom: entries shared or created at or after it rank higher.
	RecentFrom time.Time
}

// Hit is one search result.
type Hit struct {
	ID        int64
	Author    string // people.name
	Kind      string
	Evidence  string
	Status    string // shared, or draft for the reader's own drafts
	Title     string
	Body      string
	Detail    string
	Snippet   string // matching words in context, marked [like this]; "" without Text
	Date      string // shared_at, or created for a draft
	Confirmed bool   // a decision confirmed by a person
	Resolved  bool   // a question marked resolved
	// ThreadID and ThreadTitle are the entry's thread, so the assistant can
	// pull the whole thread with get_thread (PRD section 12); 0 and "" for
	// none.
	ThreadID    int64
	ThreadTitle string
	// SupersededBy is the entry that replaced this one (correct_entry's
	// supersede), 0 for none.
	SupersededBy int64
}

// Search returns the entries the reader may see (visibleTo) that match q.
// With Text, it ranks by FTS5 bm25 over title, body and detail (title
// weighted most), boosted for tested evidence, confirmed decisions and
// recency (PRD section 12). Without Text, it lists the newest first.
func (s *Store) Search(ctx context.Context, q SearchQuery) ([]Hit, error) {
	if q.Limit <= 0 {
		return nil, errors.New("store: search: limit must be positive")
	}
	where := []string{visibleTo}
	args := []any{q.ReaderID}
	if q.Kind != "" {
		where, args = append(where, `e.kind = ?`), append(args, q.Kind)
	}
	if q.AuthorID != 0 {
		where, args = append(where, `e.author_id = ?`), append(args, q.AuthorID)
	}
	if q.ThreadID != 0 {
		where, args = append(where, `e.thread_id = ?`), append(args, q.ThreadID)
	}
	if !q.Since.IsZero() {
		where, args = append(where, `COALESCE(e.shared_at, e.created) >= ?`), append(args, fmtTime(q.Since))
	}
	if q.Only != "" {
		f, ok := onlyFilters[q.Only]
		if !ok {
			return nil, fmt.Errorf("store: search: unknown filter %q", q.Only)
		}
		where = append(where, f)
	}
	cols := `e.id, p.name, e.kind, e.evidence, e.status, e.title, e.body, COALESCE(e.detail, ''),
		COALESCE(e.shared_at, e.created), e.confirmed_by IS NOT NULL, e.resolved, COALESCE(e.thread_id, 0), COALESCE(t.title, ''),
		COALESCE(e.superseded_by, 0)`
	var query string
	if match := FTSQuery(q.Text); match != "" {
		// bm25 uses FTS5's index statistics (how many entries hold a word,
		// their average length), which count every indexed entry, drafts
		// included: the order of results could hint that a word is in
		// someone's draft. Accepted (PRD 10.1, decided 10 Dec 2026): nothing
		// is private within the team, and ask mode, the default, keeps no
		// drafts.
		query = `SELECT ` + cols + `, snippet(entries_fts, -1, '[', ']', '…', 12)
			FROM entries_fts JOIN entries e ON e.id = entries_fts.rowid JOIN people p ON p.id = e.author_id
				LEFT JOIN threads t ON t.id = e.thread_id
			WHERE entries_fts MATCH ? AND ` + strings.Join(where, " AND ") + `
			ORDER BY bm25(entries_fts, 4.0, 1.0, 0.5) * (1.0 + 0.3 * (e.evidence = 'tested')
				+ 0.3 * (e.confirmed_by IS NOT NULL) + 0.2 * (COALESCE(e.shared_at, e.created) >= ?)), e.id DESC
			LIMIT ?`
		args = append([]any{match}, args...)
		args = append(args, fmtTime(q.RecentFrom), q.Limit)
	} else {
		query = `SELECT ` + cols + `, ''
			FROM entries e JOIN people p ON p.id = e.author_id LEFT JOIN threads t ON t.id = e.thread_id
			WHERE ` + strings.Join(where, " AND ") + `
			ORDER BY COALESCE(e.shared_at, e.created) DESC, e.id DESC
			LIMIT ?`
		args = append(args, q.Limit)
	}
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: search: %w", err)
	}
	defer rows.Close()
	hits := []Hit{}
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.ID, &h.Author, &h.Kind, &h.Evidence, &h.Status, &h.Title, &h.Body, &h.Detail,
			&h.Date, &h.Confirmed, &h.Resolved, &h.ThreadID, &h.ThreadTitle, &h.SupersededBy, &h.Snippet); err != nil {
			return nil, fmt.Errorf("store: search: %w", err)
		}
		hits = append(hits, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: search: %w", err)
	}
	return hits, nil
}

// FTSQuery turns free text into an FTS5 query that cannot be read as FTS5
// syntax: each word (letters, digits and combining marks only) is quoted and
// matched as a prefix, and the words are ORed, so bm25 ranks entries that
// match more of them first. Words of fewer than two letters or digits
// (marks not counted) are dropped and at most 16 are kept. It returns "" if
// no word is left.
//
// A combining mark belongs to the word it is in, so "résumé" typed in
// decomposed form (e + U+0301) stays one word instead of "re" and "sume".
// Inside the quotes FTS5's unicode61 tokenizer then splits the word exactly
// as it split the entries, and a quoted string with several tokens is a
// phrase (sqlite.org/fts5.html, section 3.2, checked 10 Dec 2026). Checked
// with fts5vocab on modernc.org/sqlite v1.64.0: decomposed "résumé" is one
// term, "resume", like the composed form; "aͅb" (U+0345) is "a" then "b".
func FTSQuery(text string) string {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
	})
	var terms []string
	for _, w := range words {
		if utf8.RuneCountInString(w)-markCount(w) < 2 {
			continue
		}
		terms = append(terms, `"`+w+`"*`)
		if len(terms) == 16 {
			break
		}
	}
	return strings.Join(terms, " OR ")
}

func markCount(w string) int {
	n := 0
	for _, r := range w {
		if unicode.IsMark(r) {
			n++
		}
	}
	return n
}

// PersonByName returns the person with that short name, enabled or not, or
// ErrNotFound. Names are stored in lower case.
func (s *Store) PersonByName(ctx context.Context, name string) (Person, error) {
	var p Person
	err := s.DB.QueryRowContext(ctx, `SELECT id, name, email, disabled, COALESCE(last_seen, ''), created
		FROM people WHERE name = ?`, strings.ToLower(strings.TrimSpace(name))).
		Scan(&p.ID, &p.Name, &p.Email, &p.Disabled, &p.LastSeen, &p.Created)
	if errors.Is(err, sql.ErrNoRows) {
		return Person{}, ErrNotFound
	}
	if err != nil {
		return Person{}, fmt.Errorf("store: person by name: %w", err)
	}
	return p, nil
}

// Audit writes one audit row for a person's action.
func (s *Store) Audit(ctx context.Context, personID int64, via, action, target string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		return audit(ctx, tx, s.Now(), &personID, via, action, target)
	})
}

// AuditAction writes one audit row for an actor's action.
func (s *Store) AuditAction(ctx context.Context, by Actor, action, target string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		return audit(ctx, tx, s.Now(), by.person(), by.Via, action, target)
	})
}

// Audited reports whether an audit row with this action and target exists.
func (s *Store) Audited(ctx context.Context, action, target string) (bool, error) {
	var n int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit WHERE action = ? AND target = ?`, action, target).Scan(&n); err != nil {
		return false, fmt.Errorf("store: audited: %w", err)
	}
	return n > 0, nil
}
