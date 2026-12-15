package mcpserver

import (
	"context"
	"fmt"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tushardhara/nomiso/internal/jobs"
)

// MeetingInput is the prepare_meeting argument object. Any other argument
// is ignored like any other unknown one.
type MeetingInput struct {
	// Days asks for the period of that many days before now instead of the
	// default (since the previous configured meeting, else 7 days). Zero or
	// less is the default; more than jobs.MaxBriefDays is that many.
	Days int `json:"days,omitempty" jsonschema:"optional: cover this many days back from now (1 to 31) instead of the period since the previous meeting"`
}

// MeetingOutput is the prepare_meeting result.
type MeetingOutput struct {
	// Brief is the meeting brief in Markdown, every point citing entries like
	// [#412].
	Brief string `json:"brief"`
	// Source is "built_now": a plain list built for this call from what is
	// shared now, stored nowhere. (Briefs were once also emailed; the field
	// stays for clients that read it.)
	Source string `json:"source"`
	// Synthesis is "template": a plain list, no LLM call.
	Synthesis   string `json:"synthesis"`
	PeriodStart string `json:"period_start"` // RFC 3339, the team's zone
	PeriodEnd   string `json:"period_end"`
	// Since is how the period was chosen: "previous_meeting", "days" or
	// "default" (7 days).
	Since   string `json:"since"`
	Meeting string `json:"meeting,omitempty"` // the meeting it is for, if one is configured
	// Truncated names what the brief left out to stay readable: "entries"
	// (the period starts later than asked), "threads", "links", "insights".
	Truncated []string `json:"truncated,omitempty"`
	EntryIDs  []int64  `json:"entry_ids"` // every entry it shows or cites
	Note      string   `json:"note"`
}

const meetingBuiltNow = "built_now"

func meetingSchema() (*jsonschema.Schema, error) {
	s, err := jsonschema.For[MeetingInput](nil)
	if err != nil {
		return nil, fmt.Errorf("mcpserver: prepare_meeting schema: %w", err)
	}
	loosen(s)
	return s, nil
}

// meeting is prepare_meeting (open-source PRD section 4), read scope: the
// template brief of what the team shared since the previous configured
// meeting, or the days asked for (jobs.PrepareMeeting). It makes no LLM
// call: the assistant calling the tool is itself a model that can summarise
// the cited list for its user. It writes nothing. The brief holds shared
// entries only: never a draft, the caller's own included, and never a
// withdrawn entry.
func (t *tools) meeting(ctx context.Context, req *mcp.CallToolRequest, in MeetingInput) (*mcp.CallToolResult, MeetingOutput, error) {
	g, err := grantOf(req)
	if err != nil {
		return nil, MeetingOutput{}, err
	}
	if !g.Has("read") {
		return t.scopeError("read"), MeetingOutput{}, nil
	}
	pb, err := jobs.PrepareMeeting(ctx, t.store, t.meetings, t.zone, t.now(), in.Days)
	if err != nil {
		return nil, MeetingOutput{}, t.failed("prepare the meeting brief", err)
	}
	out := MeetingOutput{Brief: pb.Body, Source: meetingBuiltNow, Synthesis: pb.Synthesis, Since: pb.Since,
		PeriodStart: t.rfc3339(pb.PeriodStart), PeriodEnd: t.rfc3339(pb.PeriodEnd), Truncated: pb.Truncated, EntryIDs: pb.EntryIDs}
	if out.EntryIDs == nil {
		out.EntryIDs = []int64{}
	}
	if !pb.Meeting.IsZero() {
		out.Meeting = t.rfc3339(pb.Meeting)
	}
	switch pb.Since {
	case jobs.BriefSinceMeeting:
		out.Note = "Built just now from what the team shared since the previous meeting."
	default:
		out.Note = fmt.Sprintf("Built just now from what the team shared in the last %d days.", pb.Days)
	}
	if in.Days > jobs.MaxBriefDays {
		out.Note += fmt.Sprintf(" At most %d days can be asked for.", jobs.MaxBriefDays)
	}
	if len(pb.Truncated) > 0 {
		out.Note += " Some of it was left out to keep it readable (see truncated); ask for fewer days, or use search_brain, for the rest."
	}
	out.Note += ` Each [#n] is a Nōmiso entry id; search_brain and get_thread show the entries in full. ` +
		`Contradictions, duplicates and insights in it are proposals until someone confirms them. ` +
		`It is a plain list, not a summary: summarise it for the user, most important first, keeping the [#n] ids.`
	return nil, out, nil
}

func (t *tools) rfc3339(at time.Time) string { return at.In(t.zone).Format(time.RFC3339) }
