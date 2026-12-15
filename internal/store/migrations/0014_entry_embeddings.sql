-- Entry embeddings for hybrid retrieval (open-source PRD section 5,
-- "Provider interfaces": record model identifier, dimension/version and
-- content fingerprint; re-embed when version/content changes; no vector
-- service, BLOBs compared by exact scan in Go).
--
-- Only shared entries get a row (job embed reads shared entries only; a
-- draft is never sent to an embedding provider). Withdrawal deletes the row
-- in its own transaction (store.Withdraw). A correction that changes the
-- title or body deletes it through the trigger below, so job embed embeds
-- the new text; fingerprint (sha256 of store.EmbedText) lets a write check
-- that the text it embedded is still the entry's text. A superseded entry
-- keeps its row: it stays in search as history.
--
-- vec is dim float32 values, little-endian, scaled to unit length.
-- ON DELETE CASCADE: a vector never blocks deleting an entry (retention).
CREATE TABLE entry_embeddings (
  entry_id INTEGER PRIMARY KEY REFERENCES entries(id) ON DELETE CASCADE,
  model TEXT NOT NULL CHECK (length(model) BETWEEN 1 AND 200),
  dim INTEGER NOT NULL CHECK (dim > 0),
  version INTEGER NOT NULL CHECK (version >= 1),
  fingerprint TEXT NOT NULL CHECK (length(fingerprint) = 64),
  vec BLOB NOT NULL CHECK (length(vec) = 4 * dim),
  created TEXT NOT NULL
);
CREATE INDEX entry_embeddings_model ON entry_embeddings (model, version, dim);

CREATE TRIGGER entry_embeddings_text AFTER UPDATE OF title, body ON entries
  WHEN old.title IS NOT new.title OR old.body IS NOT new.body
BEGIN
  DELETE FROM entry_embeddings WHERE entry_id = new.id;
END;
