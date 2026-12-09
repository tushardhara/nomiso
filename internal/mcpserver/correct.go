package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tushardhara/nomiso/internal/entrycheck"
	"github.com/tushardhara/nomiso/internal/store"
)

// CorrectInput is the correct_entry argument object (PRD section 8). Each
// field is a pointer so that a field left out stays as it is, while an
// empty detail removes the detail. Author and status are not correctable:
// an "author" argument is ignored like any unknown one, and withdrawal is
// delete_entry.
type CorrectInput struct {
	EntryID int64 `json:"entry_id" jsonschema:"id of the user's own entry to correct"`
	// Mode is PRD 8's choice: "edit" in place (a typo, a clarification),
	// or "supersede": a new entry replaces it (the finding changed).
	Mode     string  `json:"mode,omitempty" jsonschema:"optional: edit (the default) fixes the entry in place; supersede saves the corrected entry as a new one that replaces it, keeping the old one as history"`
	Title    *string `json:"title,omitempty" jsonschema:"optional: the corrected title, at most 140 characters"`
	Body     *string `json:"body,omitempty" jsonschema:"optional: the corrected body, at most 1500 characters"`
	Detail   *string `json:"detail,omitempty" jsonschema:"optional: the corrected detail, at most 8000 characters; an empty string removes it"`
	Kind     *string `json:"kind,omitempty" jsonschema:"optional: the corrected kind"`
	Evidence *string `json:"evidence,omitempty" jsonschema:"optional: the corrected evidence"`
}

// CorrectOutput is the correct_entry result.
type CorrectOutput struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
	// Changed names the fields that changed; empty when the entry already
	// read like that.
	Changed []string `json:"changed"`
	// SupersededBy is the new entry that replaces this one (mode
	// supersede). ProposedDecision is about it then.
	SupersededBy     int64      `json:"superseded_by,omitempty"`
	ProposedDecision bool       `json:"proposed_decision,omitempty"`
	Thread           *ThreadRef `json:"thread,omitempty"`
	Note             string     `json:"note"`
}

func correctSchema() (*jsonschema.Schema, error) {
	s, err := jsonschema.For[CorrectInput](nil)
	if err != nil {
		return nil, fmt.Errorf("mcpserver: correct_entry schema: %w", err)
	}
	loosen(s)
	// The SDK types a pointer as string or null; null means left out.
	s.Properties["mode"].Enum = enum([]string{"edit", "supersede"})
	s.Properties["kind"].Enum = append(enum(entrycheck.Kinds), nil)
	s.Properties["evidence"].Enum = append(enum(entrycheck.Evidences), nil)
	s.Properties["title"].MaxLength = intPtr(entrycheck.MaxTitle)
	s.Properties["body"].MaxLength = intPtr(entrycheck.MaxBody)
	s.Properties["detail"].MaxLength = intPtr(entrycheck.MaxDetail)
	return s, nil
}

func (t *tools) correct(ctx context.Context, req *mcp.CallToolRequest, in CorrectInput) (*mcp.CallToolResult, CorrectOutput, error) {
	g, err := grantOf(req)
	if err != nil {
		return nil, CorrectOutput{}, err
	}
	if !g.CanWrite() {
		return t.scopeError("write"), CorrectOutput{}, nil
	}
	if in.Title == nil && in.Body == nil && in.Detail == nil && in.Kind == nil && in.Evidence == nil {
		return nil, CorrectOutput{}, errors.New("send the fields to correct (title, body, detail, kind or evidence) with entry_id; nothing was changed")
	}
	mode := strings.TrimSpace(in.Mode)
	if mode != "" && mode != "edit" && mode != "supersede" {
		return nil, CorrectOutput{}, fmt.Errorf(`mode %q is not "edit" or "supersede"; nothing was changed`, mode)
	}
	res, err := t.store.CorrectEntry(ctx, store.Correction{PersonID: g.Person.ID, EntryID: in.EntryID, Via: "mcp",
		Kind: in.Kind, Evidence: in.Evidence, Title: in.Title, Body: in.Body, Detail: in.Detail, Supersede: mode == "supersede",
		Check: func(e store.NewEntry) (store.NewEntry, error) { return entrycheck.Check(e) }, DedupeKey: dedupeKey})
	var inv *store.InvalidEntryError
	var sup *store.SupersededError
	switch {
	case errors.Is(err, store.ErrNotFound):
		// Another person's entry answers exactly like one that does not
		// exist (PRD 9.2).
		return nil, CorrectOutput{}, fmt.Errorf("entry %d is not one of %s's entries; only your own entries can be corrected. Nothing was changed",
			in.EntryID, g.Person.Name)
	case errors.Is(err, store.ErrWithdrawn):
		return nil, CorrectOutput{}, fmt.Errorf("entry %d is withdrawn, and a withdrawn entry stays withdrawn; it cannot be corrected. Nothing was changed", in.EntryID)
	case errors.As(err, &sup):
		return nil, CorrectOutput{}, fmt.Errorf("entry %d was replaced by entry %d and is kept as history; correct entry %d instead. Nothing was changed",
			sup.EntryID, sup.By, sup.By)
	case errors.As(err, &inv):
		return nil, CorrectOutput{}, fmt.Errorf("the corrected entry was refused: %v. Nothing was changed", inv.Err)
	case err != nil:
		return nil, CorrectOutput{}, t.failed("correct the entry", err)
	}
	out := CorrectOutput{ID: res.ID, Status: res.Status, Changed: res.Changed, SupersededBy: res.NewID,
		ProposedDecision: res.Kind == "decision" && !res.Confirmed}
	if out.Changed == nil {
		out.Changed = []string{}
	}
	t.correctedThread(ctx, &out, res.ThreadID)
	out.Note = correctNote(res)
	return nil, out, nil
}

// correctedThread names the entry's thread; a failure leaves it out, the
// correction stands.
func (t *tools) correctedThread(ctx context.Context, out *CorrectOutput, threadID int64) {
	if threadID == 0 {
		return
	}
	th, err := t.store.Thread(ctx, threadID)
	if err != nil {
		t.logf("mcp: thread %d of a corrected entry: %v", threadID, err)
		return
	}
	out.Thread = &ThreadRef{ID: th.ID, Title: th.Title}
}

func correctNote(res store.CorrectResult) string {
	switch {
	case len(res.Changed) == 0 && res.NewID != 0:
		return fmt.Sprintf("Entry %d was already replaced by entry %d, which reads like that; nothing changed.", res.ID, res.NewID)
	case len(res.Changed) == 0:
		return fmt.Sprintf("Entry %d already reads like that; nothing changed.", res.ID)
	case res.NewID != 0:
		note := fmt.Sprintf("The corrected entry (%s changed) is saved as entry %d, shared with the team now. It replaces entry %d, "+
			"which is kept as history, marked as superseded by %d.", strings.Join(res.Changed, ", "), res.NewID, res.ID, res.NewID)
		if res.Kind == "decision" {
			note += " The new decision is a proposed decision until a founder confirms it."
		}
		if res.ThreadStale {
			note += " Its thread's understanding will be refreshed."
		}
		return note
	}
	note := fmt.Sprintf("Entry %d is corrected (%s). Its id stays the same, so references to it still work.", res.ID, strings.Join(res.Changed, ", "))
	if res.DraftEdited {
		note += " It is a draft, which nobody else has seen, so it was corrected in place rather than superseded."
	}
	if res.Unconfirmed {
		note += " It was a confirmed decision; it is a proposed decision again until a founder confirms it."
	}
	if res.ThreadStale {
		note += " Its thread's understanding will be refreshed."
	}
	return note
}
