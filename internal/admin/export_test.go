package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/entrycheck"
	"github.com/tushardhara/nomiso/internal/seed"
	"github.com/tushardhara/nomiso/internal/store"
)

// supersessions maps each exported entry replaced by another to it.
func supersessions(x store.Export) map[int64]int64 {
	m := map[int64]int64{}
	for _, e := range x.Entries {
		if e.SupersededBy != nil {
			m[e.ID] = *e.SupersededBy
		}
	}
	return m
}

func readExport(t *testing.T, path string) (store.Export, []byte) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var x store.Export
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&x); err != nil {
		t.Fatal(err)
	}
	return x, b
}

func withdrawnTitle(t *testing.T) string {
	ds := seed.M2()
	for _, c := range ds.Captures {
		for _, e := range c.Entries {
			if ds.Outcome(e.Key) == seed.OutcomeWithdrawn {
				return e.Title
			}
		}
	}
	t.Fatal("the dataset withdraws nothing")
	return ""
}

func draftTitle(t *testing.T) string {
	ds := seed.M2()
	for _, c := range ds.Captures {
		for _, e := range c.Entries {
			if ds.Outcome(e.Key) == seed.OutcomeDraft {
				return e.Title
			}
		}
	}
	t.Fatal("the dataset has no draft")
	return ""
}

func TestExportImportRoundTrip(t *testing.T) {
	ctx := context.Background()
	src, draft, withdrawn := teamDB(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "team.json")
	code, stdout, errOut := run(t, src, "export", "-out", out)
	if code != 0 || !strings.Contains(stdout, "3 people, 58 shared entries, 1 withdrawn") {
		t.Fatalf("export: %d %q %q", code, stdout, errOut)
	}
	if m := mode(t, out); m != 0o600 {
		t.Errorf("export mode %v", m)
	}
	if code, _, errOut := run(t, src, "export", "-out", out); code != 1 || !strings.Contains(errOut, "already exists") {
		t.Errorf("export over a file: %d %q", code, errOut)
	}
	x, raw := readExport(t, out)

	// Drafts stay out, and so does what touches them; the withdrawn entry
	// is a tombstone.
	var tomb *store.ExportEntry
	for i, e := range x.Entries {
		if e.Status == store.StatusDraft || e.ID == draft {
			t.Fatalf("draft in the team export: %+v", e)
		}
		if e.ID == withdrawn {
			tomb = &x.Entries[i]
		}
	}
	if tomb == nil || tomb.Status != store.StatusWithdrawn || tomb.Title != "" || tomb.Body != "" || tomb.Detail != nil ||
		tomb.Author == "" || tomb.Created == "" || tomb.SharedAt == nil {
		t.Fatalf("withdrawn tombstone: %+v", tomb)
	}
	for _, text := range []string{draftTitle(t), withdrawnTitle(t), "Cites the draft", "feedfacefeedface", "seed:m2:"} {
		if bytes.Contains(raw, []byte(text)) {
			t.Errorf("the export holds %q", text)
		}
	}
	for _, l := range x.Links {
		if l.FromEntry == draft || l.ToEntry == draft {
			t.Errorf("link to the draft: %+v", l)
		}
	}
	if len(x.Insights) != 1 || len(x.ThreadRevisions) != 1 || len(x.InstallSettings) != 1 || len(x.Links) != 10 || len(x.Threads) != 8 {
		t.Errorf("insights %d, revisions %d, settings %d, links %d, threads %d", len(x.Insights), len(x.ThreadRevisions),
			len(x.InstallSettings), len(x.Links), len(x.Threads))
	}
	if !slices.ContainsFunc(x.Entries, func(e store.ExportEntry) bool { return e.ConfirmedBy != nil }) {
		t.Error("no confirmed decision exported")
	}
	// The round trip below covers true and non-null values too.
	if !slices.ContainsFunc(x.People, func(p store.ExportPerson) bool { return p.Disabled }) ||
		x.Insights[0].Feedback == nil || !x.Insights[0].Dismissed {
		t.Errorf("no disabled person or insight feedback to round-trip: %+v %+v", x.People, x.Insights)
	}
	// Of the two supersessions, only the one by a shared entry is exported.
	if sup := supersessions(x); len(sup) != 1 {
		t.Errorf("supersessions %v", sup)
	} else {
		for from, to := range sup {
			if to < from || to == draft {
				t.Errorf("supersession %d -> %d", from, to)
			}
		}
	}
	assertNoCredentialKeys(t, raw)

	// Import into a new file, then export it again: every field matches.
	dst := filepath.Join(dir, "dst.db")
	code, stdout, errOut = run(t, dst, "import", "-in", out)
	if code != 0 || !strings.Contains(stdout, "must be reissued after migration") || !strings.Contains(stdout, "people 3; entries 58 shared, 0 drafts, 1 withdrawn; threads 8; links 10") {
		t.Fatalf("import: %d %q %q", code, stdout, errOut)
	}
	again := filepath.Join(dir, "again.json")
	if code, _, errOut := run(t, dst, "export", "-out", again); code != 0 {
		t.Fatalf("export again: %q", errOut)
	}
	y, _ := readExport(t, again)
	y.ExportedAt = x.ExportedAt
	if !reflect.DeepEqual(x, y) {
		a, _ := json.MarshalIndent(x, "", " ")
		b, _ := json.MarshalIndent(y, "", " ")
		t.Fatalf("round trip differs:\n%s\n---\n%s", firstDiff(string(a), string(b)), "")
	}
	if _, err := store.VerifyFile(ctx, dst); err != nil {
		t.Fatal(err)
	}

	s, err := store.Open(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if n := scalar[int](t, s, `SELECT COUNT(*) FROM credentials`); n != 0 {
		t.Errorf("%d credentials after import", n)
	}
	// Search works on the imported entries, and finds nothing of the
	// withdrawn one, in the index itself or through Search.
	first := x.Entries[0]
	hits, err := s.Search(ctx, store.SearchQuery{ReaderID: 1, Text: first.Title, Limit: 5})
	if err != nil || len(hits) == 0 || hits[0].ID != first.ID {
		t.Errorf("search for %q: %v %+v", first.Title, err, hits)
	}
	match := store.FTSQuery(withdrawnTitle(t))
	if n := scalar[int](t, s, `SELECT COUNT(*) FROM entries_fts WHERE entries_fts MATCH ? AND rowid = ?`, match, withdrawn); n != 0 {
		t.Error("the withdrawn entry is in the search index")
	}
	hits, err = s.Search(ctx, store.SearchQuery{ReaderID: scalar[int64](t, s, `SELECT author_id FROM entries WHERE id = ?`, withdrawn),
		Text: withdrawnTitle(t), Limit: 50})
	if err != nil || slices.ContainsFunc(hits, func(h store.Hit) bool { return h.ID == withdrawn }) {
		t.Errorf("search finds the withdrawn entry: %v", err)
	}

	// A database with people is refused, and nothing changes.
	if code, _, errOut := run(t, dst, "import", "-in", out); code != 1 || !strings.Contains(errOut, "already has people") {
		t.Errorf("import into a non-empty database: %d %q", code, errOut)
	}
	if n := scalar[int](t, s, `SELECT COUNT(*) FROM people`); n != 3 {
		t.Errorf("%d people after a refused import", n)
	}
}

func firstDiff(a, b string) string {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := range min(len(al), len(bl)) {
		if al[i] != bl[i] {
			return "line " + al[i] + "\n  vs " + bl[i]
		}
	}
	return "lengths differ"
}

// guardKeys are the withdrawal guard's fields (store.ExportEntry): salted
// hashes of an entry's kind and title, not credentials.
var guardKeys = []string{"dedupe_salt", "dedupe_hash", "dedupe_hash_corrected"}

// No key in the export names a credential or its hash; the withdrawal
// guard's fields are allowed by exact name.
func assertNoCredentialKeys(t *testing.T, raw []byte) {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, c := range v {
				if slices.Contains(guardKeys, k) {
					continue
				}
				for _, bad := range []string{"token", "hash", "secret", "code", "password", "session", "salt", "idempotency"} {
					if strings.Contains(strings.ToLower(k), bad) {
						t.Errorf("export key %s.%s", path, k)
					}
				}
				walk(path+"."+k, c)
			}
		case []any:
			for _, c := range v {
				walk(path+"[]", c)
			}
		}
	}
	walk("", v)
}

// Every column of every table is either in the team export or left out on
// purpose (docs/export-format.md lists why), so a new column or table is a
// decision, not an accident.
func TestExportCoversEveryColumn(t *testing.T) {
	src, _, _ := teamDB(t)
	out := filepath.Join(t.TempDir(), "team.json")
	if code, _, errOut := run(t, src, "export", "-out", out); code != 0 {
		t.Fatal(errOut)
	}
	_, raw := readExport(t, out)
	var x map[string]any
	if err := json.Unmarshal(raw, &x); err != nil {
		t.Fatal(err)
	}
	excludedTables := []string{"signins", "credentials", "oauth_clients", "oauth_codes", "digests", "jobs", "llm_usage", "audit", "schema_migrations", "entry_embeddings"}
	excludedColumns := map[string][]string{
		"captures": {"idempotency_key", "raw_text", "result"},
		"threads":  {"refresh_seen"},
		"people":   {"invited_by"},
	}
	renamed := map[string]string{"entries.author_id": "author", "captures.person_id": "author"}
	ctx := context.Background()
	s, err := store.Open(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.DB.Query(`SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name NOT LIKE 'entries_fts%'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	rows.Close()
	for _, table := range tables {
		if slices.Contains(excludedTables, table) {
			continue
		}
		list, ok := x[table].([]any)
		if !ok || len(list) == 0 {
			t.Errorf("table %s is neither exported (with a row to check) nor excluded", table)
			continue
		}
		obj := list[0].(map[string]any)
		cols, err := s.DB.Query(`SELECT name FROM pragma_table_info(?)`, table)
		if err != nil {
			t.Fatal(err)
		}
		for cols.Next() {
			var col string
			if err := cols.Scan(&col); err != nil {
				t.Fatal(err)
			}
			key := col
			if r, ok := renamed[table+"."+col]; ok {
				key = r
			}
			if _, ok := obj[key]; !ok && !slices.Contains(excludedColumns[table], col) {
				t.Errorf("column %s.%s is neither exported nor excluded", table, col)
			}
		}
		cols.Close()
	}
}

// A withdrawn entry stays withdrawn after export and import: a later sync
// from the same chat, through SaveCapture with the conversation key and
// entrycheck.DedupeKey as sync_research calls it, gets the same answer on
// the imported database as on the original. The chat's entries cover a
// shared entry withdrawn, one corrected and then withdrawn (both wordings),
// a draft its author deleted, and one still shared.
func TestWithdrawnStaysWithdrawnAfterImport(t *testing.T) {
	ctx := context.Background()
	src, _, _ := teamDB(t)
	entry := func(kind, title string) store.NewEntry {
		return store.NewEntry{Kind: kind, Evidence: "observation", Title: title, Body: title + ", in detail."}
	}
	sync := func(s *store.Store, key string, share bool, es ...store.NewEntry) []store.SavedEntry {
		t.Helper()
		consent := store.ConsentExplicit
		if !share {
			consent = store.ConsentNone
		}
		res, err := s.SaveCapture(ctx, store.NewCapture{PersonID: 1, Via: "mcp", Source: "claude-chat", Consent: consent,
			Share: share, IdempotencyKey: key, ConversationKey: "chat-guard", Entries: es, DedupeKey: entrycheck.DedupeKey})
		if err != nil {
			t.Fatal(err)
		}
		return res.Entries
	}
	s, err := store.Open(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	saved := sync(s, "first", true, entry("finding", "Shared then withdrawn"), entry("hypothesis", "Corrected then withdrawn"),
		entry("finding", "Still shared"))
	drafted := sync(s, "second", false, entry("question", "Drafted then deleted"))
	corrected := "The corrected wording"
	if _, err := s.CorrectEntry(ctx, store.Correction{PersonID: 1, EntryID: saved[1].ID, Via: "mcp", Title: &corrected}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{saved[0].ID, saved[1].ID, drafted[0].ID} {
		if _, err := s.Withdraw(ctx, 1, id, "mcp"); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()

	dir := t.TempDir()
	out, dst := filepath.Join(dir, "team.json"), filepath.Join(dir, "dst.db")
	if code, _, errOut := run(t, src, "export", "-out", out); code != 0 {
		t.Fatal(errOut)
	}
	_, raw := readExport(t, out)
	for _, text := range []string{"Shared then withdrawn", "Corrected then withdrawn", corrected, "Drafted then deleted"} {
		if bytes.Contains(raw, []byte(text)) {
			t.Fatalf("the export holds withdrawn text %q", text)
		}
	}
	assertNoCredentialKeys(t, raw)
	if code, _, errOut := run(t, dst, "import", "-in", out); code != 0 {
		t.Fatal(errOut)
	}

	later := []store.NewEntry{entry("finding", "Shared then withdrawn"), entry("hypothesis", "Corrected then withdrawn"),
		entry("hypothesis", corrected), entry("question", "Drafted then deleted"), entry("finding", "Still shared"),
		entry("finding", "New in the old chat")}
	resync := func(db string) []store.SavedEntry {
		s, err := store.Open(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		return sync(s, "later", true, later...)
	}
	want, got := resync(src), resync(dst)
	wantIDs := []int64{saved[0].ID, saved[1].ID, saved[1].ID, drafted[0].ID, saved[2].ID}
	for i, id := range wantIDs {
		status := store.StatusWithdrawn
		if i == 4 {
			status = store.StatusShared
		}
		if want[i] != got[i] || !got[i].Duplicate || got[i].ID != id || got[i].Status != status {
			t.Errorf("entry %d (%s): original %+v, imported %+v", i, later[i].Title, want[i], got[i])
		}
	}
	if w, g := want[5], got[5]; w.Duplicate || g.Duplicate || w.Status != g.Status || w.Title != g.Title {
		t.Errorf("new entry: original %+v, imported %+v", w, g)
	}
}

// An admin stays an admin and an unused invitation stays pending (with its
// expiry) through export and import: dropping invite_expires would let an
// expired invitation sign in as a member.
func TestExportKeepsAdminsAndInvitations(t *testing.T) {
	ctx := context.Background()
	src := filepath.Join(t.TempDir(), "src.db")
	s, err := store.Open(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := s.Bootstrap(ctx, "ada", "ada@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Invite(ctx, admin.ID, "bo", "bo@example.com"); err != nil {
		t.Fatal(err)
	}
	want := scalar[string](t, s, `SELECT invite_expires FROM people WHERE name = 'bo'`)
	s.Close()

	out := filepath.Join(t.TempDir(), "team.json")
	if code, _, errOut := run(t, src, "export", "-out", out); code != 0 {
		t.Fatal(errOut)
	}
	dst := filepath.Join(t.TempDir(), "dst.db")
	if code, _, errOut := run(t, dst, "import", "-in", out); code != 0 {
		t.Fatal(errOut)
	}
	d, err := store.Open(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if got := scalar[int](t, d, `SELECT is_admin FROM people WHERE name = 'ada'`); got != 1 {
		t.Errorf("ada is_admin = %d after import", got)
	}
	if got := scalar[int](t, d, `SELECT is_admin FROM people WHERE name = 'bo'`); got != 0 {
		t.Errorf("bo is_admin = %d after import", got)
	}
	if got := scalar[string](t, d, `SELECT COALESCE(invite_expires, '') FROM people WHERE name = 'bo'`); got != want {
		t.Errorf("bo invite_expires = %q after import, want %q", got, want)
	}
}
