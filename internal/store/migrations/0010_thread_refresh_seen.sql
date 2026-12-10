-- Job refresh (PRD 7.2, PR 18).
--
-- refresh_seen is what a thread's understanding covers: a JSON object from
-- entry id (as a string) to a digest of that entry as the refresh read it
-- (store.RefreshEntry.Digest: SHA-256 of its fields, cut to 128 bits). NULL
-- until the first refresh. It is how refresh tells "entries since the last
-- refresh" for a thread of 60 or more entries (PRD 7.2: the previous
-- understanding plus those entries), new ones and corrected ones alike,
-- since entries carry no change time; and whether a stale thread changed
-- at all since its understanding was written.
--
-- No text: a digest only. A withdrawn entry's digest stays until the
-- thread's next refresh writes the object again without it.
ALTER TABLE threads ADD COLUMN refresh_seen TEXT
  CHECK (refresh_seen IS NULL OR (json_valid(refresh_seen) AND json_type(refresh_seen) = 'object'));
