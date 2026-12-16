# Continuous backup with Litestream and R2

Litestream copies each change to the Nōmiso database to Cloudflare R2, about once a second. It is optional. The default backup is a local copy made by `nomisod admin backup` on a schedule, and it needs no cloud account ([backup-restore.md](backup-restore.md)). The `deploy/nomisod` kit ([DEPLOY.md](DEPLOY.md)) runs Litestream.

## When to use it

| | Local backup | Litestream to R2 |
|---|---|---|
| Needs | Nothing extra | An R2 bucket and two tokens |
| Copies | On your schedule, such as nightly or hourly | About once a second |
| Lost if the server and its disk are lost | Everything since the last backup you copied elsewhere | About the last second of writes |
| Earlier points | The backup files you keep | Any time in the last 30 days |
| Off the server | Only if you copy the files elsewhere | Yes, in R2 |

Use Litestream when you want each write copied off the server within about a second, and any point in the last 30 days within reach. The local backup is enough when losing the writes since the last scheduled copy is acceptable.

You can run both. A local restore replaces the file Litestream watches, so stop the whole service first ([backup-restore.md](backup-restore.md#litestream-and-s3-compatible-storage-optional)).

## Status

- Checked locally with `make backup-test`, on a file replica in place of R2 ([What has been tested](#what-has-been-tested)).
- Nothing here has run against R2 in this repository's tests.
- No timed restore drill is recorded yet.

This repo is public, so this file uses placeholders only: `<ACCOUNT_ID>`, `<BUCKET>`, `example.com`. Real values go into the server's environment and nowhere else.

## What the PRD asks for

PRD sections 10.6 and 11.5 ask for three things. This is how the setup meets them:

| Requirement | How |
|---|---|
| Litestream copies the SQLite file to Cloudflare R2 all the time | [`deploy/litestream/litestream.yml`](../deploy/litestream/litestream.yml), one R2 replica |
| Backups are kept 30 days | `snapshot.retention: 720h`. An R2 lifecycle rule on the same prefix catches files R2 says it deleted but kept (step 3) |
| A restore into a fresh server is performed and timed | [The restore drill](#restore-drill-into-a-fresh-server) below. Not performed yet |

## How it works

- Litestream watches the database's write-ahead log (WAL, where SQLite writes each change first) and copies each change to the bucket about once a second.
- Once a day it uploads a full snapshot.
- It deletes snapshots older than 30 days, together with the change files that belong to them.
- Replication runs behind the writes. If the server dies suddenly, about the last second of writes can be lost. On a clean stop, Litestream syncs everything that is left before it exits ([tips](https://litestream.io/tips/)).

### How nomisod opens SQLite

`nomisod` opens SQLite the way Litestream's tips ask: WAL mode, `busy_timeout` 5000, `synchronous` NORMAL, foreign keys on (`internal/store/store.go`).

There is one difference. The tips recommend `PRAGMA wal_autocheckpoint = 0`, and `nomisod` leaves SQLite's default on. The tips say that when the app checkpoints between Litestream's own checkpoints under heavy load, Litestream "takes a fresh full snapshot to ensure consistency". With a small team writing, that is rare and costs one extra snapshot. Leaving it on keeps the WAL bounded when `nomisod` runs without Litestream, as it does in development.

### Litestream runs `nomisod` (the start command)

The server runs one command. Litestream starts first, and `nomisod` runs as its child:

```sh
litestream replicate -config /etc/nomiso/litestream.yml -restore-if-db-not-exists \
  -exec "nomisod -listen 127.0.0.1:8080 -db /var/lib/nomiso/nomiso.db"
```

The paths are examples. The deploy kit ([`docs/DEPLOY.md`](DEPLOY.md)) runs this command as the container's entrypoint, so `exec:` is left out of `litestream.yml` on purpose.

Why one command and not two separate services:

#### No writes go unreplicated

`nomisod` only runs while Litestream does. Litestream "will exit when the child process exits" ([replicate](https://litestream.io/reference/replicate/)), and the Docker guide runs apps this way ([Docker](https://litestream.io/guides/docker/)). With two services, `nomisod` can keep running unnoticed after Litestream has stopped.

#### Clean stop

1. A stop signal goes to Litestream.
2. Litestream passes it on to `nomisod` and waits for it to exit, at most 30 seconds (source default). `nomisod` gives open HTTP requests 10 seconds, then waits for its job worker.
3. Litestream syncs one last time.

This is not on the docs pages. It is in the v0.5.20 source (`cmd/litestream/replicate.go`). `make backup-test` checks it: `nomisod` logs "nomisod stopped", Litestream logs "litestream shut down", and a write made just before the signal is in the restored copy.

#### A missing database is restored, not recreated

With `-restore-if-db-not-exists` ([replicate](https://litestream.io/reference/replicate/)), Litestream restores the latest backup before it starts `nomisod` whenever the database file is missing:
- If the bucket holds no backup yet (the very first start), it starts fresh.
- If the restore fails, for example because R2 can't be reached, Litestream exits and `nomisod` never starts.

Without the flag, `nomisod` would create an empty database, and Litestream would upload that as the newest backup. This was tested locally: after that, a plain restore returns the empty database. The old data can then only be reached with `-timestamp` (see [Restore an earlier point](#restore-an-earlier-point)).

#### Warning: a wrong bucket or path looks like a first start

With no backup there, Litestream starts fresh, and `nomisod` would create an empty database and serve it.

Set `NOMISO_REQUIRE_DB=1` once the first start has made the database (`docs/DEPLOY.md`, step 8). From then on, `nomisod` refuses to create a missing database. Litestream exits with it, and the service fails visibly instead of starting empty. The setting is in `config.env`, so it moves to a new server with the rest of the configuration.

Tested locally on 16 Dec 2026 with Litestream 0.5.20 and an empty file replica. Litestream logged "no backup found, starting fresh", `nomisod` refused, Litestream exited with status 1, and no database file was left. Without the setting, the same start created and served an empty database.

#### Warning: the flag only acts when the file is missing

Anything that opens the database first creates an empty one, and then the flag does nothing. That includes `nomisod`, `nomisod admin` and even `nomisod admin person list`, unless `NOMISO_REQUIRE_DB=1` is set, which makes them refuse instead.

Tested locally: after `person list` on an empty directory, the start command logged "database exists, skipping restore", and the newest backup became the empty database.

On a new server, restore before running anything else ([Real recovery](#real-recovery-the-live-server-is-lost), step 3).

#### If nomisod crashes

Litestream exits too, with an error status (v0.5.20 source; not tested here). So a service manager set to restart on failure brings both back (Compose `restart: unless-stopped` in `docs/DEPLOY.md`).

### Rules that follow

- Do not enable the packaged `litestream` service. The Linux package installs one ([install on Linux](https://litestream.io/install/linux/)). Two Litestream processes on one database would be one too many.
- Never let two servers replicate to the same bucket path at once. This matters most during a drill (below).
- `nomisod admin` runs as its own short command against the same file while the service runs. Litestream picks up its writes; `make backup-test` does exactly this.

## One-time setup

### 1. Create the bucket

In the Cloudflare dashboard, go to R2 object storage and create a bucket, `<BUCKET>`:
- Names can only use lowercase letters, numbers and hyphens, 3 to 63 characters, and can't start or end with a hyphen.
- Buckets "are not public by default" ([create buckets](https://developers.cloudflare.com/r2/buckets/create-buckets/)). Keep it private: don't add a public URL or custom domain.
- If you pick the EU jurisdiction, the endpoint in step 4 changes (see there).

Note your account ID. It appears on the R2 page.

### 2. Create two API tokens

1. On the R2 page, under Account Details, select Manage next to API Tokens ([R2 API tokens](https://developers.cloudflare.com/r2/api/tokens/)).
2. Choose Create Account API token. A User API token stops working if that user leaves the account.
3. Create the two tokens in the table below.
4. After each one, copy the Access Key ID and Secret Access Key straight into the server's environment (step 4). Cloudflare shows the secret only once.

Don't paste either value into a chat, an issue or this repo.

| Token | Permission | Used by |
|---|---|---|
| Replication | Object Read & Write, `<BUCKET>` only | the live server |
| Restore drill | Object Read only, `<BUCKET>` only | a drill server. It can't change the backups, even by mistake |

### 3. Add the lifecycle rule (the fallback for R2 deletes)

Litestream's troubleshooting page warns that R2 "`DeleteObjects` API calls may return HTTP 200 with objects listed as "Deleted", but the files are not actually removed from storage" ([troubleshooting](https://litestream.io/docs/troubleshooting/)). The suggested fallback is an R2 lifecycle rule on the replica prefix, with "lifecycle days higher than your Litestream retention".

1. In the bucket, open Settings.
2. Under Object Lifecycle Rules, select Add rule ([object lifecycles](https://developers.cloudflare.com/r2/buckets/object-lifecycles/)).
3. Prefix: `nomiso/`. This is the `path:` in `litestream.yml`.
4. Action: delete objects 35 days after they were created.

Leave the bucket's default rule alone. It cleans up unfinished multipart uploads after seven days.

Why 35 days:
- Litestream deletes a snapshot once it is older than 30 days. It checks once a day, and it keeps the change files back to the last snapshot it deleted, so the oldest file it still wants is about 31 to 32 days old.
- 35 days leaves a margin. R2 then typically removes an expired object within 24 hours ([object lifecycles](https://developers.cloudflare.com/r2/buckets/object-lifecycles/)).
- So a file that R2 failed to delete can live for up to about 36 days. That is the gap to the PRD's 30 days, recorded in PRD 11.5.

Warning: an age-based rule can delete the only backup.
- Litestream takes a new snapshot only after the database has changed. `nomisod`'s hourly retention job writes every hour, so a running server always has a snapshot less than a day old.
- If replication stops for more than 35 days, the rule deletes every file, the newest snapshot included. Litestream itself warns that "idle databases that stop receiving writes will not generate new snapshots and may lose backup coverage if cloud retention expires" (v0.5.20 source, `cmd/litestream/replicate.go`).
- The health checks below exist to catch a stop long before that.

### 4. Set the environment on the server

`litestream.yml` reads these variables. Put them in a root-only (mode 0600) environment file that the service manager loads. With the deploy kit, that is `/opt/nomisod/config.env` and `secrets.env`, read by Docker Compose (`docs/DEPLOY.md`).

Litestream replaces each `${VAR}` before it reads the file, and an unset variable becomes empty ([config](https://litestream.io/reference/config/)).

| Variable | Value | If it is unset or wrong |
|---|---|---|
| `NOMISO_DB` | Absolute path of the database, such as `/var/lib/nomiso/nomiso.db`. `nomisod admin` reads it too | `Error: database config #1: must specify either 'path' or 'dir'`. A relative path is taken from Litestream's working directory |
| `R2_BUCKET` | `<BUCKET>` | `Error: bucket required for s3 replica` |
| `R2_ENDPOINT` | `<ACCOUNT_ID>.r2.cloudflarestorage.com`, with no `https://`. For an EU bucket: `<ACCOUNT_ID>.eu.r2.cloudflarestorage.com` | The file is accepted. The error appears only when Litestream talks to R2: watch the log after the first start |
| `R2_ACCESS_KEY_ID` | The token's Access Key ID | as above |
| `R2_SECRET_ACCESS_KEY` | The token's Secret Access Key | as above |
| `NOMISO_BACKUP_HEARTBEAT_URL` | Optional. An `https://` URL that a monitoring service expects a ping on | Unset: no heartbeat. Not `http(s)://`: `Error: heartbeat-url: heartbeat URL must be a valid HTTP or HTTPS URL` |

The messages are from Litestream v0.5.20, run locally.

### 5. Install Litestream and the config

1. Install the version that was tested, v0.5.20, from [the releases page](https://github.com/benbjohnson/litestream/releases). Install instructions: [Linux](https://litestream.io/install/linux/) (the page's example still names v0.5.19). Don't enable the packaged service ([Rules that follow](#rules-that-follow)).
2. Copy `deploy/litestream/litestream.yml` to the server, for example to `/etc/nomiso/litestream.yml`.
3. Check it, with the environment from step 4 loaded:

   ```sh
   litestream databases -config /etc/nomiso/litestream.yml
   ```

   It should list the `NOMISO_DB` path with replica `s3`, and print no "configuration contains unrecognized or duplicate key" warning. Litestream starts anyway after that warning, but with the default for the misspelt setting.

   `databases` doesn't contact R2. The first real test is step 6.

### 6. First start and first check

1. Start the service ([DEPLOY.md](DEPLOY.md), step 8).
2. In the log, look for `replicating to` with the bucket, path `nomiso` and the endpoint. Then check there are no `sync error` lines.
3. Run the [health checks](#check-that-replication-is-healthy).
4. Run the [restore check](#restore-check-on-the-live-server).

## Check that replication is healthy

Every `litestream` command here and below reads the step 4 variables. Run it in a root shell with the service's environment file loaded first, for example with `set -a; . <env file>; set +a`. With the deploy kit, run it inside the container instead, which has the environment already: `docker compose exec -T nomisod litestream …` (`docs/DEPLOY.md`, step 15).

| Check | Command or place | Healthy |
|---|---|---|
| Log | the service's log | `replicating to …` at start, then no `sync error` ([troubleshooting](https://litestream.io/docs/troubleshooting/)) |
| Local state | `litestream status -config /etc/nomiso/litestream.yml` | status `ok` |
| What is in R2 | `litestream ltx -config /etc/nomiso/litestream.yml -level all "$NOMISO_DB"` | the newest level 0 or 1 file under about an hour old, and the newest level 9 snapshot under about a day old |
| Heartbeat (optional) | the monitoring service behind `NOMISO_BACKUP_HEARTBEAT_URL` | a ping every 5 minutes |
| R2 deletes | the bucket's object list, prefix `nomiso/` | no object older than about 36 days |
| A real restore | [the restore check](#restore-check-on-the-live-server) | passes |

- `status` reads only local files and does not contact R2 ([status](https://litestream.io/reference/status/)).
- `ltx` lists the files on the replica with a `created` time ([ltx](https://litestream.io/reference/ltx/)). Litestream uploads only after a write, and an idle `nomisod` writes about once an hour (the retention job). That is why the newest level 0 or 1 file should be under about an hour old.
- Litestream sends the heartbeat only while every database has synced within that interval ([config](https://litestream.io/reference/config/)). Tested locally with a 1-minute interval: pings kept coming while the database was idle. Set the monitor to alert after about 15 minutes without one.

### Restore check on the live server

The only proof a backup works is a restore. Litestream's troubleshooting page says the same: restore to a temporary location and run an integrity check ([troubleshooting](https://litestream.io/docs/troubleshooting/)).

Run this once a week, and after any change to Litestream or its config. It reads from R2 and writes only to a temporary directory. The live database and the bucket are not touched.

```sh
dir=$(mktemp -d)
litestream restore -config /etc/nomiso/litestream.yml -integrity-check full -o "$dir/nomiso.db" "$NOMISO_DB"
sqlite3 "$dir/nomiso.db" "PRAGMA integrity_check; PRAGMA foreign_key_check;"
sqlite3 "$dir/nomiso.db" "INSERT INTO entries_fts (entries_fts, rank) VALUES ('integrity-check', 1);"
nomisod admin -db "$dir/nomiso.db" person list
rm -rf "$dir"
```

It passes when:
- Litestream logs `post-restore integrity check passed`;
- the first `sqlite3` prints `ok` and nothing else;
- the second prints nothing (an error here means the search index is out of step);
- `person list` shows everyone on the team.

The restored copy holds everyone's data. Delete it when you're done, as the last line does.

## Restore drill into a fresh server

A backup is proven only by a restore. Do a timed restore into a fresh server before you rely on the backups, and again after any change to Litestream or its config. The live server keeps running throughout.

For a local backup file, the drill is [Restore into a clean instance](backup-restore.md#restore-into-a-clean-instance). The steps below restore from R2, then hand the file to `nomisod admin restore`, which runs the same checks as a local restore.

### What you need for the drill

- a fresh, empty Linux server (the smallest size will do);
- the `nomisod` binary of the version the live server runs;
- Litestream v0.5.20;
- the Restore drill token (Object Read only) from step 2.

### Safety rules for the drill

- Use the read-only token on the drill server, never the replication token. Then nothing on the drill server can change the backups.
- Never run `litestream replicate` on the drill server. Run `nomisod` directly.
- Set `NOMISO_MAIL_PROVIDER=disabled` on the drill server, and no mail key or password, so a restored `nomisod` cannot email the team ([mail.md](mail.md)).
- The restored database holds all the team's data. Destroy the drill server when you're done.

### Two times to record

- Restore time: the `time` line from step 4.
- Total time: from logging in to the fresh server until step 6 passes. This is roughly what a real recovery would cost.

### Drill steps

1. Log in to the fresh server and start a clock.
2. Install Litestream v0.5.20 (don't enable its service). Copy over `nomisod`, and `litestream.yml` as `/etc/nomiso/litestream.yml`.
3. Set the environment from step 4, using the read-only token's keys, and `NOMISO_MAIL_PROVIDER=disabled`. Make sure the directory of `NOMISO_DB` is empty. If you repeat a drill on the same machine, first delete `nomiso.db`, `nomiso.db-wal`, `nomiso.db-shm`, `nomiso.db.restore-failed` and the `.nomiso.db-litestream` directory.
4. Restore from R2 to a separate file, timed:

   ```sh
   time litestream restore -config /etc/nomiso/litestream.yml -integrity-check full -o /tmp/from-r2.db "$NOMISO_DB"
   ```

5. Put it in place and check it:

   ```sh
   nomisod admin restore -from /tmp/from-r2.db -db "$NOMISO_DB"
   rm /tmp/from-r2.db
   ```

   `restore` checks the copy: SQLite `integrity_check` and `foreign_key_check`, the search index against the entries, and a schema version this binary knows. It applies any newer migrations and prints the counts: people, entries by status, threads and links.

   If a check fails, it leaves `nomiso.db.restore-failed`, and `nomisod` will not start until that is resolved ([backup-restore.md](backup-restore.md#the-restore-failed-marker)).

   Compare the counts with `nomisod admin -db "$NOMISO_DB" person list` and the entry counts on the live server. They should match, apart from writes made in the last seconds.
6. Start `nomisod` on the copy, without Litestream, and check it answers:

   ```sh
   nomisod -listen 127.0.0.1:8080 -db "$NOMISO_DB" &
   curl -fsS http://127.0.0.1:8080/healthz
   ```

   Stop the clock.
7. Stop `nomisod`. Record the result in the log below: date, versions, database size and both times, with no host names. Then destroy the drill server.

`nomisod admin restore` on a file written by `litestream restore` has not been run yet. The first drill is its test.

### Restore drill log

| Date | Litestream | nomisod | Database size | Restore time | Total time | Result |
|---|---|---|---|---|---|---|
| — | — | — | — | — | — | Not performed yet |

## Real recovery (the live server is lost)

1. If the old server can still be reached, stop its service, so that only one server replicates to the bucket.
2. Set up a new server as in steps 4 and 5, with the replication token. Don't run `nomisod` or `nomisod admin` yet: either one creates an empty database (see [the start command](#litestream-runs-nomisod-the-start-command)).
3. Restore to the configured path and check the result. The restore must succeed and the checks must pass before you go on:

   ```sh
   litestream restore -config /etc/nomiso/litestream.yml -integrity-check full "$NOMISO_DB"
   sqlite3 "$NOMISO_DB" "PRAGMA integrity_check; PRAGMA foreign_key_check;"
   sqlite3 "$NOMISO_DB" "INSERT INTO entries_fts (entries_fts, rank) VALUES ('integrity-check', 1);"
   nomisod admin -db "$NOMISO_DB" person list
   ```

   - With no `-o`, Litestream restores to the configured path ([restore](https://litestream.io/reference/restore/)). It refuses to write over an existing file.
   - If `restore` fails with `no matching backup files available`, stop. The bucket name or endpoint is wrong. The start command would treat that bucket as a first start ("no backup found, starting fresh") and begin with an empty database.
   - This direct restore is the path `make backup-test` covers with a local file replica ([What has been tested](#what-has-been-tested)). The drill's `nomisod admin restore` step is not used here, because it has not been run with Litestream yet.
   - If you keep local backups too ([backup-restore.md](backup-restore.md)), the newest local file is the other way back.
4. Start the service. It finds the restored file and replicates from there.
5. Point DNS at the new server ([DEPLOY.md](DEPLOY.md), step 10), then run the [health checks](#check-that-replication-is-healthy).

## Restore an earlier point

To get the database back as it was at a past time within the 30 days, restore with `-timestamp`. Always restore to a new path:

```sh
litestream restore -config /etc/nomiso/litestream.yml -timestamp 2026-12-01T00:00:00Z -o /tmp/earlier.db "$NOMISO_DB"
```

The time is UTC, in RFC 3339. Files created at exactly that instant are left out ([restore](https://litestream.io/reference/restore/)). Tested locally: after an empty database had replaced the data, `-timestamp` brought the earlier data back.

To put an earlier copy live:
1. Stop the service.
2. Move the live files aside: the database, `-wal`, `-shm` and the `.nomiso.db-litestream` directory.
3. Put the restored file in their place.
4. Start the service.

## What has been tested

On 10 Dec 2026, on a Mac with Litestream v0.5.20 (Homebrew tap from [install on macOS](https://litestream.io/install/mac/)), with a local file replica in place of R2.

`make backup-test` (`scripts/backup-roundtrip.sh`):
- The config is accepted with placeholder values, and a misspelt key is caught.
- `nomisod` runs under the start command.
- Writes made while replicating show up in a restore taken while it runs.
- SIGTERM stops both processes cleanly, and the last write is kept.
- A timed restore to a new path passes Litestream's integrity check, `PRAGMA integrity_check`, `foreign_key_check` and the FTS `integrity-check`. Its `.dump` is identical to the source, and `nomisod admin person list` shows every seeded person.
- A second restore with `-if-db-not-exists` changes nothing.
- The start command on an empty directory restores before `nomisod` starts.

By hand (not in the script):
- A missing database without `-restore-if-db-not-exists` becomes an empty newest backup, and `-timestamp` recovers the earlier one.
- With the flag, a missing database is restored.
- With the flag, no database and an empty replica, Litestream logs "no backup found, starting fresh" and starts `nomisod`.
- With the replica unreadable, Litestream exits and `nomisod` never starts.
- `restore` without `-o` writes to the configured path.
- An earlier copy put live as in [Restore an earlier point](#restore-an-earlier-point) becomes the newest backup ("detected database behind replica").
- `nomisod admin person list` on an empty directory before the start command: the restore is skipped, and the empty database becomes the newest backup. This is why real recovery restores first.
- An idle `nomisod` under Litestream for 3.5 minutes: one write about a minute after start, then none. `ltx -level all` showed level 0, level 1 and a level 9 snapshot taken at start.
- The heartbeat: with `heartbeat-interval: 1m` and a local listener, a GET arrived about every minute, idle or not.

Not tested:
- Anything against R2: the endpoint, the tokens, the lifecycle rule, the delete issue, and restore speed over the network.
- The drill itself, including `nomisod admin restore` on a file from `litestream restore`.

## Sources

All checked on 10 Dec 2026.

- Litestream: [config](https://litestream.io/reference/config/), [S3-compatible services, Cloudflare R2](https://litestream.io/guides/s3-compatible/), [file replicas](https://litestream.io/guides/file/), [replicate](https://litestream.io/reference/replicate/), [restore](https://litestream.io/reference/restore/), [status](https://litestream.io/reference/status/), [ltx](https://litestream.io/reference/ltx/), [databases](https://litestream.io/reference/databases/), [tips](https://litestream.io/tips/), [troubleshooting](https://litestream.io/docs/troubleshooting/), [Docker](https://litestream.io/guides/docker/), [systemd](https://litestream.io/guides/systemd/), [install on Linux](https://litestream.io/install/linux/), [install on macOS](https://litestream.io/install/mac/), [releases](https://github.com/benbjohnson/litestream/releases) (v0.5.20, 8 Dec 2026).
- Litestream v0.5.20 source (`cmd/litestream/main.go`, `replicate.go`, `ltx.go`; `store.go`; `db.go`), for what the pages don't say:
  - SIGTERM forwarding and the final sync;
  - `-restore-if-db-not-exists`;
  - the unknown-key warning;
  - snapshots only after a change;
  - "database behind replica".
- Cloudflare R2: [API tokens](https://developers.cloudflare.com/r2/api/tokens/), [S3 API compatibility](https://developers.cloudflare.com/r2/api/s3/api/), [object lifecycles](https://developers.cloudflare.com/r2/buckets/object-lifecycles/), [create buckets](https://developers.cloudflare.com/r2/buckets/create-buckets/).
- The earlier checks of 9 Dec 2026: [doc checks, section 4](https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/M1-notes.md#4-litestream-with-cloudflare-r2).
