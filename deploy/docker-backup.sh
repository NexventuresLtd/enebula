#!/bin/sh
# Daily logical backup of the Enebula Charge database, with retention.
#
#   docker-backup.sh     one dump now (run by the compose "backup" service daily; the native
#                        install uses backup.sh instead)
#
# Reads PGHOST, PGUSER, PGPASSWORD, PGDATABASE from the environment (never
# arguments). Writes ${BACKUP_DIR:-/backups}/enebula-<UTC timestamp>.dump
# (pg_dump custom format, restorable with pg_restore), then deletes dumps
# older than ${BACKUP_KEEP_DAYS:-14} days. A dump that fails or is empty is
# removed and the script exits non-zero, so a bad file is never kept as a backup.
set -eu

dir="${BACKUP_DIR:-/backups}"
keep="${BACKUP_KEEP_DAYS:-14}"
case "$keep" in '' | *[!0-9]*) echo "backup: BACKUP_KEEP_DAYS must be a whole number" >&2; exit 2 ;; esac
mkdir -p "$dir"
umask 077

out="$dir/enebula-$(date -u +%Y%m%dT%H%M%SZ).dump"
if ! pg_dump --format=custom --no-owner --file="$out.part"; then
	rm -f "$out.part"
	echo "backup: pg_dump failed" >&2
	exit 1
fi
if [ ! -s "$out.part" ]; then
	rm -f "$out.part"
	echo "backup: dump is empty" >&2
	exit 1
fi
# Prove the file is readable before keeping it.
if ! pg_restore --list "$out.part" >/dev/null; then
	rm -f "$out.part"
	echo "backup: dump is not readable by pg_restore" >&2
	exit 1
fi
mv "$out.part" "$out"
echo "backup: wrote $out"

find "$dir" -maxdepth 1 -name 'enebula-*.dump' -type f -mtime "+$keep" -print -delete
