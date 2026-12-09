-- OAuth refresh-token families (PRD 9.2).
--
-- Every access and refresh token that descends from one authorization code
-- shares a family id. Refresh tokens rotate on every use; the old one is
-- kept, revoked. If a revoked refresh token is presented again, someone
-- holds a copy, so every token in its family is revoked (RFC 9700 4.14.2).
ALTER TABLE credentials ADD COLUMN family TEXT;
CREATE INDEX credentials_family ON credentials (family);
