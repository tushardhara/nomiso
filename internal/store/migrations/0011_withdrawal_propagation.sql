-- Withdrawal propagation (PRD 10.5, PR 23).
--
-- Withdrawal blanks an entry's title, body and detail, and the update
-- trigger of 0001 issues the FTS5 'delete' for the old text. By default
-- FTS5 then only adds delete-keys: "old full-text index entries remain in
-- the database file until they are eventually removed by merge operations",
-- so a withdrawn entry's words stayed readable in entries_fts_data. With the
-- persistent secure-delete option set, "full-text entries are actually
-- removed from the database when existing FTS5 table rows are updated or
-- deleted" (https://sqlite.org/fts5.html, section "The 'secure-delete'
-- Configuration Option", checked 10 Dec 2026; needs SQLite 3.42.0, and the
-- bundled modernc.org/sqlite v1.64.0 is 3.54.1). Once set, FTS5 older than
-- 3.42.0 can no longer read or write the table.
INSERT INTO entries_fts (entries_fts, rank) VALUES ('secure-delete', 1);

-- Rebuild the index from the entries table once, which drops the words of
-- entries withdrawn before this migration.
INSERT INTO entries_fts (entries_fts) VALUES ('rebuild');

-- Then a Go step in the same transaction (store.backfillWithdrawals) takes
-- every entry withdrawn before this migration out of links, insights,
-- understandings, revisions and digests, as a withdrawal now does.
