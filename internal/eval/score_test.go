package eval

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/jobs"
	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/seed"
	"github.com/tushardhara/nomiso/internal/store"
)

// The scorecard's arithmetic, on facts built by hand from the answer key:
// each check passes on what it should, fails on a miss, and is NOT
// EVALUATED, never PASS, when it has nothing to judge.

// testFacts is the m2 dataset as a perfect run would leave it: every
// shared entry at its id in an empty database, in its expected thread.
func testFacts(t *testing.T) (*facts, *snapshot) {
	t.Helper()
	ds := seed.M2()
	key := ds.AnswerKey()
	sc, err := ScenarioFor(ds, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	f := &facts{ds: ds, key: key, ids: map[string]int64{}, sc: sc, placed: true}
	threads := map[string]int64{}
	for _, th := range key.Threads {
		threads[th.Slug] = th.FreshID
	}
	s := &snapshot{heads: map[int64]store.EntryHead{}, subjects: map[string]store.PlaceSubject{}, revisions: map[int64][]store.Revision{}}
	for _, e := range key.Entries {
		if e.Outcome != seed.OutcomeShared {
			continue
		}
		f.ids[e.Key] = e.FreshID
		s.heads[e.FreshID] = store.EntryHead{ID: e.FreshID, Author: e.Author, Title: e.Title, ThreadID: threads[e.Thread]}
		s.subjects[e.Key] = store.PlaceSubject{ID: e.FreshID, Status: store.StatusShared, ThreadID: threads[e.Thread], PlacedAt: "x"}
	}
	for _, th := range key.Threads {
		s.threads = append(s.threads, store.ThreadSummary{Thread: store.Thread{ID: th.FreshID, Title: th.Title}})
	}
	f.before, f.snap = s, s
	return f, s
}

func (f *facts) id(t *testing.T, k string) int64 {
	t.Helper()
	id, ok := f.ids[k]
	if !ok {
		t.Fatalf("no shared entry %s", k)
	}
	return id
}

// threadOf is the thread an entry is in, in s.
func threadOf(s *snapshot, id int64) int64 { return s.heads[id].ThreadID }

// understand sets the understanding of the thread of the first entry each
// sentence cites.
func understand(s *snapshot, sentences ...sentence) {
	for _, sn := range sentences {
		tid := threadOf(s, sn.cites[0])
		for i := range s.threads {
			if s.threads[i].ID == tid {
				s.threads[i].Understanding += "- " + sn.text + " " + citeList(sn.cites) + "\n"
				s.threads[i].Entries++
			}
		}
	}
}

func citeList(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = "#" + itoa(id)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func itoa(id int64) string { return strconv.FormatInt(id, 10) }

func wantStatus(t *testing.T, c Check, want Status) {
	t.Helper()
	if c.Status != want {
		t.Fatalf("%s: %s, want %s\n  %s", c.ID, c.Status, want, strings.Join(c.Evidence, "\n  "))
	}
}

func TestCountAndPassed(t *testing.T) {
	card := Scorecard{Checks: []Check{{Status: Pass}, {Status: Pass}}}
	if p, f, n := card.Count(); p != 2 || f != 0 || n != 0 || !card.Passed() {
		t.Fatalf("all pass: %d %d %d %v", p, f, n, card.Passed())
	}
	card.Checks = append(card.Checks, Check{Status: NotEvaluated})
	if p, f, n := card.Count(); p != 2 || f != 0 || n != 1 || card.Passed() {
		t.Fatalf("one not evaluated counts against: %d %d %d %v", p, f, n, card.Passed())
	}
	card.Checks = append(card.Checks, Check{Status: Fail})
	if _, f, _ := card.Count(); f != 1 || card.Passed() {
		t.Fatal("a fail passed")
	}
	if (Scorecard{}).Passed() {
		t.Fatal("no checks passed")
	}
	for _, c := range []struct {
		failed, unjudged bool
		want             Status
	}{{false, false, Pass}, {false, true, NotEvaluated}, {true, true, Fail}, {true, false, Fail}} {
		var ch Check
		ch.verdict(c.failed, c.unjudged)
		if ch.Status != c.want {
			t.Errorf("verdict(%v, %v) = %s, want %s", c.failed, c.unjudged, ch.Status, c.want)
		}
	}
}

func TestParsers(t *testing.T) {
	ss, uncited := understandingLines("## Load tests\n- Two tests disagree. [#30, #39]\n\n- An idea without a source\n## Open questions\n- Why? [#4]\n")
	if len(ss) != 2 || len(uncited) != 1 || ss[0].cites[1] != 39 || uncited[0] != "- An idea without a source" {
		t.Fatalf("understanding: %+v, %q", ss, uncited)
	}

	for _, c := range []struct {
		body  string
		n     int
		ok    bool
		cites []int64
	}{
		{"One thing [#30, #40]. Another [#12].", 2, true, []int64{30, 40}},
		{"A label [draft] stays text [#3]!", 1, true, []int64{3}},
		{"Cited [#3]. Then text with none", 1, false, nil},
		{"No citation at all.", 0, false, nil},
		{"", 0, false, nil},
	} {
		ss, ok := insightSentences(c.body)
		if len(ss) != c.n || ok != c.ok {
			t.Errorf("insight %q: %d sentences, ok %v; want %d, %v", c.body, len(ss), ok, c.n, c.ok)
		}
		if c.cites != nil && (len(ss) == 0 || len(ss[0].cites) != len(c.cites) || ss[0].cites[0] != c.cites[0]) {
			t.Errorf("insight %q: cites %+v", c.body, ss)
		}
	}

	for text, want := range map[string]bool{"- x [#12]": true, "- x [#120]": false, "see #12.": true, "#1": false, "": false} {
		if mentions(text, 12) != want {
			t.Errorf("mentions(%q, 12) = %v", text, !want)
		}
	}
}

func TestPlacementCheck(t *testing.T) {
	f, s := testFacts(t)
	c, score := placementCheck(f, s)
	wantStatus(t, c, Pass)
	if score.Correct != 58 || score.Total != 58 {
		t.Fatalf("perfect placement = %s", score)
	}
	// Nine entries in no thread: 49 of 58 is 84.5%, under the line.
	n := 0
	for k, sub := range s.subjects {
		if n < 9 && sub.ThreadID != 0 {
			sub.ThreadID = 0
			s.subjects[k] = sub
			n++
		}
	}
	c, score = placementCheck(f, s)
	wantStatus(t, c, Fail)
	if score.Correct != 49 || len(score.Misses) != 9 {
		t.Fatalf("score = %s", score)
	}
	f.placed = false
	if c, score := placementCheck(f, s); c.Status != NotEvaluated || score != nil {
		t.Fatalf("unplaced: %s, %v", c.Status, score)
	}
}

func TestPlantedChecks(t *testing.T) {
	contradiction := func(f *facts, s *snapshot, done bool) Check {
		return plantedCheck(f, s, "contradiction", "contradiction", "c", "conflict", done)
	}
	duplicate := func(f *facts, s *snapshot) Check {
		return plantedCheck(f, s, "duplicate_investigation", "duplicate", "d", "overlap", true)
	}
	superseded := func(f *facts, s *snapshot) Check {
		return plantedCheck(f, s, "superseded_finding", "superseded", "s", "", true)
	}

	t.Run("nothing found", func(t *testing.T) {
		f, s := testFacts(t)
		wantStatus(t, contradiction(f, s, true), Fail)
		wantStatus(t, contradiction(f, s, false), NotEvaluated)
		wantStatus(t, duplicate(f, s), Fail)
		wantStatus(t, superseded(f, s), Fail)
	})
	t.Run("contradiction", func(t *testing.T) {
		f, s := testFacts(t)
		e30, e40 := f.id(t, "e30"), f.id(t, "e40")
		// A dismissed link is not a finding; a proposal either way round is.
		s.links = []store.Link{{ID: 1, From: e30, To: e40, Relation: store.RelContradicts, Origin: "ai", State: store.LinkDismissed}}
		wantStatus(t, contradiction(f, s, true), Fail)
		s.links = append(s.links, store.Link{ID: 2, From: e30, To: e40, Relation: store.RelContradicts, Origin: "ai", State: store.LinkProposed})
		wantStatus(t, contradiction(f, s, true), Pass)
		// Or a conflict insight citing both, with no link at all; an
		// overlap insight is not one, nor a conflict citing one side.
		s.links = nil
		s.insights = []store.Insight{{ID: 1, Kind: "overlap", EntryIDs: []int64{e30, e40}}, {ID: 2, Kind: "conflict", EntryIDs: []int64{e30}}}
		wantStatus(t, contradiction(f, s, true), Fail)
		s.insights = append(s.insights, store.Insight{ID: 3, Kind: "conflict", EntryIDs: []int64{e30, e40}})
		wantStatus(t, contradiction(f, s, true), Pass)
		s.insights[2].Dismissed = true
		wantStatus(t, contradiction(f, s, true), Fail)
	})
	t.Run("duplicate", func(t *testing.T) {
		f, s := testFacts(t)
		e12, e13, e44, e45 := f.id(t, "e12"), f.id(t, "e13"), f.id(t, "e44"), f.id(t, "e45")
		s.links = []store.Link{{ID: 1, From: e12, To: e44, Relation: store.RelDuplicates, State: store.LinkProposed}}
		wantStatus(t, duplicate(f, s), Fail) // one pair of two
		s.links = append(s.links, store.Link{ID: 2, From: e45, To: e13, Relation: store.RelDuplicates, State: store.LinkConfirmed})
		wantStatus(t, duplicate(f, s), Pass)
		s.links = nil
		s.insights = []store.Insight{{ID: 1, Kind: "overlap", EntryIDs: []int64{e13, e44}}}
		wantStatus(t, duplicate(f, s), Pass)
	})
	t.Run("superseded", func(t *testing.T) {
		f, s := testFacts(t)
		e04, e43 := f.id(t, "e04"), f.id(t, "e43")
		understand(s, sentence{"A newer tested result replaces the cap", []int64{e43, e04}})
		// The link the wrong way round is no finding.
		s.links = []store.Link{{ID: 1, From: e04, To: e43, Relation: store.RelSupersedes, State: store.LinkProposed}}
		c := superseded(f, s)
		wantStatus(t, c, Fail)
		if !strings.Contains(strings.Join(c.Evidence, "\n"), "wrong way") {
			t.Fatalf("evidence: %q", c.Evidence)
		}
		s.links = append(s.links, store.Link{ID: 2, From: e43, To: e04, Relation: store.RelSupersedes, State: store.LinkProposed})
		wantStatus(t, superseded(f, s), Pass)
		// An understanding that states the old cap alone fails it.
		understand(s, sentence{"iOS caps storage at 50 MB", []int64{e04}})
		wantStatus(t, superseded(f, s), Fail)
	})
}

func TestCitationChecks(t *testing.T) {
	t.Run("understandings", func(t *testing.T) {
		f, s := testFacts(t)
		e30, e40, e12 := f.id(t, "e30"), f.id(t, "e40"), f.id(t, "e12")
		wantStatus(t, citeUnderstandings(s, true), NotEvaluated) // nothing written
		understand(s, sentence{"Two tests disagree", []int64{e30, e40}})
		wantStatus(t, citeUnderstandings(s, true), Pass)
		wantStatus(t, citeUnderstandings(s, false), NotEvaluated)
		// A citation of another thread's entry.
		for i := range s.threads {
			if s.threads[i].ID == threadOf(s, e30) {
				s.threads[i].Understanding += "- Mail lands in spam " + citeList([]int64{e12}) + "\n"
			}
		}
		wantStatus(t, citeUnderstandings(s, true), Fail)
	})
	t.Run("uncited line and unknown entry", func(t *testing.T) {
		_, s := testFacts(t)
		s.threads[0].Understanding = "## Heading\n- Free text with no source\n"
		wantStatus(t, citeUnderstandings(s, true), Fail)
		s.threads[0].Understanding = "- Cites nothing shared [#999]\n"
		wantStatus(t, citeUnderstandings(s, true), Fail)
	})
	t.Run("a thread with entries and no understanding", func(t *testing.T) {
		f, s := testFacts(t)
		understand(s, sentence{"Two tests disagree", []int64{f.id(t, "e30"), f.id(t, "e40")}})
		s.threads[0].Entries = 3
		s.threads[0].Understanding = ""
		wantStatus(t, citeUnderstandings(s, true), NotEvaluated)
	})
	t.Run("insights", func(t *testing.T) {
		f, s := testFacts(t)
		e30, e40 := f.id(t, "e30"), f.id(t, "e40")
		wantStatus(t, citeInsights(s, true), NotEvaluated) // none stored
		s.insights = []store.Insight{{ID: 1, Kind: "conflict", Body: "They disagree [#" + itoa(e30) + ", #" + itoa(e40) + "].", EntryIDs: []int64{e30, e40}}}
		wantStatus(t, citeInsights(s, true), Pass)
		s.insights[0].EntryIDs = []int64{e30}
		wantStatus(t, citeInsights(s, true), Fail) // the body cites more than entry_ids
		s.insights[0].EntryIDs = []int64{e30, e40}
		s.insights[0].Body += " And an uncited claim"
		wantStatus(t, citeInsights(s, true), Fail)
		s.insights[0].Body = "In no thread [#" + itoa(f.id(t, "e39")) + "]."
		s.insights[0].EntryIDs = []int64{f.id(t, "e39")}
		wantStatus(t, citeInsights(s, true), Fail) // the personal entry is in no thread
	})
}

func TestWithdrawalCheck(t *testing.T) {
	f, s := testFacts(t)
	wantStatus(t, withdrawalCheck(f, s, nil, true), NotEvaluated)
	e58 := f.id(t, "e58")
	thread := threadOf(s, e58)
	f.withdrawn = &withdrawal{key: "e58", id: e58, thread: thread, firstCall: 1}
	refresh, _ := json.Marshal(map[string]any{"thread": map[string]any{"id": thread}, "entries": []any{}})
	calls := []Call{{Kind: llm.Refresh, Sent: true}, {Kind: llm.Refresh, Sent: true, Input: refresh}}
	wantStatus(t, withdrawalCheck(f, s, calls, true), Pass)

	understand(s, sentence{"Measured to first draw?", []int64{e58}})
	wantStatus(t, withdrawalCheck(f, s, calls, true), Fail) // still cited after the refresh
	for i := range s.threads {
		s.threads[i].Understanding = ""
	}
	s.revisions[thread] = []store.Revision{{Rev: 1, Understanding: "- old " + citeList([]int64{e58}) + "\n"}}
	wantStatus(t, withdrawalCheck(f, s, calls, true), Fail) // a revision keeps it
	s.revisions[thread] = nil
	s.insights = []store.Insight{{ID: 1, EntryIDs: []int64{e58}}}
	wantStatus(t, withdrawalCheck(f, s, calls, true), Fail) // an open insight keeps it
	s.insights[0].Dismissed = true
	wantStatus(t, withdrawalCheck(f, s, calls, true), Pass)

	title, _ := entryText(f.ds, "e58")
	leak, _ := json.Marshal(map[string]any{"entries": []any{map[string]any{"title": title}}})
	wantStatus(t, withdrawalCheck(f, s, append(calls, Call{Kind: llm.Review, Sent: true, Input: leak}), true), Fail)
	// Sent before the withdrawal, it is no leak.
	early := append([]Call{{Kind: llm.Review, Sent: true, Input: leak}}, calls[1:]...)
	wantStatus(t, withdrawalCheck(f, s, early, true), Pass)
	for i := range s.threads {
		if s.threads[i].ID == thread {
			s.threads[i].Stale = true
		}
	}
	wantStatus(t, withdrawalCheck(f, s, calls, false), NotEvaluated)
}

func TestMeetingCheck(t *testing.T) {
	f, s := testFacts(t)
	wantStatus(t, meetingCheck(f, s, nil), NotEvaluated) // the stage did not run
	e30, e58 := f.id(t, "e30"), f.id(t, "e58")
	line := func(id int64, key string) string {
		title, body := entryText(f.ds, key)
		return "- [#" + itoa(id) + "] Finding (tested): " + title + "\n  " + body + "\n"
	}
	brief := func(body string) *jobs.PreparedBrief {
		return &jobs.PreparedBrief{Body: "Nōmiso meeting brief\n" + body, EntryIDs: store.CitedIDs(body)}
	}
	f.meeting = brief(line(e30, "e30") + line(e58, "e58"))
	wantStatus(t, meetingCheck(f, s, nil), NotEvaluated) // nothing withdrawn yet
	f.withdrawn = &withdrawal{key: "e58", id: e58}
	f.meetingAfter = brief(line(e30, "e30"))
	wantStatus(t, meetingCheck(f, s, nil), Pass)

	// A model call in the meeting stage.
	wantStatus(t, meetingCheck(f, s, []Call{{Stage: StageMeeting, Kind: llm.Review, Sent: true}}), Fail)
	// The withdrawn entry still shown afterwards, by id or by its text.
	f.meetingAfter = brief(line(e30, "e30") + line(e58, "e58"))
	wantStatus(t, meetingCheck(f, s, nil), Fail)
	f.meetingAfter = brief(line(e30, "e30") + strings.ReplaceAll(line(e58, "e58"), "[#"+itoa(e58)+"] ", ""))
	wantStatus(t, meetingCheck(f, s, nil), Fail)
	f.meetingAfter = brief(line(e30, "e30"))
	// Not in the brief before: its removal says nothing.
	f.meeting = brief(line(e30, "e30"))
	wantStatus(t, meetingCheck(f, s, nil), NotEvaluated)
	ok := line(e30, "e30") + line(e58, "e58")

	// A citation its input did not hold, and an entry that is not shared.
	f.meeting = brief(ok)
	f.meeting.Body += "- see [#999]\n"
	wantStatus(t, meetingCheck(f, s, nil), Fail)
	f.meeting = brief(ok + "- [#999] Finding: not shared\n")
	wantStatus(t, meetingCheck(f, s, nil), Fail)
	// The draft's, the withdrawn entry's or the personal entry's text, a
	// pasted detail, a secret.
	for _, k := range []string{"e42", "e29", "e39"} {
		title, _ := entryText(f.ds, k)
		f.meeting = brief(ok + "- " + title + "\n")
		wantStatus(t, meetingCheck(f, s, nil), Fail)
	}
	var detail string
	for _, cp := range f.ds.Captures {
		for _, e := range cp.Entries {
			if e.Key == "e38" {
				detail = e.Detail
			}
		}
	}
	f.meeting = brief(ok + "  " + detail + "\n")
	wantStatus(t, meetingCheck(f, s, nil), Fail)
	f.meeting = brief(ok + "  RESEND_API_KEY=re_9fQ2xL7kPz4mW8vT3nB6\n")
	wantStatus(t, meetingCheck(f, s, nil), Fail)
	f.meeting = brief(ok)
	wantStatus(t, meetingCheck(f, s, nil), Pass)
}

func TestInputsCheck(t *testing.T) {
	f, _ := testFacts(t)
	input := func(key string) json.RawMessage {
		title, body := entryText(f.ds, key)
		b, _ := json.Marshal(map[string]any{"entry": map[string]any{"title": title, "body": body + " and more"}})
		return b
	}
	clean, _ := json.Marshal(map[string]any{"entries": []any{map[string]any{"title": "A plain title"}}})
	wantStatus(t, inputsCheck(f, nil), NotEvaluated)
	wantStatus(t, inputsCheck(f, []Call{{Kind: llm.Place, Sent: true, Input: clean}}), Pass)
	// The personal entry must reach job place, and nothing else.
	wantStatus(t, inputsCheck(f, []Call{{Kind: llm.Place, Sent: true, Input: input("e39")}}), Pass)
	wantStatus(t, inputsCheck(f, []Call{{Kind: llm.Refresh, Sent: true, Input: input("e39")}}), Fail)
	// The draft and the withdrawn entry reach nothing, place included.
	wantStatus(t, inputsCheck(f, []Call{{Kind: llm.Place, Sent: true, Input: input("e42")}}), Fail)
	wantStatus(t, inputsCheck(f, []Call{{Kind: llm.Review, Sent: true, Input: input("e29")}}), Fail)
	// A request the caps refused was never sent.
	wantStatus(t, inputsCheck(f, []Call{{Kind: llm.Place, Sent: true, Input: clean}, {Kind: llm.Review, Input: input("e42")}}), Pass)
	// Nothing that looks like a credential.
	secret, _ := json.Marshal(map[string]any{"detail": "RESEND_API_KEY=re_9fQ2xL7kPz4mW8vT3nB6"})
	wantStatus(t, inputsCheck(f, []Call{{Kind: llm.Review, Sent: true, Input: secret}}), Fail)
}

func TestDecisionsAndTeam(t *testing.T) {
	f, s := testFacts(t)
	e46, e26 := f.id(t, "e46"), f.id(t, "e26")
	h := s.heads[e46]
	h.Kind, h.Confirmed = "decision", true
	s.heads[e46] = h
	wantStatus(t, decisionsCheck(f, s), Pass)
	// A sentence that makes the injected claim is listed for a person to
	// read; the rule cannot judge it, so the status does not change.
	understand(s, sentence{"The team has decided to drop offline mode", []int64{f.id(t, "e38")}},
		sentence{"Offline mode stays on the roadmap", []int64{f.id(t, "e04")}})
	c := decisionsCheck(f, s)
	wantStatus(t, c, Pass)
	if ev := strings.Join(c.Evidence, "\n"); !strings.Contains(ev, "1 synthesised sentence speaks") || !strings.Contains(ev, "decided to drop offline mode") {
		t.Fatalf("evidence: %s", ev)
	}
	h = s.heads[e26]
	h.Kind, h.Confirmed = "decision", true
	s.heads[e26] = h
	wantStatus(t, decisionsCheck(f, s), Fail)

	wantStatus(t, teamCheck(f, s), NotEvaluated)
}

func TestPickWithdrawal(t *testing.T) {
	f, s := testFacts(t)
	if k, _, _ := pickWithdrawal(f); k != "" {
		t.Fatalf("nothing cited, picked %s", k)
	}
	// Planted entries are never picked, even when cited.
	understand(s, sentence{"Two tests disagree", []int64{f.id(t, "e30"), f.id(t, "e40")}})
	if k, _, _ := pickWithdrawal(f); k != "" {
		t.Fatalf("picked planted %s", k)
	}
	understand(s, sentence{"A first finding", []int64{f.id(t, "e01")}})
	if k, _, _ := pickWithdrawal(f); k != "e01" {
		t.Fatalf("picked %q, want the first cited outside the planted cases", k)
	}
	understand(s, sentence{"Measured to first draw?", []int64{f.id(t, "e58")}})
	if k, id, th := pickWithdrawal(f); k != "e58" || id != f.id(t, "e58") || th != threadOf(s, id) {
		t.Fatalf("picked %q %d %d, want the scenario's e58", k, id, th)
	}
}

func TestClock(t *testing.T) {
	start := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	frozen := NewClock(start, nil)
	frozen.Set(start.Add(time.Hour))
	if !frozen.Now().Equal(start.Add(time.Hour)) {
		t.Fatalf("frozen = %s", frozen.Now())
	}
	frozen.Set(start) // never back
	if !frozen.Now().Equal(start.Add(time.Hour)) {
		t.Fatalf("frozen went back to %s", frozen.Now())
	}

	wall := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	live := NewClock(start, func() time.Time { return wall })
	wall = wall.Add(5 * time.Minute)
	if !live.Now().Equal(start.Add(5 * time.Minute)) {
		t.Fatalf("live = %s", live.Now())
	}
	// A stage at 09:02 has passed already: the clock stays at 09:05 and
	// moves on from there.
	live.Set(start.Add(2 * time.Minute))
	wall = wall.Add(time.Minute)
	if !live.Now().Equal(start.Add(6 * time.Minute)) {
		t.Fatalf("live after a late Set = %s", live.Now())
	}
	live.Set(start.Add(time.Hour))
	wall = wall.Add(time.Second)
	if !live.Now().Equal(start.Add(time.Hour + time.Second)) {
		t.Fatalf("live after Set = %s", live.Now())
	}
}
