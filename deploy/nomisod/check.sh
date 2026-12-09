#!/bin/sh
# Before/after check for deploying nomisod on the shared host (docs/DEPLOY.md).
# The nomisod twin of deploy/vps/check.sh. Read-only. Run from the Mac, at the
# repo root, before the first server step and again after each one:
#
#   ./deploy/nomisod/check.sh > /tmp/nomisod-check-before.txt
#   ./deploy/nomisod/check.sh > /tmp/nomisod-check-after.txt
#   diff /tmp/nomisod-check-before.txt /tmp/nomisod-check-after.txt
#
# Host values come from the private ~/nomiso-private/site.env (or
# $NOMISO_SITE_ENV); keep the output files out of the repo, they name the host.
#
# Every neighbour line must stay the same, including the proxy's container ID
# and start time, and so must the M0 stub's line ("nomiso"; the stub stays
# stopped). Expected changes, each in its own step: the "nomisod" line, a new
# container /nomisod-nomisod-1, and nomisod_access in proxy-networks.
# "SERVER-CHECK-FAILED" means the server half did not run: the result proves
# nothing, so run it again.
#
# Prints status codes, redirect targets, container IDs and start times only:
# no environment variables and no file contents.
set -u
NOMISO_SITE_ENV=${NOMISO_SITE_ENV:-$HOME/nomiso-private/site.env}
. "$NOMISO_SITE_ENV" || exit 1
: "${SERVER:?}" "${ORIGIN:?}" "${NOMISO_HOST:?}" "${NOMISOD_HOST:?}" "${PROXY_PROJECT:?}" "${PROXY_SERVICE:?}" "${CHECK_URLS:?}"
UA=nomiso-hosting-check/1

status() {
	curl -sS -o /dev/null -m 20 -A "$UA" -w '%{http_code} %{redirect_url}' "$@" 2>&1 | tr '\n' ' '
}

for url in $CHECK_URLS; do
	case $url in
	https://*)
		host=${url#https://}
		host=${host%%/*}
		printf 'via-cloudflare %-38s %s\n' "$url" "$(status "$url")"
		printf 'origin-direct  %-38s %s\n' "$url" "$(status --resolve "$host:443:$ORIGIN" "$url")"
		;;
	*) printf 'plain          %-38s %s\n' "$url" "$(status "$url")" ;;
	esac
done
printf 'nomiso         %-38s %s\n' "https://$NOMISO_HOST/healthz" "$(status "https://$NOMISO_HOST/healthz")"
printf 'nomisod        %-38s %s\n' "https://$NOMISOD_HOST/healthz" "$(status "https://$NOMISOD_HOST/healthz")"

server_part() {
	ssh -o BatchMode=yes -o ConnectTimeout=15 "$SERVER" \
		"PROXY_PROJECT='$PROXY_PROJECT' PROXY_SERVICE='$PROXY_SERVICE' sh -s" <<'EOF'
set -eu
ids=$(docker ps -q)
test -n "$ids"
# index, not .State.Health: some Docker versions error on containers without
# a healthcheck, which would silently drop their line (the proxy has none).
# Captured first so a failing inspect stops the script instead of a pipe.
lines=$(docker inspect -f 'container {{.Name}} id={{slice .Id 0 12}} started={{.State.StartedAt}} restarts={{.RestartCount}} health={{with index .State "Health"}}{{.Status}}{{else}}none{{end}}' $ids)
printf '%s\n' "$lines" | sort
proxy=$(docker ps -q --filter "label=com.docker.compose.project=$PROXY_PROJECT" --filter "label=com.docker.compose.service=$PROXY_SERVICE")
test -n "$proxy" || { echo 'no running proxy container'; exit 1; }
printf '%s\n' "$lines" | grep -q "id=$proxy " || { echo 'proxy container line missing'; exit 1; }
test "$(printf '%s\n' "$lines" | wc -l)" -eq "$(printf '%s\n' "$ids" | wc -l)" || { echo 'a container line is missing'; exit 1; }
docker inspect -f 'proxy-networks {{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}' "$proxy"
EOF
}
if out=$(server_part 2>&1); then
	printf '%s\n' "$out"
	echo 'server-check ok'
else
	printf 'SERVER-CHECK-FAILED %s\n' "$(printf '%s' "$out" | tr '\n' ' ')"
	exit 1
fi
