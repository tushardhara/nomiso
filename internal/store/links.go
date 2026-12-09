package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Link relations, origins and states (PRD section 6).
const (
	RelSupports    = "supports"
	RelContradicts = "contradicts"
	RelDuplicates  = "duplicates"
	RelSupersedes  = "supersedes"
	RelRelated     = "related"

	OriginHuman = "human"
	OriginAI    = "ai"

	LinkProposed  = "proposed"
	LinkConfirmed = "confirmed"
	LinkDismissed = "dismissed"
)

// ErrTransition is a link state change the lifecycle does not allow.
var ErrTransition = errors.New("link state change not allowed")

// linkTransitions are the allowed changes of a link's state. A proposal is
// confirmed or dismissed by a person (PRD 7.3); a confirmed link can still be
// dismissed, as withdrawing an entry dismisses every link citing it (PRD
// 10.5 step 2). Dismissed is final, and since (from, to, relation) is unique
// a dismissed proposal cannot be proposed again.
var linkTransitions = map[string][]string{
	LinkProposed:  {LinkConfirmed, LinkDismissed},
	LinkConfirmed: {LinkDismissed},
}

// NewLink is a link about to be created.
type NewLink struct {
	From, To int64
	Relation string
	Origin   string // human or ai
	// State is proposed (the default) or, for a human link, confirmed. An AI
	// link is always created as a proposal (PRD 7.2 place).
	State string
	Note  string // one line, at most 300 characters
}

// Link is one relation between two entries.
type Link struct {
	ID       int64
	From, To int64
	Relation string
	Origin   string
	State    string
	Note     string
	Created  string
}

// CreateLink stores a link. Both entries must exist (ErrNotFound) and must
// be readable by the actor: shared, or a draft of the actor's own; a
// withdrawn entry is ErrWithdrawn. An AI link must join two shared entries
// (ErrNotShared): drafts never reach a model (PRD 10.4). A link that exists
// already, in any state, is ErrExists.
func (s *Store) CreateLink(ctx context.Context, by Actor, nl NewLink) (Link, error) {
	l, err := newLink(nl, s.Now())
	if err != nil {
		return Link{}, fmt.Errorf("store: create link: %w", err)
	}
	err = s.inTx(ctx, func(tx *sql.Tx) error { return createLink(ctx, tx, by, &l) })
	for _, sentinel := range []error{ErrNotFound, ErrWithdrawn, ErrNotShared, ErrExists} {
		if errors.Is(err, sentinel) {
			return Link{}, err
		}
	}
	if err != nil {
		return Link{}, fmt.Errorf("store: create link: %w", err)
	}
	return l, nil
}

// newLink checks a link's own values (CreateLink) and returns it ready to
// store at now.
func newLink(nl NewLink, now string) (Link, error) {
	l := Link{From: nl.From, To: nl.To, Relation: nl.Relation, Origin: nl.Origin, State: nl.State,
		Note: strings.Join(strings.Fields(nl.Note), " "), Created: now}
	if l.State == "" {
		l.State = LinkProposed
	}
	switch {
	case l.From == l.To:
		return Link{}, errors.New("an entry cannot link to itself")
	case l.Origin == OriginAI && l.State != LinkProposed:
		return Link{}, errors.New("an AI link starts as a proposal")
	case l.State == LinkDismissed:
		return Link{}, errors.New("a new link cannot be dismissed")
	case utf8.RuneCountInString(l.Note) > 300:
		return Link{}, errors.New("note is longer than 300 characters")
	}
	return l, nil
}

// createLink is CreateLink inside a transaction, for a link from newLink. It
// writes nothing before every check has passed, so a caller may go on with
// the transaction after a refusal.
func createLink(ctx context.Context, tx *sql.Tx, by Actor, l *Link) error {
	for _, id := range []int64{l.From, l.To} {
		var status string
		var author int64
		err := tx.QueryRowContext(ctx, `SELECT status, author_id FROM entries WHERE id = ?`, id).Scan(&status, &author)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return fmt.Errorf("entry %d: %w", id, ErrNotFound)
		case err != nil:
			return err
		case status == StatusWithdrawn:
			return fmt.Errorf("entry %d: %w", id, ErrWithdrawn)
		case status == StatusDraft && (l.Origin == OriginAI || author != by.PersonID):
			if l.Origin == OriginAI {
				return fmt.Errorf("entry %d: %w", id, ErrNotShared)
			}
			// Another person's draft answers like an id that does not exist.
			return fmt.Errorf("entry %d: %w", id, ErrNotFound)
		}
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM links WHERE from_entry = ? AND to_entry = ? AND relation = ?`,
		l.From, l.To, l.Relation).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("link %d %s %d: %w", l.From, l.Relation, l.To, ErrExists)
	}
	r, err := tx.ExecContext(ctx, `INSERT INTO links (from_entry, to_entry, relation, origin, state, note, created)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, l.From, l.To, l.Relation, l.Origin, l.State, nullIfEmpty(l.Note), l.Created)
	if err != nil {
		return err
	}
	if l.ID, err = r.LastInsertId(); err != nil {
		return err
	}
	return audit(ctx, tx, l.Created, by.person(), by.Via, "link.create",
		fmt.Sprintf("link %d: entry %d %s entry %d (%s, %s)", l.ID, l.From, l.Relation, l.To, l.Origin, l.State))
}

// SetLinkState moves a link along its lifecycle (linkTransitions); any other
// change is ErrTransition. Setting the state it already has changes nothing
// and reports false. A person may change only a link they can see (both
// entries visibleTo them), otherwise ErrNotFound; the server (PersonID 0) may
// change any link.
func (s *Store) SetLinkState(ctx context.Context, by Actor, linkID int64, state string) (bool, error) {
	return s.setLinkState(ctx, by, linkID, state, false)
}

// DecideProposal is SetLinkState for a person deciding on a proposal (PRD
// 7.3: "A founder can confirm or dismiss them"): only a proposed link moves.
// A confirmed link is not dismissed this way, ErrTransition, so a
// supersedes link its author made, or one a teammate confirmed, is not
// undone from a proposal's buttons; withdrawal (PR 23) dismisses confirmed
// links through SetLinkState.
func (s *Store) DecideProposal(ctx context.Context, by Actor, linkID int64, state string) (bool, error) {
	return s.setLinkState(ctx, by, linkID, state, true)
}

func (s *Store) setLinkState(ctx context.Context, by Actor, linkID int64, state string, proposalOnly bool) (bool, error) {
	changed := false
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var cur string
		err := tx.QueryRowContext(ctx, `SELECT l.state FROM links l
			JOIN entries a ON a.id = l.from_entry JOIN entries b ON b.id = l.to_entry
			WHERE l.id = ? AND (? = 0 OR (`+visibleAs("a")+` AND `+visibleAs("b")+`))`,
			linkID, by.PersonID, by.PersonID, by.PersonID).Scan(&cur)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if cur == state {
			return nil
		}
		if proposalOnly && cur != LinkProposed {
			return fmt.Errorf("link %d is %s, not a proposal: %w", linkID, cur, ErrTransition)
		}
		ok := false
		for _, next := range linkTransitions[cur] {
			ok = ok || next == state
		}
		if !ok {
			return fmt.Errorf("link %d from %s to %s: %w", linkID, cur, state, ErrTransition)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE links SET state = ? WHERE id = ?`, state, linkID); err != nil {
			return err
		}
		changed = true
		return audit(ctx, tx, s.Now(), by.person(), by.Via, "link."+state, fmt.Sprintf("link %d", linkID))
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrTransition) {
		return false, err
	}
	if err != nil {
		return false, fmt.Errorf("store: set link %d state: %w", linkID, err)
	}
	return changed, nil
}

// visibleAs is visibleTo for an entries alias other than e. It takes the
// reader's person id.
func visibleAs(alias string) string {
	return strings.ReplaceAll(visibleTo, "e.", alias+".")
}

// LinkQuery selects links for one reader.
type LinkQuery struct {
	ReaderID int64
	EntryID  int64  // links from or to this entry; 0 for any
	ThreadID int64  // links with either entry in this thread; 0 for any
	State    string // "" for any
}

// Links lists links whose two entries the reader may both see (visibleTo),
// oldest first. A link to another person's draft or to a withdrawn entry is
// never listed, so neither shows through a link.
func (s *Store) Links(ctx context.Context, q LinkQuery) ([]Link, error) {
	where := []string{visibleAs("a"), visibleAs("b")}
	args := []any{q.ReaderID, q.ReaderID}
	if q.EntryID != 0 {
		where, args = append(where, `(l.from_entry = ? OR l.to_entry = ?)`), append(args, q.EntryID, q.EntryID)
	}
	if q.ThreadID != 0 {
		where, args = append(where, `(a.thread_id = ? OR b.thread_id = ?)`), append(args, q.ThreadID, q.ThreadID)
	}
	if q.State != "" {
		where, args = append(where, `l.state = ?`), append(args, q.State)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT l.id, l.from_entry, l.to_entry, l.relation, l.origin, l.state,
			COALESCE(l.note, ''), l.created
		FROM links l JOIN entries a ON a.id = l.from_entry JOIN entries b ON b.id = l.to_entry
		WHERE `+strings.Join(where, " AND ")+` ORDER BY l.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: links: %w", err)
	}
	defer rows.Close()
	out := []Link{}
	for rows.Next() {
		var l Link
		if err := rows.Scan(&l.ID, &l.From, &l.To, &l.Relation, &l.Origin, &l.State, &l.Note, &l.Created); err != nil {
			return nil, fmt.Errorf("store: links: %w", err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: links: %w", err)
	}
	return out, nil
}
