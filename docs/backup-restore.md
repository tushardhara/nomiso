# Local backup and restore

The default way to back up a Nōmiso server is a local copy of its SQLite file, made by `nomisod admin backup` on a schedule you set. It needs no cloud account. Continuous replication to R2 or another S3-compatible store with Litestream is optional; it is described in [BACKUP.md](BACKUP.md).

For moving the team's data into another installation as portable JSON, see [export-format.md](export-format.md). A backup is the complete copy; an export is not (it leaves out sign-ins, digests, the audit log and more).

**Backups and exports hold personal data**: names, email addresses, everything shared, and in a backup also drafts and hashed sign-in tokens. Keep them as private as the server: mode 0600 (the commands create them so), an encrypted disk or bucket where you can, and nowhere public.

## Back up

```sh
nomisod admin -db /var/lib/nomiso/nomiso.db backup -out /var/backups/nomiso/nomiso-$(date -u +%Y%m%dT%H%M%SZ).db
```

- **Safe while `nomisod` runs.** It uses SQLite's `VACUUM INTO`, whose output "is a consistent snapshot" of the database; SQLite fsyncs it when `synchronous` is NORMAL or FULL ([sqlite.org/lang_vacuum.html#vacuuminto](https://sqlite.org/lang_vacuum.html#vacuuminto), checked 15 Dec 2026). The copy has no free pages, so text withdrawn before the backup is not in it.
- **Never overwrites.** An existing `-out` file is refused. The new file has mode 0600.
- **Verified before it counts.** The command then checks the copy: SQLite `integrity_check` and `foreign_key_check`, the FTS5 `integrity-check` of the search index against the entries ([sqlite.org/fts5.html](https://sqlite.org/fts5.html)), and a schema version this binary knows. It prints what the copy holds:

  ```
  backup of nomiso.db written to nomiso-20261215T020000Z.db and verified: schema 12; people 3; entries 58 shared, 1 drafts, 1 withdrawn; threads 8; links 10
  ```

  If any check fails, the copy is removed and the exit code is 1, so a cron job or systemd unit reports the failure.
- **The database must exist.** A missing `-db` file is an error; the command never creates an empty one.

### Schedule

Nightly is a sensible start for a small team; hourly costs little more. Retention is yours: the command writes one file per run and deletes nothing.

cron (as the user that owns the database):

```cron
# Nightly at 02:15 UTC; keep 30 days.
15 2 * * * nomisod admin -db /var/lib/nomiso/nomiso.db backup -out /var/backups/nomiso/nomiso-$(date -u +\%Y\%m\%dT\%H\%M\%SZ).db && find /var/backups/nomiso -name 'nomiso-*.db' -mtime +30 -delete
```

systemd:

```ini
# /etc/systemd/system/nomiso-db-backup.service
[Unit]
Description=Nōmiso local backup

[Service]
Type=oneshot
User=nomiso
ExecStart=/bin/sh -c 'nomisod admin -db /var/lib/nomiso/nomiso.db backup -out /var/backups/nomiso/nomiso-$$(date -u +%%Y%%m%%dT%%H%%M%%SZ).db'
ExecStartPost=/usr/bin/find /var/backups/nomiso -name 'nomiso-*.db' -mtime +30 -delete

# /etc/systemd/system/nomiso-db-backup.timer
[Unit]
Description=Nightly Nōmiso backup

[Timer]
OnCalendar=*-*-* 02:15:00 UTC
Persistent=true

[Install]
WantedBy=timers.target
```

```sh
systemctl enable --now nomiso-db-backup.timer
```

In a unit file `$$` and `%%` stand for `$` and `%`. The paths and the user are examples. A copy on the same disk does not survive the disk: copy the files somewhere else too (another machine, or an encrypted bucket), and keep that copy private.

## Restore

**Stop `nomisod` first** (and Litestream, if it runs `nomisod`; see [BACKUP.md](BACKUP.md)). Then:

```sh
nomisod admin restore -from /var/backups/nomiso/nomiso-20261215T020000Z.db -db /var/lib/nomiso/nomiso.db
```

What it does, in order:

1. **Refuses an existing database** unless you add `-force`. That includes a lone `-wal`, `-shm` or `-journal` file at the target, which must never meet the restored database. With `-force` the old files are kept, never deleted: `nomiso.db` becomes `nomiso.db.before-restore-<UTC time>`, its `-wal` and `-shm` beside it with the same name, so the old database still opens. Delete them once you are sure.
2. Writes `nomiso.db.restore-failed`, saying a restore has started.
3. Copies the backup to a new file in the target's directory and runs the same checks as `backup` on the copy. A backup that fails them is not used.
4. Moves the old files aside (with `-force`), renames the copy into place (atomic on one file system) and syncs the directory.
5. Opens it as `nomisod` does, which applies any newer migrations, checks it again and prints the counts.
6. Removes `nomiso.db.restore-failed`.

### The restore-failed marker

If any step fails, `nomiso.db.restore-failed` stays, with the reason and where the old database is now. **`nomisod` refuses to start while it exists**:

```
a restore of /var/lib/nomiso/nomiso.db failed or did not finish, so nomisod will not start on it. ...
```

Without it, a failed restore could leave no database at the path, and `nomisod` would create an empty one and start serving it as if the team's data were gone (open-source PRD section 2: never silently start a blank production database after a requested restore fails). To recover: run the restore again with a good backup, which removes the marker when it succeeds, or put the right database back yourself and delete the marker.

A restore refused before it started (an existing database without `-force`, a usage error) changes nothing and leaves no marker.

### Restore into a clean instance

On a new machine with the same `nomisod` version or newer:

1. Install `nomisod` and its configuration, **but do not start it** and do not run any other `nomisod admin` command first: they open the database and would create an empty one.
2. Copy a backup over, then `nomisod admin restore -from BACKUP -db /var/lib/nomiso/nomiso.db`.
3. Compare the printed counts with the backup's own line from when it was made.
4. Start `nomisod`. Check that people can sign in (`nomisod admin person list` shows who is enabled), that search finds a recent entry, and that a thread's understanding still cites entries. Sign-in tokens and connector registrations are in the backup, so existing sessions keep working if the public URL is the same; a new URL means everyone signs in and connects their assistant again.

### Withdrawals and restores

A restore brings back the database as it was when the backup was taken:

- **A withdrawal made before the backup stays applied.** The entry is a tombstone in the backup too: no text, not searchable, out of summaries.
- **A withdrawal made after the backup is not in it.** The restored database shows that entry again. Its author must withdraw it again (My page, or `delete_entry` in their assistant). After every restore, tell the team which period the backup is from, so anyone who withdrew something since can repeat it.

The same goes for access: **a person disabled, or a token or session revoked, after the backup is enabled or valid again** after the restore. Run `nomisod admin person disable NAME` again for anyone who should not have access.

The same holds for any backup: an older copy (local, or a Litestream snapshot) can hold text that was withdrawn later, until that copy expires under your retention. Nōmiso cannot reach into copies you keep elsewhere.

## Litestream and S3-compatible storage (optional)

Continuous replication to Cloudflare R2 or another S3-compatible store, with its own retention, is set up as described in [BACKUP.md](BACKUP.md). It is not required. Use separate credentials for each workspace's backup path. Local backups work alongside it; a local `restore` replaces the file Litestream watches, so stop the whole service first. How Litestream continues after a local restore has not been tested here.

## What has been tested

`internal/admin/backup_test.go`, run by `make check`:

- backup of the made-up m2 dataset (internal/seed), checked counts, mode 0600, refusal to overwrite or to back up a missing database;
- a backup whose search index disagrees with its entries fails the check and is removed;
- restore into a clean path with the same counts; refusal of an existing database without `-force`; `-force` keeps the old database and it still opens; a lone stale `-wal` is moved aside;
- a failed restore (not a database) leaves the marker and no database, the start-up guard refuses, and a later good restore clears the marker.

Not tested: a backup taken while another process writes heavily, a restore on a different operating system, and the interplay with a running Litestream.
