package jobs

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/store"
)

// A cap smaller than one review call is never reset away: the job fails,
// saying so, and is not postponed night after night.
func TestReviewCapSmallerThanOneCall(t *testing.T) {
	e := newReviewEnv(t, nil)
	e.r.LLM = &llm.Capped{Next: mustNotCall{t}, Caps: llm.Caps{Daily: 5_000, Zone: e.zone}, Usage: e.st, Now: e.clock.Now}
	id := e.enqueue()
	e.runOnce()
	if j := e.job(id); j.State != "failed" || !strings.Contains(j.LastError, "more than the whole cap") {
		t.Fatalf("job = %+v", j)
	}
	if n := e.count(`SELECT COUNT(*) FROM jobs WHERE kind = 'review'`); n != 1 {
		t.Fatalf("%d review jobs, want no postponed one", n)
	}
}

// Over ReviewInputBytes, entries are left out, the threads' older entries
// first, then the window's oldest, so one call stays within PRD 15's example
// review cap of 40,000 tokens.
func TestReviewInputBudget(t *testing.T) {
	e := newReviewEnv(t, func(reviewInput) any { return observations() })
	ctx := context.Background()
	var last int64
	for c := 0; c < 12; c++ {
		e.clock.Set(start.Add(-time.Duration(12-c) * time.Hour))
		nc := store.NewCapture{PersonID: e.cy.ID, Via: "mcp", Source: "claude-chat", Consent: store.ConsentExplicit, Share: true,
			IdempotencyKey: fmt.Sprintf("bulk-%d", c)}
		for i := 0; i < 10; i++ {
			title := fmt.Sprintf("Load test %02d-%d: ", c, i) + strings.Repeat("writers and locks ", 7)
			nc.Entries = append(nc.Entries, store.NewEntry{Kind: "experiment", Evidence: "tested", Title: title[:140],
				Body: strings.Repeat("Many writers, one file, some lock errors. ", 12)})
		}
		res, err := e.st.SaveCapture(ctx, nc)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range res.Entries {
			if err := e.st.SetEntryThread(ctx, store.Actor{Via: "job"}, s.ID, e.sqlite); err != nil {
				t.Fatal(err)
			}
			last = s.ID
		}
	}
	e.clock.Set(start)
	rv, err := e.r.Review(ctx)
	if err != nil {
		t.Fatal(err)
	}
	req := e.s.calls()[0]
	if rv.Trimmed == 0 || len(req.Input) > ReviewInputBytes {
		t.Fatalf("reviewed = %s; input %d bytes", rv, len(req.Input))
	}
	if n := llm.Reservation(req); n > 40_000 {
		t.Fatalf("one call reserves %d tokens", n)
	}
	in := e.s.input(0)
	sent := map[int64]bool{}
	for _, en := range in.Entries {
		sent[en.ID] = true
		if !en.Recent {
			t.Fatalf("an older entry (%d) was kept while recent ones were left out", en.ID)
		}
	}
	if !sent[last] || sent[e.boNew] || sent[e.adaOld] {
		t.Fatalf("kept the newest %v, the window's oldest %v, an older one %v", sent[last], sent[e.boNew], sent[e.adaOld])
	}
	t.Logf("%s; %d bytes, reservation %d", rv, len(req.Input), llm.Reservation(req))
}

// The answer's first 8 insights are kept; more are dropped, not a reason to
// reject the answer.
func TestReviewKeepsEight(t *testing.T) {
	var e *reviewEnv
	e = newReviewEnv(t, func(reviewInput) any {
		// Nine different sets of the four entries sent.
		var os []map[string]any
		all := []int64{e.adaOld, e.boNew, e.cyMail, e.adaDec}
		for mask := 1; mask <= 9; mask++ {
			var ids []int64
			for b, id := range all {
				if mask&(1<<b) != 0 {
					ids = append(ids, id)
				}
			}
			os = append(os, observe("gap", nil, say(fmt.Sprintf("Gap number %d", mask), ids...)))
		}
		return observations(os...)
	})
	rv, err := e.r.Review(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rv.Proposed != 9 || len(rv.Stored) != 8 || len(rv.Dropped) != 1 || !strings.Contains(rv.Dropped[0], "insight 9 (gap") ||
		!strings.Contains(rv.Dropped[0], "beyond the 8 asked for") {
		t.Fatalf("reviewed = %s", rv)
	}
}

// A thread's understanding goes to review cleaned as job refresh cleans a
// previous understanding: a sentence citing an entry withdrawn since, a
// draft, or an entry of another thread goes whole, as does an uncited line;
// and a long one is cut in whole lines, each still ending in its citations.
func TestReviewCleansUnderstanding(t *testing.T) {
	e := newReviewEnv(t, func(reviewInput) any { return observations() })
	ctx := context.Background()
	job := store.Actor{Via: "job"}
	sqlite := fmt.Sprintf("## What the load tests show\n- Ada's test found no lock errors. [#%d]\n"+
		"- Bo found lock errors at 50 writers. [#%d, #%d]\n- The withdrawn note said WITHDRAWN-TEXT. [#%d, #%d]\n"+
		"- A draft says DRAFT-TEXT. [#%d]\n- Cy's OTHER-THREAD note. [#%d]\n\n## Only withdrawn\n- GONE-ONLY. [#%d]\n"+
		"UNCITED-LINE without a citation\n- Unknown entry UNKNOWN-TEXT. [#9999]\n",
		e.adaOld, e.adaOld, e.boNew, e.adaOld, e.gone, e.draft, e.cyMail, e.gone)
	if _, err := e.st.SetUnderstanding(ctx, job, e.sqlite, sqlite); err != nil {
		t.Fatal(err)
	}
	var long strings.Builder
	long.WriteString("## Spam\n")
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&long, "- Outlook.com sent mail %d to the junk folder again today. [#%d]\n", i, e.cyMail)
	}
	if _, err := e.st.SetUnderstanding(ctx, job, e.mail, long.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.r.Review(ctx); err != nil {
		t.Fatal(err)
	}
	in := e.s.input(0)
	if len(in.Threads) != 2 {
		t.Fatalf("threads = %+v", in.Threads)
	}
	want := fmt.Sprintf("## What the load tests show\n- Ada's test found no lock errors. [#%d]\n- Bo found lock errors at 50 writers. [#%d, #%d]\n",
		e.adaOld, e.adaOld, e.boNew)
	if got := in.Threads[0].Understanding; got != want {
		t.Fatalf("sqlite understanding sent =\n%s\nwant\n%s", got, want)
	}
	for _, not := range []string{"WITHDRAWN-TEXT", "DRAFT-TEXT", "OTHER-THREAD", "GONE-ONLY", "UNCITED-LINE", "UNKNOWN-TEXT"} {
		if strings.Contains(string(e.s.calls()[0].Input), not) {
			t.Errorf("the input holds %q", not)
		}
	}
	mail := in.Threads[1].Understanding
	if n := len([]rune(mail)); n > ReviewUnderstandingRunes || n < ReviewUnderstandingRunes/2 {
		t.Fatalf("mail understanding is %d runes", n)
	}
	for _, line := range strings.Split(strings.TrimSuffix(mail, "\n"), "\n") {
		if _, ok := parseSentence(line); !ok && line != "## Spam" {
			t.Fatalf("a cut line: %q", line)
		}
	}
}
