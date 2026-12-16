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

// scriptedRefresh answers refresh calls with answer, through a recording
// and llm.Fake, so the schema check and the usage row are real. during, if
// set, runs while the "model works": after the input was read, before the
// answer is applied.
type scriptedRefresh struct {
	t      *testing.T
	dir    string
	usage  llm.UsageRecorder
	answer func(in refreshInput) any
	during func()

	mu   sync.Mutex
	reqs []llm.Request
}

func (s *scriptedRefresh) Complete(ctx context.Context, req llm.Request) (json.RawMessage, llm.Usage, error) {
	s.mu.Lock()
	s.reqs = append(s.reqs, req)
	s.mu.Unlock()
	var in refreshInput
	if err := json.Unmarshal(req.Input, &in); err != nil {
		s.t.Fatalf("input: %v", err)
	}
	out, err := json.Marshal(s.answer(in))
	if err != nil {
		s.t.Fatal(err)
	}
	u := llm.Usage{Model: "test-model-strong", InTokens: int64((len(req.System) + len(req.Input)) / 4), OutTokens: int64(len(out) / 4)}
	if _, err := llm.SaveRecording(s.dir, req.JobKind, req.Input, u, out); err != nil {
		s.t.Fatal(err)
	}
	if s.during != nil {
		s.during()
	}
	return (&llm.Fake{Dir: s.dir, Usage: s.usage}).Complete(ctx, req)
}

func (s *scriptedRefresh) calls() []refreshInput {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []refreshInput
	for _, r := range s.reqs {
		var in refreshInput
		if err := json.Unmarshal(r.Input, &in); err != nil {
			s.t.Fatal(err)
		}
		out = append(out, in)
	}
	return out
}

func cited(text string, ids ...int64) map[string]any {
	if ids == nil {
		ids = []int64{}
	}
	return map[string]any{"text": text, "citations": ids}
}

func section(heading string, sentences ...map[string]any) map[string]any {
	return map[string]any{"heading": heading, "sentences": sentences}
}

func rlink(from, to int64, relation, note string) map[string]any {
	return map[string]any{"from": from, "to": to, "relation": relation, "note": note}
}

func answerOf(sections []map[string]any, questions []map[string]any, links ...map[string]any) map[string]any {
	if questions == nil {
		questions = []map[string]any{}
	}
	if links == nil {
		links = []map[string]any{}
	}
	return map[string]any{"sections": sections, "open_questions": questions, "links": links}
}

// refreshEnv is a jobs env with two people, two threads and a Refresher on
// its queue.
type refreshEnv struct {
	*env
	ada, bo   store.Person
	th, other store.Thread
	r         *Refresher
	n         int
}

func newRefreshEnv(t *testing.T, brain llm.LLM) *refreshEnv {
	t.Helper()
	ctx := context.Background()
	e := &refreshEnv{env: newEnv(t)}
	var err error
	if e.ada, err = e.st.AddPerson(ctx, "ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	if e.bo, err = e.st.AddPerson(ctx, "bo", "bo@example.com"); err != nil {
		t.Fatal(err)
	}
	if e.th, err = e.st.CreateThread(ctx, store.Actor{Via: "job"}, store.NewThread{Title: "Is SQLite enough",
		Objective: "Decide whether one SQLite file carries the hosted product."}); err != nil {
		t.Fatal(err)
	}
	if e.other, err = e.st.CreateThread(ctx, store.Actor{Via: "job"}, store.NewThread{Title: "Offline mode",
		Objective: "Find out whether notes can be edited offline."}); err != nil {
		t.Fatal(err)
	}
	e.r = &Refresher{Store: e.st, LLM: brain, Queue: e.q, Now: e.clock.Now, Logf: e.q.Logf}
	e.q.Handle(KindRefresh, e.r.Handle)
	e.q.Handle(KindRefreshNightly, e.r.HandleNightly)
	return e
}

// add stores one entry by p, shared or a draft, in thread (0: none), and
// drops the place job sharing queued: this env tests refresh only.
func (e *refreshEnv) add(p store.Person, share bool, kind, evidence, title, body string, thread int64) int64 {
	e.t.Helper()
	ctx := context.Background()
	consent := store.ConsentExplicit
	if !share {
		consent = store.ConsentNone
	}
	e.n++
	r, err := e.st.SaveCapture(ctx, store.NewCapture{PersonID: p.ID, Via: "mcp", Source: "claude-chat", Consent: consent,
		Share: share, IdempotencyKey: fmt.Sprintf("r%d", e.n),
		Entries: []store.NewEntry{{Kind: kind, Evidence: evidence, Title: title, Body: body}}})
	if err != nil {
		e.t.Fatal(err)
	}
	id := r.Entries[0].ID
	if thread != 0 {
		if err := e.st.SetEntryThread(ctx, store.Actor{PersonID: p.ID, Via: "web"}, id, thread); err != nil {
			e.t.Fatal(err)
		}
	}
	if _, err := e.st.DB.ExecContext(ctx, `DELETE FROM jobs WHERE kind = 'place'`); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *refreshEnv) thread(id int64) store.Thread {
	e.t.Helper()
	th, err := e.st.Thread(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return th
}

func (e *refreshEnv) refresh() Refreshed {
	e.t.Helper()
	rd, err := e.r.Refresh(context.Background(), e.th.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return rd
}

func (e *refreshEnv) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.st.DB.QueryRow(q, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *refreshEnv) refreshJobs() []store.Job {
	e.t.Helper()
	rows, err := e.st.DB.Query(`SELECT id FROM jobs WHERE kind = 'refresh' ORDER BY id`)
	if err != nil {
		e.t.Fatal(err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			e.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	var out []store.Job
	for _, id := range ids {
		out = append(out, e.job(id))
	}
	return out
}

// sqliteThread fills e.th with three shared entries and a question, plus a
// draft bo put there, an entry ada withdrew, and an entry in the other
// thread.
type sqliteThread struct{ wal, many, few, q, draft, gone, off int64 }

func (e *refreshEnv) sqliteThread() sqliteThread {
	e.t.Helper()
	var s sqliteThread
	s.wal = e.add(e.ada, true, "finding", "tested", "WAL serves 1,200 reads a second", "On the 2-vCPU staging box.", e.th.ID)
	s.many = e.add(e.bo, true, "experiment", "tested", "200 concurrent writers ran with zero lock errors", "k6, 10 minutes.", e.th.ID)
	s.few = e.add(e.ada, true, "experiment", "tested", "Lock errors at 50 concurrent writers", "Sync service, 3% failed.", e.th.ID)
	s.q = e.add(e.bo, true, "question", "observation", "Does WAL hold on the small box?", "Not tested yet.", e.th.ID)
	s.draft = e.add(e.bo, false, "hypothesis", "observation", "Bo's private hunch about busy timeouts", "Only bo sees this.", e.th.ID)
	s.gone = e.add(e.ada, true, "finding", "observation", "Ada's withdrawn note about writers", "Gone.", e.th.ID)
	s.off = e.add(e.bo, true, "finding", "tested", "Safari stored 1 GB offline", "Current iPhone.", e.other.ID)
	if _, err := e.st.WithdrawEntry(context.Background(), e.ada.ID, s.gone, "mcp"); err != nil {
		e.t.Fatal(err)
	}
	// The withdrawal queued job refresh for the thread (PRD 10.5 step 3);
	// these tests queue their own.
	if _, err := e.st.DB.Exec(`DELETE FROM jobs WHERE kind = 'refresh'`); err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (s sqliteThread) answer() map[string]any {
	return answerOf(
		[]map[string]any{section("Load tests",
			cited("WAL served 1,200 reads a second on staging.", s.wal),
			cited("Two tested load tests disagree on concurrent writers; neither is settled.", s.few, s.many))},
		[]map[string]any{cited("Does WAL hold on the small box?", s.q)},
		rlink(s.many, s.few, store.RelContradicts, "May conflict: 200 writers fine, 50 writers failed"))
}

// A refresh sends the thread's shared entries only, renders every sentence
// with its citations, proposes the contradiction as a link, clears stale and
// remembers what it covered; it is not repeated while nothing changes.
func TestRefreshWritesCitedUnderstanding(t *testing.T) {
	s := &scriptedRefresh{t: t, dir: t.TempDir()}
	e := newRefreshEnv(t, s)
	s.usage = e.st
	ids := e.sqliteThread()
	s.answer = func(refreshInput) any { return ids.answer() }

	rd := e.refresh()
	if rd.Sent != 4 || rd.Partial || rd.Sentences != 3 || rd.Rev != 0 || rd.Links != 1 || rd.Dropped != 0 || rd.Late || rd.Stale {
		t.Fatalf("refreshed = %+v", rd)
	}
	in := s.calls()[0]
	var sent []int64
	for _, en := range in.Entries {
		sent = append(sent, en.ID)
	}
	if !slices.Equal(sent, []int64{ids.wal, ids.many, ids.few, ids.q}) || in.Partial || in.PreviousUnderstanding != "" ||
		in.Thread.ID != e.th.ID || in.Thread.Objective == "" {
		t.Fatalf("input = %+v", in)
	}
	raw := string(s.reqs[0].Input)
	for _, never := range []string{"private hunch", "Only bo sees", "withdrawn note", "Safari"} {
		if strings.Contains(raw, never) {
			t.Fatalf("%q was sent to the model", never)
		}
	}
	if q := in.Entries[3]; q.Resolved == nil || *q.Resolved || q.Confirmed != nil {
		t.Fatalf("question = %+v", q)
	}
	if s.reqs[0].System != RefreshSystem || s.reqs[0].JobKind != llm.Refresh || s.reqs[0].MaxTokens != RefreshMaxTokens {
		t.Fatalf("request = %+v", s.reqs[0])
	}

	want := fmt.Sprintf("## Load tests\n- WAL served 1,200 reads a second on staging. [#%d]\n"+
		"- Two tested load tests disagree on concurrent writers; neither is settled. [#%d, #%d]\n"+
		"\n## Open questions\n- Does WAL hold on the small box? [#%d]\n", ids.wal, ids.many, ids.few, ids.q)
	th := e.thread(e.th.ID)
	if th.Understanding != want || th.Stale {
		t.Fatalf("understanding = %q (stale %v), want %q", th.Understanding, th.Stale, want)
	}
	// The symmetric relation is stored newer to older.
	links, err := e.st.Links(context.Background(), store.LinkQuery{ReaderID: e.ada.ID, ThreadID: e.th.ID})
	if err != nil || len(links) != 1 || links[0].From != ids.few || links[0].To != ids.many ||
		links[0].Relation != store.RelContradicts || links[0].Origin != store.OriginAI || links[0].State != store.LinkProposed {
		t.Fatalf("links = %+v, %v", links, err)
	}
	if n := e.count(`SELECT COUNT(*) FROM llm_usage WHERE job_kind = 'refresh' AND model = 'test-model-strong'`); n != 1 {
		t.Fatalf("%d usage rows", n)
	}

	// Not stale: skipped without a call.
	e.r.LLM = mustNotCall{t}
	if rd := e.refresh(); rd.Skipped != "up to date" {
		t.Fatalf("second refresh = %+v", rd)
	}
	// Stale but nothing changed (a mark with no change): cleared without a
	// call, and no revision.
	if err := e.st.MarkThreadStale(context.Background(), e.th.ID); err != nil {
		t.Fatal(err)
	}
	if rd := e.refresh(); !rd.Unchanged || rd.Rev != 0 {
		t.Fatalf("unchanged refresh = %+v", rd)
	}
	if th := e.thread(e.th.ID); th.Stale || th.Understanding != want {
		t.Fatalf("after unchanged refresh: %+v", th)
	}
	if n := e.count(`SELECT COUNT(*) FROM thread_revisions`); n != 0 {
		t.Fatalf("%d revisions", n)
	}
}

// Every sentence must cite entries the model was given: an answer with an
// uncited sentence, a citation of an invented id, a draft, a withdrawn
// entry or another thread's entry, or a citation inside the text, is
// rejected whole, and the queue retries it. Nothing is written.
func TestRefreshRejectsBadCitations(t *testing.T) {
	cases := map[string]struct {
		answer func(ids sqliteThread) any
		reason string
	}{
		"uncited sentence": {func(ids sqliteThread) any {
			return answerOf([]map[string]any{section("Load", cited("Writers are fine."))}, nil)
		}, "does not match the schema"},
		"invented id": {func(ids sqliteThread) any {
			return answerOf([]map[string]any{section("Load", cited("Writers are fine.", ids.wal, 999))}, nil)
		}, "cites an entry that was not in the input"},
		"draft": {func(ids sqliteThread) any {
			return answerOf([]map[string]any{section("Load", cited("Busy timeouts help.", ids.draft))}, nil)
		}, "cites an entry that was not in the input"},
		"withdrawn": {func(ids sqliteThread) any {
			return answerOf([]map[string]any{section("Load", cited("Writers are fine.", ids.gone))}, nil)
		}, "cites an entry that was not in the input"},
		"other thread": {func(ids sqliteThread) any {
			return answerOf([]map[string]any{section("Load", cited("Safari is fine.", ids.off))}, nil)
		}, "cites an entry that was not in the input"},
		"uncited open question": {func(ids sqliteThread) any {
			return answerOf([]map[string]any{section("Load", cited("WAL is fast.", ids.wal))},
				[]map[string]any{cited("What about writes?")})
		}, "does not match the schema"},
		// Ids written in the text are repaired (TestRepairCites); this
		// form is not.
		"citation the repair cannot take out": {func(ids sqliteThread) any {
			return answerOf([]map[string]any{section("Load", cited("WAL is fast in C# 10.", ids.wal))}, nil)
		}, "carries a citation in its text"},
		"no sections": {func(ids sqliteThread) any {
			return answerOf([]map[string]any{}, nil)
		}, "does not match the schema"},
		"empty heading": {func(ids sqliteThread) any {
			return answerOf([]map[string]any{section("  ", cited("WAL is fast.", ids.wal))}, nil)
		}, "a section has no heading"},
		"blank sentence": {func(ids sqliteThread) any {
			return answerOf([]map[string]any{section("Load", cited(" \n ", ids.wal))}, nil)
		}, "a sentence is empty"},
		"other relation": {func(ids sqliteThread) any {
			return answerOf([]map[string]any{section("Load", cited("WAL is fast.", ids.wal))}, nil,
				rlink(ids.wal, ids.few, "supports", "x"))
		}, "does not match the schema"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := &scriptedRefresh{t: t, dir: t.TempDir()}
			e := newRefreshEnv(t, s)
			s.usage = e.st
			ids := e.sqliteThread()
			s.answer = func(refreshInput) any { return c.answer(ids) }
			_, err := e.r.Refresh(context.Background(), e.th.ID)
			if !errors.Is(err, llm.ErrBadOutput) || !strings.Contains(err.Error(), c.reason) {
				t.Fatalf("err = %v, want a rejection for %q", err, c.reason)
			}
			th := e.thread(e.th.ID)
			if th.Understanding != "" || !th.Stale {
				t.Fatalf("thread = %+v", th)
			}
			if n := e.count(`SELECT COUNT(*) FROM links`); n != 0 {
				t.Fatalf("%d links", n)
			}
			// Through the queue: retried later, with no entry text in the
			// stored error.
			if _, err := e.q.Enqueue(context.Background(), KindRefresh, RefreshPayload{ThreadID: e.th.ID}, start); err != nil {
				t.Fatal(err)
			}
			e.runOnce()
			j := e.refreshJobs()[0]
			if j.State != "queued" || j.Attempts != 1 || !strings.Contains(j.LastError, c.reason) ||
				strings.Contains(j.LastError, "WAL") || strings.Contains(j.LastError, "999") {
				t.Fatalf("job = %+v", j)
			}
		})
	}
}

// Links whose ends were not in the input, a link to itself, a repeat, and a
// link the thread already has the other way round are dropped; the rest
// are proposed.
func TestRefreshLinksChecked(t *testing.T) {
	s := &scriptedRefresh{t: t, dir: t.TempDir()}
	e := newRefreshEnv(t, s)
	s.usage = e.st
	ids := e.sqliteThread()
	if _, err := e.st.CreateLink(context.Background(), store.Actor{PersonID: e.bo.ID, Via: "web"},
		store.NewLink{From: ids.wal, To: ids.many, Relation: store.RelDuplicates, Origin: store.OriginHuman, State: store.LinkConfirmed}); err != nil {
		t.Fatal(err)
	}
	s.answer = func(in refreshInput) any {
		if len(in.Links) != 1 || in.Links[0].From != ids.wal || in.Links[0].State != store.LinkConfirmed {
			t.Errorf("input links = %+v", in.Links)
		}
		return answerOf([]map[string]any{section("Load", cited("WAL is fast.", ids.wal))}, nil,
			rlink(ids.many, ids.few, store.RelContradicts, "ok"),
			rlink(ids.few, ids.many, store.RelContradicts, "repeat, reversed"),
			rlink(ids.many, ids.wal, store.RelDuplicates, "exists the other way round"),
			rlink(ids.wal, ids.wal, store.RelDuplicates, "itself"),
			rlink(ids.wal, ids.off, store.RelSupersedes, "other thread"),
			rlink(ids.wal, ids.gone, store.RelSupersedes, "withdrawn"),
			rlink(ids.q, 999, store.RelSupersedes, "invented"),
			rlink(ids.few, ids.wal, store.RelSupersedes, "a newer result"))
	}
	rd := e.refresh()
	if rd.Links != 2 || rd.Dropped != 6 {
		t.Fatalf("refreshed = %+v", rd)
	}
	if n := e.count(`SELECT COUNT(*) FROM links WHERE origin = 'ai' AND state = 'proposed'`); n != 2 {
		t.Fatalf("%d proposals", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM links WHERE from_entry = ? AND to_entry = ? AND relation = 'supersedes'`, ids.few, ids.wal); n != 1 {
		t.Fatal("the supersedes link from the newer entry was not stored as proposed")
	}
}

// PRD 17, M3: withdrawing an entry removes it from the understanding within
// one refresh. The withdrawal takes the sentences citing it out of the
// understanding at once (PRD 10.5) and marks the thread stale with a refresh
// queued; the next refresh sends neither the entry nor any sentence that
// cited it, rejects an answer that cites it, and keeps the text it replaces,
// already without them, as a revision: the text that cited the entry is
// never kept.
func TestRefreshWithdrawalWithinOneRefresh(t *testing.T) {
	s := &scriptedRefresh{t: t, dir: t.TempDir()}
	e := newRefreshEnv(t, s)
	s.usage = e.st
	ids := e.sqliteThread()
	s.answer = func(refreshInput) any { return ids.answer() }
	e.refresh()
	first := e.thread(e.th.ID).Understanding
	if !strings.Contains(first, fmt.Sprintf("#%d]", ids.wal)) {
		t.Fatalf("first understanding does not cite %d: %q", ids.wal, first)
	}

	if _, err := e.st.WithdrawEntry(context.Background(), e.ada.ID, ids.wal, "mcp"); err != nil {
		t.Fatal(err)
	}
	cleaned := e.thread(e.th.ID)
	if !cleaned.Stale {
		t.Fatal("withdrawal left the thread fresh")
	}
	if want := store.ScrubWithdrawn(first, ids.wal); cleaned.Understanding != want ||
		strings.Contains(cleaned.Understanding, "WAL served") {
		t.Fatalf("understanding after the withdrawal = %q, want %q", cleaned.Understanding, want)
	}
	// A model that still cites the withdrawn entry is refused.
	if _, err := e.r.Refresh(context.Background(), e.th.ID); !errors.Is(err, llm.ErrBadOutput) {
		t.Fatalf("answer citing the withdrawn entry: %v", err)
	}
	s.answer = func(in refreshInput) any {
		return answerOf([]map[string]any{section("Load tests",
			cited("Two tested load tests disagree on concurrent writers; neither is settled yet.", ids.few, ids.many))},
			[]map[string]any{cited("Does WAL hold on the small box?", ids.q)})
	}
	rd := e.refresh()
	if rd.Rev != 1 || rd.Stale {
		t.Fatalf("refreshed = %+v", rd)
	}
	for _, in := range s.calls()[1:] {
		raw, _ := json.Marshal(in)
		if strings.Contains(string(raw), fmt.Sprintf("#%d]", ids.wal)) || strings.Contains(string(raw), "1,200") ||
			strings.Contains(in.PreviousUnderstanding, "WAL served") {
			t.Fatalf("the withdrawn entry reached the model: %s", raw)
		}
		if !strings.Contains(in.PreviousUnderstanding, "disagree on concurrent writers") {
			t.Fatalf("previous understanding lost the other sentences: %q", in.PreviousUnderstanding)
		}
	}
	th := e.thread(e.th.ID)
	for _, sen := range parseUnderstanding(th.Understanding) {
		if slices.Contains(sen.cites, ids.wal) {
			t.Fatalf("understanding still cites the withdrawn entry: %q", th.Understanding)
		}
	}
	revs, err := e.st.ThreadRevisions(context.Background(), e.th.ID, 5)
	if err != nil || len(revs) != 1 || revs[0].Understanding != cleaned.Understanding {
		t.Fatalf("revisions = %+v, %v", revs, err)
	}
}

// The race guard: an entry that joins, is corrected or is withdrawn while
// the model works leaves the thread stale and unwritten, and the job is
// retried against the thread as it is then.
func TestRefreshThreadChangedWhileModelWorked(t *testing.T) {
	ctx := context.Background()
	for name, change := range map[string]func(e *refreshEnv, ids sqliteThread){
		"entry joined": func(e *refreshEnv, ids sqliteThread) {
			e.add(e.bo, true, "finding", "tested", "Busy timeout of 5 s removed the lock errors", "Retest.", e.th.ID)
		},
		"entry corrected": func(e *refreshEnv, ids sqliteThread) {
			body := "Sync service, 3.1% failed."
			if _, err := e.st.CorrectEntry(ctx, store.Correction{PersonID: e.ada.ID, EntryID: ids.few, Via: "mcp", Body: &body}); err != nil {
				e.t.Fatal(err)
			}
		},
		"cited entry withdrawn": func(e *refreshEnv, ids sqliteThread) {
			if _, err := e.st.WithdrawEntry(ctx, e.ada.ID, ids.wal, "mcp"); err != nil {
				e.t.Fatal(err)
			}
		},
		"draft shared": func(e *refreshEnv, ids sqliteThread) {
			if _, err := e.st.ShareDraft(ctx, e.bo.ID, ids.draft, "web"); err != nil {
				e.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := &scriptedRefresh{t: t, dir: t.TempDir()}
			e := newRefreshEnv(t, s)
			s.usage = e.st
			ids := e.sqliteThread()
			s.answer = func(refreshInput) any { return ids.answer() }
			s.during = func() { change(e, ids) }
			if _, err := e.q.Enqueue(ctx, KindRefresh, RefreshPayload{ThreadID: e.th.ID}, start); err != nil {
				t.Fatal(err)
			}
			e.runOnce()
			th := e.thread(e.th.ID)
			if th.Understanding != "" || !th.Stale {
				t.Fatalf("thread = %+v", th)
			}
			if n := e.count(`SELECT COUNT(*) FROM links`); n != 0 {
				t.Fatalf("%d links", n)
			}
			j := e.refreshJobs()[0]
			if j.State != "queued" || !strings.Contains(j.LastError, "changed while the model worked") {
				t.Fatalf("job = %+v", j)
			}
		})
	}
}

// A refresh refused by the token cap (llm.Capped, PRD 7.3) waits for the cap
// to reset in a new job, and runs then: not retried within the day, not
// lost, and not queued twice by the nightly sweep.
func TestRefreshCapPostpones(t *testing.T) {
	s := &scriptedRefresh{t: t, dir: t.TempDir()}
	e := newRefreshEnv(t, nil)
	s.usage = e.st
	ids := e.sqliteThread()
	s.answer = func(refreshInput) any { return ids.answer() }
	ctx := context.Background()
	zone, err := time.LoadLocation(TeamZone)
	if err != nil {
		t.Fatal(err)
	}
	caps := llm.Caps{Daily: 300_000, Kind: map[llm.JobKind]int64{llm.Refresh: 80_000}, Zone: zone}
	_, reset := caps.Day(start)
	e.r.LLM = &llm.Capped{Next: s, Caps: caps, Usage: e.st, Now: e.clock.Now}
	// Today's refreshes used nearly all of refresh's own cap.
	if err := e.st.RecordLLMUsage(ctx, string(llm.Refresh), "test-model-strong", 75_000, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := e.q.Enqueue(ctx, KindRefresh, RefreshPayload{ThreadID: e.th.ID}, start); err != nil {
		t.Fatal(err)
	}
	e.runOnce()
	jobs := e.refreshJobs()
	if len(jobs) != 2 || jobs[0].State != "done" || jobs[1].State != "queued" ||
		jobs[1].RunAfter != reset.UTC().Format(store.TimeLayout) || jobs[1].Payload != fmt.Sprintf(`{"thread_id":%d,"try":1}`, e.th.ID) {
		t.Fatalf("jobs = %+v", jobs)
	}
	if len(s.calls()) != 0 || !strings.Contains(e.logs.String(), "postponed by the token cap") {
		t.Fatalf("calls %d, logs %s", len(s.calls()), e.logs)
	}
	// The sweep does not queue the thread again while that job waits.
	if n, err := EnqueueStale(ctx, e.st, e.clock.Now()); err != nil || n != 1 {
		t.Fatalf("sweep queued %d, %v (want only the other thread)", n, err)
	}
	if _, err := e.st.DB.ExecContext(ctx, `DELETE FROM jobs WHERE payload = ?`, fmt.Sprintf(`{"thread_id":%d}`, e.other.ID)); err != nil {
		t.Fatal(err)
	}
	e.clock.Set(reset.Add(-time.Minute))
	if e.runOnce() {
		t.Fatal("a job ran before the cap reset")
	}
	e.clock.Set(reset)
	e.runOnce()
	if th := e.thread(e.th.ID); th.Stale || th.Understanding == "" {
		t.Fatalf("thread after the reset = %+v", th)
	}
}

// With no model configured the job fails at once and the thread stays stale
// for the next nightly run.
func TestRefreshNotConfigured(t *testing.T) {
	e := newRefreshEnv(t, llm.Disabled{})
	e.sqliteThread()
	if _, err := e.q.Enqueue(context.Background(), KindRefresh, RefreshPayload{ThreadID: e.th.ID}, start); err != nil {
		t.Fatal(err)
	}
	e.runOnce()
	j := e.refreshJobs()[0]
	if j.State != "failed" || j.Attempts != 1 || !strings.Contains(j.LastError, "no LLM configured") ||
		!strings.Contains(j.LastError, "stays stale") {
		t.Fatalf("job = %+v", j)
	}
	if !e.thread(e.th.ID).Stale {
		t.Fatal("thread not stale")
	}
}

func TestRefreshBadPayload(t *testing.T) {
	e := newRefreshEnv(t, mustNotCall{t})
	id, err := e.q.Enqueue(context.Background(), KindRefresh, map[string]any{"thread": 1}, start)
	if err != nil {
		t.Fatal(err)
	}
	e.runOnce()
	if j := e.job(id); j.State != "failed" || j.Attempts != 1 {
		t.Fatalf("job = %+v", j)
	}
}

// A thread whose shared entries are all gone gets an empty understanding,
// and no call.
func TestRefreshEmptiedThread(t *testing.T) {
	s := &scriptedRefresh{t: t, dir: t.TempDir()}
	e := newRefreshEnv(t, s)
	s.usage = e.st
	id := e.add(e.ada, true, "finding", "tested", "WAL serves 1,200 reads a second", "Staging.", e.th.ID)
	s.answer = func(refreshInput) any {
		return answerOf([]map[string]any{section("Load", cited("WAL is fast.", id))}, nil)
	}
	e.refresh()
	if _, err := e.st.WithdrawEntry(context.Background(), e.ada.ID, id, "mcp"); err != nil {
		t.Fatal(err)
	}
	// The withdrawal already took its sentence out, leaving nothing to keep
	// as a revision.
	e.r.LLM = mustNotCall{t}
	if rd := e.refresh(); !rd.Emptied || rd.Rev != 0 {
		t.Fatalf("refreshed = %+v", rd)
	}
	if th := e.thread(e.th.ID); th.Understanding != "" || th.Stale {
		t.Fatalf("thread = %+v", th)
	}
}

// PRD 7.2: a thread of 60 entries or more is sent as its previous
// understanding plus the entries new or changed since (here with the limit
// lowered to 3). A large first refresh goes in parts, each queuing the next;
// a correction later sends only the corrected entry; a withdrawal with
// nothing new needs no call.
func TestRefreshIncremental(t *testing.T) {
	s := &scriptedRefresh{t: t, dir: t.TempDir()}
	e := newRefreshEnv(t, s)
	s.usage = e.st
	e.r.FullLimit = 3
	ctx := context.Background()
	var ids []int64
	for i, who := range []store.Person{e.ada, e.bo, e.ada, e.bo} {
		ids = append(ids, e.add(who, true, "finding", "tested", fmt.Sprintf("Load test %d", i+1), fmt.Sprintf("Result %d.", i+1), e.th.ID))
		e.clock.Advance(time.Minute)
	}
	// Each answer cites every entry it was given, and keeps every sentence
	// of the previous understanding.
	s.answer = func(in refreshInput) any {
		var sens []map[string]any
		for _, p := range parseUnderstanding(in.PreviousUnderstanding) {
			sens = append(sens, cited(p.text, p.cites...))
		}
		for _, en := range in.Entries {
			sens = append(sens, cited(en.Title+": "+en.Body, en.ID))
		}
		return answerOf([]map[string]any{section("Load", sens...)}, nil)
	}
	sent := func(n int) []int64 {
		var out []int64
		for _, en := range s.calls()[n].Entries {
			out = append(out, en.ID)
		}
		return out
	}

	if _, err := e.q.Enqueue(ctx, KindRefresh, RefreshPayload{ThreadID: e.th.ID}, e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	e.runOnce()
	if !s.calls()[0].Partial || !slices.Equal(sent(0), ids[:3]) || !e.thread(e.th.ID).Stale {
		t.Fatalf("first part: sent %v, partial %v", sent(0), s.calls()[0].Partial)
	}
	// The next part was queued at once and sends the fourth entry only,
	// with the understanding so far.
	e.runOnce()
	if !slices.Equal(sent(1), ids[3:]) || len(parseUnderstanding(s.calls()[1].PreviousUnderstanding)) != 3 {
		t.Fatalf("second part: sent %v, previous %q", sent(1), s.calls()[1].PreviousUnderstanding)
	}
	if th := e.thread(e.th.ID); th.Stale || len(parseUnderstanding(th.Understanding)) != 4 {
		t.Fatalf("after both parts: %+v", th)
	}
	if e.runOnce() {
		t.Fatal("a third part ran")
	}

	// A correction to the first entry sends that entry only.
	body := "Result 1, retested."
	if _, err := e.st.CorrectEntry(ctx, store.Correction{PersonID: e.ada.ID, EntryID: ids[0], Via: "mcp", Body: &body}); err != nil {
		t.Fatal(err)
	}
	e.refresh()
	if !slices.Equal(sent(2), ids[:1]) || s.calls()[2].Entries[0].Body != body {
		t.Fatalf("after the correction: sent %v", sent(2))
	}

	// A withdrawal with nothing new or changed: the previous understanding
	// without the withdrawn entry's sentences, no call. The withdrawal took
	// them out already (PRD 10.5), so the refresh saves no revision: the
	// text that cited the entry is never kept.
	if _, err := e.st.WithdrawEntry(ctx, e.bo.ID, ids[1], "mcp"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(e.thread(e.th.ID).Understanding, "Result 2") {
		t.Fatal("the withdrawal left the entry's sentence in the understanding")
	}
	if n := e.count(`SELECT COUNT(*) FROM jobs WHERE kind = 'refresh' AND state = 'queued'`); n != 1 {
		t.Fatalf("%d refresh jobs queued by the withdrawal, want 1", n)
	}
	e.r.LLM = mustNotCall{t}
	rd := e.refresh()
	if rd.Sent != 0 || !rd.Partial || rd.Stale || rd.Rev != 0 {
		t.Fatalf("withdrawal refresh = %+v", rd)
	}
	th := e.thread(e.th.ID)
	for _, sen := range parseUnderstanding(th.Understanding) {
		if slices.Contains(sen.cites, ids[1]) {
			t.Fatalf("still cites the withdrawn entry: %q", th.Understanding)
		}
	}
	if th.Stale || strings.Contains(th.Understanding, "Result 2") {
		t.Fatalf("thread = %+v", th)
	}
}

// The nightly refresh runs at 00:30 India time and queues one refresh per
// stale thread, once; on demand, one thread is queued unless it is up to
// date or already queued.
func TestRefreshNightlyAndOnDemand(t *testing.T) {
	e := newRefreshEnv(t, mustNotCall{t})
	ctx := context.Background()
	zone, err := time.LoadLocation(TeamZone)
	if err != nil {
		t.Fatal(err)
	}
	sched := RefreshSchedule(zone)
	// start is 17:30 India time on 9 Dec; the last 00:30 was that morning.
	if got, want := sched.Last(start), time.Date(2026, 12, 9, 0, 30, 0, 0, zone); !got.Equal(want) || sched.Kind != KindRefreshNightly {
		t.Fatalf("last nightly = %v, want %v", got, want)
	}
	e.add(e.ada, true, "finding", "tested", "One", "b", e.th.ID)
	if got, err := EnqueueRefresh(ctx, e.st, e.other.ID, start); err != nil || got != RefreshUpToDate {
		t.Fatalf("fresh thread: %q, %v", got, err)
	}
	if got, err := EnqueueRefresh(ctx, e.st, e.th.ID, start); err != nil || got != RefreshQueued {
		t.Fatalf("stale thread: %q, %v", got, err)
	}
	if got, err := EnqueueRefresh(ctx, e.st, e.th.ID, start); err != nil || got != RefreshPending {
		t.Fatalf("queued thread: %q, %v", got, err)
	}
	if _, err := EnqueueRefresh(ctx, e.st, 999, start); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown thread: %v", err)
	}
	// The nightly job queues nothing more: the one stale thread has a job.
	sc := e.scheduler(sched)
	if added := e.schedule(sc); len(added) != 1 {
		t.Fatalf("scheduled %v", added)
	}
	e.add(e.bo, true, "finding", "tested", "Two", "b", e.other.ID)
	var nightly int64
	if err := e.st.DB.QueryRow(`SELECT id FROM jobs WHERE kind = ?`, KindRefreshNightly).Scan(&nightly); err != nil {
		t.Fatal(err)
	}
	if ran, err := e.q.RunOnce(ctx); err != nil || !ran {
		t.Fatalf("run: %v %v", ran, err)
	}
	if j := e.job(nightly); j.State != "done" || !strings.Contains(e.logs.String(), "refresh: 1 stale threads queued") {
		t.Fatalf("nightly job = %+v, logs %s", j, e.logs)
	}
	if n := e.count(`SELECT COUNT(*) FROM jobs WHERE kind = 'refresh' AND state = 'queued'`); n != 2 {
		t.Fatalf("%d refresh jobs queued, want one per stale thread", n)
	}
}

// The understanding's format reads back, and scrubbing keeps only sentences
// whose citations are all kept, with their headings.
func TestScrubUnderstanding(t *testing.T) {
	md := "## Load\n- WAL is fast. [#1]\n- Writers disagree. [#2, #3]\n\n## Gone\n- Only the withdrawn one. [#4]\n" +
		"not a sentence [#1]\n- no citation\n\n## Open questions\n- Small box? [#3]\n"
	got := scrubUnderstanding(md, map[int64]bool{1: true, 3: true})
	want := "## Load\n- WAL is fast. [#1]\n\n## Open questions\n- Small box? [#3]\n"
	if got != want {
		t.Fatalf("scrubbed = %q, want %q", got, want)
	}
	if scrubUnderstanding(md, map[int64]bool{}) != "" || scrubUnderstanding("", nil) != "" {
		t.Fatal("nothing kept should be empty")
	}
	ss := parseUnderstanding(md)
	if len(ss) != 4 || !slices.Equal(ss[1].cites, []int64{2, 3}) || ss[1].text != "Writers disagree." {
		t.Fatalf("parsed = %+v", ss)
	}
	// What render writes, parse reads back.
	a := refreshAnswer{sections: []refreshSection{{heading: "H", sentences: []citedSentence{{text: "A b.", cites: []int64{5, 12}}}}}}
	if p := parseUnderstanding(a.render()); len(p) != 1 || p[0].text != "A b." || !slices.Equal(p[0].cites, []int64{5, 12}) {
		t.Fatalf("round trip = %+v", p)
	}
}

// The schema keeps to what structured outputs accept: an object at the
// root, every object closed, no union types, lowercase one-word enums, and
// minItems only 0 or 1 on the wire.
func TestRefreshSchemaShape(t *testing.T) {
	var m map[string]any
	if err := json.Unmarshal([]byte(refreshSchemaText), &m); err != nil {
		t.Fatal(err)
	}
	if m["type"] != "object" {
		t.Fatal("root is not an object")
	}
	for _, bad := range []string{`"null"`, "anyOf", "oneOf", "$ref"} {
		if strings.Contains(refreshSchemaText, bad) {
			t.Fatalf("%s in the schema", bad)
		}
	}
	for _, v := range []string{"contradicts", "duplicates", "supersedes"} {
		if strings.ToLower(v) != v || strings.ContainsAny(v, " _-") {
			t.Fatalf("enum value %q", v)
		}
	}
	// Every sentence needs a citation, on the wire too.
	if !strings.Contains(refreshSentenceSchema, `"minItems": 1`) {
		t.Fatal("citations have no minItems")
	}
}

// Citations the model wrote into its text are moved to the citations instead
// of costing the whole answer: a citation list's ids are cited and checked,
// a "#N" naming an entry the model was given is cited too (so withdrawing N
// still drops the sentence), and any other "#N" loses its "#".
func TestRepairCites(t *testing.T) {
	given := func(id int64) bool { return id == 1 || id == 2 }
	cases := []struct {
		text      string
		cites     []int64
		wantText  string
		wantCites []int64
		why       string
	}{
		{"WAL is fast.", []int64{1}, "WAL is fast.", []int64{1}, ""},
		{"WAL is fast [#2].", []int64{1}, "WAL is fast.", []int64{1, 2}, ""},
		{"WAL is fast (#1, #2), on staging.", []int64{1}, "WAL is fast, on staging.", []int64{1, 2}, ""},
		{"As #2 shows, WAL is fast.", []int64{1}, "As 2 shows, WAL is fast.", []int64{1, 2}, ""},
		{"PR #55 made WAL the default.", []int64{1}, "PR 55 made WAL the default.", []int64{1}, ""},
		// Forms this team's own entries use: ids the model was not given
		// are not cited, ids it was given are.
		{"PRs #55–#69 were merged.", []int64{1}, "PRs 55–69 were merged.", []int64{1}, ""},
		{"The stylesheet URL is versioned (answers #356).", []int64{1}, "The stylesheet URL is versioned (answers 356).", []int64{1}, ""},
		{"Entries from #341 onward have no thread.", []int64{1}, "Entries from 341 onward have no thread.", []int64{1}, ""},
		{"Entry #2 supersedes #1.", []int64{1}, "Entry 2 supersedes 1.", []int64{1, 2}, ""},
		{"Restore carries withdrawals over (#63).", []int64{2}, "Restore carries withdrawals over.", []int64{2}, ""},
		{"WAL is fast [#999, #1].", []int64{2}, "WAL is fast.", []int64{1, 2}, ""},
		// An id in the citations themselves is checked as before.
		{"WAL is fast.", []int64{1, 999}, "", nil, "a sentence cites an entry that was not in the input"},
		{"[#1]", []int64{1}, "", nil, "a sentence is empty"},
		{"Built with C# 10.", []int64{1}, "", nil, "a sentence carries a citation in its text"},
	}
	for _, c := range cases {
		got, why := checkCitable(refreshCitable{Text: c.text, Citations: c.cites}, given)
		if why != c.why || got.text != c.wantText || !slices.Equal(got.cites, c.wantCites) {
			t.Errorf("checkCitable(%q, %v) = %q %v %q, want %q %v %q", c.text, c.cites, got.text, got.cites, why,
				c.wantText, c.wantCites, c.why)
		}
	}
	for h, want := range map[string]string{"Load tests [#1]": "Load tests", "What #2 found": "What 2 found", "Load": "Load",
		"PRs #55–#69": "PRs 55–69"} {
		if got, why := checkHeading(h); got != want || why != "" {
			t.Errorf("checkHeading(%q) = %q %q, want %q", h, got, why, want)
		}
	}
}

// A repaired answer is written, with the moved citation in the citation list.
func TestRefreshRepairsCitationInText(t *testing.T) {
	s := &scriptedRefresh{t: t, dir: t.TempDir()}
	e := newRefreshEnv(t, s)
	s.usage = e.st
	ids := e.sqliteThread()
	s.answer = func(refreshInput) any {
		return answerOf([]map[string]any{section(fmt.Sprintf("Load [#%d]", ids.wal),
			cited(fmt.Sprintf("WAL served 1,200 reads a second [#%d].", ids.wal), ids.few))}, nil)
	}
	if rd := e.refresh(); rd.Sentences != 1 || rd.Late {
		t.Fatalf("refreshed = %+v", rd)
	}
	lo, hi := min(ids.wal, ids.few), max(ids.wal, ids.few)
	want := fmt.Sprintf("## Load\n- WAL served 1,200 reads a second. [#%d, #%d]\n", lo, hi)
	if th := e.thread(e.th.ID); th.Understanding != want || th.Stale {
		t.Fatalf("understanding = %q (stale %v), want %q", th.Understanding, th.Stale, want)
	}
}

// A refresh job pays for at most RefreshRejectTries rejected answers; then
// it fails for good and the thread stays stale for the nightly refresh.
func TestRefreshRejectedAnswerBounded(t *testing.T) {
	s := &scriptedRefresh{t: t, dir: t.TempDir()}
	e := newRefreshEnv(t, s)
	s.usage = e.st
	ids := e.sqliteThread()
	s.answer = func(refreshInput) any {
		return answerOf([]map[string]any{section("Load", cited("Writers are fine.", ids.wal, 999))}, nil)
	}
	if _, err := e.q.Enqueue(context.Background(), KindRefresh, RefreshPayload{ThreadID: e.th.ID}, start); err != nil {
		t.Fatal(err)
	}
	e.runOnce()
	if j := e.refreshJobs()[0]; j.State != "queued" || j.Attempts != 1 {
		t.Fatalf("job after the first rejection = %+v", j)
	}
	e.clock.Set(e.clock.Now().Add(Backoff(1)))
	e.runOnce()
	j := e.refreshJobs()[0]
	if j.State != "failed" || j.Attempts != RefreshRejectTries || !strings.Contains(j.LastError, "given up after 2 tries") {
		t.Fatalf("job after the second rejection = %+v", j)
	}
	if n := len(s.calls()); n != RefreshRejectTries {
		t.Fatalf("%d calls, want %d", n, RefreshRejectTries)
	}
	if th := e.thread(e.th.ID); !th.Stale {
		t.Fatal("thread no longer stale")
	}
}
