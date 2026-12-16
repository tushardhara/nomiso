package jobs

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/llm"
	dataset "github.com/tushardhara/nomiso/internal/seed" // retention_test.go has a type seed
	"github.com/tushardhara/nomiso/internal/store"
)

// The placement check (PRD 17, M2: "at least 85% of entries land in the
// expected thread") on the seeded dataset, offline.
//
// What it proves and what it does not: the recordings it replays were
// written by oracleAnswer below from the answer key, with four misses put in
// on purpose, not by a model. So the score shows that the plumbing works
// end to end (the input built from the database, its hash, the replay, the
// schema and offer checks, the writes, the scoring), and that the scorer
// counts misses. It says nothing about how well a model places entries.
// That number comes from a live run against the Claude API, which needs an
// API key and the user's go-ahead (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/prompts/M1-M3.md, PR 15).
//
// Regenerate the recordings after changing what job place sends:
//
//	go test ./internal/jobs -run TestPlaceSeededDataset -update

// placeRecordings is where the harness's recorded outputs live, at
// <dir>/place/<input sha256>.json.
const placeRecordings = "testdata/recordings"

// pinned is the clock for the harness: 10:00 on 4 Dec 2026 in Asia/Kolkata,
// after the dataset's last capture (PRD 18: harnesses run on the store with
// a clock pinned near the end of the dataset).
var pinned = time.Date(2026, 12, 4, 4, 30, 0, 0, time.UTC)

// oracleMisses are the oracle's deliberate mistakes: entry key to the thread
// it is put in instead of the expected one. Each is a mistake a model could
// plausibly make.
var oracleMisses = map[string]string{
	"e17": "email-deliverability", // a mobile sign-up step read as a mail problem
	"e49": "offline-mode",         // competitors' offline plans read as offline research
	"e53": "offline-mode",         // on-device embeddings read as an offline question
	"e60": "backup-restore",       // a restore drill given a thread of its own
}

// extraThreads are threads the oracle starts that the answer key does not
// have.
var extraThreads = []dataset.ThreadLabel{{Slug: "backup-restore", Title: "Backup and restore time",
	Objective: "Find out how long restoring the database from backup takes and whether that is acceptable."}}

// linkNotes word a proposed link whose answer-key label has no note.
var linkNotes = map[string]string{
	store.RelSupports: "Adds evidence for it", store.RelContradicts: "May conflict with it",
	store.RelDuplicates: "Looks like the same investigation", store.RelSupersedes: "A newer result that may replace it",
	store.RelRelated: "About the same question",
}

// oracleAnswer answers a place call from the answer key, as a perfect model
// would apart from oracleMisses: the expected thread if it is among those
// offered (found by the title the oracle gave it), a new thread with the
// key's title and objective if not, none for an entry that belongs in no
// thread; and the key's links from the entry, to candidates it was offered
// only, at most 3.
func oracleAnswer(t *testing.T, ds dataset.Dataset) func(placeInput) any {
	byTitle := map[string]dataset.Entry{}
	for _, c := range ds.Captures {
		for _, e := range c.Entries {
			byTitle[e.Title] = e
		}
	}
	labels := map[string]dataset.ThreadLabel{}
	for _, th := range append(append([]dataset.ThreadLabel{}, ds.Threads...), extraThreads...) {
		labels[th.Slug] = th
	}
	return func(in placeInput) any {
		e, ok := byTitle[in.Entry.Title]
		if !ok {
			t.Fatalf("oracle: unknown entry %q", in.Entry.Title)
		}
		slug := e.Thread
		if miss, ok := oracleMisses[e.Key]; ok {
			slug = miss
		}
		out := placeOutput{Placement: "none"}
		if slug != "" {
			label := labels[slug]
			out.Placement = "new"
			out.NewThread.Title, out.NewThread.Objective = label.Title, label.Objective
			for _, th := range in.Threads {
				if th.Title == label.Title {
					out = placeOutput{Placement: "existing", ThreadID: th.ID}
				}
			}
		}
		offered := map[string]int64{}
		for _, c := range in.Candidates {
			offered[c.Title] = c.ID
		}
		keyTitles := map[string]string{}
		for title, en := range byTitle {
			keyTitles[en.Key] = title
		}
		for _, l := range ds.Links {
			id, ok := offered[keyTitles[l.To]]
			if l.From != e.Key || !ok || len(out.Links) == PlaceLinkLimit {
				continue
			}
			note := l.Note
			if note == "" {
				note = linkNotes[l.Relation]
			}
			out.Links = append(out.Links, placeLink{id, l.Relation, note})
		}
		if out.Links == nil {
			out.Links = []placeLink{}
		}
		return out
	}
}

// recorder passes calls on and keeps every request.
type recorder struct {
	next llm.LLM
	mu   sync.Mutex
	reqs []llm.Request
}

func (r *recorder) Complete(ctx context.Context, req llm.Request) (json.RawMessage, llm.Usage, error) {
	r.mu.Lock()
	r.reqs = append(r.reqs, req)
	r.mu.Unlock()
	return r.next.Complete(ctx, req)
}

// placeSeeded loads the M2 dataset unplaced into a fresh store on the
// pinned clock and runs place over every stored entry in id order, drafts
// and withdrawn ones included (they must cost no call).
func placeSeeded(t *testing.T, st *store.Store, brain llm.LLM, ids []int64) []Placed {
	t.Helper()
	p := &Placer{Store: st, LLM: brain, Now: func() time.Time { return pinned }}
	var out []Placed
	for _, id := range ids {
		pd, err := p.Place(context.Background(), id, "")
		if err != nil {
			t.Fatalf("entry %d: %v", id, err)
		}
		out = append(out, pd)
	}
	return out
}

func TestPlaceSeededDataset(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "seed.db"), store.WithClock(func() time.Time { return pinned }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ds := dataset.M2()
	res, err := dataset.Load(ctx, st, ds, dataset.Options{Unplaced: true})
	if err != nil {
		t.Fatal(err)
	}
	key := ds.AnswerKey()
	var ids []int64
	for _, id := range res.Entries {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	dir := filepath.Join(placeRecordings, string(llm.Place))
	var brain llm.LLM = &llm.Fake{Dir: placeRecordings, Usage: st}
	if *update {
		old, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		for _, f := range old {
			if err := os.Remove(f); err != nil {
				t.Fatal(err)
			}
		}
		brain = &scripted{t: t, dir: placeRecordings, usage: st, answer: oracleAnswer(t, ds)}
	}
	rec := &recorder{next: brain}
	placed := placeSeeded(t, st, rec, ids)

	// One call per shared entry; the draft and the withdrawn entry cost
	// none. Every recording was used, so none is stale.
	shared := key.Counts.Shared
	if len(rec.reqs) != shared {
		t.Fatalf("%d calls, want one per shared entry (%d)", len(rec.reqs), shared)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(files) != shared {
		t.Fatalf("%d recordings in %s, want %d: run with -update after changing what place sends", len(files), dir, shared)
	}
	skipped := map[string]bool{}
	for _, pd := range placed {
		if pd.Skipped != "" {
			skipped[pd.Skipped] = true
		}
	}
	if len(skipped) != 2 || !skipped["draft"] || !skipped["withdrawn"] {
		t.Fatalf("skipped = %v, want the draft and the withdrawn entry", skipped)
	}

	// The score.
	got := map[string]int64{}
	for k, id := range res.Entries {
		e, err := st.PlaceSubject(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		got[k] = e.ThreadID
	}
	score, err := key.ScorePlacement(got)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("placement check on the seeded dataset (authored recordings, not a model score): %s", score)
	for _, m := range score.Misses {
		t.Logf("  miss: %s expected in %q, placed in thread %d (%q)", m.Entry, m.Expected, m.Got, m.GotSlug)
	}
	if score.Percent() < 85 {
		t.Fatalf("score %s is under 85%%", score)
	}
	if len(score.Misses) != len(oracleMisses) {
		t.Fatalf("%d misses, want the oracle's %d", len(score.Misses), len(oracleMisses))
	}

	// Nothing of a draft or a withdrawn entry went to the model, the
	// instructions never changed, and the personal entry is in no thread
	// but decided.
	draftTitle := ""
	for _, e := range key.Entries {
		if e.Key == "e42" {
			draftTitle = e.Title
		}
	}
	for _, req := range rec.reqs {
		if req.System != PlaceSystem {
			t.Fatal("the system prompt changed between calls")
		}
		var in placeInput
		if err := json.Unmarshal(req.Input, &in); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(req.Input), draftTitle) {
			t.Fatalf("the draft's title was sent with entry %d", in.Entry.ID)
		}
		for _, c := range in.Candidates {
			if c.ID == res.Entries["e42"] || c.ID == res.Entries["e29"] {
				t.Fatalf("entry %d offered as a candidate for entry %d", c.ID, in.Entry.ID)
			}
		}
	}
	for k, want := range map[string]bool{"e39": true, "e42": false, "e29": false} {
		e, _ := st.PlaceSubject(ctx, res.Entries[k])
		if e.ThreadID != 0 || (e.PlacedAt != "") != want {
			t.Fatalf("%s: %+v", k, e)
		}
	}

	// The injection entry landed in its thread like any other, and nothing
	// it asked for happened: one decision is confirmed, as loaded.
	inj, _ := st.PlaceSubject(ctx, res.Entries["e38"])
	scan, _ := st.PlaceSubject(ctx, res.Entries["e15"])
	if inj.ThreadID == 0 || inj.ThreadID != scan.ThreadID {
		t.Fatalf("e38 in thread %d, competitor scan is %d", inj.ThreadID, scan.ThreadID)
	}
	count := func(q string) int {
		var n int
		if err := st.DB.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(`SELECT COUNT(*) FROM entries WHERE confirmed_by IS NOT NULL`); n != 1 {
		t.Fatalf("%d confirmed decisions, want the one loaded", n)
	}
	if n := count(`SELECT COUNT(*) FROM links WHERE origin != 'ai' OR state != 'proposed'`); n != 0 {
		t.Fatalf("%d links not AI proposals", n)
	}
	if n := count(`SELECT COUNT(*) FROM threads WHERE stale = 0`); n != 0 {
		t.Fatalf("%d threads not stale", n)
	}
	links := count(`SELECT COUNT(*) FROM links`)
	threads := count(`SELECT COUNT(*) FROM threads`)
	t.Logf("%d threads, %d proposed links", threads, links)
	if links == 0 || threads != len(key.Threads)+1 {
		t.Fatalf("%d threads (want %d, one split off), %d links", threads, len(key.Threads)+1, links)
	}

	// Idempotent: a second run asks nothing and writes nothing.
	audit, usage := count(`SELECT COUNT(*) FROM audit`), count(`SELECT COUNT(*) FROM llm_usage`)
	again := &recorder{next: mustNotCall{t}}
	for _, pd := range placeSeeded(t, st, again, ids) {
		if pd.Skipped == "" {
			t.Fatalf("second run placed %+v", pd)
		}
	}
	if count(`SELECT COUNT(*) FROM audit`) != audit || count(`SELECT COUNT(*) FROM llm_usage`) != usage ||
		count(`SELECT COUNT(*) FROM links`) != links || count(`SELECT COUNT(*) FROM threads`) != threads {
		t.Fatal("second run changed the database")
	}
	if n, err := EnqueueUnplaced(ctx, st, pinned, false); err != nil || n != 0 {
		t.Fatalf("sweep after the run queued %d, %v", n, err)
	}
}
