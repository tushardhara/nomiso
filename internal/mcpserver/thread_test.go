package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tushardhara/nomiso/internal/store"
)

var placer = store.Actor{Via: "job"}

// inThread puts an entry in a thread as job place would.
func (e *env) inThread(entryID, threadID int64) {
	e.t.Helper()
	if err := e.st.SetEntryThread(context.Background(), placer, entryID, threadID); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) thread(title string) store.Thread {
	e.t.Helper()
	th, err := e.st.CreateThread(context.Background(), placer, store.NewThread{Title: title, Objective: "Find out about " + title + "."})
	if err != nil {
		e.t.Fatal(err)
	}
	return th
}

func entryIDs(out ThreadOutput) []int64 {
	var ids []int64
	for _, e := range out.Entries {
		ids = append(ids, e.ID)
	}
	return ids
}

func linkIDs(out ThreadOutput) []int64 {
	var ids []int64
	for _, l := range out.Links {
		ids = append(ids, l.ID)
	}
	return ids
}

// get_thread shows each reader what the visibility rule lets them see
// (PRD 10.1): shared entries and their own drafts, never another person's
// draft and never a withdrawn entry, in entries, contributors, open
// questions and links alike.
func TestGetThreadVisibility(t *testing.T) {
	e := newEnv(t, ModeAsked)
	ctx := context.Background()
	ada := e.session(e.connect("ada", "read write"), "")
	bo := e.session(e.connect("bo", "read write"), "")
	cy := e.session(e.connect("cy", "read write"), "")
	th := e.thread("Offline mode")
	other := e.thread("Android cold start")
	sync := func(who string, kind, title, share string) int64 {
		t.Helper()
		e.advance(time.Minute)
		cs := map[string]*mcp.ClientSession{"ada": ada, "bo": bo, "cy": cy}[who]
		out := ok[SyncOutput](t, cs, "sync_research", with(syncArgs(entry(kind, "observation", title, title+" body.")), "share", share))
		return out.Entries[0].ID
	}
	quota := sync("ada", "finding", "iOS quota is 1 GB", "now")
	boDraft := sync("bo", "finding", "Bo's offline draft", "draft")
	cyGone := sync("cy", "finding", "Cy's wrong number", "now")
	question := sync("ada", "question", "Does Android evict the cache?", "now")
	elsewhere := sync("bo", "finding", "Cold start is 2 s", "now")
	for _, id := range []int64{quota, boDraft, cyGone, question} {
		e.inThread(id, th.ID)
	}
	e.inThread(elsewhere, other.ID)
	link := func(by int64, from, to int64, origin string) int64 {
		t.Helper()
		l, err := e.st.CreateLink(ctx, store.Actor{PersonID: by, Via: "web"}, store.NewLink{From: from, To: to, Relation: store.RelRelated, Origin: origin, Note: "same question"})
		if err != nil {
			t.Fatal(err)
		}
		return l.ID
	}
	aiLink := link(0, quota, question, store.OriginAI)
	crossLink := link(0, elsewhere, quota, store.OriginAI)
	boLink := link(e.people["bo"].ID, boDraft, quota, store.OriginHuman)
	link(0, cyGone, quota, store.OriginAI) // hidden once cyGone is withdrawn
	dismissed := link(0, question, elsewhere, store.OriginAI)
	if _, err := e.st.SetLinkState(ctx, placer, dismissed, store.LinkDismissed); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.SetLinkState(ctx, placer, crossLink, store.LinkConfirmed); err != nil {
		t.Fatal(err)
	}
	ok[DeleteOutput](t, cy, "delete_entry", map[string]any{"entry_id": cyGone})
	if _, err := e.st.SetUnderstanding(ctx, placer, th.ID, "The quota is 1 GB [#"+fmt.Sprint(quota)+"]."); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name         string
		cs           *mcp.ClientSession
		entries      []int64
		contributors []string
		links        []int64
	}{
		{"ada", ada, []int64{quota, question}, []string{"ada"}, []int64{aiLink, crossLink}},
		{"cy", cy, []int64{quota, question}, []string{"ada"}, []int64{aiLink, crossLink}},
		{"bo", bo, []int64{quota, boDraft, question}, []string{"ada", "bo"}, []int64{aiLink, crossLink, boLink}},
	} {
		out := ok[ThreadOutput](t, c.cs, "get_thread", map[string]any{"thread_id": th.ID})
		if !slices.Equal(entryIDs(out), c.entries) || out.EntryCount != len(c.entries) {
			t.Errorf("%s sees entries %v (count %d), want %v", c.name, entryIDs(out), out.EntryCount, c.entries)
		}
		if !slices.Equal(out.Contributors, c.contributors) {
			t.Errorf("%s sees contributors %v, want %v", c.name, out.Contributors, c.contributors)
		}
		if !slices.Equal(linkIDs(out), c.links) {
			t.Errorf("%s sees links %v, want %v", c.name, linkIDs(out), c.links)
		}
		if !slices.Equal(out.OpenQuestions, []int64{question}) {
			t.Errorf("%s sees open questions %v", c.name, out.OpenQuestions)
		}
		if out.Title != "Offline mode" || out.Objective != "Find out about Offline mode." || out.State != store.ThreadActive ||
			!strings.Contains(out.Understanding, "1 GB") {
			t.Errorf("%s: thread = %+v", c.name, out)
		}
		for _, en := range out.Entries {
			if en.ID == boDraft && en.Status != store.StatusDraft {
				t.Errorf("bo's draft not marked: %+v", en)
			}
			if en.ID == quota && (en.Author != "ada" || en.Title != "iOS quota is 1 GB" || en.Kind != "finding" ||
				en.Evidence != "observation" || en.Date == "") {
				t.Errorf("entry = %+v", en)
			}
		}
		for _, l := range out.Links {
			switch l.ID {
			case aiLink:
				if !l.Proposed || l.Origin != store.OriginAI || l.FromTitle != "iOS quota is 1 GB" || l.ToTitle != "Does Android evict the cache?" {
					t.Errorf("AI link = %+v", l)
				}
			case crossLink:
				if l.Proposed || l.FromTitle != "Cold start is 2 s" {
					t.Errorf("confirmed link = %+v", l)
				}
			}
		}
		// Nothing of cy's withdrawn entry (its link is not among those
		// checked above) or of another person's draft anywhere in the
		// answer.
		raw := text(call(t, c.cs, "get_thread", map[string]any{"thread_id": th.ID}))
		if strings.Contains(raw, "Cy's wrong number") || (c.name != "bo" && strings.Contains(raw, "Bo's offline draft")) {
			t.Errorf("%s's answer leaks hidden text: %s", c.name, raw)
		}
	}
}

func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// get_thread finds a thread by id or by title in any case; an unknown one is
// a tool error that names the threads there are.
func TestGetThreadLookup(t *testing.T) {
	e := newEnv(t, ModeAsk)
	ada := e.session(e.connect("ada", "read"), "")
	th := e.thread("Offline mode")
	e.thread("Pricing page")
	for _, args := range []map[string]any{
		{"thread_id": th.ID},
		{"title": "offline MODE"},
		{"title": "  Offline   mode "},
		{"title": fmt.Sprintf("#%d", th.ID)},
		{"thread_id": 999, "title": "Offline mode"},
		{"title": "Offline mode", "author": "bo", "unknown": true},
	} {
		if out := ok[ThreadOutput](t, ada, "get_thread", args); out.ID != th.ID || out.Entries == nil || out.Links == nil ||
			out.Contributors == nil || out.OpenQuestions == nil || out.RevisionDates == nil {
			t.Errorf("get_thread %v = %+v", args, out)
		}
	}
	for args, want := range map[string]string{
		`{"thread_id":999}`:      "No research thread has id 999",
		`{"title":"Offline"}`:    `No research thread is called "Offline"`,
		`{}`:                     "Give thread_id or title",
		`{"title":"#999999999"}`: `No research thread is called "#999999999"`,
	} {
		msg := refused(t, ada, "get_thread", decode(t, args))
		if !strings.Contains(msg, want) || !strings.Contains(msg, fmt.Sprintf(`%d "Offline mode"`, th.ID)) || !strings.Contains(msg, `"Pricing page"`) {
			t.Errorf("%s: %s", args, msg)
		}
	}
	// A read token is enough.
	if out := ok[ThreadOutput](t, ada, "get_thread", map[string]any{"thread_id": th.ID}); out.Note == "" {
		t.Fatalf("note = %q", out.Note)
	}
}

// One answer stays small: the newest 60 entries, bodies cut to 300
// characters, the understanding to 6,000; the counts cover everything.
func TestGetThreadLimits(t *testing.T) {
	e := newEnv(t, ModeAsk)
	ada := e.session(e.connect("ada", "read write"), "")
	th := e.thread("Long thread")
	var ids []int64
	for i := range 65 {
		// Straight to the store: 65 calls would meet the rate limit.
		e.advance(time.Second)
		res, err := e.st.SaveCapture(context.Background(), store.NewCapture{PersonID: e.people["ada"].ID, Via: "mcp", Source: "claude-chat",
			Consent: store.ConsentExplicit, Share: true, IdempotencyKey: fmt.Sprint("limits-", i),
			Entries: []store.NewEntry{{Kind: "question", Evidence: "observation", Title: fmt.Sprintf("Question number %d", i), Body: strings.Repeat("b", 400)}}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, res.Entries[0].ID)
		e.inThread(res.Entries[0].ID, th.ID)
	}
	if _, err := e.st.SetUnderstanding(context.Background(), placer, th.ID, strings.Repeat("u", 7000)); err != nil {
		t.Fatal(err)
	}
	out := ok[ThreadOutput](t, ada, "get_thread", map[string]any{"thread_id": th.ID})
	if len(out.Entries) != 60 || out.EntryCount != 65 || out.OmittedEarlier != 5 || out.Entries[0].ID != ids[5] || out.Entries[59].ID != ids[64] {
		t.Fatalf("entries: %d shown of %d, omitted %d, first %d", len(out.Entries), out.EntryCount, out.OmittedEarlier, out.Entries[0].ID)
	}
	if len(out.OpenQuestions) != 65 {
		t.Fatalf("open questions = %d, want all 65", len(out.OpenQuestions))
	}
	if len([]rune(out.Entries[0].Body)) != 300 || !out.Entries[0].BodyTruncated {
		t.Fatalf("body = %d characters, truncated %v", len(out.Entries[0].Body), out.Entries[0].BodyTruncated)
	}
	if len(out.Understanding) != 6000 || !out.UnderstandingTruncated {
		t.Fatalf("understanding = %d characters", len(out.Understanding))
	}
	if !strings.Contains(out.Note, "newest 60 of 65") {
		t.Fatalf("note = %q", out.Note)
	}
	// search_brain with the thread's id finds the ones left out.
	found := ok[SearchOutput](t, ada, "search_brain", map[string]any{"query": "number 2", "thread_id": th.ID, "limit": 25})
	if len(found.Results) == 0 || found.Results[0].Thread == nil || found.Results[0].Thread.ID != th.ID || found.Results[0].Thread.Title != "Long thread" {
		t.Fatalf("search by thread = %+v", found.Results)
	}
}

// search_brain filters by thread and names each result's thread.
func TestSearchByThread(t *testing.T) {
	e := newEnv(t, ModeAsk)
	ada := e.session(e.connect("ada", "read write"), "")
	a, b := e.thread("Offline mode"), e.thread("Pricing page")
	out := ok[SyncOutput](t, ada, "sync_research", syncArgs(entry("finding", "observation", "Cache quota on iOS", "1 GB."),
		entry("finding", "observation", "Cache pricing tier", "Paid."), entry("finding", "observation", "Cache in no thread", "None.")))
	e.inThread(out.Entries[0].ID, a.ID)
	e.inThread(out.Entries[1].ID, b.ID)
	got := ok[SearchOutput](t, ada, "search_brain", map[string]any{"query": "cache", "thread_id": a.ID})
	if len(got.Results) != 1 || got.Results[0].ID != out.Entries[0].ID || got.Results[0].Thread.Title != "Offline mode" {
		t.Fatalf("thread filter = %+v", got.Results)
	}
	all := ok[SearchOutput](t, ada, "search_brain", map[string]any{"query": ""})
	threads := map[int64]*ThreadRef{}
	for _, r := range all.Results {
		threads[r.ID] = r.Thread
	}
	if threads[out.Entries[1].ID] == nil || threads[out.Entries[1].ID].ID != b.ID || threads[out.Entries[2].ID] != nil {
		t.Fatalf("threads in results = %v", threads)
	}
}
