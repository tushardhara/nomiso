package mcpserver

import (
	"context"
	"fmt"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tushardhara/nomiso/internal/jobs"
)

// MeetingInput is the prepare_meeting argument object. It has no fields
// (PRD section 8: the brief "for the period since the last meeting"); any
// argument is ignored like any other unknown one.
type MeetingInput struct{}

// MeetingOutput is the prepare_meeting result.
type MeetingOutput struct {
	// Brief is the meeting brief in Markdown, every point citing entries like
	// [#412].
	Brief string `json:"brief"`
	// Source is "emailed": the brief sent to the team before the meeting now
	// on, as sent; or "built_now": a plain list built for this call from
	// what is shared now, stored nowhere.
	Source string `json:"source"`
	// Synthesis is "llm" for a brief the LLM wrote, "template" for a plain
	// list.
	Synthesis   string  `json:"synthesis"`
	PeriodStart string  `json:"period_start"` // RFC 3339, the team's zone
	PeriodEnd   string  `json:"period_end"`
	Meeting     string  `json:"meeting,omitempty"` // the meeting it is for, if one is known
	EntryIDs    []int64 `json:"entry_ids"`         // every entry it shows or cites
	Note        string  `json:"note"`
}

// Sources of a prepare_meeting result.
const (
	meetingEmailed  = "emailed"
	meetingBuiltNow = "built_now"
)

func meetingSchema() (*jsonschema.Schema, error) {
	s, err := jsonschema.For[MeetingInput](nil)
	if err != nil {
		return nil, fmt.Errorf("mcpserver: prepare_meeting schema: %w", err)
	}
	loosen(s)
	return s, nil
}

// meeting is prepare_meeting (PRD 8 and 14), read scope. It returns the brief
// emailed for the meeting now on, unless it cites an entry withdrawn since;
// otherwise the template brief since the previous brief, built for this
// call (jobs.PrepareMeeting). It makes no LLM call: a tool call must answer
// in seconds, a written brief takes a minute or more and spends tokens from
// the day's cap on every call, and the assistant calling the tool is itself
// a model that can summarise the cited list for the user. It writes nothing,
// so the emailed brief still covers everything since the previous one. The
// brief holds shared entries only: never a draft, the caller's own included,
// and never a withdrawn entry.
func (t *tools) meeting(ctx context.Context, req *mcp.CallToolRequest, _ MeetingInput) (*mcp.CallToolResult, MeetingOutput, error) {
	g, err := grantOf(req)
	if err != nil {
		return nil, MeetingOutput{}, err
	}
	if !g.Has("read") {
		return t.scopeError("read"), MeetingOutput{}, nil
	}
	pb, err := jobs.PrepareMeeting(ctx, t.store, t.meetings, t.zone, t.now())
	if err != nil {
		return nil, MeetingOutput{}, t.failed("prepare the meeting brief", err)
	}
	out := MeetingOutput{Brief: pb.Body, Synthesis: pb.Synthesis, PeriodStart: t.rfc3339(pb.PeriodStart),
		PeriodEnd: t.rfc3339(pb.PeriodEnd), EntryIDs: pb.EntryIDs}
	if out.EntryIDs == nil {
		out.EntryIDs = []int64{}
	}
	if !pb.Meeting.IsZero() {
		out.Meeting = t.rfc3339(pb.Meeting)
	}
	const ids = ` Each [#n] is a Nōmiso entry id; search_brain and get_thread show the entries in full. ` +
		`Contradictions, duplicates and insights in it are proposals until someone confirms them.`
	const summarise = ` It is a plain list, not a summary: summarise it for the user, most important first, keeping the [#n] ids.`
	switch {
	case pb.Stored:
		out.Source = meetingEmailed
		out.Note = "This is the brief emailed to the team before this meeting, as sent." + ids
		if pb.Synthesis != jobs.DigestSynthesisLLM {
			out.Note += summarise
		}
	case pb.Rebuilt:
		out.Source = meetingBuiltNow
		out.Note = "The brief emailed before this meeting cited an entry that has been withdrawn since, " +
			"so this was built again for its period without it." + ids + summarise
	default:
		out.Source = meetingBuiltNow
		out.Note = "No brief has been emailed for a meeting now, so this was built just now from what the team shared " +
			"since the previous brief." + ids + summarise
	}
	return nil, out, nil
}

func (t *tools) rfc3339(at time.Time) string { return at.In(t.zone).Format(time.RFC3339) }
