package mcpserver

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/store"
)

// delete_entry on an entry in a digest emailed before the upgrade: the
// result names the digest and says emails cannot be recalled; no correction
// notice is offered, and send_correction_notice (still accepted) queues
// nothing (open-source PRD section 4). Withdrawing a successor says the
// entry it replaced reads as current again.
func TestDeleteEntryEmailedBeforeUpgrade(t *testing.T) {
	e := newEnv(t, ModeAsk)
	ctx := context.Background()
	ada := e.session(e.connect("ada", "read write"), "")
	out := ok[SyncOutput](t, ada, "sync_research", syncArgs(entry("finding", "tested", "Cold starts 900 ms", "Measured on a Pixel 6.")))
	old := out.Entries[0].ID
	e.advance(time.Minute)
	d, _, err := e.st.CreateDigest(ctx, store.NewDigest{Kind: store.DigestDaily, End: e.now, FirstPeriod: 24 * time.Hour,
		Synthesis: "template", Render: func(in store.DigestInput) (string, error) { return fmt.Sprintf("%d entries\n", len(in.Entries)), nil }})
	if err != nil || !slices.Contains(d.EntryIDs, old) {
		t.Fatalf("digest = %+v, %v", d, err)
	}
	if _, err := e.st.MarkDigestDelivered(ctx, d.ID, e.now, 3); err != nil {
		t.Fatal(err)
	}
	// The finding changed: a successor replaces it.
	sup := ok[CorrectOutput](t, ada, "correct_entry", map[string]any{"entry_id": old, "mode": "supersede", "body": "Measured again: 600 ms."})
	if sup.SupersededBy == 0 {
		t.Fatalf("supersede = %+v", sup)
	}

	// The successor was in no digest: no offer; the replaced one is current again.
	del := ok[DeleteOutput](t, ada, "delete_entry", map[string]any{"entry_id": sup.SupersededBy})
	if !slices.Equal(del.NoLongerSuperseded, []int64{old}) || len(del.EmailedIn) != 0 || del.CorrectionNotice != "" ||
		!strings.Contains(del.Note, fmt.Sprintf("replaced entry #%d", old)) {
		t.Fatalf("delete successor = %+v", del)
	}

	// The first one was emailed.
	del = ok[DeleteOutput](t, ada, "delete_entry", map[string]any{"entry_id": old})
	if len(del.EmailedIn) != 1 || !strings.HasPrefix(del.EmailedIn[0], "the digest of ") || del.CorrectionNotice != "" ||
		!strings.Contains(del.Note, "cannot be recalled") || strings.Contains(del.Note, "send_correction_notice") {
		t.Fatalf("delete emailed = %+v", del)
	}
	del = ok[DeleteOutput](t, ada, "delete_entry", map[string]any{"entry_id": old, "send_correction_notice": true})
	if del.CorrectionNotice != "not_sent" || !strings.Contains(del.Note, "already withdrawn") {
		t.Fatalf("asked for the notice = %+v", del)
	}
	if n := e.count(`SELECT COUNT(*) FROM jobs WHERE kind = ?`, store.CorrectionJobKind); n != 0 {
		t.Fatalf("%d notice jobs", n)
	}
	// Another person cannot ask for it.
	bo := e.session(e.connect("bo", "read write"), "")
	if res := call(t, bo, "delete_entry", map[string]any{"entry_id": old, "send_correction_notice": true}); !res.IsError {
		t.Fatal("bo withdrew ada's entry")
	}
}
