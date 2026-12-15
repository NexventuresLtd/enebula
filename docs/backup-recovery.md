# Backup and recovery

Last updated: 2026-12-15. For the person who runs the server.

## What is backed up

The database holds everything that matters: customers, wallets and the ledger, payments, sessions, receipts and the
audit log. The compose stack's `backup` service takes a full dump once a day (`deploy/backup.sh`) into the `backups`
volume and keeps the last 14 days (`BACKUP_KEEP_DAYS`). Each dump is checked to be readable before it is kept; a
failed or empty dump is deleted and logged.

The script and the compose service have **not been run on the build machine** (no Docker there). Run the restore drill
below once on the real server before go-live, and again after any change.

Redis holds only short-lived data (one-time codes, rate-limit counters, live-update tickets). It is not backed up and
can be lost without losing money records; customers would only have to ask for a new code.

## Copy backups off the machine

The `backups` volume is on the same disk as the database. A disk failure loses both. Copy the dumps every day to
somewhere else (another server, or encrypted cloud storage), for example:

    docker run --rm -v enebula-charge_backups:/b:ro -v /srv/offsite:/out alpine sh -c 'cp -u /b/*.dump /out/'

then send `/srv/offsite` away with your usual tool. Dumps contain personal data and balances: encrypt them in transit
and at rest, and limit who can read them. Rwanda's data protection law (Law N° 058/2021) applies to the copies too.

## Restore drill (do this on a spare machine or a new empty database, never over the live one)

1. Pick the dump: `docker compose exec backup ls -l /backups`. Copy it out:
   `docker compose cp backup:/backups/enebula-<timestamp>.dump .`
2. Start an empty PostGIS database (any machine with Docker):
   `docker run -d --name restore-test -e POSTGRES_PASSWORD=drill -e POSTGRES_DB=enebula postgis/postgis:18-3.6`
3. Restore: `docker cp enebula-<timestamp>.dump restore-test:/tmp/d.dump`, then
   `docker exec restore-test pg_restore -U postgres -d enebula --no-owner --clean --if-exists /tmp/d.dump`.
   Warnings about missing roles are normal; errors about missing tables are not.
4. Check the content. Run these and compare with the live system:
   - `select count(*) from users;`
   - `select count(*) from payments;`
   - `select sum(balance) from wallets;`
   - `select count(*) from charging_sessions;`
   - For one wallet, the balance equals the sum of its ledger entries.
5. Optionally start the API against it (a throwaway `.env`, a different port, the simulator payment provider is NOT
   allowed in production mode, so use a development configuration) and sign in as staff.
6. Write down the date, the dump used, how long it took, and what you found. Delete the test container:
   `docker rm -f restore-test`.

## Recovering the live system

1. Stop the API (`docker compose stop api web`). Leave the database container.
2. Decide the point: normally the newest dump. Money taken after that moment is not in it: compare with NexPay's
   transaction list and the payments table before reopening, and credit any confirmed top-up that is missing, by hand,
   with a ledger adjustment that names the payment reference.
3. Restore into a fresh database (steps 2 to 3 above, with the real name), run `migrate up`
   (`docker compose run --rm migrate`), then start the API and web.
4. Charging sessions that were running at the failure show as interrupted; the reconciler settles them as the chargers
   reconnect. Check the admin list for anything left "reconciliation pending".

## Targets to agree with the owner

The recovery point is the age of the newest dump (up to 24 hours with the daily schedule). If losing a day of payments
is not acceptable, add continuous archiving (WAL) before opening to the public. This is not set up.
