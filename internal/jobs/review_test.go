package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/store"
)

// scriptedReview answers each review call with answer(input), records the
// answer and replays it through llm.Fake, so the schema check runs as on a
// real call.
type scriptedReview struct {
	t      *testing.T
	dir    string
	usage  llm.UsageRecorder
	answer func(in reviewInput) any
	// before runs after the call is made and before it is answered, as
	// work done by others while the model thinks.
	before func()

	mu   sync.Mutex
	reqs []llm.Request
}

func (s *scriptedReview) Complete(ctx context.Context, req llm.Request) (json.RawMessage, llm.Usage, error) {
	s.mu.Lock()
	s.reqs = append(s.reqs, req)
	s.mu.Unlock()
	var in reviewInput
	if err := json.Unmarshal(req.Input, &in); err != nil {
		s.t.Fatalf("input: %v", err)
	}
	out, err := json.Marshal(s.answer(in))
	if err != nil {
		s.t.Fatal(err)
	}
	u := llm.Usage{Model: "test-model-large", InTokens: int64((len(req.System) + len(req.Input)) / 4), OutTokens: int64(len(out) / 4)}
	if _, err := llm.SaveRecording(s.dir, req.JobKind, req.Input, u, out); err != nil {
		s.t.Fatal(err)
	}
	if s.before != nil {
		s.before()
	}
	return (&llm.Fake{Dir: s.dir, Usage: s.usage}).Complete(ctx, req)
}

func (s *scriptedReview) calls() []llm.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]llm.Request(nil), s.reqs...)
}

func (s *scriptedReview) input(n int) reviewInput {
	s.t.Helper()
	var in reviewInput
	if err := json.Unmarshal(s.calls()[n].Input, &in); err != nil {
		s.t.Fatal(err)
	}
	return in
}

// The answer's parts.
type said struct {
	text string
	ids  []int64
}

func say(text string, ids ...int64) said { return said{text, ids} }

func observe(kind string, threads []int64, ss ...said) map[string]any {
	sentences := []map[string]any{}
	for _, s := range ss {
		ids := s.ids
		if ids == nil {
			ids = []int64{}
		}
		sentences = append(sentences, map[string]any{"text": s.text, "entry_ids": ids})
	}
	if threads == nil {
		threads = []int64{}
	}
	return map[string]any{"kind": kind, "sentences": sentences, "thread_ids": threads}
}

func observations(os ...map[string]any) map[string]any {
	if os == nil {
		os = []map[string]any{}
	}
	return map[string]any{"insights": os}
}

// reviewEnv is a jobs env with three people, two threads with entries, a
// draft, a withdrawn entry and an entry in no thread, and a Reviewer on its
// queue.
type reviewEnv struct {
	*env
	zone                *time.Location
	ada, bo, cy         store.Person
	sqlite, mail, quiet int64 // threads; quiet has only old entries
	adaOld, boNew       int64 // sqlite: ada's 10 days ago, bo's 2 days ago
	cyMail              int64 // mail: cy's yesterday
	adaDec              int64 // sqlite: ada's proposed decision, yesterday
	draft, gone, loose  int64
	quietOld            int64
	s                   *scriptedReview
	r                   *Reviewer
}

func newReviewEnv(t *testing.T, answer func(in reviewInput) any) *reviewEnv {
	t.Helper()
	e := &reviewEnv{env: newEnv(t)}
	var err error
	if e.zone, err = time.LoadLocation(TeamZone); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, n := range []string{"ada", "bo", "cy"} {
		p, err := e.st.AddPerson(ctx, n, n+"@example.com")
		if err != nil {
			t.Fatal(err)
		}
		switch n {
		case "ada":
			e.ada = p
		case "bo":
			e.bo = p
		default:
			e.cy = p
		}
	}
	e.sqlite, e.mail, e.quiet = e.newThread("Is SQLite enough"), e.newThread("Email deliverability"), e.newThread("Quiet thread")
	day := 24 * time.Hour
	e.adaOld = e.entry(e.ada, "finding", "200 writers ran with no lock errors", e.sqlite, 10*day, true)
	e.boNew = e.entry(e.bo, "finding", "Lock errors at 50 writers", e.sqlite, 2*day, true)
	e.cyMail = e.entry(e.cy, "finding", "Mail lands in spam at Outlook.com", e.mail, day, true)
	e.adaDec = e.entry(e.ada, "decision", "Stay on SQLite until 500 teams", e.sqlite, day, true)
	e.draft = e.entry(e.bo, "finding", "Bo's private sqlite draft", e.sqlite, day, false)
	e.gone = e.entry(e.ada, "finding", "Ada's withdrawn sqlite note", e.sqlite, day, true)
	e.loose = e.entry(e.cy, "question", "Recommendations for a family dentist", 0, day, true)
	e.quietOld = e.entry(e.bo, "finding", "Quiet thread note from long ago", e.quiet, 20*day, true)
	if _, err := e.st.WithdrawEntry(ctx, e.ada.ID, e.gone, "mcp"); err != nil {
		t.Fatal(err)
	}
	// Sharing queued job place for each, and the withdrawal job refresh
	// (PRD 10.5 step 3); this env has neither a placer nor a refresher.
	if _, err := e.st.DB.Exec(`DELETE FROM jobs WHERE kind IN ('place', 'refresh')`); err != nil {
		t.Fatal(err)
	}
	e.s = &scriptedReview{t: t, dir: t.TempDir(), usage: e.st, answer: answer}
	e.r = &Reviewer{Store: e.st, LLM: e.s, Queue: e.q, Zone: e.zone, Now: e.clock.Now, Logf: e.q.Logf}
	e.q.Handle(KindReview, e.r.Handle)
	return e
}

func (e *reviewEnv) newThread(title string) int64 {
	e.t.Helper()
	th, err := e.st.CreateThread(context.Background(), store.Actor{Via: "job"}, store.NewThread{Title: title, Objective: "Find out " + title})
	if err != nil {
		e.t.Fatal(err)
	}
	return th.ID
}

// entry saves one entry ago before start, in thread (0: none).
func (e *reviewEnv) entry(p store.Person, kind, title string, thread int64, ago time.Duration, share bool) int64 {
	e.t.Helper()
	e.clock.Set(start.Add(-ago))
	defer e.clock.Set(start)
	consent := store.ConsentExplicit
	if !share {
		consent = store.ConsentNone
	}
	evidence := "tested"
	if kind == "decision" {
		evidence = "observation"
	}
	r, err := e.st.SaveCapture(context.Background(), store.NewCapture{PersonID: p.ID, Via: "mcp", Source: "claude-chat",
		Consent: consent, Share: share, IdempotencyKey: "k-" + title,
		Entries: []store.NewEntry{{Kind: kind, Evidence: evidence, Title: title, Body: title + ", in more words.",
			Detail: "DETAIL-" + title}}})
	if err != nil {
		e.t.Fatal(err)
	}
	id := r.Entries[0].ID
	if thread != 0 {
		if err := e.st.SetEntryThread(context.Background(), store.Actor{Via: "job"}, id, thread); err != nil {
			e.t.Fatal(err)
		}
	}
	return id
}

func (e *reviewEnv) insights(q store.InsightQuery) []store.Insight {
	e.t.Helper()
	q.Limit = 100
	got, err := e.st.Insights(context.Background(), q)
	if err != nil {
		e.t.Fatal(err)
	}
	return got
}

func (e *reviewEnv) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.st.DB.QueryRow(q, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// enqueue adds a review job due now, as nomisod admin review does.
func (e *reviewEnv) enqueue() int64 {
	e.t.Helper()
	id, err := e.q.Enqueue(context.Background(), KindReview, ReviewPayload{Due: e.clock.Now().UTC().Format(store.TimeLayout), By: "admin"},
		e.clock.Now())
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

// Review sends the window's shared entries in threads, older ones of the
// same threads, and nothing else; it stores the answer's insights with a
// body it composes so that every sentence ends with its citations.
func TestReviewStoresCitedInsights(t *testing.T) {
	var e *reviewEnv
	e = newReviewEnv(t, func(in reviewInput) any {
		return observations(
			observe("conflict", []int64{e.sqlite},
				say("Ada's load test found no lock errors at 200 writers", e.adaOld),
				say("Bo's found lock errors at 50, so the two may conflict.", e.adaOld, e.boNew)),
			// Ids written into the text as well are cut out and kept once.
			observe("gap", nil, say(fmt.Sprintf("Nobody has checked Gmail after Cy's Outlook.com result [#%d]!", e.cyMail), e.cyMail)),
			observe("discuss", []int64{e.sqlite}, say("Ada's proposal to stay on SQLite is not confirmed yet", e.adaDec)))
	})
	id := e.enqueue()
	if !e.runOnce() || e.job(id).State != "done" {
		t.Fatalf("job = %+v", e.job(id))
	}
	if len(e.s.calls()) != 1 {
		t.Fatalf("%d calls", len(e.s.calls()))
	}
	req := e.s.calls()[0]
	if req.JobKind != llm.Review || req.System != ReviewSystem || req.MaxTokens != ReviewMaxTokens {
		t.Fatalf("request = %s, %d tokens", req.JobKind, req.MaxTokens)
	}
	in := e.s.input(0)
	var ids []int64
	recent := map[int64]bool{}
	for _, en := range in.Entries {
		ids = append(ids, en.ID)
		recent[en.ID] = en.Recent
	}
	if want := []int64{e.adaOld, e.boNew, e.cyMail, e.adaDec}; !slices.Equal(ids, want) {
		t.Fatalf("entries sent = %v, want %v", ids, want)
	}
	if recent[e.adaOld] || !recent[e.boNew] {
		t.Fatalf("recent = %v", recent)
	}
	if len(in.Threads) != 2 || in.Threads[0].ID != e.sqlite || in.Threads[1].ID != e.mail {
		t.Fatalf("threads = %+v", in.Threads)
	}
	for _, en := range in.Entries {
		switch {
		case en.ID == e.adaDec && (en.Decision != "proposed" || en.Kind != "decision"):
			t.Fatalf("decision = %+v", en)
		case en.ID != e.adaDec && en.Decision != "":
			t.Fatalf("not a decision: %+v", en)
		case en.ID == e.adaOld && (en.Author != "ada" || en.Date != "2026-11-29" || en.ThreadID != e.sqlite):
			t.Fatalf("entry = %+v", en)
		}
	}
	raw := string(req.Input)
	for _, not := range []string{"private sqlite draft", "withdrawn sqlite note", "family dentist", "Quiet thread", "DETAIL-"} {
		if strings.Contains(raw, not) {
			t.Fatalf("input holds %q", not)
		}
	}

	got := e.insights(store.InsightQuery{})
	if len(got) != 3 {
		t.Fatalf("insights = %+v", got)
	}
	byKind := map[string]store.Insight{}
	for _, in := range got {
		byKind[in.Kind] = in
	}
	c, g, d := byKind["conflict"], byKind["gap"], byKind["discuss"]
	if want := fmt.Sprintf("Ada's load test found no lock errors at 200 writers [#%d]. Bo's found lock errors at 50, so the two may conflict [#%d, #%d].",
		e.adaOld, e.adaOld, e.boNew); c.Body != want {
		t.Fatalf("conflict body = %q, want %q", c.Body, want)
	}
	if !slices.Equal(c.EntryIDs, []int64{e.adaOld, e.boNew}) || !slices.Equal(c.ThreadIDs, []int64{e.sqlite}) {
		t.Fatalf("conflict = %+v", c)
	}
	if want := fmt.Sprintf("Nobody has checked Gmail after Cy's Outlook.com result [#%d]!", e.cyMail); g.Body != want ||
		!slices.Equal(g.ThreadIDs, []int64{e.mail}) {
		t.Fatalf("gap = %+v", g)
	}
	if !strings.HasSuffix(d.Body, fmt.Sprintf("not confirmed yet [#%d].", e.adaDec)) {
		t.Fatalf("discuss = %q", d.Body)
	}
	if n := e.count(`SELECT COUNT(*) FROM audit WHERE action = 'insight.create' AND via = 'job' AND person_id IS NULL`); n != 3 {
		t.Fatalf("audit rows = %d", n)
	}
	// Review only adds insights.
	if n := e.count(`SELECT COUNT(*) FROM entries WHERE confirmed_by IS NOT NULL`); n != 0 {
		t.Fatal("a decision was confirmed")
	}
	if n := e.count(`SELECT COUNT(*) FROM links`); n != 0 {
		t.Fatal("a link was made")
	}
	if !strings.Contains(e.logs.String(), "3 stored") {
		t.Fatalf("logs = %s", e.logs)
	}
}

// An answer citing an entry or thread it was not sent, or with a sentence
// that is only a citation, is rejected whole: nothing is stored, and the
// queue retries the job.
func TestReviewRejectsInvalidCitations(t *testing.T) {
	for _, name := range []string{"draft", "withdrawn", "no thread", "unknown entry", "thread not sent", "no text", "uncited"} {
		t.Run(name, func(t *testing.T) {
			var e *reviewEnv
			e = newReviewEnv(t, func(reviewInput) any {
				good := observe("gap", nil, say("Gmail is untested", e.cyMail))
				var bad map[string]any
				switch name {
				case "draft":
					bad = observe("overlap", nil, say("Bo's draft repeats Ada", e.adaOld, e.draft))
				case "withdrawn":
					bad = observe("conflict", nil, say("They disagree", e.boNew, e.gone))
				case "no thread":
					bad = observe("gap", nil, say("Cy needs a dentist", e.loose))
				case "unknown entry":
					bad = observe("gap", nil, say("Invented", 9999))
				case "thread not sent":
					bad = observe("gap", []int64{e.quiet}, say("The quiet thread is stuck", e.boNew))
				case "no text":
					bad = observe("gap", nil, say(fmt.Sprintf(" [#%d]. ", e.boNew), e.boNew))
				case "uncited":
					// A sentence resting on no entry: the schema's minItems
					// 1, which the API enforces too.
					bad = observe("gap", nil, say("Gmail is untested", e.cyMail), say("Nobody cares"))
				}
				return observations(good, bad)
			})
			_, err := e.r.Review(context.Background())
			var oe *llm.OutputError
			want := map[string]string{"thread not sent": "cites a thread that was not in the data",
				"no text": "a sentence has no text", "uncited": "does not match the schema"}[name]
			if want == "" {
				want = "cites an entry that was not in the data"
			}
			if !errors.Is(err, llm.ErrBadOutput) || !errors.As(err, &oe) || oe.Reason != want {
				t.Fatalf("err = %v, want %q", err, want)
			}
			if n := e.count(`SELECT COUNT(*) FROM insights`); n != 0 {
				t.Fatalf("%d insights stored", n)
			}
			// Through the queue: retried, not failed.
			id := e.enqueue()
			e.runOnce()
			if j := e.job(id); j.State != "queued" || j.Attempts != 1 || !strings.Contains(j.LastError, "output rejected") {
				t.Fatalf("job = %+v", j)
			}
		})
	}
}

// Overlap and conflict are cross-person: one citing a single person's
// entries is dropped, as is a repeat inside the answer; the rest is kept.
func TestReviewDropsOnePersonConflict(t *testing.T) {
	var e *reviewEnv
	e = newReviewEnv(t, func(reviewInput) any {
		return observations(
			// Ada's newer decision and her older finding: one person.
			observe("conflict", nil, say("Ada's decision may conflict with her own test", e.adaOld, e.adaDec)),
			observe("overlap", nil, say("Bo repeats Bo", e.boNew)),
			observe("conflict", nil, say("Ada and Bo disagree on lock errors", e.adaOld, e.boNew)),
			observe("conflict", nil, say("Same pair again, other words", e.boNew, e.adaOld)),
			observe("gap", nil, say("Only Cy looked at Outlook.com", e.cyMail)),
			observe("discuss", nil, say("Ada's proposal needs a decision", e.adaDec)))
	})
	rv, err := e.r.Review(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rv.Proposed != 6 || len(rv.Stored) != 3 || len(rv.Dropped) != 3 {
		t.Fatalf("reviewed = %s", rv)
	}
	for i, want := range []string{"insight 1 (conflict", "cites one person's entries only", "insight 2 (overlap", "insight 4 (conflict"} {
		if !strings.Contains(strings.Join(rv.Dropped, "; "), want) {
			t.Fatalf("dropped %d: %v lacks %q", i, rv.Dropped, want)
		}
	}
	for _, in := range e.insights(store.InsightQuery{}) {
		if in.Kind == "conflict" && !slices.Equal(in.EntryIDs, []int64{e.adaOld, e.boNew}) {
			t.Fatalf("stored conflict = %+v", in)
		}
	}
}

// Open insights go back in so they are not raised again, and insights
// marked not useful, dismissed or not, go back in as negative examples
// (PRD 7.2); an insight citing an entry withdrawn since goes in neither. An
// answer repeating a stored insight, open or dismissed, stores nothing new.
func TestReviewRepeatsAndNegativeExamples(t *testing.T) {
	var e *reviewEnv
	e = newReviewEnv(t, func(reviewInput) any {
		return observations(
			observe("overlap", nil, say("Ada and Bo both load-tested writers", e.boNew, e.adaOld)),
			observe("gap", nil, say("Nobody tried Gmail", e.cyMail)),
			observe("discuss", nil, say("Ada's proposal needs a decision", e.adaDec)))
	})
	ctx := context.Background()
	job, web := store.Actor{Via: "job"}, store.Actor{PersonID: e.bo.ID, Via: "web"}
	create := func(kind, body string, ids ...int64) store.Insight {
		t.Helper()
		e.clock.Advance(time.Minute)
		in, err := e.st.CreateInsight(ctx, job, store.NewInsight{Kind: kind, Body: body, EntryIDs: ids})
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	open := create("overlap", "Ada and Bo both load-tested writers.", e.adaOld, e.boNew)
	gap := create("gap", "Nobody tried Gmail.", e.cyMail)
	if err := e.st.SetInsightFeedback(ctx, web, gap.ID, store.FeedbackNotUseful); err != nil {
		t.Fatal(err)
	}
	if err := e.st.DismissInsight(ctx, web, gap.ID); err != nil {
		t.Fatal(err)
	}
	noisy := create("conflict", "Ada's decision may contradict Bo.", e.adaDec, e.boNew)
	if err := e.st.SetInsightFeedback(ctx, web, noisy.ID, store.FeedbackNotUseful); err != nil {
		t.Fatal(err)
	}
	handled := create("discuss", "Talk about lock errors.", e.boNew)
	if err := e.st.DismissInsight(ctx, web, handled.ID); err != nil {
		t.Fatal(err)
	}
	// Cites an entry its author withdraws afterwards.
	stale := e.entry(e.cy, "finding", "Cy's sqlite note, withdrawn later", e.sqlite, time.Hour, true)
	leaky := create("overlap", "Cy's note said something private.", stale, e.adaOld)
	if err := e.st.SetInsightFeedback(ctx, web, leaky.ID, store.FeedbackNotUseful); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.WithdrawEntry(ctx, e.cy.ID, stale, "mcp"); err != nil {
		t.Fatal(err)
	}

	rv, err := e.r.Review(ctx)
	if err != nil {
		t.Fatal(err)
	}
	in := e.s.input(0)
	if len(in.OpenInsights) != 1 || in.OpenInsights[0].Body != open.Body || !slices.Equal(in.OpenInsights[0].EntryIDs, open.EntryIDs) {
		t.Fatalf("open insights sent = %+v", in.OpenInsights)
	}
	if len(in.NotUseful) != 2 || in.NotUseful[0].Body != noisy.Body || in.NotUseful[1].Body != gap.Body || in.NotUseful[1].Kind != "gap" {
		t.Fatalf("negative examples sent = %+v", in.NotUseful)
	}
	if strings.Contains(string(e.s.calls()[0].Input), "something private") {
		t.Fatal("an insight citing a withdrawn entry was sent")
	}
	if rv.Repeats != 2 || len(rv.Stored) != 1 || rv.Open != 1 || rv.NotUseful != 2 {
		t.Fatalf("reviewed = %s", rv)
	}
}

// A review refused by the token cap moves to the first scheduled run after
// the cap resets, as the job the scheduler would add, so the scheduler adds
// no second one; then it runs.
func TestReviewCapPostpones(t *testing.T) {
	var e *reviewEnv
	e = newReviewEnv(t, func(reviewInput) any {
		return observations(observe("gap", nil, say("Gmail is untested", e.cyMail)))
	})
	ctx := context.Background()
	caps := llm.Caps{Daily: 300_000, Zone: e.zone}
	_, reset := caps.Day(start) // midnight in India, 18:30 UTC
	e.r.LLM = &llm.Capped{Next: e.s, Caps: caps, Usage: e.st, Now: e.clock.Now}
	if err := e.st.RecordLLMUsage(ctx, string(llm.Place), "test-model-small", 298_000, 0); err != nil {
		t.Fatal(err)
	}
	first := e.enqueue()
	e.runOnce()
	if j := e.job(first); j.State != "done" {
		t.Fatalf("capped job = %+v", j)
	}
	if len(e.s.calls()) != 0 {
		t.Fatal("the model was called over the cap")
	}
	next := reset.Add(2 * time.Hour) // 02:00 in India
	rows, err := e.st.DB.Query(`SELECT id, payload, run_after, state FROM jobs WHERE kind = 'review' AND id != ?`, first)
	if err != nil {
		t.Fatal(err)
	}
	var later []string
	for rows.Next() {
		var id int64
		var payload, after, state string
		if err := rows.Scan(&id, &payload, &after, &state); err != nil {
			t.Fatal(err)
		}
		later = append(later, payload+" "+after+" "+state)
	}
	rows.Close()
	want := fmt.Sprintf(`{"due":"%s"} %s queued`, next.UTC().Format(store.TimeLayout), next.UTC().Format(store.TimeLayout))
	if len(later) != 1 || later[0] != want {
		t.Fatalf("postponed = %v, want %q", later, want)
	}
	if !strings.Contains(e.logs.String(), "postponed by the token cap") {
		t.Fatalf("logs = %s", e.logs)
	}
	// At 02:00 the scheduler finds the run already queued.
	e.clock.Set(next)
	sched := &Scheduler{Queue: e.q, Schedules: []Schedule{ReviewSchedule(e.zone)}, Now: e.clock.Now}
	if added, err := sched.RunOnce(ctx); err != nil || len(added) != 0 {
		t.Fatalf("scheduler added %v, %v", added, err)
	}
	e.runOnce()
	if n := e.count(`SELECT COUNT(*) FROM jobs WHERE kind = 'review' AND state = 'done'`); n != 2 || len(e.s.calls()) != 1 {
		t.Fatalf("%d review jobs done, %d calls", n, len(e.s.calls()))
	}
	if len(e.insights(store.InsightQuery{})) != 1 {
		t.Fatal("the postponed review stored nothing")
	}
}

// With nothing shared in a thread in the window, nothing is sent.
func TestReviewNothingRecent(t *testing.T) {
	e := newReviewEnv(t, nil)
	e.r.LLM = mustNotCall{t}
	e.clock.Advance(30 * 24 * time.Hour)
	rv, err := e.r.Review(context.Background())
	if err != nil || rv.Skipped == "" {
		t.Fatalf("reviewed = %s, %v", rv, err)
	}
}

// With no model configured the job fails at once; the next night tries
// again.
func TestReviewWithoutModel(t *testing.T) {
	e := newReviewEnv(t, nil)
	e.r.LLM = llm.Disabled{}
	id := e.enqueue()
	e.runOnce()
	if j := e.job(id); j.State != "failed" || j.Attempts != 1 {
		t.Fatalf("job = %+v", j)
	}
}

// An entry withdrawn while the model worked takes its insight with it; the
// rest is stored.
func TestReviewEntryWithdrawnMeanwhile(t *testing.T) {
	var e *reviewEnv
	e = newReviewEnv(t, func(reviewInput) any {
		return observations(
			observe("conflict", nil, say("Ada and Bo disagree", e.adaOld, e.boNew)),
			observe("gap", nil, say("Gmail is untested", e.cyMail)))
	})
	e.s.before = func() {
		if _, err := e.st.WithdrawEntry(context.Background(), e.bo.ID, e.boNew, "mcp"); err != nil {
			t.Fatal(err)
		}
	}
	rv, err := e.r.Review(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rv.Late != 1 || len(rv.Stored) != 1 {
		t.Fatalf("reviewed = %s", rv)
	}
}

func TestComposeSentence(t *testing.T) {
	for _, c := range []struct {
		text string
		ids  []int64
		want string
	}{
		{"Bo saw spam at Outlook.com", []int64{12}, "Bo saw spam at Outlook.com [#12]."},
		{"Cold start fell to 2.1 s.", []int64{50, 33, 50}, "Cold start fell to 2.1 s [#33, #50]."},
		{"They may conflict [#30, #40].", nil, "They may conflict [#30, #40]."},
		{"Does anyone own this?", []int64{7}, "Does anyone own this [#7]?"},
		{"  Two\nlines  [12]  here ", []int64{3}, "Two lines here [#3, #12]."},
		{"[#5]", []int64{5}, ""},
	} {
		got, _ := composeSentence(c.text, c.ids)
		if got != c.want {
			t.Errorf("composeSentence(%q, %v) = %q, want %q", c.text, c.ids, got, c.want)
		}
	}
}

func TestReviewScheduleIs0200IndiaTime(t *testing.T) {
	zone, err := time.LoadLocation(TeamZone)
	if err != nil {
		t.Fatal(err)
	}
	s := ReviewSchedule(zone)
	if s.Kind != KindReview {
		t.Fatal(s.Kind)
	}
	// 01:59 India on 10 Dec: the last run was 02:00 on 9 Dec.
	got := s.Last(time.Date(2026, 12, 9, 20, 29, 0, 0, time.UTC))
	if want := time.Date(2026, 12, 8, 20, 30, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("last = %s, want %s", got, want)
	}
}
