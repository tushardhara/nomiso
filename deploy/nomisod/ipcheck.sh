#!/bin/sh
# Proves which client address nomisod's per-IP OAuth limits see behind
# Cloudflare and the shared Caddy (docs/DEPLOY.md, "Client IP" and step 12).
# Run from the Mac, at the repo root, with nomisod live:
#
#   ./deploy/nomisod/ipcheck.sh
#
# It uses POST /register, which allows 10 requests a minute per client address
# and counts each one before reading the body (internal/oauth/register.go).
# The body is {}, so every allowed request is a 400 and nothing is stored.
#   0. The Cloudflare ranges in Caddyfile.fragment equal Cloudflare's live
#      lists. A stale list fails safe (a new edge range is keyed by the edge
#      address) but should be updated.
#   1. Direct to the origin, bypassing Cloudflare, 11 requests that each forge
#      a different address in every client-IP header. Expect ten 400s, then
#      429: nomisod keyed them all by the Mac's real address, so forged
#      headers from a direct connection are ignored.
#   2. Through Cloudflare, from the same Mac. Expect 429: the key is the Mac's
#      address (from CF-Connecting-IP), the one step 1 used up. A 400 means
#      the key is something else, such as Cloudflare's edge address.
#   3. Through Cloudflare, from the same Mac, forging CF-Connecting-IP and
#      the other client-IP headers. Expect 429: the forged value was not
#      used, because Cloudflare set CF-Connecting-IP itself. 403 means
#      Cloudflare refused the request, which is also safe. 400 means a
#      visitor can choose its address through the front door.
#   4. Through Cloudflare, from the server (another client). Expect 400: a
#      different client has its own allowance.
# Steps 1 to 4 must run within one minute, so the script runs them back to
# back. Wait a minute after any earlier run, or step 1 starts part-used.
# All requests use IPv4 (curl -4), so the Mac shows Cloudflare and the origin
# the same address. A VPN that splits traffic would break that.
#
# Prints status codes only: no addresses, no environment, no file contents.
set -u
NOMISO_SITE_ENV=${NOMISO_SITE_ENV:-$HOME/nomiso-private/site.env}
. "$NOMISO_SITE_ENV" || exit 1
: "${SERVER:?}" "${ORIGIN:?}" "${NOMISOD_HOST:?}"
UA=nomisod-ipcheck/1
here=$(dirname "$0")
url=https://$NOMISOD_HOST/register
fail=0

post() {
	curl -4 -sS -o /dev/null -m 20 -A "$UA" -w '%{http_code}' -X POST \
		-H 'Content-Type: application/json' --data '{}' "$@" 2>/dev/null || printf 'curl-error'
}

# 0. Cloudflare's ranges.
ranges_in_fragment() {
	awk '$1 == "remote_ip" { for (i = 2; i <= NF; i++) print $i }' "$here/Caddyfile.fragment" | sort
}
live=$( (curl -fsS -m 20 https://www.cloudflare.com/ips-v4/ && echo && curl -fsS -m 20 https://www.cloudflare.com/ips-v6/) 2>/dev/null | tr -d '\r' | grep -v '^$' | sort)
if [ -z "$live" ]; then
	echo 'step 0 cloudflare-ranges could-not-fetch (not a failure; check by hand)'
elif [ "$live" = "$(ranges_in_fragment)" ]; then
	echo 'step 0 cloudflare-ranges same'
else
	echo 'step 0 cloudflare-ranges DIFFERENT (< live, > fragment): update Caddyfile.fragment (docs/DEPLOY.md, "Cloudflare ranges")'
	tmp=$(mktemp)
	ranges_in_fragment > "$tmp"
	printf '%s\n' "$live" | diff - "$tmp" | sed 's/^/  /'
	rm -f "$tmp"
	fail=1
fi

# 1. Direct to the origin with forged headers.
codes=
i=1
while [ "$i" -le 11 ]; do
	forged=198.51.100.$i
	codes="$codes $(post --resolve "$NOMISOD_HOST:443:$ORIGIN" \
		-H "CF-Connecting-IP: $forged" -H "Nomiso-Client-IP: $forged" \
		-H "X-Forwarded-For: $forged" -H "X-Real-IP: $forged" -H "True-Client-IP: $forged" "$url")"
	i=$((i + 1))
done
echo "step 1 origin-direct-forged$codes"
if [ "$codes" != " 400 400 400 400 400 400 400 400 400 400 429" ]; then
	echo 'step 1 FAIL: expected ten 400s then 429. All 400 means forged headers from a direct connection were trusted.'
	fail=1
fi

# 2. Through Cloudflare, same Mac.
code=$(post "$url")
echo "step 2 via-cloudflare-same-client $code"
if [ "$code" != 429 ]; then
	echo 'step 2 FAIL: expected 429. 400 means nomisod did not key this request by the Mac'"'"'s address (likely the Cloudflare edge address); 403 is a Cloudflare challenge, so check Security -> Events.'
	fail=1
fi

# 3. Through Cloudflare, same Mac, forged headers.
forged=198.51.100.200
code=$(post -H "CF-Connecting-IP: $forged" -H "Nomiso-Client-IP: $forged" \
	-H "X-Forwarded-For: $forged" -H "X-Real-IP: $forged" -H "True-Client-IP: $forged" "$url")
echo "step 3 via-cloudflare-forged $code"
case $code in
429) ;;
403) echo 'step 3 note: Cloudflare refused the forged header (403); the value did not reach nomisod' ;;
*)
	echo 'step 3 FAIL: expected 429. 400 means a forged CF-Connecting-IP sent through Cloudflare reached nomisod as the client address.'
	fail=1
	;;
esac

# 4. Through Cloudflare, from the server.
code=$(ssh -o BatchMode=yes -o ConnectTimeout=15 "$SERVER" \
	"curl -4 -sS -o /dev/null -m 20 -A '$UA' -w '%{http_code}' -X POST -H 'Content-Type: application/json' --data '{}' 'https://$NOMISOD_HOST/register'" 2>/dev/null || printf 'ssh-or-curl-error')
echo "step 4 via-cloudflare-other-client $code"
if [ "$code" != 400 ]; then
	echo 'step 4 FAIL: expected 400. 429 means clients share one key; 403 is a Cloudflare challenge.'
	fail=1
fi

if [ "$fail" -eq 0 ]; then
	echo 'ipcheck PASS: nomisod keys requests by the visitor address Cloudflare saw, and ignores forged client-IP headers, direct or through Cloudflare'
else
	echo 'ipcheck FAIL'
	exit 1
fi
