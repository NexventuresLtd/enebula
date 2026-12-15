#!/usr/bin/env bash
# Enebula Charge restore drill: proves the newest backup can actually be restored and is financially consistent.
#
#   restore-drill.sh [--env-file /etc/enebula/backup.env] [--keep]
#
#   1. decrypts the newest daily backup (gpg passphrase file from backup.env) into a scratch database
#      enebula_restore_drill_<stamp> (created from template0 by the local postgres superuser);
#   2. checks: key tables present, users not empty, PostGIS restored, every wallet's balance equal to the sum of its
#      ledger entries, balance_after consistent with the running total, no negative balance;
#   3. writes a report next to the backups, drops the scratch database (unless --keep), and on failure alerts through
#      uptime-check.sh --notify (the same channels as the uptime probe).
# Exit: 0 ok · 1 usage · 2 restore failed · 3 a consistency check failed.
set -Eeuo pipefail
ENV_FILE=/etc/enebula/backup.env; KEEP=0
while [[ $# -gt 0 ]]; do case "$1" in --env-file) ENV_FILE="$2"; shift 2;; --keep) KEEP=1; shift;; -h|--help) sed -n 2,13p "$0"; exit 0;; *) echo "unknown option $1"; exit 1;; esac; done
[[ $EUID -eq 0 ]] || { echo "run as root (it creates and drops a scratch database)"; exit 1; }
# shellcheck source=/dev/null
source "$ENV_FILE"
DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BACKUP_DIR="${BACKUP_DIR:-/var/backups/enebula}"
STAMP="$(date +%Y%m%d%H%M%S)"; DB="enebula_restore_drill_$STAMP"; REPORT="$BACKUP_DIR/restore-drill-$STAMP.txt"
log() { printf '%s [enebula-drill] %s\n' "$(date -Is)" "$*" | tee -a "$REPORT"; }
fail() { local code=$1; shift; log "FAILED: $*"
  printf 'Restore drill FAILED on %s\n\n%s\n' "$(hostname)" "$(cat "$REPORT")" | "$DIR/uptime-check.sh" --env-file /etc/enebula/uptime.env --notify "Enebula Charge restore drill FAILED" 2>/dev/null || true
  cleanup; exit "$code"; }
cleanup() { ((KEEP)) || sudo -u postgres dropdb --if-exists "$DB" 2>/dev/null || true; }
psqlq() { sudo -u postgres psql -X -tA -v ON_ERROR_STOP=1 -d "$DB" -c "$1"; }

: > "$REPORT"; chmod 640 "$REPORT"
FILE="$(ls -1t "$BACKUP_DIR"/daily/*.dump.gpg 2>/dev/null | head -1 || true)"
[[ -n "$FILE" ]] || fail 2 "no backup found in $BACKUP_DIR/daily"
log "backup: $FILE ($(du -h "$FILE" | cut -f1))"
if [[ -f "$FILE.sha256" ]]; then (cd "$(dirname "$FILE")" && sha256sum -c --quiet "$(basename "$FILE").sha256") || fail 2 "checksum mismatch"; fi
sudo -u postgres createdb -T template0 -E UTF8 "$DB" || fail 2 "cannot create $DB"
gpg --batch --quiet --pinentry-mode loopback --passphrase-file "$BACKUP_PASSPHRASE_FILE" --decrypt "$FILE" \
  | sudo -u postgres pg_restore --no-owner --no-privileges -d "$DB" || fail 2 "pg_restore failed"
log "restored into $DB"

for t in users wallets wallet_ledger_entries payments charging_sessions receipts audit_logs; do
  n="$(psqlq "SELECT count(*) FROM $t")" || fail 3 "table $t missing"
  log "  $t: $n rows"
done
[[ "$(psqlq 'SELECT count(*) FROM users')" -gt 0 ]] || fail 3 "users is empty"
# PostGIS must have come back with the dump (the stations table has a geography column)
[[ "$(psqlq "SELECT count(*) FROM pg_extension WHERE extname = 'postgis'")" == 1 ]] || fail 3 "the postgis extension is missing from the restored database"
# every wallet's balance is the sum of its ledger entries (the ledger is append-only: deposits and refunds are
# positive, charges negative, reversals and adjustments signed)
drift="$(psqlq "SELECT count(*) FROM wallets w LEFT JOIN (SELECT wallet_id, sum(amount) AS s FROM wallet_ledger_entries GROUP BY 1) t
  ON t.wallet_id = w.id WHERE w.balance <> coalesce(t.s, 0)")"
[[ "$drift" == 0 ]] || fail 3 "$drift wallets whose balance differs from the sum of their ledger entries"
# the running balance recorded on each entry matches the entries before it
broken="$(psqlq "SELECT count(*) FROM (SELECT balance_after, sum(amount) OVER (PARTITION BY wallet_id ORDER BY id) AS running
  FROM wallet_ledger_entries) x WHERE balance_after <> running")"
[[ "$broken" == 0 ]] || fail 3 "$broken ledger entries whose balance_after differs from the running total"
neg="$(psqlq "SELECT count(*) FROM wallets WHERE balance < 0")"
[[ "$neg" == 0 ]] || fail 3 "$neg wallets with a negative balance"
log "wallets and ledger consistent"
cleanup
log "restore drill OK"
