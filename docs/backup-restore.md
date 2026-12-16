# Local backup and restore

The default way to back up a Nōmiso server is a local copy of its SQLite file, made by `nomisod admin backup` on a schedule you set. It needs no cloud account. Continuous replication with Litestream, to R2 or another S3-compatible store, is optional ([BACKUP.md](BACKUP.md)).

A backup is the complete copy. An export is not: it leaves out sign-ins, digests, the audit log and more. To move the team's data into another installation as portable JSON, see [export-format.md](export-format.md).

Warning: backups and exports hold personal data, such as names, email addresses and everything shared. A backup also holds drafts and hashed sign-in tokens. Keep them as private as the server: mode 0600 (the commands create them so), an encrypted disk or bucket where you can, and nowhere public.

## Routine backup

### Make a backup

```sh
nomisod admin -db /var/lib/nomiso/nomiso.db backup -out /var/backups/nomiso/nomiso-$(date -u +%Y%m%dT%H%M%SZ).db
```

What the command does:
- It is safe while `nomisod` runs. It uses SQLite's `VACUUM INTO`, whose output "is a consistent snapshot" of the database. SQLite fsyncs it when `synchronous` is NORMAL or FULL ([sqlite.org/lang_vacuum.html#vacuuminto](https://sqlite.org/lang_vacuum.html#vacuuminto), checked 15 Dec 2026). The copy has no free pages, so text withdrawn before the backup is not in it.
- It never overwrites. An existing `-out` file is refused. The new file has mode 0600.
- It verifies the copy before it counts. The checks are SQLite `integrity_check` and `foreign_key_check`, the FTS5 `integrity-check` of the search index against the entries ([sqlite.org/fts5.html](https://sqlite.org/fts5.html)), and a schema version this binary knows. Then it prints what the copy holds:

  ```
  backup of nomiso.db written to nomiso-20261215T020000Z.db and verified: schema 12; people 3; entries 58 shared, 1 drafts, 1 withdrawn; threads 8; links 10
  ```

  If any check fails, the copy is removed and the exit code is 1, so a cron job or systemd unit reports the failure.
- The database must exist. A missing `-db` file is an error. The command never creates an empty one.

### How to know the backup worked

- The command prints `backup of … written to … and verified:` and the counts, as above.
- It exits with code 0. A failed check exits with 1 and removes the copy.
- The new file is at the `-out` path, with mode 0600.
- Keep the printed line. A restore into a clean instance compares its counts with it ([step 3](#restore-into-a-clean-instance)), and that restore is the full test of a backup.

### Schedule

Nightly is a sensible start for a small team. Hourly costs little more. Retention is yours: the command writes one file per run and deletes nothing.

With cron, as the user that owns the database:

```cron
# Nightly at 02:15 UTC; keep 30 days.
15 2 * * * nomisod admin -db /var/lib/nomiso/nomiso.db backup -out /var/backups/nomiso/nomiso-$(date -u +\%Y\%m\%dT\%H\%M\%SZ).db && find /var/backups/nomiso -name 'nomiso-*.db' -mtime +30 -delete
```

With systemd:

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

In a unit file, `$$` and `%%` stand for `$` and `%`. The paths and the user are examples. Turn the timer on:

```sh
systemctl enable --now nomiso-db-backup.timer
```

Warning: a copy on the same disk does not survive the disk. Copy the files somewhere else too (another machine, or an encrypted bucket), and keep that copy private.

## Restore (emergency recovery)

### Run the restore

Warning: stop `nomisod` first, and Litestream too if it runs `nomisod` ([BACKUP.md](BACKUP.md)). Then run:

```sh
nomisod admin restore -from /var/backups/nomiso/nomiso-20261215T020000Z.db -db /var/lib/nomiso/nomiso.db
```

### What restore does, in order

1. It refuses an existing database unless you add `-force`. That includes a lone `-wal`, `-shm` or `-journal` file at the target, which must never meet the restored database. With `-force` the old files are kept, never deleted. `nomiso.db` becomes `nomiso.db.before-restore-<UTC time>`, with its `-wal` and `-shm` beside it under the same name, so the old database still opens. Delete them once you are sure.
2. With `-force`, it reads what the existing database withdrew, disabled and revoked: its withdrawn entries, its disabled people and its live sign-ins. If it cannot be read, the restore stops here and nothing changes (see [Withdrawals and restores](#withdrawals-and-restores)).
3. It writes `nomiso.db.restore-failed`, saying a restore has started.
4. It copies the backup to a new file in the target's directory, and runs the same checks as `backup` on the copy. A backup that fails them is not used. Then it opens the copy as `nomisod` does, which applies any newer migrations, and carries over what step 2 read, still on the copy. If that fails, nothing at the target has moved, so a second restore reads the existing database whole again.
5. It moves the old files aside (with `-force`), renames the copy into place (atomic on one file system) and syncs the directory.
6. It opens the database again, checks it, and prints the counts and what was carried over.
7. It removes `nomiso.db.restore-failed`.

### How to know the restore worked

- It prints `restored … from … and verified:` and the counts.
- With `-force`, it prints where the old database is kept (`the old nomiso.db is kept as …`).
- It prints what was carried over, or that there was nothing to carry over from ([Withdrawals and restores](#withdrawals-and-restores)).
- `nomiso.db.restore-failed` is gone, so `nomisod` starts.
- After the start, do the checks in [Restore into a clean instance](#restore-into-a-clean-instance), step 4.

### The restore-failed marker

If any step fails, `nomiso.db.restore-failed` stays. It holds the reason and where the old database is now. `nomisod` refuses to start while it exists:

```
a restore of /var/lib/nomiso/nomiso.db failed or did not finish, so nomisod will not start on it. ...
```

Without the marker, a failed restore could leave no database at the path. `nomisod` would then create an empty one and start serving it as if the team's data were gone. The open-source PRD, section 2, requires that this never happens: never silently start a blank production database after a requested restore fails.

To recover, do one of these:
- Run the restore again with a good backup. It removes the marker when it succeeds.
- Put the right database back yourself, and delete the marker.

A restore refused before it started (an existing database without `-force`, a usage error) changes nothing and leaves no marker.

### Restore into a clean instance

On a new machine with the same `nomisod` version or newer:

1. Install `nomisod` and its configuration. Do not start it, and do not run any other `nomisod admin` command first: they open the database and would create an empty one.
2. Copy a backup over, then run `nomisod admin restore -from BACKUP -db /var/lib/nomiso/nomiso.db`.
3. Compare the printed counts with the backup's own line from when it was made.
4. Start `nomisod`. Check that people can sign in (`nomisod admin person list` shows who is enabled), that search finds a recent entry, and that a thread's understanding still cites entries.

Sign-in tokens and connector registrations are in the backup. So existing sessions keep working if the public URL is the same. A new URL means everyone signs in and connects their assistant again.

### Withdrawals and restores

A backup is older than the database it replaces. When a restore replaces an existing database (`-force`), it carries over what that database says must stay gone. So it never brings back withdrawn text or access taken away:

- Withdrawals: every entry withdrawn in the replaced database is withdrawn in the restored one too, with everything a withdrawal does. That means no text, and out of search and embeddings, links, insights, understandings and digests. An entry is matched by its id, author and creation time. An id that is another entry in the backup (a backup from another installation) is left alone and listed in a warning.
- Disabled people stay disabled. The one exception is the backup's last admin, who is listed in a warning: add another admin, then disable them by hand.
- Sign-ins (CLI tokens, OAuth tokens, web sessions) that are not live in the replaced database are revoked: revoked, signed out or expired since the backup. People whose sign-in was made after the backup sign in again.

```
carried over from the database it replaced: 2 entries withdrawn, 1 people disabled, 5 sign-ins revoked
```

#### When there is nothing to carry over

A database with nobody in it is not used as a source. An example is one that a stray `nomisod admin` command created on a new server. Read as a source, it would revoke every sign-in in the backup.

A restore with nothing to carry over from cannot apply a withdrawal made after the backup. That covers a clean instance, a lost database, and `-no-reconcile`. The restore says so. Then:
- the author must withdraw the entry again (My page, or `delete_entry` in their assistant);
- an admin must disable again anyone who should not have access;
- tell the team which period the backup is from.

#### If the existing database cannot be read

It may be damaged, which may be why you restore. The restore then refuses and changes nothing.

1. If you can recover a readable copy of it, put that copy at the database path in place of the damaged file.
2. Restore with `-force`. The carry-over reads the copy.

Only when no readable copy can be had, run the restore with `-force -no-reconcile`, and repeat withdrawals and disables by hand. The damaged file is still kept aside.

#### Drafts, later changes and older copies

Drafts deleted by retention come back with a restore. The next retention run deletes them again, under the same age rule.

Other changes made since the backup, such as corrections, new entries and thread updates, are not carried over: a restore is the backup.

The same holds for any backup. An older copy (local, or a Litestream snapshot) can hold text that was withdrawn later, until that copy expires under your retention. Nōmiso cannot reach into copies you keep elsewhere.

## Litestream and S3-compatible storage (optional)

Continuous replication to Cloudflare R2 or another S3-compatible store, with its own retention, is set up as described in [BACKUP.md](BACKUP.md). It is not required. Use separate credentials for each workspace's backup path.

Local backups work alongside it. A local `restore` replaces the file Litestream watches, so stop the whole service first. How Litestream continues after a local restore has not been tested here.

## What has been tested

`internal/admin/backup_test.go`, run by `make check`:

- backup of the made-up seed dataset (`internal/seed`): checked counts, mode 0600, refusal to overwrite or to back up a missing database;
- a backup whose search index disagrees with its entries fails the check and is removed;
- restore into a clean path with the same counts; refusal of an existing database without `-force`; `-force` keeps the old database and it still opens; a lone stale `-wal` is moved aside;
- a failed restore (not a database) leaves the marker and no database, the start-up guard refuses, and a later good restore clears the marker;
- a restore over a database that withdrew an entry, disabled a person and revoked a token after the backup keeps all three (`TestRestoreCarriesOverRevocations`); an unreadable existing database stops the restore unless `-no-reconcile` (`TestRestoreRefusesUnreadableCurrent`); a withdrawn id that is another author's entry in the backup is left alone (`TestCarryOverMatchesWholeEntry`).

Not tested: a backup taken while another process writes heavily, a restore on a different operating system, and the interplay with a running Litestream.
