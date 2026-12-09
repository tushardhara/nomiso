-- Job place (PRD 7.2, PR 15).
--
-- placed_at is when job place decided where a shared entry belongs: in a
-- thread, or in none (a personal or off-topic entry). NULL means the job has
-- not decided yet, so an entry it left in no thread is not sent to the model
-- again. An entry in a thread with placed_at NULL was put there by a person
-- or the seeder; job place leaves it alone.
ALTER TABLE entries ADD COLUMN placed_at TEXT;
-- The shared entries still waiting for job place (the start-up sweep and
-- `nomisod admin place --all`).
CREATE INDEX entries_unplaced ON entries (id) WHERE status = 'shared' AND thread_id IS NULL AND placed_at IS NULL;
