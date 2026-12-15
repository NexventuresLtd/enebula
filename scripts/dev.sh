#!/usr/bin/env bash
# Local demo runner for Enebula Charge.
#
#   scripts/dev.sh start    start everything that is not already running
#   scripts/dev.sh stop     stop what this script started
#   scripts/dev.sh status   show what is running
#
# Starts: private PostgreSQL (scripts/dev-db.sh, port ${ENEBULA_PG_PORT:-5436}),
# fake NexPay :8099, the API :8000 (OCPP gateway :9000), two simulated chargers
# (DOVE-01, DOVE-02) and the web dev server on ${WEB_PORT:-5273}.
#
# Safe to run again: a process already running (recorded and verified) is left
# alone. `stop` signals only a recorded pid, and only after checking in /proc
# that it is still the very program this script started. It never starts,
# stops or flushes Redis: Redis must already be running (REDIS_URL, default
# redis://127.0.0.1:6379/7). Secrets are generated into .env.local (git-ignored,
# mode 600) and the fake NexPay keys into .dev/ (also git-ignored); nothing is
# printed.
#
# Pids are in .dev/pids/<name>.pid, logs in .dev/logs/<name>.log.

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DEV="${ROOT}/.dev"
PIDS="${DEV}/pids"
LOGS="${DEV}/logs"
BIN="${ROOT}/backend/bin"
ENV_FILE="${ROOT}/.env.local"

API_PORT="${API_PORT:-8000}"
OCPP_PORT="${OCPP_PORT:-9000}"
NEXPAY_PORT="${NEXPAY_PORT:-8099}"
WEB_PORT="${WEB_PORT:-5273}"
REDIS_URL="${REDIS_URL:-redis://127.0.0.1:6379/7}"

die() {
	echo "dev: $*" >&2
	exit 1
}
info() { echo "dev: $*"; }

listening() { ss -Hltn "sport = :$1" 2>/dev/null | grep -q .; }

# The program a recorded pid must still be running, to count as ours: an
# absolute path under this checkout (matched in /proc/<pid>/cmdline).
expected_for() {
	case "$1" in
	fake-nexpay | api) echo "${BIN}/$1" ;;
	sim-DOVE-01 | sim-DOVE-02) echo "${BIN}/ocpp-sim" ;;
	web) echo "${ROOT}/web/node_modules" ;;
	esac
}

# ours NAME: succeeds when the recorded pid is alive and is our process.
ours() {
	local name="$1" pid want cmd exe
	[[ -f "${PIDS}/${name}.pid" ]] || return 1
	pid="$(cat "${PIDS}/${name}.pid" 2>/dev/null || true)"
	[[ "${pid}" =~ ^[0-9]+$ ]] || return 1
	[[ -r "/proc/${pid}/cmdline" ]] || return 1
	want="$(expected_for "${name}")"
	cmd="$(tr '\0' ' ' <"/proc/${pid}/cmdline" 2>/dev/null || true)"
	if [[ "${name}" == "web" ]]; then
		# pnpm/vite started from web/: check the working directory instead.
		[[ "$(readlink "/proc/${pid}/cwd" 2>/dev/null || true)" == "${ROOT}/web" ]] || return 1
		[[ "${cmd}" == *pnpm* || "${cmd}" == *vite* || "${cmd}" == *node* ]] || return 1
		return 0
	fi
	[[ "${cmd}" == "${want}"* ]] || return 1
	[[ "${name}" != sim-* || "${cmd}" == *"--id ${name#sim-} "* ]] || return 1
	# Same checkout: the process's own executable is the one under this tree
	# (Linux appends " (deleted)" when a rebuild replaced the file).
	exe="$(readlink "/proc/${pid}/exe" 2>/dev/null || true)"
	[[ "${exe}" == "${want}" || "${exe}" == "${want} (deleted)" ]]
}

record() { echo "$2" >"${PIDS}/$1.pid"; }

# launch NAME LOGNAME CMD...: start detached in its own session; record the pid.
launch() {
	local name="$1"
	shift
	setsid nohup "$@" >>"${LOGS}/${name}.log" 2>&1 &
	record "${name}" "$!"
}

wait_port() {
	local port="$1" what="$2" i
	for i in $(seq 1 80); do
		listening "${port}" && return 0
		sleep 0.5
	done
	die "${what} did not start on :${port}; see ${LOGS}"
}

stop_one() {
	local name="$1" pid i
	if ! ours "${name}"; then
		if [[ -f "${PIDS}/${name}.pid" ]]; then
			info "${name}: recorded pid is not ours (or already gone); not signalling it"
			rm -f "${PIDS}/${name}.pid"
		fi
		return 0
	fi
	pid="$(cat "${PIDS}/${name}.pid")"
	# Each was started with setsid, so its pid is its process group id: this
	# also ends vite's children, and nothing else.
	if [[ "$(ps -o pgid= -p "${pid}" | tr -d ' ')" == "${pid}" ]]; then
		kill -TERM -- "-${pid}" 2>/dev/null || true
	else
		kill -TERM "${pid}" 2>/dev/null || true
	fi
	for i in $(seq 1 30); do
		kill -0 "${pid}" 2>/dev/null || break
		sleep 0.5
	done
	if kill -0 "${pid}" 2>/dev/null && ours "${name}"; then
		kill -KILL "${pid}" 2>/dev/null || true
	fi
	rm -f "${PIDS}/${name}.pid"
	info "${name}: stopped"
}

redis_ok() {
	# Read-only PING; nothing else is ever sent to Redis.
	local hostport host port
	hostport="${REDIS_URL#redis://}"
	hostport="${hostport%%/*}"
	hostport="${hostport##*@}"
	host="${hostport%%:*}"
	port="${hostport##*:}"
	[[ "${port}" == "${hostport}" ]] && port=6379
	{ exec 9<>"/dev/tcp/${host}/${port}"; } 2>/dev/null || return 1
	printf 'PING\r\n' >&9
	local reply=""
	read -r -t 2 reply <&9 || true
	exec 9<&- 9>&-
	[[ "${reply}" == +PONG* ]]
}

# ensure_env KEY VALUE: append KEY=VALUE to .env.local when KEY is absent.
ensure_env() {
	grep -q -E "^$1=" "${ENV_FILE}" 2>/dev/null && return 0
	(umask 077 && printf '%s=%s\n' "$1" "$2" >>"${ENV_FILE}")
	chmod 600 "${ENV_FILE}"
}

rand_hex() { od -An -tx1 -N"$1" /dev/urandom | tr -d ' \n'; }

need_free_or_ours() {
	local name="$1" port="$2"
	if listening "${port}" && ! ours "${name}"; then
		die "port ${port} is already in use by another program; ${name} was not started. Free it or change the port."
	fi
}

cmd_start() {
	mkdir -p "${PIDS}" "${LOGS}" "${BIN}"
	redis_ok || die "Redis is not answering at ${REDIS_URL}. Start it yourself (this script never starts or stops Redis)."

	"${ROOT}/scripts/dev-db.sh" start
	[[ -f "${ENV_FILE}" ]] || die "${ENV_FILE} missing after dev-db start"
	ensure_env JWT_SECRET "$(rand_hex 32)"
	ensure_env OPS_ADMIN_EMAIL "admin@enebula.local"
	ensure_env OPS_ADMIN_PASSWORD "$(rand_hex 12)"

	need_free_or_ours fake-nexpay "${NEXPAY_PORT}"
	need_free_or_ours api "${API_PORT}"
	listening "${OCPP_PORT}" && ! ours api && die "port ${OCPP_PORT} is already in use by another program"
	need_free_or_ours web "${WEB_PORT}"

	info "building the backend programs"
	(cd "${ROOT}/backend" && go build -o "${BIN}/" ./cmd/api ./cmd/migrate ./cmd/seed ./cmd/fake-nexpay ./cmd/ocpp-sim)

	set -a
	# shellcheck disable=SC1090
	. "${ENV_FILE}"
	set +a

	"${BIN}/migrate" up
	"${BIN}/seed" --env-file "${ENV_FILE}"
	set -a
	# shellcheck disable=SC1090
	. "${ENV_FILE}" # the seed may have added charger passwords
	set +a

	# Fake NexPay makes new keys every time it starts, so the API must be
	# started after it and restarted with it.
	if ! ours fake-nexpay; then
		ours api && stop_one api
		rm -f "${DEV}/nexpay-client.pem" "${DEV}/nexpay-webhook.key"
		(umask 077 && launch fake-nexpay "${BIN}/fake-nexpay" --addr "127.0.0.1:${NEXPAY_PORT}" \
			--client-key-out "${DEV}/nexpay-client.pem" --webhook-key-out "${DEV}/nexpay-webhook.key" \
			--webhook-url "http://127.0.0.1:${API_PORT}/api/v1/webhooks/nexpay" --settle-after 3s)
		wait_port "${NEXPAY_PORT}" "fake NexPay"
	fi

	if ! ours api; then
		(
			export ENEBULA_ENV=development HTTP_ADDR="127.0.0.1:${API_PORT}" OCPP_ADDR="127.0.0.1:${OCPP_PORT}"
			export PUBLIC_BASE_URL="http://localhost:${WEB_PORT}" CORS_ORIGINS="http://localhost:${WEB_PORT}"
			export OTP_DEV_ECHO=true ALLOW_SIMULATED_CHARGERS=true REDIS_URL
			export PAYMENT_DEFAULT=nexpay NEXPAY_BASE_URL="http://127.0.0.1:${NEXPAY_PORT}" NEXPAY_KEY_ID=pk_test_enebula_dev
			export NEXPAY_PRIVATE_KEY="${DEV}/nexpay-client.pem"
			NEXPAY_WEBHOOK_KEY="$(tr -d '\n' <"${DEV}/nexpay-webhook.key")"
			export NEXPAY_WEBHOOK_KEY
			launch api "${BIN}/api"
		)
		wait_port "${API_PORT}" "the API"
		wait_port "${OCPP_PORT}" "the OCPP gateway"
	fi

	local n
	for n in 01 02; do
		if ! ours "sim-DOVE-${n}"; then
			(
				export "DOVE_${n}_OCPP_PASSWORD"
				launch "sim-DOVE-${n}" "${BIN}/ocpp-sim" --id "DOVE-${n}" --url "ws://127.0.0.1:${OCPP_PORT}/ocpp" \
					--password-env "DOVE_${n}_OCPP_PASSWORD" --meter-interval 5s
			)
		fi
	done

	if ! ours web; then
		[[ -d "${ROOT}/web/node_modules" ]] || (cd "${ROOT}/web" && pnpm install --frozen-lockfile)
		(cd "${ROOT}/web" && WEB_PORT="${WEB_PORT}" API_PORT="${API_PORT}" launch web pnpm exec vite --host 127.0.0.1)
		wait_port "${WEB_PORT}" "the web server"
	fi

	cmd_status
}

cmd_stop() {
	local n
	stop_one web
	for n in 02 01; do stop_one "sim-DOVE-${n}"; done
	stop_one api
	stop_one fake-nexpay
	"${ROOT}/scripts/dev-db.sh" stop
	info "Redis was not touched."
}

cmd_status() {
	local n s
	"${ROOT}/scripts/dev-db.sh" status || true
	for s in "fake-nexpay:${NEXPAY_PORT}" "api:${API_PORT}" "web:${WEB_PORT}" "sim-DOVE-01:" "sim-DOVE-02:"; do
		n="${s%%:*}"
		if ours "${n}"; then
			info "${n}: running (pid $(cat "${PIDS}/${n}.pid"))"
		else
			info "${n}: not running"
		fi
	done
	redis_ok && info "redis: answering (not managed by this script)" || info "redis: NOT answering"
	if curl -fsS --max-time 3 "http://127.0.0.1:${API_PORT}/api/v1/health" 2>/dev/null; then echo; fi
	info "web http://localhost:${WEB_PORT}   api http://localhost:${API_PORT}   ocpp ws://localhost:${OCPP_PORT}/ocpp/<id>"
	info "staff login: OPS_ADMIN_EMAIL / OPS_ADMIN_PASSWORD in ${ENV_FILE}"
}

case "${1:-}" in
start) cmd_start ;;
stop) cmd_stop ;;
status) cmd_status ;;
*)
	echo "usage: $0 start|stop|status" >&2
	exit 2
	;;
esac
