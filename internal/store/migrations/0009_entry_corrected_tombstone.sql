-- correct_entry (PR 16, PRD section 8) can change an entry's kind and title,
-- which are what sync_research's duplicate check and the tombstone of 0006
-- match on.
--
-- The chat that saved an entry still holds its first wording, and an
-- assistant that corrected it may send the corrected wording later. Withdrawn
-- stays withdrawn (decided 10 Dec 2026) must hold for both, so a correction
-- keeps dedupe_hash (the first wording) and stores the corrected wording
-- here: SHA-256 of the row's own dedupe_salt followed by the dedupe key of
-- the latest kind and title. NULL until a correction changes them, and set
-- back to NULL by one that restores the first wording. No text, as in 0006.
-- An entry with no dedupe_salt (saved without a conversation_key) never gets
-- one.
ALTER TABLE entries ADD COLUMN dedupe_hash_corrected BLOB
  CHECK (dedupe_hash_corrected IS NULL OR (length(dedupe_hash_corrected) = 32 AND dedupe_salt IS NOT NULL));
