package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tushardhara/nomiso/internal/embed"
	"github.com/tushardhara/nomiso/internal/entrycheck"
	"github.com/tushardhara/nomiso/internal/jobs"
	"github.com/tushardhara/nomiso/internal/oauth"
	"github.com/tushardhara/nomiso/internal/org"
	"github.com/tushardhara/nomiso/internal/store"
)

// Limits (PRD section 8). The entry, source_ref and conversation_key limits
// are in internal/entrycheck, shared with the paste box and the REST ingest.
const (
	defaultLimit = 10
	maxLimit     = 25
	searchDetail = 500 // characters of detail a search result carries
	maxRelated   = 3   // related entries per saved entry (PRD 8)
)

// SyncInput is the sync_research argument object (PRD section 8). It has no
// author: the author is always the token's person, and an "author" argument
// is ignored like any other unknown one.
type SyncInput struct {
	// Share is "now" or "draft" in ModeAsked. ModeAsk does not offer it.
	Share           string       `json:"share,omitempty"`
	SourceRef       string       `json:"source_ref,omitempty" jsonschema:"title of this chat"`
	ConversationKey string       `json:"conversation_key,omitempty"`
	Entries         []EntryInput `json:"entries" jsonschema:"1 to 10 entries"`
}

// EntryInput is one submitted entry. ThreadHint goes to job place, which
// passes it to the model as a hint (PR 15). RelatesTo is accepted so the
// tool's shape stays as PRD section 8 has it, but it is not used yet.
type EntryInput struct {
	Kind       string          `json:"kind" jsonschema:"one of: finding, hypothesis, experiment, decision, question"`
	Evidence   string          `json:"evidence" jsonschema:"ai_suggestion for an idea nobody checked, external_claim for what a source says, observation for what the user saw, tested only if the user ran or measured it"`
	Title      string          `json:"title" jsonschema:"short title, at most 140 characters"`
	Body       string          `json:"body" jsonschema:"the claim and why it matters to the team, at most 1500 characters"`
	Detail     string          `json:"detail,omitempty" jsonschema:"optional: method, numbers, links, quotes, at most 8000 characters; for an experiment use the headings Hypothesis, Method and Result"`
	ThreadHint string          `json:"thread_hint,omitempty" jsonschema:"optional: a research thread id or title"`
	RelatesTo  []RelationInput `json:"relates_to,omitempty" jsonschema:"optional: links to existing entries"`
}

// RelationInput links a new entry to an existing one.
type RelationInput struct {
	EntryID  int64  `json:"entry_id,omitempty" jsonschema:"id of the existing entry"`
	Relation string `json:"relation,omitempty" jsonschema:"one of: supports, contradicts, duplicates, supersedes, related"`
}

// SyncOutput is the sync_research result.
type SyncOutput struct {
	Author   string        `json:"author"`
	Entries  []SyncedEntry `json:"entries"`
	Repeated bool          `json:"repeated_call"`
	Note     string        `json:"note"`
}

// SyncedEntry is one submitted entry's outcome.
type SyncedEntry struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	// AlreadySaved: the entry matched one saved earlier from this chat, whose
	// id and status these are. Nothing new was saved for it.
	AlreadySaved bool `json:"already_saved"`
	// Withdrawn: the entry is withdrawn, so its title is empty. Withdrawn
	// stays withdrawn: an entry sent again after it was withdrawn from this
	// chat is reported here and never saved again.
	Withdrawn bool `json:"withdrawn"`
	// SharedNow: the entry was saved earlier from this chat as a draft, and
	// this call, which shares now, shared it with the team.
	SharedNow        bool `json:"shared_now,omitempty"`
	ProposedDecision bool `json:"proposed_decision,omitempty"`
	// Thread is the research thread a shared entry is in or, until Nōmiso
	// files it (job place, within a minute), the one it was provisionally
	// matched to (PRD 8).
	Thread *ThreadRef `json:"thread,omitempty"`
	// Related are up to 3 shared entries by teammates that match it, for the
	// assistant to mention.
	Related []RelatedEntry `json:"related,omitempty"`
}

// ThreadRef names a research thread.
type ThreadRef struct {
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	Provisional bool   `json:"provisional,omitempty"`
}

// RelatedEntry is a teammate's shared entry.
type RelatedEntry struct {
	ID     int64  `json:"id"`
	Author string `json:"author"`
	Kind   string `json:"kind"`
	Title  string `json:"title"`
}

// SearchInput is the search_brain argument object.
type SearchInput struct {
	Query  string `json:"query" jsonschema:"words to look for; empty lists the newest entries first"`
	Person string `json:"person,omitempty" jsonschema:"optional: a teammate's name, for their entries only"`
	// Author is PRD section 8's name for the person filter. It is not in the
	// schema; if an assistant sends it anyway it filters like person rather
	// than being ignored, which would return everyone's entries.
	Author string `json:"author,omitempty"`
	Since  string `json:"since,omitempty" jsonschema:"optional: a date (YYYY-MM-DD), for entries from that day on"`
	Kind   string `json:"kind,omitempty" jsonschema:"optional: finding, hypothesis, experiment, decision or question"`
	Only   string `json:"only,omitempty" jsonschema:"optional: open_questions, decisions or unconfirmed_decisions"`
	// ThreadID filters by research thread (PRD sections 8 and 12).
	ThreadID int64 `json:"thread_id,omitempty" jsonschema:"optional: a research thread's id, for its entries only"`
	Limit    int   `json:"limit,omitempty" jsonschema:"optional: how many results, default 10, at most 25"`
}

// SearchOutput is the search_brain result.
type SearchOutput struct {
	Results []SearchResult `json:"results"`
	Note    string         `json:"note,omitempty"`
}

// SearchResult is one entry found.
type SearchResult struct {
	ID               int64  `json:"id"`
	Author           string `json:"author"`
	Date             string `json:"date"`
	Kind             string `json:"kind"`
	Evidence         string `json:"evidence"`
	Status           string `json:"status"`
	Title            string `json:"title"`
	Body             string `json:"body"`
	Detail           string `json:"detail,omitempty"`
	DetailTruncated  bool   `json:"detail_truncated,omitempty"`
	Match            string `json:"match,omitempty"`
	ProposedDecision bool   `json:"proposed_decision,omitempty"`
	Resolved         bool   `json:"resolved,omitempty"`
	// Thread is the research thread the entry is in, for get_thread (PRD
	// section 12: "Results include thread membership").
	Thread *ThreadRef `json:"thread,omitempty"`
	// SupersededBy is the newer entry that replaced this one; this one is
	// kept as history.
	SupersededBy int64 `json:"superseded_by,omitempty"`
}

// DeleteInput is the delete_entry argument object.
type DeleteInput struct {
	EntryID int64 `json:"entry_id" jsonschema:"id of the entry to withdraw"`
	// SendCorrectionNotice is accepted for clients that still send it and
	// ignored: nomiso no longer emails the team (open-source PRD section 4).
	SendCorrectionNotice bool `json:"send_correction_notice,omitempty" jsonschema:"ignored: correction notices are no longer emailed"`
}

// DeleteOutput is the delete_entry result.
type DeleteOutput struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
	Note   string `json:"note"`
	// EmailedIn names the digests and meeting briefs emailed (before nomiso
	// stopped sending them) that listed the entry: those emails cannot be
	// recalled (PRD 10.5).
	EmailedIn []string `json:"emailed_in,omitempty"`
	// CorrectionNotice is "not_sent" when the call asked for one: nomiso no
	// longer emails correction notices.
	CorrectionNotice string `json:"correction_notice,omitempty"`
	// NoLongerSuperseded are the user's entries this one had superseded:
	// they are no longer marked replaced, and read as current again.
	NoLongerSuperseded []int64 `json:"no_longer_superseded,omitempty"`
}

func boolPtr(b bool) *bool { return &b }
func intPtr(i int) *int    { return &i }

// loosen lets unknown properties through. The SDK infers
// additionalProperties: false from a struct, which would refuse a call that
// carries, say, "author"; PRD section 8 says to ignore it instead.
func loosen(s *jsonschema.Schema) { s.AdditionalProperties = nil }

func enum(vs []string) []any {
	out := make([]any, len(vs))
	for i, v := range vs {
		out[i] = v
	}
	return out
}

func syncSchema(m Mode) (*jsonschema.Schema, error) {
	s, err := jsonschema.For[SyncInput](nil)
	if err != nil {
		return nil, fmt.Errorf("mcpserver: sync_research schema: %w", err)
	}
	loosen(s)
	if m.Drafts() {
		s.Properties["share"].Description = m.Share
		s.Properties["share"].Enum = enum([]string{"now", "draft"})
		s.Required = append(s.Required, "share")
	} else {
		delete(s.Properties, "share")
	}
	s.Properties["conversation_key"].Description = m.ConversationKey
	s.Properties["conversation_key"].MaxLength = intPtr(entrycheck.MaxConversationKey)
	entries := s.Properties["entries"]
	entries.MinItems, entries.MaxItems = intPtr(1), intPtr(entrycheck.MaxPerCapture)
	item := entries.Items
	loosen(item)
	item.Properties["kind"].Enum = enum(entrycheck.Kinds)
	item.Properties["evidence"].Enum = enum(entrycheck.Evidences)
	item.Properties["title"].MaxLength = intPtr(entrycheck.MaxTitle)
	item.Properties["body"].MaxLength = intPtr(entrycheck.MaxBody)
	item.Properties["detail"].MaxLength = intPtr(entrycheck.MaxDetail)
	loosen(item.Properties["relates_to"].Items)
	return s, nil
}

func searchSchema() (*jsonschema.Schema, error) {
	s, err := jsonschema.For[SearchInput](nil)
	if err != nil {
		return nil, fmt.Errorf("mcpserver: search_brain schema: %w", err)
	}
	loosen(s)
	delete(s.Properties, "author")
	return s, nil
}

func deleteSchema() (*jsonschema.Schema, error) {
	s, err := jsonschema.For[DeleteInput](nil)
	if err != nil {
		return nil, fmt.Errorf("mcpserver: delete_entry schema: %w", err)
	}
	loosen(s)
	return s, nil
}

// securitySchemes declares per-tool OAuth for ChatGPT, which asks for
// per-tool declarations "even if the entire server uses the same policy".
// The Go SDK's Tool has no such field, so it goes in _meta, where the M0
// stub put it and ChatGPT accepted it (developers.openai.com/plugins/build/auth,
// checked 10 Dec 2026: its examples show _meta.securitySchemes).
func securitySchemes(scopes ...string) mcp.Meta {
	return mcp.Meta{"securitySchemes": []map[string]any{{"type": "oauth2", "scopes": scopes}}}
}

// tools holds what the tool handlers need.
type tools struct {
	store               *store.Store
	mode                Mode
	org                 org.Org
	meetings            jobs.Meetings
	zone                *time.Location
	now                 func() time.Time
	logf                func(string, ...any)
	embedder            embed.Embedder // nil: FTS5 only
	resourceMetadataURL string
}

// register adds the tools: the three of M1, then get_thread and
// correct_entry (PR 16), prepare_meeting (PR 21) and get_team_context (PR
// 22): the seven of PRD 8. Every tool sets a title and all four
// annotations: Claude's directory requires a title and the applicable hints
// (claude.com/docs/connectors/building/review-criteria, checked 10 Dec
// 2026), and the SDK reads an unset destructiveHint or openWorldHint as
// true (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/archive/M0-notes.md section 1).
func (t *tools) register(s *mcp.Server) error {
	sync, err := syncSchema(t.mode)
	if err != nil {
		return err
	}
	search, err := searchSchema()
	if err != nil {
		return err
	}
	del, err := deleteSchema()
	if err != nil {
		return err
	}
	thread, err := threadSchema()
	if err != nil {
		return err
	}
	correct, err := correctSchema()
	if err != nil {
		return err
	}
	meeting, err := meetingSchema()
	if err != nil {
		return err
	}
	team, err := teamSchema()
	if err != nil {
		return err
	}
	mcp.AddTool(s, &mcp.Tool{
		Meta: securitySchemes("read", "write"), Name: "sync_research", Title: "Save research to Nōmiso",
		Description: t.mode.Sync, InputSchema: sync,
		Annotations: &mcp.ToolAnnotations{Title: "Save research to Nōmiso", ReadOnlyHint: false,
			DestructiveHint: boolPtr(false), IdempotentHint: true, OpenWorldHint: boolPtr(false)},
	}, t.sync)
	mcp.AddTool(s, &mcp.Tool{
		Meta: securitySchemes("read"), Name: "search_brain", Title: "Search Nōmiso",
		Description: t.mode.Search, InputSchema: search,
		Annotations: &mcp.ToolAnnotations{Title: "Search Nōmiso", ReadOnlyHint: true,
			DestructiveHint: boolPtr(false), IdempotentHint: true, OpenWorldHint: boolPtr(false)},
	}, t.search)
	// Withdrawing changes an existing entry, so it is destructive (PRD 8).
	// Withdrawing twice changes nothing more, so it is idempotent.
	mcp.AddTool(s, &mcp.Tool{
		Meta: securitySchemes("read", "write"), Name: "delete_entry", Title: "Withdraw a Nōmiso entry",
		Description: t.mode.Delete, InputSchema: del,
		Annotations: &mcp.ToolAnnotations{Title: "Withdraw a Nōmiso entry", ReadOnlyHint: false,
			DestructiveHint: boolPtr(true), IdempotentHint: true, OpenWorldHint: boolPtr(false)},
	}, t.delete)
	mcp.AddTool(s, &mcp.Tool{
		Meta: securitySchemes("read"), Name: "get_thread", Title: "Read a Nōmiso thread",
		Description: t.mode.Thread, InputSchema: thread,
		Annotations: &mcp.ToolAnnotations{Title: "Read a Nōmiso thread", ReadOnlyHint: true,
			DestructiveHint: boolPtr(false), IdempotentHint: true, OpenWorldHint: boolPtr(false)},
	}, t.thread)
	// Correcting overwrites the author's own text, so it is destructive: PRD
	// 8 sets destructiveHint true for correct_entry and delete_entry, and the
	// MCP schema defines false as "the tool performs only additive updates"
	// (modelcontextprotocol.io/specification/2026-07-28/schema,
	// ToolAnnotations, checked 10 Dec 2026). The same correction twice
	// changes nothing more ("no additional effect on its environment"), so
	// it is idempotent.
	mcp.AddTool(s, &mcp.Tool{
		Meta: securitySchemes("read", "write"), Name: "correct_entry", Title: "Correct a Nōmiso entry",
		Description: t.mode.Correct, InputSchema: correct,
		Annotations: &mcp.ToolAnnotations{Title: "Correct a Nōmiso entry", ReadOnlyHint: false,
			DestructiveHint: boolPtr(true), IdempotentHint: true, OpenWorldHint: boolPtr(false)},
	}, t.correct)
	// prepare_meeting reads and writes nothing (PRD 8: a read tool), and
	// calling it twice gives the same brief while nothing is shared between.
	mcp.AddTool(s, &mcp.Tool{
		Meta: securitySchemes("read"), Name: "prepare_meeting", Title: "Prepare the Nōmiso meeting brief",
		Description: t.mode.Meeting, InputSchema: meeting,
		Annotations: &mcp.ToolAnnotations{Title: "Prepare the Nōmiso meeting brief", ReadOnlyHint: true,
			DestructiveHint: boolPtr(false), IdempotentHint: true, OpenWorldHint: boolPtr(false)},
	}, t.meeting)
	// get_team_context reads and writes nothing (PRD 8: a read tool, all four
	// annotations as the read tools have them); calling it twice gives the
	// same answer while nothing is shared between.
	mcp.AddTool(s, &mcp.Tool{
		Meta: securitySchemes("read"), Name: "get_team_context", Title: "See what the Nōmiso team is working on",
		Description: t.mode.Team, InputSchema: team,
		Annotations: &mcp.ToolAnnotations{Title: "See what the Nōmiso team is working on", ReadOnlyHint: true,
			DestructiveHint: boolPtr(false), IdempotentHint: true, OpenWorldHint: boolPtr(false)},
	}, t.team)
	return nil
}

// errNoGrant is a request that reached a tool without a verified token. The
// HTTP handler makes that impossible; this is the guard if it ever is not.
var errNoGrant = errors.New("not signed in to Nōmiso; reconnect the connector")

// grantOf returns the verified token's grant (see bridge in http.go).
func grantOf(req *mcp.CallToolRequest) (oauth.Grant, error) {
	if req == nil || req.Extra == nil || req.Extra.TokenInfo == nil {
		return oauth.Grant{}, errNoGrant
	}
	g, ok := req.Extra.TokenInfo.Extra[grantKey].(oauth.Grant)
	if !ok || g.Person.ID == 0 {
		return oauth.Grant{}, errNoGrant
	}
	return g, nil
}

// scopeError is a tool error for a token without the scope a tool needs.
// Its _meta carries a WWW-Authenticate challenge, which ChatGPT uses to ask
// the person to connect again with more access
// (developers.openai.com/plugins/build/auth, checked 10 Dec 2026: an array
// of challenge strings, each with error and error_description).
func (t *tools) scopeError(need string) *mcp.CallToolResult {
	msg := "This Nōmiso connection was granted " + map[string]string{"write": "read", "read": "write"}[need] +
		" access only; " + need + " access is needed. Disconnect and connect Nōmiso again, allowing " + need + "."
	challenge := fmt.Sprintf(`Bearer error="insufficient_scope", scope="read write", resource_metadata=%q, error_description=%q`,
		t.resourceMetadataURL, "this tool needs the "+need+" scope")
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: msg}},
		Meta:    mcp.Meta{"mcp/www_authenticate": []string{challenge}},
	}
}

// failed logs an unexpected error and returns one the assistant can show.
func (t *tools) failed(what string, err error) error {
	t.logf("mcp: %s: %v", what, err)
	return fmt.Errorf("Nōmiso could not %s just now; try again in a minute", what)
}

func (t *tools) sync(ctx context.Context, req *mcp.CallToolRequest, in SyncInput) (*mcp.CallToolResult, SyncOutput, error) {
	g, err := grantOf(req)
	if err != nil {
		return nil, SyncOutput{}, err
	}
	if !g.CanWrite() {
		return t.scopeError("write"), SyncOutput{}, nil
	}
	share, consent, err := t.shareOf(in.Share)
	if err != nil {
		return nil, SyncOutput{}, err
	}
	entries, err := checkEntries(in.Entries)
	if err != nil {
		return nil, SyncOutput{}, err
	}
	sourceRef := entrycheck.SourceRef(in.SourceRef)
	convKey, err := entrycheck.ConversationKey(in.ConversationKey)
	if err != nil {
		return nil, SyncOutput{}, err
	}
	for name, v := range map[string]string{"source_ref": sourceRef, "conversation_key": convKey} {
		if err := entrycheck.Credentials(name, v); err != nil {
			return nil, SyncOutput{}, err
		}
	}
	source, err := t.sourceOf(ctx, g, req.Extra.Header.Get("User-Agent"))
	if err != nil {
		return nil, SyncOutput{}, t.failed("save", err)
	}
	res, err := t.store.SaveCapture(ctx, store.NewCapture{
		PersonID: g.Person.ID, Via: "mcp", Source: source, SourceRef: sourceRef, Consent: consent, Share: share,
		IdempotencyKey: idempotencyKey(g.Person.ID, share, sourceRef, convKey, entries), ConversationKey: convKey,
		Entries: entries, DedupeKey: dedupeKey,
	})
	if err != nil {
		return nil, SyncOutput{}, t.failed("save", err)
	}
	out := syncOutput(g.Person.Name, share, res)
	t.suggest(ctx, &out, in.Entries)
	return nil, out, nil
}

// suggest adds to each shared entry the thread it is in or provisionally
// matched to, and up to maxRelated related entries by teammates (PRD 8), so
// the assistant can mention them at once. It needs no model
// (store.Suggest). A failure leaves them out; the save stands.
func (t *tools) suggest(ctx context.Context, out *SyncOutput, in []EntryInput) {
	provisional, shared := false, false
	for i := range out.Entries {
		se := &out.Entries[i]
		if se.Status != store.StatusShared {
			continue
		}
		shared = true
		hint := ""
		if i < len(in) {
			hint = in[i].ThreadHint
		}
		sg, err := t.store.Suggest(ctx, se.ID, hint, maxRelated)
		if err != nil {
			t.logf("mcp: suggest for entry %d: %v", se.ID, err)
			continue
		}
		if sg.Thread != nil {
			se.Thread = &ThreadRef{ID: sg.Thread.ID, Title: sg.Thread.Title, Provisional: sg.Provisional}
			provisional = provisional || sg.Provisional
		}
		for _, m := range sg.Related {
			se.Related = append(se.Related, RelatedEntry{ID: m.ID, Author: m.Author, Kind: m.Kind, Title: m.Title})
		}
	}
	behind := ""
	if shared {
		behind = t.behind(ctx)
	}
	switch {
	case behind != "":
		if provisional {
			out.Note += " A thread marked provisional is a first guess."
		}
		out.Note += " " + behind
	case provisional:
		out.Note += " A thread marked provisional is a first guess: Nōmiso files each entry in a thread within a minute."
	}
}

// behind says that filing is behind, or "" when it is not: shared entries
// have waited for job place longer than store.PlacementBehind. A failure to
// read it is logged and treated as not behind.
func (t *tools) behind(ctx context.Context) string {
	now := t.now()
	b, err := t.store.PlacementBacklog(ctx, now)
	if err != nil {
		t.logf("mcp: placement backlog: %v", err)
		return ""
	}
	if b.Waiting == 0 || now.Sub(b.OldestWaiting) <= store.PlacementBehind {
		return ""
	}
	return fmt.Sprintf("Filing is behind: %d shared %s waiting for a thread, the oldest since %s %s time "+
		"(the team's daily or monthly model budget may be used up, or the model is failing and being retried). "+
		"Waiting entries are searchable now and are filed when Nōmiso can.",
		b.Waiting, plural(b.Waiting, "entry is", "entries are"), b.OldestWaiting.In(t.zone).Format("2 Jan 15:04"), t.zone)
}

// shareOf reads the share argument for the mode: whether the entries are
// shared now, and the capture's consent (PRD 10.1). In ModeAsk every save
// follows a yes or "nomiso sync", so it is explicit and shared; a draft is
// refused rather than shared, because a draft means nobody asked.
func (t *tools) shareOf(share string) (bool, string, error) {
	share = strings.TrimSpace(share)
	if !t.mode.Drafts() {
		switch share {
		case "", "now":
			return true, store.ConsentExplicit, nil
		case "draft":
			return false, "", errors.New(`this Nōmiso server keeps no drafts, so nothing was saved. ` +
				`Ask the user "Share this chat with Nōmiso? (yes / no)" and save only after yes; everything saved is shared with the team at once`)
		}
		return false, "", errors.New(`leave share out: everything saved is shared with the team at once, ` +
			`so save only after the user said yes to sharing this chat or typed "nomiso sync". Nothing was saved`)
	}
	switch share {
	case "now":
		return true, store.ConsentExplicit, nil
	case "draft":
		return false, store.ConsentNone, nil
	}
	return false, "", errors.New(`share must be "now" (the user asked for this sync) or "draft"; nothing was saved`)
}

// checkEntries validates and trims the submitted entries with
// entrycheck.CheckAll (PRD sections 6, 8 and 10.3). Any problem refuses the
// whole call, naming the entry. The thread hint is checked for credentials
// and kept: the store queues job place with it when the entry is shared
// (PR 15). relates_to is not used before links exist (PR 15), so its values
// are not checked: an unused field must not cost the user the save.
func checkEntries(in []EntryInput) ([]store.NewEntry, error) {
	entries := make([]store.NewEntry, len(in))
	for i, e := range in {
		entries[i] = store.NewEntry{Kind: e.Kind, Evidence: e.Evidence, Title: e.Title, Body: e.Body, Detail: e.Detail,
			ThreadHint: e.ThreadHint}
	}
	return entrycheck.CheckAll(entries)
}

// cut and dedupeKey are entrycheck's. dedupeKey must not change: see
// entrycheck.DedupeKey (withdrawn tombstones hold a hash of it).
var (
	cut       = entrycheck.Cut
	dedupeKey = entrycheck.DedupeKey
)

// idempotencyKey identifies one sync request, so a repeat (a retry after a
// timeout) returns the original result instead of saving again (PRD 8: "a
// key derived from person, source_ref and entry content"). It also covers
// whether the entries are shared and the conversation key, since a request
// that differs in those is not a repeat.
func idempotencyKey(personID int64, share bool, sourceRef, convKey string, entries []store.NewEntry) string {
	b, _ := json.Marshal(struct {
		Person    int64
		Share     bool
		SourceRef string
		ConvKey   string
		Entries   []store.NewEntry
	}{personID, share, sourceRef, convKey, entries})
	sum := sha256.Sum256(b)
	return "mcp:" + hex.EncodeToString(sum[:])
}

func syncOutput(author string, share bool, res store.CaptureResult) SyncOutput {
	out := SyncOutput{Author: author, Entries: make([]SyncedEntry, 0, len(res.Entries)), Repeated: res.Repeated}
	saved, dups, withdrawn, sharedNow := 0, 0, 0, 0
	for _, e := range res.Entries {
		w := e.Status == store.StatusWithdrawn
		out.Entries = append(out.Entries, SyncedEntry{ID: e.ID, Status: e.Status, Kind: e.Kind, Title: e.Title,
			AlreadySaved: e.Duplicate, Withdrawn: w, SharedNow: e.SharedNow, ProposedDecision: e.Kind == "decision" && !w})
		switch {
		case w:
			withdrawn++
		case e.SharedNow:
			sharedNow++
		case e.Duplicate:
			dups++
		default:
			saved++
		}
	}
	switch {
	case res.Repeated:
		out.Note = "This exact request was already received; nothing new was saved. The entries are as listed."
	case share:
		out.Note = fmt.Sprintf("Saved %d entries for %s, shared with the team now.", saved, author)
	default:
		out.Note = fmt.Sprintf("Saved %d entries for %s as drafts, which only %s can see.", saved, author, author)
	}
	if sharedNow > 0 && !res.Repeated {
		out.Note += fmt.Sprintf(" %d were saved earlier from this chat as drafts and are now shared with the team.", sharedNow)
	}
	if dups > 0 && !res.Repeated {
		out.Note += fmt.Sprintf(" %d were already saved from this chat and were not saved again.", dups)
	}
	// A replay answers from the first call's result, whatever has happened
	// since; an entry withdrawn since is said to be withdrawn, in the same
	// words, so the assistant never reads it as saved.
	if withdrawn > 0 {
		out.Note += fmt.Sprintf(" %d were withdrawn earlier and were not saved again: a withdrawn entry stays withdrawn.", withdrawn)
	}
	return out
}

func (t *tools) search(ctx context.Context, req *mcp.CallToolRequest, in SearchInput) (*mcp.CallToolResult, SearchOutput, error) {
	g, err := grantOf(req)
	if err != nil {
		return nil, SearchOutput{}, err
	}
	if !g.Has("read") {
		return t.scopeError("read"), SearchOutput{}, nil
	}
	q := store.SearchQuery{ReaderID: g.Person.ID, Text: in.Query, Kind: strings.TrimSpace(in.Kind),
		Only: strings.TrimSpace(in.Only), ThreadID: in.ThreadID, Limit: in.Limit, RecentFrom: t.now().Add(-7 * 24 * time.Hour)}
	switch {
	case q.Limit <= 0:
		q.Limit = defaultLimit
	case q.Limit > maxLimit:
		q.Limit = maxLimit
	}
	if q.Kind != "" && !slices.Contains(entrycheck.Kinds, q.Kind) {
		return nil, SearchOutput{}, fmt.Errorf("kind %q is not one of %s", q.Kind, strings.Join(entrycheck.Kinds, ", "))
	}
	if q.Only != "" && !slices.Contains(store.OnlyFilters(), q.Only) {
		return nil, SearchOutput{}, fmt.Errorf("only %q is not one of %s", q.Only, strings.Join(store.OnlyFilters(), ", "))
	}
	if since := strings.TrimSpace(in.Since); since != "" {
		if q.Since, err = parseSince(since, t.zone); err != nil {
			return nil, SearchOutput{}, err
		}
	}
	person := strings.TrimSpace(in.Person)
	if person == "" {
		person = strings.TrimSpace(in.Author)
	}
	if person != "" {
		p, err := t.store.PersonByName(ctx, person)
		if errors.Is(err, store.ErrNotFound) {
			return nil, SearchOutput{}, t.unknownPerson(ctx, person)
		}
		if err != nil {
			return nil, SearchOutput{}, t.failed("search", err)
		}
		q.AuthorID = p.ID
	}
	hits, err := t.store.SearchHybrid(ctx, q, t.queryVector(ctx, q.Text))
	if err != nil {
		return nil, SearchOutput{}, t.failed("search", err)
	}
	// Private: who searched and how many results, never the words. A search
	// is not team-visible activity (it may come from a chat whose user
	// later says no to sharing).
	if err := t.store.Audit(ctx, g.Person.ID, "mcp", "entry.search", fmt.Sprintf("%d results", len(hits))); err != nil {
		return nil, SearchOutput{}, t.failed("search", err)
	}
	out := SearchOutput{Results: make([]SearchResult, 0, len(hits))}
	for _, h := range hits {
		r := SearchResult{ID: h.ID, Author: h.Author, Date: h.Date, Kind: h.Kind, Evidence: h.Evidence, Status: h.Status,
			Title: h.Title, Body: h.Body, Match: h.Snippet, Resolved: h.Resolved,
			ProposedDecision: h.Kind == "decision" && !h.Confirmed, SupersededBy: h.SupersededBy}
		r.Detail = cut(h.Detail, searchDetail)
		r.DetailTruncated = r.Detail != h.Detail
		if h.ThreadID != 0 {
			r.Thread = &ThreadRef{ID: h.ThreadID, Title: h.ThreadTitle}
		}
		out.Results = append(out.Results, r)
	}
	switch {
	case len(hits) == 0:
		out.Note = "No matching entries."
	case store.FTSQuery(in.Query) == "":
		out.Note = "Newest first."
	}
	return nil, out, nil
}

// SearchEmbedTimeout bounds embedding a search query. Past it, or on any
// embedding error, search is FTS5 only.
const SearchEmbedTimeout = 3 * time.Second

// queryVector embeds a search query with hybrid retrieval on, else returns
// none, which makes SearchHybrid exactly Search. The query text goes to the
// embedding provider (docs/retrieval-benchmark.md, data disclosure); a
// query with no searchable words is not sent. The log line never holds it.
func (t *tools) queryVector(ctx context.Context, text string) store.QueryVector {
	if t.embedder == nil || store.FTSQuery(text) == "" {
		return store.QueryVector{}
	}
	ctx, cancel := context.WithTimeout(ctx, SearchEmbedTimeout)
	defer cancel()
	vecs, _, err := t.embedder.Embed(ctx, []string{text})
	if err != nil {
		t.logf("search: embedding the query failed, FTS5 only: %v", err)
		return store.QueryVector{}
	}
	return store.QueryVector{Model: t.embedder.Model(), Version: embed.Version, Vec: vecs[0]}
}

// parseSince reads a date (YYYY-MM-DD, midnight in the team's zone) or an
// RFC 3339 time.
func parseSince(s string, zone *time.Location) (time.Time, error) {
	if t, err := time.ParseInLocation("2006-01-02", s, zone); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("since %q is not a date like 2026-12-09", s)
}

// unknownPerson names the team, so the assistant can retry with a real name.
func (t *tools) unknownPerson(ctx context.Context, name string) error {
	people, err := t.store.People(ctx)
	if err != nil {
		return t.failed("search", err)
	}
	names := make([]string, 0, len(people))
	for _, p := range people {
		names = append(names, p.Name)
	}
	return fmt.Errorf("no teammate is called %q; the team is: %s", name, strings.Join(names, ", "))
}

func (t *tools) delete(ctx context.Context, req *mcp.CallToolRequest, in DeleteInput) (*mcp.CallToolResult, DeleteOutput, error) {
	g, err := grantOf(req)
	if err != nil {
		return nil, DeleteOutput{}, err
	}
	if !g.CanWrite() {
		return t.scopeError("write"), DeleteOutput{}, nil
	}
	w, err := t.store.Withdraw(ctx, g.Person.ID, in.EntryID, "mcp")
	if errors.Is(err, store.ErrNotFound) {
		return nil, DeleteOutput{}, fmt.Errorf("entry %d is not one of %s's entries; only your own entries can be withdrawn", in.EntryID, g.Person.Name)
	}
	if err != nil {
		return nil, DeleteOutput{}, t.failed("withdraw the entry", err)
	}
	out := DeleteOutput{ID: in.EntryID, Status: store.StatusWithdrawn, NoLongerSuperseded: w.Unsuperseded,
		Note: fmt.Sprintf("Entry %d is withdrawn: its text is gone, it no longer appears in search, and the team's summaries, "+
			"links, insights and stored digests no longer show it.", in.EntryID)}
	if !w.Changed {
		out.Note = fmt.Sprintf("Entry %d was already withdrawn.", in.EntryID)
	}
	if len(w.Unsuperseded) > 0 {
		out.Note += fmt.Sprintf(" It had replaced entry %s, which is no longer marked as replaced and reads as current again; "+
			"withdraw that one too if the user wants it gone.", joinIDs(w.Unsuperseded))
	}
	if len(w.EmailedDigests) == 0 {
		return nil, out, nil
	}
	for _, d := range w.EmailedDigests {
		out.EmailedIn = append(out.EmailedIn, jobs.DigestName(d, t.zone))
	}
	out.Note += " It was in " + strings.Join(out.EmailedIn, ", ") + ", emailed to the team before Nōmiso stopped sending email; " +
		"emails cannot be recalled. Nōmiso no longer sends correction notices: if it matters, the user can tell the team directly."
	if in.SendCorrectionNotice {
		out.CorrectionNotice = "not_sent"
	}
	return nil, out, nil
}

// joinIDs writes ids as "#3" or "#3, #7".
func joinIDs(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = "#" + strconv.FormatInt(id, 10)
	}
	return strings.Join(parts, ", ")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
