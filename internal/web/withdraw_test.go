package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/store"
)

// now is the store's clock.
func (e *env) now() time.Time {
	e.t.Helper()
	t, err := time.Parse(store.TimeLayout, e.st.Now())
	if err != nil {
		e.t.Fatal(err)
	}
	return t
}

// PRD 10.5 step 5 on My page: withdrawing an entry from a digest already
// emailed says the email cannot be recalled and offers the one-line notice;
// only the author's press queues it, once; nobody else's press does.
func TestWithdrawOffersCorrectionNotice(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	own := e.seed(e.ada, "a1", true, "Ada mailed finding")
	d, _, err := e.st.CreateDigest(ctx, store.NewDigest{Kind: store.DigestDaily, End: e.now().Add(time.Hour),
		FirstPeriod: 48 * time.Hour, Synthesis: "template",
		Render: func(in store.DigestInput) (string, error) { return fmt.Sprintf("%d entries\n", len(in.Entries)), nil }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.MarkDigestDelivered(ctx, d.ID, e.now(), 3); err != nil {
		t.Fatal(err)
	}
	ada := e.signedIn(e.ada)

	w := ada.post(fmt.Sprintf("/entries/%d/withdraw", own), nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != fmt.Sprintf("/?done=withdrawn&n=%d&mailed=1", own) {
		t.Fatalf("withdraw: %d %q", w.Code, w.Header().Get("Location"))
	}
	page := ada.do("GET", w.Header().Get("Location"), nil).Body.String()
	if !strings.Contains(page, "Emails cannot be recalled") || !strings.Contains(page, fmt.Sprintf(`action="/entries/%d/correction"`, own)) {
		t.Fatalf("no offer on My page: %s", page)
	}
	if n := e.count(`SELECT COUNT(*) FROM jobs WHERE kind = ?`, store.CorrectionJobKind); n != 0 {
		t.Fatal("a notice was queued unasked")
	}

	bo := e.signedIn(e.bo)
	if w := bo.post(fmt.Sprintf("/entries/%d/correction", own), nil); w.Code != http.StatusNotFound {
		t.Fatalf("bo asks for ada's notice: %d", w.Code)
	}
	for _, want := range []string{"correction-queued", "correction-already"} {
		w := ada.post(fmt.Sprintf("/entries/%d/correction", own), nil)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != fmt.Sprintf("/?done=%s&n=%d", want, own) {
			t.Fatalf("notice: %d %q, want %s", w.Code, w.Header().Get("Location"), want)
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM jobs WHERE kind = ?`, store.CorrectionJobKind); n != 1 {
		t.Fatalf("%d notice jobs", n)
	}
	// An entry never emailed has nothing to correct.
	other := e.seed(e.ada, "a2", true, "Ada never mailed")
	if w := ada.post(fmt.Sprintf("/entries/%d/withdraw", other), nil); w.Header().Get("Location") != fmt.Sprintf("/?done=withdrawn&n=%d", other) {
		t.Fatalf("withdraw unmailed: %q", w.Header().Get("Location"))
	}
	if w := ada.post(fmt.Sprintf("/entries/%d/correction", other), nil); w.Header().Get("Location") != fmt.Sprintf("/?done=correction-none&n=%d", other) {
		t.Fatalf("notice for unmailed: %q", w.Header().Get("Location"))
	}
}
