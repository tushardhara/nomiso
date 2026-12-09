# Sourced, not run:  . deploy/vps/remote.sh
#
# Loads the private host values (~/nomiso-private/site.env, or $NOMISO_SITE_ENV)
# and defines remote(), which runs the shell script on stdin on $SERVER with
# those values, plus TS, as environment variables. Prints nothing itself.
NOMISO_SITE_ENV=${NOMISO_SITE_ENV:-$HOME/nomiso-private/site.env}
if [ -r "$NOMISO_SITE_ENV" ]; then
	. "$NOMISO_SITE_ENV"
else
	echo "missing $NOMISO_SITE_ENV (see deploy/vps/site.env.example)" >&2
fi

remote() {
	ssh -o BatchMode=yes -o ConnectTimeout=15 "${SERVER:?SERVER not set}" \
		"TS='${TS:-}' NOMISO_HOST='${NOMISO_HOST:-}' PROXY_DIR='${PROXY_DIR:-}' PROXY_PROJECT='${PROXY_PROJECT:-}' PROXY_SERVICE='${PROXY_SERVICE:-}' PROXY_COMPOSE='${PROXY_COMPOSE:-}' PROXY_CADDYFILE='${PROXY_CADDYFILE:-}' PROXY_OVERRIDE='${PROXY_OVERRIDE:-}' PROXY_ENV_FILE='${PROXY_ENV_FILE:-}' sh -s"
}
