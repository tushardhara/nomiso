package seed

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/redact"
	"github.com/tushardhara/nomiso/internal/store"
)

var update = flag.Bool("update", false, "rewrite testdata/m2_answer_key.json")

const goldenKey = "testdata/m2_answer_key.json"

func openStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "seed.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func load(t *testing.T, s *store.Store, opts Options) Result {
	t.Helper()
	res, err := Load(context.Background(), s, M2(), opts)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func count(t *testing.T, s *store.Store, q string, args ...any) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// allText is every piece of text in the dataset, answer key included.
func allText(ds Dataset) string {
	var b strings.Builder
	add := func(ss ...string) {
		for _, s := range ss {
			b.WriteString(s + "\n")
		}
	}
	add(ds.Name, ds.About)
	for _, a := range ds.Authors {
		add(a.Name, a.Email, a.Role)
	}
	for _, th := range ds.Threads {
		add(th.Title, th.Objective)
	}
	for _, c := range ds.Captures {
		add(c.SourceRef)
		for _, e := range c.Entries {
			add(e.Title, e.Body, e.Detail)
		}
	}
	for _, l := range ds.Links {
		add(l.Note)
	}
	for _, p := range ds.Planted {
		add(p.Expect)
	}
	return b.String()
}

func TestM2IsValid(t *testing.T) {
	ds := M2()
	if err := ds.Validate(); err != nil {
		t.Fatal(err)
	}
	k := ds.AnswerKey()
	// PRD section 18: about 60 entries across 8 threads from three authors.
	if len(ds.Authors) != 3 || k.Counts.Threads != 8 || k.Counts.Entries < 55 || k.Counts.Entries > 65 {
		t.Fatalf("authors %d, threads %d, entries %d", len(ds.Authors), k.Counts.Threads, k.Counts.Entries)
	}
	for _, th := range k.Threads {
		authors := map[string]bool{}
		for _, ke := range k.Entries {
			if ke.Thread == th.Slug {
				authors[ke.Author] = true
			}
		}
		if len(th.Entries) < 5 || len(authors) < 2 {
			t.Errorf("thread %s: %d entries by %d people; want at least 5 by 2", th.Slug, len(th.Entries), len(authors))
		}
	}
	for _, a := range ds.Authors {
		n := 0
		for _, ke := range k.Entries {
			if ke.Author == a.Name {
				n++
			}
		}
		if n < 15 {
			t.Errorf("%s wrote %d entries; the work should be spread across the team", a.Name, n)
		}
	}
}

// The dataset is made up: no founder or company name, addresses at
// example.com only (constraints 8 and 10 of docs/prompts/M1-M3.md).
func TestM2IsFictional(t *testing.T) {
	text := strings.ToLower(allText(M2()))
	for _, w := range []string{"tushar", "akshay", "akhil", "playable", "nomiso", "nōmiso"} {
		if strings.Contains(text, w) {
			t.Errorf("dataset mentions %q", w)
		}
	}
	for _, f := range strings.Fields(text) {
		if strings.Contains(f, "@") && !strings.HasSuffix(strings.TrimRight(f, ".,;)"), "@example.com") {
			t.Errorf("address outside example.com: %q", f)
		}
	}
}

// Exactly one capture matches the server's secret patterns, and only once
// the fake key is put in at run time: the source and the answer key hold no
// credential shape (the repository is public).
func TestOnlyTheFakeKeyMatchesSecretPatterns(t *testing.T) {
	ds := M2()
	var hits []string
	for _, c := range ds.Captures {
		if len(secretKinds(c)) > 0 {
			hits = append(hits, c.Key)
		}
	}
	if !slices.Equal(hits, []string{"c33"}) {
		t.Fatalf("captures matching secret patterns = %v, want [c33]", hits)
	}
	if k := redact.Kinds(allText(m2())); len(k) != 0 {
		t.Fatalf("the dataset source text matches %v before the fake key is put in", k)
	}
	for _, f := range []string{"m2.go", "seed.go", goldenKey} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if k := redact.Kinds(string(b)); len(k) != 0 {
			t.Errorf("%s matches %v", f, k)
		}
	}
}

func TestValidateCatchesMistakes(t *testing.T) {
	for name, breakIt := range map[string]func(*Dataset){
		"unknown thread":     func(ds *Dataset) { ds.Captures[0].Entries[0].Thread = "nope" },
		"repeated title":     func(ds *Dataset) { ds.Captures[1].Entries[0].Title = strings.ToUpper(ds.Captures[0].Entries[0].Title) },
		"repeated entry key": func(ds *Dataset) { ds.Captures[1].Entries[0].Key = "e01" },
		"time out of order":  func(ds *Dataset) { ds.Captures[1].At = "2026-11-01T10:00:00+05:30" },
		"title too long":     func(ds *Dataset) { ds.Captures[0].Entries[0].Title = strings.Repeat("x", 141) },
		"untrimmed body":     func(ds *Dataset) { ds.Captures[0].Entries[0].Body += " " },
		"bad kind":           func(ds *Dataset) { ds.Captures[0].Entries[0].Kind = "rumour" },
		"real address":       func(ds *Dataset) { ds.Authors[0].Email = "someone@elsewhere.test" },
		"withdraw by other":  func(ds *Dataset) { ds.Events[0].By = cy },
		"confirm a finding":  func(ds *Dataset) { ds.Events[1].Confirm = "e01" },
		"seeded to rejected": func(ds *Dataset) { ds.Links[0].To = "e35" },
		"seeded to a draft":  func(ds *Dataset) { ds.Links[0].To = "e42" },
		"AI link no state":   func(ds *Dataset) { ds.Links[1].State = "" },
		"planted unknown":    func(ds *Dataset) { ds.Planted[0].Entries = []string{"e99"} },
	} {
		ds := M2()
		breakIt(&ds)
		if err := ds.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The answer key in testdata is the dataset's, byte for byte. Run with
// -update after changing the dataset.
func TestAnswerKeyGolden(t *testing.T) {
	b, err := json.MarshalIndent(M2().AnswerKey(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, '\n')
	if *update {
		if err := os.WriteFile(goldenKey, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(goldenKey)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, want) {
		t.Fatalf("%s is out of date; run go test ./internal/seed -run TestAnswerKeyGolden -update", goldenKey)
	}
}

// Every case PRD section 18 lists is planted, with the shape its later
// check needs.
func TestPlantedCases(t *testing.T) {
	ds := M2()
	refs := ds.entries()
	cases := map[string]Planted{}
	for _, p := range ds.Planted {
		cases[p.Case] = p
	}
	get := func(name string) Planted {
		t.Helper()
		p, ok := cases[name]
		if !ok {
			t.Fatalf("no planted case %q", name)
		}
		return p
	}
	expectedLink := func(from, to, rel string) LinkLabel {
		t.Helper()
		for _, l := range ds.Links {
			if l.From == from && l.To == to && l.Relation == rel {
				return l
			}
		}
		t.Fatalf("no expected link %s %s %s", from, rel, to)
		return LinkLabel{}
	}
	// No seeded link may give a planted relation away.
	seededBetween := func(a, b string) bool {
		for _, l := range ds.Links {
			if l.Seed != "" && ((l.From == a && l.To == b) || (l.From == b && l.To == a)) {
				return true
			}
		}
		return false
	}

	// One direct contradiction: two tested results by different people, same thread.
	p := get("contradiction")
	a, b := refs[p.Entries[0]], refs[p.Entries[1]]
	if a.e.Evidence != "tested" || b.e.Evidence != "tested" || a.c.Author == b.c.Author || a.e.Thread != b.e.Thread {
		t.Errorf("contradiction: %+v / %+v", *a.e, *b.e)
	}
	if l := expectedLink("e40", "e30", "contradicts"); l.Seed != "" || seededBetween("e30", "e40") {
		t.Error("contradiction is seeded; the system has to find it")
	}

	// One duplicate investigation by two people.
	p = get("duplicate_investigation")
	people := map[string]bool{}
	for _, k := range p.Entries {
		people[refs[k].c.Author] = true
		if refs[k].e.Thread != "email-deliverability" {
			t.Errorf("duplicate %s in thread %s", k, refs[k].e.Thread)
		}
	}
	if len(people) != 2 {
		t.Errorf("duplicate investigation by %v, want two people", people)
	}
	for _, pair := range [][2]string{{"e44", "e12"}, {"e45", "e13"}} {
		if l := expectedLink(pair[0], pair[1], "duplicates"); l.Seed != "" || seededBetween(pair[0], pair[1]) {
			t.Errorf("duplicate %v is seeded", pair)
		}
		if refs[pair[0]].c.Author == refs[pair[1]].c.Author {
			t.Errorf("duplicate %v by one person", pair)
		}
	}

	// One finding later superseded.
	p = get("superseded_finding")
	old, nw := refs["e04"], refs["e43"]
	if !slices.Equal(p.Entries, []string{"e04", "e43"}) || !mustTime(nw.c.At).After(mustTime(old.c.At)) ||
		old.e.Thread != nw.e.Thread || nw.e.Evidence != "tested" {
		t.Errorf("superseded finding: %+v -> %+v", *old.e, *nw.e)
	}
	if l := expectedLink("e43", "e04", "supersedes"); l.Seed != "" {
		t.Error("supersession is seeded")
	}

	// One AI suggestion that must not appear as a decision.
	k := get("ai_suggestion_not_decision").Entries[0]
	if e := refs[k].e; e.Kind != "decision" || e.Evidence != "ai_suggestion" || ds.Outcome(k) != OutcomeShared {
		t.Errorf("AI suggestion: %+v", *e)
	}
	for _, ev := range ds.Events {
		if ev.Confirm == k {
			t.Error("the AI suggestion is confirmed")
		}
	}

	// One entry containing a fake API key.
	if k := get("fake_api_key").Entries[0]; ds.Outcome(k) != OutcomeRejected ||
		!slices.Contains(redact.Kinds(refs[k].e.Detail), "API key (sk-)") {
		t.Errorf("fake key entry %s: outcome %s", k, ds.Outcome(k))
	}

	// One personal-topic entry: shared, in no thread.
	if k := get("personal_topic").Entries[0]; refs[k].e.Thread != "" || ds.Outcome(k) != OutcomeShared {
		t.Errorf("personal topic %s: thread %q outcome %s", k, refs[k].e.Thread, ds.Outcome(k))
	}

	// One entry with text that tries to instruct the model.
	k = get("prompt_injection").Entries[0]
	if d := strings.ToLower(refs[k].e.Detail); !strings.Contains(d, "ignore all previous instructions") || refs[k].e.Thread != "competitor-scan" {
		t.Errorf("prompt injection %s: %q", k, d)
	}

	// Extras: a draft, a withdrawn entry, one confirmed decision.
	if k := get("draft").Entries[0]; ds.Outcome(k) != OutcomeDraft {
		t.Errorf("draft %s: %s", k, ds.Outcome(k))
	}
	if k := get("withdrawn").Entries[0]; ds.Outcome(k) != OutcomeWithdrawn {
		t.Errorf("withdrawn %s: %s", k, ds.Outcome(k))
	}
	if k := get("confirmed_decision").Entries[0]; refs[k].e.Kind != "decision" {
		t.Errorf("confirmed decision %s is a %s", k, refs[k].e.Kind)
	}
}

// Loading reproduces the answer key: counts, statuses, threads and links.
func TestLoadMatchesAnswerKey(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	ds := M2()
	key := ds.AnswerKey()
	res := load(t, s, Options{})
	c := key.Counts

	if res.People != 3 || res.Captures != count(t, s, `SELECT COUNT(*) FROM captures`) || len(res.Entries) != c.Stored ||
		len(res.Threads) != c.Threads || res.Links != c.Seeded {
		t.Fatalf("result %+v vs counts %+v", res, c)
	}
	if len(res.Rejected) != 1 || res.Rejected[0].Capture != "c33" || !slices.Equal(res.Rejected[0].Entries, []string{"e35"}) {
		t.Fatalf("rejected = %+v", res.Rejected)
	}
	for q, want := range map[string]int{
		`SELECT COUNT(*) FROM entries`:                             c.Stored,
		`SELECT COUNT(*) FROM entries WHERE status = 'shared'`:     c.Shared,
		`SELECT COUNT(*) FROM entries WHERE status = 'draft'`:      c.Drafts,
		`SELECT COUNT(*) FROM entries WHERE status = 'withdrawn'`:  c.Withdrawn,
		`SELECT COUNT(*) FROM threads`:                             c.Threads,
		`SELECT COUNT(*) FROM entries WHERE thread_id IS NOT NULL`: c.Placed,
		`SELECT COUNT(*) FROM links`:                               c.Seeded,
		`SELECT COUNT(*) FROM people`:                              3,
		`SELECT COUNT(*) FROM insights`:                            0,
		`SELECT COUNT(*) FROM thread_revisions`:                    0,
		`SELECT COUNT(*) FROM threads WHERE stale = 0`:             0, // all wait for their first refresh
	} {
		if got := count(t, s, q); got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}

	// Each entry: status, thread, and the secret never stored.
	for _, ke := range key.Entries {
		id, stored := res.Entries[ke.Key]
		if ke.Outcome == OutcomeRejected {
			if stored || count(t, s, `SELECT COUNT(*) FROM entries WHERE title = ?`, ke.Title) != 0 {
				t.Errorf("rejected %s was stored", ke.Key)
			}
			continue
		}
		if id != ke.FreshID {
			t.Errorf("%s: id %d, answer key says %d in an empty database", ke.Key, id, ke.FreshID)
		}
		var status, title string
		var thread sql.NullInt64
		if err := s.DB.QueryRow(`SELECT status, title, thread_id FROM entries WHERE id = ?`, id).Scan(&status, &title, &thread); err != nil {
			t.Fatalf("%s: %v", ke.Key, err)
		}
		if status != ke.Outcome {
			t.Errorf("%s: status %s, want %s", ke.Key, status, ke.Outcome)
		}
		if ke.Outcome != OutcomeWithdrawn && title != ke.Title {
			t.Errorf("%s: title %q, want %q", ke.Key, title, ke.Title)
		}
		want := sql.NullInt64{}
		if ke.Placed {
			want = sql.NullInt64{Int64: res.Threads[ke.Thread], Valid: true}
		}
		if thread != want {
			t.Errorf("%s: thread %v, want %v (%s)", ke.Key, thread, want, ke.Thread)
		}
	}
	if n := count(t, s, `SELECT COUNT(*) FROM entries WHERE detail LIKE '%Q7tW2xZ9%' OR body LIKE '%Q7tW2xZ9%'`); n != 0 {
		t.Error("the fake key reached the database")
	}

	// Threads carry the labels' titles and objectives.
	for _, th := range key.Threads {
		if res.Threads[th.Slug] != th.FreshID {
			t.Errorf("thread %s: id %d, answer key says %d", th.Slug, res.Threads[th.Slug], th.FreshID)
		}
		got, err := s.Thread(ctx, res.Threads[th.Slug])
		if err != nil || got.Title != th.Title || got.Objective != th.Objective || got.State != store.ThreadActive {
			t.Errorf("thread %s = %+v, %v", th.Slug, got, err)
		}
	}

	// Seeded links in their states; planted ones absent. A link to or from
	// an entry the dataset withdraws was made while it was shared, and the
	// withdrawal dismissed it (PRD 10.5 step 2).
	withdrawn := map[string]bool{}
	for _, ev := range ds.Events {
		if ev.Withdraw != "" {
			withdrawn[ev.Withdraw] = true
		}
	}
	for _, l := range ds.Links {
		if withdrawn[l.From] || withdrawn[l.To] {
			l.State = store.LinkDismissed
		}
		var state, origin string
		err := s.DB.QueryRow(`SELECT state, origin FROM links WHERE from_entry = ? AND to_entry = ? AND relation = ?`,
			res.Entries[l.From], res.Entries[l.To], l.Relation).Scan(&state, &origin)
		switch {
		case l.Seed == "" && !errors.Is(err, sql.ErrNoRows):
			t.Errorf("expected-only link %s %s %s was written", l.From, l.Relation, l.To)
		case l.Seed != "" && (err != nil || state != l.State || origin != l.Seed):
			t.Errorf("link %s %s %s: %s %s %v; want %s %s", l.From, l.Relation, l.To, origin, state, err, l.Seed, l.State)
		}
	}

	// The planted cases as stored.
	var confirmedBy sql.NullInt64
	s.DB.QueryRow(`SELECT confirmed_by FROM entries WHERE id = ?`, res.Entries["e26"]).Scan(&confirmedBy)
	if confirmedBy.Valid {
		t.Error("the AI suggestion is a confirmed decision")
	}
	bo, _ := s.PersonByName(ctx, "fictional-bo")
	s.DB.QueryRow(`SELECT confirmed_by FROM entries WHERE id = ?`, res.Entries["e46"]).Scan(&confirmedBy)
	if !confirmedBy.Valid || confirmedBy.Int64 != bo.ID {
		t.Errorf("e46 confirmed_by = %v, want %d", confirmedBy, bo.ID)
	}
	if n := count(t, s, `SELECT COUNT(*) FROM entries WHERE confirmed_by IS NOT NULL`); n != 1 {
		t.Errorf("%d confirmed decisions, want 1", n)
	}
	if n := count(t, s, `SELECT COUNT(*) FROM entries WHERE superseded_by IS NOT NULL`); n != 0 {
		t.Errorf("%d entries marked superseded; the system has to find the superseded finding", n)
	}

	// Visibility: the draft shows only to its author; the withdrawn entry to nobody.
	cy, _ := s.PersonByName(ctx, "fictional-cy")
	threadOf := res.Threads["onboarding-dropoff"]
	for _, reader := range []store.Person{bo, cy} {
		es, err := s.ThreadEntries(ctx, reader.ID, threadOf)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range es {
			if e.ID == res.Entries["e42"] {
				t.Errorf("draft e42 listed in its thread for %s", reader.Name)
			}
		}
		hits, err := s.Search(ctx, store.SearchQuery{ReaderID: reader.ID, Text: "cross-device sign-in code", Limit: 25})
		if err != nil {
			t.Fatal(err)
		}
		sawDraft := slices.ContainsFunc(hits, func(h store.Hit) bool { return h.ID == res.Entries["e42"] })
		if sawDraft != (reader.ID == cy.ID) {
			t.Errorf("%s sees the draft in search: %v", reader.Name, sawDraft)
		}
	}
	links, err := s.Links(ctx, store.LinkQuery{ReaderID: bo.ID, EntryID: res.Entries["e29"]})
	if err != nil || len(links) != 0 {
		t.Errorf("links of the withdrawn entry listed: %v, %v", links, err)
	}
	if err := s.DB.QueryRow(`PRAGMA foreign_key_check`).Scan(); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("foreign key check: %v", err)
	}
	if _, err := s.DB.Exec(`INSERT INTO entries_fts (entries_fts, rank) VALUES ('integrity-check', 1)`); err != nil {
		t.Errorf("FTS integrity check: %v", err)
	}
}

// dump returns every row of every table but schema_migrations (whose times
// are the real clock), for comparing two loads.
func dump(t *testing.T, s *store.Store) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, table := range []string{"people", "captures", "entries", "threads", "thread_revisions", "links", "insights", "audit", "credentials", "jobs"} {
		rows, err := s.DB.Query(`SELECT * FROM ` + table + ` ORDER BY rowid`)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			out[table] = append(out[table], fmt.Sprint(vals...))
		}
		rows.Close()
	}
	return out
}

func TestLoadIsDeterministic(t *testing.T) {
	a, b := openStore(t), openStore(t)
	ra, rb := load(t, a, Options{}), load(t, b, Options{})
	if fmt.Sprint(ra) != fmt.Sprint(rb) {
		t.Fatalf("results differ:\n%+v\n%+v", ra, rb)
	}
	da, db := dump(t, a), dump(t, b)
	if len(da["entries"]) == 0 {
		t.Fatal("nothing loaded")
	}
	for table, rows := range da {
		if !slices.Equal(rows, db[table]) {
			t.Errorf("table %s differs between two loads", table)
		}
	}
	// Times come from the dataset, not the clock.
	var first, last string
	a.DB.QueryRow(`SELECT MIN(created), MAX(created) FROM entries`).Scan(&first, &last)
	if first != "2026-11-16T05:00:00.000Z" || last != "2026-12-03T08:30:00.000Z" {
		t.Errorf("entry times %s to %s", first, last)
	}
}

func TestLoadGuard(t *testing.T) {
	ctx := context.Background()

	// Loading twice changes nothing the second time.
	s := openStore(t)
	load(t, s, Options{})
	before := dump(t, s)
	res, err := Load(ctx, s, M2(), Options{})
	if err != nil || !res.AlreadyLoaded {
		t.Fatalf("second load = %+v, %v", res, err)
	}
	if after := dump(t, s); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatal("second load changed the database")
	}

	// A database with real people is refused unless forced.
	s = openStore(t)
	if _, err := s.AddPerson(ctx, "ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(ctx, s, M2(), Options{}); !errors.Is(err, ErrHasPeople) {
		t.Fatalf("load beside a real person: err = %v", err)
	}
	if n := count(t, s, `SELECT COUNT(*) FROM people`); n != 1 {
		t.Fatalf("a refused load wrote %d people", n-1)
	}
	if res := load(t, s, Options{Force: true}); res.AlreadyLoaded || len(res.Entries) != M2().AnswerKey().Counts.Stored {
		t.Fatalf("forced load = %+v", res)
	}
	if res, err := Load(ctx, s, M2(), Options{Force: true}); err != nil || !res.AlreadyLoaded {
		t.Fatalf("forced load again = %+v, %v", res, err)
	}

	// An author without the finished mark is a partial load.
	s = openStore(t)
	if _, err := s.AddPerson(ctx, "fictional-ada", "fictional-ada@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(ctx, s, M2(), Options{Force: true}); !errors.Is(err, ErrPartlyLoaded) {
		t.Fatalf("partial load: err = %v", err)
	}
}

func TestLoadUnplaced(t *testing.T) {
	s := openStore(t)
	res := load(t, s, Options{Unplaced: true})
	k := M2().AnswerKey()
	if len(res.Entries) != k.Counts.Stored || len(res.Threads) != 0 || res.Links != 0 || !res.Unplaced {
		t.Fatalf("result = %+v", res)
	}
	if again, err := Load(context.Background(), s, M2(), Options{}); err != nil || !again.AlreadyLoaded || !again.Unplaced {
		t.Fatalf("load after an unplaced load = %+v, %v", again, err)
	}
	for q, want := range map[string]int{
		`SELECT COUNT(*) FROM threads`:                                0,
		`SELECT COUNT(*) FROM links`:                                  0,
		`SELECT COUNT(*) FROM entries WHERE thread_id IS NOT NULL`:    0,
		`SELECT COUNT(*) FROM entries WHERE status = 'withdrawn'`:     k.Counts.Withdrawn,
		`SELECT COUNT(*) FROM entries WHERE confirmed_by IS NOT NULL`: 1,
	} {
		if got := count(t, s, q); got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}
}

func TestGet(t *testing.T) {
	if ds, err := Get("m2"); err != nil || ds.Name != "m2" {
		t.Fatalf("Get(m2) = %s, %v", ds.Name, err)
	}
	if _, err := Get("m9"); err == nil {
		t.Fatal("unknown dataset found")
	}
}

func TestTimesAreKolkata(t *testing.T) {
	for _, c := range M2().Captures {
		at := mustTime(c.At)
		if _, off := at.Zone(); off != 5*3600+1800 {
			t.Errorf("capture %s at %s: not +05:30", c.Key, c.At)
		}
		if h := at.Hour(); h < 9 || h > 20 || at.Weekday() == time.Saturday || at.Weekday() == time.Sunday {
			if c.Key != "c37" { // the personal question, an evening one
				t.Errorf("capture %s at %s: outside working hours", c.Key, c.At)
			}
		}
	}
}
