-- M1 schema (PRD v0.3 section 6). Tables for M2 and M3 (threads,
-- thread_revisions, links, insights) come in their own migrations.
--
-- Times are TEXT in UTC, fixed width: 2006-01-02T15:04:05.000Z (store.TimeLayout),
-- so they sort as strings.
--
-- entries.thread_id is not here: M2 adds it with
--   ALTER TABLE entries ADD COLUMN thread_id INTEGER REFERENCES threads(id);
-- which SQLite allows because the new column defaults to NULL.

CREATE TABLE people (
  id INTEGER PRIMARY KEY,
  name TEXT UNIQUE NOT NULL CHECK (length(name) BETWEEN 1 AND 32),
  email TEXT UNIQUE NOT NULL,             -- sign-in address (PRD 9.1); no password or passphrase
  disabled INTEGER NOT NULL DEFAULT 0 CHECK (disabled IN (0, 1)),   -- set by `nomisod admin person disable`
  last_seen TEXT,
  created TEXT NOT NULL
);

CREATE TABLE signins (                    -- pending email sign-ins (PRD 9.1)
  id INTEGER PRIMARY KEY,
  email TEXT NOT NULL,
  link_hash TEXT UNIQUE NOT NULL,         -- sha256 of the link token; the plain link is never stored
  code_hash TEXT NOT NULL,                -- sha256 of the 6-digit code; the plain code is never stored
  oauth_request TEXT,                     -- the OAuth authorize request this sign-in belongs to (JSON), if any
  attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),   -- wrong codes; after 5 the request is dead
  state TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'confirmed', 'used', 'dead')),
  expires TEXT NOT NULL,
  created TEXT NOT NULL
);
CREATE INDEX signins_email_created ON signins (email, created);

CREATE TABLE credentials (                -- CLI tokens, OAuth access and refresh tokens, web sessions
  id INTEGER PRIMARY KEY,
  person_id INTEGER NOT NULL REFERENCES people(id),
  kind TEXT NOT NULL CHECK (kind IN ('cli', 'oauth_access', 'oauth_refresh', 'web_session')),
  token_hash TEXT UNIQUE NOT NULL,        -- sha256 of a 256-bit random token; the plain token is never stored
  client_id TEXT,
  scope TEXT NOT NULL,
  resource TEXT,                          -- audience (RFC 8707), checked on every call
  expires TEXT,
  revoked INTEGER NOT NULL DEFAULT 0 CHECK (revoked IN (0, 1)),
  last_used TEXT,
  created TEXT NOT NULL
);
CREATE INDEX credentials_person ON credentials (person_id);

CREATE TABLE oauth_clients (
  client_id TEXT PRIMARY KEY,             -- a DCR id, or a CIMD client's metadata document URL
  name TEXT,
  redirect_uris TEXT NOT NULL,            -- JSON array; allowlisted URIs only (PRD 9.2)
  created TEXT NOT NULL
);

CREATE TABLE oauth_codes (
  code_hash TEXT PRIMARY KEY,
  client_id TEXT NOT NULL REFERENCES oauth_clients(client_id),
  person_id INTEGER NOT NULL REFERENCES people(id),
  code_challenge TEXT NOT NULL,
  redirect_uri TEXT NOT NULL,
  scope TEXT NOT NULL,
  resource TEXT NOT NULL,
  expires TEXT NOT NULL
);

CREATE TABLE captures (                   -- one row per capture event: a sync, a paste, a hook chunk
  id INTEGER PRIMARY KEY,
  person_id INTEGER NOT NULL REFERENCES people(id),
  source TEXT NOT NULL CHECK (source IN ('claude-chat', 'chatgpt', 'claude-code', 'codex', 'web-paste', 'cli')),
  source_ref TEXT,                        -- chat title, or repo + session id
  consent TEXT NOT NULL CHECK (consent IN ('explicit', 'standing', 'none')),
  idempotency_key TEXT UNIQUE NOT NULL,
  raw_text TEXT,                          -- pasted chats only; deleted after extraction
  created TEXT NOT NULL
);

CREATE TABLE entries (
  id INTEGER PRIMARY KEY,
  capture_id INTEGER NOT NULL REFERENCES captures(id),
  author_id INTEGER NOT NULL REFERENCES people(id),
  kind TEXT NOT NULL CHECK (kind IN ('finding', 'hypothesis', 'experiment', 'decision', 'question')),
  evidence TEXT NOT NULL CHECK (evidence IN ('ai_suggestion', 'external_claim', 'observation', 'tested')),
  title TEXT NOT NULL CHECK (length(title) <= 140),
  body TEXT NOT NULL CHECK (length(body) <= 1500),
  detail TEXT CHECK (detail IS NULL OR length(detail) <= 8000),
  status TEXT NOT NULL CHECK (status IN ('draft', 'shared', 'withdrawn')),
  confirmed_by INTEGER REFERENCES people(id),   -- decisions: set only by a human action
  resolved INTEGER NOT NULL DEFAULT 0 CHECK (resolved IN (0, 1)),   -- questions
  superseded_by INTEGER REFERENCES entries(id),
  created TEXT NOT NULL,
  shared_at TEXT,
  -- A live entry has a title and a body; a withdrawn one is blanked (PRD 10.5).
  CHECK (status = 'withdrawn' OR (length(title) > 0 AND length(body) > 0))
);
CREATE INDEX entries_author ON entries (author_id, created);
CREATE INDEX entries_status_shared ON entries (status, shared_at);
CREATE INDEX entries_capture ON entries (capture_id);

-- External-content FTS5 index over entries, kept in step by triggers as in
-- https://sqlite.org/fts5.html ("External Content Tables"). Withdrawal blanks
-- the text, so the update trigger also removes it from the index.
CREATE VIRTUAL TABLE entries_fts USING fts5(title, body, detail, content='entries', content_rowid='id');

CREATE TRIGGER entries_fts_ai AFTER INSERT ON entries BEGIN
  INSERT INTO entries_fts (rowid, title, body, detail) VALUES (new.id, new.title, new.body, new.detail);
END;
CREATE TRIGGER entries_fts_ad AFTER DELETE ON entries BEGIN
  INSERT INTO entries_fts (entries_fts, rowid, title, body, detail) VALUES ('delete', old.id, old.title, old.body, old.detail);
END;
CREATE TRIGGER entries_fts_au AFTER UPDATE OF title, body, detail ON entries BEGIN
  INSERT INTO entries_fts (entries_fts, rowid, title, body, detail) VALUES ('delete', old.id, old.title, old.body, old.detail);
  INSERT INTO entries_fts (rowid, title, body, detail) VALUES (new.id, new.title, new.body, new.detail);
END;

CREATE TABLE digests (
  id INTEGER PRIMARY KEY,
  kind TEXT NOT NULL CHECK (kind IN ('daily', 'meeting')),
  period_start TEXT NOT NULL,
  period_end TEXT NOT NULL,
  body_md TEXT NOT NULL,
  entry_ids TEXT NOT NULL,                -- JSON array
  synthesis TEXT NOT NULL CHECK (synthesis IN ('llm', 'template')),
  corrected INTEGER NOT NULL DEFAULT 0 CHECK (corrected IN (0, 1)),
  delivered_at TEXT,
  created TEXT NOT NULL,
  UNIQUE (kind, period_end)
);

CREATE TABLE jobs (                       -- durable background queue
  id INTEGER PRIMARY KEY,
  kind TEXT NOT NULL,
  payload TEXT NOT NULL,                  -- JSON
  state TEXT NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'running', 'done', 'failed')),
  attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  run_after TEXT NOT NULL,
  last_error TEXT,
  created TEXT NOT NULL
);
CREATE INDEX jobs_ready ON jobs (state, run_after);

CREATE TABLE llm_usage (
  id INTEGER PRIMARY KEY,
  job_kind TEXT NOT NULL,
  model TEXT NOT NULL,
  in_tokens INTEGER NOT NULL CHECK (in_tokens >= 0),
  out_tokens INTEGER NOT NULL CHECK (out_tokens >= 0),
  created TEXT NOT NULL
);
CREATE INDEX llm_usage_created ON llm_usage (created);

CREATE TABLE audit (
  id INTEGER PRIMARY KEY,
  person_id INTEGER,                      -- NULL for the server itself (jobs, admin)
  via TEXT NOT NULL CHECK (via IN ('mcp', 'cli', 'web', 'job', 'admin')),
  action TEXT NOT NULL,
  target TEXT NOT NULL,
  created TEXT NOT NULL
);
CREATE INDEX audit_created ON audit (created);
