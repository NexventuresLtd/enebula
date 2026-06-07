# Enebula EV Charging Platform

Software platform for automating EV chargers at hospitality properties in
Rwanda. Pilot: Dove Hotel Kigali, two 7 kW GB/T chargers.

Guests scan a QR code, top up a prepaid wallet via MTN MoMo / Airtel Money,
and charge automatically. Charging is billed per kWh against the wallet, and
stops automatically when the balance runs low.

## Quick start

```bash
# 1. Create a virtual environment and install dependencies
python -m venv .venv
source .venv/bin/activate        # on Windows: .venv\Scripts\activate
pip install -r requirements.txt

# 2. Create the database and seed Dove Hotel + 2 chargers
python -m app.init_db

# 3. Run the API server
uvicorn app.api.main:app --reload
```

The API is then at http://127.0.0.1:8000 — interactive docs at
http://127.0.0.1:8000/docs

## Web surfaces

- **Guest app** — `/charge/<charger-code>` (e.g. `/charge/DOVE-01`)
- **Hotel partner dashboard** — `/hotel` (manager email + password login)
- **Ops fleet console** — `/ops` (admin login)

## Configuration

Development uses built-in defaults; nothing extra is required. For deployment,
copy `.env.example` to `.env` and fill it in. When `ENVIRONMENT=production` the
app refuses to start unless these are set:

| Variable | Why |
|---|---|
| `SECRET_KEY` | Signs auth tokens — a known key means forgeable logins. Generate with `python -c "import secrets; print(secrets.token_urlsafe(48))"`. |
| `OPS_ADMIN_PASSWORD` | Enables the `/ops` admin login (with `OPS_ADMIN_EMAIL`). Empty = no admin can sign in. |
| `INTOUCHPAY_*` | Required only when `PAYMENT_PROVIDER=intouchpay`. |

Switch `DATABASE_URL` to a PostgreSQL URL for production (run
`python -m app.migrate` against the new database).

## Project structure

```
app/
  config.py            platform settings (prices, minimums, credentials)
  database.py          database connection
  init_db.py           creates tables + seeds pilot data
  models/              the six database tables
  charger/             hardware abstraction
    base.py              the ChargerAdapter contract
    simulator.py         a fake 7 kW charger for development
    __init__.py          adapter registry
  services/            business logic
    wallet.py            prepaid wallet (deposits, deductions, ledger)
    session.py           charging sessions: start, stop, metering loop
    payment.py           wallet top-ups + async callback handling
    payment_providers.py payment provider contract + simulator
    intouchpay.py        real IntouchPay (MoMo/Airtel) provider
  api/
    main.py              FastAPI endpoints + background metering scheduler
    schemas.py           request/response shapes
```

## Status — what is built and tested

- [x] Database foundation + Dove Hotel seed data
- [x] Charger abstraction + simulator (hardware-agnostic by design)
- [x] Wallet service — deposits, deductions, append-only ledger
- [x] Session service — start, stop, metering loop with auto low-balance cutoff
- [x] Payment service — MoMo/Airtel top-ups, exactly-once crediting
- [x] API layer — guest HTTP endpoints + background metering scheduler

## Still to build

- [x] Guest web app (QR scan -> top up -> charge -> live session -> receipt)
- [x] Hotel dashboard (revenue, sessions, charger status)
- [x] Ops console (fleet monitoring)
- [x] Real IntouchPay adapter (`app/services/intouchpay.py`) — set
      `payment_provider=intouchpay` and the `intouchpay_*` credentials to go
      live; still needs sandbox verification against the real gateway
- [x] `OcppAdapter` — one charger adapter for all OCPP hardware
- [ ] Install the manufacturer's WiFi OCPP modules at Dove (hardware track)

## Hardware integration — the path for Dove

The Dove chargers' manufacturer (WeGood) sells an official **WiFi OCPP 1.6
module** that fits into a slot on the existing chargers and lets them talk
to a third-party OCPP server. The manufacturer has confirmed they support
this integration model with platforms like Enebula.

**Primary path:** buy the modules, install them, configure them via the
WeGoodCharger app to point at the Enebula OCPP endpoint, build the
platform's `OcppAdapter` to receive their connections. See
`docs/MANUFACTURER_INTEGRATION.md` for the full plan, the message that needs
to go to the manufacturer next, and the deployment sequence.

**Fallback** (only if a future hotel has chargers from another manufacturer
with no OCPP path): a custom ESP32-based retrofit module scoped in
`docs/ESP32_OCPP_RETROFIT_MODULE.md`. Not needed for Dove. Kept on file
because the design is generic and reusable for that future case.

The `OcppAdapter` is the same piece of software either way, so software
work proceeds in parallel and is not blocked by which hardware path wins.

## Key design decisions

- **Hardware-decoupled**: the platform talks to an abstract `ChargerAdapter`,
  never to specific hardware. A simulator stands in during development. When
  real charger hardware is chosen, one new adapter is written and registered;
  nothing else changes.
- **Payment-provider-decoupled**: same pattern. A `SimulatedProvider` is used
  for development; `payment_provider` in config switches to real IntouchPay.
- **Prepaid wallet**: guests deposit first (minimum 5000 RWF), balance is
  drawn down per kWh. Money is whole RWF integers; the ledger and balance
  always agree; a wallet can never go negative.
```
