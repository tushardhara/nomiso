# Sourced, not run:  . deploy/nomisod/remote.sh
#
# The nomisod twin of deploy/vps/remote.sh. Loads the private host values
# (~/nomiso-private/site.env, or $NOMISO_SITE_ENV) and defines remote(),
# which runs the shell script on stdin on $SERVER with those values, plus TS
# (this install's backup folder) and REV (the image tag), as environment
# variables. Prints nothing itself. Secrets are never in site.env, so none
# pass through here.
NOMISO_SITE_ENV=${NOMISO_SITE_ENV:-$HOME/nomiso-private/site.env}
if [ -r "$NOMISO_SITE_ENV" ]; then
	. "$NOMISO_SITE_ENV"
else
	echo "missing $NOMISO_SITE_ENV (see deploy/vps/site.env.example and deploy/nomisod/site.env.example)" >&2
fi

remote() {
	for _v in "${TS:-}" "${REV:-}" "${NOMISO_HOST:-}" "${NOMISOD_HOST:-}" "${NOMISOD_MAIL_FROM:-}" "${R2_BUCKET:-}" "${R2_ENDPOINT:-}" \
		"${PROXY_DIR:-}" "${PROXY_PROJECT:-}" "${PROXY_SERVICE:-}" "${PROXY_COMPOSE:-}" "${PROXY_CADDYFILE:-}" "${PROXY_OVERRIDE:-}" "${PROXY_ENV_FILE:-}"; do
		case $_v in *"'"*) echo "remote: a site.env value contains a single quote" >&2; return 1 ;; esac
	done
	ssh -o BatchMode=yes -o ConnectTimeout=15 "${SERVER:?SERVER not set}" \
		"TS='${TS:-}' REV='${REV:-}' NOMISO_HOST='${NOMISO_HOST:-}' NOMISOD_HOST='${NOMISOD_HOST:-}' NOMISOD_MAIL_FROM='${NOMISOD_MAIL_FROM:-}' R2_BUCKET='${R2_BUCKET:-}' R2_ENDPOINT='${R2_ENDPOINT:-}' PROXY_DIR='${PROXY_DIR:-}' PROXY_PROJECT='${PROXY_PROJECT:-}' PROXY_SERVICE='${PROXY_SERVICE:-}' PROXY_COMPOSE='${PROXY_COMPOSE:-}' PROXY_CADDYFILE='${PROXY_CADDYFILE:-}' PROXY_OVERRIDE='${PROXY_OVERRIDE:-}' PROXY_ENV_FILE='${PROXY_ENV_FILE:-}' sh -s"
}
