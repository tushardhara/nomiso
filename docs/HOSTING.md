# Hosting: the M0 stub on a shared host

**Status: installed and verified on 9 Dec 2026.** The exact commands are in [`deploy/vps/README.md`](../deploy/vps/README.md). What happened is in the install record at the end of this file.

**This repo is public.** It describes the setup only in general terms:
- **Private:** the host name, the server address, the neighbouring app and its paths, and the install details. They are in `~/nomiso-private/` on Tushar's Mac, outside any repo.
- **Repo:** the shape of the private values, in [`deploy/vps/site.env.example`](../deploy/vps/site.env.example).

## What and where

| | |
|---|---|
| Address | A subdomain on a team domain, behind Cloudflare. The connector URL is `https://<host>/mcp`, sent to the founders privately |
| Server | A VPS that already runs another app. That app's Caddy serves ports 80 and 443 from its own Docker Compose project |
| What runs | The M0 stub (`m0/stub`) only: dummy data, held in memory. M1's `nomisod` is planned beside it as its own Compose project, with its own host name, networks and Caddy block: [`docs/DEPLOY.md`](DEPLOY.md) |
| Folder | `/opt/nomiso`, with its own Compose project, `nomiso` |

```
Claude / ChatGPT
  → Cloudflare (proxied, SSL mode Full (strict))
  → the host's existing Caddy on :443        (another Compose project)
  → Docker network nomiso_access (internal)
  → nomiso:8080                               (/opt/nomiso, project "nomiso")
```

## Server layout

| Path | What it is |
|---|---|
| `/opt/nomiso/compose.yaml` | `deploy/vps/compose.yaml` |
| `/opt/nomiso/.env` | `NOMISO_HOST` only. Not secret, but not in the repo |
| `/opt/nomiso/build/` | `Dockerfile` and the `nomiso-m0-stub` binary, cross-compiled on the Mac |
| `/opt/nomiso/REVISION` | The git commit the binary was built from |
| `/opt/nomiso/Caddyfile.fragment` | The block that step 8 appends, with the real host name filled in |
| `/opt/nomiso/nomiso.env` | Test passphrases. Mode 0600, owner root. Only Tushar types into it |
| `/opt/nomiso/data/` | The stub's logs: `calls.jsonl`, `oauth.jsonl`, `http.jsonl`. Owner 10100, mode 0700 |
| `/opt/nomiso/backups/<UTC time>/` | Copies of the proxy's Caddyfile and Compose override, taken before each change. Mode 0700 |

The Docker objects are:
- network `nomiso_access` (internal),
- image `nomiso-m0-stub:m0`,
- container `nomiso-nomiso-1`.

## How the neighbour app stays unaffected

- **No host ports.** Only the proxy can reach the stub.
- **Internal network.** The stub has no route out, and it needs none. Joining an internal network cannot move the proxy's default gateway. Docker says the gateway "may change whenever a container's network connections change", but an internal network has "no default route" ([docker network create](https://docs.docker.com/reference/cli/docker/network/create/), [networking](https://docs.docker.com/engine/network/), checked 9 Dec 2026).
- **Hard limits:**
  - 256 MB memory, 0.5 CPU, 64 processes;
  - read-only root filesystem, all capabilities dropped, `no-new-privileges`;
  - UID 10100. Step 0 checks that no other container uses it.

  Tested locally on 9 Dec 2026. Healthy behind Caddy 2.11.7. No route out. Root filesystem read-only. 401 with `resource_metadata`.
- **Separate Compose project.** `docker compose` in `/opt/nomiso` can't touch the neighbour's containers, and the reverse holds too.
- **No Caddy access log for this host.** These requests carry bearer tokens.
- **No secret files are read.** Compose validation in the proxy's directory uses `--no-env-resolution`, so it never reads the neighbour's env files.

## What changes on the proxy's side: exactly two things

1. **The proxy joins `nomiso_access`** (step 6).
   - **Live:** `docker network connect`. No restart. The check proves it, because the proxy's container ID and start time must stay the same.
   - **Recorded:** four lines are added to the proxy's Compose override, so a future recreation keeps the network. No `docker compose up` is run.

     ```yaml
     services:
       caddy:                 # the proxy service
         networks:
           nomiso_access: {}  # added; existing entries stay
     networks:
       nomiso_access:         # added; existing entries stay
         external: true
         name: nomiso_access
     ```
2. **Caddyfile append** (step 8). [`deploy/vps/Caddyfile.fragment`](../deploy/vps/Caddyfile.fragment), with the real host name filled in, is appended to the proxy's Caddyfile:
   - in place, which keeps a bind mount's inode, owner and mode;
   - then validated;
   - then `caddy reload`, which is graceful and not a restart.

   The block is:

   ```
   # BEGIN nomiso ...
   <host> {
       encode zstd gzip
       reverse_proxy nomiso:8080
   }
   # END nomiso
   ```

Nothing else in the neighbour's directory is written. Backups go to `/opt/nomiso/backups`. The proxy and the neighbour app are never restarted, and the neighbour is not deployed during the install.

## Cloudflare DNS record

Tushar adds it, **before** the Caddyfile step:

| Type | Name | Content | Proxy status | TTL |
|---|---|---|---|---|
| A | the subdomain | the server's IP | Proxied | Auto |

Add no AAAA record. The zone stays on **Full (strict)**. Caddy gets its certificate over HTTP on port 80.

## Server steps

The exact commands and the rollback for each step are in `deploy/vps/README.md`.

| # | Step | Touches the proxy? | Rollback |
|---|---|---|---|
| 0 | Read-only checks: architecture, memory, disk, Docker and Compose versions, containers and their UIDs, networks, the proxy's Caddyfile and override, DNS | no (read-only) | none needed |
| 1 | Baseline check, run twice | no (read-only) | none needed |
| 2 | Copy files to `/opt/nomiso`, write `.env`, fill in the host in the fragment | no | `rm -rf /opt/nomiso` |
| 3 | Tushar types the passphrases into `/opt/nomiso/nomiso.env` | no | delete the file |
| 4 | `docker network create --internal nomiso_access` | no | `docker network rm` |
| 5 | Build and start the stub | no | `docker compose down --rmi local` |
| 6 | The proxy joins `nomiso_access`: live connect, then the override entry | **yes, 1 of 2** | disconnect; restore the override from backup |
| 7 | Cloudflare DNS record (Tushar) | no | delete the record |
| 8 | Caddyfile: validate the candidate, append, validate, reload | **yes, 2 of 2** | restore from backup, validate, reload |
| 9 | Verify `/healthz` and the OAuth metadata, then the final check | no (read-only) | none needed |

## Before and after check

`deploy/vps/check.sh` runs from the Mac and is read-only. The neighbour URLs come from the private `site.env`. It records:
- each neighbour URL's status and redirect target, both through Cloudflare and direct to the origin;
- every running container's ID, start time, restart count and health;
- the proxy's networks.

Run it before the first step, then after each step, and diff the two. **If a neighbour line changes, that step is rolled back at once.**

Keep the output files out of the repo, because they name the host.

## Backups

- **No durable state.** The stub keeps entries, sign-ins and registered clients in memory, as designed for M0. A restart, a redeploy or a server reboot loses them, and each founder then reconnects, or removes and re-adds, their connector. The fixed address only removes the quick tunnel's "new URL every run" problem.
- **Logs.** `/opt/nomiso/data` holds dummy data only, and no tokens or passphrases. After each test session, copy it to `m0-results/raw/` on the Mac. That folder is gitignored, and `go run ./m0/summarize` reads it.
- **The proxy's files.** Before each change, a timestamped copy goes to `/opt/nomiso/backups/`.
- **`nomiso.env`** is not backed up. To rebuild it, type the passphrases again.

## Risks and notes

- **Public and discoverable.** Certificate transparency logs publish every new certificate's hostname, so expect scanners. The stub has no sign-in rate limit and stores passphrases as plain SHA-256 (M0 report, M1 items 8–9). Mitigations:
  - passphrases of 20 or more random characters;
  - stop the stub between test sessions;
  - remove it after M0.

  The data is dummy, so the worst case is fake entries or a full 256 MB container.
- **Cloudflare sees the traffic.** In proxied mode it terminates TLS, so it sees requests, bearer tokens included. It is fine for dummy data. Decide again before any real data in M1.
- **If Cloudflare blocks Claude or ChatGPT.** Look in Security → Events, filtered by the stub's host. There are two fixes, and the owner chooses:
  - **(a) A Cloudflare rule.** A WAF custom rule cannot skip Bot Fight Mode: "You cannot bypass or skip Bot Fight Mode using WAF custom rules or Page Rules". An IP Access rule (Allow) for the provider's published egress ranges does stop it from triggering. Take those ranges from the provider's docs on the day. The AI crawler and agent "Block" applies to the whole zone. Sources: [Bot Fight Mode](https://developers.cloudflare.com/bots/get-started/bot-fight-mode/), [AI bots](https://developers.cloudflare.com/bots/additional-configurations/block-ai-bots/), checked 9 Dec 2026.
  - **(b) DNS-only for this one record.** Caddy already has a real certificate, so HTTPS keeps working. This exposes the origin IP for this name.
- **Recreating the proxy later.** If someone recreates the proxy with a full `docker compose up -d`, it comes back on `nomiso_access`, because the override names it.

## Remove it all

Run these in this order, after `. deploy/vps/remote.sh` and `TS=$(date -u +%Y%m%d-%H%M%S)`.

**Never delete the `nomiso_access` network while the proxy's override still names it.** Compose would then fail on the missing external network the next time it starts the proxy.

**1. Keep the logs:**

```sh
scp "$SERVER:/opt/nomiso/data/*.jsonl" m0-results/raw/
```

**2. Cut the nomiso block out of the Caddyfile.** First build a candidate without the block, show the diff and validate it:

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
cd "$PROXY_DIR"
install -d -m 0700 /opt/nomiso/backups/$TS
cp -p "$PROXY_CADDYFILE" /opt/nomiso/backups/$TS/Caddyfile
awk '/^# BEGIN nomiso/{skip=1} !skip{print} /^# END nomiso/{skip=0}' "$PROXY_CADDYFILE" > /opt/nomiso/backups/$TS/Caddyfile.next
diff "$PROXY_CADDYFILE" /opt/nomiso/backups/$TS/Caddyfile.next || true
proxy=$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")
docker run --rm --network none ${PROXY_ENV_FILE:+--env-file "$PROXY_DIR/$PROXY_ENV_FILE"} \
  -v /opt/nomiso/backups/$TS/Caddyfile.next:/etc/caddy/Caddyfile:ro \
  "$(docker inspect -f '{{.Config.Image}}' "$proxy")" caddy validate --config /etc/caddy/Caddyfile
EOF
```

Only if the diff removes just the nomiso block and the result is valid, install it in place, validate and reload:

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
test -s /opt/nomiso/backups/$TS/Caddyfile.next
cat /opt/nomiso/backups/$TS/Caddyfile.next > "$PROXY_DIR/$PROXY_CADDYFILE"
proxy=$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")
docker exec "$proxy" caddy validate --config /etc/caddy/Caddyfile
docker exec "$proxy" caddy reload --config /etc/caddy/Caddyfile
EOF
```

**3. Delete the DNS record** in Cloudflare.

**4. Take the network out of the override.** Build the candidate, show the diff and validate it:

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
cd "$PROXY_DIR"
cp -p "$PROXY_OVERRIDE" /opt/nomiso/backups/$TS/override.yaml
sed -e '/^      nomiso_access: {}$/d' -e '/^  nomiso_access:$/,/^    name: nomiso_access$/d' "$PROXY_OVERRIDE" > /opt/nomiso/backups/$TS/override.yaml.next
diff "$PROXY_OVERRIDE" /opt/nomiso/backups/$TS/override.yaml.next || true
docker compose -f "$PROXY_COMPOSE" -f /opt/nomiso/backups/$TS/override.yaml.next config --quiet --no-env-resolution
echo candidate valid
EOF
```

Then install it in place:

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
test -s /opt/nomiso/backups/$TS/override.yaml.next
cat /opt/nomiso/backups/$TS/override.yaml.next > "$PROXY_DIR/$PROXY_OVERRIDE"
cd "$PROXY_DIR" && docker compose config --quiet --no-env-resolution
EOF
```

**5. Disconnect the proxy from the network.** This is live and needs no restart:

```sh
remote <<'EOF'
docker network disconnect nomiso_access "$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")"
EOF
```

**6. Stop the stub and delete its image, then the network:**

```sh
remote <<< 'cd /opt/nomiso && docker compose down --rmi local && docker network rm nomiso_access'
```

**7. Delete the folder.** Copy `/opt/nomiso/backups` off the server first if you want to keep it:

```sh
remote <<< 'rm -rf /opt/nomiso'
```

**8. Run the check and diff it against the baseline.**

## Later: sign-in email (M1, not done)

M1 sends sign-in email through Resend. **Nothing here is set up in M0.** What Resend needs, from its docs (checked 9 Dec 2026):
- Each sending domain or subdomain is verified on its own. The records to add are shown in the domain's **Records** tab in Resend, and the values must match exactly.
- **DKIM and SPF:** `TXT` records, plus `MX` or `CNAME`, for the Return-Path. The Return-Path defaults to `send.<domain>`, so here that is `send.<stub host>`.
- **DMARC:** a `TXT` record at `_dmarc`. It is recommended after verification, not required. Start with `p=none`.

In Cloudflare these are DNS-only: MX and TXT records can't be proxied. Leave the parent domain's own SPF and DMARC records alone.

Sources: [add a domain](https://resend.com/docs/add-a-domain), [DMARC](https://resend.com/docs/dashboard/domains/dmarc).

## Install record

Host details are private. This record keeps only what is safe in a public repo.

**9 Dec 2026, about 13:30–15:20 UTC.** Steps 0 to 9 of `deploy/vps/README.md` were run one at a time, each approved by Tushar. The stub binary was built from `92c9fa0`. The server's `REVISION` file shows `8d60b6a`, the same commit before a rebase that only added another docs commit underneath.

- **Step 0** found one difference from the plan. The planned UID, 10003, was already in use by another container. The stub runs as **10100**, checked to be unused by any container, user, group or file (`945e503`).
- **Step 1:**
  - The first baseline silently dropped two container lines. On this host's Docker, `{{.State.Health}}` errors for containers without a healthcheck, and the proxy has none.
  - `check.sh` was fixed to fail loudly instead (`92c9fa0`).
  - The baseline was then run twice, and the runs were identical.
- **Step 3:** the passphrases were generated on the server from `/dev/urandom` (24 characters each) and written straight to `nomiso.env`, at Tushar's request. Only the mode and the line count were printed.
- **Steps 2 to 8:** every neighbour line stayed the same after each step.
  - The proxy's container ID and start time never changed, so it never restarted.
  - The only differences were the expected ones: the new nomiso container, and `nomiso_access` in the proxy's networks.
  - The override gained exactly 4 lines, and the Caddyfile only the nomiso block. Both kept their owner and mode, and both were validated before use.
  - The certificate was issued on the first attempt, over `http-01` through the proxied Cloudflare record.
- **Step 9:**
  - Through Cloudflare, `/healthz` returns 200 and the OAuth metadata is correct.
  - `/mcp` without a token returns 401 with `resource_metadata`.
  - The stub uses about 3 MB of its 256 MB limit.
- **Claude pilot** (runbook step 0.5):
  - The connector was added. The server supplied the name, OAuth was detected, and the client registered itself automatically (DCR).
  - Claude registered with `client_secret_post`, sent `resource` matching `<host>/mcp`, and used PKCE S256.
  - Sign-in succeeded, and the token was issued with `offline_access read write`.
  - One `nomiso sync` made **exactly one** `sync_research` call, which was saved as `tushar`. Its user agent was `Claude-User`.
  - Cloudflare did not block it, so neither Cloudflare fix was needed.
- **Scanners:** within the first hour, requests for `/.env`, `/.git/HEAD`, `/.ssh/id_rsa`, `backup.sql` and similar arrived, as expected once a certificate is logged. All got 404. This is why passphrases are long and the stub is stopped between sessions.

Backups of the proxy's two files, taken before each change, are in `/opt/nomiso/backups/` on the server.
