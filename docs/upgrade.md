# Stop, upgrade, roll back or remove Nōmiso

These steps are for the Docker Compose install from the [quickstart](quickstart.md) or [self-host.md](self-host.md). Run every command in the `nomiso` folder.

Your data lives in a Docker volume called `data`. It holds the database and the local mailbox.

## Stop and start

```sh
docker compose stop
docker compose start
```

`docker compose down` also keeps your data. Only `down -v` deletes it.

## Back up

Stop the server first, so the database is complete in one file. Then copy the volume out:

```sh
docker compose stop
docker compose cp nomisod:/data ./nomiso-data-copy
docker compose start
```

Check the copy. If `nomiso-data-copy` holds a `nomiso.db-wal` file, the server did not stop cleanly. Start and stop it once more, then copy again.

For scheduled backups and restore checks, see [backup-restore.md](backup-restore.md).

## Upgrade

1. Back up, as above.
2. Get the new version:
   - From source: run `git pull`, then `docker compose build`.
   - From a release image: set `NOMISO_VERSION` in `.env` to the new release, then run `docker compose pull`.
3. Run `docker compose up -d`.

Nōmiso updates its database when it starts. If an update fails, it does not start. Run `docker compose logs nomisod` to see why.

## Roll back

There is no automatic downgrade. To go back, set the old version and put your backup in place.

> **Warning:** this deletes the current database and replaces it with your backup. Anything saved after the backup is lost. It does not check the backup first, so make sure `nomiso-data-copy/nomiso.db` is the right file.

```sh
docker compose stop
docker compose run --rm --no-deps -T --entrypoint sh nomisod \
  -c 'rm -f /data/nomiso.db /data/nomiso.db-wal /data/nomiso.db-shm && cat > /data/nomiso.db' \
  < nomiso-data-copy/nomiso.db
docker compose start
```

## Remove Nōmiso

> **Warning:** this deletes the database, every shared entry and the local mailbox. It also deletes the `nomiso` folder, with any backup copy and `.env` inside it. Move those out of the folder first if you want to keep them.

```sh
docker compose down -v --rmi all
cd ..
rm -rf nomiso
```

The first command removes the container, the data volume and the image. The last one deletes the source folder.

## Versions

No release has been published yet. Until then, `main` is the only version, and you run it from source.

Each future release `vX.Y.Z` is set up to publish:

- An image, `ghcr.io/tushardhara/nomiso:X.Y.Z`, also tagged `X.Y` and `latest`, for linux/amd64 and linux/arm64, with SBOM and provenance attestations.
- `nomiso` and `nomisod` binaries for macOS and Linux (amd64 and arm64), with an SPDX SBOM and `SHA256SUMS`. Check a download with `sha256sum -c SHA256SUMS --ignore-missing`.

Pre-releases such as `v1.2.3-rc.1` are not tagged `latest`.

To run a fixed release, clone its tag and set the version without the `v`:

```sh
git clone --branch v1.2.3 https://github.com/tushardhara/nomiso.git
echo NOMISO_VERSION=1.2.3 >> nomiso/.env
```
