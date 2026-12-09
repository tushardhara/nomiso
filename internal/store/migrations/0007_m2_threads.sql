-- M2: threads, their history, links between entries, and insights (PRD v0.3
-- section 6 and 7). Same style as 0001: CHECKs for every enumerated value
-- and the lengths the store relies on, an index for each lookup.

CREATE TABLE threads (
  id INTEGER PRIMARY KEY,
  title TEXT NOT NULL CHECK (length(title) BETWEEN 1 AND 140),
  objective TEXT NOT NULL CHECK (length(objective) BETWEEN 1 AND 1500),
  state TEXT NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'blocked', 'resolved', 'dormant')),
  understanding_md TEXT NOT NULL DEFAULT '',   -- current understanding; every claim cites entry ids
  stale INTEGER NOT NULL DEFAULT 0 CHECK (stale IN (0, 1)),   -- needs a refresh
  last_activity TEXT NOT NULL,            -- when a shared entry last joined it
  created TEXT NOT NULL
);
CREATE INDEX threads_state ON threads (state, last_activity);
-- get_thread takes an id or a title (PRD section 8), so a title names one
-- thread, whatever its case.
CREATE UNIQUE INDEX threads_title ON threads (title COLLATE NOCASE);

-- Old understandings (PRD 7.2 refresh: "saves the old text to
-- thread_revisions, writes the new one"). rev counts from 1 per thread.
CREATE TABLE thread_revisions (
  thread_id INTEGER NOT NULL REFERENCES threads(id),
  rev INTEGER NOT NULL CHECK (rev >= 1),
  understanding_md TEXT NOT NULL,
  created TEXT NOT NULL,                  -- when this text was replaced
  PRIMARY KEY (thread_id, rev)
);

-- SQLite allows ADD COLUMN with a REFERENCES clause while foreign keys are
-- on because the column's default is NULL
-- (https://sqlite.org/lang_altertable.html, checked 10 Dec 2026). Existing
-- entries are in no thread until job place (PR 15) puts them in one. The
-- FTS triggers fire on title, body and detail only, so placing an entry
-- leaves the search index alone.
ALTER TABLE entries ADD COLUMN thread_id INTEGER REFERENCES threads(id);
CREATE INDEX entries_thread ON entries (thread_id) WHERE thread_id IS NOT NULL;

CREATE TABLE links (
  id INTEGER PRIMARY KEY,
  from_entry INTEGER NOT NULL REFERENCES entries(id),
  to_entry INTEGER NOT NULL REFERENCES entries(id),
  relation TEXT NOT NULL CHECK (relation IN ('supports', 'contradicts', 'duplicates', 'supersedes', 'related')),
  origin TEXT NOT NULL CHECK (origin IN ('human', 'ai')),
  -- Transitions (proposed to confirmed or dismissed, confirmed to dismissed)
  -- are enforced by the store, not here: withdrawal (PR 23) dismisses
  -- confirmed links too.
  state TEXT NOT NULL DEFAULT 'proposed' CHECK (state IN ('proposed', 'confirmed', 'dismissed')),
  note TEXT CHECK (note IS NULL OR length(note) <= 300),   -- one line
  created TEXT NOT NULL,
  UNIQUE (from_entry, to_entry, relation),
  CHECK (from_entry != to_entry)
);
-- UNIQUE above indexes from_entry; this one finds links into an entry.
CREATE INDEX links_to ON links (to_entry);

-- Cross-person observations from job review (PRD 7.2). entry_ids and
-- thread_ids are JSON arrays of ids (JSON functions are built into SQLite
-- since 3.38.0: https://sqlite.org/json1.html, checked 10 Dec 2026).
CREATE TABLE insights (
  id INTEGER PRIMARY KEY,
  kind TEXT NOT NULL CHECK (kind IN ('overlap', 'conflict', 'gap', 'discuss')),
  body TEXT NOT NULL CHECK (length(body) BETWEEN 1 AND 1500),
  entry_ids TEXT NOT NULL CHECK (json_valid(entry_ids) AND json_type(entry_ids) = 'array'),
  thread_ids TEXT NOT NULL CHECK (json_valid(thread_ids) AND json_type(thread_ids) = 'array'),
  feedback TEXT CHECK (feedback IN ('useful', 'not_useful')),
  dismissed INTEGER NOT NULL DEFAULT 0 CHECK (dismissed IN (0, 1)),
  created TEXT NOT NULL
);
CREATE INDEX insights_open ON insights (dismissed, created);
