package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/mail"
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

// The brief is due 30 minutes before each meeting, in India time, across
// midnight and the end of the week.
func TestMeetingSchedule(t *testing.T) {
	loc := kolkata(t)
	ist := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, loc) }
	ms, err := ParseMeetings("thu 10:00, mon 00:15")
	if err != nil {
		t.Fatal(err)
	}
	sc := ms.Schedule(loc)
	if sc.Kind != KindMeetingBrief {
		t.Fatalf("kind = %q", sc.Kind)
	}
	// 10 Dec 2026 is a Thursday; 14 Dec a Monday.
	for _, c := range []struct{ now, want time.Time }{
		{ist(10, 9, 29), ist(6, 23, 45)}, // before Thursday's brief: Monday's, due Sunday 23:45
		{ist(10, 9, 30), ist(10, 9, 30)},
		{ist(10, 12, 0), ist(10, 9, 30)},
		{ist(13, 23, 44), ist(10, 9, 30)},
		{ist(13, 23, 45), ist(13, 23, 45)}, // Monday 00:15's brief, the day before
		{ist(14, 0, 15), ist(13, 23, 45)},
		{ist(17, 9, 30), ist(17, 9, 30)},
	} {
		for _, now := range []time.Time{c.now, c.now.UTC()} {
			if got := sc.Last(now); !got.Equal(c.want) {
				t.Errorf("Last(%v) = %v, want %v", now, got.In(loc), c.want)
			}
		}
	}
	if !ist(10, 9, 30).Equal(briefDue) {
		t.Fatalf("briefDue = %v", briefDue.In(loc))
	}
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

// The template brief: PRD 14's parts, every line citing its entries, the
// first reaching back 7 days; never a draft, a withdrawn entry, detail or
// anything from a capture. One email per person, keyed per recipient.
func TestBriefTemplate(t *testing.T) {
	e := newEnv(t)
	w := seedWeek(e)
	fake := &mail.Fake{}
	e.clock.Set(briefDue.Add(time.Minute))
	res, err := e.digester(fake).RunBrief(context.Background(), briefDue)
	if err != nil {
		t.Fatal(err)
	}
	dg := res.Digest
	if !res.Created || res.Late || res.Sent != 3 || dg.Kind != store.DigestMeeting || dg.Synthesis != DigestSynthesis ||
		dg.PeriodStart != ts(briefDue.Add(-MeetingFirstPeriod)) || dg.PeriodEnd != ts(briefDue) || dg.DeliveredAt == "" {
		t.Fatalf("result = %+v", res)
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
	sent := fake.Sent()
	if got := recipients(sent); !slices.Equal(got, []string{"ada@example.com", "bo@example.com", "cy@example.com"}) {
		t.Fatalf("sent to %v", got)
	}
	for _, m := range sent {
		if m.Subject != "Nōmiso meeting brief, Thu 10 Dec 2026, 10:00" || m.Text != dg.BodyMD ||
			m.IdempotencyKey != DigestKey(store.DigestMeeting, ts(briefDue), m.To) ||
			!strings.HasPrefix(m.IdempotencyKey, "nomiso-digest/meeting/") {
			t.Fatalf("message = %+v", m)
		}
	}
	// The daily digest of the same day keeps its own keys and period.
	if DigestKey(store.DigestDaily, ts(briefDue), "ada@example.com") == DigestKey(store.DigestMeeting, ts(briefDue), "ada@example.com") {
		t.Fatal("a brief and a digest share an idempotency key")
	}
}

// Scheduled from NOMISO_MEETINGS: each brief is made once and each person
// gets it exactly once, a failed send retried with the stored text; the
// next brief starts where this one ended.
func TestBriefScheduledExactlyOnce(t *testing.T) {
	e := newEnv(t)
	seedWeek(e)
	ms, err := ParseMeetings("thu 10:00, mon 10:00")
	if err != nil {
		t.Fatal(err)
	}
	rs := &resendLike{fail: map[string]int{"bo@example.com": 1}}
	e.q.Handle(KindMeetingBrief, e.digester(rs).HandleBrief)
	sched := e.scheduler(ms.Schedule(kolkata(t)))

	e.clock.Set(briefDue.Add(30 * time.Second))
	ids := e.schedule(sched)
	if len(ids) != 1 {
		t.Fatalf("scheduled %v", ids)
	}
	e.runOnce()
	if j := e.job(ids[0]); j.State != "queued" || !strings.Contains(j.LastError, "to bo") {
		t.Fatalf("job after a failed send = %+v", j)
	}
	if again := e.schedule(sched); len(again) != 0 {
		t.Fatalf("scheduled again: %v", again)
	}
	e.clock.Advance(Backoff(1))
	e.runOnce()
	if j := e.job(ids[0]); j.State != "done" {
		t.Fatalf("job = %+v", j)
	}
	if got := recipients(rs.delivered); !slices.Equal(got, []string{"ada@example.com", "cy@example.com", "bo@example.com"}) {
		t.Fatalf("delivered to %v", got)
	}
	// Three tries, then three again: the repeats to ada and cy carry the same
	// key and text, so Resend sends nothing (resendLike), and bo's retry is
	// the message that failed.
	if len(rs.attempts) != 6 || rs.attempts[1] != rs.attempts[4] || rs.attempts[0] != rs.attempts[3] {
		t.Fatalf("attempts = %+v", rs.attempts)
	}

	// Monday's brief covers Thursday 09:30 onwards.
	mon := time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC) // 09:30 India time
	e.clock.Set(mon.Add(time.Minute))
	ids = e.schedule(sched)
	e.runOnce()
	if j := e.job(ids[0]); j.State != "done" {
		t.Fatalf("Monday's job = %+v", j)
	}
	next, err := e.st.DigestByEnd(context.Background(), store.DigestMeeting, mon)
	if err != nil || next.PeriodStart != ts(briefDue) || next.Synthesis != DigestSynthesis || len(next.EntryIDs) != 0 {
		t.Fatalf("Monday's brief = %+v, %v", next, err)
	}
	if !strings.HasSuffix(DigestSubject(next, kolkata(t)), ": nothing new") {
		t.Fatalf("subject = %q", DigestSubject(next, kolkata(t)))
	}
	if len(rs.delivered) != 6 {
		t.Fatalf("delivered %d messages, want 3 per brief", len(rs.delivered))
	}
}

// A brief is no use once its meeting has started: one with nothing stored
// is skipped (setting NOMISO_MEETINGS, or a server down at 09:30, never
// mails a brief for a meeting already under way). One stored in time is
// still delivered on a retry, so everyone gets the same text.
func TestBriefLateIsSkipped(t *testing.T) {
	e := newEnv(t)
	seedWeek(e)
	fake := &mail.Fake{}
	d := e.digester(fake)
	ctx := context.Background()

	e.clock.Set(thu10)
	res, err := d.RunBrief(ctx, briefDue)
	if err != nil || !res.Late || res.Created || len(fake.Sent()) != 0 {
		t.Fatalf("late brief = %+v, %v; sent %d", res, err, len(fake.Sent()))
	}
	if _, err := e.st.LatestDigest(ctx, store.DigestMeeting); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a late brief was stored: %v", err)
	}
	if !strings.Contains(e.logs.String(), "skipped: its meeting started at") {
		t.Fatalf("logs = %s", e.logs)
	}

	// Stored at 09:59, every send failed; the retry after 10:00 delivers it.
	e.clock.Set(thu10.Add(-time.Minute))
	failing := &resendLike{fail: map[string]int{"ada@example.com": 1, "bo@example.com": 1, "cy@example.com": 1}}
	if _, err := e.digester(failing).RunBrief(ctx, briefDue); err == nil {
		t.Fatal("failed sends were not an error")
	}
	e.clock.Set(thu10.Add(5 * time.Minute))
	res, err = e.digester(failing).RunBrief(ctx, briefDue)
	if err != nil || res.Late || res.Created || res.Sent != 3 {
		t.Fatalf("retry after the start = %+v, %v", res, err)
	}

	// The daily digest is never late: a missed 20:00 is caught up.
	e.clock.Set(day(3))
	if res, err := d.Run(ctx, e1); err != nil || res.Late || !res.Created {
		t.Fatalf("late daily digest = %+v, %v", res, err)
	}
}

// briefRecording records output for the brief (or digest) the store would
// build now for nd, and returns the input it was recorded against.
func (e *env) record(dir string, nd store.NewDigest, output string) store.DigestInput {
	e.t.Helper()
	in, err := e.st.PeekDigest(context.Background(), nd)
	if err != nil {
		e.t.Fatal(err)
	}
	raw, err := digestWriteInput(in, kolkata(e.t))
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := llm.SaveRecording(dir, llm.Digest, raw, llm.Usage{Model: "test-model-digest", InTokens: 4_000, OutTokens: 600},
		json.RawMessage(output)); err != nil {
		e.t.Fatal(err)
	}
	return in
}

func (e *env) writer(dir string) func(context.Context, store.DigestInput) (string, error) {
	return (&DigestWriter{LLM: &llm.Fake{Dir: dir, Usage: e.st}, Zone: kolkata(e.t)}).Write
}

func cites(ids ...int64) string {
	b, _ := json.Marshal(ids)
	return string(b)
}

var briefNew = store.NewDigest{Kind: store.DigestMeeting, End: briefDue, FirstPeriod: MeetingFirstPeriod}

// The LLM brief: what the model sees (shared entries only, an understanding
// without the withdrawn entry's sentence, earlier entries by title), every
// point cited, the capture status added by the server, and entry_ids that
// include the earlier entries it cites.
func TestBriefWrittenByLLM(t *testing.T) {
	e := newEnv(t)
	w := seedWeek(e)
	dir := t.TempDir()
	e.clock.Set(briefDue.Add(time.Minute))
	in := e.record(dir, briefNew, `{"sections": [
		{"heading": "Progress by person", "points": [
			{"text": "Ada proposed keeping everything in one SQLite file and measured 1,200 reads a second.", "citations": `+cites(w.wal, w.decision)+`},
			{"text": "Bo hit lock errors at 50 writers and asked whether Postgres is needed.", "citations": `+cites(w.locks, w.question)+`},
			{"text": "Cy found Safari now stores 1 GB offline.", "citations": `+cites(w.safari)+`}]},
		{"heading": "Assumptions that changed", "points": [
			{"text": "The 1 GB result replaces the earlier 500 MB one.", "citations": `+cites(w.safari, w.oldSafari)+`}]},
		{"heading": "Contradictions and duplicate work", "points": [
			{"text": "The lock errors may contradict the read numbers; the AI proposed the link.", "citations": `+cites(w.locks, w.wal)+`}]},
		{"heading": "Blocked threads", "points": [
			{"text": "Offline mode is blocked.", "citations": `+cites(w.safari)+`}]},
		{"heading": "Decisions needed", "points": [
			{"text": "One SQLite file is a proposed decision nobody has confirmed.", "citations": `+cites(w.decision)+`}]},
		{"heading": "Proposed agenda", "points": [
			{"text": "Settle storage given the write limits.", "citations": `+cites(w.decision, w.locks)+`},
			{"text": "Unblock offline mode.", "citations": `+cites(w.safari)+`}]}]}`)

	raw, err := digestWriteInput(in, kolkata(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{w.draftTitle, w.goneTitle, "A claim from a withdrawn entry", w.detailText, w.rawText,
		"SOURCE-REF-TEXT", "@example.com", `"id":` + itoa(w.draft) + `,`, `"id":` + itoa(w.gone) + `,`} {
		if strings.Contains(string(raw), bad) {
			t.Errorf("the model's input contains %q:\n%s", bad, raw)
		}
	}
	for _, good := range []string{"One SQLite file is proposed.", "Safari stores 500 MB offline", "Reads scale, writes do not.",
		"measured SQLite under different loads", `"state":"blocked"`} {
		if !strings.Contains(string(raw), good) {
			t.Errorf("the model's input lacks %q:\n%s", good, raw)
		}
	}

	d := e.digester(&mail.Fake{})
	d.Write = e.writer(dir)
	res, err := d.RunBrief(context.Background(), briefDue)
	if err != nil {
		t.Fatal(err)
	}
	dg := res.Digest
	if dg.Synthesis != DigestSynthesisLLM || res.Sent != 3 {
		t.Fatalf("result = %+v", res)
	}
	golden(t, "brief_llm.golden", dg.BodyMD)
	if !slices.Contains(dg.EntryIDs, w.oldSafari) || slices.Contains(dg.EntryIDs, w.draft) || slices.Contains(dg.EntryIDs, w.gone) {
		t.Fatalf("entry_ids = %v", dg.EntryIDs)
	}
}

// The LLM daily digest goes through the same writer: its own instructions,
// cited points, and the template's capture status.
func TestDigestWrittenByLLM(t *testing.T) {
	e := newEnv(t)
	p := addPeople(e, "ada", "bo")
	first := p.share("ada", "Cache hit rate rose", e1.Add(-2*time.Hour))
	second := p.share("bo", "Cold starts take 4 seconds", e1.Add(-time.Hour))
	p.capture("bo", "claude-code", "explicit", e1.Add(-time.Hour), "", "")
	dir := t.TempDir()
	e.record(dir, store.NewDigest{Kind: store.DigestDaily, End: e1, FirstPeriod: DigestFirstPeriod}, `{"sections": [
		{"heading": "Other entries", "points": [
			{"text": "Ada saw the cache hit rate rise.", "citations": `+cites(first)+`},
			{"text": "Bo measured cold starts at 4 seconds.", "citations": `+cites(second)+`}]},
		{"heading": "Who contributed", "points": [
			{"text": "Ada and bo each shared one finding.", "citations": `+cites(second, first, first)+`}]}]}`)
	d := e.digester(&mail.Fake{})
	calls := 0
	write := e.writer(dir)
	d.Write = func(ctx context.Context, in store.DigestInput) (string, error) { calls++; return write(ctx, in) }
	e.clock.Set(e1.Add(time.Minute))
	res := e.runDigest(d, e1)
	if res.Digest.Synthesis != DigestSynthesisLLM || calls != 1 {
		t.Fatalf("result = %+v, %d calls", res, calls)
	}
	golden(t, "digest_llm.golden", res.Digest.BodyMD)
	// A retry sends what was stored and writes nothing.
	if res := e.runDigest(d, e1); res.Created || calls != 1 {
		t.Fatalf("retry = %+v, %d calls", res, calls)
	}
}

// Every way the written text can fail the citation check sends the labelled
// template; none of the rejected text is stored or sent.
func TestDigestWrittenCitationsChecked(t *testing.T) {
	for name, c := range map[string]struct {
		points func(w week) string
		reason string
	}{
		"unknown entry": {func(w week) string { return `{"text": "INVENTED-TEXT.", "citations": [999]}` },
			"its citations did not pass the server's check"},
		"a draft": {func(w week) string { return `{"text": "INVENTED-TEXT.", "citations": ` + cites(w.wal, w.draft) + `}` },
			"its citations did not pass the server's check"},
		"withdrawn": {func(w week) string { return `{"text": "INVENTED-TEXT.", "citations": ` + cites(w.gone) + `}` },
			"its citations did not pass the server's check"},
		"cited in its text": {func(w week) string {
			return `{"text": "INVENTED-TEXT as #` + itoa(w.wal) + ` says.", "citations": ` + cites(w.wal) + `}`
		}, "its citations did not pass the server's check"},
		// The schema's minItems refuses this before the citation check.
		"uncited": {func(w week) string { return `{"text": "INVENTED-TEXT.", "citations": []}` }, "the LLM call failed"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			w := seedWeek(e)
			dir := t.TempDir()
			e.clock.Set(briefDue.Add(time.Minute))
			e.record(dir, briefNew, `{"sections": [{"heading": "Progress by person", "points": [`+
				`{"text": "Ada measured reads.", "citations": `+cites(w.wal)+`}, `+c.points(w)+`]}]}`)
			d := e.digester(&mail.Fake{})
			d.Write = e.writer(dir)
			res, err := d.RunBrief(context.Background(), briefDue)
			if err != nil {
				t.Fatal(err)
			}
			body := res.Digest.BodyMD
			if res.Digest.Synthesis != DigestSynthesis || res.Sent != 3 ||
				!strings.Contains(body, "It replaces the written brief, which was not made: "+c.reason+".\n") ||
				strings.Contains(body, "INVENTED-TEXT") || strings.Contains(body, "Ada measured reads.") {
				t.Fatalf("result = %+v\n%s", res, body)
			}
		})
	}
}

// Over the token cap the writer is refused before anything is sent, and the
// labelled template goes out; the job is done, not failed.
func TestBriefOverCapSendsTemplate(t *testing.T) {
	e := newEnv(t)
	w := seedWeek(e)
	dir := t.TempDir()
	e.clock.Set(briefDue.Add(time.Minute))
	e.record(dir, briefNew, `{"sections": [{"heading": "Progress by person", "points": [{"text": "Ada measured reads.", "citations": `+
		cites(w.wal)+`}]}]}`)
	d := e.digester(&mail.Fake{})
	d.Write = (&DigestWriter{LLM: e.capsBrain(dir, 5_000), Zone: kolkata(t)}).Write
	e.q.Handle(KindMeetingBrief, d.HandleBrief)
	ms, _ := ParseMeetings("thu 10:00")
	ids := e.schedule(e.scheduler(ms.Schedule(kolkata(t))))
	e.runOnce()
	if j := e.job(ids[0]); j.State != "done" || j.LastError != "" {
		t.Fatalf("job = %+v", j)
	}
	dg, err := e.st.DigestByEnd(context.Background(), store.DigestMeeting, briefDue)
	if err != nil || dg.Synthesis != DigestSynthesis || dg.DeliveredAt == "" ||
		!strings.Contains(dg.BodyMD, "It replaces the written brief, which was not made: the daily LLM token cap was reached.\n") {
		t.Fatalf("brief = %+v, %v", dg, err)
	}
	rows, _ := e.st.LLMUsageSince(context.Background(), time.Time{})
	if len(rows) != 0 {
		t.Fatalf("usage rows = %+v; a capped call must not be sent", rows)
	}
}

// A Write that is slow, whether or not it heeds its context, is cut off at
// WriteTimeout: the labelled template is stored and sent at once, well
// inside the job's timeout.
func TestDigestSlowWriteFallsBack(t *testing.T) {
	for name, heeds := range map[string]bool{"heeds its context": true, "ignores its context": false} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			p := addPeople(e, "ada")
			p.share("ada", "a finding", e1.Add(-time.Hour))
			release := make(chan struct{})
			t.Cleanup(func() { close(release) })
			d := e.digester(&mail.Fake{})
			d.WriteTimeout = 50 * time.Millisecond
			d.Write = func(ctx context.Context, _ store.DigestInput) (string, error) {
				if heeds {
					<-ctx.Done()
					return "", ctx.Err()
				}
				<-release
				return "LATE-TEXT", nil
			}
			began := time.Now()
			res := e.runDigest(d, e1)
			if took := time.Since(began); took > 5*time.Second {
				t.Fatalf("Run took %v", took)
			}
			if res.Digest.Synthesis != DigestSynthesis || res.Sent != 1 ||
				!strings.Contains(res.Digest.BodyMD, "which was not made: the LLM took too long.\n") {
				t.Fatalf("result = %+v\n%s", res, res.Digest.BodyMD)
			}
			if !strings.Contains(e.logs.String(), "the LLM took too long (50ms)") {
				t.Fatalf("logs = %s", e.logs)
			}
		})
	}
	if DigestWriteTimeout >= DefaultTimeout/2 {
		t.Fatalf("DigestWriteTimeout %v leaves too little of the job's %v", DigestWriteTimeout, DefaultTimeout)
	}
}

// A period with nothing shared makes no call: the plain template, not a
// labelled fallback, since nothing failed.
func TestDigestEmptyPeriodMakesNoCall(t *testing.T) {
	e := newEnv(t)
	addPeople(e, "ada")
	d := e.digester(&mail.Fake{})
	d.Write = func(context.Context, store.DigestInput) (string, error) {
		t.Fatal("Write called for an empty period")
		return "", nil
	}
	res := e.runDigest(d, e1)
	if res.Digest.Synthesis != DigestSynthesis || strings.Contains(res.Digest.BodyMD, "which was not made") {
		t.Fatalf("digest = %+v", res.Digest)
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
	thu3 := thu10.AddDate(0, 0, -7)                          // the Thursday before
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

func (e *env) runBriefAt(end time.Time) store.Digest {
	e.t.Helper()
	res, err := e.digester(&mail.Fake{}).RunBrief(context.Background(), end)
	if err != nil {
		e.t.Fatal(err)
	}
	return res.Digest
}
