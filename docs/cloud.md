# Nōmiso cloud: supervised workspaces on one host

**Status: internal validation only.** This is the smallest self-hostable version of the free cloud evaluation path (open-source PRD section 6): an operator creates each workspace by hand on one shared machine. There is no public signup, billing, subscription, price card or paywall, and there will not be any. **The owner must approve the operating budget before any public launch**, and the limits below are planning numbers until then.

The kit is in [`deploy/cloud`](../deploy/cloud):

| File | What it is |
| --- | --- |
| `workspace.sh` | The provisioner: create, list, health, upgrade, stop, start, export, delete, purge, pause, resume, reconnect. POSIX sh: every step is a `docker` or `docker compose` call, so it needs nothing built. |
| `workspace.compose.yaml` | One workspace as a Compose project `nomiso-ws-<id>`. `workspace.sh` fills it in; do not run it by hand. |
| `Caddyfile.example` | The shared reverse proxy: `<id>.<domain>` goes to that workspace, any other host gets 404. |
| `isolation-test.sh` | The end-to-end isolation test on a local Docker (opt-in). |
| `workspace_test.go` | Runs `workspace.sh` against a stub `docker` in `make check`. |

## Isolation model, in plain words

A cloud workspace is one team that trusts each other. Workspaces share a machine. They do not share data, accounts or sign-ins.

**What each workspace has to itself:**

- its own `nomisod` container (`nomiso-ws-<id>`), running as a non-root user (UID 10101), with a read-only root file system, every Linux capability dropped, `no-new-privileges`, and limits of 0.5 CPU, 256 MiB of memory and 128 processes;
- its own named volume (`nomiso-ws-<id>_data`) holding its own SQLite database: people, entries, search index, job queue, OAuth clients, tokens, sessions and invitations. No other container mounts it, and there are no host bind mounts;
- its own Docker bridge network (`nomiso-ws-<id>_default`). Only that workspace and the proxy are on it. Docker blocks traffic between containers on different bridge networks unless a port is published ([docs.docker.com/engine/network/drivers/bridge](https://docs.docker.com/engine/network/drivers/bridge/), checked 15 Dec 2026), and no workspace publishes a port, so a workspace cannot reach another one and nothing outside the host reaches a workspace except through the proxy;
- its own public URL, `https://<id>.<domain>`. That URL is its OAuth issuer and its MCP resource. Every token is stored with the MCP URL it was issued for, and `nomisod` refuses a token for any other audience. `/mcp` also refuses a request whose `Host` is neither its own nor loopback;
- its own invitations, its own admins and its own limit of 5 people.

**What the workspaces share:**

- the machine, its kernel and its Docker daemon. **A shared machine is not a dedicated machine.** A kernel or container-runtime flaw, or a mistake by the operator, could cross workspaces. Tell people this before they put research in a cloud workspace;
- the `nomisod` image;
- the reverse proxy (Caddy) and its wildcard certificate;
- the operator's shared env file: one mail sender for sign-in codes and invitations and, if the operator provides one, one model API key. With a shared key, the model provider sees one account; usage is attributed per workspace only inside each workspace's own database (`nomisod admin usage`), not at the provider.

**How routing is trusted:** the workspace id is made by `workspace.sh` (a `w` and 15 random hex characters), never taken from what someone typed. The proxy has one route per workspace, written by the provisioner, from `<id>.<domain>` to that workspace's container name; any other host under the domain gets 404, and a host two labels deep gets no certificate. Plain HTTP on port 80 only redirects to HTTPS (308), for any host; nothing is proxied over it. The proxy overwrites the `Nomiso-Client-IP` header that `nomisod`'s per-IP limits read, so a client cannot choose its own address.

The tests that check this are listed in [Isolation tests](#isolation-tests).

## Capacity and quotas

| Limit | Value | Where it is set |
| --- | --- | --- |
| People per workspace (enabled, invitations included) | 5 | `NOMISO_MAX_PEOPLE` in `workspace.compose.yaml`; enforced in the store for bootstrap, `person add`, invitations at `/admin` and enabling someone again. Disabling someone frees a place. |
| Workspaces per host | 100 (capacity ceiling) | `NOMISO_CLOUD_MAX_WORKSPACES`. Deleted workspaces count until they are purged. |
| New workspaces | can be paused | `workspace.sh pause` / `resume` |
| Model tokens per workspace per day | 100,000 (planning number) | `NOMISO_CLOUD_LLM_DAILY_TOKENS`, passed to `NOMISO_LLM_DAILY_TOKENS`. A call that could pass the cap is refused before it is sent; captured entries stay searchable. |
| Model tokens per workspace per calendar month | 2,000,000 (planning number) | `NOMISO_CLOUD_LLM_MONTHLY_TOKENS`, passed to `NOMISO_LLM_MONTHLY_TOKENS`: about 20 full days of the daily cap. Refused the same way; postponed jobs run again on the 1st. |
| CPU, memory, processes per workspace | 0.5 CPU, 256 MiB, 128 | `workspace.compose.yaml` |
| Container logs per workspace | 3 files of 10 MB | `workspace.compose.yaml` |

Rate and size limits that `nomisod` already has, per workspace (from the code):

- 60 token-authenticated requests a minute per person (`/mcp` and `/api`);
- per client IP: 30 a minute on `/authorize`, 60 on `/token`, 10 on `/register`; 100 client registrations an hour in all;
- sign-in: 5 code emails an hour per address, 30 sign-in form posts (an address or a typed code) an hour per client IP, 500 sign-ins an hour in all, 5 tries per code and 10 wrong codes a day per address;
- 20 invitations an hour per admin;
- at most 10 entries per capture; title 140, body 1,500 and detail 8,000 characters; 1 MiB per `/mcp` or `/api/captures` request.

**Not built yet** (needed before anyone outside the team is let in, or before the limits above can be called a budget):

- any cap across the whole fleet: each workspace has a daily and a monthly token cap, but nothing adds them up; the fleet's worst case is the number of workspaces times the monthly cap;
- a budget alarm and a per-workspace cost report for the operator (each workspace's `nomisod admin usage` is the only view);
- **backups** of cloud volumes: no per-workspace backup prefix or credentials; the operator's host backup is all there is;
- **idle suspension** and a dormancy policy;
- **abuse prevention for public signup**: there is no signup; the operator creates every workspace;
- limits on stored entries or database size per workspace;
- a workspace bringing its own model key (BYOK) from the web;
- **load tests**: how many workspaces of which size fit on one machine is not measured. Do not rely on the per-workspace limits until it is.

## Data and provider policy (the owner fills these in)

Publish these before anyone outside the team signs up. Each is a decision for the owner, not for the operator.

- **Where data is hosted:** _TODO(owner): provider, region._
- **Who operates it and who can read workspace data:** _TODO(owner)._ The operator has shell access to the host and can read any volume.
- **Sub-processors:** _TODO(owner): the mail provider (sign-in codes and invitations), and the model provider if model jobs are on: what each receives (see the model-provider docs)._
- **Retention:** _TODO(owner): how long a deleted workspace is kept (the recovery window, default 30 days), how long exports are kept, whether idle workspaces are suspended._
- **Export and deletion:** _TODO(owner): how a team asks for its export and for deletion, and how fast._
- **Limits and changes:** _TODO(owner): that the free evaluation has limits, which may change, and is not "free forever"._
- **Contact for abuse and security reports:** _TODO(owner)._

## Set up the host (once)

1. **Docker** with Compose 2.24 or newer.
2. **Address pools.** Each workspace is a bridge network, and Docker's default address pools "use large subnets, which limits the number of networks you can create" ([docs.docker.com/engine/network](https://docs.docker.com/engine/network/), checked 15 Dec 2026). Give Docker small subnets before creating many workspaces, in `/etc/docker/daemon.json`, then restart Docker:

   ```json
   { "default-address-pools": [ { "base": "10.200.0.0/16", "size": 24 } ] }
   ```

   That allows 256 networks. Pick a range that does not clash with your own networks.
3. **DNS.** A wildcard record, `*.cloud.example.com`, pointing at the host. Open only ports 80 and 443.
4. **State directory**, owned by the operator account, mode 0700: `/var/lib/nomiso-cloud` (or `NOMISO_CLOUD_STATE`). It holds `inventory`, `routes/`, `exports/` and the shared env file.
5. **Shared env file**, `/var/lib/nomiso-cloud/shared.env`, mode 0600 (`workspace.sh` refuses it if anyone can read it). It holds `RESEND_API_KEY` and `NOMISO_MAIL_FROM` and, only if the owner approved paying for model calls, `ANTHROPIC_API_KEY` and the `NOMISO_LLM_MODEL_*` names. Never print it. The template's own settings (URL, profile, people limit, token cap, proxy header) win over anything in it.
6. **The proxy.** Caddy with your DNS provider's module (Let's Encrypt issues a wildcard certificate only by the DNS challenge; [caddyserver.com/docs/automatic-https](https://caddyserver.com/docs/automatic-https), checked 15 Dec 2026). Copy `Caddyfile.example`, fill in its `tls` block, and run it with the routes directory mounted read-only:

   ```sh
   docker run -d --name nomiso-cloud-proxy --restart unless-stopped -p 80:80 -p 443:443 \
     -e NOMISO_CLOUD_DOMAIN=cloud.example.com \
     -v /etc/nomiso-cloud/Caddyfile:/etc/caddy/Caddyfile:ro \
     -v /var/lib/nomiso-cloud/routes:/etc/caddy/workspaces:ro \
     -v caddy_data:/data -v caddy_config:/config \
     your-caddy-with-dns-module
   ```

   Why a wildcard: one certificate covers every workspace, no certificate is issued per create (Let's Encrypt allows 50 new certificates per registered domain every 7 days; [letsencrypt.org/docs/rate-limits](https://letsencrypt.org/docs/rate-limits/), checked 15 Dec 2026), and workspace ids stay out of the public Certificate Transparency logs ("To avoid leaking sensitive subdomains to Certificate Transparency (CT) logs, use a wildcard certificate", automatic-https). On-demand TLS is not needed, as every host is known when it is created. The proxy writes no access log: requests carry tokens.

   If the proxy container is ever recreated, it loses its network attachments: run `workspace.sh reconnect`.
7. **Settings for `workspace.sh`**, as environment variables (it never sources a file):

   ```sh
   export NOMISO_CLOUD_DOMAIN=cloud.example.com
   export NOMISO_CLOUD_IMAGE=ghcr.io/tushardhara/nomiso:1.2.3   # a pinned release
   # optional: NOMISO_CLOUD_STATE, NOMISO_CLOUD_SHARED_ENV, NOMISO_CLOUD_PROXY,
   # NOMISO_CLOUD_MAX_WORKSPACES (100), NOMISO_CLOUD_PURGE_DAYS (30),
   # NOMISO_CLOUD_LLM_DAILY_TOKENS (100000)
   ```

Run `workspace.sh` as the operator account, which is not a user of any workspace. Only one `workspace.sh` changes things at a time (a lock in the state directory).

## Runbook

### Create

```sh
deploy/cloud/workspace.sh create "Acme Research" ada ada@example.com
```

The organization name may hold A-Z, a-z, 0-9, spaces and `. , & ' ( ) -`, up to 60 characters; the admin's short name is a-z, 0-9 and `-`. It refuses past the capacity ceiling and while paused. It starts the container and waits until it is healthy, runs `nomisod admin bootstrap` for the first admin, attaches the proxy to the workspace's network, writes the route and reloads the proxy, then prints the workspace's sign-in and MCP URLs. If any step fails, it removes everything it made.

### Invite

The first admin signs in at `https://<id>.<domain>/signin` with the emailed code and invites the team at `/admin` (up to 5 people, the admin included; see [admin.md](admin.md)). The operator does not invite people.

### List and health

```sh
deploy/cloud/workspace.sh list       # id, state, days in that state, created, organization; N of M used
deploy/cloud/workspace.sh health     # container state and health, route; exit 1 if an active one is not healthy
```

`health` suits a cron job or a monitor.

### Upgrade

Read the release notes, set `NOMISO_CLOUD_IMAGE` to the new pinned tag, then:

```sh
deploy/cloud/workspace.sh upgrade <id>    # one, to try it
deploy/cloud/workspace.sh upgrade all
```

Compose recreates a container only if the image or template changed; `nomisod` applies database migrations when it starts. There is no downgrade: a migrated database needs the newer image. `start` also runs the current `NOMISO_CLOUD_IMAGE`.

### Stop and start

```sh
deploy/cloud/workspace.sh stop <id>     # its host answers 404; its data stays
deploy/cloud/workspace.sh start <id>
```

### Export

```sh
deploy/cloud/workspace.sh export <id>
```

It writes `exports/<id>/<UTC time>.db`, mode 0600, with `nomisod admin backup` (a verified, consistent copy of the database, safe while the workspace runs) in a one-off container on the workspace's volume. An image without that command (older than the portability change) makes `export` refuse, and say so. An export holds personal data (names, addresses, research, hashed sign-in tokens): give it only to the workspace's admin, by a private channel.

### Delete

```sh
deploy/cloud/workspace.sh delete <id>              # exports first; stops if the export fails
deploy/cloud/workspace.sh delete <id> -no-export   # only when an export is not wanted or not possible
```

It takes the host off the proxy (404 from then on), stops and removes the container and its network, so no session, token or job of the workspace runs any more, and marks it deleted. **The volume stays** for the recovery window: `start <id>` brings the workspace back, data and sign-ins included, until it is purged.

### Purge

```sh
deploy/cloud/workspace.sh purge               # every workspace deleted at least NOMISO_CLOUD_PURGE_DAYS (30) ago
deploy/cloud/workspace.sh purge -days 0       # every deleted workspace, now
```

Purge removes the volume and that workspace's exports. Nothing of it is left on the host; a purged workspace no longer counts toward the ceiling. Run it daily from cron.

**Retention of exports and backups:** exports stay in `exports/<id>/` until that workspace is purged (deleted plus the recovery window); nothing else deletes them. There are no other cloud backups: if the operator backs up the host, those copies keep deleted workspaces for as long as that backup's own retention, which the owner's policy must state.

### Pause, resume, reconnect

```sh
deploy/cloud/workspace.sh pause       # refuse new workspaces (budget or capacity)
deploy/cloud/workspace.sh resume
deploy/cloud/workspace.sh reconnect   # attach the proxy and write every active route again
```

## Isolation tests

- **In `make check`** (`internal/server/isolation_test.go`): two complete `nomisod` handlers in one process, with separate databases, different public URLs and the same first admin (same name, address and id). Workspace A's OAuth access token and CLI token work on A and get 401 on B's `/mcp` and `/api/me` (403 on `/mcp` when the request names A's host); a credential stored in B but issued for A's resource gets 401; A's web session cookie is host-only, works on A and sends B's `/` and `/admin` to sign-in; B's search never returns A's entries; entry 1 exists in both and each reads its own; each job queue holds only its own place jobs; the database files differ.
- **In `make check`** (`deploy/cloud/workspace_test.go`): `workspace.sh` against a stub `docker`: argument and setting validation before any change, the capacity ceiling, pause, the rollback of a failed create, the refused export and delete, `delete -no-export`, the recovery window and purge; the template has no published ports, no bind mounts and the lock-down settings, and its client-IP header is the one the route writes.
- **Opt-in, on a Docker host** (`sh deploy/cloud/isolation-test.sh`): builds this checkout, runs Caddy from `Caddyfile.example` with its internal CA, creates two workspaces, and checks that each host answers as its own workspace, unknown hosts get 404, A's session fails on B's host, both containers run as UID 10101 with the limits applied and one volume each, A cannot reach B by name or address, the ceiling and pause refuse a create, stop and start keep a session, delete first exports a SQLite copy that holds B's admin and nothing of A's, the volume stays after delete, and purge removes it. It removes everything it made. Last run: 15 Dec 2026, Docker 29.10.1 (Docker Desktop, linux/arm64), Caddy 2.11.9: PASS, on the tree with every open PR merged (so with `nomisod admin backup` and `NOMISO_HOSTED`).

Not covered yet: OAuth tokens through the real proxy (covered in process only); A's authorization code or refresh token at B's `/token`, and revoked credentials across workspaces; restoring a workspace from its export; more than two workspaces on one proxy (the ceiling defaults to 100); load and density.

## Cost model (planning only)

From open-source PRD section 6, "Cost model (planning only)". These are scenario estimates, not measured bills, and not a promise:

- per active workspace-month: hosting ₹100–150, low-cost model calls ₹60–65, sign-in email and backups ₹2–10, about ₹162–225 in all; 100 active workspace-months about ₹16,200–22,500;
- they leave out engineering time, taxes, idle capacity and incidents. Model prices change: confirm them at [claude.com/pricing](https://claude.com/pricing) on the day.

Before widening beyond internal validation: measure real CPU, memory, disk, mail and token use per workspace under idle, normal and heavy load (PRD section 7), set monthly and fleet-wide caps, and get the owner's budget approval.
