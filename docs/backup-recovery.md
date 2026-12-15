# Backup and recovery

Last updated: 2026-12-15 (native install added). For the person who runs the server.

## What is backed up

The database holds everything that matters: customers, wallets and the ledger, payments, sessions, receipts and the
audit log.

**Native install** (`deploy/deploy.sh`, see the README):

- `enebula-backup.timer` runs `deploy/backup.sh` every night at 01:30 (Africa/Kigali). It streams `pg_dump` (custom
  format) straight into `gpg --symmetric` AES-256 with the passphrase in `/etc/enebula/backup.pass`, so no plain dump
  touches the disk, then decrypts it to a pipe, runs `pg_restore --list` and checks that the key tables are present
  (`users`, `wallets`, `wallet_ledger_entries`, `payments`, `charging_sessions`, `receipts`, `audit_logs`). A bad or
  empty file is deleted and the unit fails.
- Files go to `/var/backups/enebula/{daily,weekly,monthly}/enebula-<time>.dump.gpg` with a `.sha256`. Defaults written
  by the deploy: 30 daily, 12 weekly (Sundays), 24 monthly (the 1st). Change them in `/etc/enebula/backup.env`
  (`deploy/backup.env.example` lists every setting, including age encryption and the rclone off-site copy).
- `enebula-restore-drill.timer` restores the newest backup into a scratch database on the first of each month at 03:00,
  checks that the key tables exist, PostGIS came back, every wallet balance equals the sum of its ledger entries,
  each entry's `balance_after` matches the running total and no balance is negative, then drops the scratch database and
  alerts through the uptime channels if anything failed. Run it by hand with `enebula restore-drill`; the report is in
  `/var/backups/enebula/restore-drill-<time>.txt`.
- `enebula backup` takes a backup now. `systemctl list-timers 'enebula-*'` shows the schedules.

**The passphrase.** `/etc/enebula/backup.pass` is generated on the first deploy. **Keep a copy off the server** (password
manager and a printed copy in the safe). Without it no backup can be read. Never store it next to the backups.

**External uptime probe.** `deploy/uptime-check.sh` (with `enebula-uptime.service` and `.timer`, settings in
`deploy/uptime.env.example`) checks `https://charge-api.enebularw.com/api/v1/health` and the web app every minute and
alerts by e-mail or webhook. Install it on a machine **other than** the API server, otherwise it dies with the server.

Redis holds only short-lived data (one-time codes, rate-limit counters, live-update tickets). It is not backed up and
can be lost without losing money records; customers would only have to sign in again.

The native scripts have **not been run on the build machine** (no root, no server there). Run `enebula backup` and
`enebula restore-drill` once on the real server before go-live, and again after any change.

**Docker Compose install** (the alternative): the `backup` service takes a plain `pg_dump` once a day
(`deploy/docker-backup.sh`) into the `backups` volume and keeps `BACKUP_KEEP_DAYS` (default 14) days. These dumps are
not encrypted: protect the volume and the copies.

## Copy backups off the machine

`/var/backups/enebula` is on the same disk as the database. A disk failure loses both. Send the encrypted files to
somewhere else every day: set `BACKUP_RCLONE_REMOTE` in `/etc/enebula/backup.env` (rclone to S3, Backblaze B2, Google
Drive, ...; see `deploy/backup.env.example`), or copy `/var/backups/enebula/daily` with your usual tool. The files are
encrypted, but they still contain personal data and balances: limit who can read the destination. Rwanda's data
protection law (Law N° 058/2021) applies to the copies too.

For Compose: `docker run --rm -v enebula-charge_backups:/b:ro -v /srv/offsite:/out alpine sh -c 'cp -u /b/*.dump /out/'`.

## Restore drill by hand (on a spare machine or a new empty database, never over the live one)

1. Take a copy of a backup file and its `.sha256`; check it: `sha256sum -c enebula-<time>.dump.gpg.sha256`.
2. Start an empty PostgreSQL 18 with PostGIS (any machine; `docker run -d --name restore-test -e POSTGRES_PASSWORD=drill
   -e POSTGRES_DB=enebula postgis/postgis:18-3.6` works) and restore:
   `gpg --batch --pinentry-mode loopback --passphrase-file backup.pass --decrypt enebula-<time>.dump.gpg | pg_restore -h <host> -U postgres -d enebula --no-owner --clean --if-exists`.
   (Compose dumps are plain `.dump` files: `pg_restore` them directly.) Warnings about missing roles are normal; errors
   about missing tables are not.
3. Check the content and compare with the live system:
   - `select count(*) from users;`
   - `select count(*) from payments;`
   - `select sum(balance) from wallets;`
   - `select count(*) from charging_sessions;`
   - For one wallet, the balance equals the sum of its ledger entries.
4. Optionally start the API against it (a throwaway `.env`, a different port; the simulator payment provider is NOT
   allowed in production mode, so use a development configuration) and sign in as staff.
5. Write down the date, the file used, how long it took, and what you found. Delete the test container:
   `docker rm -f restore-test`.

## Recovering the live system

1. Stop the API: `sudo enebula stop` (Compose: `docker compose stop api web`). Leave PostgreSQL running.
2. Decide the point: normally the newest backup. Money taken after that moment is not in it: compare with NexPay's
   transaction list and the payments table before reopening, and credit any confirmed top-up that is missing, by hand,
   with a ledger adjustment that names the payment reference.
3. Restore into a fresh database (as in the drill, with the real name; create it with `CREATE DATABASE enebula OWNER
   enebula TEMPLATE template0` and, as the postgres user, `CREATE EXTENSION postgis` in it first), then run
   `sudo enebula migrate up`, then `sudo enebula start`. (Compose: `docker compose run --rm migrate`, then start the API
   and web.) A lost server is rebuilt the same way: clone the repository, restore `backend/.env.p`, `/etc/enebula` (the
   NexPay key and backup passphrase) and run `sudo bash deploy/deploy.sh --install-packages`, which creates the empty
   database; restore the dump into it before opening to customers.
4. Charging sessions that were running at the failure show as interrupted; the reconciler settles them as the chargers
   reconnect. Check the admin list for anything left "reconciliation pending".

## Targets to agree with the owner

The recovery point is the age of the newest backup (up to 24 hours with the nightly schedule). If losing a day of payments
is not acceptable, add continuous archiving (WAL) before opening to the public. This is not set up.
