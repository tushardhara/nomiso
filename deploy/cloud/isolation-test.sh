#!/bin/sh
# isolation-test.sh: the cloud kit end to end on this machine's Docker
# (docs/cloud.md, "Isolation tests"). Opt-in: not part of make check or CI.
#
# Builds this checkout as a throwaway image, starts Caddy from
# Caddyfile.example with its internal CA (no public certificate, no DNS:
# curl --connect-to sends https://<id>.example.test to it), creates two
# workspaces with workspace.sh, and checks that A's sign-in session fails on
# B's host, the containers are locked down and cannot reach each other, an
# unknown host gets 404, the capacity ceiling and pause refuse a create, and
# stop, start, delete and purge do what they say. Everything it creates
# (containers, volumes, networks, the image, the state directory) is
# removed on exit, pass or fail.
#
#   sh deploy/cloud/isolation-test.sh
#
# Needs docker with compose 2.24+, curl, and ports 127.0.0.1:${E2E_PORT:-18443}
# and 127.0.0.1:${E2E_HTTP_PORT:-18080}.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
run=$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')
work=$(mktemp -d "${TMPDIR:-/tmp}/nomiso-cloud-e2e.XXXXXX")
port=${E2E_PORT:-18443}
http_port=${E2E_HTTP_PORT:-18080}
caddy_image=${E2E_CADDY_IMAGE:-caddy:2.11-alpine}
domain=example.test

export DOCKER=docker
export NOMISO_CLOUD_STATE="$work/state" NOMISO_CLOUD_DOMAIN=$domain NOMISO_CLOUD_IMAGE="nomiso-cloud-e2e:$run"
export NOMISO_CLOUD_SHARED_ENV="$work/shared.env" NOMISO_CLOUD_PROXY="nomiso-cloud-e2e-proxy-$run"
export NOMISO_CLOUD_MAX_WORKSPACES=2
proxy=$NOMISO_CLOUD_PROXY

ws() { sh "$here/workspace.sh" "$@"; }

fail() {
	printf 'FAIL: %s\n' "$*"
	exit 1
}

ok() { printf 'ok: %s\n' "$*"; }

cleanup() {
	status=$?
	set +e
	echo "== clean up"
	for id in $(awk -F '	' '{ print $1 }' "$NOMISO_CLOUD_STATE/inventory" 2>/dev/null); do
		docker network disconnect -f "nomiso-ws-${id}_default" "$proxy" >/dev/null 2>&1
		NOMISO_WS_ID=$id NOMISO_WS_ORG=x docker compose -p "nomiso-ws-$id" -f "$here/workspace.compose.yaml" \
			down -v --remove-orphans >/dev/null 2>&1
	done
	docker rm -fv "$proxy" >/dev/null 2>&1
	docker image rm "$NOMISO_CLOUD_IMAGE" >/dev/null 2>&1
	rm -rf "$work"
	left=$(docker ps -a --format '{{.Names}}' | grep -E "^nomiso-ws-|$proxy" || :)
	[ -z "$left" ] || printf 'left behind: %s\n' "$left"
	[ "$status" = 0 ] && echo "PASS" || echo "FAILED (exit $status)"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

# c HOST ARGS...: curl to https://HOST/... through the test proxy.
c() {
	host=$1
	shift
	curl -sk --max-time 15 --connect-to "$host:443:127.0.0.1:$port" "$@"
}

status_of() { c "$1" -o /dev/null -w '%{http_code}' "https://$1$2"; }

echo "== build this checkout as $NOMISO_CLOUD_IMAGE"
docker build -q -t "$NOMISO_CLOUD_IMAGE" --build-arg VERSION=0.0.0-e2e "$root" >/dev/null

echo "== start the proxy: Caddyfile.example with Caddy's internal CA"
mkdir -p "$NOMISO_CLOUD_STATE/routes"
printf 'NOMISO_DEV_MAILDIR=/data/mail\n' >"$NOMISO_CLOUD_SHARED_ENV" # test only: codes go to the volume
chmod 600 "$NOMISO_CLOUD_SHARED_ENV"
{
	printf '{\n\tlocal_certs\n}\n\n'
	cat "$here/Caddyfile.example"
} >"$work/Caddyfile"
chmod 644 "$work/Caddyfile"
docker run -d --name "$proxy" -p "127.0.0.1:$port:443" -p "127.0.0.1:$http_port:80" -e NOMISO_CLOUD_DOMAIN=$domain \
	-v "$work/Caddyfile:/etc/caddy/Caddyfile:ro" -v "$NOMISO_CLOUD_STATE/routes:/etc/caddy/workspaces:ro" \
	"$caddy_image" >/dev/null
docker exec "$proxy" caddy validate --config /etc/caddy/Caddyfile >/dev/null 2>&1 || fail "caddy validate rejected Caddyfile.example"
ok "caddy validate accepts Caddyfile.example ($(docker exec "$proxy" caddy version | cut -d' ' -f1))"

echo "== create two workspaces"
out=$(ws create "Ada's Lab & Co." ada ada@example.com)
a=$(printf '%s\n' "$out" | sed -n 's/^created \(w[0-9a-f]*\) for.*/\1/p')
out=$(ws create "Basalt Works" bo bo@example.com)
b=$(printf '%s\n' "$out" | sed -n 's/^created \(w[0-9a-f]*\) for.*/\1/p')
[ -n "$a" ] && [ -n "$b" ] && [ "$a" != "$b" ] || fail "create did not print two ids"
ha=$a.$domain hb=$b.$domain
ok "created A=$a and B=$b"
ws list

echo "== routing"
for i in 1 2 3; do
	c "$ha" "https://$ha/.well-known/oauth-protected-resource" | grep -qF "\"resource\":\"https://$ha/mcp\"" || fail "A's host did not answer as A"
	c "$hb" "https://$hb/.well-known/oauth-protected-resource" | grep -qF "\"resource\":\"https://$hb/mcp\"" || fail "B's host did not answer as B"
done
ok "each host answers as its own workspace (3 times each)"
for host in "w0000000000000000.$domain" "nope.$domain" "x.$a.$domain"; do
	s=$(status_of "$host" /healthz || :)
	case $host in
	x.*) [ "$s" = 000 ] || [ "$s" = 404 ] || fail "$host answered $s" ;; # no certificate for two labels
	*) [ "$s" = 404 ] || fail "$host answered $s, want 404" ;;
	esac
	ok "unknown host $host: $s"
done
for host in "$ha" "nope.$domain" other.test; do
	got=$(curl -s --max-time 15 -o /dev/null -w '%{http_code} %{redirect_url}' -H "Host: $host" "http://127.0.0.1:$http_port/healthz")
	[ "$got" = "308 https://$host/healthz" ] || fail "plain HTTP for $host answered '$got'"
	ok "plain HTTP for $host: $got (nothing is proxied over HTTP)"
done
docker logs "nomiso-ws-$a" 2>&1 | grep -qF "organization Ada's Lab & Co.," || fail "A's organization name did not arrive intact"
ok "A's organization name arrived intact: Ada's Lab & Co."

echo "== A's sign-in session on B's host"
jar=$work/jar
s=$(c "$ha" -o /dev/null -w '%{http_code}' -c "$jar" -H "Origin: https://$ha" --data-urlencode "email=ada@example.com" "https://$ha/signin")
[ "$s" = 200 ] || fail "POST /signin on A answered $s"
i=0
until msg=$(docker exec "nomiso-ws-$a" sh -c 'cat /data/mail/*' 2>/dev/null) && [ -n "$msg" ]; do
	i=$((i + 1))
	[ "$i" -lt 15 ] || fail "no email in A's mailbox"
	sleep 1
done
code=$(printf '%s\n' "$msg" | sed -n 's/^ *\([0-9]\{6\}\)$/\1/p' | head -n 1)
got=$(c "$ha" -o /dev/null -w '%{http_code} %{redirect_url}' -b "$jar" -c "$jar" -H "Origin: https://$ha" \
	--data-urlencode "code=$code" "https://$ha/signin/code")
[ "$got" = "303 https://$ha/" ] || fail "POST /signin/code on A answered '$got'"
session=$(awk '$6 == "nomiso_session" { print $7 }' "$jar")
[ -n "$session" ] || fail "no session cookie from A"
s=$(c "$ha" -o /dev/null -w '%{http_code}' -b "nomiso_session=$session" "https://$ha/")
[ "$s" = 200 ] || fail "A's session on A answered $s"
ok "A's session works on A: GET / 200"
got=$(c "$hb" -o /dev/null -w '%{http_code} %{redirect_url}' -b "nomiso_session=$session" "https://$hb/")
[ "$got" = "303 https://$hb/signin" ] || fail "A's session on B answered '$got'"
ok "A's session on B: GET / -> $got"
s=$(c "$hb" -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $session" "https://$hb/api/me")
[ "$s" = 401 ] || fail "A's session as a bearer token on B's /api/me answered $s"
ok "A's session as a bearer token on B's /api/me: $s"
s=$(c "$hb" -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $session" -H 'Content-Type: application/json' \
	-H 'Accept: application/json, text/event-stream' --data '{"jsonrpc":"2.0","id":1,"method":"tools/list"}' "https://$hb/mcp")
[ "$s" = 401 ] || fail "A's session on B's /mcp answered $s"
ok "A's session on B's /mcp: $s"

echo "== containers"
for id in "$a" "$b"; do
	n=nomiso-ws-$id
	got=$(docker inspect --format '{{.Config.User}} ro={{.HostConfig.ReadonlyRootfs}} privileged={{.HostConfig.Privileged}} capdrop={{.HostConfig.CapDrop}} secopt={{.HostConfig.SecurityOpt}} nanocpus={{.HostConfig.NanoCpus}} memory={{.HostConfig.Memory}} pids={{.HostConfig.PidsLimit}} ports={{len .HostConfig.PortBindings}}' "$n")
	[ "$got" = "10101:10101 ro=true privileged=false capdrop=[ALL] secopt=[no-new-privileges:true] nanocpus=500000000 memory=268435456 pids=128 ports=0" ] ||
		fail "$n: $got"
	ok "$n: $got"
	uid=$(docker exec "$n" id -u)
	[ "$uid" = 10101 ] || fail "$n runs as $uid"
	mounts=$(docker inspect --format '{{range .Mounts}}{{.Type}}:{{.Name}}:{{.Destination}} {{end}}' "$n")
	[ "$mounts" = "volume:nomiso-ws-${id}_data:/data " ] || fail "$n mounts: $mounts"
	nets=$(docker inspect --format '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}' "$n")
	[ "$nets" = "nomiso-ws-${id}_default " ] || fail "$n networks: $nets"
	members=$(docker network inspect --format '{{range .Containers}}{{.Name}} {{end}}' "nomiso-ws-${id}_default" | tr ' ' '\n' | sort | tr '\n' ' ')
	ok "$n: uid $uid; mounts $mounts; networks $nets(members: $members)"
done
ipb=$(docker inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "nomiso-ws-$b")
for target in "nomiso-ws-$b:8080" "$ipb:8080"; do
	if docker exec "nomiso-ws-$a" wget -q -T 3 -O /dev/null "http://$target/healthz" 2>/dev/null; then
		fail "A reached B at $target"
	fi
	ok "A cannot reach B at $target"
done
docker exec "$proxy" wget -q -T 3 -O /dev/null "http://nomiso-ws-$b:8080/healthz" || fail "the proxy cannot reach B"
ok "the proxy reaches B directly (it is on B's network)"

echo "== capacity ceiling and pause"
if out=$(ws create "Third" cy cy@example.com 2>&1); then fail "a third create passed the ceiling of 2"; fi
printf '%s\n' "$out" | grep -qF "capacity ceiling reached: 2 of 2" || fail "ceiling message: $out"
ok "third create refused: $out"
ws pause
if out=$(NOMISO_CLOUD_MAX_WORKSPACES=5 ws create "Third" cy cy@example.com 2>&1); then fail "create passed the pause"; fi
printf '%s\n' "$out" | grep -qF "paused" || fail "pause message: $out"
ok "create while paused refused: $out"
ws resume

echo "== upgrade, stop and start keep the data"
ws upgrade all
ws stop "$a"
s=$(status_of "$ha" /healthz || :)
[ "$s" = 404 ] || fail "stopped A answered $s"
ok "stopped A's host: $s"
ws start "$a"
s=$(c "$ha" -o /dev/null -w '%{http_code}' -b "nomiso_session=$session" "https://$ha/")
[ "$s" = 200 ] || fail "A's session after stop and start answered $s"
ok "A's session after stop and start: GET / $s"

echo "== delete and purge B"
ws delete "$b" || fail "delete of B, with its export, failed"
exp=$(ls "$NOMISO_CLOUD_STATE/exports/$b/"*.db 2>/dev/null | head -n 1)
[ -n "$exp" ] || fail "delete left no export of B"
[ "$(head -c 15 "$exp")" = "SQLite format 3" ] || fail "B's export is not a SQLite database"
grep -qaF bo@example.com "$exp" || fail "B's export lacks B's admin"
if grep -qaF ada@example.com "$exp"; then fail "B's export holds A's admin"; fi
ok "delete exported B first: a SQLite copy with B's admin and nothing of A's"
s=$(status_of "$hb" /healthz || :)
[ "$s" = 404 ] || fail "deleted B answered $s"
ok "deleted B's host: $s"
[ -z "$(docker ps -aq --filter "name=^nomiso-ws-$b\$")" ] || fail "B's container is still there"
docker volume inspect "nomiso-ws-${b}_data" >/dev/null || fail "B's volume did not stay for the recovery window"
ok "B's container is gone; its volume stays for the recovery window"
ws purge
docker volume inspect "nomiso-ws-${b}_data" >/dev/null 2>&1 || fail "purge removed B inside its recovery window"
ws purge -days 0
if docker volume inspect "nomiso-ws-${b}_data" >/dev/null 2>&1; then fail "purge left B's volume"; fi
ok "purge -days 0 removed B's volume"
ws list
ws health
s=$(c "$ha" -o /dev/null -w '%{http_code}' -b "nomiso_session=$session" "https://$ha/")
[ "$s" = 200 ] || fail "A after B's purge answered $s"
ok "A is unaffected: GET / $s"
