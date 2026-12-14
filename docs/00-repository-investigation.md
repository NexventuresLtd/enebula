# 00 - Repository investigation

Phase 0 report. Date: 2026-12-14. Branch: `enebula-charge` (cut from `main`).

This report records what the repository contained when Enebula Charge started: what the Python app on `main`
does, how it is laid out, and where it falls short. It is the baseline for the Go + React rebuild. Everything
below was read from the code, not assumed. The old code now lives unchanged in `legacy/`; the line-by-line
checklist of what the rebuild must preserve is `docs/parity-with-main.md`.

## 1. What exists today (main)

A Python / FastAPI app of about 4,000 lines (`legacy/app/`, excluding the four static HTML pages and the tests),
153 automated tests (10 files in `legacy/tests/`, run and passing after the move to `legacy/`; see the parity
doc). SQLite for development, PostgreSQL for production. History: 23 commits on `main`, 2026-06-05 to 2026-06-24.

It provides:

- **Guest QR flow** at `/charge/<code>`: wallet top-up (minimum 5,000 RWF), 4-digit wallet PIN with a 3-strike
  lockout (HTTP 423, unlocked by a top-up), start and stop a session, live session, receipt.
- **Prepaid wallet** with an append-only ledger. Whole-RWF integers; the balance never goes negative.
- **Payment provider interface** with a simulator and a real IntouchPay adapter (MTN MoMo and Airtel Money,
  asynchronous callback, exactly-once crediting by status check).
- **Charger adapter interface** with a simulator and an OCPP 1.6J adapter; a metering loop with automatic
  low-balance stop.
- **Hotel partner dashboard** `/hotel`: per-property billing (utility reimbursement + host fee + revenue share).
  The guest sell price is never shown to the hotel.
- **Ops console** `/ops`: fleet health, live sessions, revenue, property and manager registration, charger add and
  `adapter_type` edit, guest wallet lookup and manual adjustment.
- **QR sticker generator**, Docker / Compose, a production safety check, and ESP32 retrofit firmware in `firmware/`.

## 2. Module map

| Path | Role |
|---|---|
| `legacy/app/config.py` | Settings from env / `.env` (pydantic-settings); `check_production_safety()` |
| `legacy/app/database.py`, `init_db.py`, `migrate.py` | SQLAlchemy engine, table creation + Dove seed, SQLite-only dev upgrades |
| `legacy/app/models/__init__.py` | Seven tables: `properties`, `managers`, `chargers`, `guests`, `sessions`, `wallet_transactions`, `payments` |
| `legacy/app/charger/base.py` | `ChargerAdapter` contract: `start_charging`, `stop_charging`, `read_meter`, `get_status` |
| `legacy/app/charger/simulator.py` | Fake 7 kW charger; state persisted in `sim_chargers.json` |
| `legacy/app/charger/ocpp.py` | OCPP 1.6J WebSocket server (`websockets`), path `/ocpp/<charge_point_id>`, plus `OcppAdapter` |
| `legacy/app/charger/__init__.py` | Registry keyed by `chargers.adapter_type` (`simulator`, `ocpp`) |
| `legacy/app/services/wallet.py` | Every balance change; writes one ledger row per movement |
| `legacy/app/services/session.py` | Session lifecycle, metering tick, auto-stop |
| `legacy/app/services/payment.py` | `start_topup`, `confirm_topup`, `apply_callback` (exactly-once credit) |
| `legacy/app/services/payment_providers.py`, `intouchpay.py` | Provider contract, simulator, IntouchPay adapter |
| `legacy/app/services/security.py` | bcrypt for passwords and PINs (reads older PBKDF2 / plaintext formats) |
| `legacy/app/api/main.py` | All HTTP routes, hand-rolled HMAC tokens, background workers, lifespan |
| `legacy/app/api/schemas.py` | Pydantic request / response shapes |
| `legacy/app/static/{guest,hotel,ops,dashboard}.html` | The four single-file web surfaces (about 3,460 lines of HTML/JS) |
| `legacy/scripts/generate_qr.py` | Printable QR stickers per charger code |
| `firmware/` | ESP32-WROOM-32 retrofit firmware (PlatformIO, MicroOcpp, JSY-MK-333 meter driver); not moved |
| `docs/` | `MANUFACTURER_INTEGRATION.md`, `ESP32_OCPP_RETROFIT_MODULE.md`, `INTOUCHPAY_INTEGRATION.md`, `DEPLOYMENT.md` |

## 3. Runtime shape

One process runs three things: the FastAPI HTTP app (port 8000), the metering loop, and the OCPP WebSocket
server (port 9000). The metering loop and the OCPP server start only when `ENABLE_BACKGROUND_WORKERS=true`; a
second copy would double-bill, so exactly one process may have it on (`docs/DEPLOYMENT.md`, section 0). The
metering loop runs every 15 seconds (`METERING_INTERVAL_SECONDS`). Heartbeat interval returned in
`BootNotification` is 30 seconds. State that matters (connections, last meter value, transaction counter) is held
in process memory.

## 4. HTTP surface (by group)

| Group | Routes (all under `/api` unless noted) | Auth |
|---|---|---|
| Pages | `/charge/{code}`, `/hotel`, `/ops`, `/dashboard` | none (static HTML) |
| Health | `GET /health` (503 when the DB is down) | none |
| Charger lookup | `GET /chargers/{code}` | none |
| Wallet | `GET /wallet/{phone}`, `POST /wallet/pin/set`, `POST /wallet/pin/verify` | phone number only |
| Top-up | `POST /topup/start`, `POST /topup/{id}/confirm`, `POST /payments/callback` | phone only; callback optional `?key=` |
| Sessions | `POST /sessions/start`, `GET /sessions/{id}`, `POST /sessions/{id}/stop` | phone only |
| Hotel | `POST /auth/manager/login`, `GET /auth/manager/me`, `GET /hotel/{summary,chargers,sessions}` | manager token |
| Ops | `POST /auth/admin/login`, `GET /ops/{fleet,chargers/health,sessions/active}`, `POST /ops/properties`, `POST/PATCH /ops/chargers`, `GET /ops/guests/{phone}`, `POST /ops/guests/{phone}/adjust` | admin token |
| Dashboard | `GET /dashboard/{summary,chargers,sessions}` | admin token |

## 5. Business rules in code (values to carry over as config, not constants)

| Rule | Value in main | Where |
|---|---|---|
| Minimum top-up | 5,000 RWF | `config.min_deposit` |
| Low-balance auto-stop | balance at or below 100 RWF | `config.low_balance_stop` |
| Default sell price | 350 RWF/kWh | `config.price_per_kwh`, `properties.energy_sell_price` |
| Default utility buy price | 150 RWF/kWh (comment: "REG tariff") | `properties.energy_buy_price` |
| VAT | 18 % | `properties.vat_rate` |
| Host fee | 0 RWF per session | `properties.host_fee_per_session` |
| Revenue share | 30 % | `properties.revenue_share_percent` |
| PIN | 4 digits, bcrypt, 3 wrong = locked | `api/main.py` `verify_pin` |
| Tokens | HMAC-SHA256 over a base64 JSON payload, 24 h | `api/main.py` |
| Hotel formula | `utility = round(kWh * buy * (1 + vat/100))`, `share = round(cost * share%)`, `total = utility + host fee + share` | `api/main.py` `_billing` |

Session lifecycle in main: `pending -> active -> stopping -> completed | failed`. Pricing (sell, buy, host fee,
VAT) is copied onto the session at start. Each metering tick floors the running cost to whole RWF and bills the
difference; the final stop rounds. The loop stops a session when the charger reports `available` (cable
unplugged), `faulted`, unreachable, or the wallet is at or below the low-balance threshold.

## 6. Hardware path as documented

- Dove Hotel Kigali has two GB/T chargers from WeGood (weguyun.com). `docs/MANUFACTURER_INTEGRATION.md` calls them
  "22 kW three-phase, typically operated around 7 kW"; `legacy/README.md` and the seed data say "7 kW". The
  discrepancy is carried into `docs/02-hardware-compatibility-report.md`.
- Primary path: the manufacturer's WiFi OCPP 1.6 module, configured in the WeGoodCharger app (needs charger
  firmware 20.0 or above). Operational details are not yet confirmed by the manufacturer.
- Fallback: `docs/ESP32_OCPP_RETROFIT_MODULE.md` + `firmware/` (relay across the emergency-stop line, fail-safe to
  "charging blocked"). Stage 1 (Wi-Fi + OCPP boot/heartbeat) is built; stages 2 to 4 are written but gated and not
  bench-tested (`legacy/README.md`).

## 7. Findings: gaps in main that the rebuild must close

Each row is verified in the code cited. They are the reason the rebuild is more than a port.

| # | Finding | Evidence | Rebuild answer |
|---|---|---|---|
| F1 | Guest endpoints are keyed by phone number with no authentication. Anyone who knows a number can read the balance, start a session against that wallet, or stop a session. The server does not check the PIN when a session starts; the PIN is only checked by a separate `/wallet/pin/verify` call. | `api/main.py` `get_wallet`, `start_session`, `stop_session`; `SessionStartRequest` has no PIN field | OTP sign-in, owner-only routes, PIN checked inside authorization (plan Tasks 5, 6, 14) |
| F2 | The OCPP server accepts any charge point id with no credential. `Authorize` is not handled (answered with `{}`), `RemoteStartTransaction` uses a fixed `connectorId: 1` and `idTag: "ENEBULA"`, transaction ids come from an in-memory counter that resets on restart. | `charger/ocpp.py` `_handle_connection`, `_handle_call`, `remote_start` | Registered chargers with per-charger credentials, persisted events and transaction sequence (Task 12) |
| F3 | Exactly-once crediting relies on a status check (`if payment.status != PENDING: return`) with no row lock or unique key. Two concurrent confirms on PostgreSQL could both pass the check. | `services/payment.py` `confirm_topup`, `apply_callback` | Unique idempotency key on the ledger and a locked wallet row (Tasks 6, 10) |
| F4 | `stop_session` marks the session `completed` even when the charger's stop command fails (`except ChargerError: pass`), so records say finished while power may still flow. | `services/session.py` `stop_session` | Completed only when the charger reports `StopTransaction` (Task 15) |
| F5 | Energy is a float in kWh. Money is integer, but the conversion between them is float arithmetic. | `models` `energy_kwh = Column(Float)`; `session.py` | `int64` Wh and integer cost functions (Task 6, `money` package) |
| F6 | Hotel report periods are anchored to UTC midnight; the revenue share is read from the property at report time, not from the session. | `api/main.py` `hotel_summary`, `_period_summary` | Kigali midnight; share snapshotted per session (Task 19) |
| F7 | Tokens are a hand-rolled HMAC format with a 24 h life, no refresh, no revocation, and only two roles (manager, admin). | `api/main.py` `_make_manager_token` | JWT access + rotating refresh, eight roles, RBAC (Task 5) |
| F8 | Manual wallet adjustments leave a ledger note only; there is no audit table recording who did it. | `api/main.py` `ops_adjust_guest` | `audit_logs` written in the same transaction (Task 18) |
| F9 | The status shown to guests (`GET /api/chargers/{code}`) is the stored `chargers.status` column. It changes only when a session starts, stops, or a metering tick fails; `last_seen_at` is updated only at those moments, never by OCPP heartbeats. An idle charger that drops off the network keeps reading `available`. (The ops health view only warns after 10 minutes without a `last_seen_at` update.) | `session.py` lines 158, 228, 265, 290; `api/main.py` `get_charger`, `ops_charger_health` | `EffectiveStatus` derived from connection, heartbeat age and OCPP status; "available" only when verified (Task 8) |
| F10 | Docs are stale in places: `MANUFACTURER_INTEGRATION.md` section 5 still says the `OcppAdapter` is "to be written" (it exists and is tested); `legacy/app/models/__init__.py` says "Six tables" but defines seven. | the files named | Corrected by `docs/02` and the new README (Task 26) |

## 8. What carries over unchanged

`firmware/` is not touched (parity row P16). The production safety check (refuse to start with the default
secret, an empty ops admin password, or missing provider credentials), the wallet rules, the PIN rules, the QR
sticker idea and the hotel billing formula are all kept, with the changes listed under "Deliberate changes from
main" in `docs/parity-with-main.md`.

## Unknowns and risks

- **Legacy behavior is read, not observed in production.** Main was never run against real hardware or the real
  IntouchPay gateway (`docs/INTOUCHPAY_INTEGRATION.md` section 4 lists the unverified items). Parity means "same as
  the tested code", not "same as a live system".
- **Hardware rating is unresolved** (22 kW three-phase run at about 7 kW, versus 7 kW). See `docs/02`. Seed data in
  main says 7 kW; the plan's seed also uses 7 kW with `is_simulated: true`.
- **Buy price of 150 RWF/kWh** is labelled "REG tariff" in main but does not match the October 2025 RURA schedule
  for either hotels or public charging infrastructure (see `docs/03`). Treated as an owner-confirmed default, not a
  verified tariff.
- **No production data exists** to migrate (the pilot is not live), so no data-migration path is planned. If any
  guest wallet balances exist in a deployed copy, that assumption is wrong and needs a ledger import design.
- **Findings F1 to F4 are live defects in `legacy/`.** Do not deploy `legacy/` to a public host while the
  rebuild is in progress.
