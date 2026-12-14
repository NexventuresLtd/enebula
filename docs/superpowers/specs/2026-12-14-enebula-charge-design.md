# Enebula Charge — design

Status: approved by the owner in conversation on 2026-12-14 (approach and design as stated below).
Branch: `enebula-charge` (cut from `main`).
Source of requirements: the owner's "PROJECT: ENEBULA CHARGE" prompt (22 sections, 7 phases). This document
records what was decided about *how* to build it and what the first stretch delivers. It does not restate the prompt.

## Intent and why

Enebula (Rwanda) sells, installs and consults on EV chargers. Enebula Charge is the technology behind a charging
network Enebula operates: customers find a station, scan a QR code, pay by mobile money and charge without an
attendant; Enebula staff and partner hotels run the network from dashboards. The first production site is Dove Hotel
Kigali (two GB/T chargers). The owner's reading of success: a real commercial product, not a demo, that can onboard
more stations, operators and hardware without a rewrite.

## What exists today (main)

Python/FastAPI app, about 4,000 lines, 153 tests. SQLite for dev, PostgreSQL for production. It has:

- Guest QR flow `/charge/<code>`: wallet top-up (minimum 5,000 RWF), 4-digit wallet PIN with 3-strike lockout, start/stop
  session, live session, receipt.
- Prepaid wallet with an append-only ledger; integer RWF; never negative.
- Payment provider interface with a simulator and a real IntouchPay adapter (MoMo + Airtel, async callback,
  exactly-once crediting).
- Charger adapter interface with a simulator and an OCPP 1.6J adapter; metering loop with automatic low-balance stop.
- Hotel partner dashboard `/hotel` (per-property billing: utility reimbursement + host fee + revenue share; the guest
  sell price is never shown to the hotel).
- Ops console `/ops` (fleet health, live sessions, revenue, property and manager registration, charger add and
  `adapter_type` edit, guest wallet lookup and manual adjustment).
- QR sticker generator, Docker/Compose, production safety checks, ESP32 retrofit firmware under `firmware/`.

Everything above must exist on the new branch with equal or better behavior. `docs/parity-with-main.md` is the
checklist; the old code stays in `legacy/` until every line of that checklist is verified on the new stack.

## Goals

- Go (Fiber) backend, modular monolith, PostgreSQL + PostGIS + Redis, REST + WebSockets, OCPP 1.6J over WebSocket
  (2.0.1-ready structure), migrations, structured logging, background workers.
- React + TypeScript + Vite + Tailwind web app with three experiences (customer PWA, admin command center, partner
  portal), restyled in the Enebula identity.
- NexPay as the default payment gateway, using the integration pattern proven in Ijwi.
- A first stretch the owner can open in a browser and test (see "First stretch").
- All of the prompt's sections remain the target. Later phases follow in the order the prompt gives.

## Non-goals (for the first stretch)

Reservations engine, partner settlements, fleet accounts, solar/smart-charging, OCPI, multi-currency, load testing.
They are designed for (module boundaries, schema room) but not built yet.

## Anti-goals (a failure even if it "works")

- Anything that marks a payment successful, a charger online, or a session active without independent confirmation.
- Floating-point money, a mutable balance without a ledger, a payment credited twice.
- Secrets in git, logs or the browser. Hard-coded charger ids, prices, credentials or coordinates.
- Simulated telemetry presented as hardware telemetry.
- Claiming OCPP support at Dove before it is verified on the physical chargers.
- Modifying Ijwi or NexPay.

## Constraints and findings that shaped the design

- **Brand** (from https://www.enebularw.com/): logo green `#00a735` (logo file
  `https://www.enebularw.com/enebulaicon.png`, 3000x3000 PNG, a green "e" with a plug cut into it, no wordmark file);
  navy `#0b1d3a`; font Inter; white backgrounds; slate/gray neutrals. Tagline: "Powering the future of
  transportation". Contact: info@enebularw.com.
- **NexPay** (read from Ijwi `backend/app/services/payments/` and `docs/PAYMENTS.md`, and the nex-pay repo, read-only):
  requests are signed with Ed25519, headers `X-NexPay-Key/-Timestamp/-Nonce/-Signature`, signing string
  `nexpay-v1\nMETHOD\npath+query\ntimestamp\nnonce\nIdempotency-Key\nsha256(body)`. Retries (429, 5xx, network) are
  re-signed with a fresh nonce and the same Idempotency-Key. Webhook: raw body, timestamp within 5 minutes, Ed25519
  signature over `timestamp.body`, event id claimed once. Statuses never move backwards; late `EXPIRED` to
  `SUCCESSFUL` is handled; a reconciler runs every 5 minutes. **NexPay collects from MTN only today** (078/079);
  Airtel is a placeholder in its provider interface.
- **Hardware:** main's docs describe two 22 kW three-phase WeGood GB/T chargers run at about 7 kW; the manufacturer
  sells a WiFi OCPP 1.6 module (needs charger firmware 20.0+) but operational details are unconfirmed. The prompt says
  7 kW. Resolved in the commissioning report, not assumed.
- **Environment (dev machine):** Go 1.27, Node 22, pnpm, Redis 8 (running), PostgreSQL 18 cluster on :5435 (password
  not known to the build), no Docker, no PostGIS, no passwordless sudo. Port :8080 is used by another program.
- **Owner preferences:** public Terms & Conditions and Privacy Policy pages in every supported language (English,
  Kinyarwanda, French), linked from sign-in and the signed-in app, with a "last updated" date, privacy text listing the
  data actually stored, retention, rights and Law N° 058/2021 (Rwanda) with the NCSA. Commits carry no AI
  attribution trailer.

## Approaches considered

1. **Fresh Go/React build on a new branch, old Python kept as `legacy/` reference until parity is proven (chosen).**
   Matches "new everything" and the mandated stack; the parity checklist keeps main's behavior from being lost.
   Cost: the first stretch spends effort re-implementing what already works.
2. **Strangler: Go gateway in front of the running Python app, move modules over one at a time.** Lowest risk to
   existing behavior, but two stacks, two databases' worth of coupling, and it fights the owner's request for a clean
   rebuild.
3. **Keep extending the Python app.** Cheapest, but contradicts the mandated stack (Go, React, PostGIS).

## Design

### Repository layout (on `enebula-charge`)

```
backend/          Go module: cmd/api, cmd/ocpp-sim, internal/<domain>/..., migrations/
web/              React app: customer, admin, partner under one shell with role-based routes
legacy/           the Python app from main, moved unchanged, deleted only after parity is verified
firmware/         unchanged
docs/             reports, architecture, API, commissioning, parity checklist, specs/plans
```

Backend domains are independent packages behind interfaces so they can be extracted later: `identity`, `stations`,
`ocpp`, `charging`, `wallet`, `payments` (with `nexpay`, `intouchpay`, `simulator` providers), `receipts`,
`tariffs`, `partners`, `audit`. HTTP handlers stay thin; services hold business rules; repositories hold SQL.

### Runtime (what the owner opens)

API on :8000, OCPP WebSocket on :9000, web dev server on :5173 proxying to the API. Local PostgreSQL is a private
instance this project starts on its own spare port, with credentials generated into an ignored env file. Redis uses the
running local instance. Processes started by the build are stopped only by their own ids.

### Geospatial (my call, owner can override)

PostGIS is the target: stations carry `geography(Point,4326)` with a GiST index; distance and nearest-first queries
use `ST_DWithin` / `ST_Distance`. PostGIS is not installed on the dev machine and cannot be installed without sudo.
Until the owner runs `sudo apt install postgresql-18-postgis-3`, local development uses `earthdistance` + `cube`
behind the same repository interface, and the PostGIS migration is written and tested as soon as the extension exists.
The production Compose file uses a PostGIS image. The fallback is a dev convenience, not a shipped path.

### Payments (my call)

One `Provider` interface (initiate collection, read status, verify webhook). Providers: `nexpay` (default, MTN),
`intouchpay` (ported from main, the Airtel route, off unless configured), `simulator` (dev). Dev and tests run against
a local fake NexPay that verifies signatures and plays NexPay's sandbox numbers (`250780000001` succeeds, `...02`
declined, `...03` pending then expired, `...04` insufficient funds, `...05` payer not found), mirroring Ijwi's test
fake. Real sandbox testing needs a `pk_test_` key id and a registered Ed25519 key pair from the owner's CTO. A
pending payment never authorizes charging; only a reconciled success creates wallet credit; every credit is
idempotent on the payment reference.

### Wallet and ledger

Immutable ledger entries, integer RWF, balance derived and checked against the ledger, no negative balance without an
explicit credit facility, all operations idempotent. Main's rules carry over: 5,000 RWF minimum top-up, 4-digit PIN,
3-strike lockout, ops manual adjustment with audit.

### Charging

State machine exactly as the prompt lists (Created, PaymentPending, Authorized, StartRequested, Starting, Charging,
StopRequested, Stopping, Completed, Failed, Interrupted, ReconciliationPending) with every transition validated and one
active session per connector enforced in the database. Remote start is sent over OCPP and the session moves to
Charging only on the charger's own transaction event. Energy and cost come from meter readings, with credit reserved
before start and an automatic stop at the minimum balance. A stop is "confirmed" only when the charger reports
transaction end. Lost contact leaves the session unresolved and reconciles on reconnect.

### OCPP and simulator

OCPP 1.6J CSMS: BootNotification, Heartbeat, StatusNotification, Authorize, Start/StopTransaction, MeterValues,
Remote Start/Stop, ChangeAvailability, Reset, with per-charger credentials (Basic auth over TLS in production),
command correlation, timeouts, duplicate protection and persisted events/meter values. Version handling is negotiated
per connection so 2.0.1 can be added as a separate handler set. The simulator is a separate binary, and every record it
produces is flagged `simulated`.

### Frontend and identity

Tailwind theme built on `#00a735` (primary), `#0b1d3a` (navy), Inter, slate neutrals. Customer PWA is mobile-first with
the map as the home screen (Leaflet + OpenStreetMap, geolocation with a graceful fallback). Admin and partner
experiences use a sidebar shell. English now, Kinyarwanda and French strings in place from the start. Terms and Privacy
pages are public and translated as the owner's preferences require.

### Security baseline

Roles as listed in the prompt, enforced in the backend; tenant scoping on every partner query; short-lived access
tokens with refresh rotation; OTP with rate limits; QR tokens are opaque random values, revocable; no secrets in logs.
The production start-up check from main (refuse to run without required secrets) is kept.

## First stretch (what the owner can test)

1. Phase 0 reports in `docs/`: repository investigation, Ijwi/NexPay integration report, hardware compatibility report,
   Rwanda regulatory report, architecture, database architecture, roadmap, parity checklist.
2. Phase 1 foundation: Go API, migrations, PostgreSQL/Redis wiring, auth with OTP, RBAC, OpenAPI.
3. A vertical slice running locally: station map and detail, QR resolve, NexPay (fake) top-up with webhook and
   reconciler, wallet ledger, simulated charger over OCPP, live session over WebSocket, automatic low-balance stop,
   receipt, and basic admin views (fleet, sessions, payments).
4. Main's guest, hotel and ops functions reproduced on the new stack and ticked off in the parity checklist.

## Left to the builder

File-level structure inside each package, library choices not named above (router middleware, migration tool, OpenAPI
generator, test helpers), exact schema columns beyond the prompt's entity list, UI component breakdown.

## Open items that need the owner (not blocking the first stretch)

- `sudo apt install postgresql-18-postgis-3` to switch local development from the `earthdistance` fallback to PostGIS.
- NexPay sandbox key id and Ed25519 key pair for live sandbox testing.
- Manufacturer confirmation of OCPP details for the Dove chargers, and the real charger rating (7 kW or 22 kW).
