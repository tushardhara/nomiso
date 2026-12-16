#!/bin/sh
# workspace.sh: supervised provisioning of Nōmiso cloud workspaces on one
# Docker host (docs/cloud.md). Each workspace is Compose project
# nomiso-ws-<id> from workspace.compose.yaml, reached only through the
# shared Caddy proxy (Caddyfile.example) at https://<id>.<domain>.
#
# POSIX sh, not Go: every step is a docker or docker compose call, and the
# operator runs it from a checkout with nothing to build.
#
# Settings, from the environment (never from a file this script sources):
#   NOMISO_CLOUD_DOMAIN           workspaces are <id>.<domain> (required)
#   NOMISO_CLOUD_IMAGE            the nomisod image, a pinned tag (required)
#   NOMISO_CLOUD_STATE            state directory (default /var/lib/nomiso-cloud):
#                                 inventory, routes/, exports/, paused, lock
#   NOMISO_CLOUD_SHARED_ENV       mail settings and any model key shared by all
#                                 workspaces, mode 0600 (default $STATE/shared.env)
#   NOMISO_CLOUD_PROXY            the Caddy container (default nomiso-cloud-proxy)
#   NOMISO_CLOUD_MAX_WORKSPACES   capacity ceiling (default 100)
#   NOMISO_CLOUD_PURGE_DAYS       recovery window after delete (default 30)
#   NOMISO_CLOUD_LLM_DAILY_TOKENS per-workspace daily model tokens (default 100000)
#   NOMISO_CLOUD_LLM_MONTHLY_TOKENS per-workspace monthly model tokens (default 2000000)
#   DOCKER                        the docker command (default docker; tests stub it)
set -eu
umask 077

usage() {
	cat >&2 <<'EOF'
usage: workspace.sh create ORG_NAME ADMIN_NAME ADMIN_EMAIL
       workspace.sh list | health [ID]
       workspace.sh upgrade (ID | all)
       workspace.sh stop ID | start ID
       workspace.sh export ID
       workspace.sh delete ID [-no-export]
       workspace.sh purge [-days N]
       workspace.sh pause | resume | reconnect
EOF
	exit 2
}

die() {
	printf 'workspace.sh: %s\n' "$*" >&2
	exit 1
}

NL='
'
TAB=$(printf '\t')

# matches RE VALUE: VALUE is one line and all of it matches the ERE.
matches() {
	case $2 in *"$NL"*) return 1 ;; esac
	printf '%s\n' "$2" | grep -Eqx -- "$1"
}

need() { # NAME VALUE RE WHAT
	matches "$3" "$2" || die "$1: want $4"
}

DOCKER=${DOCKER:-docker}
HERE=$(cd "$(dirname "$0")" && pwd)
TEMPLATE=$HERE/workspace.compose.yaml
STATE=${NOMISO_CLOUD_STATE:-/var/lib/nomiso-cloud}
DOMAIN=${NOMISO_CLOUD_DOMAIN:-}
IMAGE=${NOMISO_CLOUD_IMAGE:-}
SHARED_ENV=${NOMISO_CLOUD_SHARED_ENV:-$STATE/shared.env}
PROXY=${NOMISO_CLOUD_PROXY:-nomiso-cloud-proxy}
MAX=${NOMISO_CLOUD_MAX_WORKSPACES:-100}
PURGE_DAYS=${NOMISO_CLOUD_PURGE_DAYS:-30}

ID_RE='w[0-9a-f]{15}'
PATH_RE='/[A-Za-z0-9._/-]*'
need NOMISO_CLOUD_STATE "$STATE" "$PATH_RE" "an absolute path of A-Z a-z 0-9 . _ / -"
need NOMISO_CLOUD_SHARED_ENV "$SHARED_ENV" "$PATH_RE" "an absolute path of A-Z a-z 0-9 . _ / -"
need NOMISO_CLOUD_PROXY "$PROXY" '[A-Za-z0-9][A-Za-z0-9_.-]{0,62}' "a container name"
need NOMISO_CLOUD_MAX_WORKSPACES "$MAX" '[0-9]{1,5}' "a whole number"
need NOMISO_CLOUD_PURGE_DAYS "$PURGE_DAYS" '[0-9]{1,4}' "a whole number of days"
if [ -n "${NOMISO_CLOUD_LLM_DAILY_TOKENS:-}" ]; then
	need NOMISO_CLOUD_LLM_DAILY_TOKENS "$NOMISO_CLOUD_LLM_DAILY_TOKENS" '[1-9][0-9]{0,9}' "a whole number of tokens above 0"
fi
if [ -n "${NOMISO_CLOUD_LLM_MONTHLY_TOKENS:-}" ]; then
	need NOMISO_CLOUD_LLM_MONTHLY_TOKENS "$NOMISO_CLOUD_LLM_MONTHLY_TOKENS" '[1-9][0-9]{0,11}' "a whole number of tokens above 0"
fi
INV=$STATE/inventory
ROUTES=$STATE/routes
EXPORTS=$STATE/exports

# The settings a command that runs Compose needs, checked before any change.
need_compose() {
	need NOMISO_CLOUD_DOMAIN "$DOMAIN" '([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}' "a lower-case domain such as cloud.example.com"
	need NOMISO_CLOUD_IMAGE "$IMAGE" '[A-Za-z0-9][A-Za-z0-9._/:@-]{0,254}' "an image reference such as ghcr.io/tushardhara/nomiso:1.2.3"
	[ -f "$SHARED_ENV" ] || die "NOMISO_CLOUD_SHARED_ENV: $SHARED_ENV is not a file"
	[ -z "$(find "$SHARED_ENV" -prune -perm -004)" ] || die "$SHARED_ENV is readable by everyone; chmod 600 it"
}

mkdir -p "$ROUTES" "$EXPORTS"
[ -f "$INV" ] || : >"$INV"

# One change at a time: the capacity check and the inventory need it.
lock() {
	mkdir "$STATE/lock" 2>/dev/null || die "another workspace.sh is running (or one was killed: remove $STATE/lock)"
	trap 'rmdir "$STATE/lock"' EXIT
	trap 'exit 130' INT TERM
}

# The inventory: one line per workspace, tab-separated:
#   id, state (active, stopped, deleted, purged), since (epoch seconds the
#   state began), created (UTC), organization name (last: it has spaces).
field() { # ID N
	awk -F "$TAB" -v id="$1" -v n="$2" '$1 == id { print $n }' "$INV"
}

set_state() { # ID STATE
	awk -F "$TAB" -v OFS="$TAB" -v id="$1" -v st="$2" -v now="$(date +%s)" \
		'$1 == id { $2 = st; $3 = now } { print }' "$INV" >"$INV.new"
	mv "$INV.new" "$INV"
}

known() { # ID [STATE...]: the workspace exists, in one of the states if given
	need ID "$1" "$ID_RE" "a workspace id from list"
	st=$(field "$1" 2)
	[ -n "$st" ] || die "no workspace $1"
	[ $# -gt 1 ] || return 0
	id=$1
	shift
	for want in "$@"; do
		[ "$st" = "$want" ] && return 0
	done
	die "workspace $id is $st; this needs it $*"
}

# compose ID ARGS...: docker compose on the workspace's project, with the
# values the template reads. The shared env file's values are never printed.
compose() {
	ws=$1
	shift
	NOMISO_WS_ID=$ws NOMISO_WS_ORG=$(field "$ws" 5) NOMISO_CLOUD_DOMAIN=$DOMAIN NOMISO_CLOUD_IMAGE=$IMAGE \
		NOMISO_CLOUD_SHARED_ENV=$SHARED_ENV $DOCKER compose -p "nomiso-ws-$ws" -f "$TEMPLATE" "$@"
}

reload_proxy() {
	$DOCKER exec "$PROXY" caddy reload --config /etc/caddy/Caddyfile >/dev/null 2>&1 ||
		die "reloading the proxy ($PROXY) failed; check: $DOCKER exec $PROXY caddy validate --config /etc/caddy/Caddyfile"
}

# route ID: attach the proxy to the workspace's network (only the proxy and
# that workspace are on it) and write its route. Both are safe to repeat.
route() {
	net=nomiso-ws-$1_default
	if ! $DOCKER network inspect --format '{{range .Containers}}{{.Name}} {{end}}' "$net" | tr ' ' '\n' | grep -qx -- "$PROXY"; then
		$DOCKER network connect "$net" "$PROXY"
	fi
	cat >"$ROUTES/$1.caddy.new" <<EOF
@ws_$1 host $1.$DOMAIN
handle @ws_$1 {
	request_header Nomiso-Client-IP {remote_host}
	reverse_proxy nomiso-ws-$1:8080
}
EOF
	mv "$ROUTES/$1.caddy.new" "$ROUTES/$1.caddy"
}

# unroute ID: the host answers 404 from the next reload on.
unroute() {
	rm -f "$ROUTES/$1.caddy"
	if $DOCKER network inspect --format '{{range .Containers}}{{.Name}} {{end}}' "nomiso-ws-$1_default" 2>/dev/null | tr ' ' '\n' | grep -qx -- "$PROXY"; then
		$DOCKER network disconnect "nomiso-ws-$1_default" "$PROXY"
	fi
}

new_id() {
	while :; do
		id=w$(od -An -N8 -tx1 /dev/urandom | tr -d ' \n' | cut -c1-15)
		matches "$ID_RE" "$id" && [ -z "$(field "$id" 1)" ] && break
	done
	printf '%s\n' "$id"
}

used() { awk -F "$TAB" '$2 != "purged"' "$INV" | wc -l | tr -d ' '; }

cmd_create() {
	[ $# -eq 3 ] || usage
	# ASCII only, a subset of what nomisod accepts (org.ValidName).
	# shortcut: no accented letters in organization names; widen with a test when a team needs them.
	need ORG_NAME "$1" "[A-Za-z0-9][A-Za-z0-9 .,&'()-]{0,59}" "1 to 60 of A-Z a-z 0-9 space . , & ' ( ) -"
	need ADMIN_NAME "$2" '[a-z][a-z0-9-]{0,31}' "a-z, 0-9 and -, starting with a letter, at most 32"
	need ADMIN_EMAIL "$3" '[A-Za-z0-9._%+-]{1,64}@[A-Za-z0-9.-]{1,189}\.[A-Za-z]{2,63}' "a plain email address"
	need_compose
	lock
	[ ! -e "$STATE/paused" ] || die "new workspaces are paused (workspace.sh resume)"
	n=$(used)
	[ "$n" -lt "$MAX" ] || die "capacity ceiling reached: $n of $MAX workspaces (NOMISO_CLOUD_MAX_WORKSPACES); purge deleted ones or raise it"
	id=$(new_id)
	printf '%s\t%s\t%s\t%s\t%s\n' "$id" creating "$(date +%s)" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$1" >>"$INV"
	# Undo everything on any failure from here: a fresh workspace holds no data yet.
	trap 'undo_create "$id"' EXIT
	compose "$id" up -d --wait --wait-timeout 120 >&2
	$DOCKER exec "nomiso-ws-$id" nomisod admin bootstrap "$2" "$3" >/dev/null
	route "$id"
	reload_proxy
	set_state "$id" active
	trap 'rmdir "$STATE/lock"' EXIT
	cat <<EOF
created $id for $1
  web:    https://$id.$DOMAIN/signin  ($2 <$3> is its first admin, and invites the team at /admin)
  MCP:    https://$id.$DOMAIN/mcp
EOF
}

undo_create() {
	trap - EXIT
	printf 'workspace.sh: create failed; removing workspace %s\n' "$1" >&2
	unroute "$1" 2>/dev/null || :
	compose "$1" down -v >/dev/null 2>&1 || :
	$DOCKER exec "$PROXY" caddy reload --config /etc/caddy/Caddyfile >/dev/null 2>&1 || :
	awk -F "$TAB" -v id="$1" '$1 != id' "$INV" >"$INV.new" && mv "$INV.new" "$INV"
	rmdir "$STATE/lock"
	exit 1
}

cmd_list() {
	[ $# -eq 0 ] || usage
	now=$(date +%s)
	printf 'ID\tSTATE\tDAYS\tCREATED\tORGANIZATION\n'
	awk -F "$TAB" -v OFS="$TAB" -v now="$now" '{ print $1, $2, int((now - $3) / 86400), $4, $5 }' "$INV"
	p=
	[ ! -e "$STATE/paused" ] || p="; new workspaces are paused"
	printf '%s of %s workspaces used%s\n' "$(used)" "$MAX" "$p"
}

# health [ID]: the container and proxy state of active workspaces (or one);
# exit 1 if any active one is not healthy, for a cron or monitor.
cmd_health() {
	[ $# -le 1 ] || usage
	if [ $# -eq 1 ]; then
		known "$1"
		ids=$1
	else
		ids=$(awk -F "$TAB" '$2 == "active" || $2 == "stopped" { print $1 }' "$INV")
	fi
	bad=0
	for id in $ids; do
		st=$(field "$id" 2)
		c=$($DOCKER inspect --format '{{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{end}}' "nomiso-ws-$id" 2>/dev/null || echo missing)
		r=no-route
		[ ! -f "$ROUTES/$id.caddy" ] || r=routed
		printf '%s\t%s\t%s\t%s\n' "$id" "$st" "$c" "$r"
		if [ "$st" = active ] && [ "$c $r" != "running healthy routed" ]; then
			bad=1
		fi
	done
	return $bad
}

cmd_upgrade() {
	[ $# -eq 1 ] || usage
	need_compose
	lock
	if [ "$1" = all ]; then
		ids=$(awk -F "$TAB" '$2 == "active" { print $1 }' "$INV")
	else
		known "$1" active
		ids=$1
	fi
	for id in $ids; do
		# Recreates the container only if the image or template changed;
		# nomisod applies migrations at start.
		compose "$id" up -d --wait --wait-timeout 120 >&2
		printf 'upgraded %s to %s\n' "$id" "$IMAGE"
	done
}

cmd_stop() {
	[ $# -eq 1 ] || usage
	need_compose
	lock
	known "$1" active
	unroute "$1"
	reload_proxy
	compose "$1" stop >&2
	set_state "$1" stopped
	printf 'stopped %s: https://%s.%s answers 404; its data stays\n' "$1" "$1" "$DOMAIN"
}

# start ID: a stopped workspace, or a deleted one inside its recovery window.
cmd_start() {
	[ $# -eq 1 ] || usage
	need_compose
	lock
	known "$1" stopped deleted active
	compose "$1" up -d --wait --wait-timeout 120 >&2
	route "$1"
	reload_proxy
	set_state "$1" active
	printf 'started %s: https://%s.%s\n' "$1" "$1" "$DOMAIN"
}

# export ID: a verified copy of the workspace's database, by nomisod admin
# backup in a one-off container on the same volume (safe while it runs).
export_ws() {
	# nomisod admin with no command prints its usage; a failed run does not.
	usage_text=$(compose "$1" run --rm --no-deps -T nomisod admin 2>&1 || :)
	case $usage_text in
	*"usage: nomisod admin"*) ;;
	*) die "could not run nomisod admin in a one-off container for $1; nothing exported" ;;
	esac
	case $usage_text in
	*"backup -out"*) ;;
	*) die "this image has no 'nomisod admin backup', so nothing can be exported yet (docs/cloud.md, Export); delete -no-export keeps the volume for the recovery window" ;;
	esac
	mkdir -p "$EXPORTS/$1"
	out=$EXPORTS/$1/$(date -u +%Y%m%dT%H%M%SZ).db
	# shortcut: the copy goes through the volume, so the volume needs room for a second copy of the database.
	if ! compose "$1" run --rm --no-deps -T --entrypoint sh nomisod -c \
		'rm -f /data/.export.db && nomisod admin backup -out /data/.export.db >&2 && cat /data/.export.db; s=$?; rm -f /data/.export.db; exit $s' >"$out.part"; then
		rm -f "$out.part"
		die "export of $1 failed"
	fi
	mv "$out.part" "$out"
	printf 'exported %s to %s (personal data: keep it private)\n' "$1" "$out"
}

cmd_export() {
	[ $# -eq 1 ] || usage
	need_compose
	lock
	known "$1" active stopped
	export_ws "$1"
}

# delete ID [-no-export]: export, take the host off the proxy, remove the
# container and network, and keep the volume until purge.
cmd_delete() {
	[ $# -eq 1 ] || { [ $# -eq 2 ] && [ "$2" = -no-export ]; } || usage
	need_compose
	lock
	# creating: a create that was killed part way; it holds no data yet.
	known "$1" active stopped creating
	[ $# -eq 2 ] || export_ws "$1"
	unroute "$1"
	reload_proxy
	compose "$1" down >&2
	set_state "$1" deleted
	printf 'deleted %s: sessions and tokens no longer reach anything; the volume nomiso-ws-%s_data stays for %s days (start %s restores it), then purge removes it and its exports\n' \
		"$1" "$1" "$PURGE_DAYS" "$1"
}

# purge [-days N]: remove the volume and exports of every workspace deleted
# at least N days ago (default NOMISO_CLOUD_PURGE_DAYS). Nothing is left.
cmd_purge() {
	days=$PURGE_DAYS
	if [ $# -eq 2 ] && [ "$1" = -days ]; then
		need -days "$2" '[0-9]{1,4}' "a whole number of days"
		days=$2
	elif [ $# -ne 0 ]; then
		usage
	fi
	lock
	cutoff=$(($(date +%s) - days * 86400))
	for id in $(awk -F "$TAB" -v c="$cutoff" '$2 == "deleted" && $3 <= c { print $1 }' "$INV"); do
		$DOCKER volume rm "nomiso-ws-${id}_data" >/dev/null
		rm -rf "${EXPORTS:?}/$id"
		set_state "$id" purged
		printf 'purged %s\n' "$id"
	done
}

# reconnect: attach the proxy and write the route of every active workspace
# again, as after the proxy container was recreated.
cmd_reconnect() {
	[ $# -eq 0 ] || usage
	need_compose
	lock
	for id in $(awk -F "$TAB" '$2 == "active" { print $1 }' "$INV"); do
		route "$id"
	done
	reload_proxy
	printf 'routes written for %s active workspaces\n' "$(awk -F "$TAB" '$2 == "active"' "$INV" | wc -l | tr -d ' ')"
}

[ $# -ge 1 ] || usage
cmd=$1
shift
case $cmd in
create | list | health | upgrade | stop | start | export | delete | purge | reconnect) "cmd_$cmd" "$@" ;;
pause)
	[ $# -eq 0 ] || usage
	: >"$STATE/paused"
	echo "new workspaces paused"
	;;
resume)
	[ $# -eq 0 ] || usage
	rm -f "$STATE/paused"
	echo "new workspaces allowed"
	;;
*) usage ;;
esac
