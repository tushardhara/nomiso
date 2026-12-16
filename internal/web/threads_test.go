package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/store"
)

var placer = store.Actor{Via: "job"}

type threadFixture struct {
	th                           store.Thread
	adaShared, boShared, boDraft int64
	gone                         int64
	aiLink, boLink, crossLink    int64
}

// threadSetup is a thread with ada's and bo's shared entries, bo's draft, a
// withdrawn entry, an AI proposal, bo's own proposal to his draft, and a
// link to an entry in another thread.
func (e *env) threadSetup() threadFixture {
	e.t.Helper()
	ctx := context.Background()
	var f threadFixture
	var err error
	if f.th, err = e.st.CreateThread(ctx, placer, store.NewThread{Title: "Offline mode", Objective: "Decide how much to cache offline."}); err != nil {
		e.t.Fatal(err)
	}
	other, err := e.st.CreateThread(ctx, placer, store.NewThread{Title: "Android cold start", Objective: "Make it fast."})
	if err != nil {
		e.t.Fatal(err)
	}
	f.adaShared = e.seed(e.ada, "a1", true, "Ada: iOS quota is 1 GB")
	f.boShared = e.seed(e.bo, "b1", true, "Bo: Android evicts at 500 MB")
	f.boDraft = e.seed(e.bo, "b2", false, "Bo's private offline draft")
	f.gone = e.seed(e.ada, "a2", true, "Ada's withdrawn offline note")
	elsewhere := e.seed(e.bo, "b3", true, "Bo: cold start is 2 s")
	for _, id := range []int64{f.adaShared, f.boShared, f.boDraft, f.gone} {
		if err := e.st.SetEntryThread(ctx, placer, id, f.th.ID); err != nil {
			e.t.Fatal(err)
		}
	}
	if err := e.st.SetEntryThread(ctx, placer, elsewhere, other.ID); err != nil {
		e.t.Fatal(err)
	}
	link := func(by store.Actor, from, to int64, origin string) int64 {
		e.t.Helper()
		l, err := e.st.CreateLink(ctx, by, store.NewLink{From: from, To: to, Relation: store.RelContradicts, Origin: origin, Note: "different quotas"})
		if err != nil {
			e.t.Fatal(err)
		}
		return l.ID
	}
	f.aiLink = link(placer, f.boShared, f.adaShared, store.OriginAI)
	f.boLink = link(store.Actor{PersonID: e.bo.ID, Via: "web"}, f.boDraft, f.adaShared, store.OriginHuman)
	f.crossLink = link(placer, elsewhere, f.boShared, store.OriginAI)
	link(placer, f.gone, f.adaShared, store.OriginAI) // hidden once f.gone is withdrawn
	if _, err := e.st.WithdrawEntry(ctx, e.ada.ID, f.gone, "web"); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.st.SetUnderstanding(ctx, placer, f.th.ID, fmt.Sprintf("Quotas differ by platform [#%d] [#%d].", f.adaShared, f.boShared)); err != nil {
		e.t.Fatal(err)
	}
	return f
}

func (e *env) linkState(id int64) string {
	e.t.Helper()
	var s string
	if err := e.st.DB.QueryRow(`SELECT state FROM links WHERE id = ?`, id).Scan(&s); err != nil {
		e.t.Fatal(err)
	}
	return s
}

// The thread list and a thread's page show each signed-in reader what the
// visibility rule lets them see, and nothing to a browser that is not
// signed in.
func TestThreadPages(t *testing.T) {
	e := newEnv(t)
	f := e.threadSetup()
	ada, bo := e.signedIn(e.ada), e.signedIn(e.bo)

	list := ada.do("GET", "/threads", nil)
	if list.Code != http.StatusOK {
		t.Fatalf("list: %d %s", list.Code, list.Body)
	}
	body := list.Body.String()
	for _, want := range []string{fmt.Sprintf(`<a href="/threads/%d">Offline mode</a>`, f.th.ID), "Android cold start",
		"<td>2</td><td>ada, bo</td>", "</table>"} {
		if !strings.Contains(body, want) {
			t.Errorf("list lacks %q", want)
		}
	}
	if !strings.Contains(bo.do("GET", "/threads", nil).Body.String(), "<td>3</td><td>ada, bo</td>") {
		t.Error("bo's list does not count his own draft")
	}

	page := ada.do("GET", fmt.Sprintf("/threads/%d", f.th.ID), nil)
	if page.Code != http.StatusOK {
		t.Fatalf("page: %d %s", page.Code, page.Body)
	}
	body = html.UnescapeString(page.Body.String())
	for _, want := range []string{"Decide how much to cache offline.", "Quotas differ by platform", "Ada: iOS quota is 1 GB",
		"Bo: Android evicts at 500 MB", "contributors: ada, bo", "AI proposal, not confirmed", "<strong>may contradict</strong>",
		fmt.Sprintf(`action="/links/%d/confirm"`, f.aiLink), fmt.Sprintf(`action="/links/%d/dismiss"`, f.aiLink),
		fmt.Sprintf(`name="thread" value="%d"`, f.th.ID), "Bo: cold start is 2 s", "another thread", "</main></body></html>"} {
		if !strings.Contains(body, want) {
			t.Errorf("ada's page lacks %q", want)
		}
	}
	for _, not := range []string{"Bo's private offline draft", "Ada's withdrawn offline note", fmt.Sprintf("link #%d", f.boLink)} {
		if strings.Contains(body, not) {
			t.Errorf("ada's page shows %q", not)
		}
	}
	if !csrfRE.MatchString(body) {
		t.Error("no CSRF token on the link forms")
	}
	bob := html.UnescapeString(bo.do("GET", fmt.Sprintf("/threads/%d", f.th.ID), nil).Body.String())
	for _, want := range []string{"Bo's private offline draft", "draft: only you see it", fmt.Sprintf("link #%d", f.boLink)} {
		if !strings.Contains(bob, want) {
			t.Errorf("bo's page lacks %q", want)
		}
	}
	if strings.Contains(bob, "Ada's withdrawn offline note") {
		t.Error("bo's page shows a withdrawn entry")
	}

	// My page links to the threads.
	if me := ada.do("GET", "/", nil).Body.String(); !strings.Contains(me, `href="/threads"`) {
		t.Error("My page has no link to the threads")
	}
	// Unknown threads are not found.
	for _, target := range []string{"/threads/999", "/threads/abc", "/threads/0"} {
		if w := ada.do("GET", target, nil); w.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d", target, w.Code)
		}
	}
	// Not signed in: to the sign-in page, nothing shown.
	anon := e.anonymous()
	for _, target := range []string{"/threads", fmt.Sprintf("/threads/%d", f.th.ID)} {
		w := anon.do("GET", target, nil)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/signin" || strings.Contains(w.Body.String(), "Offline mode") {
			t.Errorf("anonymous GET %s: %d %q", target, w.Code, w.Header().Get("Location"))
		}
	}
}

// Any team member may confirm or dismiss a proposed link from the thread
// page, with the session's CSRF token; the store's transitions hold, and a
// link to someone else's draft answers like one that does not exist.
func TestThreadLinkConfirmDismiss(t *testing.T) {
	e := newEnv(t)
	f := e.threadSetup()
	ada := e.signedIn(e.ada)
	thread := url.Values{"thread": {fmt.Sprint(f.th.ID)}}

	// CSRF, origin and session are checked before anything changes.
	good := ada.csrf()
	for name, tc := range map[string]struct {
		origin, csrf string
	}{
		"no token":     {publicURL, ""},
		"wrong token":  {publicURL, "not-the-token"},
		"cross-origin": {"https://evil.example.com", good},
	} {
		b := *ada
		b.origin = tc.origin
		w := b.do("POST", fmt.Sprintf("/links/%d/confirm", f.aiLink), url.Values{"csrf": {tc.csrf}, "thread": thread["thread"]})
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	bo := e.signedIn(e.bo)
	if w := bo.do("POST", fmt.Sprintf("/links/%d/confirm", f.aiLink), url.Values{"csrf": {good}}); w.Code != http.StatusForbidden {
		t.Errorf("another session's token: %d", w.Code)
	}
	if w := e.anonymous().do("POST", fmt.Sprintf("/links/%d/confirm", f.aiLink), url.Values{"csrf": {good}}); w.Code != http.StatusSeeOther ||
		w.Header().Get("Location") != "/signin" {
		t.Errorf("anonymous: %d", w.Code)
	}
	if s := e.linkState(f.aiLink); s != store.LinkProposed {
		t.Fatalf("refused posts changed the link: %s", s)
	}

	// Confirm, then the same again.
	w := ada.post(fmt.Sprintf("/links/%d/confirm", f.aiLink), thread)
	want := fmt.Sprintf("/threads/%d?done=link-confirmed&n=%d", f.th.ID, f.aiLink)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
		t.Fatalf("confirm: %d %q", w.Code, w.Header().Get("Location"))
	}
	if s := e.linkState(f.aiLink); s != store.LinkConfirmed {
		t.Fatalf("state = %s", s)
	}
	if n := e.count(`SELECT COUNT(*) FROM audit WHERE action = 'link.confirmed' AND via = 'web' AND person_id = ? AND target = ?`,
		e.ada.ID, fmt.Sprintf("link %d", f.aiLink)); n != 1 {
		t.Fatalf("audit rows = %d", n)
	}
	page := ada.do("GET", want, nil).Body.String()
	if !strings.Contains(page, fmt.Sprintf("Link #%d is confirmed.", f.aiLink)) ||
		strings.Contains(page, fmt.Sprintf(`action="/links/%d/confirm"`, f.aiLink)) || !strings.Contains(page, `<span class="tag">confirmed</span>`) ||
		!strings.Contains(page, "<strong>contradicts</strong>") {
		t.Fatalf("page after confirming: %s", page)
	}
	if w := ada.post(fmt.Sprintf("/links/%d/confirm", f.aiLink), thread); !strings.Contains(w.Header().Get("Location"), "done=link-already") {
		t.Fatalf("confirm again: %q", w.Header().Get("Location"))
	}

	// Dismiss the cross-thread proposal; dismissed is final.
	if w := ada.post(fmt.Sprintf("/links/%d/dismiss", f.crossLink), thread); !strings.Contains(w.Header().Get("Location"), "done=link-dismissed") {
		t.Fatalf("dismiss: %q", w.Header().Get("Location"))
	}
	if w := ada.post(fmt.Sprintf("/links/%d/confirm", f.crossLink), thread); !strings.Contains(w.Header().Get("Location"), "done=link-final") {
		t.Fatalf("confirm after dismissal: %q", w.Header().Get("Location"))
	}
	if s := e.linkState(f.crossLink); s != store.LinkDismissed {
		t.Fatalf("state = %s", s)
	}
	if page := ada.do("GET", fmt.Sprintf("/threads/%d", f.th.ID), nil).Body.String(); strings.Contains(page, fmt.Sprintf("link #%d", f.crossLink)) {
		t.Fatal("a dismissed link is still shown")
	}

	// bo's proposal to his own draft: ada cannot see it, so cannot change
	// it, and the answer is the one for a link that does not exist.
	missing := ada.post("/links/9999/confirm", thread)
	hidden := ada.post(fmt.Sprintf("/links/%d/dismiss", f.boLink), thread)
	if hidden.Code != http.StatusNotFound || missing.Code != http.StatusNotFound ||
		!strings.Contains(hidden.Body.String(), fmt.Sprintf("<p>Link #%d does not exist. Nothing changed.</p>", f.boLink)) ||
		!strings.Contains(missing.Body.String(), "<p>Link #9999 does not exist. Nothing changed.</p>") {
		t.Fatalf("hidden link: %d %s / missing: %d %s", hidden.Code, hidden.Body, missing.Code, missing.Body)
	}
	if s := e.linkState(f.boLink); s != store.LinkProposed {
		t.Fatalf("bo's link changed: %s", s)
	}
	if w := ada.post("/links/abc/confirm", thread); w.Code != http.StatusNotFound {
		t.Fatalf("bad id: %d", w.Code)
	}
	// A confirmed link is not a proposal: its Dismiss is refused.
	w = ada.post(fmt.Sprintf("/links/%d/dismiss", f.aiLink), thread)
	if !strings.Contains(w.Header().Get("Location"), "done=link-final") || e.linkState(f.aiLink) != store.LinkConfirmed {
		t.Fatalf("dismiss a confirmed link: %q, state %s", w.Header().Get("Location"), e.linkState(f.aiLink))
	}
	if page := ada.do("GET", w.Header().Get("Location"), nil).Body.String(); !strings.Contains(page, "is no longer a proposal") {
		t.Fatalf("page: %s", page)
	}
	// Without a thread to return to, back to the list.
	if w := ada.post(fmt.Sprintf("/links/%d/dismiss", f.boLink), url.Values{"thread": {"x"}}); w.Code != http.StatusNotFound {
		t.Fatalf("hidden, no thread: %d", w.Code)
	}
	if w := bo.post(fmt.Sprintf("/links/%d/dismiss", f.boLink), url.Values{"thread": {"x"}}); w.Header().Get("Location") !=
		fmt.Sprintf("/threads?done=link-dismissed&n=%d", f.boLink) {
		t.Fatalf("no thread: %q", w.Header().Get("Location"))
	}
}

// The threads page says when filing is behind: a shared entry has waited
// for job place longer than store.PlacementBehind.
func TestThreadsPageSaysWhenFilingIsBehind(t *testing.T) {
	later := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC) // an hour after the store's clock
	e := newEnv(t, func(c *Config) { c.Now = func() time.Time { return later } })
	ada := e.signedIn(e.ada)
	if body := ada.do("GET", "/threads", nil).Body.String(); strings.Contains(body, "behind") {
		t.Fatalf("behind with nothing waiting:\n%s", body)
	}
	e.seed(e.ada, "w", true, "Waiting entry")
	body := html.UnescapeString(ada.do("GET", "/threads", nil).Body.String())
	if !strings.Contains(body, `<p class="note" role="status">Filing is behind: 1 shared entry is waiting for a thread, the oldest since 10 Dec 2026 09:00.`) ||
		strings.Contains(body, "Waiting entry") || strings.Contains(body, "in no thread because") {
		t.Fatalf("page:\n%s", body)
	}
	// Its place job failed for good: no longer "behind", but not filed.
	if _, err := e.st.DB.Exec(`UPDATE jobs SET state = 'failed' WHERE kind = 'place'`); err != nil {
		t.Fatal(err)
	}
	body = html.UnescapeString(ada.do("GET", "/threads", nil).Body.String())
	if strings.Contains(body, "Filing is behind") ||
		!strings.Contains(body, `<p class="note" role="status">1 shared entry is in no thread because filing failed or no AI model is configured.`) {
		t.Fatalf("page after failure:\n%s", body)
	}
}
