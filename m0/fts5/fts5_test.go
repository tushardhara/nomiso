// Package fts5 proves that modernc.org/sqlite ships with FTS5 compiled in.
//
// M0 throwaway: never imported by cmd/ or internal/. See docs/archive/M0-notes.md.
package fts5

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

func TestFTS5Available(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()

	var enabled int
	if err := db.QueryRow(`SELECT sqlite_compileoption_used('ENABLE_FTS5')`).Scan(&enabled); err != nil {
		t.Fatalf("compile option query: %v", err)
	}
	if enabled != 1 {
		t.Fatalf("sqlite_compileoption_used('ENABLE_FTS5') = %d, want 1", enabled)
	}

	// Same shape as the PRD section 6 external-content table, minus the content link.
	stmts := []string{
		`CREATE VIRTUAL TABLE entries_fts USING fts5(title, body, detail)`,
		`INSERT INTO entries_fts(rowid, title, body, detail) VALUES
			(1, 'Onboarding drop-off', 'Users leave at the pricing step', ''),
			(2, 'Pricing test', 'Annual plan discount lifts conversion', 'n=40'),
			(3, 'Latency budget', 'p95 under 300 ms after cache', '')`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("exec %q: %v", s, err)
		}
	}

	rows, err := db.Query(`SELECT rowid FROM entries_fts WHERE entries_fts MATCH ? ORDER BY bm25(entries_fts)`, "pricing")
	if err != nil {
		t.Fatalf("match: %v", err)
	}
	defer rows.Close()
	var got []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan: %v", err)
		}
		got = append(got, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("MATCH 'pricing' returned rowids %v, want 2 rows (1 and 2)", got)
	}
	seen := map[int]bool{got[0]: true, got[1]: true}
	if !seen[1] || !seen[2] {
		t.Fatalf("MATCH 'pricing' returned rowids %v, want 1 and 2", got)
	}
}
