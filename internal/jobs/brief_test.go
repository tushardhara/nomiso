package jobs

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/store"
)

// thu10 is a meeting: Thu 10 Dec 2026, 10:00 India time. Its brief is due
// at briefDue, 09:30.
var (
	thu10    = time.Date(2026, 12, 10, 4, 30, 0, 0, time.UTC)
	briefDue = thu10.Add(-MeetingBriefLead)
)

func TestParseMeetings(t *testing.T) {
	for in, want := range map[string]string{
		"":                             "",
		"  ":                           "",
		"mon 10:00":                    "mon 10:00",
		"Mon 10:00, THU 16:30":         "mon 10:00, thu 16:30",
		"monday 9:05,thursday 23:59 ":  "mon 09:05, thu 23:59",
		" sun 00:00 , sat 7:00":        "sun 00:00, sat 07:00",
		"wed 10:00,wed 16:00,fri 0:00": "wed 10:00, wed 16:00, fri 00:00",
	} {
		ms, err := ParseMeetings(in)
		if err != nil || ms.String() != want {
			t.Errorf("ParseMeetings(%q) = %q, %v; want %q", in, ms, err, want)
		}
	}
	if ms, _ := ParseMeetings(""); ms != nil {
		t.Errorf("empty config = %v, want no meetings", ms)
	}
	for _, in := range []string{"mon", "10:00", "mon 10:00,", "mon 24:00", "mon 10:60", "mon 10", "mon 10:0", "mond 10:00",
		"funday 10:00", "mon 10:00 thu 11:00", "mon 10:00, monday 10:00", "mon -1:00", "mon 1000"} {
		if ms, err := ParseMeetings(in); err == nil || !strings.Contains(err.Error(), EnvMeetings) {
			t.Errorf("ParseMeetings(%q) = %v, %v; want an error naming %s", in, ms, err, EnvMeetings)
		}
	}
}

// The next meeting, in India time, across midnight and the end of the week.
func TestMeetingsNext(t *testing.T) {
	loc := kolkata(t)
	ist := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, loc) }
	ms, err := ParseMeetings("thu 10:00, mon 00:15")
	if err != nil {
		t.Fatal(err)
	}
	if !ist(10, 9, 30).Equal(briefDue) {
		t.Fatalf("briefDue = %v", briefDue.In(loc))
	}
	// 10 Dec 2026 is a Thursday; 14 Dec a Monday.
	for _, c := range []struct{ now, want time.Time }{
		{ist(10, 9, 0), ist(10, 10, 0)},
		{ist(10, 10, 0), ist(10, 10, 0)}, // a meeting starting now is next
		{ist(10, 10, 1), ist(14, 0, 15)},
		{ist(14, 0, 16), ist(17, 10, 0)},
	} {
		if got, ok := ms.Next(c.now, loc); !ok || !got.Equal(c.want) {
			t.Errorf("Next(%v) = %v, %v; want %v", c.now, got.In(loc), ok, c.want)
		}
	}
	if _, ok := Meetings(nil).Next(ist(10, 9, 0), loc); ok {
		t.Error("no meetings has a next meeting")
	}
}

// week is a week of team work before the Thursday meeting: entries in two
// threads and none, a proposed decision, an open question, a contradiction
// proposed by the AI, a replaced finding, a blocked thread, an insight, and
// a draft and a withdrawn entry that must never appear.
type week struct {
	p                                          *people
	decision, wal, locks, question, safari     int64
	oldSafari, draft, gone, beforeBrief        int64
	storage, offline                           store.Thread
	insight                                    int64
	draftTitle, goneTitle, detailText, rawText string
}

func seedWeek(e *env) week {
	e.t.Helper()
	ctx := context.Background()
	w := week{p: addPeople(e, "ada", "bo", "cy"), draftTitle: "DRAFT-TITLE about writers", goneTitle: "WITHDRAWN-TITLE",
		detailText: "DETAIL-ONLY-TEXT", rawText: "PASTED-RAW-TEXT"}
	p := w.p
	at := func(d time.Duration) *time.Time { x := briefDue.Add(d); return &x }
	job := store.Actor{Via: "job"}
	var err error
	if w.storage, err = e.st.CreateThread(ctx, job, store.NewThread{Title: "Storage", Objective: "Pick the storage."}); err != nil {
		e.t.Fatal(err)
	}
	if w.offline, err = e.st.CreateThread(ctx, job, store.NewThread{Title: "Offline mode", Objective: "Work offline."}); err != nil {
		e.t.Fatal(err)
	}
	w.oldSafari = p.entry("cy", ent{evidence: "tested", title: "Safari stores 500 MB offline", created: *at(-10 * 24 * time.Hour),
		shared: at(-10 * 24 * time.Hour)})
	w.decision = p.entry("ada", ent{kind: "decision", title: "Store everything in one SQLite file",
		body: "One file, backed up by Litestream.", detail: w.detailText, created: *at(-30 * time.Hour), shared: at(-30 * time.Hour)})
	w.wal = p.entry("ada", ent{evidence: "tested", title: "WAL serves 1,200 reads a second", created: *at(-26 * time.Hour),
		shared: at(-26 * time.Hour)})
	w.locks = p.entry("bo", ent{evidence: "tested", title: "Lock errors at 50 writers", created: *at(-20 * time.Hour),
		shared: at(-20 * time.Hour)})
	w.question = p.entry("bo", ent{kind: "question", evidence: "ai_suggestion", title: "Do we need Postgres at all?",
		created: *at(-10 * time.Hour), shared: at(-10 * time.Hour)})
	w.safari = p.entry("cy", ent{evidence: "tested", title: "Safari stores 1 GB offline", created: *at(-3 * time.Hour),
		shared: at(-3 * time.Hour)})
	w.draft = p.entry("bo", ent{status: "draft", title: w.draftTitle, created: *at(-5 * time.Hour)})
	w.gone = p.entry("ada", ent{status: "withdrawn", created: *at(-4 * time.Hour), shared: at(-4 * time.Hour)})
	p.exec(`UPDATE entries SET title = ? WHERE id = ?`, w.goneTitle, w.gone) // as if withdrawal had not blanked it
	p.capture("ada", "web-paste", "explicit", briefDue.Add(-time.Hour), w.rawText, "SOURCE-REF-TEXT")
	for id, th := range map[int64]int64{w.decision: w.storage.ID, w.wal: w.storage.ID, w.locks: w.storage.ID,
		w.safari: w.offline.ID, w.oldSafari: w.offline.ID} {
		p.exec(`UPDATE entries SET thread_id = ? WHERE id = ?`, th, id)
	}
	p.exec(`UPDATE entries SET thread_id = ? WHERE id = ?`, w.storage.ID, w.draft)
	p.exec(`UPDATE threads SET state = 'blocked' WHERE id = ?`, w.offline.ID)
	if _, err := e.st.SetUnderstanding(ctx, job, w.storage.ID, "## Where storage stands\n"+
		"- One SQLite file is proposed. [#"+itoa(w.decision)+"]\n"+
		"- A claim from a withdrawn entry. [#"+itoa(w.gone)+"]\n"); err != nil {
		e.t.Fatal(err)
	}
	e.clock.Set(briefDue.Add(-2 * time.Hour))
	if _, err := e.st.CreateLink(ctx, job, store.NewLink{From: w.locks, To: w.wal, Relation: store.RelContradicts,
		Origin: store.OriginAI, Note: "Reads scale, writes do not."}); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.st.CreateLink(ctx, store.Actor{PersonID: p.ids["cy"], Via: "mcp"}, store.NewLink{From: w.safari, To: w.oldSafari,
		Relation: store.RelSupersedes, Origin: store.OriginHuman, State: store.LinkConfirmed}); err != nil {
		e.t.Fatal(err)
	}
	p.exec(`UPDATE entries SET superseded_by = ? WHERE id = ?`, w.safari, w.oldSafari)
	ins, err := e.st.CreateInsight(ctx, job, store.NewInsight{Kind: store.InsightConflict,
		Body: "Ada and bo measured SQLite under different loads.", EntryIDs: []int64{w.wal, w.locks}, ThreadIDs: []int64{w.storage.ID}})
	if err != nil {
		e.t.Fatal(err)
	}
	w.insight = ins.ID
	return w
}

func itoa(id int64) string { return strconv.FormatInt(id, 10) }

// The template a stored brief is made again with after a withdrawal
// (CorrectedDigestRender): PRD 14's parts, every line citing its entries,
// never a draft, a withdrawn entry, detail or anything from a capture.
func TestBriefTemplate(t *testing.T) {
	e := newEnv(t)
	w := seedWeek(e)
	e.clock.Set(briefDue.Add(time.Minute))
	dg := e.storeTemplate(store.DigestMeeting, briefDue, 7*24*time.Hour)
	if dg.PeriodStart != ts(briefDue.Add(-7*24*time.Hour)) || dg.PeriodEnd != ts(briefDue) {
		t.Fatalf("brief = %+v", dg)
	}
	golden(t, "brief_template.golden", dg.BodyMD)
	// The period's entries, and the earlier entry the replaced-finding line
	// cites.
	want := []int64{w.oldSafari, w.decision, w.wal, w.locks, w.question, w.safari}
	slices.Sort(want)
	if !slices.Equal(dg.EntryIDs, want) {
		t.Fatalf("entry_ids = %v, want %v", dg.EntryIDs, want)
	}
	for _, bad := range []string{w.draftTitle, w.goneTitle, w.detailText, w.rawText, "SOURCE-REF-TEXT", "@"} {
		if strings.Contains(dg.BodyMD, bad) {
			t.Errorf("brief contains %q", bad)
		}
	}
	if DigestName(store.DigestRef{Kind: dg.Kind, PeriodEnd: dg.PeriodEnd}, kolkata(t)) != "the meeting brief for Thu 10 Dec 2026, 10:00" {
		t.Fatalf("name = %q", DigestName(store.DigestRef{Kind: dg.Kind, PeriodEnd: dg.PeriodEnd}, kolkata(t)))
	}
}

// prepare_meeting's brief: the stored one while its meeting is on, built
// again if an entry it cites was withdrawn, otherwise the template since the
// last brief, built now and stored nowhere. Never a draft or a withdrawn
// entry, and no LLM call.
func TestPrepareMeeting(t *testing.T) {
	e := newEnv(t)
	w := seedWeek(e)
	ctx := context.Background()
	loc := kolkata(t)
	twice, _ := ParseMeetings("thu 10:00, mon 10:00")
	weekly, _ := ParseMeetings("thu 10:00")
	mon7 := time.Date(2026, 12, 7, 4, 30, 0, 0, time.UTC)   // Mon 10:00 India time
	thu3 := thu10.AddDate(0, 0, -7)                         // the Thursday before
	mon14 := time.Date(2026, 12, 14, 4, 30, 0, 0, time.UTC) // the Monday after
	shared := []int64{w.oldSafari, w.decision, w.wal, w.locks, w.question, w.safari}
	writes := func() int {
		var n int
		if err := e.st.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM digests) + (SELECT COUNT(*) FROM llm_usage) +
			(SELECT COUNT(*) FROM jobs)`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := writes()
	prepare := func(ms Meetings, now time.Time, days int) PreparedBrief {
		t.Helper()
		pb, err := PrepareMeeting(ctx, e.st, ms, loc, now, days)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{w.draftTitle, w.goneTitle, w.detailText, w.rawText} {
			if strings.Contains(pb.Body, bad) {
				t.Errorf("brief contains %q", bad)
			}
		}
		if slices.Contains(pb.EntryIDs, w.draft) || slices.Contains(pb.EntryIDs, w.gone) {
			t.Errorf("entry ids = %v", pb.EntryIDs)
		}
		if pb.Synthesis != DigestSynthesis || !pb.PeriodEnd.Equal(now) {
			t.Errorf("synthesis %q, end %v", pb.Synthesis, pb.PeriodEnd)
		}
		return pb
	}

	// No meetings configured: the last 7 days.
	now := briefDue.Add(-time.Hour)
	pb := prepare(nil, now, 0)
	if pb.Since != BriefSinceDefault || pb.Days != DefaultBriefDays || !pb.PeriodStart.Equal(now.AddDate(0, 0, -7)) ||
		!pb.Meeting.IsZero() || !strings.Contains(pb.Body, "No meeting times are configured.") || pb.Truncated != nil {
		t.Fatalf("no meetings = %+v", pb)
	}
	golden(t, "brief_on_request.golden", pb.Body)

	// Before Thursday's meeting: since Monday's.
	pb = prepare(twice, now, 0)
	if pb.Since != BriefSinceMeeting || !pb.PeriodStart.Equal(mon7) || !pb.Meeting.Equal(thu10) ||
		!strings.Contains(pb.Body, "Next meeting: Thu 10 Dec 2026, 10:00.") {
		t.Fatalf("before the meeting = %+v", pb)
	}
	// Half an hour into it: still since Monday's, not since its own start.
	pb = prepare(twice, thu10.Add(30*time.Minute), 0)
	if !pb.PeriodStart.Equal(mon7) || !pb.Meeting.Equal(thu10) || !strings.Contains(pb.Body, "Meeting now: started Thu 10 Dec 2026, 10:00.") {
		t.Fatalf("during the meeting = %+v", pb)
	}
	// One weekly meeting: since the one a week before.
	pb = prepare(weekly, thu10.Add(30*time.Minute), 0)
	if !pb.PeriodStart.Equal(thu3) || !pb.Meeting.Equal(thu10) {
		t.Fatalf("weekly, during = %+v", pb)
	}
	// After it: since its start, for Monday's.
	late := w.p.share("bo", "Shared after the meeting", thu10.Add(2*time.Hour))
	pb = prepare(twice, thu10.Add(3*time.Hour), 0)
	if !pb.PeriodStart.Equal(thu10) || !pb.Meeting.Equal(mon14) || !slices.Equal(pb.EntryIDs, []int64{late}) {
		t.Fatalf("after the meeting = %+v", pb)
	}

	// Days asked for win over the meetings, and are bounded.
	pb = prepare(twice, now, 2)
	if pb.Since != BriefSinceDays || pb.Days != 2 || !pb.PeriodStart.Equal(now.AddDate(0, 0, -2)) || !pb.Meeting.Equal(thu10) {
		t.Fatalf("2 days = %+v", pb)
	}
	pb = prepare(twice, now, 400)
	if pb.Days != MaxBriefDays || !pb.PeriodStart.Equal(now.AddDate(0, 0, -MaxBriefDays)) {
		t.Fatalf("400 days = %+v", pb)
	}
	for _, id := range shared {
		if !slices.Contains(pb.EntryIDs, id) {
			t.Errorf("31 days: entry %d missing from %v", id, pb.EntryIDs)
		}
	}
	if after := writes(); after != before {
		t.Fatalf("prepare_meeting wrote %d rows", after-before)
	}
}

// Past MaxBriefEntries the period starts at the oldest entry kept, and the
// brief says so.
func TestPrepareMeetingTruncates(t *testing.T) {
	e := newEnv(t)
	p := addPeople(e, "ada")
	now := time.Date(2026, 12, 10, 4, 0, 0, 0, time.UTC)
	var ids []int64
	for i := range MaxBriefEntries + 5 {
		ids = append(ids, p.share("ada", fmt.Sprintf("Finding %d", i), now.Add(-time.Duration(MaxBriefEntries+5-i)*time.Minute)))
	}
	pb, err := PrepareMeeting(context.Background(), e.st, nil, kolkata(t), now, 0)
	if err != nil {
		t.Fatal(err)
	}
	kept := ids[5:]
	if !slices.Equal(pb.Truncated, []string{"entries"}) || !slices.Equal(pb.EntryIDs, kept) ||
		!pb.PeriodStart.Equal(now.Add(-MaxBriefEntries*time.Minute)) || !strings.Contains(pb.Body, "Only the newest 150 entries fit") {
		t.Fatalf("truncated = %v, start %v, %d ids", pb.Truncated, pb.PeriodStart, len(pb.EntryIDs))
	}
}

// The meeting a brief is for, and the one before it, step by calendar, so
// a daylight saving change between them moves neither.
func TestMeetingAnchorsAcrossDST(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	ms, _ := ParseMeetings("mon 10:00")
	// Mon 2 Nov 2026, 10:30 EST; clocks went back on Sun 1 Nov.
	now := time.Date(2026, 11, 2, 10, 30, 0, 0, ny)
	cur := ms.current(now, ny)
	prev := ms.before(cur, ny)
	if !cur.Equal(time.Date(2026, 11, 2, 10, 0, 0, 0, ny)) || !prev.Equal(time.Date(2026, 10, 26, 10, 0, 0, 0, ny)) ||
		prev.In(ny).Hour() != 10 || cur.Sub(prev) != 7*24*time.Hour+time.Hour {
		t.Fatalf("current %v, before %v", cur, prev)
	}
}
