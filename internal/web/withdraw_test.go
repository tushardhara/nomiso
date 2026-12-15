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

// My page after withdrawing an entry from a digest emailed before the
// upgrade: it says the email cannot be recalled and offers no correction
// notice; the old notice form, posted from a page loaded before the upgrade,
// queues nothing (open-source PRD section 4).
func TestWithdrawEmailedBeforeUpgrade(t *testing.T) {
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
	if !strings.Contains(page, "Emails cannot be recalled") || strings.Contains(page, "/correction") {
		t.Fatalf("My page after the withdrawal: %s", page)
	}
	w = ada.post(fmt.Sprintf("/entries/%d/correction", own), nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != fmt.Sprintf("/?done=correction-retired&n=%d", own) {
		t.Fatalf("old notice form: %d %q", w.Code, w.Header().Get("Location"))
	}
	if page := ada.do("GET", w.Header().Get("Location"), nil).Body.String(); !strings.Contains(page, "no longer emails correction notices") {
		t.Fatalf("after the old form: %s", page)
	}
	if n := e.count(`SELECT COUNT(*) FROM jobs WHERE kind = ?`, store.CorrectionJobKind); n != 0 {
		t.Fatalf("%d notice jobs", n)
	}
}
