-- Telling a retry from a replay (PRD 9.2).
--
-- credentials.rotated_at is when a refresh token was swapped for a new pair.
-- The same client presenting it again within 60 seconds of that (two
-- parallel refreshes, or a retry after a lost response) gets invalid_grant
-- and its family stays live. Later, or from another client, it is a reuse
-- and the family is revoked (RFC 9700 4.14.2). NULL for a token that was
-- never rotated, including one revoked with its family.
ALTER TABLE credentials ADD COLUMN rotated_at TEXT;

-- An authorization code is no longer deleted when it is used: it is marked,
-- with the family of the tokens issued from it, and kept until retention
-- removes it a day after it expires. A second use is refused and revokes
-- that family (RFC 6749 4.1.2: the server "SHOULD revoke (when possible) all
-- tokens previously issued based on that authorization code").
ALTER TABLE oauth_codes ADD COLUMN used_at TEXT;   -- NULL until the code is exchanged
ALTER TABLE oauth_codes ADD COLUMN family TEXT;    -- credentials.family of the tokens issued from it
ALTER TABLE oauth_codes ADD COLUMN reused INTEGER NOT NULL DEFAULT 0 CHECK (reused IN (0, 1));
