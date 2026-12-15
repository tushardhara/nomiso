package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/mail"
	"github.com/tushardhara/nomiso/internal/store"
)

// needle is what a test looks for of a marker word: lower case, as the FTS5
// tokenizer stores it, and without its first two letters, since FTS5 leaf
// pages store a term as the part after the prefix it shares with the term
// before it.
func needle(marker string) string { return strings.ToLower(marker)[2:] }

// dumpHits reads every column of every row of every table in the database,
// the FTS5 shadow tables and sqlite_sequence included, whatever its declared
// type, and returns where each marker's needle appears, as "table.column".
func dumpHits(t *testing.T, st *store.Store, markers []string) map[string][]string {
	t.Helper()
	rows, err := st.DB.Query(`SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	rows.Close()
	if !slices.Contains(tables, "entries_fts_data") || !slices.Contains(tables, "audit") {
		t.Fatalf("tables = %v", tables)
	}
	hits := map[string][]string{}
	for _, table := range tables {
		rows, err := st.DB.Query(`SELECT * FROM "` + table + `"`)
		if err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		cols, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		for rows.Next() {
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatalf("%s: %v", table, err)
			}
			for i, v := range vals {
				var b []byte
				switch v := v.(type) {
				case []byte:
					b = v
				case string:
					b = []byte(v)
				default:
					continue
				}
				b = bytes.ToLower(b)
				for _, m := range markers {
					if bytes.Contains(b, []byte(needle(m))) {
						where := table + "." + cols[i]
						if !slices.Contains(hits[m], where) {
							hits[m] = append(hits[m], where)
						}
					}
				}
			}
		}
		rows.Close()
	}
	return hits
}

// PRD 10.5 and 18 ("withdrawal propagates"): an entry cited in an
// understanding, a revision, an insight, links, a pending digest and a
// pending meeting brief, a successor in a superseded chain, and an entry
// whose thread job place named after it are withdrawn by their author. After
// the withdrawals and one run of the queue (job refresh on llm.Fake), no
// column of any table holds a word of them, the dedupe tombstones being
// salted hashes; the search index has none; another member's search,
// get_thread view, insights and meeting brief never show them; and a retry
// of the digest and the brief sends neither. Before the withdrawals every
// word is found where it was planted, so the check is not vacuous.
func TestWithdrawalLeavesNoText(t *testing.T) {
	s := &scriptedRefresh{t: t, dir: t.TempDir()}
	e := newRefreshEnv(t, s)
	s.usage = e.st
	ctx := context.Background()
	zone, err := time.LoadLocation(TeamZone)
	if err != nil {
		t.Fatal(err)
	}
	markers := []string{"Zanthoquill", "Vellicatrix", "Quorbelline", "Glimmerwort", "Plimsquart", "Snorkelbane", "Brindlefax"}

	y := e.add(e.bo, true, "finding", "tested", "Writers fine at 200", "No lock errors in ten minutes.", e.th.ID)
	// w, ada's, superseded by succ, which carries Plimsquart.
	w := e.add(e.ada, true, "finding", "observation", "Old cache result", "Cold start 900 ms.", e.th.ID)
	title, body := "Plimsquart cache result", "Plimsquart retest: 300 ms."
	cr, err := e.st.CorrectEntry(ctx, store.Correction{PersonID: e.ada.ID, EntryID: w, Via: "mcp", Title: &title, Body: &body, Supersede: true})
	if err != nil {
		t.Fatal(err)
	}
	succ := cr.NewID
	// z, ada's, in a thread job place made for it alone.
	z := e.add(e.ada, true, "question", "observation", "Snorkelbane question", "Does snorkelbane hold?", 0)
	pr, err := e.st.ApplyPlacement(ctx, store.Actor{Via: "job"}, store.Placement{EntryID: z,
		NewThread: &store.NewThread{Title: "Snorkelbane", Objective: "Find out whether snorkelbane holds."}})
	if err != nil || !pr.Created {
		t.Fatalf("placement = %+v, %v", pr, err)
	}
	// e.add drops the place jobs sharing queues; x, added last, keeps its
	// own, with the hint.
	// x, ada's, in the thread, from a chat whose title and thread hint
	// carry its words.
	r, err := e.st.SaveCapture(ctx, store.NewCapture{PersonID: e.ada.ID, Via: "mcp", Source: "claude-chat",
		SourceRef: "Glimmerwort chat", Consent: store.ConsentExplicit, Share: true, IdempotencyKey: "k-x",
		Entries: []store.NewEntry{{Kind: "finding", Evidence: "tested", Title: "Zanthoquill cache warms in 40 ms",
			Body: "Vellicatrix measured it on staging.", Detail: "Quorbelline notes.", ThreadHint: "Zanthoquill hint"}}})
	if err != nil {
		t.Fatal(err)
	}
	x := r.Entries[0].ID
	if err := e.st.SetEntryThread(ctx, store.Actor{Via: "job"}, x, e.th.ID); err != nil {
		t.Fatal(err)
	}

	for _, l := range []store.NewLink{
		{From: x, To: y, Relation: store.RelContradicts, Origin: store.OriginAI, Note: "Zanthoquill run disagrees"},
		{From: y, To: succ, Relation: store.RelRelated, Origin: store.OriginAI, Note: "Plimsquart retest relates"},
	} {
		if _, err := e.st.CreateLink(ctx, store.Actor{Via: "job"}, l); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.st.CreateInsight(ctx, store.Actor{Via: "job"}, store.NewInsight{Kind: store.InsightConflict,
		Body: fmt.Sprintf("Zanthoquill and bo's writers may conflict [#%d, #%d].", x, y), EntryIDs: []int64{x, y},
		ThreadIDs: []int64{e.th.ID}}); err != nil {
		t.Fatal(err)
	}

	// Two refreshes, so the first understanding is a revision.
	s.answer = func(in refreshInput) any {
		return answerOf([]map[string]any{section("Cache",
			cited("Zanthoquill warms the cache in 40 ms.", x),
			cited("Plimsquart replaced the old cache result.", succ, w),
			cited("Bo's writers ran fine.", y))}, nil)
	}
	if rd := e.refresh(); rd.Sentences != 3 {
		t.Fatalf("first refresh = %+v", rd)
	}
	r2, err := e.st.SaveCapture(ctx, store.NewCapture{PersonID: e.bo.ID, Via: "mcp", Source: "claude-chat",
		Consent: store.ConsentExplicit, Share: true, IdempotencyKey: "k-y2",
		Entries: []store.NewEntry{{Kind: "finding", Evidence: "tested", Title: "Writers fine at 300", Body: "Still no lock errors."}}})
	if err != nil {
		t.Fatal(err)
	}
	y2 := r2.Entries[0].ID
	if err := e.st.SetEntryThread(ctx, store.Actor{Via: "job"}, y2, e.th.ID); err != nil {
		t.Fatal(err)
	}
	s.answer = func(in refreshInput) any {
		return answerOf([]map[string]any{section("Brindlefax cache",
			cited("Vellicatrix confirms zanthoquill.", x, y),
			cited("Bo's writers ran fine twice.", y, y2))}, []map[string]any{cited("Does plimsquart hold?", succ)})
	}
	if rd := e.refresh(); rd.Rev != 1 {
		t.Fatalf("second refresh = %+v", rd)
	}

	// The digest and the brief are stored, then every send fails: both wait
	// for a retry, holding the entries' words.
	e.clock.Advance(time.Minute)
	end := e.clock.Now()
	down := &Digester{Store: e.st, Mailer: &mail.Fake{Err: errors.New("mail is down")}, Zone: zone, Now: e.clock.Now}
	if _, err := down.Run(ctx, end); err == nil {
		t.Fatal("the digest went out with mail down")
	}
	if _, err := down.RunBrief(ctx, end); err == nil {
		t.Fatal("the brief went out with mail down")
	}
	if _, err := e.st.DB.Exec(`DELETE FROM jobs WHERE kind = 'refresh'`); err != nil {
		t.Fatal(err)
	}

	hits := dumpHits(t, e.st, markers)
	for marker, wants := range map[string][]string{
		"Zanthoquill": {"entries.title", "entries_fts_data.block", "threads.understanding_md", "thread_revisions.understanding_md",
			"insights.body", "links.note", "digests.body_md", "jobs.payload"},
		"Vellicatrix": {"entries.body", "threads.understanding_md"},
		"Quorbelline": {"entries.detail", "entries_fts_data.block"},
		"Glimmerwort": {"captures.source_ref"},
		"Plimsquart":  {"entries.title", "threads.understanding_md", "thread_revisions.understanding_md", "links.note", "digests.body_md"},
		"Snorkelbane": {"entries.title", "threads.title", "threads.objective", "digests.body_md"},
		"Brindlefax":  {"threads.understanding_md"},
	} {
		for _, want := range wants {
			if !slices.Contains(hits[marker], want) {
				t.Errorf("before: %s not planted in %s (found in %v)", marker, want, hits[marker])
			}
		}
	}
	if t.Failed() {
		t.FailNow()
	}
	if !fileHolds(t, e, "Zanthoquill") {
		t.Fatal("before: the database file does not hold the planted word")
	}

	// The withdrawals.
	for _, id := range []int64{x, succ, z} {
		wd, err := e.st.Withdraw(ctx, e.ada.ID, id, "mcp")
		if err != nil || !wd.Changed {
			t.Fatalf("withdraw %d = %+v, %v", id, wd, err)
		}
		if id == succ && !slices.Equal(wd.Unsuperseded, []int64{w}) {
			t.Fatalf("withdrawing the successor: %+v", wd)
		}
	}

	// One run of the queue: job refresh, queued by the withdrawals, once
	// per thread; and job place for x, which finds it withdrawn.
	e.q.Handle(KindPlace, func(context.Context, Job) error { return nil })
	calls := len(s.calls())
	s.answer = func(in refreshInput) any {
		return answerOf([]map[string]any{section("Cache", cited("Bo's writers ran fine twice.", y, y2))}, nil)
	}
	for i := 0; e.runOnce(); i++ {
		if i > 10 {
			t.Fatal("the queue does not settle")
		}
	}
	for _, in := range s.calls()[calls:] {
		raw, _ := json.Marshal(in)
		for _, m := range markers {
			if bytes.Contains(bytes.ToLower(raw), []byte(needle(m))) {
				t.Fatalf("%s reached the model after the withdrawal: %s", m, raw)
			}
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM jobs WHERE kind = 'refresh' AND state = 'done'`); n != 2 {
		t.Fatalf("%d refreshes ran, want one per thread", n)
	}
	for _, th := range []int64{e.th.ID, pr.ThreadID} {
		if got := e.thread(th); got.Stale {
			t.Fatalf("thread %d still stale after one refresh", th)
		}
	}

	// A retry of the digest and the brief sends the corrected copies only,
	// under keys of their own.
	up := &mail.Fake{}
	retry := &Digester{Store: e.st, Mailer: up, Zone: zone, Now: e.clock.Now}
	if _, err := retry.Run(ctx, end); err != nil {
		t.Fatal(err)
	}
	if _, err := retry.RunBrief(ctx, end); err != nil {
		t.Fatal(err)
	}
	if len(up.Sent()) != 4 {
		t.Fatalf("%d messages on the retry, want 2 people x 2", len(up.Sent()))
	}
	for _, m := range up.Sent() {
		for _, mk := range markers {
			if strings.Contains(strings.ToLower(m.Subject+m.Text), needle(mk)) {
				t.Fatalf("the retry sent %s: %s", mk, m.Text)
			}
		}
		if !strings.Contains(m.IdempotencyKey, "/corrected-") || !strings.Contains(m.Text, CorrectedNote) {
			t.Fatalf("retry message = %+v", m)
		}
	}

	// Nothing of them anywhere.
	if hits := dumpHits(t, e.st, markers); len(hits) != 0 {
		t.Fatalf("after: words of withdrawn entries remain in %v", hits)
	}
	for _, m := range markers {
		var n int
		if err := e.st.DB.QueryRow(`SELECT COUNT(*) FROM entries_fts WHERE entries_fts MATCH ?`, `"`+strings.ToLower(m)+`"`).Scan(&n); err != nil || n != 0 {
			t.Fatalf("FTS finds %s: %d, %v", m, n, err)
		}
	}

	// Bo, another member, sees none of them.
	var seen []string
	look := func(what string, v any) {
		raw, _ := json.Marshal(v)
		for _, m := range markers {
			if bytes.Contains(bytes.ToLower(raw), []byte(needle(m))) {
				seen = append(seen, what+": "+m)
			}
		}
	}
	for _, m := range append(markers, "") {
		hits, err := e.st.Search(ctx, store.SearchQuery{ReaderID: e.bo.ID, Text: m, Limit: 25})
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range hits {
			if h.ID == x || h.ID == succ || h.ID == z {
				seen = append(seen, fmt.Sprintf("search %q: entry %d", m, h.ID))
			}
		}
		look("search "+m, hits)
	}
	for _, th := range []int64{e.th.ID, pr.ThreadID} {
		v, err := e.st.ViewThread(ctx, e.bo.ID, th)
		if err != nil {
			t.Fatal(err)
		}
		look("get_thread", v)
	}
	ins, err := e.st.Insights(ctx, store.InsightQuery{IncludeDismissed: true, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	look("insights", ins)
	pb, err := PrepareMeeting(ctx, e.st, nil, zone, e.clock.Now(), MaxBriefDays)
	if err != nil {
		t.Fatal(err)
	}
	look("prepare_meeting", pb)
	if len(seen) > 0 {
		t.Fatalf("another member sees withdrawn text: %v", seen)
	}

	// Nor does the file: with secure_delete, once the WAL is checkpointed
	// no page of the database file holds their words.
	for _, m := range markers {
		if fileHolds(t, e, m) {
			t.Errorf("the database file holds %s", m)
		}
	}
}

// fileHolds checkpoints the WAL into the database file, truncating it, and
// reports whether the file's bytes hold marker's needle.
func fileHolds(t *testing.T, e *refreshEnv, marker string) bool {
	t.Helper()
	if _, err := e.st.DB.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	held := false
	for _, p := range []string{e.path, e.path + "-wal"} {
		raw, err := os.ReadFile(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		held = held || bytes.Contains(bytes.ToLower(raw), []byte(needle(marker)))
	}
	return held
}

// PRD 10.5 step 5: an entry in a digest already emailed. Withdrawal corrects
// the stored copy but the email is out; the author asks for the notice, and
// job correction sends every enabled person one line, once, holding the
// entry's id and the digest's date and nothing of its text.
func TestCorrectionNotice(t *testing.T) {
	e := newRefreshEnv(t, mustNotCall{t})
	ctx := context.Background()
	zone, err := time.LoadLocation(TeamZone)
	if err != nil {
		t.Fatal(err)
	}
	x := e.add(e.ada, true, "finding", "tested", "Zanthoquill result", "Zanthoquill body.", e.th.ID)
	e.clock.Advance(time.Minute)
	sent := &mail.Fake{}
	d := &Digester{Store: e.st, Mailer: sent, Zone: zone, Now: e.clock.Now}
	end := e.clock.Now()
	res, err := d.Run(ctx, end)
	if err != nil || res.Digest.DeliveredAt == "" {
		t.Fatalf("digest = %+v, %v", res, err)
	}
	wd, err := e.st.Withdraw(ctx, e.ada.ID, x, "web")
	if err != nil || len(wd.EmailedDigests) != 1 || wd.EmailedDigests[0].ID != res.Digest.ID {
		t.Fatalf("withdrawal = %+v, %v", wd, err)
	}
	if n := e.count(`SELECT COUNT(*) FROM jobs WHERE kind = ?`, KindCorrection); n != 0 {
		t.Fatal("a notice was queued without the author asking")
	}
	if _, err := e.st.RequestCorrectionNotice(ctx, e.ada.ID, x, "web"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB.Exec(`DELETE FROM jobs WHERE kind = 'refresh'`); err != nil {
		t.Fatal(err)
	}
	notices := &mail.Fake{}
	e.q.Handle(KindCorrection, (&Corrector{Store: e.st, Mailer: notices, Zone: zone}).Handle)
	if !e.runOnce() || e.runOnce() {
		t.Fatal("want one correction job")
	}
	got := notices.Sent()
	if len(got) != 2 {
		t.Fatalf("%d notices, want one per person", len(got))
	}
	wantText := fmt.Sprintf("Entry #%d, in %s, was withdrawn by its author: please disregard it.\n", x,
		DigestName(wd.EmailedDigests[0], zone))
	for _, m := range got {
		if m.Text != wantText || strings.Count(m.Text, "\n") != 1 || strings.Contains(strings.ToLower(m.Text+m.Subject), "zanthoquill") ||
			!strings.HasPrefix(m.IdempotencyKey, fmt.Sprintf("nomiso-correction/%d/", x)) {
			t.Fatalf("notice = %+v", m)
		}
	}
	// Asking again queues nothing.
	if cn, err := e.st.RequestCorrectionNotice(ctx, e.ada.ID, x, "mcp"); err != nil || cn.Queued {
		t.Fatalf("second request = %+v, %v", cn, err)
	}
	// The stored copy was corrected, and is not sent again: it was delivered.
	stored, err := e.st.DigestByID(ctx, res.Digest.ID)
	if err != nil || !stored.Corrected || strings.Contains(stored.BodyMD, "Zanthoquill") {
		t.Fatalf("stored digest = %+v, %v", stored, err)
	}
	if again, err := d.Run(ctx, end); err != nil || again.Sent != 0 || len(sent.Sent()) != 2 {
		t.Fatalf("delivered digest sent again: %+v, %v", again, err)
	}
}

// The corrected copy's key differs from the first copy's, and from one
// correction to the next, while an uncorrected copy keeps DigestKey.
func TestDigestCopyKey(t *testing.T) {
	dg := store.Digest{Kind: store.DigestDaily, PeriodEnd: "2026-12-09T14:30:00.000Z", BodyMD: "one"}
	base := DigestKey(dg.Kind, dg.PeriodEnd, "ada@example.com")
	if DigestCopyKey(dg, "ada@example.com") != base {
		t.Fatal("an uncorrected copy changed key")
	}
	dg.Corrected = true
	k1 := DigestCopyKey(dg, "ada@example.com")
	dg.BodyMD = "two"
	k2 := DigestCopyKey(dg, "ada@example.com")
	if !strings.HasPrefix(k1, base+"/corrected-") || k1 == k2 || len(k2) > 256 {
		t.Fatalf("keys %q %q", k1, k2)
	}
}
