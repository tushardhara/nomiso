package placement

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/bench/heldout"
	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/store"
)

func load(t *testing.T) (*store.Store, Corpus) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "b.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	teams, err := heldout.Teams()
	if err != nil {
		t.Fatal(err)
	}
	c, err := Load(ctx, st, teams)
	if err != nil {
		t.Fatal(err)
	}
	return st, c
}

// The merged corpus offers every thread under the current policy, and a
// shorter understanding sends fewer bytes with the same threads.
func TestDryRun(t *testing.T) {
	st, c := load(t)
	if c.Threads != 36 || len(c.Items) != 156 {
		t.Fatalf("threads %d, items %d", c.Threads, len(c.Items))
	}
	short := Policy{Name: "short", ThreadLimit: Current.ThreadLimit, UnderstandingRunes: 120}
	few := Policy{Name: "few", ThreadLimit: 5, UnderstandingRunes: 300}
	os, err := Run(context.Background(), st, c, []Policy{Current, short, few}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	sums := Summarize(os)
	by := map[string]Summary{}
	for _, s := range sums {
		if s.Asked {
			t.Fatalf("a dry run asked a model: %+v", s)
		}
		by[s.Split+" "+s.Policy] = s
	}
	cur, sh, fw := by["heldout current"], by["heldout short"], by["heldout few"]
	if cur.Offered != 36 || cur.GoldOffered.K != cur.GoldOffered.N || cur.GoldOffered.N != 84 {
		t.Fatalf("current = %+v", cur)
	}
	if sh.GoldOffered != cur.GoldOffered || sh.DataBytes[0] >= cur.DataBytes[0]*3/4 {
		t.Fatalf("short understanding: %+v against %+v", sh, cur)
	}
	if fw.Offered >= 10 || fw.GoldOffered.K >= cur.GoldOffered.K {
		t.Fatalf("few threads: %+v", fw)
	}
	var buf bytes.Buffer
	Write(&buf, "", sums)
	if !strings.Contains(buf.String(), "No model asked") {
		t.Fatalf("report:\n%s", buf.String())
	}
}

// oracle answers with the gold thread, or "new" when there is none, and
// rejects (empty new thread) for one key.
type oracle struct {
	gold    map[int64]int64 // entry -> thread
	usage   llm.UsageRecorder
	dir     string
	rejectE int64
}

func (o *oracle) Complete(ctx context.Context, req llm.Request) (json.RawMessage, llm.Usage, error) {
	var in struct {
		Entry struct{ ID int64 } `json:"entry"`
	}
	if err := json.Unmarshal(req.Input, &in); err != nil {
		return nil, llm.Usage{}, err
	}
	a := map[string]any{"placement": "new", "thread_id": 0, "new_thread": map[string]string{"title": "T", "objective": "O"}, "links": []any{}}
	if g := o.gold[in.Entry.ID]; g != 0 {
		a = map[string]any{"placement": "existing", "thread_id": g, "new_thread": map[string]string{"title": "", "objective": ""}, "links": []any{}}
	}
	if in.Entry.ID == o.rejectE {
		a["placement"], a["new_thread"] = "new", map[string]string{"title": "", "objective": ""}
	}
	out, _ := json.Marshal(a)
	if _, err := llm.SaveRecording(o.dir, req.JobKind, req.Input, llm.Usage{Model: "oracle", InTokens: 100, OutTokens: 10}, out); err != nil {
		return nil, llm.Usage{}, err
	}
	return (&llm.Fake{Dir: o.dir, Usage: o.usage}).Complete(ctx, req)
}

func TestLiveScoring(t *testing.T) {
	st, c := load(t)
	c.Items = c.Items[:20]
	o := &oracle{gold: map[int64]int64{}, usage: st, dir: t.TempDir(), rejectE: c.Items[0].Entry}
	for _, it := range c.Items {
		o.gold[it.Entry] = it.Gold
	}
	os, err := Run(context.Background(), st, c, []Policy{Current}, o, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := Summarize(os)[0]
	if !s.Asked || s.Right.N != 20 || s.Right.K != 19 || s.Rejected != 1 || s.Failed != 0 || s.In != 100 {
		t.Fatalf("summary = %+v", s)
	}
	if s.Reasons["a new thread needs a title and an objective"] != 1 {
		t.Fatalf("reasons = %v", s.Reasons)
	}
	// Nothing was applied: every item still waits.
	for _, it := range c.Items {
		if sub, err := st.PlaceSubject(context.Background(), it.Entry); err != nil || !sub.Waiting() {
			t.Fatalf("entry %d: %+v, %v", it.Entry, sub, err)
		}
	}
}
