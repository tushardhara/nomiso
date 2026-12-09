package mcpserver

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/tushardhara/nomiso/internal/store"
)

// A thread hint changes neither a request's idempotency key nor an entry's
// dedupe key: the key is exactly what it was before entries carried a hint,
// so earlier requests still match on repeat.
func TestKeysIgnoreThreadHint(t *testing.T) {
	e := store.NewEntry{Kind: "finding", Evidence: "tested", Title: "Cache cuts p95", Body: "b", Detail: "d"}
	h := e
	h.ThreadHint = "Latency work"
	got := idempotencyKey(7, true, "chat", "k1", []store.NewEntry{h})
	if got != idempotencyKey(7, true, "chat", "k1", []store.NewEntry{e}) {
		t.Fatal("the hint changes the idempotency key")
	}
	// The key as computed before the hint existed, from a hint-free entry.
	type oldEntry struct{ Kind, Evidence, Title, Body, Detail string }
	b, err := json.Marshal(struct {
		Person    int64
		Share     bool
		SourceRef string
		ConvKey   string
		Entries   []oldEntry
	}{7, true, "chat", "k1", []oldEntry{{e.Kind, e.Evidence, e.Title, e.Body, e.Detail}}})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	if want := "mcp:" + hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("idempotency key %s, want the hint-free %s", got, want)
	}
	if dedupeKey(h.Kind, h.Title) != dedupeKey(e.Kind, e.Title) {
		t.Fatal("dedupe key differs")
	}
}
