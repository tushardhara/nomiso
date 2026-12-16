# Self-host Nōmiso for your team

Claude and ChatGPT reach Nōmiso from the internet. So a team install needs a public https address and real email for sign-in codes. This guide puts the [quickstart](quickstart.md) install on a server behind [Caddy](https://caddyserver.com/), a web server that gets https certificates by itself.

## What you need

- A Linux server with Docker and Compose 2.24 or newer.
- A domain name for it, such as `nomiso.example.com`, pointing at the server.
- Ports 80 and 443 open to the internet, for Caddy.
- Caddy installed on the server.
- A way to send email: an SMTP account or [Resend](https://resend.com/). See [mail.md](mail.md).

You do not need an AI provider. You can add one later ([models.md](models.md)).

## 1. Install and configure

On the server:

```sh
git clone https://github.com/tushardhara/nomiso.git
cd nomiso
cp env.example .env
```

Edit `.env` and set at least these. If a line starts with `#`, remove the `#`.

```sh
NOMISO_PUBLIC_URL=https://nomiso.example.com
NOMISO_CLIENT_IP_HEADER=X-Forwarded-For
NOMISO_ORG_NAME=Example Team
NOMISO_TIMEZONE=Europe/Berlin
```

Then add your mail settings, as [mail.md](mail.md) describes. Every setting is in [configuration.md](configuration.md). Never commit `.env`.

## 2. Start Nōmiso

```sh
docker compose up -d --wait
```

Nōmiso listens on `127.0.0.1:8080` only. Nothing outside the server can reach it yet.

## 3. Put Caddy in front

> **Ask first:** this step makes Nōmiso reachable from the internet. Anyone can open the sign-in page. Only people you add or invite get a sign-in code.

Add this to your Caddyfile, with your domain name:

```text
nomiso.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

Reload Caddy. It gets a certificate when the domain points at the server and ports 80 and 443 are open. It also sets the `X-Forwarded-For` header and ignores any value a client sends ([Caddy docs](https://caddyserver.com/docs/caddyfile/directives/reverse_proxy)).

If Cloudflare proxies your domain, the last address in that header is Cloudflare's. Follow "Client IP" in [DEPLOY.md](DEPLOY.md) instead.

## 4. Add yourself and check

```sh
docker compose exec nomisod nomisod admin bootstrap alex alex@example.com
curl https://nomiso.example.com/healthz
```

The health check should show `"status":"ok"`. Then sign in at `https://nomiso.example.com/signin`. The code should arrive by email.

## 5. Invite your team

1. Invite teammates from `/admin` ([admin.md](admin.md)).
2. Each person connects their assistant ([connectors.md](connectors.md)).

## Recommended next

- Set `NOMISO_REQUIRE_DB=1` in `.env` now that the database exists, then run `docker compose up -d`. Nōmiso will then refuse to start on a missing database instead of starting empty.
- Schedule backups ([backup-restore.md](backup-restore.md)).
- Learn how to upgrade ([upgrade.md](upgrade.md)).

## What the container may do

nomisod runs as UID 10101, not root. The container has a read-only root filesystem, no Linux capabilities and `no-new-privileges`. Its port is published on 127.0.0.1 only. It writes only to `/data` and a small `/tmp`.

For a larger worked example (a shared host, Cloudflare in front and continuous backups to Cloudflare R2), see [DEPLOY.md](DEPLOY.md).
