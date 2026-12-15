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

// No key in the export names a credential or its hash.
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
	excludedTables := []string{"signins", "credentials", "oauth_clients", "oauth_codes", "digests", "jobs", "llm_usage", "audit", "schema_migrations"}
	excludedColumns := map[string][]string{
		"captures": {"idempotency_key", "raw_text", "result"},
		"entries":  {"dedupe_salt", "dedupe_hash", "dedupe_hash_corrected"},
		"threads":  {"refresh_seen"},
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
