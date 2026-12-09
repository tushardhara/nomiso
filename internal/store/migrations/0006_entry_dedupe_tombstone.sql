-- Withdrawn stays withdrawn (decided 10 Dec 2026, after the M1 review): an
-- entry withdrawn from a chat is never saved again automatically, even when
-- the assistant's next cumulative sync from that chat sends it again.
--
-- Withdrawal blanks the title (PRD 10.5), so the duplicate check of 0005
-- cannot match a withdrawn entry by its title. An entry saved under a
-- conversation_key therefore gets a tombstone at insert: dedupe_hash is
-- SHA-256 of dedupe_salt (16 random bytes, new for every row) followed by
-- the entry's dedupe key (kind and normalised title, as sync_research
-- builds it). Withdrawal leaves both columns alone. They hold no text, and
-- the per-row salt means two rows with the same title never share a hash;
-- someone holding the database could still test a guessed title against one
-- row.
--
-- Entries saved without a conversation_key, or before this migration, have
-- no tombstone.
ALTER TABLE entries ADD COLUMN dedupe_salt BLOB CHECK (dedupe_salt IS NULL OR length(dedupe_salt) = 16);
ALTER TABLE entries ADD COLUMN dedupe_hash BLOB CHECK (dedupe_hash IS NULL OR length(dedupe_hash) = 32);
