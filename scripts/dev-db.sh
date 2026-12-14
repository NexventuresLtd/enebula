#!/usr/bin/env bash
# Private PostgreSQL 18 cluster for Enebula Charge development and tests.
#
#   scripts/dev-db.sh start    init on first run, start if stopped, wait until ready
#   scripts/dev-db.sh stop     fast shutdown of this project's cluster (if running)
#   scripts/dev-db.sh status   report whether this project's cluster is running
#   scripts/dev-db.sh reset    DESTRUCTIVE: stop, delete .pgdata and re-init
#
# The cluster lives in <repo>/.pgdata, listens on localhost only, port
# ${ENEBULA_PG_PORT:-5436}, with scram-sha-256 authentication everywhere.
# Roles: enebula_admin (superuser, used by tests to create databases) and
# enebula (application role, owner of database "enebula"). Passwords are
# random and written only to <repo>/.env.local (mode 600), never printed.
#
# This script only ever acts on the cluster in .pgdata: it never connects to,
# stops or signals any other PostgreSQL (e.g. the system cluster on :5435).

set -euo pipefail

PG_BIN="${ENEBULA_PG_BIN:-/usr/lib/postgresql/18/bin}"
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PGDATA_DIR="${REPO_ROOT}/.pgdata"
MARKER="${PGDATA_DIR}/.enebula-private"
LOG_FILE="${PGDATA_DIR}/server.log"
ENV_FILE="${REPO_ROOT}/.env.local"
ADMIN_ROLE="enebula_admin"
APP_ROLE="enebula"
APP_DB="enebula"
FORBIDDEN_PORT="5435" # system cluster, password unknown: never use
PWFILE=""
trap 'if [[ -n "${PWFILE}" ]]; then rm -f "${PWFILE}"; fi' EXIT

die() {
	echo "dev-db: $*" >&2
	exit 1
}

info() {
	echo "dev-db: $*"
}

need_binaries() {
	local b
	for b in initdb pg_ctl postgres psql pg_isready; do
		[[ -x "${PG_BIN}/${b}" ]] || die "missing ${PG_BIN}/${b} (PostgreSQL 18 server binaries)"
	done
}

random_password() {
	# 32 hex characters: URL-safe, no quoting issues in SQL or URLs.
	od -An -tx1 -N16 /dev/urandom | tr -d ' \n'
}

# The port recorded at init time; the cluster's own config uses it.
recorded_port() {
	sed -n 's/^port=//p' "${MARKER}" 2>/dev/null | head -n1
}

wanted_port() {
	local port="${ENEBULA_PG_PORT:-5436}"
	[[ "${port}" =~ ^[0-9]+$ ]] || die "ENEBULA_PG_PORT must be a number (got '${port}')"
	[[ "${port}" != "${FORBIDDEN_PORT}" ]] || die "port ${FORBIDDEN_PORT} belongs to the system cluster; choose another ENEBULA_PG_PORT"
	echo "${port}"
}

# Checks the listening sockets table only; nothing is contacted.
port_in_use() {
	local port="$1"
	command -v ss >/dev/null 2>&1 || return 1
	ss -Hltn "sport = :${port}" 2>/dev/null | grep -q .
}

# Runs psql against this cluster's Unix socket as the admin role. The SQL comes
# on stdin so that no password ever appears on a command line.
admin_psql() {
	local db="$1" port="$2" pw="$3"
	PGPASSWORD="${pw}" "${PG_BIN}/psql" -X -q -v ON_ERROR_STOP=1 \
		-h "${PGDATA_DIR}" -p "${port}" -U "${ADMIN_ROLE}" -d "${db}"
}

# Rewrites the two managed keys in .env.local, keeping every other line.
write_env() {
	local app_url="$1" admin_url="$2" tmp
	(
		umask 077
		tmp="$(mktemp "${ENV_FILE}.XXXXXX")"
		if [[ -f "${ENV_FILE}" ]]; then
			grep -v -E '^(DATABASE_URL|ENEBULA_TEST_ADMIN_URL)=' "${ENV_FILE}" >"${tmp}" || true
		fi
		{
			echo "DATABASE_URL=${app_url}"
			echo "ENEBULA_TEST_ADMIN_URL=${admin_url}"
		} >>"${tmp}"
		chmod 600 "${tmp}"
		mv -f "${tmp}" "${ENV_FILE}"
	)
}

is_running() {
	[[ -f "${PGDATA_DIR}/postmaster.pid" ]] || return 1
	"${PG_BIN}/pg_ctl" -D "${PGDATA_DIR}" status >/dev/null 2>&1
}

wait_ready() {
	local port="$1" i
	for i in $(seq 1 60); do
		if "${PG_BIN}/pg_isready" -q -h "${PGDATA_DIR}" -p "${port}" -d postgres; then
			return 0
		fi
		sleep 0.5
	done
	die "cluster did not become ready; see ${LOG_FILE}"
}

start_cluster() {
	local port="$1"
	"${PG_BIN}/pg_ctl" -D "${PGDATA_DIR}" -l "${LOG_FILE}" -w -t 60 start >/dev/null ||
		die "pg_ctl start failed; see ${LOG_FILE}"
	wait_ready "${port}"
}

init_cluster() {
	local port admin_pw app_pw pwfile
	port="$(wanted_port)"
	if port_in_use "${port}"; then
		die "port ${port} is already in use by another program; set ENEBULA_PG_PORT to a free port"
	fi
	[[ ! -e "${PGDATA_DIR}" ]] || die "${PGDATA_DIR} exists but is not an Enebula private cluster; refusing to touch it"

	admin_pw="$(random_password)"
	app_pw="$(random_password)"
	pwfile="$(umask 077 && mktemp)"
	PWFILE="${pwfile}"
	printf '%s\n' "${admin_pw}" >"${pwfile}"

	info "initialising private cluster in ${PGDATA_DIR} (port ${port})"
	(umask 077 && "${PG_BIN}/initdb" -D "${PGDATA_DIR}" -U "${ADMIN_ROLE}" --pwfile="${pwfile}" \
		--auth=scram-sha-256 --encoding=UTF8 --locale=C.UTF-8 >/dev/null) ||
		die "initdb failed"
	rm -f "${pwfile}"

	cat >>"${PGDATA_DIR}/postgresql.conf" <<EOF

# --- Enebula Charge private dev cluster (scripts/dev-db.sh) ---
port = ${port}
listen_addresses = 'localhost'
unix_socket_directories = '${PGDATA_DIR}'
password_encryption = 'scram-sha-256'
# Test packages run in parallel processes, each with its own pool.
max_connections = 200
EOF
	printf 'Enebula Charge private dev cluster; created by scripts/dev-db.sh\nport=%s\n' "${port}" >"${MARKER}"

	start_cluster "${port}"

	# Role and database for the application. Extensions that need a superuser
	# (earthdistance) are installed here so the app role can run migrations.
	admin_psql postgres "${port}" "${admin_pw}" <<SQL
\\set app_pw '${app_pw}'
CREATE ROLE ${APP_ROLE} LOGIN PASSWORD :'app_pw';
CREATE DATABASE ${APP_DB} OWNER ${APP_ROLE};
SQL
	admin_psql "${APP_DB}" "${port}" "${admin_pw}" <<SQL
CREATE EXTENSION IF NOT EXISTS cube;
CREATE EXTENSION IF NOT EXISTS earthdistance;
SQL

	write_env \
		"postgres://${APP_ROLE}:${app_pw}@localhost:${port}/${APP_DB}?sslmode=disable" \
		"postgres://${ADMIN_ROLE}:${admin_pw}@localhost:${port}/postgres?sslmode=disable"
	info "credentials written to ${ENV_FILE} (DATABASE_URL, ENEBULA_TEST_ADMIN_URL)"
}

cmd_start() {
	need_binaries
	if [[ ! -f "${MARKER}" ]]; then
		init_cluster
	fi
	local port
	port="$(recorded_port)"
	[[ -n "${port}" ]] || die "no port recorded in ${MARKER}; run 'scripts/dev-db.sh reset'"
	if [[ -n "${ENEBULA_PG_PORT:-}" && "${ENEBULA_PG_PORT}" != "${port}" ]]; then
		die "cluster was initialised on port ${port} but ENEBULA_PG_PORT=${ENEBULA_PG_PORT}; unset it or run 'reset'"
	fi
	if ! is_running; then
		if port_in_use "${port}"; then
			die "port ${port} is in use by another program; this cluster cannot start"
		fi
		info "starting private cluster on port ${port}"
		start_cluster "${port}"
	fi
	wait_ready "${port}"
	info "running on localhost:${port} (data ${PGDATA_DIR})"
}

cmd_stop() {
	need_binaries
	if [[ ! -f "${PGDATA_DIR}/postmaster.pid" ]]; then
		info "not running"
		return 0
	fi
	"${PG_BIN}/pg_ctl" -D "${PGDATA_DIR}" stop -m fast >/dev/null
	info "stopped"
}

cmd_status() {
	need_binaries
	if [[ ! -f "${MARKER}" ]]; then
		info "not initialised (run 'scripts/dev-db.sh start')"
		return 3
	fi
	if is_running; then
		info "running on localhost:$(recorded_port) (data ${PGDATA_DIR})"
	else
		info "stopped (port $(recorded_port), data ${PGDATA_DIR})"
		return 3
	fi
}

cmd_reset() {
	need_binaries
	[[ -f "${MARKER}" ]] || die "refusing to reset: ${MARKER} not found (not an Enebula private cluster)"
	# Re-init on the same port unless the caller asks for another one.
	ENEBULA_PG_PORT="${ENEBULA_PG_PORT:-$(recorded_port)}"
	export ENEBULA_PG_PORT
	cmd_stop
	info "deleting ${PGDATA_DIR}"
	rm -rf -- "${PGDATA_DIR}"
	cmd_start
}

case "${1:-}" in
start) cmd_start ;;
stop) cmd_stop ;;
status) cmd_status ;;
reset) cmd_reset ;;
*)
	echo "usage: $0 start|stop|status|reset" >&2
	exit 2
	;;
esac
