# Enebula — Production Deployment

How to run the platform for real: PostgreSQL, a single app process, TLS, QR
stickers, backups. The pilot target is Dove Hotel Kigali.

---

## 0. The one rule that matters

**The app runs as a single process.** Two in-process background workers live
inside it:

- the **metering loop** — bills every active session each tick; running it
  twice would **double-bill** guests;
- the **OCPP WebSocket server** — binds port `9000`; a second copy can't.

So: one `app` process. If you ever need more HTTP capacity, run extra replicas
with `ENABLE_BACKGROUND_WORKERS=false` and keep exactly **one** with it `true`.
The bundled `docker-compose.yml` already runs a single process.

---

## 1. Quickest path — Docker Compose

The repo ships a Compose stack (PostgreSQL + the app).

```bash
cp .env.example .env
# Fill in at least: POSTGRES_PASSWORD, SECRET_KEY, OPS_ADMIN_PASSWORD
#   SECRET_KEY:  python -c "import secrets; print(secrets.token_urlsafe(48))"

docker compose up -d --build
docker compose logs -f app          # watch it boot
curl http://localhost:8000/api/health
```

On first boot the app creates the tables and seeds the pilot data
(`docker-entrypoint.sh` runs `python -m app.init_db`, which is idempotent).

Ports published: `8000` (HTTP API + web surfaces) and `9000` (OCPP WebSocket
that chargers connect to).

---

## 2. Manual deployment (no Docker)

```bash
python -m venv .venv && . .venv/bin/activate
pip install -r requirements.txt

export ENVIRONMENT=production
export DATABASE_URL="postgresql+psycopg://enebula:PASS@db-host:5432/enebula"
export SECRET_KEY="<48+ random chars>"
export OPS_ADMIN_EMAIL="ops@yourco.rw"
export OPS_ADMIN_PASSWORD="<strong password>"

python -m app.init_db                       # create tables (+ seed on empty DB)
uvicorn app.api.main:app --host 0.0.0.0 --port 8000
```

In production the app **refuses to start** with the dev `SECRET_KEY`, an empty
`OPS_ADMIN_PASSWORD`, or `PAYMENT_PROVIDER=intouchpay` without credentials
(see `Settings.check_production_safety`).

---

## 3. Database

- **Driver:** `postgresql+psycopg://…` (psycopg 3, already in requirements).
- **Fresh database:** `python -m app.init_db` builds every table from the
  models. `python -m app.migrate` is **SQLite-only** (dev upgrades) and no-ops
  on Postgres.
- **Backups — wallets and the ledger are money.** Schedule `pg_dump`:
  ```bash
  pg_dump -Fc -U enebula enebula > enebula-$(date +%F).dump
  # restore: pg_restore -c -U enebula -d enebula enebula-YYYY-MM-DD.dump
  ```
  With Compose: `docker compose exec -T db pg_dump -Fc -U enebula enebula > backup.dump`.

---

## 4. TLS and the reverse proxy

Terminate TLS at a reverse proxy (Caddy / nginx / Traefik) in front of the app.

- Proxy `https://<domain>` → `http://app:8000` for the API and web surfaces.
- The **OCPP** WebSocket on `:9000` must be reachable by the chargers. Either
  expose `:9000` directly (firewalled to the site's network) or proxy
  `wss://<domain>:<port>/ocpp/<code>` → `ws://app:9000`. Configure the charger
  modules (WeGoodCharger app → PlatformSetting) with that host/port.

Example Caddyfile for the HTTP side:

```
charge.enebula.rw {
    reverse_proxy app:8000
}
```

---

## 5. QR stickers

Generate one sticker per charger, encoding `https://<domain>/charge/<code>`:

```bash
# all chargers in the database:
python -m scripts.generate_qr --base-url https://charge.enebula.rw

# or specific codes without a database:
python -m scripts.generate_qr --base-url https://charge.enebula.rw \
    --codes DOVE-01,DOVE-02
```

PNGs land in `qr_codes/` (`DOVE-01.png`, …), each with the charger code printed
beneath so installers can match sticker to bay. Print, laminate, mount.

---

## 6. Monitoring

- **Health:** `GET /api/health` returns `200` with `{"status":"ok"}` and checks
  database connectivity; it returns `503` if the DB is unreachable. Point your
  uptime monitor / load-balancer health check here.
- **Logs:** the app logs to stdout (metering ticks, OCPP connects, payment
  errors). Aggregate with your platform's log collector.

---

## 7. Go-live checklist

- [ ] PostgreSQL provisioned; `DATABASE_URL` set; backups scheduled.
- [ ] `SECRET_KEY`, `OPS_ADMIN_PASSWORD` set; app boots (`/api/health` green).
- [ ] TLS proxy in front; domain pointed at it.
- [ ] OCPP `:9000` reachable by the chargers; modules configured (issue #2).
- [ ] `PAYMENT_PROVIDER=intouchpay` with live credentials; one real top-up
      verified end-to-end (see `docs/INTOUCHPAY_INTEGRATION.md`).
- [ ] QR stickers generated, printed, mounted at each bay.
- [ ] Uptime monitor watching `/api/health`.
