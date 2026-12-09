-- Email sign-in (PRD 9.1).
--
-- browser_hash binds each sign-in to the tab that started it. The tab holds
-- a random token in a cookie; only its sha256 is stored. A link opened in
-- another browser only confirms; the first tab, found by this hash, then
-- finishes by itself.
--
-- decoy marks a sign-in for which no email was sent (unknown or disabled
-- address, or over the hourly limit). It behaves exactly like a real one,
-- so the follow-up pages do not reveal who is registered, but its code and
-- link hashes are random, so it can never complete. Decoys do not count
-- towards the hourly email limit.
ALTER TABLE signins ADD COLUMN browser_hash TEXT;
ALTER TABLE signins ADD COLUMN decoy INTEGER NOT NULL DEFAULT 0 CHECK (decoy IN (0, 1));
CREATE INDEX signins_browser ON signins (browser_hash, created);
CREATE INDEX signins_created ON signins (created);
