-- Admins and invitations (open-source PRD section 3, "First-run admin and
-- organization setup").
--
-- is_admin: manages the installation (invite, disable, settings status at
-- /admin), nothing more: an admin cannot change or withdraw anyone else's
-- entries. People who were here before this migration are not admins; grant
-- it on the server with `nomisod admin person admin NAME` (docs/admin.md).
--
-- invite_expires: set while an emailed invitation has not been used; the
-- first sign-in clears it (single use), and a sign-in after it refuses.
-- invited_by: the admin who sent the latest invitation.
--
-- SQLite's ADD COLUMN rules (https://sqlite.org/lang_altertable.html,
-- checked 15 Dec 2026): a NOT NULL column needs a non-NULL default, a
-- REFERENCES column with foreign keys on must default to NULL, and CHECK
-- constraints are tested against existing rows.
ALTER TABLE people ADD COLUMN is_admin INTEGER NOT NULL DEFAULT 0 CHECK (is_admin IN (0, 1));
ALTER TABLE people ADD COLUMN invited_by INTEGER REFERENCES people(id);
ALTER TABLE people ADD COLUMN invite_expires TEXT;
