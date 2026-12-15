# Enebula Charge

A platform for finding electric-vehicle chargers, paying from a prepaid wallet with mobile money, and charging, with
dashboards for administrators and partner hotels. Go backend in `backend/`, React web app in `web/`. The earlier
Python app is kept unchanged in `legacy/` until every row of `docs/parity-with-main.md` is verified.

**Status.** Tested against a built-in charger simulator only. **Nothing is verified on real charger hardware**
(`docs/commissioning-dove.md`). The Docker images and the nginx configuration have **not been built or run on the
development machine** (no Docker there); the CI workflow builds them and checks the nginx syntax.

## Documents

| For | Read |
|---|---|
| Drivers | `docs/user-guide.md` |
| Operators and hotel staff | `docs/admin-guide.md` |
| Connecting the Dove chargers | `docs/commissioning-dove.md` |
| Security, roles, secrets | `docs/security.md` |
| Backups and restore | `docs/backup-recovery.md` |
| Design and reports | `docs/00` to `docs/06`, `docs/safety-policy.md`, `docs/realtime.md` |

## Run it on your computer (demo)

Needs Go, Node with pnpm, PostgreSQL 18 server programs (`/usr/lib/postgresql/18/bin`), and a **Redis you start
yourself** on `127.0.0.1:6379` (the script never starts, stops or clears Redis).

    scripts/dev.sh start     # database, fake NexPay, API, two simulated chargers, web
    scripts/dev.sh status
    scripts/dev.sh stop      # stops only what it started, checked by process id

Ports: web 5273 (`WEB_PORT`), API 8000, OCPP 9000, fake NexPay 8099, database 5436 (`ENEBULA_PG_PORT`). The script
refuses to start on a port another program uses. Open http://localhost:5273. Staff sign-in uses `OPS_ADMIN_EMAIL` and
`OPS_ADMIN_PASSWORD` from `.env.local` (generated, git-ignored). Sign-in codes are shown on the page in this mode.
Logs are in `.dev/logs/`.

## Tests

    cd backend && go vet ./... && go test -race ./...
    # needs ENEBULA_TEST_ADMIN_URL (scripts/dev-db.sh start; set -a; . ./.env.local; set +a)
    go test -tags e2e -count=1 ./e2e/...        # the real binaries, a throwaway database, a private in-memory Redis
    cd ../web && pnpm test && pnpm build
    scripts/dev.sh start
    E2E_ADMIN_EMAIL=... E2E_ADMIN_PASSWORD=... pnpm exec playwright test   # uses the installed Google Chrome

The Playwright test needs a running stack and the staff login; it checks the map, a top-up and a live session at
360x800, 768x1024 and 1280x800.

## Run it for real (native server, recommended)

A single Ubuntu/Debian server, systemd, nginx, PostgreSQL 18 with PostGIS, Redis and Let's Encrypt. Everything is in
`deploy/`.

1. **DNS.** Two A records to the server's public address: `charge.enebularw.com` (the web app) and
   `charge-api.enebularw.com` (the public API, payment webhooks and the chargers' OCPP WebSocket).
2. **Environment.** `cp backend/.env.p.example backend/.env.p`, fill in every `CHANGE_ME` (ops admin e-mail and
   password, NexPay key id and webhook key, IntouchPay if used) and put the NexPay signing key at
   `/etc/enebula/nexpay.pem` (or at `backend/nexpay.pem`: the deploy copies it there). `backend/.env.p` and `*.pem`
   never go into git.
3. **Deploy**, from a checkout of this repository on the server:

        sudo bash deploy/deploy.sh --install-packages   # first run: packages, PostgreSQL 18 + PostGIS, Redis, build, nginx, TLS, backups
        sudo bash deploy/deploy.sh                      # every later update (idempotent)

   Options: `--backend-only`, `--frontend-only`, `--no-certbot`, `--set-db-password`, `--help`. The script builds the API
   (`CGO_ENABLED=0 go build ./cmd/api ./cmd/migrate`) and the web app (`pnpm install --frozen-lockfile`, `pnpm run
   build` in `web/`) into a release directory `/opt/enebula/releases/<sha>-<time>`, applies the migrations, switches the
   `current` symlink, restarts `enebula-api`, checks `/api/v1/health` and **rolls back by itself** if it is not healthy.
   It forces `ENEBULA_ENV=production`, the loopback listen addresses, `PUBLIC_BASE_URL`, `CORS_ORIGINS` and
   `TRUSTED_PROXIES`, and generates `JWT_SECRET` once. PostgreSQL and Redis must listen on loopback only (checked).
4. **Chargers** connect to `wss://charge-api.enebularw.com/ocpp/<Pile Number>`; nginx forwards to the OCPP gateway on
   loopback (WebSocket, 3600 s timeouts, no buffering). Customers and staff use `https://charge.enebularw.com`.

Day to day, on the server (`/usr/local/bin/enebula`):

    enebula status            # API, nginx, PostgreSQL, Redis, current release, health, OCPP port
    enebula logs              # follow the API journal (also: errors, nginx-logs)
    enebula update            # git pull + redeploy
    enebula releases / rollback [release]
    enebula backup            # encrypted dump now (nightly 01:30 Kigali, plus a monthly restore drill)
    enebula help

The layout: app `/opt/enebula`, env `/opt/enebula/backend/.env`, config and secrets `/etc/enebula`, data
`/var/lib/enebula`, backups `/var/backups/enebula`, user, database and role `enebula`. Backups, the restore drill and
the external uptime probe are described in `docs/backup-recovery.md`.

The nginx files render a Content-Security-Policy that allows the OpenStreetMap and Esri map tiles and the OSRM routing
service (`https://router.project-osrm.org`), kept in `deploy/nginx-security-headers.conf`. The web domain also proxies
`/api/` on its own origin (including the `/api/v1/ws` WebSocket), so the browser needs no CORS.

### Alternative: Docker Compose

    cd deploy
    cp env.example .env             # fill in the secrets; never commit it
    mkdir certs secrets             # fullchain.pem and privkey.pem; nexpay.pem
    docker compose up -d --build

The stack: `postgis/postgis:18-3.6`, `redis:8`, the API, nginx with the web app (TLS, `/api` to the API, `/ocpp/` to the
chargers' gateway with WebSocket upgrade, security headers, a Content-Security-Policy that allows the OpenStreetMap and
Esri map tiles and OSRM routing), and a daily database dump (`deploy/docker-backup.sh`). Chargers connect to
`wss://<your-domain>/ocpp/<Pile Number>`. The Compose files (`docker-compose.yml`, `nginx.conf`, `env.example`) are not
used by the native install and share only `nginx-security-headers.conf` with it.

Set `TRUSTED_PROXIES` to the compose network's subnet. The API then believes the client address that nginx passes on, and
only from nginx. Without it every customer would share one rate-limit bucket behind nginx; with it set wrongly, a
caller could choose its own address.

## Runbook (read before go-live)

1. **Exactly one API process per database.** The API runs the billing, payment and session workers inside itself.
   Two would double-bill customers. Never scale the `api` service (or run `enebula-api` twice), and never run a second copy by hand against the same
   database. A graceful restart is safe.
2. **A deploy interrupts live charging sessions** until each charger's next meter reading (seconds to a minute or two).
   The sessions show "Connection interrupted" and resume; nobody is billed twice. Deploy at a quiet time and check
   `enebula logs` (Compose: `docker compose logs api`) afterwards.
3. **Run the PostGIS path once before go-live, on `postgis/postgis:18-3.6`.** The spatial migration and the nearby
   search have an alternative path for PostGIS that has **never been executed** (the development database has no
   PostGIS). CI runs the whole test suite on that image: confirm the CI run is green, or run
   `go test ./...` against a PostGIS database yourself, then check "stations near me" with real coordinates.
4. **Run `govulncheck`** (`go run golang.org/x/vuln/cmd/govulncheck@latest ./...` in `backend/`) and `pnpm audit --prod`
   in `web/` before every release. CI does. It has not been run on the development machine.
5. **Check the nginx file before go-live:** the native deploy runs `nginx -t` itself before every reload. For Compose: `docker run --rm -v <certs>:/etc/nginx/certs:ro --add-host api:127.0.0.1
   enebula-charge-web nginx -t`. Then check the headers with `curl -I https://<domain>/` and that a request to
   `/api/v1/ws?ticket=x` leaves no query string in the nginx access log.
6. Back up, and do the restore drill once (`docs/backup-recovery.md`).
7. Production start-up refuses unsafe settings (the simulator, simulated chargers, development secrets, the on-screen
   sign-in code, `MIN_TOPUP_RWF` below 1, `TOKEN_RETENTION` below the 30-day sign-in lifetime) and says which one.
8. Real SMS for sign-in codes is not connected yet: production cannot start with the log-only sender in place.

## Open items (need the owner or others)

PostGIS first run; the NexPay key and live enablement; the manufacturer's answers and hardware confirmation; the real
coordinates of Dove Hotel; a real SMS provider; accountant, counsel and native-speaker reviews. See `docs/06-roadmap.md`
section 3.
