package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/store"
)

type teamPageFixture struct {
	th                            store.Thread
	adaE, boE, boDraft, gone      int64
	decision, question, link, ins int64
}

// teamPageSetup: a thread with ada's and bo's shared entries, bo's draft
// and a finding ada withdrew; an understanding with markup that cites the
// withdrawn one too; an insight; a proposed decision whose title holds
// markup; bo's open question; an AI-proposed contradiction; and cy, who
// never captured anything.
func (e *env) teamPageSetup() teamPageFixture {
	e.t.Helper()
	ctx := context.Background()
	var f teamPageFixture
	var err error
	if f.th, err = e.st.CreateThread(ctx, placer, store.NewThread{Title: "Annual pricing", Objective: "Decide the default plan."}); err != nil {
		e.t.Fatal(err)
	}
	f.adaE = e.seed(e.ada, "a1", true, "Annual lifts conversion 12%")
	f.boE = e.seed(e.bo, "b1", true, "Refunds doubled on annual")
	f.boDraft = e.seed(e.bo, "b2", false, "Walrus draft only bo sees")
	f.gone = e.seed(e.ada, "a2", true, "Zebra finding ada withdrew")
	for _, id := range []int64{f.adaE, f.boE, f.gone} {
		if err := e.st.SetEntryThread(ctx, placer, id, f.th.ID); err != nil {
			e.t.Fatal(err)
		}
	}
	if err := e.st.SetEntryThread(ctx, store.Actor{PersonID: e.bo.ID, Via: "web"}, f.boDraft, f.th.ID); err != nil {
		e.t.Fatal(err)
	}
	u := fmt.Sprintf("## Where it stands\n- Annual <script>alert(1)</script> lifts conversion. [#%d]\n- Zebra says otherwise. [#%d]\n",
		f.adaE, f.gone)
	if _, err := e.st.SetUnderstanding(ctx, placer, f.th.ID, u); err != nil {
		e.t.Fatal(err)
	}
	in, err := e.st.CreateInsight(ctx, placer, store.NewInsight{Kind: "conflict",
		Body: fmt.Sprintf("Conversion may conflict with refunds [#%d, #%d].", f.adaE, f.boE), EntryIDs: []int64{f.adaE, f.boE}, ThreadIDs: []int64{f.th.ID}})
	if err != nil {
		e.t.Fatal(err)
	}
	f.ins = in.ID
	l, err := e.st.CreateLink(ctx, placer, store.NewLink{From: f.boE, To: f.adaE, Relation: store.RelContradicts, Origin: store.OriginAI, Note: "Refunds eat the lift."})
	if err != nil {
		e.t.Fatal(err)
	}
	f.link = l.ID
	save := func(p store.Person, key, kind, title string) int64 {
		e.t.Helper()
		res, err := e.st.SaveCapture(ctx, store.NewCapture{PersonID: p.ID, Via: "mcp", Source: "claude-chat", Consent: store.ConsentExplicit,
			Share: true, IdempotencyKey: key, Entries: []store.NewEntry{{Kind: kind, Evidence: "observation", Title: title, Body: title}}})
		if err != nil {
			e.t.Fatal(err)
		}
		return res.Entries[0].ID
	}
	f.decision = save(e.ada, "d1", "decision", "Make <b>annual</b> the default")
	f.question = save(e.bo, "q1", "question", "Do refunds cancel the lift?")
	if _, err := e.st.WithdrawEntry(ctx, e.ada.ID, f.gone, "mcp"); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.st.AddPerson(ctx, "cy", "cy@example.com"); err != nil {
		e.t.Fatal(err)
	}
	return f
}

var csrfValueRE = regexp.MustCompile(`name="csrf" value="[^"]+"`)

// The team page needs a session.
func TestTeamPageNeedsSignIn(t *testing.T) {
	e := newEnv(t)
	w := e.anonymous().do("GET", "/team", nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/signin" {
		t.Fatalf("anonymous: %d %q", w.Code, w.Header().Get("Location"))
	}
}

// The five questions in order, from shared work only, escaped, the same for
// every reader: no draft (bo's own included, for bo), no withdrawn entry.
func TestTeamPage(t *testing.T) {
	e := newEnv(t)
	f := e.teamPageSetup()
	pageOf := func(p store.Person) string {
		t.Helper()
		w := e.signedIn(p).do("GET", "/team", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", p.Name, w.Code, w.Body)
		}
		return w.Body.String()
	}
	raw := pageOf(e.ada)
	body := html.UnescapeString(raw)
	last := -1
	for _, h := range []string{"1. What is everyone working on?", "2. What changed in these 14 days?", "3. What did we learn?",
		"4. Where are we blocked, duplicating or disagreeing?", "5. What decisions are needed?"} {
		i := strings.Index(body, h)
		if i < 0 || i < last {
			t.Fatalf("question %q missing or out of order", h)
		}
		last = i
	}
	for _, want := range []string{
		`<a href="/team" aria-current="page">Team</a>`, "<h3>ada</h3>", "<h3>bo</h3>", "<h3>cy</h3>",
		"Captures: captures received; last per source: claude-chat 10 Dec 09:00", "Captures: no captures received yet",
		"Shared 2 entries in these 14 days", "Annual lifts conversion 12%", "Refunds doubled on annual",
		fmt.Sprintf(`<a href="/threads/%d#e%d">#%d</a>`, f.th.ID, f.adaE, f.adaE), // understanding and entries link into the thread
		"Conversion may conflict with refunds", "AI proposal, not confirmed", "may contradict", "Refunds eat the lift.",
		fmt.Sprintf(`action="/insights/%d/useful"`, f.ins), fmt.Sprintf(`action="/links/%d/confirm"`, f.link), `name="back" value="team"`,
		fmt.Sprintf(`action="/entries/%d/confirm"`, f.decision), "proposed decision", "Do refunds cancel the lift?",
		"Shared work only: drafts, withdrawn entries and searches never appear here",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	for _, not := range []string{"Walrus", "Zebra", "no activity"} {
		if strings.Contains(body, not) {
			t.Errorf("page shows %q", not)
		}
	}
	// Text from entries and the understanding is text.
	for _, bad := range []string{"<script>", "<b>annual</b>"} {
		if strings.Contains(raw, bad) {
			t.Errorf("page holds unescaped %q", bad)
		}
	}
	if !strings.Contains(raw, "&lt;b&gt;annual&lt;/b&gt;") || !strings.Contains(raw, "&lt;script&gt;") {
		t.Error("markup is not shown as text")
	}
	// Bo, whose draft is in the thread, sees the same page as ada but for
	// his name and his session's token.
	norm := func(s string) string {
		s = csrfValueRE.ReplaceAllString(s, "csrf")
		return strings.NewReplacer("Sign out (ada)", "Sign out", "Sign out (bo)", "Sign out").Replace(s)
	}
	if norm(pageOf(e.bo)) != norm(raw) {
		t.Fatal("bo's team page differs from ada's")
	}
}

// The query narrows the page; a bad name or topic says so and shows
// everything; whatever was typed is shown as text.
func TestTeamPageFilters(t *testing.T) {
	e := newEnv(t)
	e.teamPageSetup()
	ada := e.signedIn(e.ada)
	get := func(q string) string {
		t.Helper()
		w := ada.do("GET", "/team?"+q, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d", q, w.Code)
		}
		return w.Body.String()
	}
	body := html.UnescapeString(get("person=bo"))
	if strings.Contains(body, "<h3>ada</h3>") || !strings.Contains(body, "<h3>bo</h3>") || !strings.Contains(body, "bo's work only") {
		t.Fatal("person=bo shows more than bo")
	}
	if body := get("person=zed"); !strings.Contains(body, "Nobody on the team has that name") || !strings.Contains(body, "<h3>ada</h3>") {
		t.Fatal("an unknown person is not reported")
	}
	if body := get("days=999"); !strings.Contains(body, "The last 60 days") || !strings.Contains(body, "(at most 60)") {
		t.Fatal("days not capped at 60")
	}
	// Only bo's two entries mention refunds: ada, like cy, shared nothing
	// that matches (and the page says that, not that she shared nothing). (Her finding still shows as the other end of bo's
	// possible contradiction.)
	if n := strings.Count(get(""), "Nothing shared in these 14 days."); n != 1 {
		t.Fatalf("without a topic %d people shared nothing", n)
	}
	body = html.UnescapeString(get("topic=refunds"))
	if n := strings.Count(body, "Nothing shared in these 14 days that matches the topic."); n != 2 || !strings.Contains(body, "Shared 2 entries") ||
		!strings.Contains(body, `matching “refunds”`) {
		t.Fatalf("topic=refunds: %d people shared nothing", n)
	}
	if body := get("topic=" + url.QueryEscape("? !")); !strings.Contains(body, "The topic needs a word") {
		t.Fatal("a topic without words is not reported")
	}
	raw := get("topic=" + url.QueryEscape(`"><script>alert(1)</script>`))
	if strings.Contains(raw, "<script>") || !strings.Contains(raw, "&lt;script&gt;") {
		t.Fatal("the topic is not escaped")
	}
}

// Confirm on a proposed decision: any team member, with the session's CSRF
// token from this site, audited; a draft, a non-decision or an unknown id
// answers like one that does not exist; the page then shows it confirmed.
func TestConfirmDecisionFromTeamPage(t *testing.T) {
	e := newEnv(t)
	f := e.teamPageSetup()
	bo := e.signedIn(e.bo)
	target := fmt.Sprintf("/entries/%d/confirm", f.decision)
	confirmedBy := func() int64 {
		var by *int64
		if err := e.st.DB.QueryRow(`SELECT confirmed_by FROM entries WHERE id = ?`, f.decision).Scan(&by); err != nil {
			t.Fatal(err)
		}
		if by == nil {
			return 0
		}
		return *by
	}
	if w := bo.do("POST", target, url.Values{"csrf": {"not-the-token"}}); w.Code != http.StatusForbidden {
		t.Errorf("wrong token: %d", w.Code)
	}
	cross := *bo
	cross.origin = "https://evil.example.com"
	if w := cross.do("POST", target, url.Values{"csrf": {bo.csrf()}}); w.Code != http.StatusForbidden {
		t.Errorf("cross-origin: %d", w.Code)
	}
	if w := e.anonymous().do("POST", target, url.Values{"csrf": {bo.csrf()}}); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/signin" {
		t.Errorf("anonymous: %d", w.Code)
	}
	if confirmedBy() != 0 {
		t.Fatal("a refused post confirmed the decision")
	}

	w := bo.post(target, nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != fmt.Sprintf("/team?done=decision-confirmed&n=%d", f.decision) {
		t.Fatalf("confirm: %d %q", w.Code, w.Header().Get("Location"))
	}
	if confirmedBy() != e.bo.ID || e.count(`SELECT COUNT(*) FROM audit WHERE action = 'decision.confirm' AND via = 'web' AND person_id = ?`, e.bo.ID) != 1 {
		t.Fatal("not confirmed by bo, or not audited")
	}
	if w = bo.post(target, nil); w.Header().Get("Location") != fmt.Sprintf("/team?done=decision-already&n=%d", f.decision) {
		t.Fatalf("again: %q", w.Header().Get("Location"))
	}
	body := html.UnescapeString(bo.do("GET", w.Header().Get("Location"), nil).Body.String())
	if !strings.Contains(body, fmt.Sprintf("Decision #%d was already confirmed", f.decision)) || !strings.Contains(body, "confirmed by bo") ||
		strings.Contains(body, fmt.Sprintf(`action="/entries/%d/confirm"`, f.decision)) || !strings.Contains(body, "No proposed decision is waiting.") {
		t.Fatal("the page does not show the decision confirmed")
	}

	draft := e.seed(e.bo, "d-draft", false, "Bo's draft")
	for _, id := range []int64{f.question, draft, f.gone, 99999} {
		w := bo.post(fmt.Sprintf("/entries/%d/confirm", id), nil)
		if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "is not a shared decision") {
			t.Errorf("entry %d: %d %s", id, w.Code, w.Body)
		}
	}
}

// Feedback and link decisions made on the team page come back to it.
func TestTeamPageFormsComeBack(t *testing.T) {
	e := newEnv(t)
	f := e.teamPageSetup()
	ada := e.signedIn(e.ada)
	w := ada.post(fmt.Sprintf("/insights/%d/useful", f.ins), url.Values{"back": {"team"}})
	if w.Header().Get("Location") != fmt.Sprintf("/team?done=useful&n=%d", f.ins) {
		t.Fatalf("insight: %q", w.Header().Get("Location"))
	}
	if !strings.Contains(ada.do("GET", w.Header().Get("Location"), nil).Body.String(), fmt.Sprintf("Insight #%d is marked useful.", f.ins)) {
		t.Fatal("no note after Useful")
	}
	w = ada.post(fmt.Sprintf("/links/%d/dismiss", f.link), url.Values{"back": {"team"}})
	if w.Header().Get("Location") != fmt.Sprintf("/team?done=link-dismissed&n=%d", f.link) {
		t.Fatalf("link: %q", w.Header().Get("Location"))
	}
	if body := ada.do("GET", "/team", nil).Body.String(); strings.Contains(body, fmt.Sprintf("link #%d", f.link)) {
		t.Fatal("a dismissed link is still listed")
	}
	// Without back=team the pages return where they did.
	if w := ada.post(fmt.Sprintf("/insights/%d/not-useful", f.ins), nil); !strings.HasPrefix(w.Header().Get("Location"), "/insights?") {
		t.Fatalf("insight without back: %q", w.Header().Get("Location"))
	}
	if w := ada.post(fmt.Sprintf("/insights/%d/dismiss", f.ins), url.Values{"back": {"https://evil.example.com"}}); !strings.HasPrefix(w.Header().Get("Location"), "/insights?") {
		t.Fatalf("back is not a URL: %q", w.Header().Get("Location"))
	}
}
