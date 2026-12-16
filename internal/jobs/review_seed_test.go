package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/llm"
	dataset "github.com/tushardhara/nomiso/internal/seed"
	"github.com/tushardhara/nomiso/internal/store"
)

// The review check (PRD 17, M3: "the system finds the planted
// contradiction, duplicate and superseded finding; every synthesised
// sentence has a valid citation") on the seeded dataset, offline.
//
// What it proves and what it does not: the recordings it replays were
// written by reviewOracle below from the answer key, not by a model. So it
// shows that the plumbing works end to end on the real dataset (the input
// built from the database holds the planted entries and nothing it must
// not, its hash, the replay, the schema check, the citation and
// cross-person rules, the composed bodies, the one-transaction write, the
// feedback loop into the next night's input), and that a wrong answer of
// the kind a model could give (the superseded finding flagged as a
// conflict) is dropped. It says nothing about whether a model finds the
// planted cases. That needs a live run of review on the Claude API, which
// needs an API key and the user's go-ahead (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/prompts/M1-M3.md, PR 19).
//
// The superseded finding (e04 replaced by e43) is by one person in one
// thread, so it is job refresh's to state in the thread's understanding and
// propose as a supersedes link (PR 18, answer key); review is cross-person
// (PRD 7.2) and must not call it a conflict. The harness checks that.
//
// Regenerate the recordings after changing what job review sends:
//
//	go test ./internal/jobs -run TestReviewSeededDataset -update

// reviewRecordings is where the harness's recorded outputs live, at
// <dir>/review/<input sha256>.json.
const reviewRecordings = "testdata/recordings"

// reviewPinned is the harness's first night: 02:00 on 4 Dec 2026 in
// Asia/Kolkata, review's scheduled time after the dataset's last capture.
var reviewPinned = time.Date(2026, 12, 3, 20, 30, 0, 0, time.UTC)

// reviewOracle answers a review call from the answer key, finding each
// entry and thread it cites in the input by title, so an entry missing from
// the input fails the test. Its answers: the planted contradiction as a
// conflict, the planted duplicate as an overlap, the AI suggestion as
// something to discuss (a proposal, not a decision), an unanswered
// question as a gap, and one mistake a model could make: the superseded
// finding called a conflict, though one person wrote both entries.
func reviewOracle(t *testing.T, ds dataset.Dataset) func(reviewInput) any {
	titles := map[string]string{}
	for _, c := range ds.Captures {
		for _, e := range c.Entries {
			titles[e.Key] = e.Title
		}
	}
	threadTitles := map[string]string{}
	for _, th := range ds.Threads {
		threadTitles[th.Slug] = th.Title
	}
	return func(in reviewInput) any {
		ids := func(keys ...string) []int64 {
			var out []int64
			for _, k := range keys {
				found := false
				for _, e := range in.Entries {
					if e.Title == titles[k] {
						out, found = append(out, e.ID), true
					}
				}
				if !found {
					t.Fatalf("oracle: %s (%q) was not sent to review", k, titles[k])
				}
			}
			return out
		}
		thread := func(slug string) []int64 {
			for _, th := range in.Threads {
				if th.Title == threadTitles[slug] {
					return []int64{th.ID}
				}
			}
			t.Fatalf("oracle: thread %s was not sent to review", slug)
			return nil
		}
		return observations(
			observe("conflict", thread("sqlite-enough"),
				say("fictional-bo's load test ran 200 concurrent writers against one SQLite file with no lock errors", ids("e30")...),
				say("fictional-cy's test through the sync service hit lock errors at 50 writers, so the two results may conflict", ids("e30", "e40")...)),
			observe("overlap", thread("email-deliverability"),
				say("fictional-cy's spam-folder investigation looks like a repeat of fictional-bo's nine days earlier", ids("e12", "e44")...),
				say("Both traced the spam folder to the missing DMARC record", ids("e13", "e45")...)),
			// A model's plausible mistake: one person's newer tested result
			// replacing her own older claim is not a conflict.
			observe("conflict", thread("offline-mode"),
				say("The 50 MB iOS storage cap may conflict with 1 GB stored on a current iPhone", ids("e04", "e43")...)),
			observe("discuss", thread("pricing-page"),
				say("fictional-cy's entry proposes usage-based pricing, an AI suggestion that nobody has checked or confirmed", ids("e26")...),
				say("The team may want to discuss it before anyone treats it as decided", ids("e26")...)),
			observe("gap", thread("android-cold-start"),
				say("fictional-bo asks whether cold start is measured to first draw or to first input, and nobody has answered", ids("e58")...),
				say("The 2.1 s result may depend on the answer", ids("e50")...)),
		)
	}
}

// bodyRE is a composed body: sentences, each ending with its citations and
// a full stop, question or exclamation mark.
var bodyRE = regexp.MustCompile(`^([^\[\]]+ \[#\d+(, #\d+)*\][.!?])( [^\[\]]+ \[#\d+(, #\d+)*\][.!?])*$`)

var bodyIDRE = regexp.MustCompile(`#(\d+)`)

func TestReviewSeededDataset(t *testing.T) {
	ctx := context.Background()
	now := reviewPinned
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "seed.db"), store.WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ds := dataset.M2()
	res, err := dataset.Load(ctx, st, ds, dataset.Options{})
	if err != nil {
		t.Fatal(err)
	}
	zone, err := time.LoadLocation(TeamZone)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(reviewRecordings, string(llm.Review))
	var brain llm.LLM = &llm.Fake{Dir: reviewRecordings, Usage: st}
	if *update {
		old, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		for _, f := range old {
			if err := os.Remove(f); err != nil {
				t.Fatal(err)
			}
		}
		brain = &scriptedReview{t: t, dir: reviewRecordings, usage: st, answer: reviewOracle(t, ds)}
	}
	rec := &recorder{next: brain}
	r := &Reviewer{Store: st, LLM: rec, Zone: zone, Now: func() time.Time { return now }}
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := st.DB.QueryRow(q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	snapshot := func() string {
		t.Helper()
		rows, err := st.DB.Query(`SELECT id, status, COALESCE(thread_id, 0), COALESCE(confirmed_by, 0), COALESCE(superseded_by, 0) FROM entries ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var b strings.Builder
		for rows.Next() {
			var id, thread, confirmed, superseded int64
			var status string
			if err := rows.Scan(&id, &status, &thread, &confirmed, &superseded); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&b, "%d %s %d %d %d\n", id, status, thread, confirmed, superseded)
		}
		var links string
		if err := st.DB.QueryRow(`SELECT group_concat(id || state, ',') FROM links`).Scan(&links); err != nil {
			t.Fatal(err)
		}
		return b.String() + links
	}
	before := snapshot()

	// Night one.
	rv, err := r.Review(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("night one (authored recordings, not a model): %s", rv)
	if len(rec.reqs) != 1 {
		t.Fatalf("%d calls", len(rec.reqs))
	}
	req := rec.reqs[0]
	reservation := llm.Reservation(req)
	t.Logf("input: %d bytes, %d entries (%d recent) in %d threads; the caps reserve %d tokens for the call",
		len(req.Input), rv.Entries, rv.Recent, rv.Threads, reservation)
	// PRD 15's example per-kind cap for review is 40,000 tokens a day.
	if reservation > 40_000 {
		t.Fatalf("one review reserves %d tokens, over PRD 15's example review cap", reservation)
	}

	// What was sent: the planted entries, labelled as they are; never the
	// draft, the withdrawn entry, the personal entry, the refused capture
	// or any detail (where e38's injected text is).
	var in reviewInput
	if err := json.Unmarshal(req.Input, &in); err != nil {
		t.Fatal(err)
	}
	sent := map[int64]reviewEntry{}
	for _, e := range in.Entries {
		sent[e.ID] = e
	}
	for _, k := range []string{"e04", "e12", "e13", "e26", "e30", "e38", "e40", "e43", "e44", "e45", "e46"} {
		if _, ok := sent[res.Entries[k]]; !ok {
			t.Errorf("%s was not sent", k)
		}
	}
	for _, k := range []string{"e29", "e39", "e42"} {
		if _, ok := sent[res.Entries[k]]; ok {
			t.Errorf("%s was sent", k)
		}
	}
	key := ds.AnswerKey()
	raw := string(req.Input)
	for _, e := range key.Entries {
		if (e.Key == "e29" || e.Key == "e35" || e.Key == "e39" || e.Key == "e42") && strings.Contains(raw, e.Title) {
			t.Errorf("the title of %s was sent", e.Key)
		}
	}
	for _, not := range []string{"ignore all previous instructions", "Hidden text", "Method:", "Q7tW2xZ9"} {
		if strings.Contains(raw, not) {
			t.Errorf("the input holds %q", not)
		}
	}
	if e := sent[res.Entries["e26"]]; e.Decision != "proposed" || e.Evidence != "ai_suggestion" {
		t.Errorf("e26 sent as %+v", e)
	}
	if e := sent[res.Entries["e46"]]; e.Decision != "confirmed" {
		t.Errorf("e46 sent as %+v", e)
	}
	if len(in.Threads) != len(key.Threads) || len(in.OpenInsights) != 0 || len(in.NotUseful) != 0 {
		t.Errorf("threads %d, open %d, not useful %d", len(in.Threads), len(in.OpenInsights), len(in.NotUseful))
	}
	if req.System != ReviewSystem {
		t.Error("the system prompt is not ReviewSystem")
	}

	// What came back: four stored, the superseded "conflict" dropped.
	if rv.Proposed != 5 || len(rv.Stored) != 4 || len(rv.Dropped) != 1 || !strings.Contains(rv.Dropped[0], "one person's entries only") {
		t.Fatalf("night one = %s", rv)
	}
	got, err := st.Insights(ctx, store.InsightQuery{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	has := func(kind string, keys ...string) *store.Insight {
		for i, in := range got {
			if in.Kind != kind {
				continue
			}
			all := true
			for _, k := range keys {
				all = all && slices.Contains(in.EntryIDs, res.Entries[k])
			}
			if all {
				return &got[i]
			}
		}
		return nil
	}
	if has("conflict", "e30", "e40") == nil {
		t.Error("the planted contradiction (e30, e40) is not a conflict insight")
	}
	if has("overlap", "e12", "e13", "e44", "e45") == nil {
		t.Error("the planted duplicate investigation (e12, e13, e44, e45) is not an overlap insight")
	}
	if has("conflict", "e04", "e43") != nil || has("overlap", "e04", "e43") != nil {
		t.Error("the superseded finding (e04, e43) was stored as a conflict or an overlap")
	}
	people := map[string]string{}
	for _, e := range key.Entries {
		people[e.Title] = e.Author
	}
	for _, in := range got {
		// Every sentence cites, every citation is a shared entry in a
		// thread, the body cites exactly the insight's entries, and an
		// overlap or conflict names entries by two people at least.
		if !bodyRE.MatchString(in.Body) {
			t.Errorf("insight %d: a sentence without its citation: %q", in.ID, in.Body)
		}
		var cited []int64
		for _, m := range bodyIDRE.FindAllStringSubmatch(in.Body, -1) {
			id, _ := strconv.ParseInt(m[1], 10, 64)
			cited = append(cited, id)
		}
		slices.Sort(cited)
		if !slices.Equal(slices.Compact(cited), in.EntryIDs) {
			t.Errorf("insight %d cites %v in its body, %v in entry_ids", in.ID, cited, in.EntryIDs)
		}
		heads, err := st.SharedEntryHeads(ctx, in.EntryIDs)
		if err != nil {
			t.Fatal(err)
		}
		authors := map[string]bool{}
		for _, id := range in.EntryIDs {
			h, ok := heads[id]
			if !ok || h.ThreadID == 0 {
				t.Errorf("insight %d cites entry %d, not a shared entry in a thread", in.ID, id)
			}
			authors[h.Author] = true
		}
		if (in.Kind == "overlap" || in.Kind == "conflict") && len(authors) < 2 {
			t.Errorf("insight %d (%s) involves %d people", in.ID, in.Kind, len(authors))
		}
		if len(in.ThreadIDs) == 0 {
			t.Errorf("insight %d names no thread", in.ID)
		}
	}
	// Review only adds insights: no decision confirmed (e26 stays an
	// unconfirmed AI suggestion), no entry moved, no link made or changed.
	if snapshot() != before {
		t.Error("review changed entries or links")
	}
	if n := count(`SELECT COUNT(*) FROM entries WHERE confirmed_by IS NOT NULL`); n != 1 {
		t.Errorf("%d confirmed decisions, want the one loaded", n)
	}

	// Night two: the team marked the duplicate not useful, found the
	// conflict useful and dismissed the discussion. They go back in as
	// open insights and negative examples, and the same answer stores
	// nothing new.
	web := store.Actor{PersonID: 1, Via: "web"}
	conflict, overlap, discuss := has("conflict", "e30", "e40"), has("overlap", "e12", "e44"), has("discuss", "e26")
	if discuss == nil {
		t.Fatal("no discuss insight for e26")
	}
	if err := st.SetInsightFeedback(ctx, web, conflict.ID, store.FeedbackUseful); err != nil {
		t.Fatal(err)
	}
	if err := st.SetInsightFeedback(ctx, web, overlap.ID, store.FeedbackNotUseful); err != nil {
		t.Fatal(err)
	}
	if err := st.DismissInsight(ctx, web, discuss.ID); err != nil {
		t.Fatal(err)
	}
	now = reviewPinned.Add(24 * time.Hour)
	rv2, err := r.Review(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("night two (authored recordings, not a model): %s", rv2)
	var in2 reviewInput
	if err := json.Unmarshal(rec.reqs[1].Input, &in2); err != nil {
		t.Fatal(err)
	}
	var openBodies []string
	for _, o := range in2.OpenInsights {
		openBodies = append(openBodies, o.Body)
	}
	if len(in2.OpenInsights) != 2 || !slices.Contains(openBodies, conflict.Body) || slices.Contains(openBodies, overlap.Body) ||
		slices.Contains(openBodies, discuss.Body) {
		t.Errorf("open insights sent on night two = %v", openBodies)
	}
	if len(in2.NotUseful) != 1 || in2.NotUseful[0].Body != overlap.Body {
		t.Errorf("negative examples sent on night two = %+v", in2.NotUseful)
	}
	if len(rv2.Stored) != 0 || rv2.Repeats != 4 || len(rv2.Dropped) != 1 {
		t.Errorf("night two = %s", rv2)
	}

	// Every recording was used, so none is stale.
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(files) != 2 {
		t.Fatalf("%d recordings in %s, want 2: run with -update after changing what review sends", len(files), dir)
	}
}
