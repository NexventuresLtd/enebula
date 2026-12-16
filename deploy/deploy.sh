#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
#  Enebula Charge — one-shot production deploy (Ubuntu/Debian, systemd, nginx, PostgreSQL 18 + PostGIS, Redis).
#  Conventions follow the Nex Pay deploy.
#
#  • Web  : https://charge.enebularw.com       → nginx serves web/dist, proxies /api/* to the Go API (same origin)
#  • API  : https://charge-api.enebularw.com   → nginx proxies the public API, payment webhooks and the chargers'
#                                                OCPP 1.6J WebSocket (wss://<api domain>/ocpp/<Pile Number>)
#  • Go   : static binaries (api, migrate) in a release directory; systemd unit enebula-api, HTTP on
#           127.0.0.1:<HTTP port> and the OCPP gateway on 127.0.0.1:<OCPP port>
#  • Releases: /opt/enebula/releases/<sha>-<time>/{bin,web/dist,deploy}; `current` symlink. A deploy whose API
#    fails its health check is rolled back automatically. `enebula rollback` switches back by hand.
#
#  Usage (on the server, from a checkout of this repository, as a sudoer):
#     sudo bash deploy/deploy.sh --install-packages  # first run: tools, DB, API, web, nginx, TLS, backups
#     sudo bash deploy/deploy.sh                     # update (idempotent)
#     sudo bash deploy/deploy.sh --backend-only      # Go API only (web copied from the current release)
#     sudo bash deploy/deploy.sh --frontend-only     # web app only (binaries copied from the current release)
#     sudo bash deploy/deploy.sh --no-certbot        # don't request TLS certificates
#     sudo bash deploy/deploy.sh --set-db-password   # change an EXISTING role's password to DATABASE_URL's
#  Overrides:  WEB_DOMAIN=… API_DOMAIN=… APP_DIR=… RUN_USER=… CERTBOT_EMAIL=…
#
#  Production env: backend/.env.p (gitignored — copy it onto the server once; template: backend/.env.p.example). It
#  is applied to $APP_DIR/backend/.env on the first run and whenever it changes. ENEBULA_ENV, the two listen
#  addresses, PUBLIC_BASE_URL, CORS_ORIGINS, TRUSTED_PROXIES and the development-only switches are forced here;
#  JWT_SECRET is generated once when missing and then kept. DNS A records for the two domains must point here.
#  The NexPay signing key goes to /etc/enebula/nexpay.pem (or backend/nexpay.pem next to .env.p: copied there).
#
#  Scope: only enebula-* units, the two nginx sites, /etc/nginx/conf.d/enebula.conf, /etc/nginx/snippets/enebula-*.conf,
#  /etc/enebula/, $APP_DIR, the database from DATABASE_URL and /usr/local/bin/enebula are touched. nginx is reloaded,
#  never restarted. PostgreSQL and Redis must listen on loopback only (checked).
# ─────────────────────────────────────────────────────────────────────────────
set -Eeuo pipefail
trap 'printf "\e[1;31m✖ deploy failed at line %s: %s\e[0m\n" "$LINENO" "$BASH_COMMAND" >&2' ERR

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SRC_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
APP_DIR="${APP_DIR:-/opt/enebula}"
WEB_DOMAIN="${WEB_DOMAIN:-charge.enebularw.com}"
API_DOMAIN="${API_DOMAIN:-charge-api.enebularw.com}"
SERVICE="enebula-api"
RUN_USER="${RUN_USER:-enebula}"
CONF_DIR=/etc/enebula
CONF_FILE="$CONF_DIR/deploy.conf"
CERTBOT_EMAIL="${CERTBOT_EMAIL:-}"
[[ -z "$CERTBOT_EMAIL" && -r "$CONF_FILE" ]] && CERTBOT_EMAIL="$(sed -n "s/^CERTBOT_EMAIL=//p" "$CONF_FILE")"
STATE_DIR=/var/lib/enebula-deploy
DATA_DIR=/var/lib/enebula
BACKUP_ROOT=/var/backups/enebula
ACME_ROOT=/var/www/html
RELEASES="$APP_DIR/releases"
ENV_FILE="$APP_DIR/backend/.env"
NEXPAY_KEY_FILE="$CONF_DIR/nexpay.pem"
KEEP_RELEASES=5
PG_MAJOR=18   # the schema uses uuidv7(), built into PostgreSQL 18

DO_BACKEND=1; DO_FRONTEND=1; DO_CERTBOT=1; INSTALL_PKGS=0; SET_DB_PASSWORD=0
for a in "$@"; do case "$a" in
  --backend-only) DO_FRONTEND=0;; --frontend-only) DO_BACKEND=0;; --no-certbot) DO_CERTBOT=0;;
  --install-packages) INSTALL_PKGS=1;; --set-db-password) SET_DB_PASSWORD=1;;
  --verbose|-v) set -x;; -h|--help) sed -n 2,31p "$0"; exit 0;; *) echo "unknown option $a (see --help)"; exit 1;; esac; done

WARNINGS=()
log()  { printf '\e[1;34m▶ %s\e[0m\n' "$*"; }
ok()   { printf '\e[1;32m✔ %s\e[0m\n' "$*"; }
warn() { printf '\e[1;33m! %s\e[0m\n' "$*"; WARNINGS+=("$*"); }
die()  { printf '\e[1;31m✖ %s\e[0m\n' "$*" >&2; exit 1; }
apt_install() {
  ((INSTALL_PKGS)) || die "missing: $* — install it (apt-get install $*) or rerun with --install-packages"
  log "apt-get install $*"
  NEEDRESTART_SUSPEND=1 NEEDRESTART_MODE=l DEBIAN_FRONTEND=noninteractive apt-get install -y -qq -o Dpkg::Options::=--force-confold "$@"
}
# find_tool NAME [extra dirs…] — PATH first (sudo resets it), then the usual install locations
find_tool() {
  local name="$1" d h p homes=(); shift
  command -v "$name" 2>/dev/null && return 0
  [[ -n "${SUDO_USER:-}" ]] && homes+=("$(getent passwd "$SUDO_USER" | cut -d: -f6)")
  homes+=(/root)
  local dirs=("$@" ${PNPM_HOME:+"$PNPM_HOME"} /usr/local/go/bin /snap/go/current/bin /usr/local/bin /usr/bin /snap/bin)
  for h in "${homes[@]}"; do
    [[ -d "$h" ]] || continue
    dirs+=("$h/.local/bin" "$h/go/bin" "$h/.local/share/pnpm" "$h/.npm-global/bin")
    while IFS= read -r p; do dirs+=("$p"); done < <(find "$h/.nvm/versions/node" "$h/.local/share/fnm" -maxdepth 4 -type d -name bin 2>/dev/null | sort -rV || true)
  done
  for d in "${dirs[@]}"; do [[ -x "$d/$name" ]] && { echo "$d/$name"; return 0; }; done
  return 1
}
port_busy() { ss -Hltn "sport = :$1" 2>/dev/null | grep -q .; }
public_listener() { ss -Hltn "sport = :$1" 2>/dev/null | awk '{print $4}' | grep -vqE '^(127\.|\[::1\]|::1)'; }
# free_port WANTED FROM TO — WANTED, or the first free port in FROM..TO when WANTED is taken
free_port() { local p; if ! port_busy "$1"; then echo "$1"; return; fi; for p in $(seq "$2" "$3"); do port_busy "$p" || { echo "$p"; return; }; done; return 1; }

[[ $EUID -eq 0 ]] || die "run with sudo"
printf '\e[1m\n═══ Enebula Charge — deploy ═══\e[0m\n'
echo "   source : $SRC_DIR"; echo "   app dir: $APP_DIR   service: $SERVICE (user $RUN_USER)"
echo "   web    : https://$WEB_DOMAIN   api: https://$API_DOMAIN"; echo

# ── 1. tools ────────────────────────────────────────────────────────────────
log "Checking required tools"
need=()
for t in nginx psql curl openssl ss redis-server; do
  command -v "$t" >/dev/null && continue
  case $t in psql) need+=(postgresql-client);; ss) need+=(iproute2);; *) need+=("$t");; esac
done
if ((DO_CERTBOT)) && ! command -v certbot >/dev/null; then need+=(certbot); fi
if ((${#need[@]})); then
  # nginx, psql and redis-server may already exist under another name; only the missing ones are installed
  ((INSTALL_PKGS)) && { NEEDRESTART_SUSPEND=1 DEBIAN_FRONTEND=noninteractive apt-get update -qq || true; }
  apt_install "${need[@]}"
fi
for svc in nginx redis-server; do systemctl is-active --quiet "$svc" || systemctl enable --now "$svc" >/dev/null 2>&1 || true; done
for svc in nginx postgresql redis-server; do systemctl is-active --quiet "$svc" && ok "$svc is running" || warn "$svc is not active (systemctl start $svc)"; done
# PostgreSQL and Redis must never be reachable from outside
for p in 5432 6379; do if public_listener "$p"; then warn "port $p listens on a non-loopback address — bind PostgreSQL/Redis to 127.0.0.1 and firewall it"; fi; done

GO=""; PNPM=""
if ((DO_BACKEND)); then
  GO="$(find_tool go)" || { apt_install golang-go; GO="$(find_tool go)"; } || die "Go not found"
  ok "go: $GO ($("$GO" version 2>/dev/null | awk '{print $3}'))"
fi
if ((DO_FRONTEND)); then
  NODE="$(find_tool node || true)"
  if [[ -z "$NODE" ]] || (( $("$NODE" -p 'process.versions.node.split(".")[0]' 2>/dev/null || echo 0) < 20 )); then
    ((INSTALL_PKGS)) || die "Node.js 20+ is required to build the web app (rerun with --install-packages, or install Node 22)"
    log "Installing Node.js 22 (NodeSource)"
    apt_install ca-certificates gnupg
    curl -fsSL https://deb.nodesource.com/setup_22.x | bash - >/dev/null
    apt_install nodejs
    NODE="$(find_tool node)" || die "Node.js installation failed"
  fi
  PATH="$(dirname "$NODE"):$PATH"; export PATH
  PNPM="$(find_tool pnpm "$(dirname "$NODE")" || true)"
  if [[ -z "$PNPM" ]]; then
    COREPACK="$(find_tool corepack "$(dirname "$NODE")" || true)"
    [[ -n "$COREPACK" ]] && "$COREPACK" enable pnpm >/dev/null 2>&1 || true
    PNPM="$(find_tool pnpm "$(dirname "$NODE")" || true)"
  fi
  if [[ -z "$PNPM" ]]; then
    NPM="$(find_tool npm "$(dirname "$NODE")" || true)"
    [[ -n "$NPM" ]] && "$NPM" install -g pnpm@10 >/dev/null 2>&1 || true
    PNPM="$(find_tool pnpm "$(dirname "$NODE")" || true)"
  fi
  [[ -n "$PNPM" ]] || die "pnpm is required (npm install -g pnpm@10)"
  ok "node $("$NODE" -v), pnpm $("$PNPM" --version)"
fi

# ── 2. service user + directories ───────────────────────────────────────────
id "$RUN_USER" >/dev/null 2>&1 || { useradd --system --home-dir "$DATA_DIR" --no-create-home --shell /usr/sbin/nologin "$RUN_USER"; ok "created system user $RUN_USER"; }
install -d -m 755 "$APP_DIR" "$APP_DIR/backend" "$RELEASES" "$STATE_DIR" "$ACME_ROOT"
install -d -m 750 -o "$RUN_USER" -g "$RUN_USER" "$DATA_DIR"
install -d -m 750 -o root -g "$RUN_USER" "$CONF_DIR"

# ── 3. environment file ─────────────────────────────────────────────────────
envget() { { grep -E "^$1=" "$ENV_FILE" || true; } | tail -1 | cut -d= -f2- | sed -E 's/^"(.*)"$/\1/; s/^'"'"'(.*)'"'"'$/\1/'; }
envset() { local v="${2//\\/\\\\}"; v="${v//&/\\&}"; v="${v//|/\\|}"
  if grep -qE "^$1=" "$ENV_FILE"; then sed -i "s|^$1=.*|$1=\"$v\"|" "$ENV_FILE"; else printf '%s="%s"\n' "$1" "$2" >> "$ENV_FILE"; fi; }
placeholder() { [[ -z "$1" || "$1" == *CHANGE_ME* || "$1" == *example.com* ]]; }
PROD_ENV="$SRC_DIR/backend/.env.p"
if [[ -f "$PROD_ENV" ]]; then
  PROD_SHA="$(sha1sum "$PROD_ENV" | cut -d' ' -f1)"
  if [[ ! -f "$ENV_FILE" || "$(cat "$STATE_DIR/env.sha" 2>/dev/null)" != "$PROD_SHA" ]]; then
    declare -A KEEP=()
    if [[ -f "$ENV_FILE" ]]; then for k in JWT_SECRET DATABASE_URL; do KEEP[$k]="$(envget $k)"; done; cp -p "$ENV_FILE" "$ENV_FILE.bak.$(date +%Y%m%d-%H%M%S)"; fi
    cp "$PROD_ENV" "$ENV_FILE"
    # never rotate these by accident: a new JWT_SECRET signs every customer out; the database URL carries the
    # generated password of the role
    for k in JWT_SECRET DATABASE_URL; do if [[ -n "${KEEP[$k]:-}" ]] && placeholder "$(envget $k)"; then envset "$k" "${KEEP[$k]}"; fi; done
    echo "$PROD_SHA" > "$STATE_DIR/env.sha"; ok "applied backend/.env.p → $ENV_FILE"
  fi
fi
[[ -f "$ENV_FILE" ]] || die "no production env file. Copy backend/.env.p.example to $SRC_DIR/backend/.env.p, fill it in and rerun"

# the NexPay signing key: a file path in NEXPAY_PRIVATE_KEY (or a PEM). Put it at /etc/enebula/nexpay.pem.
if [[ ! -f "$NEXPAY_KEY_FILE" && -f "$SRC_DIR/backend/nexpay.pem" ]]; then
  install -m 640 -o root -g "$RUN_USER" "$SRC_DIR/backend/nexpay.pem" "$NEXPAY_KEY_FILE"; ok "installed $SRC_DIR/backend/nexpay.pem → $NEXPAY_KEY_FILE"
fi
[[ -f "$NEXPAY_KEY_FILE" ]] && { chown root:"$RUN_USER" "$NEXPAY_KEY_FILE"; chmod 640 "$NEXPAY_KEY_FILE"; }

HTTP_PORT="$(envget HTTP_ADDR)"; HTTP_PORT="${HTTP_PORT##*:}"; [[ "$HTTP_PORT" =~ ^[0-9]+$ ]] || HTTP_PORT=8000
OCPP_PORT="$(envget OCPP_ADDR)"; OCPP_PORT="${OCPP_PORT##*:}"; [[ "$OCPP_PORT" =~ ^[0-9]+$ ]] || OCPP_PORT=9000
PREV_HTTP="$(cat "$STATE_DIR/http_port" 2>/dev/null || true)"; PREV_OCPP="$(cat "$STATE_DIR/ocpp_port" 2>/dev/null || true)"
# a port that is busy because OUR service holds it is fine; any other owner means moving to a free one
if [[ "$HTTP_PORT" != "$PREV_HTTP" ]] && port_busy "$HTTP_PORT"; then
  WANTED="$HTTP_PORT"; HTTP_PORT="$(free_port "$WANTED" 8001 8099)" || die "no free HTTP port"; warn "port $WANTED is in use — the API uses $HTTP_PORT"
fi
if [[ "$OCPP_PORT" != "$PREV_OCPP" ]] && port_busy "$OCPP_PORT"; then
  WANTED="$OCPP_PORT"; OCPP_PORT="$(free_port "$WANTED" 9001 9099)" || die "no free OCPP port"; warn "port $WANTED is in use — the OCPP gateway uses $OCPP_PORT"
fi
echo "$HTTP_PORT" > "$STATE_DIR/http_port"; echo "$OCPP_PORT" > "$STATE_DIR/ocpp_port"
envset ENEBULA_ENV production
envset HTTP_ADDR "127.0.0.1:$HTTP_PORT"; envset OCPP_ADDR "127.0.0.1:$OCPP_PORT"
envset PUBLIC_BASE_URL "https://$WEB_DOMAIN"; envset CORS_ORIGINS "https://$WEB_DOMAIN"
envset TRUSTED_PROXIES "127.0.0.1,::1"; envset OCPP_TRUSTED_PROXIES "127.0.0.1/32,::1/128"
envset ALLOW_SIMULATED_CHARGERS false; envset OTP_DEV_ECHO false; envset OCPP_ALLOW_INSECURE false
v="$(envget JWT_SECRET)"
if placeholder "$v" || [[ "$v" == "dev-only-change-me" ]] || (( ${#v} < 32 )); then envset JWT_SECRET "$(openssl rand -hex 32)"; warn "generated JWT_SECRET (kept on later deploys; back it up with the env file)"; fi
placeholder "$(envget REDIS_URL)" && envset REDIS_URL "redis://127.0.0.1:6379/0"
chown root:"$RUN_USER" "$ENV_FILE"; chmod 640 "$ENV_FILE"

placeholder "$(envget OPS_ADMIN_PASSWORD)" && die "set OPS_ADMIN_PASSWORD in backend/.env.p (the ops console sign-in; the API refuses to start without it)"
placeholder "$(envget OPS_ADMIN_EMAIL)" && die "set OPS_ADMIN_EMAIL in backend/.env.p"
if [[ -z "$CERTBOT_EMAIL" ]]; then v="$(envget OPS_ADMIN_EMAIL)"; [[ "$v" == *@* && "$v" != *.local && "$v" != *.example ]] && CERTBOT_EMAIL="$v"; fi
NEXPAY_KEY="$(envget NEXPAY_PRIVATE_KEY)"
if [[ "$(envget PAYMENT_DEFAULT)" != simulator ]]; then
  # The API exits at start when the signing key cannot be read, so settle it here. An inline PEM is left as it is;
  # anything else must be a file the service user can read: $NEXPAY_KEY_FILE (home directories are hidden from it).
  # A key kept anywhere else (e.g. /root/nexpay.pem) stays where it is: systemd reads it as root at each start and hands
  # the service a private in-memory copy (LoadCredential), which home-directory hiding and file modes do not block.
  CRED_PATH="/run/credentials/$SERVICE.service/nexpay.pem"
  KEY_DROPIN="/etc/systemd/system/$SERVICE.service.d/nexpay-key.conf"
  KEY_SRC=""
  if [[ "$NEXPAY_KEY" == "$CRED_PATH" ]]; then KEY_SRC="$(cat "$STATE_DIR/nexpay_key_src" 2>/dev/null || true)"
  elif [[ "$NEXPAY_KEY" != *"-----BEGIN"* && "$NEXPAY_KEY" != "$NEXPAY_KEY_FILE" ]] && ! placeholder "$NEXPAY_KEY"; then
    KEY_SRC="$NEXPAY_KEY"; [[ "$KEY_SRC" == /* ]] || KEY_SRC="$SRC_DIR/backend/$KEY_SRC"
  fi
  if [[ -n "$KEY_SRC" ]]; then
    [[ -s "$KEY_SRC" ]] || die "NEXPAY_PRIVATE_KEY: there is no key file at $KEY_SRC"
    openssl pkey -in "$KEY_SRC" -noout -text 2>/dev/null | grep -q ED25519 || die "NEXPAY_PRIVATE_KEY: $KEY_SRC is not an Ed25519 PEM private key"
    install -d -m 755 "$(dirname "$KEY_DROPIN")"
    printf '[Service]\nLoadCredential=nexpay.pem:%s\n' "$KEY_SRC" > "$KEY_DROPIN"
    echo "$KEY_SRC" > "$STATE_DIR/nexpay_key_src"
    envset NEXPAY_PRIVATE_KEY "$CRED_PATH"
    ok "the NexPay key stays at $KEY_SRC (systemd passes it to $SERVICE)"
  else
    rm -f "$KEY_DROPIN" "$STATE_DIR/nexpay_key_src"
    if [[ "$NEXPAY_KEY" != *"-----BEGIN"* ]]; then
      if [[ ! -s "$NEXPAY_KEY_FILE" ]]; then
        (umask 077; openssl genpkey -algorithm ed25519 -out "$NEXPAY_KEY_FILE")
        warn "no NexPay key was found: a new one is in $NEXPAY_KEY_FILE. Payments fail until its PUBLIC key (below) is registered in the NexPay console and NEXPAY_KEY_ID is set — or set NEXPAY_PRIVATE_KEY to your registered key's path and rerun"
        openssl pkey -in "$NEXPAY_KEY_FILE" -pubout
      fi
      chown root:"$RUN_USER" "$NEXPAY_KEY_FILE"; chmod 640 "$NEXPAY_KEY_FILE"
      envset NEXPAY_PRIVATE_KEY "$NEXPAY_KEY_FILE"
      sudo -u "$RUN_USER" test -r "$NEXPAY_KEY_FILE" || die "the user $RUN_USER cannot read $NEXPAY_KEY_FILE (check: namei -l $NEXPAY_KEY_FILE)"
    fi
  fi
  [[ -n "$(envget NEXPAY_KEY_ID)" ]] || die "set NEXPAY_KEY_ID in backend/.env.p (the API refuses to start without it)"
  placeholder "$(envget NEXPAY_KEY_ID)" && warn "NEXPAY_KEY_ID is not set — payments do not work until it is the key id NexPay gave for your public key"
  # a CHANGE_ME here stops the API (not a public key); empty makes it fetch NexPay's webhook key itself
  v="$(envget NEXPAY_WEBHOOK_KEY)"; if [[ -n "$v" ]] && placeholder "$v"; then envset NEXPAY_WEBHOOK_KEY ""; fi
fi
if ! placeholder "$(envget INTOUCHPAY_USERNAME)" && placeholder "$(envget INTOUCHPAY_CALLBACK_URL)"; then
  warn "IntouchPay is configured but INTOUCHPAY_CALLBACK_URL is not — set it to https://$API_DOMAIN/api/v1/webhooks/intouchpay"
fi

DATABASE_URL="$(envget DATABASE_URL)"
[[ "$DATABASE_URL" =~ ^postgres(ql)?://([^:@/]+)(:([^@]*))?@([^:/?]+)(:([0-9]+))?/([^?]+) ]] || die "DATABASE_URL is not postgres://user:password@host:port/db (see backend/.env.p.example)"
DB_USER="$(printf '%b' "${BASH_REMATCH[2]//%/\\x}")"; DB_PASS="${BASH_REMATCH[4]}"; DB_HOST="${BASH_REMATCH[5]}"; DB_PORT="${BASH_REMATCH[7]:-5432}"; DB_NAME="$(printf '%b' "${BASH_REMATCH[8]//%/\\x}")"
LOCAL_HOST=0; [[ "$DB_HOST" =~ ^(127\.0\.0\.1|localhost|::1)$ ]] && LOCAL_HOST=1
if placeholder "$DB_PASS"; then
  ((LOCAL_HOST)) || die "set the database password in DATABASE_URL"
  DB_PASS="$(openssl rand -hex 24)"
  envset DATABASE_URL "postgres://$DB_USER:$DB_PASS@$DB_HOST:$DB_PORT/$DB_NAME?sslmode=disable"; DATABASE_URL="$(envget DATABASE_URL)"
  warn "generated the database password (kept in $ENV_FILE; back it up with the env file)"
fi
urldecode() { local s="${1//+/ }"; printf '%b' "${s//%/\\x}"; }
DB_PASS="$(urldecode "$DB_PASS")"
(( ${#DB_PASS} >= 12 )) || die "the database password must be at least 12 characters"

# ── 4. PostgreSQL 18 + PostGIS, role, database, extension ───────────────────
pg_super() { sudo -u postgres psql -X -w -q -p "$DB_PORT" -v ON_ERROR_STOP=1 -v u="$DB_USER" -v pw="$DB_PASS" -v db="$DB_NAME" "$@"; }
pg_try()   { PGPASSWORD="$DB_PASS" psql -X -h "$DB_HOST" -p "$DB_PORT" -U "$DB_USER" -d "$1" -w -tAc "select 1" >/dev/null 2>&1; }
if ((LOCAL_HOST)); then
  install_pg18() {
    ((INSTALL_PKGS)) || die "PostgreSQL $PG_MAJOR with PostGIS is not installed — rerun with --install-packages"
    log "Installing PostgreSQL $PG_MAJOR and PostGIS"
    apt_install postgresql-common ca-certificates
    if ! apt-cache policy "postgresql-$PG_MAJOR" 2>/dev/null | grep -q 'Candidate: [0-9]'; then
      /usr/share/postgresql-common/pgdg/apt.postgresql.org.sh -y   # adds the PGDG apt repository
      NEEDRESTART_SUSPEND=1 DEBIAN_FRONTEND=noninteractive apt-get update -qq
    fi
    apt_install "postgresql-$PG_MAJOR" "postgresql-client-$PG_MAJOR" "postgresql-$PG_MAJOR-postgis-3"
    systemctl enable --now postgresql >/dev/null 2>&1 || true
    pg_ctlcluster "$PG_MAJOR" main start >/dev/null 2>&1 || true
    sleep 3
  }
  if ! command -v pg_lsclusters >/dev/null || [[ -z "$(pg_lsclusters -h 2>/dev/null)" ]]; then install_pg18; fi
  if ! (cd / && pg_super -d postgres -tAc "select 1") >/dev/null 2>&1 \
     && [[ "$(PGPASSWORD="$DB_PASS" psql -X -h "$DB_HOST" -p "$DB_PORT" -U "$DB_USER" -d postgres -w -tAc "select rolsuper from pg_roles where rolname = current_user" 2>/dev/null)" == t ]]; then
    pg_super() { PGPASSWORD="$DB_PASS" psql -X -h "$DB_HOST" -p "$DB_PORT" -U "$DB_USER" -w -q -v ON_ERROR_STOP=1 -v u="$DB_USER" -v pw="$DB_PASS" -v db="$DB_NAME" "$@"; }
    ok "administering PostgreSQL as $DB_USER (a superuser) over TCP"
  fi
  if ! PGERR="$(cd / && pg_super -d postgres -tAc "select 1" 2>&1 >/dev/null)"; then
    echo "$PGERR" >&2
    command -v pg_lsclusters >/dev/null && { echo "installed clusters (version cluster port status):" >&2; pg_lsclusters >&2 || true; }
    die "cannot reach PostgreSQL on port $DB_PORT as the postgres superuser. Start the cluster (sudo pg_ctlcluster <ver> <name> start) or put the port shown above in DATABASE_URL"
  fi
  SERVER_NUM="$(pg_super -d postgres -tAc "show server_version_num")"
  if (( SERVER_NUM < PG_MAJOR * 10000 )); then
    # An older PostgreSQL (e.g. 16, shared with other services) listens on $DB_PORT and stays untouched: run PostgreSQL 18
    # beside it (the packages give it the next free port, usually 5433) and point DATABASE_URL at that cluster.
    warn "PostgreSQL on port $DB_PORT is version $SERVER_NUM; the schema needs $PG_MAJOR (uuidv7()) — using a PostgreSQL $PG_MAJOR cluster beside it"
    NEW_PORT="$(pg_lsclusters -h 2>/dev/null | awk -v v="$PG_MAJOR" '$1 == v { print $3; exit }')"
    if [[ -z "$NEW_PORT" ]]; then
      [[ -x "/usr/lib/postgresql/$PG_MAJOR/bin/postgres" ]] || install_pg18
      # the packages do not always create a cluster for a second major version: create it (the next free port, usually 5433)
      if [[ -z "$(pg_lsclusters -h 2>/dev/null | awk -v v="$PG_MAJOR" '$1 == v')" ]]; then
        pg_createcluster "$PG_MAJOR" main --start || die "pg_createcluster $PG_MAJOR main failed (see the output above)"
        sleep 3
      fi
      NEW_PORT="$(pg_lsclusters -h 2>/dev/null | awk -v v="$PG_MAJOR" '$1 == v { print $3; exit }')"
    fi
    [[ -n "$NEW_PORT" ]] || { pg_lsclusters >&2 || true; die "no PostgreSQL $PG_MAJOR cluster found (pg_lsclusters above)"; }
    pg_ctlcluster "$PG_MAJOR" main start >/dev/null 2>&1 || true
    DB_PORT="$NEW_PORT"
    pg_super() { sudo -u postgres psql -X -w -q -p "$DB_PORT" -v ON_ERROR_STOP=1 -v u="$DB_USER" -v pw="$DB_PASS" -v db="$DB_NAME" "$@"; }
    ok "PostgreSQL $PG_MAJOR listens on port $DB_PORT"
    envset DATABASE_URL "$(sed -E "s#(@[^/:?]+):[0-9]+/#\1:$DB_PORT/#" <<<"$DATABASE_URL")"; DATABASE_URL="$(envget DATABASE_URL)"
    # the 18 cluster is ours: the login in DATABASE_URL gets its password here when the role already exists (postgres)
    if [[ -n "$(cd / && pg_super -d postgres -tA <<<"SELECT 1 FROM pg_roles WHERE rolname = :'u'")" ]] && ! pg_try postgres; then
      (cd / && pg_super -d postgres <<<"SELECT format('ALTER ROLE %I WITH PASSWORD %L', :'u', :'pw') \gexec") && ok "set the password of $DB_USER on the PostgreSQL $PG_MAJOR cluster"
    fi
    SERVER_NUM="$(cd / && pg_super -d postgres -tAc "show server_version_num")"
  fi
  (( SERVER_NUM >= PG_MAJOR * 10000 )) || die "PostgreSQL on port $DB_PORT is still version $SERVER_NUM; the schema needs $PG_MAJOR"
  if [[ -z "$(pg_super -d postgres -tA <<<"SELECT 1 FROM pg_available_extensions WHERE name = 'postgis'")" ]]; then
    apt_install "postgresql-$((SERVER_NUM / 10000))-postgis-3"
  fi
  # the PG 18 client tools (pg_dump must not be older than the server) for backups
  [[ -d "/usr/lib/postgresql/$((SERVER_NUM / 10000))/bin" ]] && PG_BIN_DIR="/usr/lib/postgresql/$((SERVER_NUM / 10000))/bin" || PG_BIN_DIR=""
fi
log "Checking PostgreSQL access for role '$DB_USER'"
if ! pg_try postgres && ! pg_try "$DB_NAME"; then
  ((LOCAL_HOST)) || die "PostgreSQL at $DB_HOST:$DB_PORT rejects $DB_USER"
  if [[ -z "$(pg_super -d postgres -tA <<<"SELECT 1 FROM pg_roles WHERE rolname = :'u'")" ]]; then pg_super -d postgres <<<"SELECT format('CREATE ROLE %I LOGIN PASSWORD %L', :'u', :'pw') \gexec"; ok "created role $DB_USER"
  elif ((SET_DB_PASSWORD)); then pg_super -d postgres <<<"SELECT format('ALTER ROLE %I WITH PASSWORD %L', :'u', :'pw') \gexec"; ok "password of $DB_USER changed"
  else die "role '$DB_USER' exists but rejects the password (rerun with --set-db-password to change it)"; fi
fi
if ((LOCAL_HOST)); then
  if [[ -z "$(pg_super -d postgres -tA <<<"SELECT 1 FROM pg_database WHERE datname = :'db'")" ]]; then
    pg_super -d postgres <<<"SELECT format('CREATE DATABASE %I OWNER %I TEMPLATE template0 ENCODING %L', :'db', :'u', 'UTF8') \gexec"; ok "created database $DB_NAME"
  fi
  # CREATE EXTENSION postgis needs a superuser; the migration (run as $DB_USER) then finds it installed
  pg_super -d "$DB_NAME" -c "CREATE EXTENSION IF NOT EXISTS postgis" && ok "PostGIS extension present in $DB_NAME"
fi
pg_try "$DB_NAME" || die "cannot connect to $DB_NAME as $DB_USER@$DB_HOST:$DB_PORT"
ok "PostgreSQL connection OK"
if [[ "$(PGPASSWORD="$DB_PASS" psql -X -h "$DB_HOST" -p "$DB_PORT" -U "$DB_USER" -d "$DB_NAME" -w -tAc "select count(*) from pg_extension where extname = 'postgis'" 2>/dev/null)" != 1 ]]; then
  warn "the postgis extension is not installed in $DB_NAME — create it as a superuser (CREATE EXTENSION postgis) before the first migration, or station search falls back to a slower path"
fi

# Redis (required: sign-in codes, rate limits, live-update tickets)
REDIS_URL="$(envget REDIS_URL)"
if redis-cli -u "$REDIS_URL" ping 2>/dev/null | grep -q PONG; then ok "Redis answers ($REDIS_URL)"
else die "Redis does not answer at $REDIS_URL (systemctl status redis-server); production needs Redis"; fi

# ── 5. build a new release ──────────────────────────────────────────────────
APP_VERSION="$(git -c safe.directory="$SRC_DIR" -C "$SRC_DIR" describe --always --dirty 2>/dev/null || echo unknown)"
PREV="$(readlink -f "$RELEASES/current" 2>/dev/null || true)"
REL="$RELEASES/${APP_VERSION}-$(date +%Y%m%d%H%M%S)"
install -d -m 755 "$REL/bin" "$REL/web" "$REL/deploy"
cp -a "$SCRIPT_DIR"/. "$REL/deploy/"   # backup/drill/uptime scripts run from the release, not the checkout
if ((DO_BACKEND)); then
  log "Building the Go API"
  ( cd "$SRC_DIR/backend" && CGO_ENABLED=0 GOTOOLCHAIN="${GOTOOLCHAIN:-auto}" "$GO" build -buildvcs=false -trimpath -tags timetzdata \
      -ldflags="-s -w" -o "$REL/bin/" ./cmd/api ./cmd/migrate )
  ok "built api, migrate"
else
  [[ -n "$PREV" ]] || die "--frontend-only needs an existing release"
  cp -a "$PREV/bin/." "$REL/bin/"
fi
if ((DO_FRONTEND)); then
  log "Building the web app"
  ( cd "$SRC_DIR/web" && CI=true "$PNPM" install --frozen-lockfile --reporter=silent && CI=true "$PNPM" run build )
  cp -a "$SRC_DIR/web/dist" "$REL/web/"
  ok "built web/dist"
else
  [[ -n "$PREV" ]] || die "--backend-only needs an existing release"
  cp -a "$PREV/web/." "$REL/web/"
fi
chmod -R a+rX "$REL"

log "Applying database migrations with the new release"
( set -a; source "$ENV_FILE"; set +a; cd "$DATA_DIR" && sudo -u "$RUN_USER" --preserve-env=DATABASE_URL,ENEBULA_ENV "$REL/bin/migrate" up ) || die "migrate up failed — nothing was switched"

# ── 6. switch, restart, health check, automatic rollback ────────────────────
switch_to() { ln -sfn "$1" "$RELEASES/current.tmp" && mv -Tf "$RELEASES/current.tmp" "$RELEASES/current"; }
sed -e "s|/opt/enebula|$APP_DIR|g" -e "s|^User=.*|User=$RUN_USER|" -e "s|^Group=.*|Group=$RUN_USER|" "$SCRIPT_DIR/enebula-api.service" > "/etc/systemd/system/$SERVICE.service"
systemctl daemon-reload; systemctl enable "$SERVICE" >/dev/null 2>&1
switch_to "$REL"
systemctl restart "$SERVICE" || true
healthy=0
for _ in $(seq 1 60); do sleep 1; curl -fs "http://127.0.0.1:$HTTP_PORT/api/v1/health" | grep -q '"status":"ok"' && { healthy=1; break; }; systemctl is-failed --quiet "$SERVICE" && break; done
if ((!healthy)); then
  journalctl -u "$SERVICE" -n 60 --no-pager -o cat || true
  if [[ -n "$PREV" && -d "$PREV" ]]; then
    warn "new release is unhealthy — rolling back to $(basename "$PREV")"; switch_to "$PREV"; systemctl restart "$SERVICE"
    die "deploy rolled back (journal above). The failed release stays in $REL for inspection."
  fi
  systemctl stop "$SERVICE" 2>/dev/null || true   # no release to fall back to: do not leave it restarting for ever
  die "$SERVICE is not answering on port $HTTP_PORT (journal above); it is stopped — fix the cause and rerun"
fi
ok "$SERVICE healthy on 127.0.0.1:$HTTP_PORT — release $(basename "$REL")"
port_busy "$OCPP_PORT" && ok "OCPP gateway listening on 127.0.0.1:$OCPP_PORT" || warn "nothing listens on the OCPP port $OCPP_PORT — chargers cannot connect (journalctl -u $SERVICE)"
# keep the newest $KEEP_RELEASES releases
ls -1dt "$RELEASES"/*/ 2>/dev/null | grep -v '/current/$' | tail -n +$((KEEP_RELEASES + 1)) | while read -r old; do [[ "$(readlink -f "$RELEASES/current")/" == "$old" ]] || rm -rf -- "$old"; done

# ── 7. nginx (our two sites only) ──────────────────────────────────────────
log "Writing nginx configuration"
{
  echo "# managed by $APP_DIR deploy/deploy.sh — Enebula Charge"
  # WebSocket upgrade, and an access-log request line without the query string on the two endpoints whose query holds
  # a secret: /api/v1/ws?ticket=... and /api/v1/webhooks/intouchpay?key=... ($uri is the path only). No Referer.
  cat <<'EOF'
map $http_upgrade $enebula_connection_upgrade {
    default upgrade;
    ''      close;
}
map $uri $enebula_logged_request {
    default                              $request;
    ~^/api/v1/ws(/|$)                    "$request_method $uri $server_protocol";
    ~^/api/v1/webhooks/intouchpay(/|$)   "$request_method $uri $server_protocol";
}
log_format enebula '$remote_addr [$time_iso8601] "$enebula_logged_request" $status $body_bytes_sent "$http_user_agent" rt=$request_time';
EOF
  # shellcheck disable=SC2016
  grep -rqs --exclude=enebula.conf 'zone=enebula_auth:' /etc/nginx/ || echo 'limit_req_zone $binary_remote_addr zone=enebula_auth:10m rate=120r/m;'
  # shellcheck disable=SC2016
  grep -rqs --exclude=enebula.conf 'zone=enebula_api_edge:' /etc/nginx/ || echo 'limit_req_zone $binary_remote_addr zone=enebula_api_edge:20m rate=1200r/m;'
  echo "upstream enebula_api { server 127.0.0.1:$HTTP_PORT; keepalive 32; }"
  echo "upstream enebula_ocpp { server 127.0.0.1:$OCPP_PORT; }"
} > /etc/nginx/conf.d/enebula.conf
install -d /etc/nginx/snippets
cat > /etc/nginx/snippets/enebula-proxy.conf <<'EOF'
# managed by Enebula Charge deploy.sh. The location sets Connection (and Upgrade for WebSockets) itself.
proxy_http_version 1.1;
proxy_set_header Host $host;
proxy_set_header X-Real-IP $remote_addr;
# nginx is the edge: SET (never append) X-Forwarded-For so a client cannot choose its address. The API and the OCPP
# gateway trust this header, and X-Forwarded-Proto, only from 127.0.0.1 (TRUSTED_PROXIES, OCPP_TRUSTED_PROXIES).
proxy_set_header X-Forwarded-For $remote_addr;
proxy_set_header X-Forwarded-Proto $scheme;
proxy_set_header X-Forwarded-Host $host;
EOF
# CSP (OpenStreetMap + Esri tiles, OSRM routing) and the other security headers: one file shared with the Docker stack
{ echo "# managed by Enebula Charge deploy.sh (source: deploy/nginx-security-headers.conf)"; cat "$SCRIPT_DIR/nginx-security-headers.conf"; } > /etc/nginx/snippets/enebula-security-headers.conf
NGINX_VER="$(nginx -v 2>&1 | sed -nE 's#.*nginx/([0-9]+)\.([0-9]+)\.([0-9]+).*#\1 \2 \3#p')"; read -r nmaj nmin npatch <<<"${NGINX_VER:-1 18 0}"
NEW_HTTP2=0; (( nmaj > 1 || nmin > 25 || (nmin == 25 && npatch >= 1) )) && NEW_HTTP2=1
render() {
  local tpl="$1" d="$2" live="/etc/letsencrypt/live/$2" listen redirect=""
  if [[ -f "$live/fullchain.pem" ]]; then
    if ((NEW_HTTP2)); then listen="    listen 443 ssl;\n    listen [::]:443 ssl;\n    http2 on;"; else listen="    listen 443 ssl http2;\n    listen [::]:443 ssl http2;"; fi
    listen+="\n    ssl_certificate $live/fullchain.pem;\n    ssl_certificate_key $live/privkey.pem;\n    ssl_protocols TLSv1.2 TLSv1.3;"
    [[ -f /etc/letsencrypt/options-ssl-nginx.conf ]] && listen+="\n    include /etc/letsencrypt/options-ssl-nginx.conf;"
    [[ -f /etc/letsencrypt/ssl-dhparams.pem ]] && listen+="\n    ssl_dhparam /etc/letsencrypt/ssl-dhparams.pem;"
    redirect="server {\n    listen 80;\n    listen [::]:80;\n    server_name $d;\n    location ^~ /.well-known/acme-challenge/ { root $ACME_ROOT; default_type text/plain; }\n    location / { return 301 https://\$host\$request_uri; }\n}"
  else
    listen="    listen 80;\n    listen [::]:80;"
  fi
  sed -e "s|@APP_DIR@|$APP_DIR|g" -e "s|@WEB_DOMAIN@|$WEB_DOMAIN|g" -e "s|@API_DOMAIN@|$API_DOMAIN|g" \
      -e "s|@ACME_ROOT@|$ACME_ROOT|g" "$tpl" \
    | awk -v L="$listen" -v R="$redirect" '{ if ($0=="@LISTEN@") { gsub(/\\n/,"\n",L); print L } else if ($0=="@REDIRECT@") { gsub(/\\n/,"\n",R); print R } else print }'
}
write_sites() {
  for pair in "web:$WEB_DOMAIN" "api:$API_DOMAIN"; do
    t="${pair%%:*}"; d="${pair#*:}"
    render "$SCRIPT_DIR/nginx-$t.conf" "$d" > "/etc/nginx/sites-available/$d"
    ln -sf "/etc/nginx/sites-available/$d" "/etc/nginx/sites-enabled/$d"
  done
  nginx -t >/dev/null 2>&1 || { nginx -t || true; die "nginx -t failed — nginx was NOT reloaded"; }
  systemctl reload nginx
}
write_sites

# ── 8. TLS (Let's Encrypt, webroot — certbot never edits our site files) ────
if ((DO_CERTBOT)) && command -v certbot >/dev/null; then
  for d in "$WEB_DOMAIN" "$API_DOMAIN"; do
    [[ -f "/etc/letsencrypt/live/$d/fullchain.pem" ]] && { ok "certificate present for $d"; continue; }
    [[ -n "$CERTBOT_EMAIL" ]] || { warn "no Let's Encrypt e-mail (set CERTBOT_EMAIL or a real OPS_ADMIN_EMAIL) — $d stays HTTP"; continue; }
    getent ahosts "$d" >/dev/null 2>&1 || { warn "$d has no DNS record yet — add an A record, then: enebula cert"; continue; }
    log "Requesting a certificate for $d"
    certbot certonly --webroot -w "$ACME_ROOT" -d "$d" --non-interactive --agree-tos -m "$CERTBOT_EMAIL" --deploy-hook "systemctl reload nginx" \
      || warn "certbot failed for $d (DNS must point here, port 80 reachable) — then: enebula cert"
  done
  write_sites
fi

# ── 9. nightly encrypted backups + monthly restore drill ────────────────────
if command -v gpg >/dev/null || { ((INSTALL_PKGS)) && apt_install gnupg; }; then
  install -d -m 750 -o "$RUN_USER" -g "$RUN_USER" "$BACKUP_ROOT"
  chmod 755 "$REL/deploy/"*.sh
  if [[ ! -s "$CONF_DIR/backup.pass" ]]; then head -c 48 /dev/urandom | base64 > "$CONF_DIR/backup.pass"
    warn "new backup passphrase in $CONF_DIR/backup.pass — keep a copy OFF this server; without it no backup can be restored"; fi
  chown "$RUN_USER:$RUN_USER" "$CONF_DIR/backup.pass"; chmod 400 "$CONF_DIR/backup.pass"
  if [[ ! -f "$CONF_DIR/backup.env" ]]; then
    printf '%s\n' "# written by deploy.sh — see deploy/backup.env.example" "DATABASE_URL='$DATABASE_URL'" "BACKUP_DIR=$BACKUP_ROOT" \
      "BACKUP_KEEP_DAILY=30" "BACKUP_KEEP_WEEKLY=12" "BACKUP_KEEP_MONTHLY=24" "BACKUP_PASSPHRASE_FILE=$CONF_DIR/backup.pass" > "$CONF_DIR/backup.env"
    [[ -n "${PG_BIN_DIR:-}" ]] && echo "PG_BIN=$PG_BIN_DIR" >> "$CONF_DIR/backup.env"
  fi
  chown root:"$RUN_USER" "$CONF_DIR/backup.env"; chmod 640 "$CONF_DIR/backup.env"
  for u in enebula-backup.service enebula-backup.timer enebula-restore-drill.service enebula-restore-drill.timer; do
    sed -e "s|/opt/enebula/deploy|$APP_DIR/releases/current/deploy|g" -e "s|/opt/enebula|$APP_DIR|g" -e "/^User=root/!s|^User=.*|User=$RUN_USER|" -e "s|^Group=.*|Group=$RUN_USER|" "$SCRIPT_DIR/$u" > "/etc/systemd/system/$u"
  done
  systemctl daemon-reload; systemctl enable --now enebula-backup.timer enebula-restore-drill.timer >/dev/null 2>&1
  ok "backups nightly, restore drill monthly (run now: enebula backup · enebula restore-drill)"
else
  warn "gpg missing — backups NOT enabled (apt-get install gnupg, rerun)"
fi

# ── 10. management CLI ──────────────────────────────────────────────────────
install -m 755 "$SCRIPT_DIR/enebula" /usr/local/bin/enebula
printf 'APP_DIR=%q\nSRC_DIR=%q\nSERVICE=%q\nHTTP_PORT=%q\nOCPP_PORT=%q\nWEB_DOMAIN=%q\nAPI_DOMAIN=%q\nRUN_USER=%q\nDB_NAME=%q\nDB_USER=%q\nDB_PORT=%q\nCERTBOT_EMAIL=%q\n' \
  "$APP_DIR" "$SRC_DIR" "$SERVICE" "$HTTP_PORT" "$OCPP_PORT" "$WEB_DOMAIN" "$API_DOMAIN" "$RUN_USER" "$DB_NAME" "$DB_USER" "$DB_PORT" "$CERTBOT_EMAIL" > "$CONF_FILE"
chmod 644 "$CONF_FILE"

echo; ok "Deploy complete — release $(basename "$REL")"
scheme() { [[ -f "/etc/letsencrypt/live/$1/fullchain.pem" ]] && echo https || echo http; }
wsscheme() { [[ -f "/etc/letsencrypt/live/$1/fullchain.pem" ]] && echo wss || echo ws; }
echo "   Web : $(scheme "$WEB_DOMAIN")://$WEB_DOMAIN   API: $(scheme "$API_DOMAIN")://$API_DOMAIN/api/v1/openapi.yaml"
echo "   Chargers connect to: $(wsscheme "$API_DOMAIN")://$API_DOMAIN/ocpp/<Pile Number>"
echo "   Manage: enebula status | logs | releases | rollback | backup | help"
if ((${#WARNINGS[@]})); then echo; printf '\e[1;33m   Warnings:\e[0m\n'; printf '   - %s\n' "${WARNINGS[@]}"; fi
