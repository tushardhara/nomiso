package jobs

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/store"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// e1 is 20:00 India time on 9 Dec 2026, when a daily digest's period ended.
var e1 = time.Date(2026, 12, 9, 14, 30, 0, 0, time.UTC)

func day(n int) time.Time { return e1.Add(time.Duration(n) * 24 * time.Hour) }

// people seeds founders, their captures and entries with chosen times.
type people struct {
	e   *env
	ids map[string]int64
	n   int
}

func addPeople(e *env, names ...string) *people {
	e.t.Helper()
	p := &people{e: e, ids: map[string]int64{}}
	for _, name := range names {
		pr, err := e.st.AddPerson(context.Background(), name, name+"@example.com")
		if err != nil {
			e.t.Fatal(err)
		}
		p.ids[name] = pr.ID
	}
	return p
}

func (p *people) exec(q string, args ...any) int64 {
	p.e.t.Helper()
	res, err := p.e.st.DB.Exec(q, args...)
	if err != nil {
		p.e.t.Fatalf("%s: %v", q, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (p *people) capture(name, source, consent string, at time.Time, raw, ref string) int64 {
	p.e.t.Helper()
	p.n++
	var r, sr any
	if raw != "" {
		r = raw
	}
	if ref != "" {
		sr = ref
	}
	return p.exec(`INSERT INTO captures (person_id, source, source_ref, consent, idempotency_key, raw_text, created)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, p.ids[name], source, sr, consent, fmt.Sprintf("key-%d", p.n), r, ts(at))
}

// ent is one entry to seed. Its capture is made at created, from source
// (claude-chat if empty).
type ent struct {
	kind, evidence, status string // default finding, observation, shared
	title, body, detail    string
	source                 string
	created                time.Time
	shared                 *time.Time // shared_at; nil leaves it NULL
	confirmedBy            string
	resolved               bool
}

func (p *people) entry(name string, x ent) int64 {
	p.e.t.Helper()
	if x.kind == "" {
		x.kind = "finding"
	}
	if x.evidence == "" {
		x.evidence = "observation"
	}
	if x.status == "" {
		x.status = "shared"
	}
	if x.source == "" {
		x.source = "claude-chat"
	}
	if x.body == "" && x.status != "withdrawn" {
		x.body = "Why it matters."
	}
	var detail, shared, confirmed any
	if x.detail != "" {
		detail = x.detail
	}
	if x.shared != nil {
		shared = ts(*x.shared)
	}
	if x.confirmedBy != "" {
		confirmed = p.ids[x.confirmedBy]
	}
	// A draft is what an assistant saved unasked: consent none (PRD 10.1).
	consent := "explicit"
	if x.status == "draft" {
		consent = "none"
	}
	c := p.capture(name, x.source, consent, x.created, "", "")
	return p.exec(`INSERT INTO entries (capture_id, author_id, kind, evidence, title, body, detail, status,
		confirmed_by, resolved, created, shared_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c, p.ids[name], x.kind, x.evidence, x.title, x.body, detail, x.status, confirmed, x.resolved, ts(x.created), shared)
}

// share adds a shared finding created and shared at at.
func (p *people) share(name, title string, at time.Time) int64 {
	p.e.t.Helper()
	return p.entry(name, ent{title: title, created: at, shared: &at})
}

// storeTemplate stores the template digest or brief of kind for the period
// ending at end, reaching back first, as the retired digest job stored it
// before nomiso stopped emailing: what a withdrawal renders again.
func (e *env) storeTemplate(kind string, end time.Time, first time.Duration) store.Digest {
	e.t.Helper()
	loc := kolkata(e.t)
	dg, created, err := e.st.CreateDigest(context.Background(), store.NewDigest{Kind: kind, End: end, FirstPeriod: first,
		Synthesis: DigestSynthesis, Render: func(in store.DigestInput) (string, error) { return renderTemplate(in, loc, ""), nil }})
	if err != nil || !created {
		e.t.Fatalf("store the %s digest: created %v, %v", kind, created, err)
	}
	return dg
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test -update to create it)", err)
	}
	if got != string(want) {
		t.Fatalf("%s differs (go test -update rewrites it)\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

// The daily template a stored digest is made again with after a withdrawal
// (CorrectedDigestRender), on one full day: what is listed, what is not,
// and the text.
func TestDigestTemplate(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := addPeople(e, "ada", "bo", "cy", "dee", "eve", "fay")
	if _, err := e.st.DisablePerson(ctx, "dee"); err != nil {
		t.Fatal(err)
	}
	// fay is invited and has not signed in: no digest, no capture line.
	if _, err := e.st.DB.ExecContext(ctx, `UPDATE people SET invite_expires = '2027-01-01T00:00:00.000Z' WHERE name = 'fay'`); err != nil {
		t.Fatal(err)
	}
	end, start := e1, day(-1)
	at := func(d time.Duration) *time.Time { x := end.Add(d); return &x }

	want := []int64{
		p.entry("ada", ent{kind: "decision", title: "Store everything in one SQLite file",
			body: "One file, backed up by Litestream to R2. Nothing else to run.", created: *at(-2 * time.Hour), shared: at(-2 * time.Hour)}),
		p.entry("ada", ent{evidence: "tested", title: "FTS5 finds entries\nby title words",
			body: "Searched 60 seeded entries:\n\n\tevery title word matched. ‮The bm25 ranking put the\aright entry first in 23 of 25 questions, " +
				"and the two misses were questions written with words that appear in no entry at all. Details in the detail field, which the digest never shows.",
			detail: "DETAIL-ONLY-TEXT", created: *at(-5 * time.Hour), shared: at(-5 * time.Hour)}),
		// Exactly at the start of the period: in.
		p.entry("ada", ent{kind: "experiment", evidence: "external_claim", title: "Resend keeps idempotency keys a day",
			created: start, shared: &start}),
		p.entry("bo", ent{kind: "question", evidence: "ai_suggestion", title: "Should a quiet day still send a digest?",
			created: *at(-time.Hour), shared: at(-time.Hour)}),
		p.entry("bo", ent{kind: "decision", evidence: "tested", title: "Send the digest at 20:00 India time",
			confirmedBy: "ada", created: *at(-3 * time.Hour), shared: at(-3 * time.Hour)}),
		p.entry("bo", ent{kind: "question", title: "Which zone do we schedule in?", resolved: true,
			created: *at(-30 * time.Minute), shared: at(-30 * time.Minute)}),
		// A disabled person's shared entries stay, and are listed.
		p.entry("dee", ent{kind: "hypothesis", evidence: "ai_suggestion", title: "Founders read the digest on phones",
			created: *at(-4 * time.Hour), shared: at(-4 * time.Hour)}),
	}
	// Never listed: a draft (even one with shared_at set), a withdrawn entry,
	// one shared exactly at the end (next period) and one just before the start.
	p.entry("ada", ent{status: "draft", title: "DRAFT-TITLE", created: *at(-time.Hour), shared: at(-time.Hour)})
	withdrawn := p.entry("bo", ent{status: "withdrawn", created: *at(-time.Hour), shared: at(-time.Hour)})
	p.entry("ada", ent{title: "NEXT-PERIOD-TITLE", created: end, shared: &end})
	p.entry("ada", ent{title: "BEFORE-PERIOD-TITLE", created: start.Add(-ms), shared: at(-24*time.Hour - ms)})
	// Captures: raw text and source_ref never appear.
	p.capture("ada", "web-paste", "explicit", end.Add(-20*time.Minute), "PASTED-RAW-TEXT", "SOURCE-REF-TEXT")
	p.capture("ada", "claude-code", "explicit", end.Add(-10*time.Minute), "", "SOURCE-REF-TEXT")
	p.capture("cy", "claude-code", "explicit", end.Add(-72*time.Hour), "", "")
	p.capture("cy", "codex", "explicit", end.Add(30*time.Second), "", "") // after the period: not counted
	p.capture("dee", "claude-code", "explicit", end.Add(-time.Hour), "", "")
	// An unasked save: its time is not shown (ada's claude-code stays 19:50,
	// and the draft above adds no claude-chat time).
	p.capture("ada", "claude-code", "none", end.Add(-5*time.Minute), "", "")

	e.clock.Set(end.Add(time.Minute))
	dg := e.storeTemplate(store.DigestDaily, end, 24*time.Hour)
	golden(t, "digest_day.golden", dg.BodyMD)

	slices.Sort(want)
	if !slices.Equal(dg.EntryIDs, want) {
		t.Fatalf("entry_ids = %v, want %v", dg.EntryIDs, want)
	}
	if slices.Contains(dg.EntryIDs, withdrawn) {
		t.Fatal("withdrawn entry listed")
	}
	if dg.PeriodStart != ts(start) || dg.PeriodEnd != ts(end) || dg.Synthesis != "template" || dg.Corrected {
		t.Fatalf("digest = %+v", dg)
	}
	for _, bad := range []string{"@", "PASTED-RAW-TEXT", "SOURCE-REF-TEXT", "DETAIL-ONLY-TEXT", "DRAFT-TITLE",
		"NEXT-PERIOD-TITLE", "BEFORE-PERIOD-TITLE", "‮", "\a", "no activity"} {
		if strings.Contains(dg.BodyMD, bad) {
			t.Errorf("body contains %q", bad)
		}
	}

	if got := DigestName(store.DigestRef{Kind: dg.Kind, PeriodEnd: dg.PeriodEnd}, kolkata(t)); got != "the digest of Wed 9 Dec 2026" {
		t.Fatalf("name = %q", got)
	}
}

// A quiet day's digest says nothing was shared and keeps the capture status.
func TestDigestEmptyDay(t *testing.T) {
	e := newEnv(t)
	p := addPeople(e, "ada", "bo")
	p.capture("ada", "codex", "explicit", e1.Add(-50*time.Hour), "", "")
	p.entry("ada", ent{status: "draft", title: "DRAFT-TITLE", created: e1.Add(-time.Hour)})
	e.clock.Set(e1.Add(time.Minute))
	dg := e.storeTemplate(store.DigestDaily, e1, 24*time.Hour)
	golden(t, "digest_empty.golden", dg.BodyMD)
	var raw string
	if err := e.st.DB.QueryRow(`SELECT entry_ids FROM digests WHERE id = ?`, dg.ID).Scan(&raw); err != nil || raw != "[]" {
		t.Fatalf("entry_ids = %q, %v; want []", raw, err)
	}
	// ada's only capture in the period was an unasked save that made a
	// draft: it is not shown, so nothing hints that the draft exists.
	if !strings.Contains(dg.BodyMD, "- ada: no captures received since 7 Dec 18:00; last per source: codex 7 Dec 18:00\n") ||
		strings.Contains(dg.BodyMD, "claude-chat") {
		t.Fatalf("body:\n%s", dg.BodyMD)
	}
}

func TestOneLine(t *testing.T) {
	for _, c := range []struct {
		in    string
		limit int
		want  string
	}{
		{"a\n\n\tb  c", 0, "a b c"},
		{"bell\ahere", 0, "bell here"},
		{"left ‮right​", 0, "left right"},
		{"bad \xff byte", 0, "bad byte"},
		{"ōōōōō", 3, "ōōō…"},
		{"ab cd", 3, "ab…"},
		{"short", 10, "short"},
	} {
		if got := oneLine(c.in, c.limit); got != c.want {
			t.Errorf("oneLine(%q, %d) = %q, want %q", c.in, c.limit, got, c.want)
		}
	}
}
