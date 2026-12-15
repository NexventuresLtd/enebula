# 04 - Architecture

Phase 0 report. Date: 2026-12-14. Sources: the design spec (`docs/superpowers/specs/2026-12-14-enebula-charge-design.md`,
sections "Design" and "Constraints") and the first-stretch plan (`docs/superpowers/plans/2026-12-14-enebula-charge-first-stretch.md`,
"File Structure" and Tasks 3 to 26). This document says what the system is and where each piece lives; the plan says
how it is built task by task.

## 1. Shape of the system

A **modular monolith**: one Go (Fiber v3) process serves the REST API and WebSockets; a second listener inside the
same process serves OCPP 1.6J from chargers. PostgreSQL holds all state; Redis holds short-lived state (rate limits,
WebSocket tickets and fan-out, charger liveness). A React app in `web/` provides three experiences under one shell:
the **customer PWA** (map-first), the **admin command center** and the **hotel partner portal**. Domain packages sit
behind interfaces so they can be extracted later. HTTP handlers stay thin, services hold business rules, repositories
hold SQL.

| Layer | Choice |
|---|---|
| Backend | Go 1.27, `gofiber/fiber/v3` v3.7.0, WebSockets via `gofiber/contrib/v3/websocket` |
| Database | PostgreSQL 18, `pgx/v5`, migrations by `goose/v3`; PostGIS when installed, `earthdistance` + `cube` otherwise |
| Cache / realtime | Redis 8 via `go-redis/v9` (`miniredis/v2` in tests) |
| OCPP | `lorenzodonini/ocpp-go` v0.19.0, OCPP 1.6J now, a handler seam per version for 2.0.1 later |
| Auth | `golang-jwt/jwt/v5` (HS256 access tokens), opaque refresh tokens, `x/crypto` bcrypt |
| Misc | `zerolog` logging, `google/uuid`, `nyaruka/phonenumbers`, `rsc.io/qr`, `go-pdf/fpdf`, `kin-openapi` |
| Web | React 19, Vite, Tailwind 4, React Router 7, TanStack Query 5, Zustand 5, Leaflet via `react-leaflet` 5, `i18next`, `recharts`; Vitest + Testing Library + MSW; Playwright |

## 2. Runtime layout (what the owner opens)

| Process | Address | Notes |
|---|---|---|
| API (`backend/cmd/api`) | `:8000` | REST `/api/v1/...`, WebSocket `/api/v1/ws`, OpenAPI at `/api/v1/openapi.yaml`; also runs the reconciler, heartbeat monitor and session watchdog workers |
| OCPP gateway | `:9000` | path `/ocpp/{chargerIdentity}`, subprotocol `ocpp1.6`, HTTP Basic auth; a separate listener started by `cmd/api` |
| Web dev server (`web/`, Vite) | `:5173` | proxies `/api` to `:8000`; production serves the built app from Nginx |
| Fake NexPay (`backend/cmd/fake-nexpay`) | `:8099` | verifies signatures, plays the sandbox numbers; prints its public key; dev and tests only |
| OCPP simulators (`backend/cmd/ocpp-sim`) | outbound to `:9000` | `DOVE-01`, `DOVE-02`; every record they create is flagged `simulated` |
| Private PostgreSQL | `:5436` (`ENEBULA_PG_PORT`) | cluster in `.pgdata/`, started by `scripts/dev-db.sh`, password generated into git-ignored `.env.local` |
| Redis | `127.0.0.1:6379` | the already-running shared instance; **never started or stopped** by this project |

Rules for the dev machine: never use `:5435` (the system PostgreSQL, password unknown) or `:8080` (another program).
`scripts/dev.sh start|stop|status` records the PIDs it starts in `.dev/pids` (logs in `.dev/logs/`) and `stop` kills only
those PIDs.

### 2.1 Redis: database 7, prefix `ebc:` (ruling)

Redis is shared with other local programs. To keep Enebula's data separable and safe:

- default `REDIS_URL=redis://127.0.0.1:6379/7` (logical database 7);
- **every key and every pub/sub channel is prefixed `ebc:`**, for example `ebc:charger:<id>:online`,
  `ebc:ws:ticket:<token>`, `ebc:ratelimit:<scope>:<ip>`, `ebc:otp:<phone-hash>`, channel `ebc:events`;
- pub/sub channels are global across logical databases in Redis, so the prefix on channel names is what separates them;
- never run `FLUSHALL`, `FLUSHDB` or `KEYS *` against the shared instance; tests use `miniredis`, and any cleanup uses
  `SCAN` with `MATCH ebc:*`;
- the plan's Task 12 names the liveness key `charger:<id>:online`; under this ruling the real name is
  `ebc:charger:<id>:online` (TTL = `OfflineAfter`, mirrored to `charger_connections`).

## 3. Repository layout

```
legacy/      Python app moved unchanged (app, tests, scripts, Docker files, README); deleted only after parity is verified
backend/
  cmd/{api,migrate,seed,ocpp-sim,fake-nexpay}
  migrations/          goose SQL, plus one Go migration for the spatial index
  seeds/dove.json
  api/openapi.yaml
  internal/            domain packages (section 4)
  e2e/                 end-to-end charge flow (build tag e2e)
web/
  src/{app,lib,i18n,legal,features/{customer,admin,partner},components,styles}
  e2e/                 Playwright
deploy/      native server deploy (deploy.sh, systemd, nginx, backups); compose (PostGIS image) as the alternative
scripts/     dev-db.sh, dev.sh, check-docs.sh
firmware/    unchanged
docs/        00-06 reports, parity-with-main.md, ui-checklist.md, safety-policy.md, security.md,
             commissioning-dove.md, user-guide.md, admin-guide.md, backup-recovery.md
```

## 4. Module map (`backend/internal`)

| Package | Responsibility | Key interface or output | Task |
|---|---|---|---|
| `config` | env to `Config`, defaults, `ProductionProblems()` | `Load(getenv)` | 3 |
| `clock` | injectable time | `Clock`, `Fake` | 3 |
| `httpx` | JSON envelope, errors, pagination | `OK`, `Fail`, `ParsePage` | 3 |
| `ratelimit` | Redis counter middleware keyed per name and caller (OTP requests, QR resolve, API); keys prefixed `ebc:` | `Limit(rdb, name, limit, window, key)` | 3 |
| `server` | Fiber app, middleware (recover, request id, CORS, security headers, rate limit), health, OpenAPI route | `New(Deps)` | 3, 20 |
| `db`, `db/dbtest` | pool, `WithTx`, `Querier`, per-test databases cloned from a migrated template | `Open`, `WithTx` | 4 |
| `money` | integer cost math: floor per tick, round at settlement | `CostFloorRWF`, `CostRoundRWF` | 6 |
| `phone` | normalise Rwandan numbers, network, NexPay form | `Normalize`, `Network`, `ForNexPay` | 5 |
| `identity` | OTP, tokens, refresh rotation, RBAC (8 roles), staff login | `Require(permission)`, `Service` | 5 |
| `wallet` | immutable ledger, holds, PIN; all operations idempotent and take the caller's transaction | `Deposit`, `Deduct`, `PlaceHold`, `DeductAgainstHold`, `Verify` | 6 |
| `tariff` | tariff versions, `Resolve` (connector > station > organization), partner agreements | `Snapshot`, `Resolve` | 7 |
| `stations` | organizations, stations, chargers, connectors, `EffectiveStatus`, discovery | `EffectiveStatus` | 7, 8 |
| `geo` | nearby search, PostGIS or earthdistance behind one interface | `Repo.Nearby`, `Detect` | 8 |
| `qr` | opaque tokens (32 random bytes, SHA-256 stored, revocable) and sticker PNG | `Issue`, `Resolve`, `Regenerate` | 8 |
| `payments` | `Service`, `Provider` and `WebhookProvider` interfaces; `nexpay/`, `intouchpay/`, `simulator/` providers; reconciler | `StartTopup`, `ApplyStatus`, `HandleWebhook`, `Reconcile` | 9-11 |
| `ocpp` | OCPP 1.6J gateway, registry, heartbeat monitor, command correlation; allocates transaction ids from `ocpp_transaction_seq` and drops duplicates (`ocpp_transactions`); ships `NoopSink` until `sessions` is wired. `ocpp-go` supplies OCPP-J framing, validation, the 1.6 messages and the per-charger command queue; the socket layer is the gateway's own `ws.WsServer` (host binding, refusal before upgrade, frame cap, connection replacement) | `Gateway`, `SessionSink` | 12 |
| `sessions` | state machine (12 states), authorization, metering, watchdog, reconciliation; implements `ocpp.SessionSink` (start side in Task 14, the rest in Task 15) | `Authorize`, `Start`, `Stop` | 14, 15 |
| `alerts` | writes `notifications` rows with `kind='alert'` (unbilled shortfall, unresolved session, lost contact); published on `admin:alerts` | `Raise(ctx, q, kind, subjectID, detail)` | 15 |
| `realtime` | WebSocket hub over Redis pub/sub, one-use tickets | `Hub.Publish` | 16 |
| `receipts` | numbered receipts, VAT-inclusive math, PDF | `Issue` (implements `sessions.ReceiptIssuer`) | 17 |
| `audit` | audit trail, written in the same transaction as the privileged action; created with its first consumer (QR regeneration) | `audit.Write` | 8, 18 |
| `admin`, `partner` | command-center API (plus `GET audit-logs`), hotel billing and tenant isolation | `partner.Billing` | 18, 19 |

### 4.1 Dependency direction

```
handlers (server, admin, partner)  ->  services  ->  repositories (SQL) -> db
sessions -> wallet, tariff, stations, qr, ocpp (command side), receipts (via ReceiptIssuer), realtime (publish)
ocpp     -> sessions (only through the SessionSink interface; never imports sessions)
payments -> wallet; providers never touch the database
admin, partner -> read queries over sessions, payments, wallet; audit.Write for every privileged action
```

**Gateway-owned dispatcher.** `ocpp` replaces ocpp-go's `DefaultServerDispatcher` (the per-charger command
queue) with its own `ocppj.ServerDispatcher` (`internal/ocpp/dispatcher.go`), because the library's single pump
goroutine can block for good on its own capacity-1 channel and then freeze commands, answers and disconnects for
every charger. Calling-context contract: `SendRequest` is called by ocpp1.6 inside its `CallbackQueue` lock (shared by
all chargers), so it only queues and never writes, cancels or calls back on that goroutine; writes and cancellations
happen on the dispatcher's own goroutines, timers and the chargers' read loops with no library lock held. The full
list is at the top of `dispatcher.go`. **Re-verify it on every ocpp-go upgrade.** Sinks must not call commands
synchronously from their callbacks for the same charger (see `SessionSink`).

The OCPP gateway talks to the rest of the system **only** through `SessionSink` and its own command methods
(`RemoteStart`, `RemoteStop`, `ChangeAvailability`, `Reset`). That boundary is also where manufacturer adapters
attach (`docs/02`, section 4). Interfaces that exist so later phases need no rewrite: `payments.Provider`,
`geo.Repo`, `identity.Sender` (SMS), `sessions.ReceiptIssuer`, `ReservationChecker` (a no-op `NoReservations{}`
this stretch), `clock.Clock`, `db.Querier`.

## 5. Conventions every endpoint follows

- Prefix `/api/v1`. Success `{"data": ..., "meta": ...}`; failure `{"error": {"code", "message", "request_id"}}`.
- Pagination `limit` (default 20, maximum 100) and `offset`.
- RBAC is enforced on the server (401 missing or expired token, 403 lacking permission); the UI hiding a button is
  never the control. Tenant scoping on every partner query.
- Money is `int64` whole RWF; energy is `int64` Wh; no floats in either. Keys are UUID v7 except the ledger and event
  tables (`bigint identity`). Timestamps are `timestamptz` UTC; reporting periods use `Africa/Kigali`.
- Mutating payment, wallet and session calls take an `Idempotency-Key`.
- Logs are structured JSON with a request id and never contain headers, bodies, secrets or phone numbers.

## 6. The main flows

**Top-up.** Customer chooses an amount and number -> `POST /payments/topups` -> `payments` commits a `pending` row and a
`payment_attempts` row -> NexPay is called with the signed client -> NexPay answers `PENDING` (not paid) -> the signed
webhook (or the reconciler, or a status read) applies `SUCCESSFUL` -> in one transaction the wallet is credited once
with key `payment:<id>:credit` and the PIN lock is cleared. The browser only polls `GET /payments/:id`; no endpoint
accepts a client-supplied status (`docs/01`).

**Charge.** QR token -> `qr` resolves to a connector (a station token authorizes any connector of that station, a
connector token only its own; a token for another connector is `qr_mismatch`) -> `sessions.Authorize` runs its ordered checks, row-locks the
connector, places a hold on the wallet, snapshots the tariff, writes a one-use `id_tag` (2-minute expiry) -> `Start`
sends `RemoteStartTransaction` -> the session becomes `charging` only when the charger sends `StartTransaction`.

**Meter, stop and settle.** `MeterValues` -> `OnMeter` bills `floor` cost per tick against the hold (idempotent keys) ->
the watchdog (5-second tick) stops on low balance, max time, max energy or a fault -> the session is `completed` only
when `StopTransaction` arrives -> final settlement rounds, any shortfall is recorded as `unbilled_rwf` with an alert,
the hold is released and the receipt is issued in the same transaction.

**Receipts** (`backend/internal/receipts`, Task 17). The receipt is written by `receipts.Service.Issue` inside the
settlement transaction (a failure rolls the settlement back and the watchdog retries; a second call for the same session
changes nothing: `session_id` is unique). Numbers are `ENB-<Kigali year>-<6 digits>` from `receipt_counters` (row lock,
so a rolled-back settlement spends no number). The total is what the wallet ledger actually charged the session: its `charge` entries (ticks and settlement) plus the
`reversal` entries that reverse one of them, clamped at 0 (refunds, adjustments and deposits tagged with the session are
ignored); odd data (a total above the session cost, missing start/stop times, an invalid VAT rate) raises a
`receipt_total_anomaly` alert and never blocks the settlement. VAT is shown only when `VAT_REGISTERED=true` (default
false, R112) and the tariff snapshot is tax-inclusive: then `subtotal = round-half-up(total * 10000 / (10000 + bps))`,
`vat = total - subtotal`; otherwise `vat_bps = 0`, `vat = 0` and the PDF has no VAT or subtotal rows. An unbilled
shortfall is stored (`unbilled_rwf`) and printed on the PDF only. Station name and address, connector number, unit price, VAT rate and the masked phone are frozen on the row, and the row
cannot be updated, deleted or truncated (triggers, migration `0015`). `payment_reference` is `WLT-<settlement ledger entry id>` (`WLT-NONE`
when nothing was charged). A receipt is a **payment receipt, not an EBM/RRA fiscal invoice**: `fiscal_status` is always
`not_ebm` and the PDF says so (the RRA/VSDC integration is an open item, `docs/03`). Receipts of simulated chargers carry
a SIMULATED marker. Customer endpoints: `GET /receipts` (newest first, `limit`/`offset`, `meta.total`),
`GET /receipts/:id`, `GET /receipts/:id/pdf` (`application/pdf` attachment, `Cache-Control: private, no-store`); another
customer's receipt is a 404. The PDF is a hand-written one-page A4 file in the standard Helvetica fonts (no dependency,
no embedded fonts, deterministic bytes; characters outside WinAnsi print as `?`). Staff reads go through
`Service.GetInScope(stations.Scope, id)`; the admin endpoints belong to Task 18.

**Lost contact.** Disconnect makes the session `interrupted`; a reconnect with a queued `StopTransaction` completes it;
silence beyond `InterruptedGrace` (10 minutes) makes it `reconciliation_pending` with an alert.

**Realtime.** Services publish `session.updated`, `payment.updated`, `connector.status` to Redis; the hub fans out to
WebSocket subscribers authorised by a 30-second one-use ticket. Clients recover state by refetching REST.

## 7. Geospatial (owner may override)

Stations carry plain `lat`, `lng` (checked ranges) in `0001_core.sql`. `0002_spatial.go` adds `geog geography(Point,4326)` with a
GiST index when PostGIS is available, otherwise `cube` + `earthdistance` with a GiST index on `ll_to_earth(lat,lng)`.
`geo.Detect` picks the implementation at start-up. The dev machine lacks PostGIS (no passwordless sudo), so the
fallback is a development convenience; the production Compose file uses `postgis/postgis:18-3.6`.

## 8. Security baseline

Access tokens are HS256 JWTs (15 minutes); refresh tokens are opaque 32-byte values stored as SHA-256, valid 30 days,
rotated on every use with reuse detection; the web refresh token travels in an `HttpOnly; SameSite=Strict` cookie and
cookie-authenticated POSTs need the `X-EBC-CSRF: 1` header. OTP: 6 digits, 5-minute life, 5 attempts, 5 requests per
phone per hour. Staff passwords use bcrypt cost 12. Chargers authenticate with generated passwords stored as bcrypt
hashes and shown once. QR tokens are opaque and revocable. The production start-up check refuses default or missing
secrets and any dev-only switch (`OTPDevEcho`, `AllowSimulatedChargers`, `OCPPAllowInsecure`, the simulator payment provider).

## 9. Deployment

Native (recommended): `deploy/deploy.sh` builds a release under `/opt/enebula/releases`, runs `enebula-api` (systemd) behind nginx
on two domains (`charge.enebularw.com` web + `/api` proxy, `charge-api.enebularw.com` API, webhooks and `/ocpp/`), with PostgreSQL 18 +
PostGIS and Redis on loopback, encrypted nightly backups and a monthly restore drill. Alternative: `deploy/docker-compose.yml`: `postgis/postgis:18-3.6`, `redis:8`, the API, and web + Nginx (TLS; `/api` to `:8000`;
`/ocpp/` to `:9000` with WebSocket upgrade; security headers); a daily `pg_dump` with retention. **The API process runs
the reconciler, metering watchdog and heartbeat monitor, so exactly one replica may run background workers**, the same
single-process rule as main (`docs/DEPLOYMENT.md` section 0), unless worker election is added.

## Unknowns and risks

- **One process, one failure domain.** A restart drops every OCPP connection; chargers reconnect, but sessions go
  `interrupted` until they do. Acceptable for a two-charger pilot; revisit before many sites.
- **Single-writer workers.** Running two API replicas would double-run the watchdog and reconciler. Idempotency keys
  protect the ledger, but the rule must be enforced (a config flag or a Postgres advisory lock) before scaling.
- **Shared Redis.** Other programs share the instance. A prefix and DB 7 prevent key clashes but not resource
  contention; `maxmemory` eviction policy of the shared instance is unknown and could evict `ebc:` keys. Nothing
  money-critical may live only in Redis (the plan keeps balances, payments and sessions in PostgreSQL).
- **Liveness depends on Redis.** If Redis is down, charger "online" state and rate limiting degrade; `EffectiveStatus`
  must fail closed (never `available` when unverified).
- **PostGIS gap.** Until it is installed locally the PostGIS code path is not exercised; its test skips visibly rather than
  passing.
- **OCPP security on the wire.** Basic auth over TLS is the design, but the manufacturer module may not support it
  (`docs/02`, U8).
- **Versions are as written in the plan** (Go 1.27, Fiber v3.7.0, and so on). They were not re-resolved for this report;
  Task 3 must confirm each module version actually resolves.
- **Scale is unmeasured.** No load figures exist; load testing is a non-goal for the first stretch.
