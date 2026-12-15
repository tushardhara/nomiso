#!/usr/bin/env bash
# Backup round trip (PR 12, docs/BACKUP.md): back up a seeded nomisod database
# with Litestream to a local file replica, restore it to a new path, and check
# the restored copy. Then start the service on an empty directory, as on a
# fresh server, and check it comes up with the data. Dummy data only. Nothing
# leaves this machine.
#
# Needs litestream (https://litestream.io/install/), sqlite3 with FTS5, go and
# curl. Run from anywhere:  make backup-test   (or scripts/backup-roundtrip.sh)
# BACKUP_TEST_PORT picks the local port for nomisod (default 18087).
# KEEP=1 keeps the temporary directory for a look afterwards.
#
# It runs Litestream the way docs/BACKUP.md runs it on the server:
#   litestream replicate -config FILE -restore-if-db-not-exists -exec "nomisod ..."
# with deploy/litestream/litestream.yml's global settings and a file replica
# (https://litestream.io/guides/file/, checked 10 Dec 2026) in place of R2.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
config="$root/deploy/litestream/litestream.yml"
port=${BACKUP_TEST_PORT:-18087}

say() { printf '%s\n' "$*"; }
fail() { printf 'backup-test: FAIL: %s\n' "$*" >&2; exit 1; }

command -v litestream >/dev/null ||
	fail "litestream not found. On a Mac: brew install benbjohnson/litestream/litestream (https://litestream.io/install/mac/)"
for tool in sqlite3 go curl; do
	command -v "$tool" >/dev/null || fail "$tool not found"
done
sqlite3 -bail :memory: 'CREATE VIRTUAL TABLE t USING fts5(x);' >/dev/null 2>&1 ||
	fail "this sqlite3 has no FTS5"
if curl -fsS "http://127.0.0.1:$port/healthz" >/dev/null 2>&1; then
	fail "something already answers on port $port; set BACKUP_TEST_PORT"
fi

tmp=$(mktemp -d "${TMPDIR:-/tmp}/nomiso-backup.XXXXXX")
ls_pid=""
cleanup() {
	if [ -n "$ls_pid" ] && kill -0 "$ls_pid" 2>/dev/null; then
		kill -TERM "$ls_pid" 2>/dev/null || true
		wait "$ls_pid" 2>/dev/null || true
	fi
	if [ "${KEEP:-}" = 1 ]; then
		say "kept $tmp"
	else
		rm -rf "$tmp"
	fi
}
trap cleanup EXIT

db="$tmp/live/nomiso.db"
replica="$tmp/replica"
restored="$tmp/restored/nomiso.db"
fresh="$tmp/fresh/nomiso.db"
mkdir -p "$tmp/live" "$tmp/restored" "$tmp/fresh"
nomisod="$tmp/nomisod"

# sql DB STATEMENTS: run SQL, stop at the first error, wait on a busy writer.
sql() { sqlite3 -bail -cmd '.timeout 5000' "$1" "$2"; }

# test_config DB: the production file's global settings (everything before
# dbs:) and one database entry with a file replica instead of R2.
test_config() {
	sed '/^dbs:/,$d' "$config"
	cat <<EOF
dbs:
  - path: $1
    replica:
      type: file
      path: $replica
EOF
}

# start_service CONFIG DB LOG: the server's start command, with nomisod on a
# local port. Waits for /healthz.
start_service() {
	env -u NOMISO_MAIL_PROVIDER -u RESEND_API_KEY -u NOMISO_MAIL_FROM -u NOMISO_DEV_MAILDIR -u NOMISO_BACKUP_HEARTBEAT_URL \
		litestream replicate -config "$1" -restore-if-db-not-exists \
		-exec "\"$nomisod\" -listen 127.0.0.1:$port -db \"$2\"" >"$3" 2>&1 &
	ls_pid=$!
	for _ in $(seq 1 50); do
		curl -fsS "http://127.0.0.1:$port/healthz" >/dev/null 2>&1 && return 0
		kill -0 "$ls_pid" 2>/dev/null || break
		sleep 0.2
	done
	cat "$3" >&2
	fail "nomisod did not answer /healthz"
}

# stop_service LOG: SIGTERM to litestream, as a service manager sends it.
# Litestream passes it to nomisod, waits for it, then syncs one last time.
stop_service() {
	local status=0
	kill -TERM "$ls_pid"
	wait "$ls_pid" || status=$?
	ls_pid=""
	[ "$status" = 0 ] || { cat "$1" >&2; fail "litestream exited with status $status"; }
	grep -q "nomisod stopped" "$1" || { cat "$1" >&2; fail "nomisod did not shut down cleanly"; }
	grep -q "litestream shut down" "$1" || { cat "$1" >&2; fail "litestream did not shut down cleanly"; }
}

say "== 1. the production config validates"
# Placeholder values only. Litestream only warns about an unknown key, so a
# warning fails here as well (the same check as deploy/litestream/config_test.go).
out=$(env -i PATH="$PATH" NOMISO_DB=/var/lib/nomiso/nomiso.db R2_BUCKET=example \
	R2_ENDPOINT=example.r2.cloudflarestorage.com R2_ACCESS_KEY_ID=example \
	R2_SECRET_ACCESS_KEY=example litestream databases -config "$config" 2>&1) ||
	fail "litestream rejected $config: $out"
case $out in *"unrecognized or duplicate key"*) fail "litestream warned about $config: $out" ;; esac
say "$out"

say "== 2. build nomisod and seed a database before replication starts"
(cd "$root" && go build -o "$nomisod" ./cmd/nomisod)
"$nomisod" admin -db "$db" person add ada ada@example.com
"$nomisod" admin -db "$db" person add bo bo@example.com
# Entries have no admin command yet, so they go in with SQL, as the store's
# own tests do. The FTS triggers index them.
sql "$db" "PRAGMA foreign_keys = ON;
INSERT INTO captures (person_id, source, consent, idempotency_key, created)
  VALUES ((SELECT id FROM people WHERE name = 'ada'), 'cli', 'explicit', 'backup-test-1', '2026-12-10T09:00:00.000Z');
INSERT INTO entries (capture_id, author_id, kind, evidence, title, body, status, created, shared_at)
  VALUES (last_insert_rowid(), (SELECT id FROM people WHERE name = 'ada'), 'finding', 'observation',
          'Onboarding drop-off', 'Dummy entry: most test users stopped at the second screen.', 'shared',
          '2026-12-10T09:00:00.000Z', '2026-12-10T09:00:00.000Z');"
test_config "$db" >"$tmp/litestream.yml"

say "== 3. start nomisod under litestream replicate -exec"
start_service "$tmp/litestream.yml" "$db" "$tmp/replicate.log"
say "nomisod answers /healthz"

say "== 4. write while replicating, then restore a copy while it still runs"
"$nomisod" admin -db "$db" person add cy cy@example.com
sql "$db" "PRAGMA foreign_keys = ON;
INSERT INTO captures (person_id, source, consent, idempotency_key, created)
  VALUES ((SELECT id FROM people WHERE name = 'bo'), 'cli', 'explicit', 'backup-test-2', '2026-12-10T09:05:00.000Z');
INSERT INTO entries (capture_id, author_id, kind, evidence, title, body, status, created, shared_at)
  VALUES (last_insert_rowid(), (SELECT id FROM people WHERE name = 'bo'), 'question', 'ai_suggestion',
          'Zebra pricing tier', 'Dummy entry: would a zebra tier confuse anyone?', 'shared',
          '2026-12-10T09:05:00.000Z', '2026-12-10T09:05:00.000Z');
UPDATE entries SET title = 'Onboarding drop-off at screen two' WHERE title = 'Onboarding drop-off';"
mid="$tmp/mid/nomiso.db"
got=""
for _ in $(seq 1 30); do
	rm -rf "$tmp/mid" && mkdir -p "$tmp/mid"
	if litestream restore -config "$tmp/litestream.yml" -o "$mid" "$db" >/dev/null 2>&1 &&
		[ "$(sqlite3 "$mid" "SELECT count(*) FROM people WHERE name = 'cy'")" = 1 ]; then
		got=1
		break
	fi
	sleep 0.5
done
[ -n "$got" ] || fail "a write made while replicating did not reach the replica within 15 s"
say "a person added while running is in a copy restored while running"

say "== 5. one last write, then stop the service"
"$nomisod" admin -db "$db" person add di di@example.com
stop_service "$tmp/replicate.log"
say "litestream passed SIGTERM to nomisod; both stopped cleanly"

say "== 6. restore to a new path, timed, with Litestream's own integrity check"
TIMEFORMAT='restore took %R s'
time litestream restore -config "$tmp/litestream.yml" -integrity-check full -o "$restored" "$db" >"$tmp/restore.log" 2>&1 ||
	{ cat "$tmp/restore.log" >&2; fail "restore failed"; }
[ -s "$restored" ] || fail "restore wrote no file"
grep -q "post-restore integrity check passed" "$tmp/restore.log" ||
	{ cat "$tmp/restore.log" >&2; fail "litestream did not report its integrity check"; }
say "litestream: post-restore integrity check passed"

say "== 7. check the restored copy"
[ "$(sqlite3 "$restored" 'PRAGMA integrity_check;')" = ok ] || fail "PRAGMA integrity_check is not ok"
say "PRAGMA integrity_check: ok"
[ -z "$(sqlite3 "$restored" 'PRAGMA foreign_key_check;')" ] || fail "PRAGMA foreign_key_check found rows"
say "PRAGMA foreign_key_check: no rows"
sql "$restored" "INSERT INTO entries_fts (entries_fts, rank) VALUES ('integrity-check', 1);" ||
	fail "FTS integrity-check failed"
say "entries_fts integrity-check: ok"
# The stopped source and the restored copy hold the same rows.
sqlite3 "$db" .dump >"$tmp/live.sql"
sqlite3 "$restored" .dump >"$tmp/restored.sql"
cmp -s "$tmp/live.sql" "$tmp/restored.sql" || {
	diff "$tmp/live.sql" "$tmp/restored.sql" | head -20 >&2
	fail "the restored copy differs from the source"
}
say "the restored copy dumps identically to the source ($(wc -l <"$tmp/live.sql" | tr -d ' ') lines)"
[ -n "$(sqlite3 "$restored" "SELECT rowid FROM entries_fts WHERE entries_fts MATCH 'zebra'")" ] ||
	fail "full-text search finds no entry written while replicating"
[ -n "$(sqlite3 "$restored" "SELECT rowid FROM entries_fts WHERE entries_fts MATCH '\"screen two\"'")" ] ||
	fail "full-text search misses an entry updated while replicating"
say "full-text search finds the entries written and updated while replicating"
list=$("$nomisod" admin -db "$restored" person list)
say "$list"
for name in ada bo cy di; do
	printf '%s\n' "$list" | grep -q "^$name " || fail "person $name missing after restore"
done
say "nomisod admin lists all four people, including the one added just before shutdown"

say "== 8. a second restore leaves an existing database alone"
before=$(cksum <"$restored")
litestream restore -config "$tmp/litestream.yml" -if-db-not-exists -o "$restored" "$db" >/dev/null 2>&1 ||
	fail "restore -if-db-not-exists did not exit 0 on an existing database"
[ "$(cksum <"$restored")" = "$before" ] || fail "restore -if-db-not-exists changed the database"
say "restore -if-db-not-exists exits 0 and changes nothing"

say "== 9. a fresh server: the start command on an empty directory restores first"
# The old service is stopped, so only one Litestream writes to the replica.
test_config "$fresh" >"$tmp/fresh.yml"
start_service "$tmp/fresh.yml" "$fresh" "$tmp/fresh.log"
grep -q '"restore completed"' "$tmp/fresh.log" || { cat "$tmp/fresh.log" >&2; fail "the start command did not restore"; }
list=$("$nomisod" admin -db "$fresh" person list)
stop_service "$tmp/fresh.log"
for name in ada bo cy di; do
	printf '%s\n' "$list" | grep -q "^$name " || fail "person $name missing on the fresh server"
done
say "Litestream restored before starting nomisod; all four people are there"

say "backup-test: PASS (litestream $(litestream version), $(du -h "$restored" | cut -f1 | tr -d ' ') database)"
