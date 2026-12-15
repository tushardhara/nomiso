package store

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

const testModel = "test-model"

// unit returns a unit vector of length 4 pointing mostly along axis i.
func unit(i int) []float32 {
	v := []float32{0.1, 0.1, 0.1, 0.1}
	v[i] = 1
	var n float32
	for _, x := range v {
		n += x * x
	}
	for j := range v {
		v[j] /= sqrt32(n)
	}
	return v
}

func sqrt32(x float32) float32 {
	z := x
	for range 20 {
		z = (z + x/z) / 2
	}
	return z
}

// embedAll stores vec(text) for every entry waiting to be embedded.
func embedAll(t *testing.T, s *Store, vec func(EmbedItem) []float32) int {
	t.Helper()
	items, err := s.EntriesToEmbed(context.Background(), testModel, 1, 100)
	if err != nil {
		t.Fatal(err)
	}
	vecs := make([][]float32, len(items))
	for i, it := range items {
		vecs[i] = vec(it)
	}
	n, err := s.SaveEmbeddings(context.Background(), testModel, 1, items, vecs)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestEmbeddingsMigrationOnOldDatabase(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "n.db")
	clock := func() time.Time { return testNow }
	old, err := Open(ctx, path, WithClock(clock), func(s *Store) { s.upTo = 12 })
	if err != nil {
		t.Fatal(err)
	}
	ada := addPeople(t, old, "ada")[0]
	shared := saveOne(t, old, ada, "k1", true, finding("Cold start", "Android cold start is 2.1 s."))
	saveOne(t, old, ada, "k2", false, finding("Draft note", "Not shared."))
	if n := countRows(t, old, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'entry_embeddings'`); n != 0 {
		t.Fatal("table exists before 0014")
	}
	old.Close()

	s, err := Open(ctx, path, WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	items, err := s.EntriesToEmbed(ctx, testModel, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].EntryID != shared || items[0].Text != "Cold start\nAndroid cold start is 2.1 s." ||
		items[0].Fingerprint != Fingerprint(items[0].Text) {
		t.Fatalf("got %+v; want only the shared entry", items)
	}
}

func TestDraftsAreNeverEmbedded(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ada := addPeople(t, s, "ada")[0]
	draft := saveOne(t, s, ada, "d", false, finding("Draft", "Private for now."))
	if items, _ := s.EntriesToEmbed(ctx, testModel, 1, 10); len(items) != 0 {
		t.Fatalf("draft offered for embedding: %+v", items)
	}
	// Even handed a draft directly, the store refuses to keep its vector.
	text := EmbedText("Draft", "Private for now.")
	n, err := s.SaveEmbeddings(ctx, testModel, 1, []EmbedItem{{EntryID: draft, Text: text, Fingerprint: Fingerprint(text)}}, [][]float32{unit(0)})
	if err != nil || n != 0 {
		t.Fatalf("stored %d, %v", n, err)
	}
	if c, _ := s.EmbeddingCount(ctx); c != 0 {
		t.Fatal(c)
	}
}

func TestWithdrawalDeletesEmbedding(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ada := addPeople(t, s, "ada")[0]
	a := saveOne(t, s, ada, "a", true, finding("Pricing page", "Annual default raised abandonment."))
	b := saveOne(t, s, ada, "b", true, finding("Cold start", "Android cold start is 2.1 s."))
	if n := embedAll(t, s, func(EmbedItem) []float32 { return unit(0) }); n != 2 {
		t.Fatal(n)
	}
	if _, err := s.Withdraw(ctx, ada.ID, a, "mcp"); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM entry_embeddings WHERE entry_id = ?`, a); n != 0 {
		t.Fatal("a withdrawn entry's vector survived")
	}
	// The vector side of search never returns it either.
	hits, err := s.SearchVector(ctx, SearchQuery{ReaderID: ada.ID, Limit: 10}, QueryVector{Model: testModel, Version: 1, Vec: unit(0)})
	if err != nil || len(hits) != 1 || hits[0].ID != b {
		t.Fatalf("hits %v, %v", titles(hits), err)
	}

	// A vector computed before a withdrawal and saved after it is dropped.
	c := saveOne(t, s, ada, "c", true, finding("Battery", "Swap at 20 percent."))
	items, err := s.EntriesToEmbed(ctx, testModel, 1, 10)
	if err != nil || len(items) != 1 || items[0].EntryID != c {
		t.Fatalf("%+v %v", items, err)
	}
	if _, err := s.Withdraw(ctx, ada.ID, c, "mcp"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.SaveEmbeddings(ctx, testModel, 1, items, [][]float32{unit(1)}); err != nil || n != 0 {
		t.Fatalf("late vector stored: %d, %v", n, err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM entry_embeddings WHERE entry_id IN (?, ?)`, a, c); n != 0 {
		t.Fatal(n)
	}
}

func TestCorrectionReembeds(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ada := addPeople(t, s, "ada")[0]
	id := saveOne(t, s, ada, "a", true, finding("Pricing page", "Annual default raised abandonment."))
	embedAll(t, s, func(EmbedItem) []float32 { return unit(0) })
	stale, err := s.EntriesToEmbed(ctx, "other-model", 1, 10)
	if err != nil || len(stale) != 1 {
		t.Fatal("another model's vector must count as missing")
	}

	// A kind-only correction keeps the vector: the text is the same.
	kind := "hypothesis"
	if _, err := s.CorrectEntry(ctx, Correction{PersonID: ada.ID, EntryID: id, Via: "mcp", Kind: &kind}); err != nil {
		t.Fatal(err)
	}
	if items, _ := s.EntriesToEmbed(ctx, testModel, 1, 10); len(items) != 0 {
		t.Fatalf("kind change re-embeds: %+v", items)
	}

	before, _ := s.EntriesToEmbed(ctx, "other-model", 1, 10)
	body := "Monthly default lowered abandonment."
	if _, err := s.CorrectEntry(ctx, Correction{PersonID: ada.ID, EntryID: id, Via: "mcp", Body: &body}); err != nil {
		t.Fatal(err)
	}
	items, err := s.EntriesToEmbed(ctx, testModel, 1, 10)
	if err != nil || len(items) != 1 || items[0].Fingerprint == before[0].Fingerprint ||
		items[0].Text != "Pricing page\nMonthly default lowered abandonment." {
		t.Fatalf("after correction: %+v, %v", items, err)
	}
	// The vector of the old text, saved late, is dropped.
	if n, _ := s.SaveEmbeddings(ctx, testModel, 1, before, [][]float32{unit(0)}); n != 0 {
		t.Fatal("vector of the old text stored")
	}
	if n := embedAll(t, s, func(EmbedItem) []float32 { return unit(1) }); n != 1 {
		t.Fatal(n)
	}
	var fp string
	if err := s.DB.QueryRowContext(ctx, `SELECT fingerprint FROM entry_embeddings WHERE entry_id = ?`, id).Scan(&fp); err != nil || fp != items[0].Fingerprint {
		t.Fatal(fp, err)
	}

	// Superseding keeps the old entry's vector: it is history, still found.
	title := "Pricing page, revised"
	res, err := s.CorrectEntry(ctx, Correction{PersonID: ada.ID, EntryID: id, Via: "mcp", Title: &title, Supersede: true})
	if err != nil || res.NewID == 0 {
		t.Fatal(res, err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM entry_embeddings WHERE entry_id = ?`, id); n != 1 {
		t.Fatal("superseded entry lost its vector")
	}
	if items, _ := s.EntriesToEmbed(ctx, testModel, 1, 10); len(items) != 1 || items[0].EntryID != res.NewID {
		t.Fatalf("new entry not queued: %+v", items)
	}
}

func TestSearchHybridFusesAndFilters(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]
	// Axis 0 is "price", axis 1 is "speed".
	kw := saveOne(t, s, ada, "1", true, finding("Pricing page test", "Annual default on the pricing page."))
	sem := saveOne(t, s, bo, "2", true, finding("Buyers gave up at checkout", "Yearly amount first made people leave."))
	other := saveOne(t, s, bo, "3", true, NewEntry{Kind: "decision", Evidence: "observation", Title: "Cold start budget", Body: "Keep it under 2 s."})
	draft := saveOne(t, s, bo, "4", false, finding("Pricing draft", "Bo's draft about pricing."))
	vecs := map[int64][]float32{kw: unit(0), sem: unit(0), other: unit(1)}
	embedAll(t, s, func(it EmbedItem) []float32 { return vecs[it.EntryID] })

	q := SearchQuery{ReaderID: ada.ID, Text: "pricing", Limit: 10}
	qv := QueryVector{Model: testModel, Version: 1, Vec: unit(0)}
	fts, err := s.Search(ctx, q)
	if err != nil || slices.ContainsFunc(fts, func(h Hit) bool { return h.ID == sem }) {
		t.Fatalf("FTS alone should miss the paraphrase: %v", titles(fts))
	}
	hits, err := s.SearchHybrid(ctx, q, qv)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, len(hits))
	for i, h := range hits {
		ids[i] = h.ID
	}
	if len(ids) < 2 || ids[0] != kw || ids[1] != sem || slices.Contains(ids, draft) {
		t.Fatalf("hybrid = %v (%v)", ids, titles(hits))
	}
	if hits[0].Snippet == "" || hits[1].Snippet != "" || hits[1].Author != "bo" {
		t.Fatalf("snippets/authors: %+v", hits[:2])
	}
	// Filters apply to the vector side: kind decision leaves only "other".
	q.Kind = "decision"
	hits, err = s.SearchHybrid(ctx, q, qv)
	if err != nil || len(hits) != 1 || hits[0].ID != other {
		t.Fatalf("kind filter: %v, %v", titles(hits), err)
	}
	// The reader's own draft still comes from the FTS side, never another's.
	hits, err = s.SearchHybrid(ctx, SearchQuery{ReaderID: bo.ID, Text: "pricing draft", Limit: 10}, qv)
	if err != nil || !slices.ContainsFunc(hits, func(h Hit) bool { return h.ID == draft }) {
		t.Fatalf("own draft: %v, %v", titles(hits), err)
	}
	// A vector of another model or length is not compared.
	hits, err = s.SearchVector(ctx, SearchQuery{ReaderID: ada.ID, Limit: 10}, QueryVector{Model: "other", Version: 1, Vec: unit(0)})
	if err != nil || len(hits) != 0 {
		t.Fatalf("other model: %v", titles(hits))
	}
	// No vector: exactly Search.
	plain, _ := s.SearchHybrid(ctx, SearchQuery{ReaderID: ada.ID, Text: "pricing", Limit: 10}, QueryVector{})
	if !slices.Equal(titles(plain), titles(fts)) {
		t.Fatalf("%v vs %v", titles(plain), titles(fts))
	}
}

func TestNearestThreads(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ada := addPeople(t, s, "ada")[0]
	pricing, speed := mustThread(t, s, "Pricing"), mustThread(t, s, "Speed")
	a := saveOne(t, s, ada, "1", true, finding("Annual default", "Raised abandonment."))
	b := saveOne(t, s, ada, "2", true, finding("Cold start", "2.1 s."))
	c := saveOne(t, s, ada, "3", true, finding("New entry", "Unplaced."))
	for id, th := range map[int64]int64{a: pricing.ID, b: speed.ID} {
		if err := s.SetEntryThread(ctx, job, id, th); err != nil {
			t.Fatal(err)
		}
	}
	vecs := map[int64][]float32{a: unit(0), b: unit(1), c: unit(0)}
	embedAll(t, s, func(it EmbedItem) []float32 { return vecs[it.EntryID] })
	got, err := s.NearestThreads(ctx, QueryVector{Model: testModel, Version: 1, Vec: unit(0)}, c, 5)
	if err != nil || len(got) != 2 || got[0].ThreadID != pricing.ID || got[0].EntryID != a || got[1].ThreadID != speed.ID ||
		got[0].Score <= got[1].Score {
		t.Fatalf("%+v, %v", got, err)
	}
}

func TestEncodeVecRoundTrip(t *testing.T) {
	v := []float32{0.5, -0.25, 1e-7, 3}
	q := []float32{1, 1, 1, 1}
	if got := dotBytes(q, encodeVec(v)); got != 0.5-0.25+1e-7+3 {
		t.Fatal(got)
	}
}
