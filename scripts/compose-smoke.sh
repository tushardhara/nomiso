#!/bin/sh
# The standalone install's smoke test (compose.yaml; CI job compose-smoke).
# With no settings and no keys: builds this checkout, starts it, checks the
# start-up log says no outside service is used, signs a fictional person in
# through the development mailbox, checks the data survives down and up,
# then removes the containers, volume and image it made.
#
# Needs Docker with Compose 2.24+, curl, and port 8080 free on 127.0.0.1.
# Uses its own Compose project, nomiso-smoke, so it never touches yours.
set -eu
cd "$(dirname "$0")/.."

if [ -e .env ]; then
	echo "compose-smoke: .env exists; this test runs with no settings, so move it away first" >&2
	exit 1
fi

base=http://localhost:8080
email=smoke@example.com
# A tag of its own, so `down --rmi all` removes only what this test built.
export NOMISO_VERSION=0.0.0-smoke
jar=$(mktemp)
dc() { docker compose -p nomiso-smoke "$@"; }
fail() {
	echo "compose-smoke: FAIL: $*" >&2
	dc logs --no-color nomisod >&2 || true
	exit 1
}
cleanup() {
	rm -f "$jar"
	dc down -v --rmi all >/dev/null 2>&1 || true
}
trap cleanup EXIT
trap 'exit 130' INT TERM

echo "== build and start"
dc up -d --build --wait --wait-timeout 120 || fail "did not become healthy"
curl -fsS "$base/healthz" | grep -q '"status":"ok"' || fail "/healthz"

echo "== no keys, no outside services"
logs=$(dc logs --no-color nomisod)
for want in "profile default (from default)" \
	"mail: development mode, writing emails to /data/mail"; do
	printf '%s\n' "$logs" | grep -qF "$want" || fail "start-up log lacks: $want"
done
# The wording names more variables once providers can be chosen; "not set" stays.
printf '%s\n' "$logs" | grep -qE '^.*llm: .*not set' || fail "start-up log does not say no LLM is set"
[ "$(dc exec -T nomisod id -u)" = 10101 ] || fail "nomisod does not run as UID 10101"

echo "== sign in through the development mailbox"
dc exec -T nomisod nomisod admin person add smoke "$email" || fail "person add"
status=$(curl -sS -o /dev/null -w '%{http_code}' -c "$jar" -H "Origin: $base" \
	--data-urlencode "email=$email" "$base/signin")
[ "$status" = 200 ] || fail "POST /signin answered $status"
# The email is written just after the answer.
i=0
until msg=$(dc exec -T nomisod sh -c 'cat /data/mail/*' 2>/dev/null) && [ -n "$msg" ]; do
	i=$((i + 1))
	[ "$i" -lt 15 ] || fail "no email in /data/mail"
	sleep 1
done
printf '%s\n' "$msg" | grep -qx "To: $email" || fail "the email is not to $email"
code=$(printf '%s\n' "$msg" | sed -n 's/^ *\([0-9]\{6\}\)$/\1/p' | head -n 1)
[ -n "$code" ] || fail "no 6-digit code in the email"
got=$(curl -sS -o /dev/null -w '%{http_code} %{redirect_url}' -b "$jar" -c "$jar" -H "Origin: $base" \
	--data-urlencode "code=$code" "$base/signin/code")
[ "$got" = "303 $base/" ] || fail "POST /signin/code answered '$got', want '303 $base/'"
status=$(curl -sS -o /dev/null -w '%{http_code}' -b "$jar" "$base/")
[ "$status" = 200 ] || fail "GET / with the new session answered $status"

echo "== data survives down and up"
dc down || fail "down"
dc up -d --wait --wait-timeout 120 || fail "did not become healthy again"
dc exec -T nomisod nomisod admin person list | grep -qF "$email" || fail "the person is gone after down and up"

echo "compose-smoke: ok"
