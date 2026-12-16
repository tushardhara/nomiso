# Nōmiso cloud: supervised workspaces on one host

## Current availability

There is no public Nōmiso cloud and no public sign-up. Nobody can create a workspace for themselves.

What exists is an operator kit, [`deploy/cloud`](../deploy/cloud). An operator uses it to create each workspace by hand on one shared machine, for supervised internal validation. It is the smallest self-hostable version of the free cloud evaluation path in the [open-source PRD](PRD-oss.md), section 6.

There is no billing, subscription, price card or paywall, and there will not be any. A launch needs the owner's approval. The owner must approve the operating budget before any public launch. Until then, every limit on this page is a planning number.

Status on 16 Dec 2026: not ready for anyone outside the team. The operator can create isolated workspaces by hand, with token caps per workspace. There is no self-serve onboarding, and nobody has measured per-workspace resource use. The data policy is blank, and no budget is approved. [What is missing](#what-is-missing) and [Before any launch](#before-any-launch) list the open problems.

This page has two parts:

- For teams: [the isolation model](#isolation-model), [capacity and quotas](#capacity-and-quotas) and [the data and provider policy](#data-and-provider-policy).
- For the operator: [readiness](#readiness), [the kit](#the-kit), [host setup](#set-up-the-host-once), [the runbook](#runbook), [isolation tests](#isolation-tests) and [the cost model](#cost-model).

## Isolation model

A cloud workspace is one team that trusts each other. Workspaces share a machine. They do not share data, accounts or sign-ins.

### What each workspace has to itself

- Its own `nomisod` container (`nomiso-ws-<id>`). It runs as a non-root user (UID 10101), with a read-only root file system, every Linux capability dropped and `no-new-privileges`. Its limits are 0.5 CPU, 256 MiB of memory and 128 processes.
- Its own named volume (`nomiso-ws-<id>_data`), holding its own SQLite database: people, entries, search index, job queue, OAuth clients, tokens, sessions and invitations. No other container mounts it, and there are no host bind mounts.
- Its own Docker bridge network (`nomiso-ws-<id>_default`). Only that workspace and the proxy are on it. Docker blocks traffic between containers on different bridge networks unless a port is published ([docs.docker.com/engine/network/drivers/bridge](https://docs.docker.com/engine/network/drivers/bridge/), checked 15 Dec 2026). No workspace publishes a port. So a workspace cannot reach another one, and nothing outside the host reaches a workspace except through the proxy.
- Its own public URL, `https://<id>.<domain>`. That URL is its OAuth issuer and its MCP resource. Every token is stored with the MCP URL it was issued for, and `nomisod` refuses a token for any other audience. `/mcp` also refuses a request whose `Host` is neither its own nor loopback.
- Its own invitations, its own admins and its own limit of 5 people.

### What workspaces share

**A shared machine is not a dedicated machine.** A kernel or container-runtime flaw, or a mistake by the operator, could cross workspaces. Tell people this before they put research in a cloud workspace.

The workspaces share:

- the machine, its kernel and its Docker daemon;
- the `nomisod` image;
- the reverse proxy (Caddy) and its wildcard certificate;
- the operator's shared env file. It holds one mail sender for sign-in codes and invitations. If the operator provides one, it also holds one model API key.

With a shared model key, the model provider sees one account. Usage is attributed per workspace only inside each workspace's own database (`nomisod admin usage`), not at the provider.

### How routing is trusted

- The workspace id is made by `workspace.sh`: a `w` and 15 random hex characters. It is never taken from what someone typed.
- The proxy has one route per workspace, written by the provisioner, from `<id>.<domain>` to that workspace's container name.
- Any other host under the domain gets 404, and a host two labels deep gets no certificate.
- Plain HTTP on port 80 only redirects to HTTPS (308), for any host. Nothing is proxied over it.
- The proxy overwrites the `Nomiso-Client-IP` header that `nomisod`'s per-IP limits read, so a client cannot choose its own address.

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

### Rate and size limits

`nomisod` already has these limits, per workspace (from the code):

- 60 token-authenticated requests a minute per person (`/mcp` and `/api`).
- Per client IP: 30 a minute on `/authorize`, 60 on `/token` and 10 on `/register`. Also 100 client registrations an hour in all.
- Sign-in: 5 code emails an hour per address, and 30 sign-in form posts (an address or a typed code) an hour per client IP. Also 500 sign-ins an hour in all, 5 tries per code and 10 wrong codes a day per address.
- 20 invitations an hour per admin.
- At most 10 entries per capture. Title 140, body 1,500 and detail 8,000 characters. 1 MiB per `/mcp` or `/api/captures` request.

## Data and provider policy

The owner fills these in. Publish them before anyone outside the team signs up. Each is a decision for the owner, not for the operator.

- Where data is hosted: _TODO(owner): provider, region._
- Who operates it and who can read workspace data: _TODO(owner)._ The operator has shell access to the host and can read any volume.
- Sub-processors: _TODO(owner): the mail provider (sign-in codes and invitations), and the model provider if model jobs are on: what each receives (see [models.md](models.md))._
- Retention: _TODO(owner): how long a deleted workspace is kept (the recovery window, default 30 days), how long exports are kept, whether idle workspaces are suspended._
- Export and deletion: _TODO(owner): how a team asks for its export and for deletion, and how fast._
- Limits and changes: _TODO(owner): that the free evaluation has limits, which may change, and is not "free forever"._
- Contact for abuse and security reports: _TODO(owner)._

## Readiness

### What is built

| Area | State | Where |
|---|---|---|
| Isolation | One container, network and volume per workspace; non-root, read-only, no capabilities; CPU, memory and process limits | `deploy/cloud`, [Isolation model](#isolation-model) |
| People and workspaces | 5 people per workspace; capacity ceiling per host; `pause` refuses new workspaces | `NOMISO_MAX_PEOPLE`, `NOMISO_CLOUD_MAX_WORKSPACES` |
| Model spend per workspace | Daily cap 100,000 tokens; monthly cap 2,000,000; embeddings recorded and capped | [configuration.md](configuration.md) |
| Abuse limits | Per-IP limits on OAuth and on sign-in form posts; per-address and server-wide sign-in limits | [Rate and size limits](#rate-and-size-limits) |
| Lifecycle | Export, delete with a recovery window, purge | `workspace.sh` |
| Hosted mode | `NOMISO_HOSTED=1` refuses custom model and embedding endpoints | [configuration.md](configuration.md) |

### What is missing

These are needed before anyone outside the team is let in, or before the limits above can be called a budget.

| Need | Why it matters | Who |
|---|---|---|
| Self-serve sign-up with email verification and abuse checks | Today an operator creates each workspace by hand, and there is no abuse prevention for a public sign-up. A free path needs onboarding without the operator. | Engineering. The owner decides whether it is wanted. |
| Fleet-wide spend cap and budget alarm | Each workspace has a daily and a monthly token cap, but nothing adds workspaces up or alerts. The worst case is the number of workspaces times the monthly cap. | Engineering, after the owner sets a budget |
| Per-workspace cost report for the operator | Each workspace's `nomisod admin usage` is the only view. | Small: a `workspace.sh usage` loop |
| Storage limit per workspace | Nothing limits stored entries or database size. A workspace can grow its volume without bound. | Engineering |
| Idle suspension and a dormancy policy | Idle workspaces hold memory. | Engineering |
| Bring-your-own model key (BYOK) from the web | Lets teams pay their own model costs instead of the operator. | Engineering. The owner decides. |
| Cloud backups | There is no per-workspace backup prefix or credentials. Workspaces have exports only. The host's own backup, if any, is the operator's. | Operator and owner |
| Status page and AI connectivity check | Users cannot tell "AI is behind" from "AI is off". The in-app part is covered. | Engineering |
| Measured resource use (load tests) | Nobody has measured how many workspaces of which size fit on one machine: CPU, memory, disk, mail and tokens per workspace under idle, normal and heavy load. Do not rely on the per-workspace limits until it is measured. | A load run on the target host, with the owner's approval |
| Data and provider policy | Hosting region, operator access, sub-processors, retention, export and deletion, limits and abuse contact are all `TODO(owner)` in [Data and provider policy](#data-and-provider-policy). | Owner |
| Approved operating budget | Every limit on this page is a planning number until then. | Owner |

### Before any launch

1. The owner approves a budget, and the caps are set from it.
2. A paid live run of placement quality and cost on the chosen model.
3. A measured load run of one workspace on the target host.
4. The data and provider policy filled in and published.
5. Private vulnerability reporting turned on for the repository (owner, GitHub settings).

## The kit

The kit is in [`deploy/cloud`](../deploy/cloud):

| File | What it is |
| --- | --- |
| `workspace.sh` | The provisioner: create, list, health, upgrade, stop, start, export, delete, purge, pause, resume, reconnect. POSIX sh: every step is a `docker` or `docker compose` call, so it needs nothing built. |
| `workspace.compose.yaml` | One workspace as a Compose project `nomiso-ws-<id>`. `workspace.sh` fills it in; do not run it by hand. |
| `Caddyfile.example` | The shared reverse proxy: `<id>.<domain>` goes to that workspace, any other host gets 404. |
| `isolation-test.sh` | The end-to-end isolation test on a local Docker (opt-in). |
| `workspace_test.go` | Runs `workspace.sh` against a stub `docker` in `make check`. |

## Set up the host (once)

1. Install Docker with Compose 2.24 or newer.
2. Give Docker small address pools. Each workspace is a bridge network, and Docker's default address pools "use large subnets, which limits the number of networks you can create" ([docs.docker.com/engine/network](https://docs.docker.com/engine/network/), checked 15 Dec 2026). Set small subnets before creating many workspaces, in `/etc/docker/daemon.json`, then restart Docker:

   ```json
   { "default-address-pools": [ { "base": "10.200.0.0/16", "size": 24 } ] }
   ```

   That allows 256 networks. Pick a range that does not clash with your own networks.
3. Add DNS: a wildcard record, `*.cloud.example.com`, pointing at the host. Open only ports 80 and 443.
4. Create the state directory, owned by the operator account, mode 0700: `/var/lib/nomiso-cloud` (or `NOMISO_CLOUD_STATE`). It holds `inventory`, `routes/`, `exports/` and the shared env file.
5. Create the shared env file, `/var/lib/nomiso-cloud/shared.env`, mode 0600. `workspace.sh` refuses it if anyone can read it.
   - It holds `RESEND_API_KEY` and `NOMISO_MAIL_FROM`.
   - Only if the owner approved paying for model calls, it also holds `ANTHROPIC_API_KEY` and the `NOMISO_LLM_MODEL_*` names.
   - Never print it.
   - The template's own settings (URL, profile, people limit, token cap, proxy header) win over anything in it.
6. Run the proxy: Caddy with your DNS provider's module. Let's Encrypt issues a wildcard certificate only by the DNS challenge ([caddyserver.com/docs/automatic-https](https://caddyserver.com/docs/automatic-https), checked 15 Dec 2026). Copy `Caddyfile.example`, fill in its `tls` block, and run it with the routes directory mounted read-only:

   ```sh
   docker run -d --name nomiso-cloud-proxy --restart unless-stopped -p 80:80 -p 443:443 \
     -e NOMISO_CLOUD_DOMAIN=cloud.example.com \
     -v /etc/nomiso-cloud/Caddyfile:/etc/caddy/Caddyfile:ro \
     -v /var/lib/nomiso-cloud/routes:/etc/caddy/workspaces:ro \
     -v caddy_data:/data -v caddy_config:/config \
     your-caddy-with-dns-module
   ```

   Why a wildcard certificate:
   - One certificate covers every workspace, and no certificate is issued per create. Let's Encrypt allows 50 new certificates per registered domain every 7 days ([letsencrypt.org/docs/rate-limits](https://letsencrypt.org/docs/rate-limits/), checked 15 Dec 2026).
   - Workspace ids stay out of the public Certificate Transparency logs ("To avoid leaking sensitive subdomains to Certificate Transparency (CT) logs, use a wildcard certificate", automatic-https).
   - On-demand TLS is not needed, as every host is known when it is created.

   The proxy writes no access log, because requests carry tokens.

   If the proxy container is ever recreated, it loses its network attachments. Then run `workspace.sh reconnect`.
7. Give `workspace.sh` its settings as environment variables. It never sources a file.

   ```sh
   export NOMISO_CLOUD_DOMAIN=cloud.example.com
   export NOMISO_CLOUD_IMAGE=ghcr.io/tushardhara/nomiso:1.2.3   # a pinned release
   # optional: NOMISO_CLOUD_STATE, NOMISO_CLOUD_SHARED_ENV, NOMISO_CLOUD_PROXY,
   # NOMISO_CLOUD_MAX_WORKSPACES (100), NOMISO_CLOUD_PURGE_DAYS (30),
   # NOMISO_CLOUD_LLM_DAILY_TOKENS (100000)
   ```

Run `workspace.sh` as the operator account, which is not a user of any workspace. Only one `workspace.sh` changes things at a time, because it takes a lock in the state directory.

## Runbook

### Create

```sh
deploy/cloud/workspace.sh create "Acme Research" ada ada@example.com
```

The organization name may hold A-Z, a-z, 0-9, spaces and `. , & ' ( ) -`, up to 60 characters. The admin's short name is a-z, 0-9 and `-`.

`create` refuses past the capacity ceiling and while paused. Otherwise it:

1. starts the container and waits until it is healthy;
2. runs `nomisod admin bootstrap` for the first admin;
3. attaches the proxy to the workspace's network;
4. writes the route and reloads the proxy;
5. prints the workspace's sign-in and MCP URLs.

If any step fails, it removes everything it made.

### Invite

The first admin signs in at `https://<id>.<domain>/signin` with the emailed code. Then they invite the team at `/admin`, up to 5 people with the admin included (see [admin.md](admin.md)). The operator does not invite people.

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

Compose recreates a container only if the image or template changed. `nomisod` applies database migrations when it starts. There is no downgrade: a migrated database needs the newer image. `start` also runs the current `NOMISO_CLOUD_IMAGE`.

### Stop and start

```sh
deploy/cloud/workspace.sh stop <id>     # its host answers 404; its data stays
deploy/cloud/workspace.sh start <id>
```

### Export

```sh
deploy/cloud/workspace.sh export <id>
```

It writes `exports/<id>/<UTC time>.db`, mode 0600. It uses `nomisod admin backup` in a one-off container on the workspace's volume. That makes a verified, consistent copy of the database, safe while the workspace runs.

An image without that command (older than the portability change) makes `export` refuse, and say so.

An export holds personal data: names, addresses, research and hashed sign-in tokens. Give it only to the workspace's admin, by a private channel.

### Delete

```sh
deploy/cloud/workspace.sh delete <id>              # exports first; stops if the export fails
deploy/cloud/workspace.sh delete <id> -no-export   # only when an export is not wanted or not possible
```

Delete takes the host off the proxy (404 from then on). It stops and removes the container and its network, so no session, token or job of the workspace runs any more. Then it marks the workspace deleted.

The volume stays for the recovery window. Until the workspace is purged, `start <id>` brings it back, data and sign-ins included.

### Purge

```sh
deploy/cloud/workspace.sh purge               # every workspace deleted at least NOMISO_CLOUD_PURGE_DAYS (30) ago
deploy/cloud/workspace.sh purge -days 0       # every deleted workspace, now
```

Purge removes the volume and that workspace's exports. Nothing of it is left on the host, and a purged workspace no longer counts toward the ceiling. Run it daily from cron.

Retention of exports and backups:

- Exports stay in `exports/<id>/` until that workspace is purged (deleted plus the recovery window). Nothing else deletes them.
- There are no other cloud backups. If the operator backs up the host, those copies keep deleted workspaces for as long as that backup's own retention. The owner's policy must state it.

### Pause, resume, reconnect

```sh
deploy/cloud/workspace.sh pause       # refuse new workspaces (budget or capacity)
deploy/cloud/workspace.sh resume
deploy/cloud/workspace.sh reconnect   # attach the proxy and write every active route again
```

## Isolation tests

### In `make check`: two servers in one process

`internal/server/isolation_test.go` runs two complete `nomisod` handlers in one process. They have separate databases, different public URLs and the same first admin (same name, address and id). It checks that:

- workspace A's OAuth access token and CLI token work on A and get 401 on B's `/mcp` and `/api/me` (403 on `/mcp` when the request names A's host);
- a credential stored in B but issued for A's resource gets 401;
- A's web session cookie is host-only, works on A and sends B's `/` and `/admin` to sign-in;
- B's search never returns A's entries;
- entry 1 exists in both, and each reads its own;
- each job queue holds only its own place jobs;
- the database files differ.

### In `make check`: the provisioner

`deploy/cloud/workspace_test.go` runs `workspace.sh` against a stub `docker`. It checks:

- argument and setting validation before any change;
- the capacity ceiling and pause;
- the rollback of a failed create;
- the refused export and delete, and `delete -no-export`;
- the recovery window and purge;
- that the template has no published ports, no bind mounts and the lock-down settings, and that its client-IP header is the one the route writes.

### Opt-in, on a Docker host

`sh deploy/cloud/isolation-test.sh` builds this checkout and runs Caddy from `Caddyfile.example` with its internal CA. It creates two workspaces and checks that:

- each host answers as its own workspace, and unknown hosts get 404;
- A's session fails on B's host;
- both containers run as UID 10101 with the limits applied and one volume each;
- A cannot reach B by name or address;
- the ceiling and pause refuse a create;
- stop and start keep a session;
- delete first exports a SQLite copy that holds B's admin and nothing of A's;
- the volume stays after delete, and purge removes it.

It removes everything it made.

Last run: 15 Dec 2026, Docker 29.10.1 (Docker Desktop, linux/arm64), Caddy 2.11.9: PASS. The build under test included `nomisod admin backup` and `NOMISO_HOSTED`.

### Not covered yet

- OAuth tokens through the real proxy (covered in process only).
- A's authorization code or refresh token at B's `/token`, and revoked credentials across workspaces.
- Restoring a workspace from its export.
- More than two workspaces on one proxy (the ceiling defaults to 100).
- Load and density.

## Cost model

These are planning estimates, not bills. They are scenarios from the [open-source PRD](PRD-oss.md), section 6, "Cost model (planning only)". They are not measured and not a promise.

- Per active workspace-month: hosting ₹100–150, low-cost model calls ₹60–65, sign-in email and backups ₹2–10. That is about ₹162–225 in all.
- 100 active workspace-months: about ₹16,200–22,500.
- They leave out engineering time, taxes, idle capacity and incidents.
- Model prices change. Confirm them at [claude.com/pricing](https://claude.com/pricing) on the day.

The token caps bound the model part. At the measured place prompt, a call uses about 5,900 tokens and reserves 17,300. So 2,000,000 tokens a month is about 335 placements. The price depends on the model chosen ([cost-benchmark.md](cost-benchmark.md)).

Before widening beyond internal validation:

1. Measure real CPU, memory, disk, mail and token use per workspace under idle, normal and heavy load.
2. Set monthly and fleet-wide caps.
3. Get the owner's budget approval.
