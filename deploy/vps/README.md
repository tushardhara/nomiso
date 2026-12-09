# Nōmiso M0 stub on a shared host

These are the exact commands, in order, for running the M0 stub beside an existing app whose Caddy already serves ports 80 and 443 from its own Docker Compose project. [`docs/HOSTING.md`](../../docs/HOSTING.md) covers:
- the design;
- the two changes on the proxy's side;
- backups;
- risks;
- removal.

**This repo is public.** The host name, server address, the neighbour app's paths and which URLs to check live only in a private file outside any repo: `~/nomiso-private/site.env`. Its shape is in [`site.env.example`](site.env.example). Host-specific notes, such as what step 0 should show, sit next to it in the same private folder.

Rules for every step:
- Run from the Mac at the repo root unless a step says otherwise.
- One step at a time.
- After each step that changes something, run the check from step 1 and diff it. If any neighbour line changed, run that step's **rollback** at once.
- Don't deploy the neighbour app during the install. Its new container would show up as a change.
- Never paste the private values or the check output into an issue, PR or commit.

| File | Goes to |
|---|---|
| `Dockerfile` | `/opt/nomiso/build/Dockerfile` |
| `compose.yaml` | `/opt/nomiso/compose.yaml`. `/opt/nomiso/.env` gets `NOMISO_HOST` |
| `Caddyfile.fragment` | `/opt/nomiso/Caddyfile.fragment`, with the real host name filled in. Appended to the proxy's Caddyfile in step 8 |
| `nomiso.env.example` | Stays here. The real `/opt/nomiso/nomiso.env` is typed on the server (step 3) |
| `site.env.example` | Stays here. The real one is `~/nomiso-private/site.env` |
| `remote.sh` | Sourced on the Mac. Defines `remote`, which runs a script on the server with the private values |
| `check.sh` | Runs on the Mac. The before/after check |

Run this setup once, in one Terminal window, and keep that window for the whole install. `TS` names this install's backup folder:

```sh
. deploy/vps/remote.sh
TS=$(date -u +%Y%m%d-%H%M%S)
```

Every `remote` script that uses `TS` stops if it's empty. Every restore stops if its backup file is missing or empty.

The proxy container is found in each script by its Compose labels:

```sh
proxy=$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")
```

## 0. Read-only checks (no change)

```sh
remote <<'EOF'
uname -m; nproc; free -m; df -h / | tail -1
docker version --format 'docker {{.Server.Version}}'; docker compose version --short
docker compose config --help | grep -c -- --no-env-resolution
docker ps --format '{{.Names}}\t{{.Image}}\t{{.Status}}'
docker ps -aq | xargs -r docker inspect -f '{{.Name}} user={{.Config.User}}'
getent passwd 10100; getent group 10100; echo "getent done"
find /opt -maxdepth 4 \( -uid 10100 -o -gid 10100 \) -print 2>/dev/null | head -5
find /var/lib/docker/volumes -maxdepth 3 \( -uid 10100 -o -gid 10100 \) -print 2>/dev/null | head -5
docker network ls --format '{{.Name}} internal={{.Internal}}'
ls -ln "$PROXY_DIR/$PROXY_CADDYFILE" "$PROXY_DIR/$PROXY_OVERRIDE"; ls -d /opt/nomiso 2>&1
EOF
remote <<'EOF'
cat "$PROXY_DIR/$PROXY_CADDYFILE"
EOF
remote <<'EOF'
cat "$PROXY_DIR/$PROXY_OVERRIDE"
EOF
dig +short "$NOMISO_HOST"
```

Never open the neighbour app's secret env files.

Requirements:
- **Compose 2.30 or later,** and `1` for `--no-env-resolution`. With that flag, `docker compose config` validates the neighbour's project without reading its env files. If it prints `0`, stop and ask first.
- **UID 10100 is unused**: by no container (`docker ps -a`), no user or group (`getent`), and no file under `/opt` or the Docker volumes. Also check that the network `nomiso_access` doesn't exist, `/opt/nomiso` doesn't exist, and `$NOMISO_HOST` has no DNS answer.

Compare the rest with the private host notes. **If anything differs, stop and re-plan.**

## 1. Baseline

Run the check twice. A line that differs between two untouched runs is flaky. Agree how to treat it before step 2.

```sh
./deploy/vps/check.sh > /tmp/nomiso-check-before.txt
./deploy/vps/check.sh > /tmp/nomiso-check-before2.txt
diff /tmp/nomiso-check-before.txt /tmp/nomiso-check-before2.txt
grep -c -e '^proxy-networks' -e '^server-check ok' /tmp/nomiso-check-before.txt
```

The `grep` must print `2`, and neither file may contain `SERVER-CHECK-FAILED`.

After every later step:

```sh
./deploy/vps/check.sh > /tmp/nomiso-check-after.txt
diff /tmp/nomiso-check-before.txt /tmp/nomiso-check-after.txt
```

## 2. Copy the files to /opt/nomiso

This builds the binary on the Mac. `GOARCH=amd64` matches `x86_64` from step 0. For `aarch64`, use `arm64`.

```sh
rm -rf bin/vps && mkdir -p bin/vps/build
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w -X main.buildRevision=$(git rev-parse --short HEAD)" -o bin/vps/build/nomiso-m0-stub ./m0/stub
cp deploy/vps/Dockerfile bin/vps/build/
cp deploy/vps/compose.yaml deploy/vps/Caddyfile.fragment bin/vps/
git rev-parse HEAD > bin/vps/REVISION
remote <<'EOF'
set -eu
test ! -e /opt/nomiso
install -d -m 0750 /opt/nomiso
install -d -m 0700 /opt/nomiso/backups
install -d -o 10100 -g 10100 -m 0700 /opt/nomiso/data
EOF
scp -r bin/vps/build bin/vps/compose.yaml bin/vps/Caddyfile.fragment bin/vps/REVISION "$SERVER:/opt/nomiso/"
remote <<'EOF'
set -eu
: "${NOMISO_HOST:?}"
printf 'NOMISO_HOST=%s\n' "$NOMISO_HOST" > /opt/nomiso/.env
sed -i "s/^nomiso\.example\.com {\$/$NOMISO_HOST {/" /opt/nomiso/Caddyfile.fragment
grep -c "^$NOMISO_HOST {\$" /opt/nomiso/Caddyfile.fragment
ls -la /opt/nomiso /opt/nomiso/build
EOF
```

Expect `1` from the `grep`.

Rollback: `remote <<< 'rm -rf /opt/nomiso'`

## 3. Passphrases (Tushar types them; the agent never sees them)

Pick three passphrases of 20 or more random characters, for example by running `openssl rand -base64 18` once per founder. Keep them out of every AI chat.

In **your own** Terminal window, `ssh` to the server (the `SERVER` value in your private `site.env`). Then, on the server:

```sh
umask 077
for u in TUSHAR AKSHAY AKHIL; do read -rsp "$u passphrase: " p; echo >&2; printf 'NOMISO_M0_PASS_%s=%s\n' "$u" "$p"; done > /opt/nomiso/nomiso.env
unset p
exit
```

Nothing is echoed. The values never appear in a command line or in shell history.

Check from the Mac. This prints only the file's mode, its owner and a count:

```sh
remote <<'EOF'
stat -c '%a %U' /opt/nomiso/nomiso.env
grep -c '^NOMISO_M0_PASS_[A-Z]*=.\{20,\}$' /opt/nomiso/nomiso.env
EOF
```

Expect `600 root` and `3`.

Rollback: `remote <<< 'rm -f /opt/nomiso/nomiso.env'`

## 4. Private network

```sh
remote <<'EOF'
docker network create --internal nomiso_access
docker network inspect -f '{{.Name}} internal={{.Internal}}' nomiso_access
EOF
```

Rollback: `remote <<< 'docker network rm nomiso_access'`

## 5. Build and start the stub

```sh
remote <<'EOF'
set -eu
cd /opt/nomiso
docker compose config --quiet
docker compose build
docker compose up -d --wait --wait-timeout 60
docker compose ps --format '{{.Name}} {{.Status}}'
docker compose exec -T nomiso wget -qO- http://127.0.0.1:8080/healthz
ls -l data
EOF
```

Expect:
- `{"status":"ok"}`;
- the three `.jsonl` files in `data`;
- one new container line in the diff, `/nomiso-nomiso-1`.

Rollback: `remote <<< 'cd /opt/nomiso && docker compose down --rmi local'`

## 6. The proxy joins nomiso_access (proxy-side change 1 of 2)

### 6a. Live, without a restart

```sh
remote <<'EOF'
set -eu
proxy=$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")
test -n "$proxy"
docker network connect nomiso_access "$proxy"
docker exec "$proxy" wget -qO- http://nomiso:8080/healthz
EOF
```

Expect `{"status":"ok"}`. In the diff:
- the proxy's `id=` and `started=` must not change;
- `proxy-networks` gains `nomiso_access`.

Rollback:

```sh
remote <<'EOF'
docker network disconnect nomiso_access "$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")"
EOF
```

### 6b. Record it in the proxy's Compose override, still without a restart

Back up the file:

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
install -d -m 0700 /opt/nomiso/backups/$TS
cp -p "$PROXY_DIR/$PROXY_OVERRIDE" /opt/nomiso/backups/$TS/override.yaml
EOF
```

The new version is the live file with exactly these additions. The agent writes the exact text after reading the file in step 0.

```yaml
services:
  caddy:                 # the proxy service
    networks:
      # ...the existing entries stay...
      nomiso_access: {}
networks:
  # ...the existing entries stay...
  nomiso_access:
    external: true
    name: nomiso_access
```

1. Put the new version on the server as `/opt/nomiso/backups/$TS/override.yaml.next`.
2. Show the diff, then validate the candidate together with the proxy's Compose file:

   ```sh
   remote <<'EOF'
   set -eu
   : "${TS:?}"
   diff /opt/nomiso/backups/$TS/override.yaml /opt/nomiso/backups/$TS/override.yaml.next || true
   cd "$PROXY_DIR"
   docker compose -f "$PROXY_COMPOSE" -f /opt/nomiso/backups/$TS/override.yaml.next config --quiet --no-env-resolution
   echo candidate valid
   EOF
   ```

3. Only after `candidate valid`, and a diff showing only those lines, write the new version over the live file in place:

   ```sh
   remote <<'EOF'
   set -eu
   : "${TS:?}"
   test -s /opt/nomiso/backups/$TS/override.yaml.next
   cat /opt/nomiso/backups/$TS/override.yaml.next > "$PROXY_DIR/$PROXY_OVERRIDE"
   cd "$PROXY_DIR"
   docker compose config --quiet --no-env-resolution
   docker compose config --networks --no-env-resolution
   EOF
   ```

**Never run `docker compose up` in the proxy's directory.**

Rollback:

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
test -s /opt/nomiso/backups/$TS/override.yaml
cat /opt/nomiso/backups/$TS/override.yaml > "$PROXY_DIR/$PROXY_OVERRIDE"
EOF
```

## 7. DNS record (Tushar, in Cloudflare)

In the zone that holds `$NOMISO_HOST`, add a record:

| Field | Value |
|---|---|
| Type | `A` |
| Name | the first label of `$NOMISO_HOST` |
| IPv4 address | `$ORIGIN` |
| Proxy status | **Proxied** (orange cloud) |
| TTL | Auto |

- Add no AAAA record.
- Leave the zone's SSL/TLS mode as it is. It should be **Full (strict)**.
- Do this **before** step 8. Caddy asks for the certificate as soon as it reloads. If the name doesn't resolve yet, that first attempt fails and Caddy only retries later.

Check: `dig +short "$NOMISO_HOST"` should print Cloudflare addresses, not `$ORIGIN`.

Rollback: delete the record.

## 8. Caddyfile (proxy-side change 2 of 2)

### 8a. Build and validate a candidate, without changing anything

The candidate is validated in a throwaway container that uses the proxy's own image.

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
cd "$PROXY_DIR"
if grep -q 'BEGIN nomiso' "$PROXY_CADDYFILE"; then echo 'already appended'; exit 1; fi
install -d -m 0700 /opt/nomiso/backups/$TS
cp -p "$PROXY_CADDYFILE" /opt/nomiso/backups/$TS/Caddyfile
cat "$PROXY_CADDYFILE" /opt/nomiso/Caddyfile.fragment > /opt/nomiso/backups/$TS/Caddyfile.next
proxy=$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")
docker run --rm --network none ${PROXY_ENV_FILE:+--env-file "$PROXY_DIR/$PROXY_ENV_FILE"} \
  -v /opt/nomiso/backups/$TS/Caddyfile.next:/etc/caddy/Caddyfile:ro \
  "$(docker inspect -f '{{.Config.Image}}' "$proxy")" caddy validate --config /etc/caddy/Caddyfile
EOF
```

Expect `Valid configuration`.

### 8b. Append to the live file and validate it in the running Caddy

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
cd "$PROXY_DIR"
test -s /opt/nomiso/backups/$TS/Caddyfile
cmp -s "$PROXY_CADDYFILE" /opt/nomiso/backups/$TS/Caddyfile || { echo 'live Caddyfile changed since 8a'; exit 1; }
cat /opt/nomiso/Caddyfile.fragment >> "$PROXY_CADDYFILE"
stat -c '%u:%g %a' "$PROXY_CADDYFILE"
proxy=$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")
docker exec "$proxy" caddy validate --config /etc/caddy/Caddyfile
EOF
```

Expect the owner and mode unchanged from step 0, and `Valid configuration`.

If it is not valid, restore the file. The running Caddy still has the old config, so nothing else needs undoing:

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
test -s /opt/nomiso/backups/$TS/Caddyfile
cat /opt/nomiso/backups/$TS/Caddyfile > "$PROXY_DIR/$PROXY_CADDYFILE"
EOF
```

### 8c. Reload, only if 8b was valid

This is a graceful reload, not a restart.

```sh
remote <<'EOF'
docker exec "$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")" caddy reload --config /etc/caddy/Caddyfile
EOF
```

Then run the check and diff. Next, check the certificate on the server itself, bypassing Cloudflare. It can take a minute to appear:

```sh
curl -sS --resolve "$NOMISO_HOST:443:$ORIGIN" "https://$NOMISO_HOST/healthz"
```

Rollback, valid only while nobody else has edited the Caddyfile since 8a. Otherwise use the cut in `docs/HOSTING.md` → "Remove it all":

```sh
remote <<'EOF'
set -eu
: "${TS:?}"
test -s /opt/nomiso/backups/$TS/Caddyfile
cat /opt/nomiso/backups/$TS/Caddyfile > "$PROXY_DIR/$PROXY_CADDYFILE"
proxy=$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")
docker exec "$proxy" caddy validate --config /etc/caddy/Caddyfile
docker exec "$proxy" caddy reload --config /etc/caddy/Caddyfile
EOF
```

## 9. Verify

```sh
curl -sS "https://$NOMISO_HOST/healthz"
curl -sS "https://$NOMISO_HOST/.well-known/oauth-protected-resource/mcp"
./deploy/vps/check.sh > /tmp/nomiso-check-after.txt && diff /tmp/nomiso-check-before.txt /tmp/nomiso-check-after.txt
```

Expect:
- `{"status":"ok"}`;
- `"resource":"https://<NOMISO_HOST>/mcp"`;
- only the expected lines changed in the diff.

Send the connector URL, `https://<NOMISO_HOST>/mcp`, to the founders privately.

## Day to day

- **Stub output:**
  ```sh
  remote <<< 'cd /opt/nomiso && docker compose ps && docker compose logs --tail=50'
  ```
- **Copy the logs to the Mac for `go run ./m0/summarize`.** `m0-results/raw/` is gitignored. This overwrites local stub logs from tunnel runs:
  ```sh
  scp "$SERVER:/opt/nomiso/data/*.jsonl" m0-results/raw/
  ```
- **Stop between test sessions and start before the next one.** Either way the stub starts empty, so each founder reconnects, or removes and re-adds, their connector.
  ```sh
  remote <<< 'cd /opt/nomiso && docker compose stop'
  remote <<< 'cd /opt/nomiso && docker compose start'
  ```
- **New stub version.**
  1. Repeat step 2's `go build`, `cp` and `git rev-parse` lines.
  2. Run:
     ```sh
     scp -r bin/vps/build bin/vps/REVISION "$SERVER:/opt/nomiso/"
     remote <<< 'cd /opt/nomiso && docker compose up -d --build --wait'
     ```
  3. Same effect on state: the stub starts empty.
- **Switch the instruction text** for the no-typing test (`docs/prompts/M0-no-typing.md`). Needs the `compose.yaml` that passes `-instructions`: copy it once with `scp bin/vps/compose.yaml "$SERVER:/opt/nomiso/"` after repeating step 2's `cp` line. Then, with `VARIANT` set to `asked`, `auto`, `ask-once` or `click`:
  ```sh
  remote <<EOF
  set -eu
  case "$VARIANT" in asked|auto|ask-once|click) ;; *) echo "bad VARIANT"; exit 1 ;; esac
  cd /opt/nomiso
  sed -i '/^NOMISO_M0_INSTRUCTIONS=/d' .env
  echo NOMISO_M0_INSTRUCTIONS=$VARIANT >> .env
  docker compose config --quiet
  docker compose up -d --wait
  grep '"event":"start"' data/calls.jsonl | tail -1
  EOF
  ```
  The last line must show the new variant. This recreates the container, so the stub starts empty and every connector is re-added.
