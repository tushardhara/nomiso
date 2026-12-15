package mcpserver

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/embed"
	"github.com/tushardhara/nomiso/internal/store"
)

// embedShared stores the fake embedder's vectors for every shared entry,
// as job embed would.
func embedShared(t *testing.T, st *store.Store, f embed.Embedder) {
	t.Helper()
	ctx := context.Background()
	items, err := st.EntriesToEmbed(ctx, f.Model(), embed.Version, 100)
	if err != nil {
		t.Fatal(err)
	}
	texts := make([]string, len(items))
	for i, it := range items {
		texts[i] = it.Text
	}
	vecs, _, err := f.Embed(ctx, texts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveEmbeddings(ctx, f.Model(), embed.Version, items, vecs); err != nil {
		t.Fatal(err)
	}
}

func TestSearchHybridAndFallback(t *testing.T) {
	fake := &embed.Fake{}
	e := newEnvWith(t, ModeAsk, func(c *Config) { c.Embedder = fake })
	ada := e.session(e.connect("ada", "read write"), "")
	bo := e.session(e.connect("bo", "read write"), "")
	ok[SyncOutput](t, ada, "sync_research", syncArgs(
		entry("finding", "tested", "Pricing pages convert worse with annual default", "Checkout abandonment doubled."),
		entry("finding", "observation", "Android cold start", "2.1 s on mid-range phones.")))
	embedShared(t, e.st, fake)
	if n, _ := e.st.EmbeddingCount(context.Background()); n != 2 {
		t.Fatal(n)
	}

	// "pricing converting" matches the first entry by the words FTS5 knows
	// and, through the stem "conv~", by the fake's vector; both sides agree.
	before := fake.Calls.Load()
	got := ok[SearchOutput](t, bo, "search_brain", map[string]any{"query": "pricing converting"})
	if fake.Calls.Load() != before+1 || len(got.Results) == 0 || !strings.HasPrefix(got.Results[0].Title, "Pricing pages") {
		t.Fatalf("hybrid: calls %d, %+v", fake.Calls.Load()-before, got)
	}
	// Hybrid ranks every shared entry with a vector, so the unrelated one
	// comes second, without a snippet.
	if len(got.Results) != 2 || got.Results[1].Match != "" {
		t.Fatalf("vector side: %+v", got.Results)
	}

	// No searchable words: nothing is sent, and it lists newest first.
	before = fake.Calls.Load()
	ok[SearchOutput](t, bo, "search_brain", map[string]any{"query": ""})
	if fake.Calls.Load() != before {
		t.Fatal("an empty query was sent to the embedder")
	}

	// The provider fails: search is FTS5 only, the same as without
	// embeddings, and the log names no query text.
	fake.Err = errors.New("connection refused")
	got = ok[SearchOutput](t, bo, "search_brain", map[string]any{"query": "pricing converting"})
	if len(got.Results) != 1 || !strings.HasPrefix(got.Results[0].Title, "Pricing pages") {
		t.Fatalf("fallback: %+v", got)
	}
	logs := e.logText()
	if !strings.Contains(logs, "embedding the query failed, FTS5 only") || strings.Contains(logs, "pricing converting") {
		t.Fatalf("log: %s", logs)
	}
}

func TestSearchWithoutEmbedderSendsNothing(t *testing.T) {
	e := newEnv(t, ModeAsk)
	ada := e.session(e.connect("ada", "read write"), "")
	ok[SyncOutput](t, ada, "sync_research", syncArgs(entry("finding", "tested", "Pricing page", "Annual default.")))
	got := ok[SearchOutput](t, ada, "search_brain", map[string]any{"query": "pricing"})
	if len(got.Results) != 1 || !slices.ContainsFunc(got.Results, func(r SearchResult) bool { return r.Match != "" }) {
		t.Fatalf("%+v", got)
	}
	if n, _ := e.st.EmbeddingCount(context.Background()); n != 0 {
		t.Fatal("vectors stored with embeddings disabled")
	}
}
