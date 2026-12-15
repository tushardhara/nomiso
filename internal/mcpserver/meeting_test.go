package mcpserver

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tushardhara/nomiso/internal/jobs"
	"github.com/tushardhara/nomiso/internal/store"
)

// prepare_meeting returns the template brief built now, since the previous
// meeting or for the days asked for: shared entries only (never a draft,
// the caller's own included, never a withdrawn entry), and it writes
// nothing, not even an audit row. Unknown arguments are ignored. A brief
// emailed before the upgrade is never returned as if new.
func TestPrepareMeeting(t *testing.T) {
	loc, err := time.LoadLocation(jobs.TeamZone)
	if err != nil {
		t.Fatal(err)
	}
	ms, err := jobs.ParseMeetings("thu 10:00")
	if err != nil {
		t.Fatal(err)
	}
	e := newEnvWith(t, ModeAsked, func(c *Config) { c.Zone, c.Meetings = loc, ms })
	ctx := context.Background()
	ada := e.session(e.connect("ada", "read write"), "")
	bo := e.session(e.connect("bo", "read write"), "")
	cy := e.session(e.connect("cy", "read write"), "")
	reader := e.session(e.connect("bo", "read"), "")
	sync := func(cs *mcp.ClientSession, title, share string) int64 {
		t.Helper()
		e.advance(time.Minute)
		out := ok[SyncOutput](t, cs, "sync_research", with(syncArgs(entry("finding", "observation", title, title+" body.")), "share", share))
		return out.Entries[0].ID
	}
	quota := sync(ada, "iOS quota is 1 GB", "now")
	sync(ada, "ADA-OWN-DRAFT", "draft")
	sync(bo, "BO-DRAFT", "draft")
	gone := sync(cy, "CY-WITHDRAWN", "now")
	ok[DeleteOutput](t, cy, "delete_entry", map[string]any{"entry_id": gone})

	writes := func() int {
		return e.count(`SELECT (SELECT COUNT(*) FROM digests) + (SELECT COUNT(*) FROM audit) + (SELECT COUNT(*) FROM llm_usage)`)
	}
	before := writes()
	quotaLine := fmt.Sprintf("[#%d] Finding (observation): iOS quota is 1 GB", quota)
	for _, cs := range []*mcp.ClientSession{ada, reader} {
		out := ok[MeetingOutput](t, cs, "prepare_meeting", map[string]any{"author": "bo"})
		if out.Source != meetingBuiltNow || out.Synthesis != "template" || !slices.Equal(out.EntryIDs, []int64{quota}) ||
			out.Meeting != "2026-12-10T10:00:00+05:30" || out.Since != jobs.BriefSinceMeeting || out.Truncated != nil ||
			out.PeriodStart != "2026-12-03T10:00:00+05:30" || !strings.Contains(out.Brief, quotaLine) ||
			!strings.Contains(out.Note, "since the previous meeting") || !strings.Contains(out.Note, "summarise it for the user") {
			t.Fatalf("between meetings = %+v", out)
		}
		for _, bad := range []string{"ADA-OWN-DRAFT", "BO-DRAFT", "CY-WITHDRAWN", "@example.com"} {
			if strings.Contains(out.Brief, bad) {
				t.Errorf("brief contains %q", bad)
			}
		}
	}
	if after := writes(); after != before {
		t.Fatalf("prepare_meeting wrote %d rows", after-before)
	}

	// days: the period asked for instead, bounded.
	out := ok[MeetingOutput](t, ada, "prepare_meeting", map[string]any{"days": 400})
	if out.Since != jobs.BriefSinceDays || !strings.Contains(out.Note, "last 31 days") || !strings.Contains(out.Note, "At most 31 days") ||
		!slices.Equal(out.EntryIDs, []int64{quota}) {
		t.Fatalf("400 days = %+v", out)
	}

	// A brief emailed before the upgrade is history: during its meeting
	// prepare_meeting still builds the brief now.
	due := time.Date(2026, 12, 10, 4, 0, 0, 0, time.UTC)
	e.mu.Lock()
	e.now = due
	e.mu.Unlock()
	old, _, err := e.st.CreateDigest(ctx, store.NewDigest{Kind: store.DigestMeeting, End: due, FirstPeriod: 7 * 24 * time.Hour,
		Synthesis: jobs.DigestSynthesis, Render: func(store.DigestInput) (string, error) { return "The brief emailed before the upgrade.", nil }})
	if err != nil {
		t.Fatal(err)
	}
	e.advance(time.Hour)
	ada = e.session(e.connect("ada", "read write"), "") // the first token has expired
	out = ok[MeetingOutput](t, ada, "prepare_meeting", map[string]any{})
	if out.Source != meetingBuiltNow || out.Brief == old.BodyMD || out.Meeting != "2026-12-10T10:00:00+05:30" ||
		out.PeriodStart != "2026-12-03T10:00:00+05:30" || !slices.Equal(out.EntryIDs, []int64{quota}) ||
		!strings.Contains(out.Brief, quotaLine) || !strings.Contains(out.Brief, "Meeting now") {
		t.Fatalf("during the meeting = %+v", out)
	}
}
