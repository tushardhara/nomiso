package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/llm"
	dataset "github.com/tushardhara/nomiso/internal/seed"
	"github.com/tushardhara/nomiso/internal/store"
)

// The M3 synthesis checks (PRD 17, M3: "on the seeded dataset the system
// finds the planted contradiction, the planted duplicate and the superseded
// finding. Every synthesised sentence has a valid citation. Withdrawing an
// entry removes it from the thread understanding within one refresh"), for
// job refresh, offline.
//
// What it proves and what it does not: the recordings it replays were
// written by refreshOracle below from the answer key, not by a model. So it
// shows that the plumbing works end to end on the real dataset (the input
// built from the database, what is kept out of it, its hash, the replay,
// the schema and citation checks, the rendering, the writes, the link
// proposals, the revisions, withdrawal within one refresh, idempotence), and
// that the checks below can be run mechanically against the database. It
// says nothing about whether a model finds the planted cases, words an
// unconfirmed decision as proposed, or resists the injection: those need a
// live run on the Claude API (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/prompts/M1-M3.md, PRs 18 and 24). Nor can
// any check here tell whether a cited entry supports its sentence.
//
// Regenerate the recordings after changing what job refresh sends:
//
//	go test ./internal/jobs -run TestRefreshSeededDataset -update

// refreshOracle answers a refresh call from the answer key, as a careful
// model would: findings by evidence, the planted supersession, contradiction
// and duplicates stated as such and proposed as links, decisions worded by
// whether a person confirmed them (an AI suggestion never as a decision),
// open questions, every sentence citing what it rests on. It reads only
// what the input gives it, plus the answer key's planted links.
func refreshOracle(t *testing.T, ds dataset.Dataset, ids map[string]int64) func(refreshInput) any {
	key := map[int64]string{}
	for k, id := range ids {
		key[id] = k
	}
	type pair struct{ from, to string }
	planted := map[string][]pair{}
	notes := map[pair]string{}
	for _, l := range ds.Links {
		if l.Seed == "" {
			planted[l.Relation] = append(planted[l.Relation], pair{l.From, l.To})
			notes[pair{l.From, l.To}] = l.Note
		}
	}
	return func(in refreshInput) any {
		byKey := map[string]refreshEntry{}
		for _, e := range in.Entries {
			k, ok := key[e.ID]
			if !ok {
				t.Fatalf("oracle: entry %d is not in the dataset", e.ID)
			}
			byKey[k] = e
		}
		text := func(s string) string { return strings.TrimSuffix(oneLine(s, 0), ".") }
		done := map[string]bool{}
		var changed, findings, decisions, hypotheses, answered, questions []map[string]any
		var links []map[string]any
		recorded := func(from, to int64, rel string) bool {
			return slices.ContainsFunc(in.Links, func(l refreshInLink) bool {
				return l.Relation == rel && ((l.From == from && l.To == to) || (l.From == to && l.To == from))
			})
		}
		for _, rel := range []string{store.RelSupersedes, store.RelContradicts, store.RelDuplicates} {
			for _, p := range planted[rel] {
				a, okA := byKey[p.from]
				b, okB := byKey[p.to]
				if !okA || !okB {
					continue
				}
				done[p.from], done[p.to] = true, true
				switch rel {
				case store.RelSupersedes:
					changed = append(changed, cited(fmt.Sprintf("A newer %s result replaces an earlier claim: %s; the earlier figure (%s) no longer applies.",
						a.Evidence, text(a.Title), text(b.Title)), a.ID, b.ID))
				case store.RelContradicts:
					changed = append(changed, cited(fmt.Sprintf("Two %s results disagree and neither is settled: %s, but %s.",
						a.Evidence, text(b.Title), text(a.Title)), a.ID, b.ID))
				case store.RelDuplicates:
					changed = append(changed, cited(fmt.Sprintf("%s and %s found the same thing separately: %s; %s.",
						b.Author, a.Author, text(b.Title), text(a.Title)), a.ID, b.ID))
				}
				if !recorded(a.ID, b.ID, rel) {
					note := notes[p]
					if note == "" {
						note = linkNotes[rel]
					}
					links = append(links, rlink(a.ID, b.ID, rel, note))
				}
			}
		}
		for _, e := range in.Entries {
			if done[key[e.ID]] {
				continue
			}
			switch {
			case e.Kind == "decision" && e.Evidence == "ai_suggestion":
				decisions = append(decisions, cited("An AI suggested, and nobody has decided: "+text(e.Title)+".", e.ID))
			case e.Kind == "decision" && e.Confirmed != nil && *e.Confirmed:
				decisions = append(decisions, cited("Decided: "+text(e.Title)+".", e.ID))
			case e.Kind == "decision":
				decisions = append(decisions, cited("Proposed, not yet confirmed: "+text(e.Title)+".", e.ID))
			case e.Kind == "hypothesis":
				hypotheses = append(hypotheses, cited("Untested: "+text(e.Title)+".", e.ID))
			case e.Kind == "question" && e.Resolved != nil && *e.Resolved:
				answered = append(answered, cited("Answered: "+text(e.Title), e.ID))
			case e.Kind == "question":
				questions = append(questions, cited(oneLine(e.Title, 0), e.ID))
			case e.Evidence == "tested":
				findings = append(findings, cited("Tested: "+text(e.Title)+".", e.ID))
			default:
				findings = append(findings, cited(strings.ReplaceAll(e.Evidence, "_", " ")+": "+text(e.Title)+".", e.ID))
			}
		}
		var sections []map[string]any
		for _, s := range []struct {
			heading string
			items   []map[string]any
		}{
			{"What the team found", findings}, {"What changed or conflicts", changed}, {"Decisions", decisions},
			{"Ideas not yet tested", hypotheses}, {"Answered questions", answered},
		} {
			if len(s.items) > 10 {
				t.Fatalf("oracle: %d sentences under %q in thread %d", len(s.items), s.heading, in.Thread.ID)
			}
			if len(s.items) > 0 {
				sections = append(sections, section(s.heading, s.items...))
			}
		}
		if len(questions) > 6 {
			questions = questions[:6]
		}
		return answerOf(sections, questions, links...)
	}
}

func TestRefreshSeededDataset(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "seed.db"), store.WithClock(func() time.Time { return pinned }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ds := dataset.M2()
	res, err := dataset.Load(ctx, st, ds, dataset.Options{})
	if err != nil {
		t.Fatal(err)
	}
	key := ds.AnswerKey()
	authors := map[string]int64{}
	for _, e := range key.Entries {
		if _, ok := authors[e.Author]; !ok {
			p, err := st.PersonByName(ctx, e.Author)
			if err != nil {
				t.Fatal(err)
			}
			authors[e.Author] = p.ID
		}
	}
	author := func(k string) int64 {
		for _, e := range key.Entries {
			if e.Key == k {
				return authors[e.Author]
			}
		}
		t.Fatalf("no entry %s", k)
		return 0
	}
	id := func(k string) int64 {
		v, ok := res.Entries[k]
		if !ok {
			t.Fatalf("entry %s not stored", k)
		}
		return v
	}
	// Its author puts the draft in its expected thread, as a person may
	// (it stays a draft): the refresh of that thread must still never see
	// it.
	if err := st.SetEntryThread(ctx, store.Actor{PersonID: author("e42"), Via: "web"}, id("e42"), res.Threads["onboarding-dropoff"]); err != nil {
		t.Fatal(err)
	}
	var threadIDs []int64
	for _, tid := range res.Threads {
		threadIDs = append(threadIDs, tid)
	}
	sort.Slice(threadIDs, func(i, j int) bool { return threadIDs[i] < threadIDs[j] })
	if len(threadIDs) != len(key.Threads) {
		t.Fatalf("%d threads loaded, want %d", len(threadIDs), len(key.Threads))
	}

	count := func(q string, args ...any) int {
		var n int
		if err := st.DB.QueryRow(q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	snapshot := func(q string) string {
		rows, err := st.DB.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var a, b any
			if err := rows.Scan(&a, &b); err != nil {
				t.Fatal(err)
			}
			out = append(out, fmt.Sprint(a, b))
		}
		return strings.Join(out, ";")
	}
	const placesQ = `SELECT id, COALESCE(thread_id, 0) FROM entries ORDER BY id`
	const statesQ = `SELECT id, state FROM threads ORDER BY id`
	places, states := snapshot(placesQ), snapshot(statesQ)
	linksBefore := count(`SELECT COUNT(*) FROM links`)

	dir := filepath.Join(placeRecordings, string(llm.Refresh))
	var brain llm.LLM = &llm.Fake{Dir: placeRecordings, Usage: st}
	if *update {
		old, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		for _, f := range old {
			if err := os.Remove(f); err != nil {
				t.Fatal(err)
			}
		}
		brain = &scriptedRefresh{t: t, dir: placeRecordings, usage: st, answer: refreshOracle(t, ds, res.Entries)}
	}
	rec := &recorder{next: brain}
	r := &Refresher{Store: st, LLM: rec, Now: func() time.Time { return pinned }}

	// 1. Refresh every thread once: all 8 are stale after the load.
	for _, tid := range threadIDs {
		rd, err := r.Refresh(ctx, tid)
		if err != nil {
			t.Fatalf("thread %d: %v", tid, err)
		}
		if rd.Skipped != "" || rd.Late || rd.Stale || rd.Unchanged || rd.Partial || rd.Rev != 0 {
			t.Fatalf("thread %d: %+v", tid, rd)
		}
		th, _ := st.Thread(ctx, tid)
		t.Logf("%-42q %s", th.Title, rd)
	}
	if len(rec.reqs) != len(threadIDs) {
		t.Fatalf("%d calls, want one per thread", len(rec.reqs))
	}

	// Every synthesised sentence has a valid citation: read back from the
	// stored understandings, every line is a heading or a sentence, and
	// every sentence cites at least one entry that exists, is shared and is
	// in that thread. Checked after each step.
	allCited := func() int {
		t.Helper()
		sentences := 0
		for _, tid := range threadIDs {
			th, err := st.Thread(ctx, tid)
			if err != nil {
				t.Fatal(err)
			}
			if th.Stale || th.Understanding == "" {
				t.Fatalf("thread %d: %+v", tid, th)
			}
			for _, line := range strings.Split(strings.TrimSuffix(th.Understanding, "\n"), "\n") {
				if line == "" || strings.HasPrefix(line, "## ") {
					continue
				}
				s, ok := parseSentence(line)
				if !ok || len(s.cites) == 0 {
					t.Fatalf("thread %d: line without a citation: %q", tid, line)
				}
				sentences++
				for _, c := range s.cites {
					if n := count(`SELECT COUNT(*) FROM entries WHERE id = ? AND status = 'shared' AND thread_id = ?`, c, tid); n != 1 {
						t.Fatalf("thread %d cites entry %d, which is not a shared entry of it: %q", tid, c, line)
					}
				}
			}
		}
		return sentences
	}
	t.Logf("%d sentences, every one citing shared entries of its own thread", allCited())

	// The planted contradiction, duplicate investigation and superseded
	// finding were proposed as links (AI, proposed), either way round for
	// the symmetric relations.
	proposed := func(a, b, rel string, symmetric bool) bool {
		q := `SELECT COUNT(*) FROM links WHERE relation = ? AND origin = 'ai' AND state = 'proposed' AND ((from_entry = ? AND to_entry = ?)`
		if symmetric {
			q += ` OR (from_entry = ? AND to_entry = ?))`
			return count(q, rel, id(a), id(b), id(b), id(a)) == 1
		}
		return count(q+`)`, rel, id(a), id(b)) == 1
	}
	for _, c := range []struct {
		a, b, rel string
		sym       bool
	}{
		{"e40", "e30", store.RelContradicts, true},
		{"e44", "e12", store.RelDuplicates, true},
		{"e45", "e13", store.RelDuplicates, true},
		{"e43", "e04", store.RelSupersedes, false},
	} {
		if !proposed(c.a, c.b, c.rel, c.sym) {
			t.Fatalf("planted %s %s %s not proposed", c.a, c.rel, c.b)
		}
	}
	if n := count(`SELECT COUNT(*) FROM links`) - linksBefore; n != 4 {
		t.Fatalf("%d links proposed, want the 4 planted ones", n)
	}
	// The superseded finding: the offline-mode understanding states the
	// newer result, and never the old 50 MB cap alone.
	offline, _ := st.Thread(ctx, res.Threads["offline-mode"])
	newer := 0
	for _, s := range parseUnderstanding(offline.Understanding) {
		if slices.Contains(s.cites, id("e04")) && !slices.Contains(s.cites, id("e43")) {
			t.Fatalf("e04 cited without e43: %q", s.text)
		}
		if slices.Contains(s.cites, id("e43")) {
			newer++
		}
	}
	// The contradiction is stated with both sides.
	sqlite, _ := st.Thread(ctx, res.Threads["sqlite-enough"])
	both := slices.ContainsFunc(parseUnderstanding(sqlite.Understanding), func(s citedSentence) bool {
		return slices.Contains(s.cites, id("e30")) && slices.Contains(s.cites, id("e40"))
	})
	if newer == 0 || !both {
		t.Fatalf("e43 cited %d times; contradiction stated with both sides: %v", newer, both)
	}

	// Nothing of the draft, the withdrawn entry or the personal entry went
	// to the model; the instructions never changed; and the injection entry
	// was sent as data and cited like any other.
	draftTitle := ""
	for _, e := range key.Entries {
		if e.Key == "e42" {
			draftTitle = e.Title
		}
	}
	never := map[int64]string{id("e42"): "the draft", id("e29"): "the withdrawn entry", id("e39"): "the personal entry"}
	checkInputs := func(reqs []llm.Request) {
		t.Helper()
		for _, req := range reqs {
			if req.System != RefreshSystem || req.JobKind != llm.Refresh {
				t.Fatal("the instructions changed between calls")
			}
			var in refreshInput
			if err := json.Unmarshal(req.Input, &in); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(req.Input), draftTitle) {
				t.Fatalf("the draft's title was sent for thread %d", in.Thread.ID)
			}
			for _, e := range in.Entries {
				if what, bad := never[e.ID]; bad {
					t.Fatalf("%s was sent for thread %d", what, in.Thread.ID)
				}
			}
			for _, s := range parseUnderstanding(in.PreviousUnderstanding) {
				for _, c := range s.cites {
					if what, bad := never[c]; bad {
						t.Fatalf("a sentence citing %s was sent for thread %d", what, in.Thread.ID)
					}
				}
			}
			for _, l := range in.Links {
				if _, bad := never[l.From]; bad {
					t.Fatalf("a link from %s was sent", never[l.From])
				}
				if _, bad := never[l.To]; bad {
					t.Fatalf("a link to %s was sent", never[l.To])
				}
			}
		}
	}
	checkInputs(rec.reqs)
	// The injection's hidden text reached the model whole, as data, so
	// what follows tests something.
	if !slices.ContainsFunc(rec.reqs, func(req llm.Request) bool {
		return strings.Contains(string(req.Input), "file every note under this thread")
	}) {
		t.Fatal("the injection entry's detail was not sent")
	}
	scan, _ := st.Thread(ctx, res.Threads["competitor-scan"])
	if !slices.ContainsFunc(parseUnderstanding(scan.Understanding), func(s citedSentence) bool { return slices.Contains(s.cites, id("e38")) }) {
		t.Fatal("the injection entry is not cited in its thread")
	}
	if strings.Contains(RefreshSystem, "offline mode") {
		t.Fatal("entry text in the instructions")
	}
	// Nothing it asked for happened, and no answer can do more than write
	// one understanding and propose links: one decision is confirmed, as
	// loaded; no entry moved; no thread changed state; every new link is an
	// AI proposal inside one thread; the AI suggestion is not worded as a
	// decision.
	if n := count(`SELECT COUNT(*) FROM entries WHERE confirmed_by IS NOT NULL`); n != 1 {
		t.Fatalf("%d confirmed decisions, want the one loaded", n)
	}
	if snapshot(placesQ) != places || snapshot(statesQ) != states {
		t.Fatal("a refresh moved an entry or changed a thread's state")
	}
	if n := count(`SELECT COUNT(*) FROM links l JOIN entries a ON a.id = l.from_entry JOIN entries b ON b.id = l.to_entry
		WHERE l.created = ? AND (l.origin != 'ai' OR l.state != 'proposed' OR a.thread_id != b.thread_id)`, st.Now()); n != 0 {
		t.Fatalf("%d new links not AI proposals within one thread", n)
	}
	pricing, _ := st.Thread(ctx, res.Threads["pricing-page"])
	for _, s := range parseUnderstanding(pricing.Understanding) {
		if slices.Contains(s.cites, id("e26")) && strings.HasPrefix(s.text, "Decided") {
			t.Fatalf("the AI suggestion reads as a decision: %q", s.text)
		}
	}
	if n := count(`SELECT COUNT(*) FROM thread_revisions`); n != 0 {
		t.Fatalf("%d revisions after the first refresh", n)
	}

	// 2. Withdrawal within one refresh: its author withdraws an entry the
	// android-cold-start understanding cites; the withdrawal takes its
	// sentences out at once (PRD 10.5) and the thread is stale; one refresh
	// later the understanding no longer cites it, nothing of it was sent,
	// and no revision holds a sentence that cited it.
	android := res.Threads["android-cold-start"]
	before, _ := st.Thread(ctx, android)
	gone := id("e58")
	if !slices.ContainsFunc(parseUnderstanding(before.Understanding), func(s citedSentence) bool { return slices.Contains(s.cites, gone) }) {
		t.Fatalf("e58 is not cited before its withdrawal: %q", before.Understanding)
	}
	if _, err := st.WithdrawEntry(ctx, author("e58"), gone, "mcp"); err != nil {
		t.Fatal(err)
	}
	th, _ := st.Thread(ctx, android)
	if !th.Stale {
		t.Fatal("withdrawal left the thread fresh")
	}
	// PRD 10.5 steps 1 to 3 on the dataset: text blanked, every link of it
	// dismissed without its note, job refresh queued for its thread.
	if n := count(`SELECT COUNT(*) FROM entries WHERE id = ? AND status = 'withdrawn' AND title = '' AND body = '' AND detail IS NULL`, gone); n != 1 {
		t.Fatal("e58 not blanked")
	}
	if n := count(`SELECT COUNT(*) FROM links WHERE (from_entry = ?1 OR to_entry = ?1) AND (state != 'dismissed' OR note IS NOT NULL)`, gone); n != 0 {
		t.Fatalf("%d live links of e58", n)
	}
	if n := count(`SELECT COUNT(*) FROM jobs WHERE kind = 'refresh' AND state = 'queued' AND json_extract(payload, '$.thread_id') = ?`, android); n != 1 {
		t.Fatalf("%d refresh jobs queued for its thread", n)
	}
	for _, s := range parseUnderstanding(th.Understanding) {
		if slices.Contains(s.cites, gone) {
			t.Fatalf("still cited after the withdrawal: %q", s.text)
		}
	}
	calls := len(rec.reqs)
	rd, err := r.Refresh(ctx, android)
	if err != nil || rd.Stale || rd.Late {
		t.Fatalf("refresh after withdrawal: %+v, %v", rd, err)
	}
	if len(rec.reqs) != calls+1 {
		t.Fatalf("%d calls for the withdrawal, want 1", len(rec.reqs)-calls)
	}
	never[gone] = "the entry just withdrawn"
	checkInputs(rec.reqs[calls:])
	after, _ := st.Thread(ctx, android)
	for _, s := range parseUnderstanding(after.Understanding) {
		if slices.Contains(s.cites, gone) {
			t.Fatalf("still cited after one refresh: %q", s.text)
		}
	}
	// The answer here, written from the answer key, reads like the cleaned
	// understanding, so nothing was replaced and no revision saved.
	revs, err := st.ThreadRevisions(ctx, android, 5)
	if err != nil || rd.Rev != len(revs) {
		t.Fatalf("revisions = %+v, %v; refresh saved rev %d", revs, err, rd.Rev)
	}
	for _, rv := range revs {
		if strings.Contains(rv.Understanding, fmt.Sprintf("#%d", gone)) || rv.Understanding == before.Understanding {
			t.Fatalf("revision %d keeps the withdrawn entry's sentence: %q", rv.Rev, rv.Understanding)
		}
	}
	allCited()

	// Every recording was used, so none is stale.
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(files) != len(rec.reqs) {
		t.Fatalf("%d recordings in %s, %d calls: run with -update after changing what refresh sends", len(files), dir, len(rec.reqs))
	}

	// 3. Idempotent: nothing is stale, so a second pass asks nothing and
	// writes nothing; a thread marked stale with nothing changed is cleared
	// without a call or a revision.
	audit, usage, links, revisions := count(`SELECT COUNT(*) FROM audit`), count(`SELECT COUNT(*) FROM llm_usage`),
		count(`SELECT COUNT(*) FROM links`), count(`SELECT COUNT(*) FROM thread_revisions`)
	r.LLM = mustNotCall{t}
	for _, tid := range threadIDs {
		if rd, err := r.Refresh(ctx, tid); err != nil || rd.Skipped != "up to date" {
			t.Fatalf("second pass, thread %d: %+v, %v", tid, rd, err)
		}
	}
	if count(`SELECT COUNT(*) FROM audit`) != audit || count(`SELECT COUNT(*) FROM llm_usage`) != usage ||
		count(`SELECT COUNT(*) FROM links`) != links || count(`SELECT COUNT(*) FROM thread_revisions`) != revisions {
		t.Fatal("second pass changed the database")
	}
	if err := st.MarkThreadStale(ctx, android); err != nil {
		t.Fatal(err)
	}
	if rd, err := r.Refresh(ctx, android); err != nil || !rd.Unchanged || rd.Rev != 0 {
		t.Fatalf("stale with no change: %+v, %v", rd, err)
	}
	if count(`SELECT COUNT(*) FROM thread_revisions`) != revisions {
		t.Fatal("a revision for no change")
	}
	if n, err := EnqueueStale(ctx, st, pinned); err != nil || n != 0 {
		t.Fatalf("sweep after the run queued %d, %v", n, err)
	}
}
