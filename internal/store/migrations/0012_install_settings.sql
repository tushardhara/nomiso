-- Install settings (open-source PRD section 3).
--
-- A small key/value table for settings an installation keeps in its own
-- database. Its first row is the upgrade marker: a database that already had
-- people before organization profiles existed was the Playable founding
-- team's, so it keeps the Playable profile (its texts and India time) after
-- the upgrade with no change to its environment. The marker is written by the
-- migration's Go hook (store.go), with the store's clock. NOMISO_PROFILE, when
-- set, overrides it.
CREATE TABLE install_settings (
  key    TEXT PRIMARY KEY,
  value  TEXT NOT NULL,
  note   TEXT NOT NULL,   -- why it was set, for `nomisod admin config`
  set_at TEXT NOT NULL
);
