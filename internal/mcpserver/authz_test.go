package mcpserver

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/oauth"
	"github.com/tushardhara/nomiso/internal/store"
)

// The authorisation tests of PRD 9.2, which must pass before real data is
// stored (the M1 exit criterion provable in code). Each one checks the
// database as well as the answer.

type entryRow struct {
	Status, Title, Body string
	Detail              *string
	Kind, Evidence      string
	ConfirmedBy         *int64
	AuthorID            int64
}

func (e *env) row(id int64) entryRow {
	e.t.Helper()
	var r entryRow
	if err := e.st.DB.QueryRow(`SELECT status, title, body, detail, kind, evidence, confirmed_by, author_id FROM entries WHERE id = ?`, id).
		Scan(&r.Status, &r.Title, &r.Body, &r.Detail, &r.Kind, &r.Evidence, &r.ConfirmedBy, &r.AuthorID); err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (r entryRow) same(o entryRow) bool {
	str := func(p *string) string {
		if p == nil {
			return "<nil>"
		}
		return *p
	}
	num := func(p *int64) int64 {
		if p == nil {
			return 0
		}
		return *p
	}
	return r.Status == o.Status && r.Title == o.Title && r.Body == o.Body && str(r.Detail) == str(o.Detail) &&
		r.Kind == o.Kind && r.Evidence == o.Evidence && num(r.ConfirmedBy) == num(o.ConfirmedBy) && r.AuthorID == o.AuthorID
}

// 9.2: Person A's token cannot read B's drafts.
func TestAuthzCannotReadOthersDrafts(t *testing.T) {
	e := newEnv(t, ModeAsked)
	ada := e.session(e.connect("ada", "read write"), "")
	bo := e.session(e.connect("bo", "read write"), "")

	d := ok[SyncOutput](t, bo, "sync_research", with(syncArgs(entry("question", "observation",
		"Secretive pricing question", "Only bo should see this draft.")), "share", "draft"))
	if d.Entries[0].Status != store.StatusDraft {
		t.Fatalf("draft = %+v", d)
	}
	// bo sees it, marked as a draft.
	own := ok[SearchOutput](t, bo, "search_brain", map[string]any{"query": "secretive"})
	if len(own.Results) != 1 || own.Results[0].Status != store.StatusDraft {
		t.Fatalf("bo's own search = %+v", own)
	}
	// ada sees it by no route: words, the empty listing, bo's entries,
	// questions, or the PRD's author filter.
	for _, args := range []map[string]any{
		{"query": "secretive pricing question"},
		{"query": ""},
		{"query": "", "person": "bo"},
		{"query": "secretive", "author": "bo"},
		{"query": "", "only": "open_questions"},
		{"query": "", "kind": "question", "limit": 25},
	} {
		got := ok[SearchOutput](t, ada, "search_brain", args)
		for _, r := range got.Results {
			if r.ID == d.Entries[0].ID || r.Status == store.StatusDraft {
				t.Fatalf("ada's search %v returned bo's draft: %+v", args, r)
			}
		}
	}
	// Nor through a duplicate report: the same chat key and title saves a
	// new entry for ada instead of naming bo's.
	args := with(syncArgs(entry("question", "observation", "Secretive pricing question", "ada's own")), "share", "now")
	args["conversation_key"] = "shared-key"
	dup := with(syncArgs(entry("question", "observation", "Secretive pricing question", "bo again")), "share", "draft")
	dup["conversation_key"] = "shared-key"
	ok[SyncOutput](t, bo, "sync_research", dup)
	mine := ok[SyncOutput](t, ada, "sync_research", args)
	if mine.Entries[0].AlreadySaved || mine.Entries[0].ID == d.Entries[0].ID {
		t.Fatalf("ada's save reported bo's entry: %+v", mine)
	}
}

// 9.2: Person A's token cannot delete B's entries, draft or shared, and the
// refusal is the same as for an id that does not exist.
func TestAuthzCannotDeleteOthersEntries(t *testing.T) {
	e := newEnv(t, ModeAsked)
	ada := e.session(e.connect("ada", "read write"), "")
	bo := e.session(e.connect("bo", "read write"), "")
	shared := ok[SyncOutput](t, bo, "sync_research", with(syncArgs(entry("finding", "tested", "Bo's shared finding", "Body.")), "share", "now"))
	draft := ok[SyncOutput](t, bo, "sync_research", with(syncArgs(entry("finding", "observation", "Bo's draft finding", "Body.")), "share", "draft"))

	missing := refused(t, ada, "delete_entry", map[string]any{"entry_id": 9999})
	for _, id := range []int64{shared.Entries[0].ID, draft.Entries[0].ID} {
		before := e.row(id)
		msg := refused(t, ada, "delete_entry", map[string]any{"entry_id": id})
		if strings.ReplaceAll(msg, strconv.FormatInt(id, 10), "N") != strings.ReplaceAll(missing, "9999", "N") {
			t.Fatalf("refusal for bo's entry differs from a missing one:\n%s\n%s", msg, missing)
		}
		if after := e.row(id); !after.same(before) || after.Status == store.StatusWithdrawn || after.Title == "" {
			t.Fatalf("bo's entry %d changed: %+v -> %+v", id, before, after)
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM audit WHERE action = 'entry.withdraw'`); n != 0 {
		t.Fatalf("withdraw audited %d times", n)
	}
	// bo can still find his shared entry, and ada too.
	if got := ok[SearchOutput](t, ada, "search_brain", map[string]any{"query": "bo's shared finding"}); len(got.Results) != 1 {
		t.Fatalf("shared entry no longer found: %+v", got)
	}
}

// 9.2: Person A's token cannot edit B's entries, draft or shared, by any
// field, and the refusal is the same as for an id that does not exist. B's
// rows, the search index and the thread are unchanged, and nothing is
// audited. The other write path cannot reach B's rows either: a repeat of
// B's exact request is A's own new capture, not B's result.
func TestAuthzCannotEditOthersEntries(t *testing.T) {
	e := newEnv(t, ModeAsked)
	ada := e.session(e.connect("ada", "read write"), "")
	bo := e.session(e.connect("bo", "read write"), "")
	shared := ok[SyncOutput](t, bo, "sync_research", with(syncArgs(entry("decision", "tested", "Bo's shared decision", "Ship offline mode.")), "share", "now"))
	draft := ok[SyncOutput](t, bo, "sync_research", with(syncArgs(entry("finding", "observation", "Bo's draft finding", "Body.")), "share", "draft"))
	th := e.thread("Offline mode")
	e.inThread(shared.Entries[0].ID, th.ID)
	if _, err := e.st.SetUnderstanding(context.Background(), placer, th.ID, "Ship it."); err != nil { // clears stale
		t.Fatal(err)
	}
	if _, err := e.st.ConfirmDecision(context.Background(), store.Actor{PersonID: e.people["cy"].ID, Via: "web"}, shared.Entries[0].ID); err != nil {
		t.Fatal(err)
	}

	missing := refused(t, ada, "correct_entry", map[string]any{"entry_id": 9999, "title": "Taken over"})
	for _, id := range []int64{shared.Entries[0].ID, draft.Entries[0].ID} {
		for _, field := range []map[string]any{
			{"title": "Taken over"}, {"body": "Rewritten by ada."}, {"detail": ""}, {"kind": "question"}, {"evidence": "ai_suggestion"},
			{"title": "Taken over", "author": "bo"},
			{"title": "Taken over", "mode": "supersede"},
			{"body": "Rewritten by ada.", "mode": "supersede", "evidence": "tested"},
		} {
			before := e.row(id)
			msg := refused(t, ada, "correct_entry", with(field, "entry_id", id))
			if strings.ReplaceAll(msg, strconv.FormatInt(id, 10), "N") != strings.ReplaceAll(missing, "9999", "N") {
				t.Fatalf("refusal for bo's entry differs from a missing one:\n%s\n%s", msg, missing)
			}
			if after := e.row(id); !after.same(before) {
				t.Fatalf("bo's entry %d changed: %+v -> %+v", id, before, after)
			}
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM audit WHERE action IN ('entry.correct', 'entry.supersede')`); n != 0 {
		t.Fatalf("correction audited %d times", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM entries`); n != 2 {
		t.Fatalf("entries = %d: a refused supersede saved one", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM entries WHERE superseded_by IS NOT NULL`); n != 0 {
		t.Fatal("bo's entry marked superseded")
	}
	if n := e.count(`SELECT COUNT(*) FROM entries WHERE id = ? AND kind = 'decision' AND evidence = 'tested' AND confirmed_by IS NOT NULL`,
		shared.Entries[0].ID); n != 1 {
		t.Fatal("bo's confirmed decision changed")
	}
	if got, _ := e.st.Thread(context.Background(), th.ID); got.Stale {
		t.Fatal("bo's thread marked stale by a refused correction")
	}
	if got := ok[SearchOutput](t, ada, "search_brain", map[string]any{"query": "taken over rewritten"}); len(got.Results) != 0 {
		t.Fatalf("search finds ada's words: %+v", got)
	}

	// The repeat of bo's exact request is ada's own capture.
	args := syncArgs(entry("finding", "observation", "Same words, two people", "Identical body."))
	args["conversation_key"] = "same-chat-key"
	args["share"] = "now"
	b := ok[SyncOutput](t, bo, "sync_research", args)
	a := ok[SyncOutput](t, ada, "sync_research", args)
	if a.Repeated || a.Entries[0].AlreadySaved || a.Entries[0].ID == b.Entries[0].ID || a.Author != "ada" {
		t.Fatalf("ada's identical request answered with bo's: %+v vs %+v", a, b)
	}
	var author string
	if err := e.st.DB.QueryRow(`SELECT p.name FROM entries e JOIN people p ON p.id = e.author_id WHERE e.id = ?`, b.Entries[0].ID).Scan(&author); err != nil || author != "bo" {
		t.Fatalf("bo's entry now by %q (%v)", author, err)
	}
}

// 9.2: A token with only read cannot call a write tool. The refusal is a
// tool error whose _meta carries a WWW-Authenticate challenge (ChatGPT's way
// to ask for more access); nothing is stored or changed.
func TestAuthzReadTokenCannotWrite(t *testing.T) {
	e := newEnv(t, ModeAsk)
	rw := e.session(e.connect("ada", "read write"), "")
	saved := ok[SyncOutput](t, rw, "sync_research", syncArgs(entry("finding", "observation", "Written with write scope", "b")))

	readTok := e.connect("ada", "read")
	ro := e.session(readTok, "")
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"sync_research", syncArgs(entry("finding", "observation", "Read token write attempt", "b"))},
		{"delete_entry", map[string]any{"entry_id": saved.Entries[0].ID}},
		{"correct_entry", map[string]any{"entry_id": saved.Entries[0].ID, "title": "Changed with a read token"}},
	} {
		res := call(t, ro, c.tool, c.args)
		if !res.IsError || !strings.Contains(text(res), "read access only") {
			t.Fatalf("%s with a read token: %v %s", c.tool, res.IsError, text(res))
		}
		ch, _ := res.Meta["mcp/www_authenticate"].([]any)
		if len(ch) != 1 || !strings.Contains(ch[0].(string), `error="insufficient_scope"`) ||
			!strings.Contains(ch[0].(string), `resource_metadata="`+publicURL+`/.well-known/oauth-protected-resource/mcp"`) ||
			!strings.Contains(ch[0].(string), "error_description=") {
			t.Fatalf("%s challenge = %v", c.tool, res.Meta)
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM entries`); n != 1 {
		t.Fatalf("entries = %d, want 1", n)
	}
	if r := e.row(saved.Entries[0].ID); r.Status != store.StatusShared || r.Title != "Written with write scope" {
		t.Fatalf("entry withdrawn or corrected with a read token: %+v", r)
	}
	if n := e.count(`SELECT COUNT(*) FROM audit WHERE action IN ('entry.correct', 'entry.withdraw')`); n != 0 {
		t.Fatalf("%d writes audited for a read token", n)
	}
	// Reading works.
	if got := ok[SearchOutput](t, ro, "search_brain", map[string]any{"query": "written"}); len(got.Results) != 1 {
		t.Fatalf("read token search = %+v", got)
	}
}

// 9.2: a token issued for another audience is refused, as are a disabled
// person's tokens, revoked or not, and expired ones.
func TestAuthzTokensRefused(t *testing.T) {
	e := newEnv(t, ModeAsk)
	other := e.credential("ada", store.KindOAuthAccess, "read write", "https://elsewhere.example/mcp")
	noResource := e.credential("ada", store.KindCLI, "read write", "")
	good := e.credential("ada", store.KindOAuthAccess, "read write", mcpURL)
	cyTok := e.connect("cy", "read write")
	boTok := e.connect("bo", "read write")

	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	status := func(tok string) int {
		resp, _ := e.rawPost(tok, "2025-06-18", list)
		return resp.StatusCode
	}
	if s := status(good); s != http.StatusOK {
		t.Fatalf("good token: %d", s)
	}
	for name, tok := range map[string]string{"other audience": other, "no audience": noResource} {
		if s := status(tok); s != http.StatusUnauthorized {
			t.Errorf("%s: status %d, want 401", name, s)
		}
	}

	// Disabled without revocation (the people.disabled check alone)...
	if _, err := e.st.DB.Exec(`UPDATE people SET disabled = 1 WHERE name = 'cy'`); err != nil {
		t.Fatal(err)
	}
	if s := status(cyTok); s != http.StatusUnauthorized {
		t.Fatalf("disabled person's token: %d", s)
	}
	// ...and through the admin path, which also revokes.
	if s := status(boTok); s != http.StatusOK {
		t.Fatalf("bo before disable: %d", s)
	}
	if _, err := e.st.DisablePerson(context.Background(), "bo"); err != nil {
		t.Fatal(err)
	}
	if s := status(boTok); s != http.StatusUnauthorized {
		t.Fatalf("bo after disable: %d", s)
	}

	e.advance(oauth.AccessTTL + time.Second)
	if s := status(good); s != http.StatusUnauthorized {
		t.Fatalf("expired token: %d", s)
	}
}

// The author is always the token's person. An author argument, at the top
// or inside an entry, is ignored, not refused and not trusted.
func TestAuthorArgumentIgnored(t *testing.T) {
	e := newEnv(t, ModeAsk)
	ada := e.session(e.connect("ada", "read write"), "")
	args := syncArgs(with(entry("finding", "observation", "Attribution check", "Made-up."), "author", "bo", "author_id", 2))
	args["author"] = "bo"
	args["unknown_field"] = map[string]any{"nested": true}
	out := ok[SyncOutput](t, ada, "sync_research", args)
	if out.Author != "ada" {
		t.Fatalf("author = %q", out.Author)
	}
	var author string
	if err := e.st.DB.QueryRow(`SELECT p.name FROM entries e JOIN people p ON p.id = e.author_id WHERE e.id = ?`, out.Entries[0].ID).Scan(&author); err != nil {
		t.Fatal(err)
	}
	if author != "ada" {
		t.Fatalf("stored author = %q", author)
	}
	if n := e.count(`SELECT COUNT(*) FROM captures c JOIN people p ON p.id = c.person_id WHERE p.name = 'bo'`); n != 0 {
		t.Fatalf("bo has %d captures", n)
	}
}
