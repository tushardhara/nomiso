package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/store"
)

type insightFixture struct {
	th                            store.Thread
	adaE, boE, goneE              int64
	conflict, gap, hidden, closed int64
}

// insightSetup is a thread with ada's and bo's entries, and insights from
// job review: a conflict citing both, a gap whose text holds markup, one
// citing an entry withdrawn since, and one dismissed.
func (e *env) insightSetup() insightFixture {
	e.t.Helper()
	ctx := context.Background()
	var f insightFixture
	var err error
	if f.th, err = e.st.CreateThread(ctx, placer, store.NewThread{Title: "Is SQLite enough", Objective: "Decide."}); err != nil {
		e.t.Fatal(err)
	}
	f.adaE = e.seed(e.ada, "a1", true, "Ada: 200 writers, no lock errors")
	f.boE = e.seed(e.bo, "b1", true, "Bo: lock errors at 50 writers")
	f.goneE = e.seed(e.bo, "b2", true, "Bo's note he withdraws")
	for _, id := range []int64{f.adaE, f.boE, f.goneE} {
		if err := e.st.SetEntryThread(ctx, placer, id, f.th.ID); err != nil {
			e.t.Fatal(err)
		}
	}
	create := func(kind, body string, ids ...int64) int64 {
		e.t.Helper()
		in, err := e.st.CreateInsight(ctx, placer, store.NewInsight{Kind: kind, Body: body, EntryIDs: ids, ThreadIDs: []int64{f.th.ID}})
		if err != nil {
			e.t.Fatal(err)
		}
		return in.ID
	}
	f.conflict = create("conflict", fmt.Sprintf("Ada's test found no lock errors [#%d]. Bo's found them at 50 writers, so they may conflict [#%d, #%d].",
		f.adaE, f.adaE, f.boE), f.adaE, f.boE)
	f.gap = create("gap", fmt.Sprintf("Nobody tested <b>Postgres</b> [#%d].", f.boE), f.boE)
	f.hidden = create("overlap", fmt.Sprintf("Bo's withdrawn note said something private [#%d, #%d].", f.adaE, f.goneE), f.adaE, f.goneE)
	f.closed = create("discuss", fmt.Sprintf("Talk about lock errors [#%d].", f.adaE), f.adaE)
	if err := e.st.DismissInsight(ctx, store.Actor{PersonID: e.ada.ID, Via: "web"}, f.closed); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.st.WithdrawEntry(ctx, e.bo.ID, f.goneE, "mcp"); err != nil {
		e.t.Fatal(err)
	}
	return f
}

func (e *env) insight(id int64) (feedback string, dismissed bool) {
	e.t.Helper()
	if err := e.st.DB.QueryRow(`SELECT COALESCE(feedback, ''), dismissed FROM insights WHERE id = ?`, id).Scan(&feedback, &dismissed); err != nil {
		e.t.Fatal(err)
	}
	return feedback, dismissed
}

// The insights page shows each open insight as an AI proposal, worded as
// inference, with its citations linked to the entries and its text
// escaped; an insight citing an entry no longer shared, and a dismissed
// one, are not shown.
func TestInsightsPage(t *testing.T) {
	e := newEnv(t)
	f := e.insightSetup()
	ada := e.signedIn(e.ada)
	w := ada.do("GET", "/insights", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("page: %d %s", w.Code, w.Body)
	}
	raw := w.Body.String()
	body := html.UnescapeString(raw)
	for _, want := range []string{"AI proposal, not confirmed", "<strong>May conflict</strong>", "<strong>Possible gap</strong>",
		"Ada's test found no lock errors [", fmt.Sprintf(`<a href="/threads/%d#e%d">#%d</a>`, f.th.ID, f.adaE, f.adaE),
		fmt.Sprintf(`#%d</a>, <a href="/threads/%d#e%d">#%d</a>]`, f.adaE, f.th.ID, f.boE, f.boE), "ada, bo",
		"Bo: lock errors at 50 writers", fmt.Sprintf(`action="/insights/%d/useful"`, f.conflict),
		fmt.Sprintf(`action="/insights/%d/not-useful"`, f.conflict), fmt.Sprintf(`action="/insights/%d/dismiss"`, f.gap),
		`href="/insights" aria-current="page">Insights</a>`, "</main></body></html>"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	// Model text is text.
	if strings.Contains(raw, "<b>Postgres</b>") || !strings.Contains(raw, "&lt;b&gt;Postgres&lt;/b&gt;") {
		t.Error("insight text is not escaped")
	}
	for _, not := range []string{"something private", "Talk about lock errors", fmt.Sprintf("insight #%d", f.hidden)} {
		if strings.Contains(body, not) {
			t.Errorf("page shows %q", not)
		}
	}
	if !csrfRE.MatchString(raw) {
		t.Error("no CSRF token on the forms")
	}
	// Everyone sees the same list.
	if bo := html.UnescapeString(e.signedIn(e.bo).do("GET", "/insights", nil).Body.String()); !strings.Contains(bo, "May conflict") {
		t.Error("bo does not see the insight")
	}
}

// Useful, Not useful and Dismiss: any team member, with the session's CSRF
// token from this site; the latest feedback wins; each is audited; an
// insight the page cannot show answers like one that does not exist.
func TestInsightFeedbackAndDismiss(t *testing.T) {
	e := newEnv(t)
	f := e.insightSetup()
	ada, bo := e.signedIn(e.ada), e.signedIn(e.bo)
	target := fmt.Sprintf("/insights/%d/useful", f.conflict)

	good := ada.csrf()
	for name, tc := range map[string]struct{ origin, csrf string }{
		"no token":     {publicURL, ""},
		"wrong token":  {publicURL, "not-the-token"},
		"cross-origin": {"https://evil.example.com", good},
	} {
		b := *ada
		b.origin = tc.origin
		if w := b.do("POST", target, url.Values{"csrf": {tc.csrf}}); w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if w := bo.do("POST", target, url.Values{"csrf": {good}}); w.Code != http.StatusForbidden {
		t.Errorf("another session's token: %d", w.Code)
	}
	if w := e.anonymous().do("POST", target, url.Values{"csrf": {good}}); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/signin" {
		t.Errorf("anonymous: %d", w.Code)
	}
	if fb, _ := e.insight(f.conflict); fb != "" {
		t.Fatalf("refused posts set feedback %q", fb)
	}

	w := ada.post(target, nil)
	want := fmt.Sprintf("/insights?done=useful&n=%d", f.conflict)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
		t.Fatalf("useful: %d %q", w.Code, w.Header().Get("Location"))
	}
	if fb, _ := e.insight(f.conflict); fb != store.FeedbackUseful {
		t.Fatalf("feedback = %q", fb)
	}
	page := html.UnescapeString(ada.do("GET", want, nil).Body.String())
	if !strings.Contains(page, fmt.Sprintf("Insight #%d is marked useful.", f.conflict)) || !strings.Contains(page, "marked useful") {
		t.Fatalf("page after useful: %s", page)
	}
	// bo disagrees: the latest wins.
	if w := bo.post(fmt.Sprintf("/insights/%d/not-useful", f.conflict), nil); w.Code != http.StatusSeeOther {
		t.Fatalf("not useful: %d", w.Code)
	}
	if fb, _ := e.insight(f.conflict); fb != store.FeedbackNotUseful {
		t.Fatalf("feedback = %q", fb)
	}
	if n := e.count(`SELECT COUNT(*) FROM audit WHERE via = 'web' AND target = ? AND
		((action = 'insight.useful' AND person_id = ?) OR (action = 'insight.not_useful' AND person_id = ?))`,
		fmt.Sprintf("insight %d", f.conflict), e.ada.ID, e.bo.ID); n != 2 {
		t.Fatalf("audit rows = %d", n)
	}

	// Dismiss hides it for everyone; dismissing again is harmless.
	if w := ada.post(fmt.Sprintf("/insights/%d/dismiss", f.gap), nil); !strings.Contains(w.Header().Get("Location"), "done=dismiss") {
		t.Fatalf("dismiss: %d %q", w.Code, w.Header().Get("Location"))
	}
	if _, dismissed := e.insight(f.gap); !dismissed {
		t.Fatal("not dismissed")
	}
	if page := bo.do("GET", "/insights", nil).Body.String(); strings.Contains(page, "Postgres") {
		t.Fatal("a dismissed insight is still shown")
	}
	if w := ada.post(fmt.Sprintf("/insights/%d/dismiss", f.gap), nil); w.Code != http.StatusSeeOther {
		t.Fatalf("dismiss again: %d", w.Code)
	}

	// Citing a withdrawn entry, unknown, or not a number: not found, and
	// nothing changes.
	for _, path := range []string{fmt.Sprintf("/insights/%d/useful", f.hidden), "/insights/9999/dismiss"} {
		w := ada.post(path, nil)
		if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "does not exist. Nothing changed.") {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	// The withdrawal dismissed it (PRD 10.5 step 2); the POST changed
	// nothing more.
	if fb, dismissed := e.insight(f.hidden); fb != "" || !dismissed {
		t.Fatalf("hidden insight changed: %q %v", fb, dismissed)
	}
	if w := ada.post("/insights/abc/useful", nil); w.Code != http.StatusNotFound {
		t.Fatalf("bad id: %d", w.Code)
	}
}
