package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tushardhara/nomiso/internal/store"
)

// Limits on one get_thread result, so a long thread stays a reasonable tool
// result. The thread page shows everything.
const (
	maxThreadEntries  = 60   // the newest 60 visible entries, in time order (refresh reads up to 60 too, PRD 7.2)
	threadBody        = 300  // characters of each entry's body
	maxUnderstanding  = 6000 // characters of the understanding
	maxThreadLinks    = 60   // the newest 60 links
	maxThreadsSuggest = 20   // threads named when the one asked for does not exist
)

// ThreadInput is the get_thread argument object (PRD section 8: "thread id
// or title").
type ThreadInput struct {
	ThreadID int64  `json:"thread_id,omitempty" jsonschema:"the thread's id, as search_brain and sync_research results give it"`
	Title    string `json:"title,omitempty" jsonschema:"or the thread's title, in any case"`
}

// ThreadOutput is the get_thread result.
type ThreadOutput struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Objective string `json:"objective"`
	State     string `json:"state"` // active, blocked, resolved or dormant
	// Understanding is the thread's current understanding in Markdown, every
	// claim citing entries like [#412]; "" until Nōmiso first summarises the
	// thread.
	Understanding          string           `json:"understanding"`
	UnderstandingTruncated bool             `json:"understanding_truncated,omitempty"`
	NeedsRefresh           bool             `json:"needs_refresh,omitempty"` // entries changed since the understanding was written
	LastActivity           string           `json:"last_activity"`
	Contributors           []string         `json:"contributors"`
	EntryCount             int              `json:"entry_count"` // every entry the caller may see, listed or not
	Entries                []ThreadEntryOut `json:"entries"`
	OmittedEarlier         int              `json:"omitted_earlier_entries,omitempty"`
	OpenQuestions          []int64          `json:"open_questions"` // ids of the questions not marked resolved
	Links                  []ThreadLinkOut  `json:"links"`
	OmittedLinks           int              `json:"omitted_earlier_links,omitempty"`
	RevisionDates          []string         `json:"revision_dates"` // when the last 3 understandings were replaced, newest first
	Note                   string           `json:"note"`
}

// ThreadEntryOut is one entry of a thread.
type ThreadEntryOut struct {
	ID               int64  `json:"id"`
	Author           string `json:"author"`
	Date             string `json:"date"`
	Kind             string `json:"kind"`
	Evidence         string `json:"evidence"`
	Status           string `json:"status"` // shared, or draft for the caller's own
	Title            string `json:"title"`
	Body             string `json:"body"`
	BodyTruncated    bool   `json:"body_truncated,omitempty"`
	ProposedDecision bool   `json:"proposed_decision,omitempty"`
	Resolved         bool   `json:"resolved,omitempty"`
	SupersededBy     int64  `json:"superseded_by,omitempty"`
}

// ThreadLinkOut is one link between two entries, at least one of them in the
// thread.
type ThreadLinkOut struct {
	ID        int64  `json:"id"`
	From      int64  `json:"from_entry"`
	FromTitle string `json:"from_title"`
	Relation  string `json:"relation"` // supports, contradicts, duplicates, supersedes or related
	To        int64  `json:"to_entry"`
	ToTitle   string `json:"to_title"`
	Origin    string `json:"origin"` // ai or human
	// Proposed: a suggestion nobody has confirmed yet (PRD 7.3). Otherwise
	// a team member confirmed it.
	Proposed bool   `json:"proposed"`
	Note     string `json:"note,omitempty"`
}

func threadSchema() (*jsonschema.Schema, error) {
	s, err := jsonschema.For[ThreadInput](nil)
	if err != nil {
		return nil, fmt.Errorf("mcpserver: get_thread schema: %w", err)
	}
	loosen(s)
	return s, nil
}

func (t *tools) thread(ctx context.Context, req *mcp.CallToolRequest, in ThreadInput) (*mcp.CallToolResult, ThreadOutput, error) {
	g, err := grantOf(req)
	if err != nil {
		return nil, ThreadOutput{}, err
	}
	if !g.Has("read") {
		return t.scopeError("read"), ThreadOutput{}, nil
	}
	th, err := t.findThread(ctx, in)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ThreadOutput{}, t.unknownThread(ctx, g.Person.ID, in)
	}
	if err != nil {
		return nil, ThreadOutput{}, t.failed("read the thread", err)
	}
	v, err := t.store.ViewThread(ctx, g.Person.ID, th.ID)
	if err != nil {
		return nil, ThreadOutput{}, t.failed("read the thread", err)
	}
	return nil, threadOutput(v), nil
}

// findThread looks the thread up by id, then by title. A title that is an
// id ("12" or "#12") and names no thread by title finds that thread too.
func (t *tools) findThread(ctx context.Context, in ThreadInput) (store.Thread, error) {
	if in.ThreadID > 0 {
		th, err := t.store.Thread(ctx, in.ThreadID)
		if err == nil || !errors.Is(err, store.ErrNotFound) || strings.TrimSpace(in.Title) == "" {
			return th, err
		}
	}
	th, err := t.store.ThreadByTitle(ctx, in.Title)
	if errors.Is(err, store.ErrNotFound) {
		return t.store.ThreadByHint(ctx, in.Title)
	}
	return th, err
}

// unknownThread names the most recently active threads, so the assistant
// can retry with a real one.
func (t *tools) unknownThread(ctx context.Context, readerID int64, in ThreadInput) error {
	what := "Give thread_id or title"
	switch {
	case in.ThreadID > 0:
		what = fmt.Sprintf("No research thread has id %d", in.ThreadID)
	case strings.TrimSpace(in.Title) != "":
		what = fmt.Sprintf("No research thread is called %q", strings.TrimSpace(in.Title))
	}
	ts, err := t.store.Threads(ctx, store.ThreadQuery{ReaderID: readerID})
	if err != nil {
		return t.failed("read the thread", err)
	}
	if len(ts) == 0 {
		return fmt.Errorf("%s; the team has no research threads yet", what)
	}
	names := make([]string, 0, maxThreadsSuggest)
	for i, th := range ts {
		if i == maxThreadsSuggest {
			break
		}
		names = append(names, fmt.Sprintf("%d %q", th.ID, th.Title))
	}
	return fmt.Errorf("%s. The most recently active threads (id and title): %s", what, strings.Join(names, ", "))
}

// threadOutput applies the size limits to a view. Counts, contributors and
// open questions come from every visible entry, not only those shown.
func threadOutput(v store.ThreadView) ThreadOutput {
	out := ThreadOutput{ID: v.ID, Title: v.Title, Objective: v.Objective, State: v.State, NeedsRefresh: v.Stale,
		LastActivity: v.LastActivity, Contributors: v.Contributors, EntryCount: len(v.Entries),
		OpenQuestions: v.OpenQuestions(), RevisionDates: v.Revisions,
		Entries: []ThreadEntryOut{}, Links: []ThreadLinkOut{}}
	if out.OpenQuestions == nil {
		out.OpenQuestions = []int64{}
	}
	out.Understanding = cut(v.Understanding, maxUnderstanding)
	out.UnderstandingTruncated = out.Understanding != v.Understanding
	entries := v.Entries
	if len(entries) > maxThreadEntries {
		out.OmittedEarlier = len(entries) - maxThreadEntries
		entries = entries[out.OmittedEarlier:]
	}
	for _, e := range entries {
		te := ThreadEntryOut{ID: e.ID, Author: e.Author, Date: e.Date, Kind: e.Kind, Evidence: e.Evidence, Status: e.Status,
			Title: e.Title, Body: cut(e.Body, threadBody), ProposedDecision: e.Kind == "decision" && !e.Confirmed,
			Resolved: e.Resolved, SupersededBy: e.SupersededBy}
		te.BodyTruncated = te.Body != e.Body
		out.Entries = append(out.Entries, te)
	}
	links := v.Links
	if len(links) > maxThreadLinks {
		out.OmittedLinks = len(links) - maxThreadLinks
		links = links[out.OmittedLinks:]
	}
	for _, l := range links {
		out.Links = append(out.Links, ThreadLinkOut{ID: l.ID, From: l.From, FromTitle: l.FromTitle, Relation: l.Relation,
			To: l.To, ToTitle: l.ToTitle, Origin: l.Origin, Proposed: l.State == store.LinkProposed, Note: l.Note})
	}
	var notes []string
	if v.Understanding == "" {
		notes = append(notes, "The thread has no summarised understanding yet; read its entries.")
	} else if v.Stale {
		notes = append(notes, "Entries changed since the understanding was written; it is refreshed nightly.")
	}
	if out.OmittedEarlier > 0 {
		notes = append(notes, fmt.Sprintf("Only the newest %d of %d entries are listed; search_brain with this thread_id finds the others.",
			maxThreadEntries, len(v.Entries)))
	}
	if out.OmittedLinks > 0 {
		notes = append(notes, fmt.Sprintf("Only the newest %d of %d links are listed.", maxThreadLinks, len(v.Links)))
	}
	if len(out.Links) > 0 {
		notes = append(notes, "A link marked proposed is a suggestion nobody has confirmed; word it as possible, not as fact.")
	}
	if len(notes) == 0 {
		notes = append(notes, "Entries are in time order.")
	}
	out.Note = strings.Join(notes, " ")
	return out
}
