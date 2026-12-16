# Self-host behind Caddy on a shared VPS

This runbook is for an admin adding Nōmiso to a Linux server that already runs other apps behind Caddy, with Cloudflare in front. It installs one `nomisod` container from the kit in [`deploy/nomisod/`](../deploy/nomisod/), with Litestream replicating the database to Cloudflare R2. For a server of its own, the simpler generic setup is in [self-host.md](self-host.md).

Other guides: a first try in [quickstart.md](quickstart.md), every setting in [configuration.md](configuration.md), people and invitations in [admin.md](admin.md), and connecting assistants in [connectors.md](connectors.md).

## Status

The kit and these steps ran end to end on a local machine on 10 Dec 2026, with a file replica in place of R2. Steps changed since then are listed in [What has been tested](#what-has-been-tested) as not re-run.

Read each step before you run it. Several touch the shared proxy. Steps marked (by hand) are for a person to do.

## Placeholders and private values

This repository is public, so it uses placeholders: `nomisod.example.com`, `203.0.113.10`, `<ACCOUNT_ID>` and `<BUCKET>`.

Your host name, server address, sending address, bucket and the proxy's paths go in a private `site.env`, outside any repository. Its default path is `~/nomiso-private/site.env`, or set `$NOMISO_SITE_ENV`. Its shape is [`deploy/nomisod/site.env.example`](../deploy/nomisod/site.env.example).

Secrets never go in that file. You type them on the server in step 5.

## What you need

- A Linux server with Docker Engine 25.0 or later, Docker Compose 2.30 or later, and about 512 MB of memory and 2 GB of disk to spare.
- Caddy, the reverse proxy that receives HTTPS traffic for the host's apps, already running there in its own Compose project and serving ports 80 and 443.
- A domain on Cloudflare, proxied, with SSL mode Full (strict).
- Email for sign-in: an SMTP account or a Resend sending domain ([mail.md](mail.md)).
- An R2 bucket ([BACKUP.md](BACKUP.md)). R2 is Cloudflare's object storage, and Litestream copies each database change there. This kit's image starts `nomisod` under Litestream, so replication is part of it.
- A workstation (macOS or Linux) with Docker Buildx and `ssh` to the server.
- Optional: an LLM provider key for the background jobs ([models.md](models.md)).

## How requests reach nomisod

```
browser, Claude, ChatGPT, the nomiso CLI
  → Cloudflare (proxied, Full (strict))
  → the host's existing Caddy on :443          (another Compose project)
  → Docker network nomisod_access (internal)
  → nomisod:8080, run by Litestream             (/opt/nomisod, project "nomisod")
  → Docker network nomisod_egress (bridge)  → mail, LLM provider, R2, client metadata documents
```

`nomisod` gets its own host name, folder, Compose project, networks, UID (10101) and Caddy block, between `# >>> nomisod` and `# <<< nomisod` markers. It shares nothing else with the host's other apps.

## Networking

There are two Docker networks, one per job. No ports are published, so only Caddy can reach `nomisod`.

### nomisod_access: Caddy to nomisod

- Created by hand with `docker network create --internal`. The proxy joins it live, and its Compose override records that (step 9).
- An internal network "has no default route", and Docker drops traffic between it and other networks ([docker network create](https://docs.docker.com/reference/cli/docker/network/create/)).
- So joining it is safe for the shared proxy. Docker chooses a container's default gateway itself, and the gateway "may change whenever a container's network connections change" ([networking](https://docs.docker.com/engine/network/)). A network with no gateway cannot become the proxy's gateway, so Caddy's own traffic (ACME certificates, the other apps' upstreams) is unaffected.

### nomisod_egress: nomisod to the internet

- `nomisod` sends mail, calls the LLM provider if one is configured, replicates to R2, and fetches client metadata documents from `claude.ai` and `chatgpt.com`. An internal network cannot do that.
- So the Compose project creates and owns an ordinary bridge network, with only `nomisod` on it. It is kept apart from the access network, so the proxy is never on a network that has a gateway.
- The container's default route is this network's gateway, with no `gw_priority` setting, because the access network offers none.
- `nomisod` still refuses to fetch a client metadata document from a private or special-use address (`internal/oauth/cimd.go`). So a client cannot steer it at the host or at other containers.

## Client IP

The kit uses option C.

`nomisod` limits requests per IP address: `/authorize` 30 a minute, `/token` 60, `/register` 10. It takes the last address in the header named in `NOMISO_CLIENT_IP_HEADER`. It trusts that header only when the TCP peer (the address that opened the connection) is a loopback or private address: here, Caddy (`internal/oauth/ratelimit.go`).

### What Caddy and Cloudflare send

- Caddy's `reverse_proxy` passes incoming headers on unchanged, except that it sets or augments `X-Forwarded-For` and sets `X-Forwarded-Proto` and `X-Forwarded-Host` ([reverse_proxy](https://caddyserver.com/docs/caddyfile/directives/reverse_proxy)).
- Caddy ignores incoming `X-Forwarded-*` values "to prevent spoofing" unless the peer is in `trusted_proxies`, and by default "no proxies are trusted". It strongly recommends setting `trusted_proxies` in the global `servers` options, not in the proxy ([reverse_proxy](https://caddyserver.com/docs/caddyfile/directives/reverse_proxy), [global options](https://caddyserver.com/docs/caddyfile/options)). On a shared host those belong to the other app, so this kit does not change them.
- Caddy's `remote_ip` matcher matches "the IP address of the immediate peer". `client_ip` is the one that follows `trusted_proxies` ([matchers](https://caddyserver.com/docs/caddyfile/matchers)).
- Cloudflare sends `CF-Connecting-IP`, the "client IP address connecting to Cloudflare". It warns that "a connection from a Cloudflare IP address does not prove that a request passed through your zone or its security rules". It recommends mTLS (mutual TLS: both sides present a certificate) between Cloudflare and the origin, your server, before using these headers for access decisions ([HTTP headers](https://developers.cloudflare.com/fundamentals/reference/http-headers/), page dated 8 Dec 2026).
- Cloudflare publishes its ranges at [cloudflare.com/ips](https://www.cloudflare.com/ips/) (list last changed 28 Sep 2023).

### The options

Options A to C change only our own site block.

| Option | nomisod reads | It holds, through Cloudflare |
|---|---|---|
| A | `X-Forwarded-For` | Cloudflare's edge address |
| B | `CF-Connecting-IP`, passed through as is | The visitor's address |
| C, used | `Nomiso-Client-IP`, set in our site block | The visitor's address |
| D | Global `trusted_proxies` for Cloudflare's ranges | The visitor's address |

Can each be spoofed (faked)?
- A: no. Caddy does not trust Cloudflare, so it replaces the header with its peer, the edge address (the Cloudflare server that forwards the request). But every visitor who arrives through one edge address shares one allowance. Someone near a teammate can use up that teammate's `/token` allowance for up to a minute.
- B: yes, trivially. Anyone who connects to the origin directly (its address is public) can send any value, and Caddy passes it on unchanged.
- C: our site block sets the header to the TCP peer, and replaces it with `CF-Connecting-IP` only when the peer is in Cloudflare's published ranges.
  - Not from a direct connection (tested locally).
  - Through our own zone, only if Cloudflare passes on a `CF-Connecting-IP` the visitor sent. Its docs do not say either way. `ipcheck.sh` step 3 checks it live.
  - Still possible for someone who can reach the origin from inside Cloudflare's network with a header of their choosing (Cloudflare's warning above). Not tested.
- D: as C. Not used, because it changes the shared Caddy's global options.

### What a spoofed address buys

Only the per-IP limits above. An attacker can avoid them, as they could with many addresses. Or they can aim them at a teammate's address and block that teammate's `/register`, `/authorize` or `/token` calls for up to a minute.

None of the other limits is keyed by IP, so a spoofed address does not touch them: the sign-in limits (5 emails an hour per address, wrong codes per request and per day), the per-person limit of 60 requests a minute, and the server-wide cap of 100 registrations an hour.

### Why C

It gives per-visitor limits like B, without B's open door. It also fails safe: if Cloudflare adds a range that is not in our block, requests from it are keyed by the edge address. That is option A's behaviour, not a hole.

Its cost is 22 address ranges in our block. `ipcheck.sh` compares them with Cloudflare's live lists (step 12 and [Cloudflare ranges](#cloudflare-ranges)).

### The stronger fix, not done

Cloudflare recommends mTLS between Cloudflare and the origin, called Authenticated Origin Pulls. It would need a client-certificate setting in our site block and a Cloudflare setting. Cloudflare terminates TLS, so it also sees bearer tokens. Decide whether that is acceptable for your team.

### To choose A instead

This is a small pull request:
1. Set `NOMISO_CLIENT_IP_HEADER: X-Forwarded-For` in `compose.yaml`.
2. Drop the `@cloudflare` matcher and the `request_header` lines from `Caddyfile.fragment`.
3. Change the test in `kit_test.go` that ties the two together.

`ipcheck.sh` step 2 then fails by design.

### The check

[`deploy/nomisod/ipcheck.sh`](../deploy/nomisod/ipcheck.sh) proves from the outside what `nomisod` sees. It sends `POST /register` with an empty body: counted, then refused with 400, nothing stored.

0. Compare the block's Cloudflare ranges with the live lists.
1. Send 11 requests straight to the origin, each forging a different address in every client-IP header. Expect ten 400s, then 429: all were keyed by the workstation's real address.
2. Send one request through Cloudflare from the same workstation. Expect 429: it was keyed by the workstation's address, not the edge's.
3. Send one through Cloudflare from the same workstation, forging `CF-Connecting-IP` and the other client-IP headers. Expect 429, or 403 if Cloudflare refuses it: the forged value did not reach `nomisod`.
4. Send one through Cloudflare from the server. Expect 400: another client has its own allowance.

For other results, see [Troubleshooting](#ipchecksh-does-not-pass).

## Files and server layout

| Repo file | On the server |
|---|---|
| `deploy/nomisod/Dockerfile` (+ `Dockerfile.dockerignore`) | Not copied. The image is built on the workstation and loaded on the server (steps 2 and 3), so the shared server never runs a heavy Go build |
| `deploy/nomisod/compose.yaml` | `/opt/nomisod/compose.yaml`. `/opt/nomisod/.env` holds `NOMISOD_IMAGE=nomisod:<rev>` |
| `deploy/nomisod/Caddyfile.fragment` | `/opt/nomisod/Caddyfile.fragment` with the real host name. Appended to the proxy's Caddyfile in step 11 |
| `deploy/nomisod/config.env.example` | Stays here. `/opt/nomisod/config.env` (0600, root) is written in step 4 |
| `deploy/nomisod/secrets.env.example` | Stays here. `/opt/nomisod/secrets.env` (0600, root) is typed in step 5 |
| `deploy/nomisod/site.env.example` | Stays here. Its values go in your private `site.env` |
| `deploy/nomisod/remote.sh`, `check.sh`, `ipcheck.sh` | Run on the workstation |
| `deploy/litestream/litestream.yml` | Inside the image, `/etc/nomiso/litestream.yml` |

Also on the server:
- `/opt/nomisod/data/`, which is `/var/lib/nomiso` in the container: the database, its `-wal` and `-shm`, and `.nomiso.db-litestream`. Owner 10101, mode 0700.
- `/opt/nomisod/REVISION`: the commit the image was built from.
- `/opt/nomisod/backups/<UTC time>/`: copies of the proxy's Caddyfile and override, taken before each change.

Docker objects: networks `nomisod_access` (internal, by hand) and `nomisod_egress` (by Compose); image `nomisod:<rev>`; container `nomisod-nomisod-1`.

The container has a read-only root filesystem, `/tmp` as a 16 MB tmpfs, all capabilities dropped, `no-new-privileges`, 512 MB memory, 1 CPU, 128 processes, UID 10101, and JSON-file logs capped at 5 × 10 MB.

Its `stop_grace_period` is 60 s. Docker's default of 10 s would kill Litestream before it waits for `nomisod` (up to 30 s) and syncs the last writes.

The image's entrypoint is the start command from `docs/BACKUP.md`:

```
litestream replicate -config /etc/nomiso/litestream.yml -restore-if-db-not-exists -exec "nomisod -listen :8080"
```

## Environment variables

[configuration.md](configuration.md) describes every variable. So do `deploy/nomisod/config.env.example` (settings) and `secrets.env.example` (secrets), line by line.

This kit sets three itself. The image sets `NOMISO_DB=/var/lib/nomiso/nomiso.db`. `compose.yaml` sets `NOMISO_CLIENT_IP_HEADER=Nomiso-Client-IP` (see [Client IP](#client-ip)) and `GOMEMLIMIT=200MiB`.

`NOMISO_DEV_MAILDIR` and `NOMISO_DEV_LLM_REPLAY` are never set on a server.

Both env files are read with `format: raw`: "values as-is, including quotes and `$` signs", with no interpolation ([Compose container spec](https://docs.docker.com/reference/compose-file/container-spec/)). Comment lines are skipped (checked locally with Compose 5.8.1). This needs Compose 2.30 or later.

## Before the server steps

These need nobody on the server. Later steps call them A, B and C.

### A. The R2 bucket

1. Follow `docs/BACKUP.md`, steps 1 to 3. They create the bucket `<BUCKET>`, the replication token (Object Read & Write, this bucket only), the restore-drill token (read only), and the 35-day lifecycle rule on prefix `nomiso/`.
2. Put `R2_BUCKET` and `R2_ENDPOINT` in the private `site.env`.
3. Keep the replication token's two values for step 5.

### B. Email

With SMTP, have the server's host name, port, account and password ready. Put the sender in `site.env` as `NOMISOD_MAIL_FROM` (format below).

With Resend:
1. In Resend, add the sending domain. Use a subdomain such as `mail.example.com`: Resend recommends sending from a subdomain.
2. In Cloudflare, add the records that Resend's Records tab shows, copying the values exactly (checked 9 Dec 2026, see [Sources](#sources)).
3. Wait until Resend shows the domain as verified.
4. Create a sending-access API key for step 5.
5. Put the sender in `site.env` as `NOMISOD_MAIL_FROM`.

For the sending domain `mail.example.com` in the zone `example.com`, the records are usually:

| Type | Name in the zone | Value |
|---|---|---|
| MX | `send.mail` | `feedback-smtp.<region>.amazonses.com`, priority 10 |
| TXT | `send.mail` | `v=spf1 include:amazonses.com ~all` |
| TXT | `resend._domainkey.mail` | the DKIM key from Resend |
| TXT | `_dmarc.mail` (recommended, not required) | `v=DMARC1; p=none;` |

- `send.mail` is the Return-Path: `send.` under the sending domain.
- Set every record to DNS only. MX and TXT records can't be proxied.
- Use what the Records tab shows. Some domains get CNAMEs instead, and the Return-Path "cannot be changed afterwards".
- Leave the parent domain's own SPF and DMARC records alone.

The sender format: `site.env` is sourced by `sh`, so use double quotes, as in `NOMISOD_MAIL_FROM="Nomiso <signin@mail.example.com>"`.

### C. An LLM provider (optional)

Capture, search, team context and meeting briefs need no model. Background placement, thread summaries and review do. Calls cost money, so you can start without a key and turn the jobs on later ([Turn on LLM jobs](#turn-on-llm-jobs-optional)).

## Server steps

### Rules for every step

- Run from the workstation at the repo root, unless a step says otherwise.
- Run one step at a time.
- After each step that changes something, run the check from step 1 and diff it.
- If any line of another app changed, run that step's rollback at once.
- Never restart the proxy or the other apps. Never run `docker compose up` in the proxy's directory.
- Don't deploy the other apps during the install.
- Never open the other apps' secret env files.
- Never paste the private values, logs or check output into an issue, pull request or commit.
- Inside a `remote` script, the script itself is the server shell's standard input. `docker compose run` and `docker compose exec` read standard input. Without `</dev/null` they swallow the rest of the script, and the lines after them silently never run (found in the local test). Every such line below ends with `</dev/null`, except the restore check, which feeds its own script that way on purpose.

### Set up the terminal

Run this once, in one terminal window, and keep that window for the whole install:

```sh
. deploy/nomisod/remote.sh
TS=$(date -u +%Y%m%d-%H%M%S)
```

`remote.sh` loads your private `site.env` and defines `remote`, which runs the script on its standard input on the server. `TS` names this install's backup folder.

Each script finds the proxy container by its Compose labels:

```sh
proxy=$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")
```

### 0. Read-only checks (no change)

```sh
remote <<'EOF'
uname -m; nproc; free -m; df -h / /var/lib/docker 2>/dev/null
docker version --format 'docker {{.Server.Version}}'; docker compose version --short
docker compose config --help | grep -c -- --no-env-resolution
docker ps -a --format '{{.Names}}\t{{.Image}}\t{{.Status}}'
docker ps -aq | xargs -r docker inspect -f '{{.Name}} user={{.Config.User}}'
getent passwd 10101; getent group 10101; echo "getent done"
find /opt -maxdepth 4 \( -uid 10101 -o -gid 10101 \) -print 2>/dev/null | head -5
find /var/lib/docker/volumes -maxdepth 3 \( -uid 10101 -o -gid 10101 \) -print 2>/dev/null | head -5
docker network ls --format '{{.Name}} driver={{.Driver}} internal={{.Internal}}'
docker network inspect -f '{{.Name}} {{range .IPAM.Config}}{{.Subnet}} {{end}}' $(docker network ls -q)
ss -ltnH | awk '{print $4}' | sort -u
ls -d /opt/nomisod 2>&1; docker image ls --format '{{.Repository}}:{{.Tag}}' | grep -c '^nomisod:'
command -v curl
proxy=$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")
docker exec "$proxy" caddy version
ls -ln "$PROXY_DIR/$PROXY_CADDYFILE" "$PROXY_DIR/$PROXY_OVERRIDE"
EOF
remote <<'EOF'
cat "$PROXY_DIR/$PROXY_CADDYFILE"
EOF
remote <<'EOF'
cat "$PROXY_DIR/$PROXY_OVERRIDE"
EOF
dig +short "$NOMISOD_HOST"
```

Check each requirement. If anything differs, stop and re-plan.
- UID 10101 is unused: by no container, no user or group (`getent` prints only `getent done`), and no file under `/opt` or the Docker volumes.
- Compose is 2.30 or later (for `format: raw`), and prints `1` for `--no-env-resolution`.
- Docker Engine is 25.0 or later, for the healthcheck's `--start-interval` ([Dockerfile reference](https://docs.docker.com/reference/dockerfile/)).
- There is no network `nomisod_access` or `nomisod_egress`, no `/opt/nomisod`, no `nomisod:` image (`0`), and no DNS answer for `$NOMISOD_HOST`.
- Memory: room for a 512 MB container in `free -m`'s available column.
- Disk: at least 2 GB free on the disk that holds `/var/lib/docker` and `/opt`.
- Ports: 80 and 443 belong to the proxy. `nomisod` publishes none.
- Architecture: `x86_64` builds with `--platform linux/amd64` in step 2; `aarch64` with `linux/arm64`.
- `curl` exists on the server (for `ipcheck.sh`).

Record the Caddy version. Record whether the Caddyfile's global options set `trusted_proxies`, `client_ip_headers` or a `proxy_protocol` listener wrapper. Our block does not depend on the first two. A PROXY protocol wrapper would change what `remote_ip` sees: if there is one, stop and re-plan.

### 1. Baseline

Run the check twice and compare:

```sh
./deploy/nomisod/check.sh > /tmp/nomisod-check-before.txt
./deploy/nomisod/check.sh > /tmp/nomisod-check-before2.txt
diff /tmp/nomisod-check-before.txt /tmp/nomisod-check-before2.txt
grep -c -e '^proxy-networks' -e '^server-check ok' /tmp/nomisod-check-before.txt
```

Expect:
- the `grep` prints `2`;
- neither file contains `SERVER-CHECK-FAILED`;
- the `nomisod` line shows whatever Cloudflare answers for an unknown host. It must stay the same until step 11.

A line that differs between two untouched runs is flaky. Agree how to treat it before step 3.

`check.sh` also needs `NOMISO_HOST`. It prints a `nomiso` line for an older test server, the stub, which may still exist, stopped, on the original host ([its teardown](https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/HOSTING.md#remove-it-all)). On a host without the stub, set `NOMISO_HOST` to the same name as `NOMISOD_HOST`.

After every later step:

```sh
./deploy/nomisod/check.sh > /tmp/nomisod-check-after.txt
diff /tmp/nomisod-check-before.txt /tmp/nomisod-check-after.txt
```

### 2. Build the image on the workstation (no server change)

Use a clean checkout of the commit to deploy, and the platform from step 0.

```sh
test -z "$(git status --porcelain)" && echo clean
REV=$(git rev-parse --short HEAD)
docker buildx build --platform linux/amd64 -f deploy/nomisod/Dockerfile \
  --build-arg VERSION="$REV" -t "nomisod:$REV" --load .
docker run --rm --platform linux/amd64 --entrypoint sh "nomisod:$REV" -c 'id -u; litestream version; nomisod admin 2>&1 | head -1'
```

Expect `clean`, the build log line `litestream-0.5.20-linux-x86_64.tar.gz: OK` (the checksum check), then `10101`, `0.5.20` and the admin usage line.

Keep `REV` set in this window. Later steps use it.

### 3. Load the image on the server

```sh
docker save "nomisod:$REV" | gzip | ssh "$SERVER" 'gunzip | docker load'
remote <<'EOF'
docker image ls nomisod --format '{{.Repository}}:{{.Tag}} {{.Size}}'
EOF
```

Expect `nomisod:<rev>`, about 80 MB. Nothing runs yet.

Rollback: `remote <<< 'docker image rm "nomisod:$REV"'`

### 4. Copy the files to /opt/nomisod

```sh
rm -rf bin/nomisod && mkdir -p bin/nomisod
cp deploy/nomisod/compose.yaml deploy/nomisod/Caddyfile.fragment bin/nomisod/
git rev-parse HEAD > bin/nomisod/REVISION
remote <<'EOF'
set -eu
test ! -e /opt/nomisod
install -d -m 0750 /opt/nomisod
install -d -m 0700 /opt/nomisod/backups
install -d -o 10101 -g 10101 -m 0700 /opt/nomisod/data
EOF
scp bin/nomisod/compose.yaml bin/nomisod/Caddyfile.fragment bin/nomisod/REVISION "$SERVER:/opt/nomisod/"
remote <<'EOF'
set -eu
: "${REV:?}" "${NOMISOD_HOST:?}" "${NOMISOD_MAIL_FROM:?}" "${R2_BUCKET:?}" "${R2_ENDPOINT:?}"
cd /opt/nomisod
printf 'NOMISOD_IMAGE=nomisod:%s\n' "$REV" > .env
umask 077
{
  printf 'NOMISO_PUBLIC_URL=https://%s\n' "$NOMISOD_HOST"
  printf 'NOMISO_MAIL_FROM=%s\n' "$NOMISOD_MAIL_FROM"
  for k in EXTRACT PLACE REFRESH REVIEW; do printf 'NOMISO_LLM_MODEL_%s=\n' "$k"; done
  printf 'R2_BUCKET=%s\n' "$R2_BUCKET"
  printf 'R2_ENDPOINT=%s\n' "$R2_ENDPOINT"
} > config.env
sed -i "s/^nomisod\.example\.com {\$/$NOMISOD_HOST {/" Caddyfile.fragment
grep -c "^$NOMISOD_HOST {\$" Caddyfile.fragment
stat -c '%a %U %n' config.env
ls -lan /opt/nomisod
EOF
```

Expect `1` from the `grep`, `600 root config.env`, and `data` owned by `10101`.

This writes the public URL, the sender, empty model lines and the bucket. Add any other setting on the server with an editor: one `NAME=value` per line, no quotes ([configuration.md](configuration.md)). For example:
- `NOMISO_ORG_NAME`, `NOMISO_TIMEZONE` and `NOMISO_MEETINGS`;
- for SMTP, `NOMISO_MAIL_PROVIDER=smtp` and the `NOMISO_SMTP_*` settings.

With Resend nothing more is needed: a Resend key and a sender select it. On a server upgraded from before organization profiles, leave the profile settings empty to keep its texts ([examples/playable](../examples/playable/)).

Rollback: `remote <<< 'rm -rf /opt/nomisod'`

### 5. Secrets (by hand)

Have ready the values you use, and keep them out of every AI chat:
- the R2 replication token's Access Key ID and Secret Access Key (A);
- the Resend sending key or the SMTP password (B);
- an LLM provider key, if you turn jobs on now (C);
- the heartbeat URL, if you use one.

1. In your own terminal window, `ssh` to the server (the `SERVER` value in your private `site.env`).
2. On the server, in `bash`, run:

```sh
umask 077
for v in RESEND_API_KEY NOMISO_SMTP_PASSWORD ANTHROPIC_API_KEY OPENAI_API_KEY GEMINI_API_KEY R2_ACCESS_KEY_ID R2_SECRET_ACCESS_KEY NOMISO_BACKUP_HEARTBEAT_URL; do
  read -rsp "$v (Enter for none): " x; echo >&2; printf '%s=%s\n' "$v" "$x"
done > /opt/nomisod/secrets.env
unset x
exit
```

It asks for the eight names in `secrets.env.example`. Press Enter for each one you do not use: the mail you don't use, and every LLM key until you turn the jobs on. Nothing is echoed, and the values never appear in a command line or in shell history.

Check from the workstation. This prints the file's mode and owner, and for each name only `set` or `empty`:

```sh
remote <<'EOF'
stat -c '%a %U' /opt/nomisod/secrets.env
awk '{ i = index($0, "="); print substr($0, 1, i - 1), (i < length($0) ? "set" : "empty") }' /opt/nomisod/secrets.env
EOF
```

Expect `600 root`, and `set` for both `R2_` lines.

Rollback: `remote <<< 'rm -f /opt/nomisod/secrets.env'`

### 6. Private network

```sh
remote <<'EOF'
docker network create --internal nomisod_access
docker network inspect -f '{{.Name}} internal={{.Internal}}' nomisod_access
EOF
```

Rollback: `remote <<< 'docker network rm nomisod_access'`

### 7. Check the config and the bucket before the first start

This step only reads.

Warning: keep the restore-first rule (`docs/BACKUP.md`). Anything that opens the database creates an empty one. Litestream then skips the restore and uploads the empty file as the newest backup. So nothing runs `nomisod` or `nomisod admin` before the first start, and the data directory must be empty.

```sh
remote <<'EOF'
set -eu
cd /opt/nomisod
docker compose config --quiet && echo compose valid
ls -A data | wc -l
docker compose run --rm --no-deps -T nomisod databases -config /etc/nomiso/litestream.yml </dev/null
docker compose run --rm --no-deps -T nomisod ltx -config /etc/nomiso/litestream.yml -level all /var/lib/nomiso/nomiso.db </dev/null
EOF
```

Expect:
- `compose valid` and `0` (an empty `data`);
- `databases`: `/var/lib/nomiso/nomiso.db` with replica `s3`, and no "unrecognized or duplicate key" warning;
- `ltx`: only its header line (`level min_txid max_txid size created`). This proves the endpoint, bucket and token can be read, and that the bucket's `nomiso/` prefix is empty.

If `ltx` lists files, the bucket already holds a backup: stop. Either the bucket is wrong, or this is a recovery, and [Real recovery](BACKUP.md#real-recovery-the-live-server-is-lost) applies. If you are repeating this step after rolling back step 8, see [Troubleshooting](#ltx-lists-files-in-step-7).

If `ltx` errors, fix it before step 8 ([Troubleshooting](#ltx-fails-in-step-7)).

`docker compose run` creates the project's `nomisod_egress` network here. No container stays.

Rollback: `remote <<< 'cd /opt/nomisod && docker compose down'` (removes `nomisod_egress`).

### 8. First start

```sh
remote <<'EOF'
set -eu
cd /opt/nomisod
docker compose up -d --wait --wait-timeout 180
docker compose ps --format '{{.Name}} {{.Status}}'
docker compose logs --no-log-prefix | grep -E 'restore|backup found|replicating to|sync error|listening|mail:|llm:|oauth:'
docker compose exec -T nomisod wget -qO- http://127.0.0.1:8080/healthz </dev/null
ls -ln data
EOF
```

Expect:
- `nomisod-nomisod-1 Up … (healthy)`;
- `no backup found, starting fresh`, then `replicating to` with `type=s3`, and no `sync error`;
- `nomisod <rev> listening on :8080`, and no `NOMISO_CLIENT_IP_HEADER is not set` warning;
- a `mail:` line naming Resend or SMTP;
- with no LLM key: `llm: ANTHROPIC_API_KEY not set and no NOMISO_LLM_PROVIDER; nothing is sent to a model and LLM jobs will fail (docs/models.md)`;
- on an upgraded server, once: `jobs: N queued digest, meeting brief or correction notice jobs retired; nothing was sent`. Nōmiso no longer emails digests or briefs;
- `{"status":"ok","version":"<rev>"}`;
- files in `data` owned by `10101`;
- one new container line in the diff, `/nomisod-nomisod-1`.

If the `mail:` line says `mail: disabled`, see [Troubleshooting](#mail-disabled-in-step-8).

Rollback: `remote <<< 'cd /opt/nomisod && docker compose down'`. This keeps `data` and the backup in R2. The bucket now holds this start's backup, and the next start restores it. Read the restore-first rule (step 7) before you try step 8 again with an empty `data`.

Then turn on the guard against starting empty:
1. On the server, set `NOMISO_REQUIRE_DB=1` in `/opt/nomisod/config.env`.
2. In `/opt/nomisod`, run `docker compose up -d --wait --wait-timeout 180` again.

From now on, if the data directory is ever empty and the bucket holds no backup (a wrong bucket or path, a recovery gone wrong), `nomisod` refuses to start instead of serving no data (`docs/BACKUP.md`). Keep the setting when you copy `config.env` to a new server.

### 9. The proxy joins nomisod_access (proxy-side change 1 of 2)

#### 9a. Live, without a restart

```sh
remote <<'EOF'
set -eu
proxy=$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")
test -n "$proxy"
docker network connect nomisod_access "$proxy"
docker exec "$proxy" wget -qO- http://nomisod:8080/healthz
EOF
```

Expect `{"status":"ok",…}`. In the diff, the proxy's `id=` and `started=` must not change, and `proxy-networks` gains `nomisod_access`.

Rollback:

```sh
remote <<'EOF'
docker network disconnect nomisod_access "$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")"
EOF
```

#### 9b. Record it in the proxy's Compose override, still without a restart

Back up the file:

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
install -d -m 0700 /opt/nomisod/backups/$TS
cp -p "$PROXY_DIR/$PROXY_OVERRIDE" /opt/nomisod/backups/$TS/override.yaml
EOF
```

The new version is the live file with exactly these additions, next to its existing entries. Write the exact text after reading the file in step 0.

```yaml
services:
  caddy:                 # the proxy service
    networks:
      # ...the existing entries stay, nomiso_access included...
      nomisod_access: {}
networks:
  # ...the existing entries stay...
  nomisod_access:
    external: true
    name: nomisod_access
```

1. Put the new version on the server as `/opt/nomisod/backups/$TS/override.yaml.next`.
2. Show the diff, then validate the candidate with the proxy's Compose file:

   ```sh
   remote <<'EOF'
   set -eu
   : "${TS:?}"
   diff /opt/nomisod/backups/$TS/override.yaml /opt/nomisod/backups/$TS/override.yaml.next || true
   cd "$PROXY_DIR"
   docker compose -f "$PROXY_COMPOSE" -f /opt/nomisod/backups/$TS/override.yaml.next config --quiet --no-env-resolution
   echo candidate valid
   EOF
   ```

3. Only after `candidate valid`, and a diff showing only those lines, write it over the live file in place:

   ```sh
   remote <<'EOF'
   set -eu
   : "${TS:?}"
   test -s /opt/nomisod/backups/$TS/override.yaml.next
   cat /opt/nomisod/backups/$TS/override.yaml.next > "$PROXY_DIR/$PROXY_OVERRIDE"
   cd "$PROXY_DIR"
   docker compose config --quiet --no-env-resolution
   docker compose config --networks --no-env-resolution
   EOF
   ```

Rollback:

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
test -s /opt/nomisod/backups/$TS/override.yaml
cat /opt/nomisod/backups/$TS/override.yaml > "$PROXY_DIR/$PROXY_OVERRIDE"
EOF
```

### 10. DNS record (by hand, in Cloudflare)

Do this before step 11. Caddy asks for the certificate as soon as it reloads.

In the zone that holds `$NOMISOD_HOST`, add an `A` record:
- Name: the first label of `$NOMISOD_HOST`.
- IPv4 address: `$ORIGIN`.
- Proxy status: Proxied.
- TTL: Auto.

Add no AAAA record. Leave the zone on Full (strict).

Check: `dig +short "$NOMISOD_HOST"` prints Cloudflare addresses, not `$ORIGIN`.

Rollback: delete the record.

### 11. Caddyfile (proxy-side change 2 of 2)

#### 11a. Build and validate a candidate, without changing anything

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
cd "$PROXY_DIR"
if grep -q '^# >>> nomisod' "$PROXY_CADDYFILE"; then echo 'already appended'; exit 1; fi
install -d -m 0700 /opt/nomisod/backups/$TS
cp -p "$PROXY_CADDYFILE" /opt/nomisod/backups/$TS/Caddyfile
cat "$PROXY_CADDYFILE" /opt/nomisod/Caddyfile.fragment > /opt/nomisod/backups/$TS/Caddyfile.next
proxy=$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")
docker run --rm --network none ${PROXY_ENV_FILE:+--env-file "$PROXY_DIR/$PROXY_ENV_FILE"} \
  -v /opt/nomisod/backups/$TS/Caddyfile.next:/etc/caddy/Caddyfile:ro \
  "$(docker inspect -f '{{.Config.Image}}' "$proxy")" caddy validate --config /etc/caddy/Caddyfile
EOF
```

Expect `Valid configuration`.

#### 11b. Append to the live file and validate it in the running Caddy

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
cd "$PROXY_DIR"
test -s /opt/nomisod/backups/$TS/Caddyfile
cmp -s "$PROXY_CADDYFILE" /opt/nomisod/backups/$TS/Caddyfile || { echo 'live Caddyfile changed since 11a'; exit 1; }
cat /opt/nomisod/Caddyfile.fragment >> "$PROXY_CADDYFILE"
stat -c '%u:%g %a' "$PROXY_CADDYFILE"
proxy=$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")
docker exec "$proxy" caddy validate --config /etc/caddy/Caddyfile
EOF
```

Expect the owner and mode unchanged from step 0, and `Valid configuration`.

If it is not valid, restore the file and do not go on to 11c. The running Caddy still has the old config.

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
test -s /opt/nomisod/backups/$TS/Caddyfile
cat /opt/nomisod/backups/$TS/Caddyfile > "$PROXY_DIR/$PROXY_CADDYFILE"
EOF
```

#### 11c. Reload, only if 11b was valid

A graceful reload, not a restart:

```sh
remote <<'EOF'
docker exec "$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")" caddy reload --config /etc/caddy/Caddyfile
EOF
```

Run the check and diff it. Then check the certificate on the server itself, bypassing Cloudflare. It can take a minute.

```sh
curl -sS --resolve "$NOMISOD_HOST:443:$ORIGIN" "https://$NOMISOD_HOST/healthz"
```

Rollback works only while nobody else has edited the Caddyfile since 11a. Otherwise use the cut in [Remove it all](#remove-it-all), step 2.

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
test -s /opt/nomisod/backups/$TS/Caddyfile
cat /opt/nomisod/backups/$TS/Caddyfile > "$PROXY_DIR/$PROXY_CADDYFILE"
proxy=$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")
docker exec "$proxy" caddy validate --config /etc/caddy/Caddyfile
docker exec "$proxy" caddy reload --config /etc/caddy/Caddyfile
EOF
```

### 12. Verify

```sh
curl -sS "https://$NOMISOD_HOST/healthz"; echo
curl -sS "https://$NOMISOD_HOST/.well-known/oauth-protected-resource/mcp"; echo
curl -sS "https://$NOMISOD_HOST/.well-known/oauth-authorization-server"; echo
curl -sS -o /dev/null -w '%{http_code}\n' "https://$NOMISOD_HOST/signin"
./deploy/nomisod/check.sh > /tmp/nomisod-check-after.txt && diff /tmp/nomisod-check-before.txt /tmp/nomisod-check-after.txt
```

Wait one minute after any earlier `/register` request, then:

```sh
./deploy/nomisod/ipcheck.sh
```

Expect:
- `{"status":"ok","version":"<rev>"}`;
- `"resource":"https://<NOMISOD_HOST>/mcp"` and `"authorization_servers":["https://<NOMISOD_HOST>"]`;
- `"issuer":"https://<NOMISOD_HOST>"`, `"code_challenge_methods_supported":["S256"]` and `"client_id_metadata_document_supported":true`;
- `200` for the sign-in page;
- only the expected lines in the diff: the `nomisod` line now `200`, the new container, `nomisod_access` in `proxy-networks`;
- `ipcheck PASS`, with step 3 at 429 or 403. Record the result for the client-IP decision.

### 13. The first admin (by hand, on the server shell)

There is no sign-up page. The first admin is added on the server. Everyone else is invited from `/admin` ([admin.md](admin.md)).

Run this only now: the first start has run, so the restore-first rule is kept. Use your own `ssh` session, and type the address yourself, never in a chat or a commit:

```sh
cd /opt/nomisod
docker compose exec nomisod nomisod admin bootstrap <name> <your sign-in address>
```

`<name>` is a short name shown on your entries (a-z, 0-9 and `-`). The command works only while there is no admin. On a server upgraded from before admins existed, make an existing person an admin instead: `docker compose exec nomisod nomisod admin person admin <name>`.

Litestream replicates these writes like any other. From the workstation, check only the count:

```sh
remote <<'EOF'
cd /opt/nomisod && docker compose exec -T nomisod nomisod admin person list </dev/null | tail -n +2 | wc -l
EOF
```

Expect `1`. After step 14, sign in, open `https://<NOMISOD_HOST>/admin` and invite the team.

### 14. A sign-in email (by hand)

This needs B. For Resend: the verified domain, `RESEND_API_KEY` and `NOMISO_MAIL_FROM`. For SMTP: the settings in `config.env` and `NOMISO_SMTP_PASSWORD`. If the secret was left empty in step 5, set it first ([Change one secret](#change-one-secret)).

1. Open `https://<NOMISOD_HOST>/signin` and type your own address.
2. The mail arrives from `NOMISOD_MAIL_FROM`, with a link and a 6-digit code. In the mail client's "show original", SPF and DKIM pass.
3. Use the code, or open the link in the same browser. You are signed in.
4. From the workstation, check the log. A successful sign-in logs nothing, and no link or code is ever logged:

   ```sh
   remote <<'EOF'
   cd /opt/nomisod
   docker compose logs --no-log-prefix --since 15m | grep -E 'signin:|mail:' | tail -5
   docker compose logs --no-log-prefix | grep -c 'signin/link'
   EOF
   ```

   Expect no `signin:` or `mail:` lines, and `0`. If no mail arrives, see [Troubleshooting](#no-sign-in-mail).

### 15. Backup health

The checks from [BACKUP.md](BACKUP.md#check-that-replication-is-healthy), run inside the container, which has the environment already:

```sh
remote <<'EOF'
cd /opt/nomisod
docker compose exec -T nomisod litestream status -config /etc/nomiso/litestream.yml </dev/null
docker compose exec -T nomisod litestream ltx -config /etc/nomiso/litestream.yml -level all /var/lib/nomiso/nomiso.db </dev/null | tail -5
docker compose logs --no-log-prefix | grep -c 'sync error'
EOF
```

Expect status `ok`, level 0 or 1 files created within the last hour and a level 9 snapshot, and `0` sync errors. If a heartbeat URL is set, its monitor shows a ping every 5 minutes.

Then the restore check. Run it now, then weekly, and after any change to Litestream or its config. It restores to a temporary directory on the data volume, checks it and deletes it. The live database and the bucket are not touched.

```sh
remote <<'EOF'
cd /opt/nomisod
docker compose exec -T nomisod sh -eu <<'IN'
dir=$(mktemp -d /var/lib/nomiso/restore-check.XXXXXX)
trap 'rm -rf "$dir"' EXIT
litestream restore -config /etc/nomiso/litestream.yml -integrity-check full -o "$dir/nomiso.db" "$NOMISO_DB" 2>&1 | grep -E 'integrity|error'
sqlite3 "$dir/nomiso.db" "PRAGMA integrity_check; PRAGMA foreign_key_check;"
sqlite3 "$dir/nomiso.db" "INSERT INTO entries_fts (entries_fts, rank) VALUES ('integrity-check', 1);" && echo fts ok
nomisod admin -db "$dir/nomiso.db" person list | tail -n +2 | wc -l
IN
EOF
```

Expect `post-restore integrity check passed`, `ok`, `fts ok` and the number of people (`1` right after step 13).

The timed restore drill into a fresh server is separate: [BACKUP.md](BACKUP.md#restore-drill-into-a-fresh-server).

## Turn on LLM jobs (optional)

Calls cost money.

1. Pick a provider, a model per job kind ([models.md](models.md)), and the token caps.
2. On the server, edit `/opt/nomisod/config.env`. Set `NOMISO_LLM_PROVIDER` and the `NOMISO_LLM_MODEL_*` lines for the kinds you want on. Optionally set `NOMISO_LLM_DAILY_TOKENS`, any `NOMISO_LLM_DAILY_TOKENS_<KIND>` and `NOMISO_LLM_PRICES` (formats in `deploy/nomisod/config.env.example`).
3. Set the provider's key as in [Change one secret](#change-one-secret).
4. Apply it and check the log:

```sh
remote <<< 'cd /opt/nomisod && docker compose up -d --wait --wait-timeout 180 && docker compose logs --no-log-prefix --since 2m | grep llm:'
```

Expect a line such as `llm: Claude API configured; models …`, a `llm: daily token cap …` line, and one saying which job kinds are on. If `nomisod` does not start, see [Troubleshooting](#nomisod-does-not-start-after-an-llm-change).

The weekly token use and cost from `llm_usage`, with the caps and prices of the running container:

```sh
remote <<< 'cd /opt/nomisod && docker compose exec -T nomisod nomisod admin usage -days 7 </dev/null'
```

## Connect assistants

Send your team the server's address. Each person signs in once, then adds `https://<NOMISOD_HOST>/mcp` to Claude or ChatGPT, and optionally installs the `nomiso` CLI ([connectors.md](connectors.md)).

## Day to day

### Status and logs

```sh
remote <<< 'cd /opt/nomisod && docker compose ps && docker compose logs --tail=50'
```

A restart is graceful (Litestream stops `nomisod`, then syncs): `remote <<< 'cd /opt/nomisod && docker compose restart'`.

### New version

1. Run steps 2 and 3 with the new commit.
2. If `compose.yaml` changed, copy the new one to `/opt/nomisod` first.
3. Switch the image:

```sh
remote <<'EOF'
set -eu
: "${REV:?}"
cd /opt/nomisod
cp .env "backups/env.$(date -u +%Y%m%d-%H%M%S)"
sed -i "s/^NOMISOD_IMAGE=.*/NOMISOD_IMAGE=nomisod:$REV/" .env
docker compose up -d --wait --wait-timeout 180
docker compose exec -T nomisod wget -qO- http://127.0.0.1:8080/healthz </dev/null
EOF
```

The health check shows the new version.

Rolling back is the same with the previous tag, which stays loaded.

Warning: a new version may apply a database migration when it starts, and the old binary may not run on the newer schema. If the new version added a migration, roll back by restoring from before it instead ([Restore an earlier point](BACKUP.md#restore-an-earlier-point)).

Remove old images now and then with `docker image rm nomisod:<old rev>`.

### Change one secret

By hand, on the server, in `bash`:

```sh
cd /opt/nomisod && umask 077
v=RESEND_API_KEY   # the one to change
read -rsp "$v: " x; echo
{ grep -v "^$v=" secrets.env; printf '%s=%s\n' "$v" "$x"; } > secrets.env.next && mv secrets.env.next secrets.env
unset x
docker compose up -d --wait --wait-timeout 180
```

`up -d` recreates the container when an env file changed. Litestream stops cleanly first. Check it from the workstation with the `stat` and `awk` lines from step 5.

### Cloudflare ranges

`ipcheck.sh` step 0 compares the block's ranges with [cloudflare.com/ips-v4](https://www.cloudflare.com/ips-v4/) and [ips-v6](https://www.cloudflare.com/ips-v6/). Run it now and then. If they differ:
1. Update `Caddyfile.fragment` in a pull request.
2. On the server, build a candidate: cut the old block as in [Remove it all](#remove-it-all), step 2, and append the new fragment, with the host filled in as in step 4.
3. Validate it in a throwaway container as in 11a.
4. Install it in place, then validate and reload as in 11b and 11c.

## Remove it all

Run these in order, after `. deploy/nomisod/remote.sh` and `TS=$(date -u +%Y%m%d-%H%M%S)`. Other apps' Caddy blocks, networks and override entries are not touched.

### 1. Stop nomisod

Litestream syncs the last writes to R2 as it stops:

```sh
remote <<< 'cd /opt/nomisod && docker compose stop'
```

### 2. Cut the nomisod block out of the Caddyfile

Build a candidate, show the diff and validate it:

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
cd "$PROXY_DIR"
install -d -m 0700 /opt/nomisod/backups/$TS
cp -p "$PROXY_CADDYFILE" /opt/nomisod/backups/$TS/Caddyfile
awk '/^# >>> nomisod/{skip=1} !skip{print} /^# <<< nomisod/{skip=0}' "$PROXY_CADDYFILE" > /opt/nomisod/backups/$TS/Caddyfile.next
diff "$PROXY_CADDYFILE" /opt/nomisod/backups/$TS/Caddyfile.next || true
proxy=$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")
docker run --rm --network none ${PROXY_ENV_FILE:+--env-file "$PROXY_DIR/$PROXY_ENV_FILE"} \
  -v /opt/nomisod/backups/$TS/Caddyfile.next:/etc/caddy/Caddyfile:ro \
  "$(docker inspect -f '{{.Config.Image}}' "$proxy")" caddy validate --config /etc/caddy/Caddyfile
EOF
```

Only if the diff removes just the nomisod block and the result is valid, install it in place, validate and reload:

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
test -s /opt/nomisod/backups/$TS/Caddyfile.next
cat /opt/nomisod/backups/$TS/Caddyfile.next > "$PROXY_DIR/$PROXY_CADDYFILE"
proxy=$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")
docker exec "$proxy" caddy validate --config /etc/caddy/Caddyfile
docker exec "$proxy" caddy reload --config /etc/caddy/Caddyfile
EOF
```

### 3. Delete the DNS record

In Cloudflare, by hand.

### 4. Take the network out of the override

Build the candidate, show the diff and validate it:

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
cd "$PROXY_DIR"
cp -p "$PROXY_OVERRIDE" /opt/nomisod/backups/$TS/override.yaml
sed -e '/^      nomisod_access: {}$/d' -e '/^  nomisod_access:$/,/^    name: nomisod_access$/d' "$PROXY_OVERRIDE" > /opt/nomisod/backups/$TS/override.yaml.next
diff "$PROXY_OVERRIDE" /opt/nomisod/backups/$TS/override.yaml.next || true
docker compose -f "$PROXY_COMPOSE" -f /opt/nomisod/backups/$TS/override.yaml.next config --quiet --no-env-resolution
echo candidate valid
EOF
```

Then install it in place:

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
test -s /opt/nomisod/backups/$TS/override.yaml.next
cat /opt/nomisod/backups/$TS/override.yaml.next > "$PROXY_DIR/$PROXY_OVERRIDE"
cd "$PROXY_DIR" && docker compose config --quiet --no-env-resolution
EOF
```

### 5. Disconnect the proxy from the network

Live, no restart:

```sh
remote <<'EOF'
docker network disconnect nomisod_access "$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")"
EOF
```

### 6. Remove the container, the egress network, the images, then the access network

Warning: never delete `nomisod_access` while the proxy's override still names it. Compose would fail on the missing network the next time it starts the proxy. Step 4 takes it out of the override.

```sh
remote <<'EOF'
set -eu
cd /opt/nomisod
docker compose down
docker image ls nomisod --format '{{.Repository}}:{{.Tag}}' | xargs -r docker image rm
docker network rm nomisod_access
EOF
```

### 7. Delete the folder

Warning: `data` holds all the team's data, and `backups` the proxy-file copies. Copy them off the server first if you want them. The R2 bucket also holds the last 30 days.

```sh
remote <<< 'rm -rf /opt/nomisod'
```

### 8. The rest is your choice

The R2 bucket and its tokens, the mail domain, its DNS records and its key or password, and any LLM key.

### 9. Final check

Run the check and diff it against the baseline.

## Troubleshooting

### `ltx` lists files in step 7

If you are repeating step 7 after rolling back step 8, then the files are that first start's backup, from before anyone was added. Either go on (step 8 restores it, which is harmless), or delete the `nomiso/` prefix in the R2 dashboard first to start empty.

### `ltx` fails in step 7

Access denied, no such bucket, or a DNS or TLS error: fix `config.env` or the token before step 8.

### `mail: disabled` in step 8

No mail setting was found, so nobody can sign in yet. Check B: the mail settings in `config.env` (step 4) and the key or password ([Change one secret](#change-one-secret)).

### `ipcheck.sh` does not pass

- Step 0 differs: see [Cloudflare ranges](#cloudflare-ranges).
- Under option A, step 2 gives 400.
- Under option B, step 1 gives eleven 400s.
- If Cloudflare passed a visitor's own `CF-Connecting-IP` on, step 3 gives 400.

### No sign-in mail

A failed send logs `signin: sending sign-in <n> failed: …` (see the log check in step 14). If the secret was left empty in step 5, set it ([Change one secret](#change-one-secret)).

### `nomisod` does not start after an LLM change

If a setting does not parse, `nomisod` does not start, and the log names the variable.

## What has been tested

On 10 Dec 2026, on a Mac workstation (Docker 29.10.1, Compose 5.8.1, Caddy 2.11.9 image), locally only:

- `docker compose -f deploy/nomisod/compose.yaml config --quiet` with the example env files: valid. Comment lines are skipped, and a value with `$`, quotes and `#` arrives in the container unchanged.
- `docker buildx build` for `linux/arm64` and, cross-built, `linux/amd64`: both succeed, about 77 and 81 MB. The Litestream checksum is checked (`… .tar.gz: OK`), and a wrong checksum fails the build. In the image: UID 10101, Litestream 0.5.20, `sqlite3` with FTS5, CA certificates.
- `caddy validate` on a Caddyfile with the fragment appended: `Valid configuration`.
- An end-to-end run with the real `compose.yaml` and image, a local Caddy using the fragment, and a file replica in place of R2 (the only change, made in a test image):
  - the container became healthy in about 5 s. Litestream logged "no backup found, starting fresh" and started `nomisod`;
  - UID 10101, root filesystem read-only, data directory writable, all capabilities dropped, no published ports;
  - the default route was on `nomisod_egress`, and an HTTPS request out succeeded. Caddy's default route was unchanged after it joined `nomisod_access`, and it reached `nomisod:8080`;
  - client IP, with a test network standing in for Cloudflare's ranges: 11 direct requests with forged headers gave ten 400s and a 429. Through the "Cloudflare" network, `CF-Connecting-IP` of that same client gave 429, and another address gave 400;
  - the OAuth metadata through Caddy named the `https` public URL;
  - `nomisod admin person add` through `docker compose exec`, `litestream status` and `ltx`, and the restore check (integrity check, `PRAGMA`s, FTS, person list);
  - `docker compose stop`: "signal received", "nomisod stopped", "litestream shut down", exit 0;
  - with the database files deleted, the next start restored them ("restore completed") before `nomisod` started.
- `deploy/nomisod/kit_test.go`, in `make check`: the env examples against the code, the client-IP header against the fragment, the Caddy markers, the pinned versions, the UID, and that the scripts parse.
- The runbook's server-side commands for steps 5 (the `set`/`empty` listing), 7, 8, 13 (the count), 15, [New version](#new-version) and [Change one secret](#change-one-secret), run locally through `sh -s` in place of `ssh … sh -s`, against the same test setup. All gave the expected output.

Changed since that run, not re-run: the secrets loop in step 5 (now all eight names in `secrets.env.example`), step 13 (`admin bootstrap` in place of `admin person add`), and the expected log lines of step 8, which now follow the current code.

Not tested in that 10 Dec run:
- anything on the real server (the Playable server has run this kit since, but no test results are recorded here);
- R2, Resend and Cloudflare for real, including whether Cloudflare replaces a `CF-Connecting-IP` that a visitor sends (`ipcheck.sh` step 3 is the first real test);
- `remote.sh`, `check.sh` and `ipcheck.sh` against a real host (they only passed `sh -n`, under macOS `sh` and Ubuntu's `dash`);
- the 60 s stop grace under load;
- the server's own Caddy version (the local test used the 2.11.9 image);
- Docker or Compose versions older than the ones above.

## Decisions for the operator

1. Client IP: keep option C, or choose A ([Client IP](#client-ip)).
2. Cloudflare in front: it terminates TLS, so it sees sign-in links, codes and bearer tokens. Decide whether that is acceptable, and whether to add Authenticated Origin Pulls.
3. Mail: SMTP or Resend, and its DNS records ([B](#b-email)).
4. Backups: the R2 bucket, its tokens and lifecycle rule ([A](#a-the-r2-bucket)), the weekly restore check (step 15) and a timed restore drill ([BACKUP.md](BACKUP.md)).
5. LLM jobs: whether to turn them on, which provider and models, and the caps ([Turn on LLM jobs](#turn-on-llm-jobs-optional)).

## Sources

All checked on 10 Dec 2026 unless noted.

- Caddy: [reverse_proxy](https://caddyserver.com/docs/caddyfile/directives/reverse_proxy), [global options](https://caddyserver.com/docs/caddyfile/options) (`trusted_proxies`, `client_ip_headers`), [request matchers](https://caddyserver.com/docs/caddyfile/matchers) (`remote_ip`, `client_ip`), [route](https://caddyserver.com/docs/caddyfile/directives/route), [request_header](https://caddyserver.com/docs/caddyfile/directives/request_header), [placeholders](https://caddyserver.com/docs/caddyfile/concepts) (`{remote_host}`, `{header.*}`).
- Cloudflare: [HTTP headers](https://developers.cloudflare.com/fundamentals/reference/http-headers/) (`CF-Connecting-IP`, `X-Forwarded-For`, origin authentication), [IP ranges](https://www.cloudflare.com/ips/).
- Docker: [docker network create](https://docs.docker.com/reference/cli/docker/network/create/) (internal networks), [networking](https://docs.docker.com/engine/network/) (default gateway, `gw-priority`), [Compose container spec](https://docs.docker.com/reference/compose-file/container-spec/) (`env_file` `format: raw`, `stop_grace_period`, `pull_policy`, `init`, `read_only`), [Dockerfile reference](https://docs.docker.com/reference/dockerfile/) (`HEALTHCHECK --start-interval` needs Engine 25.0), [build context](https://docs.docker.com/build/concepts/context/) (`<Dockerfile>.dockerignore`).
- Go: [go.dev/dl](https://go.dev/dl/?mode=json) (go1.26.12, the latest 1.26 release).
- Litestream: [v0.5.20 release](https://github.com/benbjohnson/litestream/releases/tag/v0.5.20) (published 8 Dec 2026; `checksums.txt`), and the v0.5.20 source, `cmd/litestream/replicate.go`: `-exec` is split with `go-shellwords` (no shell), the child inherits the environment, a signal is passed to it before the final sync. The rest is in [`docs/BACKUP.md`](BACKUP.md).
- Resend DNS records: earlier doc checks, [section 3](https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/M1-notes.md#3-resend) (checked 9 Dec 2026).
