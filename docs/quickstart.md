# Quickstart: run Nōmiso on your machine

One container, one volume, reachable only from this machine. You need Docker with Compose 2.24 or newer. You do not need a domain, an email service or an API key: email is written to a mailbox inside the volume, and no LLM is called.

## 1. Start

```sh
git clone https://github.com/tushardhara/nomiso.git
cd nomiso
cp env.example .env    # optional: team name, time zone; every setting may stay empty
docker compose up -d
docker compose ps      # healthy within a few seconds
```

Compose pulls the released image `ghcr.io/tushardhara/nomiso`. If it cannot pull it, Compose builds this checkout instead. `docker compose up -d --build` always builds the checkout. To run a fixed release, clone its tag and set the version without the `v`:

```sh
git clone --branch v1.2.3 https://github.com/tushardhara/nomiso.git
echo NOMISO_VERSION=1.2.3 >> nomiso/.env
```

nomisod listens on `127.0.0.1:8080`. Its data is in the Compose volume `data`: the database and the development mailbox, `/data/mail`. `docker compose down` keeps the volume; `docker compose down -v` deletes it.

## 2. Load fictional data (optional)

To look around with something in it, load the made-up dataset: three fictional people, their entries and threads. Do this on a new install, before you add anyone:

```sh
docker compose exec nomisod nomisod admin seed
```

The command loads nothing into a database that already has other people, so it cannot mix with a real team's data. To start again from empty, run `docker compose down -v` and then `docker compose up -d`.

## 3. Add yourself as the first admin

There is no sign-up page. The first admin is added from the server:

```sh
docker compose exec nomisod nomisod admin bootstrap alex alex@example.com
```

The name uses a-z, 0-9 and `-`. The command works only while there is no admin. After you sign in, invite teammates from <http://localhost:8080/admin> ([admin.md](admin.md)). `nomisod admin person list` shows everyone.

## 4. Sign in

1. Open <http://localhost:8080/signin> and enter your address.
2. Read the newest email in the development mailbox:

   ```sh
   docker compose exec nomisod sh -c 'cat "$(ls -1t /data/mail/* | head -n 1)"'
   ```

3. Type the 6-digit code into the waiting tab.

Chrome and Firefox keep the sign-in cookie on `http://localhost`.

## 5. Connect Claude, ChatGPT and the CLI

Claude and ChatGPT reach the server from the internet, so it needs a public https address. You need:

- a domain name for the host, such as `nomiso.example.com`;
- a TLS reverse proxy (Caddy, nginx, Traefik or a tunnel) that forwards it to `127.0.0.1:8080`;
- in `.env`: `NOMISO_PUBLIC_URL=https://nomiso.example.com`, and `NOMISO_CLIENT_IP_HEADER` set to the header your proxy writes the client address to (`X-Forwarded-For` for Caddy);
- real email, so sign-in codes and invitations reach people ([mail.md](mail.md)): for Resend, `RESEND_API_KEY` and `NOMISO_MAIL_FROM` in `.env`; for SMTP, `NOMISO_MAIL_PROVIDER=smtp`, `NOMISO_MAIL_FROM` and the `NOMISO_SMTP_*` settings. Then the development mailbox is no longer used.

Run `docker compose up -d` to apply changes to `.env`. Then follow [connectors.md](connectors.md) to add the connector and the `nomiso` CLI. Every setting is in [configuration.md](configuration.md). For a worked example of an install behind Caddy and Cloudflare, with continuous backups to R2, see [DEPLOY.md](DEPLOY.md) and [BACKUP.md](BACKUP.md). It uses its own kit in `deploy/nomisod/`.

## Upgrade

1. Back up. Stop the server so the database is complete in one file, then copy the volume out:

   ```sh
   docker compose stop
   docker compose cp nomisod:/data ./nomiso-data-copy
   docker compose start
   ```

   If `nomiso-data-copy` holds a `nomiso.db-wal` file, the server did not stop cleanly. Start and stop it once more, then copy again.

   Or, without stopping it: `docker compose exec nomisod nomisod admin backup -out /data/before-upgrade.db`, a checked copy inside the volume ([backup-restore.md](backup-restore.md)). Copy it off the machine too.

2. Move to the new version:
   - release image: set `NOMISO_VERSION` in `.env` to the new release, then run `docker compose pull`;
   - source build: run `git pull`, then `docker compose build`.

3. Run `docker compose up -d`. nomisod applies its database migrations when it starts, and it does not start if one fails. `docker compose logs nomisod` shows why.

There is no downgrade. To go back, set the old version and restore the backup:

```sh
docker compose stop
docker compose run --rm --no-deps -T --entrypoint sh nomisod \
  -c 'rm -f /data/nomiso.db /data/nomiso.db-wal /data/nomiso.db-shm && cat > /data/nomiso.db' \
  < nomiso-data-copy/nomiso.db
docker compose start
```

## Versions and platforms

Each release `vX.Y.Z` publishes:

- **Image:** `ghcr.io/tushardhara/nomiso:X.Y.Z`, also tagged `X.Y` and `latest`, for linux/amd64 and linux/arm64. It carries SBOM and provenance attestations.
- **Binaries:** `nomiso` (the CLI) and `nomisod` for macOS and Linux, amd64 and arm64, on the GitHub release. The release also has an SPDX SBOM and `SHA256SUMS`. Check a download with `sha256sum -c SHA256SUMS --ignore-missing`.
- **Source:** Go 1.26. `make check` must pass, and `make build` builds both binaries.

Pre-releases such as `v1.2.3-rc.1` are not tagged `latest`.

## What the container is allowed to do

nomisod runs as UID 10101, not root. The container has a read-only root filesystem, no Linux capabilities and `no-new-privileges`, and its port is published on 127.0.0.1 only. It writes only to `/data` and a small `/tmp`.
