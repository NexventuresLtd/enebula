# Enebula Charge — First Stretch Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** On branch `enebula-charge`, rebuild the platform in Go + React so that main's behavior is preserved (parity checklist) and a customer can go map → QR → NexPay top-up → charge a simulated OCPP charger → live session → auto-stop → receipt, with admin and hotel-partner dashboards, running locally for the owner to test.

**Architecture:** Go (Fiber v3) modular monolith in `backend/` (domain packages behind interfaces), PostgreSQL (+PostGIS when installed) and Redis, OCPP 1.6J gateway on its own listener (`ocpp-go`), React/Vite/Tailwind app in `web/` with customer, admin and partner experiences. The Python app moves unchanged to `legacy/` until every parity row is verified.

**Tech Stack:** Go 1.27 · `gofiber/fiber/v3` v3.7.0 · `gofiber/contrib/v3/websocket` v1.3.3 · `jackc/pgx/v5` v5.13.0 · `pressly/goose/v3` v3.30.2 · `redis/go-redis/v9` v9.24.1 · `lorenzodonini/ocpp-go` v0.19.0 · `golang-jwt/jwt/v5` v5.4.0 · `golang.org/x/crypto` v0.61.0 · `rs/zerolog` v1.35.1 · `google/uuid` v1.6.0 · `nyaruka/phonenumbers` v1.8.1 · `rsc.io/qr` v0.2.0 · `codeberg.org/go-pdf/fpdf` v0.12.0 · `getkin/kin-openapi` v0.154.0 · `stretchr/testify` v1.12.1 · `alicebob/miniredis/v2` v2.41.0 · React 19 · Vite · Tailwind 4 (`@tailwindcss/vite`) · React Router 7 · TanStack Query 5 · Zustand 5 · `react-leaflet` 5 + `react-leaflet-cluster` 4.1.3 + `leaflet` 1.9.4 · `i18next`/`react-i18next` · Vitest + Testing Library + MSW · Playwright · `recharts` 3.

**Spec:** `docs/superpowers/specs/2026-12-14-enebula-charge-design.md` (the owner's full prompt is the requirement source; this plan covers the spec's "First stretch" only — reservations, partner settlements, vehicles, fleet, solar/smart charging and OCPI get their own later plans).

## Global Constraints

- Commits: conventional style (`feat:`, `test:`, `docs:`, `chore:`). **No `Co-Authored-By:` or any AI attribution line** (owner's rule). Commit by explicit path.
- Never modify `../ijwi` or `../nex-pay`; read-only. Never commit secrets; secrets live in git-ignored `.env.local` and `*.pem`.
- Money is `int64` whole RWF; energy is `int64` Wh. No floats in money or energy. Timestamps `timestamptz` UTC; reporting periods use `Africa/Kigali`.
- Ports: API `:8000`, OCPP `:9000`, web dev `:5173`, fake NexPay `:8099`, private Postgres `:5436` (`ENEBULA_PG_PORT`). Never use `:5435` (system Postgres, password unknown) or `:8080` (another program). Redis uses the already-running `127.0.0.1:6379`. Start/stop only processes this project started, by recorded PID.
- Brand: primary `#00a735` (logo green), navy `#0b1d3a`, font Inter, slate neutrals, white backgrounds. Logo `https://www.enebularw.com/enebulaicon.png` saved to `web/public/brand/enebula-icon.png`. Contact `info@enebularw.com`. No gradients/decorative animation.
- Defaults (config/DB values, never constants in logic): min top-up `5000`, low-balance stop `100`, sell `350`, buy `150`, VAT `1800` bps (tax-inclusive), host fee `0`, revenue share `3000` bps, Heartbeat interval `30s`, charger offline after `90s` silence, OCPP command timeout `30s`, reconciler every `5m`, interrupted-session grace `10m`.
- NexPay: signing string `nexpay-v1\nMETHOD\ntarget\ntimestamp\nnonce\nIdempotency-Key\nhex(sha256(body))`; headers `X-NexPay-Key/-Timestamp/-Nonce/-Signature`; env `NEXPAY_BASE_URL` (default `https://pay-api.nexventures.net`), `NEXPAY_KEY_ID`, `NEXPAY_PRIVATE_KEY` (path or PEM), `NEXPAY_WEBHOOK_KEY`; timestamp tolerance 300 s; retries 3 attempts (429/5xx/network only), backoff `0.5·2^n` cap 4 s + full jitter, same Idempotency-Key, fresh nonce+timestamp; sandbox numbers `250780000001` ok, `…02` declined, `…03` pending→expired, `…04` insufficient funds, `…05` payer not found; NexPay collects **MTN only (078/079)**.
- Languages: `en`, `rw`, `fr` for every user-facing string. Public Terms & Privacy pages with "last updated" date, linked from sign-in and the signed-in app, privacy text naming Law N° 058/2021 and the NCSA.
- Every endpoint: JSON envelope `{"data":…,"meta":…}` / `{"error":{"code","message","request_id"}}`, pagination `limit` (default 20, max 100) + `offset`, `/api/v1` prefix, RBAC enforced server-side.
- UI tasks follow `ui-consistency` (finding-patterns before the first UI task, verifying after the last).

## Plan-level decisions (not in the spec; owner can override)

Refresh token in `HttpOnly; SameSite=Strict` cookie with `X-EBC-CSRF: 1` header required on cookie-authenticated POSTs · OTP 6 digits, TTL 5 min, 5 verify attempts, 5 requests/phone/hour · opaque QR tokens replace legacy `/charge/<code>` URLs (stickers were never printed) · hotel periods anchored to Kigali midnight (legacy used UTC) and revenue share snapshotted per session (legacy read the current value) · hotel managers see masked customer phones · tariff VAT-inclusive (confirm with accountant) · customer coordinates are used for the query and never stored · vehicles, estimated availability and reservations deferred · Airtel only via IntouchPay (NexPay cannot collect it) · Kinyarwanda/French text is a draft needing native review; legal text is a draft needing counsel review.

## Review Focus

1. Geolocation denied/unavailable/out-of-range (`lat=91`, huge radius): map falls back to a default centre with search; API answers 400, never 500. → Task 8, Task 22.
2. Phone variants (`0788123456`, `788123456`, `+250 788 123 456`, Airtel `072…`, foreign numbers): normalised once; Airtel/foreign refused clearly for NexPay. → Tasks 5, 10.
3. Webhook anomalies (duplicate, replay, late `EXPIRED` after `SUCCESSFUL`, bad signature, stale timestamp, unknown reference): wallet credited exactly once, never debited by a stray event. → Tasks 9, 10.
4. Meter anomalies (counter lower than start after reboot, duplicate sample, charger silent mid-session, replayed StopTransaction): energy never negative, no double billing, unresolved session surfaced. → Tasks 12, 15.
5. Concurrency (double-tap Start, two customers on one connector, one wallet in two sessions): exactly one session, never overspend. → Tasks 6, 14.

## File Structure

```
legacy/                      Python app moved unchanged (app, tests, scripts, Docker files, README)
backend/
  cmd/api, cmd/migrate, cmd/seed, cmd/ocpp-sim, cmd/fake-nexpay
  migrations/                goose SQL (+ one Go migration for spatial index)
  seeds/dove.json
  api/openapi.yaml
  internal/
    config, clock, httpx, server, db (+dbtest), money, phone
    identity     OTP, tokens, RBAC, staff login
    wallet       ledger, holds, PIN
    tariff       versions + Resolve; partners (agreements)
    stations     orgs, stations, chargers, connectors, EffectiveStatus, discovery
    geo          Repo (postgis | earthdistance)
    qr           tokens + sticker PNG
    payments     Service, Provider, nexpay/, intouchpay/, simulator/
    ocpp         Gateway (ocpp-go 1.6), registry, heartbeat monitor
    sessions     state machine, authorization, metering, reconciliation
    receipts, realtime, admin, partner, audit
  e2e/
web/
  src/{app,lib,i18n,legal,features/{customer,admin,partner},components,styles}
  e2e/
deploy/                      compose (PostGIS image), nginx, backups
scripts/                     dev-db.sh, dev.sh, check-docs.sh
docs/                        00–06 reports, parity-with-main.md, ui-checklist.md, safety-policy.md, security.md,
                             commissioning-dove.md, user-guide.md, admin-guide.md, backup-recovery.md
```

---

### Task 1: Restructure repo and write the parity checklist

**Files:**
- Move (`git mv`) into `legacy/`: `app`, `tests`, `scripts`, `conftest.py`, `requirements.txt`, `Dockerfile`, `docker-entrypoint.sh`, `docker-compose.yml`, `.env.example`, `.dockerignore`, `README.md`. `firmware/` and `docs/` stay.
- Modify: `.gitignore` (add `.env.local`, `.pgdata/`, `.dev/`, `*.pem`, `backend/bin/`, `web/node_modules/`, `web/dist/`)
- Create: `docs/parity-with-main.md`

**Interfaces:**
- Produces: `docs/parity-with-main.md` — table `| ID | main behavior | target (task / test name) | status |`, all status `todo`. Later tasks flip rows to `done` when their named test passes.

- [ ] **Step 1:** Create the table with rows P1–P17: P1 QR→charge flow (deliberate change: opaque tokens) · P2 min top-up 5000 · P3 PIN 4-digit bcrypt, 3 wrong = locked (423), top-up unlocks · P4 append-only ledger, sum = balance, never negative · P5 exactly-once top-up credit (callback racing confirm) · P6 price/buy/host-fee/VAT locked per session · P7 meter tick floors to whole RWF, final settlement rounds, auto-stop at balance ≤ 100 / cable unplugged / fault / charger offline · P8 hotel dashboard: summary today/week/month/year, chargers, sessions, formula `utility=round(kWh·buy·(1+vat))`, `share=round(cost·share%)`, `host fee per session`, `total=sum`, sell price never shown · P9 ops console: fleet, charger health, active sessions, property+manager registration, add charger + edit protocol, guest wallet lookup + manual adjustment · P10 OCPP 1.6J + Heartbeat 30 s · P11 simulator · P12 QR sticker generator · P13 production safety check (secret, ops admin password, provider credentials) · P14 IntouchPay MoMo/Airtel + callback `?key=` secret · P15 manager/admin email+password login (bcrypt) · P16 ESP32 firmware untouched · P17 PostgreSQL deploy + runbook.
- [ ] **Step 2:** `git mv` the listed paths, update `.gitignore`.
- [ ] **Step 3: Verify.** `git status --short | grep -v '^R'` shows only `.gitignore` and the new doc; then in a venv outside the repo: `cd legacy && python -m pytest -q`. Expected: `153 passed` (if the Python 3.14 install fails, write the failure in the parity doc and continue).
- [ ] **Step 4: Commit** `chore: move Python app to legacy/ and add parity checklist`.

### Task 2: Phase 0 reports

**Files:** Create `docs/00-repository-investigation.md`, `01-nexpay-integration-report.md`, `02-hardware-compatibility-report.md`, `03-rwanda-regulatory-report.md`, `04-architecture.md`, `05-database-architecture.md`, `06-roadmap.md`, `scripts/check-docs.sh`.

**Interfaces:** Produces the reference docs later tasks cite. Each report ends with `## Unknowns and risks`.

- [ ] **Step 1: Write `scripts/check-docs.sh`** — fails if any `docs/0[0-6]-*.md` is missing, lacks `## Unknowns and risks`, or contains `TBD`/`TODO`.
- [ ] **Step 2: Run it** — Expected: FAIL (files missing).
- [ ] **Step 3: Write the reports.** 00 = the spec's "What exists today" plus main's module map. 01 = NexPay facts exactly as in Global Constraints plus endpoints `POST /api/v1/payments` (body `{amount,phone,reference,description≤160,callback_url?}`, 201 `PENDING`), `GET /api/v1/payments/{id}`, `GET /api/v1/webhook-public-key`, webhook rules (raw body, ±300 s, Ed25519 over `timestamp.body`, `id` equals `X-NexPay-Event-Id`, dedupe by event id), status never moves backwards, 24 h late-approval, reconciler 5 min, what Ijwi does not have (Airtel, wallet ledger) and how Enebula differs. 02 = WeGood facts from `docs/MANUFACTURER_INTEGRATION.md`, the 22 kW-vs-7 kW discrepancy, a list of every unverified hardware claim, the manufacturer-adapter isolation rule, and the commissioning questionnaire. 03 = researched with WebSearch: Law N° 058/2021 (personal data), NCSA, RURA/REG tariffs and licensing for EV charging, RRA VAT/e-invoicing for receipts; cite a URL per claim, mark anything unconfirmed `unverified`. 04–06 = architecture (module map above), schema tables (Task 4 list), and the phased roadmap with this stretch marked.
- [ ] **Step 4: Run it** — Expected: PASS.
- [ ] **Step 5: Commit** `docs: Phase 0 reports`.

### Task 3: Backend skeleton — config, logging, envelope, health

**Files:** Create `backend/go.mod` (module `github.com/enebula/charge`), `backend/cmd/api/main.go`, `backend/internal/{config,clock,httpx,server}/*.go` + tests.

**Interfaces:**
- Produces:
```go
// config
type Config struct {
  Env, HTTPAddr, OCPPAddr, PublicBaseURL, DatabaseURL, RedisURL, JWTSecret string
  CORSOrigins []string
  MinTopupRWF, LowBalanceStopRWF int64
  OfflineAfter, HeartbeatInterval, InterruptedGrace time.Duration
  OpsAdminEmail, OpsAdminPassword string
  AllowSimulatedChargers, OTPDevEcho, OCPPAllowInsecure bool
  PaymentDefault string // "nexpay" | "simulator"
  NexPay struct{ BaseURL, KeyID, PrivateKey, WebhookKey string }
  IntouchPay struct{ Username, AccountNo, PartnerPassword, BaseURL, CallbackURL, CallbackSecret string }
}
func Load(getenv func(string) string) (Config, error)   // env name = UPPER_SNAKE of the field path
func (c Config) ProductionProblems() []string
// clock
type Clock interface{ Now() time.Time }; var Real Clock; type Fake struct{...}; func (f *Fake) Set(t time.Time); func (f *Fake) Advance(d time.Duration)
// httpx
func OK(c fiber.Ctx, data any, meta ...any) error
func Fail(c fiber.Ctx, status int, code, message string) error
type Page struct{ Limit, Offset int }; func ParsePage(c fiber.Ctx) (Page, error)
// server
type Deps struct{ Cfg config.Config; Pool *pgxpool.Pool; Redis *redis.Client; Clock clock.Clock }
func New(d Deps) *fiber.App
```

- [ ] **Step 1: Failing tests:** `TestLoad_Defaults` (defaults from Global Constraints) · `TestProductionProblems` table: default `JWTSecret` → problem; empty `OpsAdminPassword` → problem; `PaymentDefault=nexpay` without `NexPay.KeyID`/`PrivateKey` → problem; `AllowSimulatedChargers`, `OTPDevEcho`, `OCPPAllowInsecure` true in production → problem; `PaymentDefault=simulator` in production → problem; development → none · `TestErrorEnvelope` (`Fail` body shape incl. `request_id`) · `TestHealth` (`GET /api/v1/health` → `{"data":{"status":"ok","db":true,"redis":true}}`; 503 and `db:false` when pool is down) · `TestParsePage_BoundsAndDefaults` · `TestRateLimit_429` (limiter middleware keyed on IP in Redis; miniredis) · `TestCORS_OnlyConfiguredOrigins` · `TestSecurityHeaders`.
- [ ] **Step 2: Run** `cd backend && go test ./internal/... ` — Expected: FAIL (undefined).
- [ ] **Step 3: Implement** the interfaces; zerolog JSON logs with request id, never logging headers/bodies; recover middleware returns the error envelope.
- [ ] **Step 4: Run** — Expected: PASS. Flip P13 in the parity doc.
- [ ] **Step 5: Commit** `feat(backend): skeleton with config, envelope and health`.

### Task 4: Private dev database, migrations, core schema

**Files:** Create `scripts/dev-db.sh`, `backend/cmd/migrate/main.go`, `backend/internal/db/{db.go,dbtest/dbtest.go}`, `backend/migrations/0001_core.sql`, `0002_spatial.go`, `backend/internal/db/schema_test.go`.

**Interfaces:**
- Produces: `db.Open(ctx, url string) (*pgxpool.Pool, error)`; `db.WithTx(ctx, pool, func(pgx.Tx) error) error`; `db.Querier` (interface of `Query`, `QueryRow`, `Exec`, satisfied by `*pgxpool.Pool` and `pgx.Tx`); `dbtest.New(t *testing.T) *pgxpool.Pool` (fresh database cloned from a migrated template; fails with setup instructions if `ENEBULA_TEST_ADMIN_URL` is unset); `cmd/migrate up|down|status`.
- `scripts/dev-db.sh start|stop|status|reset`: `initdb` a cluster in `.pgdata/` with `/usr/lib/postgresql/18/bin`, port `${ENEBULA_PG_PORT:-5436}`, listen on localhost, random password written to `.env.local` as `DATABASE_URL` and `ENEBULA_TEST_ADMIN_URL`; `stop` uses `pg_ctl -D .pgdata`, never touches the system cluster.
- Tables (all UUID v7 keys except ledger/events which use `bigint identity`): `users, customer_profiles, refresh_tokens, otp_codes, organizations, organization_members, stations, station_photos, chargers, charger_credentials, charger_connections, charger_events, charger_meter_values, connectors, qr_tokens, tariffs, tariff_versions, partner_agreements, wallets, wallet_ledger_entries, wallet_holds, payments, payment_attempts, payment_webhooks, charging_sessions, charging_authorizations, receipts, receipt_counters, notifications, audit_logs, maintenance_records`. `charging_sessions` carries `user_id, connector_id, state, ocpp_tx_id, meter_start_wh, energy_wh, cost_rwf, unbilled_rwf, tariff_snapshot jsonb, stop_reason, started_at, stopped_at`; `chargers` carries `protocol, is_simulated, rated_kw, enabled`; `stations` and `connectors` carry `enabled`.

- [ ] **Step 1: Failing tests** in `schema_test.go`: `TestMigrationsUpAndDown` · `TestLedgerIsImmutable` (UPDATE/DELETE on `wallet_ledger_entries` raises) · `TestNegativeBalanceRejected` (`CHECK balance >= 0`) · `TestOneActiveSessionPerConnector` (partial unique index on `charging_sessions(connector_id)` where state not in `completed`,`failed`) · `TestPaymentReferenceAndIdempotencyKeyUnique` · `TestLedgerIdempotencyKeyUnique` · `TestStationCoordinatesChecked` (`lat` −90..90, `lng` −180..180) · `TestSpatialIndexExists` · `TestChargerFlagsSimulated` (`chargers.is_simulated boolean not null`).
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement** `0001_core.sql` (foreign keys, uniques, checks, indexes; stations carry plain `lat`,`lng` columns; `payments.status` check in `pending,successful,failed,cancelled,expired,reversed,refunded`; sessions `state` check = the 12 states of Task 14; `ocpp_transaction_seq`) and `0002_spatial.go` (goose Go migration: if `postgis` is in `pg_available_extensions`, `CREATE EXTENSION` and add `geog geography(Point,4326)` generated from lat/lng + GiST index; otherwise `CREATE EXTENSION cube, earthdistance` and a GiST index on `ll_to_earth(lat,lng)`).
- [ ] **Step 4:** `scripts/dev-db.sh start && cd backend && go run ./cmd/migrate up && go test ./internal/db/...` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(db): private dev database, core schema and migrations`.

### Task 5: Identity, OTP, tokens, RBAC

**Files:** Create `backend/internal/phone/phone.go`, `backend/internal/identity/{service.go,tokens.go,rbac.go,handlers.go,sms.go}` + tests.

**Interfaces:**
- Produces:
```go
// phone
func Normalize(raw string) (e164 string, err error)   // default region RW
func ForNexPay(e164 string) string                     // "2507XXXXXXXX"
func Network(e164 string) string                       // "mtn" | "airtel" | ""
// identity
type Role string // super_admin enebula_admin operations_manager station_manager partner_admin partner_staff customer support_agent
type Principal struct{ UserID uuid.UUID; Role Role; OrgID *uuid.UUID }
type Permission string // stations:write chargers:read chargers:control tariffs:write customers:read wallet:adjust finance:read orgs:write audit:read partner:read sessions:start sessions:read_own
func Can(r Role, p Permission) bool
func Require(p Permission) fiber.Handler               // 401 missing/expired token, 403 lacking permission
func PrincipalFrom(c fiber.Ctx) (Principal, bool)
func (s *Service) RequestOTP(ctx context.Context, phone, ip string) error
func (s *Service) VerifyOTP(ctx context.Context, phone, code string) (TokenPair, error)
func (s *Service) Refresh(ctx context.Context, refreshToken string) (TokenPair, error)
func (s *Service) StaffLogin(ctx context.Context, email, password string) (TokenPair, error)
func (s *Service) Logout(ctx context.Context, refreshToken string) error
type Sender interface{ Send(ctx context.Context, e164, text string) error }   // LogSender for dev only
type TokenPair struct{ AccessToken, RefreshToken string; ExpiresIn int }       // web: RefreshToken is set as the cookie and omitted from the body
```
- Endpoints: `POST /api/v1/auth/otp/request`, `/auth/otp/verify`, `/auth/refresh` (cookie), `/auth/logout`, `/auth/staff/login`, `GET /api/v1/auth/me`.

- [ ] **Step 1: Failing tests:** `TestPhoneNormalize` (`0788123456`, `788123456`, `+250 788 123 456`, `250788123456` → `+250788123456`; `0721234567` → network `airtel`; `+254712345678` accepted but network `""`; `12345` → error) · `TestRequestOTP_RateLimited` (6th request in an hour → 429) · `TestVerifyOTP_LocksAfter5WrongCodes` · `TestVerifyOTP_CreatesCustomerAndWallet` · `TestRefresh_RotatesAndDetectsReuse` (reuse of a rotated token revokes the family) · `TestRefreshCookie_HttpOnlySameSiteStrict` · `TestRefresh_WithoutCsrfHeaderRejected` (403) · `TestAccessTokenExpiredRejected` (clock fake, 15 min) · `TestRBACMatrix` (8 roles × every permission against an expected table in the test) · `TestCustomerCannotCallChargerControl` (403) · `TestStaffLogin_BcryptCost12` · `TestOpsAdminBootstrap` (env credentials create/refresh a `super_admin`; empty password disables) · `TestLogSenderRefusedInProduction`.
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement.** Access JWT HS256 15 min; refresh opaque 32 random bytes stored as SHA-256, 30 days, rotated per use; OTP stored hashed; staff passwords bcrypt cost 12. Wallet row created with the customer (Task 6 table).
- [ ] **Step 4: Run** — Expected: PASS. Flip P15 in the parity doc.
- [ ] **Step 5: Commit** `feat(identity): OTP login, token rotation and RBAC`.

### Task 6: Wallet ledger, holds, PIN

**Files:** Create `backend/internal/money/money.go`, `backend/internal/wallet/{service.go,pin.go,handlers.go}` + tests.

**Interfaces:**
- Produces:
```go
// money
func CostFloorRWF(energyWh, pricePerKWh int64) int64      // floor(energyWh*price/1000)
func CostRoundRWF(energyWh, pricePerKWh int64) int64      // round half up
// wallet (all take the caller's pgx.Tx so callers compose atomically; key = idempotency key)
type Ref struct{ PaymentID, SessionID *uuid.UUID; Note string }
type Entry struct{ ID int64; WalletID uuid.UUID; Type string; Amount, BalanceAfter int64; Key string; CreatedAt time.Time }
type Hold struct{ ID, WalletID, SessionID uuid.UUID; Amount, Consumed int64 }   // remaining = Amount − Consumed
type Balance struct{ Total, Held, Available int64 }                              // Available = Total − Σ hold remaining
func (s *Service) Deposit(ctx context.Context, tx pgx.Tx, walletID uuid.UUID, amount int64, key string, ref Ref) (Entry, error)
func (s *Service) Deduct(ctx, tx, walletID, amount int64, key string, ref Ref) (Entry, error)             // ErrInsufficientFunds
func (s *Service) Refund(ctx, tx, walletID, amount int64, key string, ref Ref) (Entry, error)
func (s *Service) Adjust(ctx, tx, walletID, signed int64, key string, ref Ref) (Entry, error)
func (s *Service) Reverse(ctx, tx, entryID int64, key string) (Entry, error)                              // mirror entry
func (s *Service) PlaceHold(ctx, tx, walletID, amount int64, sessionID uuid.UUID, key string) (Hold, error)
func (s *Service) DeductAgainstHold(ctx, tx, holdID uuid.UUID, amount int64, key string) (taken int64, Entry, error) // never exceeds hold remaining
func (s *Service) ReleaseHold(ctx, tx, holdID uuid.UUID) error
func (s *Service) Balance(ctx, walletID) (Balance, error)
func (s *Service) Verify(ctx, walletID) error                  // ledger sum == balance
func (s *Service) SetPIN(ctx, userID, pin string) error       // ^\d{4}$, bcrypt
func (s *Service) VerifyPIN(ctx, userID, pin string) (attemptsLeft int, err error) // ErrPinLocked after 3 wrong
func (s *Service) UnlockPIN(ctx, tx, userID) error
```
- Endpoints (customer): `GET /api/v1/wallet`, `GET /api/v1/wallet/ledger`, `POST /api/v1/wallet/pin`, `POST /api/v1/wallet/pin/verify` (423 when locked).

- [ ] **Step 1: Failing tests:** `TestCost` (350/kWh: 1234 Wh → floor 431, round 432) · `TestDeposit_PositiveOnly` · `TestDeduct_InsufficientFunds` · `TestIdempotentEntry_SameKeyReturnsSameEntry` (second call writes nothing) · `TestLedgerSumEqualsBalance` (random ops, then `Verify`) · `TestConcurrentDeductions_NeverNegative` (50 goroutines on 1,000 RWF) · `TestHold_ReducesAvailable` · `TestDeductAgainstHold_CappedAtRemaining` · `TestReverse_MirrorEntry` · `TestPinMustBeFourDigits` · `TestPinLockout` (3 wrong → locked; correct PIN still refused; `UnlockPIN` clears) · `TestWalletEndpoints_OwnerOnly`.
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement** with `SELECT … FOR UPDATE` on the wallet row; entry types `deposit,charge,refund,reversal,adjustment`; balance column updated in the same tx as the entry.
- [ ] **Step 4: Run** — Expected: PASS. Flip P2, P3, P4.
- [ ] **Step 5: Commit** `feat(wallet): immutable ledger, holds and PIN`.

### Task 7: Organizations, stations, chargers, connectors, tariffs, seed

**Files:** Create `backend/internal/stations/{service.go,handlers.go,types.go}`, `backend/internal/tariff/{resolve.go,handlers.go}`, `backend/cmd/seed/main.go`, `backend/seeds/dove.json` + tests.

**Interfaces:**
- Consumes: `identity.Require`, `httpx`.
- Produces:
```go
type ConnectorType string // GBT_AC GBT_DC CCS2 TYPE2 CHADEMO
// tariff
type Snapshot struct{
  VersionID uuid.UUID; SellPerKWh, BuyPerKWh, HostFeePerSession int64
  VATBps, RevenueShareBps int32; TaxInclusive bool; MaxSessionMinutes int32; MaxSessionWh int64 }
func Resolve(ctx context.Context, q Querier, connectorID uuid.UUID, at time.Time) (Snapshot, error)
```
  `Resolve` precedence: connector > station > organization; among versions of that scope the latest `valid_from <= at < valid_to`; buy price/host fee/revenue share come from the active `partner_agreements` row.
- Endpoints `/api/v1/admin/{organizations,stations,chargers,connectors,tariffs}` (list/create/update/disable); `POST /admin/chargers` returns the generated OCPP password **once** (stored bcrypt in `charger_credentials`). Partners reach only their own org via `/api/v1/partner/*` filters.

- [ ] **Step 1: Failing tests:** `TestStationCreate_ValidatesCoordinates` · `TestPartnerSeesOnlyOwnStations` · `TestChargerPasswordShownOnce` · `TestTariffResolve_PrecedenceConnectorOverStationOverOrg` · `TestTariffResolve_FutureVersionNotUsed` · `TestTariffSnapshotIsValueCopy` (later tariff edits do not change a captured snapshot) · `TestSeed_Idempotent` (two runs → same rows) · `TestSeed_RefusesMissingCoordinates`.
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement.** `seeds/dove.json`: org "Dove Hotel", station "Dove Hotel Kigali" with Kigali city-centre coordinates `-1.9441, 30.0619` and a `"coordinates_are_placeholder": true` field the seed prints as a warning; chargers `DOVE-01`, `DOVE-02` (`protocol: ocpp1.6`, `is_simulated: true`, `rated_kw: 7`, one `GBT_AC` connector each); default tariff and agreement from Global Constraints. The seed prints generated charger passwords once and writes them to `.env.local` as `DOVE_01_OCPP_PASSWORD`, `DOVE_02_OCPP_PASSWORD`.
- [ ] **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(stations): organizations, stations, chargers, tariffs and Dove seed`.

### Task 8: Discovery search, effective status, QR tokens

**Files:** Create `backend/internal/geo/{repo.go,postgis.go,earthdistance.go}`, `backend/internal/stations/{status.go,discovery.go}`, `backend/internal/qr/{qr.go,handlers.go,sticker.go}` + tests.

**Interfaces:**
- Produces:
```go
// geo
type NearbyQuery struct{ Lat, Lng, RadiusKm float64; Limit, Offset int }
type Hit struct{ StationID uuid.UUID; DistanceM float64 }
type Repo interface{ Nearby(ctx context.Context, q NearbyQuery) ([]Hit, error) }
func Detect(ctx context.Context, pool *pgxpool.Pool) Repo   // PostGIS if the extension exists, else earthdistance
// stations
type ConnectorStatus string // available occupied reserved preparing charging finishing offline faulted unavailable
type ConnectorState struct{ OCPPStatus string; Enabled, MaintenanceOpen bool }   // OCPPStatus = last StatusNotification, "" if none
type ChargerState struct{ Connected bool; LastSeen time.Time }
func EffectiveStatus(c ConnectorState, ch ChargerState, now time.Time, offlineAfter time.Duration) ConnectorStatus
// qr
type Kind string // station | connector
type Target struct{ Kind Kind; ID uuid.UUID }
func (s *Service) Issue(ctx, kind Kind, targetID uuid.UUID) (token string, err error)    // 32 random bytes base64url, stored SHA-256
func (s *Service) Resolve(ctx, token string) (Target, error)                              // ErrNotFound for unknown AND revoked
func (s *Service) Regenerate(ctx, kind Kind, targetID uuid.UUID) (string, error)          // revokes previous
func QRURL(publicBase, token string) string                                               // PublicBase + "/c/" + token
```
- Endpoints: `GET /api/v1/stations?lat&lng&radius_km&connector_type&min_kw&max_price&available_now&q&limit&offset` (public), `GET /api/v1/stations/:id`, `GET /api/v1/qr/:token` (60/min/IP, `QR_RESOLVE_PER_MINUTE`), `GET /api/v1/admin/connectors/:id/qr.png`, `POST /api/v1/admin/{stations,connectors}/:id/qr/regenerate` (audited).

- [ ] **Step 1: Failing tests:** `TestNearby_OrdersByDistance` · `TestNearby_RadiusFilter` · `TestDistance_OneDegreeAtEquator` (≈111.19 km ±0.5 %) · `TestNearby_InvalidCoordinates400` (`lat=91`, `radius_km=500`) · `TestNearby_NoLocation_AlphabeticalWithoutDistance` · `TestEffectiveStatus` table (charger not connected → `offline`; last seen 91 s ago → `offline`; connected + OCPP `Available` → `available`; `Preparing`/`Charging`/`Finishing` map through; `Faulted` → `faulted`; station disabled or open maintenance → `unavailable`; unknown OCPP status string → `unavailable`; **never `available` unless verified**) · `TestAvailableNowFilter_ExcludesUnverified` · `TestQR_UnknownAndRevokedIdentical` (same status and body) · `TestQR_RegenerateRevokesOld` · `TestQR_TokenContainsNoUUID` (43 chars, not a UUID substring) · `TestQR_ResolveRateLimited` · `TestQRURL` · `TestSticker_IsPNG`.
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement** both `geo.Repo` implementations; the PostGIS one is exercised only when the extension exists (`t.Skip("postgis not installed")` with a visible message, not a pass).
- [ ] **Step 4: Run** — Expected: PASS. Flip P12.
- [ ] **Step 5: Commit** `feat(stations): discovery search, verified status and QR tokens`.

### Task 9: NexPay client and fake gateway

**Files:** Create `backend/internal/payments/nexpay/{client.go,sign.go,webhook.go,errors.go}`, `backend/internal/payments/nexpay/nexpaytest/server.go`, `backend/cmd/fake-nexpay/main.go` + tests.

**Interfaces:**
- Produces:
```go
type Config struct{ BaseURL, KeyID, PrivateKey, WebhookKey string }
func NewClient(cfg Config, h *http.Client, clk clock.Clock) (*Client, error)   // ErrConfig; PrivateKey = path or PEM (\n escapes allowed)
func SigningString(method, target, timestamp, nonce, idemKey string, body []byte) string
func Sign(priv ed25519.PrivateKey, message string) string                       // base64
type CreatePaymentInput struct{ AmountRWF int64; Phone, Reference, Description, CallbackURL, IdempotencyKey string }
type Transaction struct{ ID, Reference, Status, FailureCode string; Amount int64 }
func (c *Client) CreatePayment(ctx context.Context, in CreatePaymentInput) (Transaction, error)
func (c *Client) GetPayment(ctx context.Context, id string) (Transaction, error)
func (c *Client) VerifyWebhook(ctx context.Context, timestamp, signature string, raw []byte) bool
type Error struct{ Status int; Code, Message, RequestID string }; func (e Error) Ambiguous() bool // status 0, 429, >=500
```
- Fake: `nexpaytest.New(t) *Server` (httptest) verifying signatures, idempotency, sandbox outcomes, `Settle(txID, status)`, `SignedWebhook(eventType string, tx Transaction) (http.Header, []byte)`; `cmd/fake-nexpay` serves the same on `:8099` for dev and prints its public key.

- [ ] **Step 1: Failing tests:** `TestSignerReproducesPublishedVector` and `TestWebhookVector` (constants copied read-only from `../ijwi/backend/tests/test_nexpay.py` lines 42–62: seed, public key, target `/api/v1/payments?expand=fees`, timestamp `1764460800`, nonce, key `order-10001`, body, body hash, signatures) · `TestRetries_ResignedSameIdempotencyKey` (3 attempts, new nonce each) · `TestNo4xxRetry` (400/401/422 once) · `TestNetworkError_IsAmbiguous` · `TestPrivateKeyNeverInErrorsOrLogs` · `TestPostWithoutIdempotencyKeyRejected` · `TestVerifyWebhook_StaleTimestamp` · `TestVerifyWebhook_RefetchesKeyOnce` · `TestSandboxNumbers` (all five outcomes through the fake).
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement.** Serialise the JSON body once (compact), hash and send those bytes; sign the target exactly as on the request line; honour `Retry-After` (capped 4 s).
- [ ] **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(payments): NexPay signed client and fake gateway`.

### Task 10: Payments service, webhook, reconciler

**Files:** Create `backend/internal/payments/{service.go,provider.go,nexpay_adapter.go,reconcile.go,handlers.go}` + tests.

**Interfaces:**
- Consumes: Task 6 wallet, Task 9 client.
- Produces:
```go
type Status string // pending successful failed cancelled expired reversed refunded
type Channel string // mtn_momo | airtel_money
type Payment struct{ ID, UserID uuid.UUID; Reference, ProviderRef string; AmountRWF int64; Channel Channel; Status Status; CreatedAt time.Time }
type Provider interface {
  Name() string
  Collect(ctx context.Context, r CollectRequest) (CollectResult, error)         // {Reference, IdempotencyKey string; AmountRWF int64; Phone, Description string} → {ProviderRef string; Status Status}
  Status(ctx context.Context, providerRef, reference string) (Status, error)
}
type WebhookProvider interface{ Provider; ParseWebhook(h http.Header, q url.Values, raw []byte) (WebhookEvent, error) } // {EventID, Reference, ProviderRef string; Status Status}
func (s *Service) StartTopup(ctx context.Context, in StartTopupInput) (Payment, error) // {UserID uuid.UUID; AmountRWF int64; Channel Channel; Phone, IdempotencyKey string}
func (s *Service) ApplyStatus(ctx context.Context, reference string, next Status, source string) (Payment, error)
func (s *Service) HandleWebhook(ctx context.Context, provider string, h http.Header, q url.Values, raw []byte) (duplicate bool, err error)
func (s *Service) Reconcile(ctx context.Context) (checked int, err error)
```
- Rules: below `MinTopupRWF` → `ErrAmountTooLow`; reference `EBC-` + 10 base32 chars; the `pending` row and a `payment_attempts` row are committed **before** the provider call; `successful` may only move to `refunded`/`reversed`; `failed|cancelled|expired` may become `successful` within 24 h (late approval) and then credit; the wallet is credited on the first transition to `successful` with key `payment:<id>:credit`, in the same tx, and `UnlockPIN` runs; a payment with no provider answer after 30 min and no webhook becomes `expired` (no credit); webhook event id claimed in `payment_webhooks`, must equal `X-NexPay-Event-Id`; reconciler re-reads `pending` older than 60 s and `failed|expired|cancelled` newer than 24 h.
- Endpoints: `POST /api/v1/payments/topups` `{amount, channel, phone}` (+ `Idempotency-Key` header), `GET /api/v1/payments/:id` (owner only; re-reads the provider at most every 20 s while pending), `POST /api/v1/webhooks/nexpay`, `POST /api/v1/webhooks/intouchpay`.

- [ ] **Step 1: Failing tests:** `TestStartTopup_BelowMinimum` · `TestStartTopup_PendingRowCommittedBeforeProviderCall` · `TestPendingNeverCreditsWallet` · `TestApplyStatus_CreditsOnce_UnderRace` (100 goroutines → one deposit) · `TestApplyStatus_SuccessfulNeverBecomesFailed` · `TestApplyStatus_LateSuccessAfterExpiredCredits` · `TestWebhook_DuplicateAckedNotReapplied` · `TestWebhook_BadSignature401` · `TestWebhook_StaleTimestamp401` · `TestWebhook_EventIdHeaderMismatch400` · `TestWebhook_UnknownReferenceAckedNoEffect` · `TestReconcile_RecoversMissedWebhook` · `TestTopupUnlocksPIN` · `TestMTNChannelRejectsAirtelAndForeignNumbers` (422 `invalid_phone`) · `TestAirtelWithoutIntouchPayIs422ChannelUnavailable` · `TestPaymentOwnerOnly` · `TestFrontendCannotMarkPaid` (no endpoint accepts a client-supplied status).
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement** the service and the NexPay adapter (maps `SUCCESSFUL, FAILED, CANCELLED, EXPIRED, REFUNDED, REVERSED, PENDING`); background reconciler runs every 5 min via the worker started in `cmd/api`.
- [ ] **Step 4: Run** — Expected: PASS. Flip P5.
- [ ] **Step 5: Commit** `feat(payments): top-ups, verified webhooks and reconciler`.

### Task 11: IntouchPay and simulator providers

**Files:** Create `backend/internal/payments/intouchpay/{provider.go,provider_test.go}`, `backend/internal/payments/simulator/provider.go`; read `legacy/app/services/intouchpay.py` and `docs/INTOUCHPAY_INTEGRATION.md` first.

**Interfaces:** Consumes `payments.Provider`/`WebhookProvider` (Task 10). Produces `intouchpay.New(cfg config.IntouchPay, h *http.Client) *Provider` (MoMo + Airtel, callback checked with `?key=` secret in constant time) and `simulator.New(delay time.Duration) *Provider` (dev only; refused in production by `ProductionProblems`).

- [ ] **Step 1: Failing tests:** port every case in `legacy/tests/test_intouchpay.py` as a Go test against an `httptest` mock (name them `TestIntouchPay_<legacy case>`), plus `TestCallback_WrongKeyRejected`, `TestSimulator_SucceedsAfterDelay`.
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement** to the same request/response mapping as the legacy adapter; payments service picks the provider per channel (`mtn_momo` → `PaymentDefault`, `airtel_money` → intouchpay when configured).
- [ ] **Step 4: Run** — Expected: PASS. Flip P14.
- [ ] **Step 5: Commit** `feat(payments): IntouchPay and simulator providers`.

### Task 12: OCPP 1.6J gateway

**Files:** Create `backend/internal/ocpp/{gateway.go,handlers.go,registry.go,monitor.go,commands.go,sink.go}` + tests; wire into `cmd/api`.

**Interfaces:**
- Produces:
```go
func New(d Deps) *Gateway                       // Deps{Pool, Cfg, Clock, Sink SessionSink}
func (g *Gateway) Start(ctx context.Context) error   // listens Cfg.OCPPAddr, path /ocpp/{chargerIdentity}, subprotocol ocpp1.6, HTTP Basic auth
func (g *Gateway) RemoteStart(ctx context.Context, chargerID uuid.UUID, connectorNo int, idTag string) error
func (g *Gateway) RemoteStop(ctx context.Context, chargerID uuid.UUID, ocppTxID int) error
func (g *Gateway) ChangeAvailability(ctx context.Context, chargerID uuid.UUID, connectorNo int, available bool) error
func (g *Gateway) Reset(ctx context.Context, chargerID uuid.UUID, hard bool) error
var ErrRejected, ErrTimeout, ErrOffline error
type SessionSink interface {
  OnConnected(ctx context.Context, chargerID uuid.UUID) error
  OnDisconnected(ctx context.Context, chargerID uuid.UUID) error
  OnStatus(ctx context.Context, chargerID uuid.UUID, connectorNo int, status, errCode string, at time.Time) error
  OnTransactionStarted(ctx context.Context, s StartTx) (ocppTxID int, err error)   // StartTx{ChargerID uuid.UUID; ConnectorNo int; IDTag string; MeterStartWh int64; At time.Time}
  OnMeter(ctx context.Context, m MeterSample) error                                // MeterSample{ChargerID uuid.UUID; ConnectorNo, OCPPTxID int; EnergyWh, PowerW int64; At time.Time}
  OnTransactionStopped(ctx context.Context, s StopTx) error                         // StopTx{ChargerID uuid.UUID; OCPPTxID int; MeterStopWh int64; Reason string; At time.Time}
}
```
- Rules: only registered chargers with the right password connect (401 + `charger_events` audit row otherwise); `BootNotification` → Accepted, interval `30`; `Authorize` accepts only an unexpired `charging_authorizations.id_tag` for that charger; transaction ids come from `ocpp_transaction_seq`; every inbound/outbound call is stored in `charger_events` with the `simulated` flag; production requires TLS at Nginx (`OCPPAllowInsecure=false` refuses non-loopback plain connections).

- [ ] **Step 1: Failing tests** (using the `ocpp-go` charge-point client in-process): `TestBoot_AcceptedInterval30` · `TestUnregisteredCharger401` · `TestWrongPassword401` · `TestStatusNotificationPersisted` · `TestAuthorize_UnknownIdTagInvalid` · `TestStartTransaction_DuplicateReturnsSameTxID` · `TestMeterValues_PersistedAndDeduplicated` (kWh unit converted to Wh) · `TestRemoteStart_Accepted_Rejected_Timeout` · `TestRemoteStart_ChargerOffline` · `TestHeartbeatMonitor_Offline90s` (fake clock) · `TestSecondConnectionReplacesFirst` · `TestMalformedMessageDoesNotCrash` · `TestSimulatedChargerRefusedWhenNotAllowed`.
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement** over `ocpp-go`'s 1.6 CSMS; keep a `Handler` seam per OCPP version so 2.0.1 can be added later; connection state in Redis (`charger:<id>:online`, TTL = `OfflineAfter`) mirrored to `charger_connections`.
- [ ] **Step 4: Run** — Expected: PASS. Flip P10.
- [ ] **Step 5: Commit** `feat(ocpp): 1.6J gateway with command correlation and heartbeat monitor`.

### Task 13: OCPP charger simulator

**Files:** Create `backend/cmd/ocpp-sim/{main.go,sim.go,sim_test.go}`.

**Interfaces:** Produces `sim.New(cfg SimConfig) *Sim` with `Run(ctx) error`; flags `--url --id --password-env --connectors --power-kw --meter-start-wh --meter-interval --scenario normal|fault|drop`. Boots with vendor `EnebulaSim`, firmware `sim-<version>`; replies Accepted to RemoteStart/Stop; sends `StartTransaction`, `MeterValues` (`Energy.Active.Import.Register` in Wh, monotonic = power × elapsed), `StopTransaction`; `fault` raises `StatusNotification Faulted`; `drop` closes the socket and reconnects with backoff, replaying unsent messages.

- [ ] **Step 1: Failing tests:** `TestSim_BootsAndHeartbeats` · `TestSim_RemoteStartStartsTransactionAndMeters` (interval 100 ms) · `TestSim_RemoteStopSendsStopTransaction` · `TestSim_EnergyMonotonic` · `TestSim_FaultScenario` · `TestSim_DropReconnectsWithBackoff` · `TestSim_RecordsAreFlaggedSimulated` (run against the Task 12 gateway: events carry `simulated=true`).
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement** with the `ocpp-go` charge-point client.
- [ ] **Step 4: Run** — Expected: PASS. Flip P11.
- [ ] **Step 5: Commit** `feat(ocpp): charger simulator`.

### Task 14: Charging sessions — state machine and authorization

**Files:** Create `backend/internal/sessions/{state.go,authorize.go,service.go,handlers.go}` + tests.

**Interfaces:**
- Consumes: wallet (6), tariff (7), stations status + qr (8), gateway (12), `ReservationChecker` (noop implementation `NoReservations{}` this stretch).
- Produces:
```go
type State string // created payment_pending authorized start_requested starting charging stop_requested stopping completed failed interrupted reconciliation_pending
func CanTransition(from, to State) bool
var ErrInvalidTransition error
type Session struct{ ID, UserID, ConnectorID uuid.UUID; State State; OCPPTxID *int; EnergyWh, CostRWF, UnbilledRWF int64; StopReason string; Tariff tariff.Snapshot }
type AuthorizeInput struct{ UserID, ConnectorID uuid.UUID; QRToken, PIN, IdempotencyKey string }
type StopReason string // guest_request low_balance max_duration max_energy charger_fault admin lost_contact
func (s *Service) Authorize(ctx context.Context, in AuthorizeInput) (Session, error)   // {UserID, ConnectorID uuid.UUID; QRToken, PIN, IdempotencyKey string}
func (s *Service) Start(ctx context.Context, sessionID uuid.UUID) error                // RemoteStart; start_requested
func (s *Service) Stop(ctx context.Context, actor identity.Principal, sessionID uuid.UUID, reason StopReason) error
```
- Transition table (exactly): `created→{payment_pending,authorized,failed}` · `payment_pending→{authorized,failed}` · `authorized→{start_requested,failed}` · `start_requested→{starting,failed}` · `starting→{charging,failed}` · `charging→{stop_requested,interrupted,completed}` · `stop_requested→{stopping,charging,completed,interrupted}` · `stopping→{completed,interrupted}` · `interrupted→{charging,reconciliation_pending,completed}` · `reconciliation_pending→{completed,failed}` · `completed`, `failed` terminal.
- Authorization checks in order, each a typed error with API code: authenticated and not suspended · QR token valid and bound to this connector (`qr_mismatch`) · station registered and enabled · connector operational · connector `available` by `EffectiveStatus` · PIN valid · available wallet > `LowBalanceStopRWF` · no conflicting reservation · tariff resolves · charger online and no open maintenance record. Success writes a `charging_authorizations` row (16-hex `id_tag`, expires in 2 min, tariff snapshot JSON, hold amount = available balance) and a session in `authorized`.
- Endpoints: `POST /api/v1/charging/sessions` (`Idempotency-Key`), `POST /api/v1/charging/sessions/:id/stop`, `GET /api/v1/charging/sessions/:id`, `GET /api/v1/charging/sessions`.
- Session becomes `starting` only when the charger accepts RemoteStart and `charging` only on `OnTransactionStarted`; no `StartTransaction` within 60 s of Accepted → `failed` and hold released.

- [ ] **Step 1: Failing tests:** `TestTransitionTable` (all 12×12 pairs vs the table) · `TestAuthorize_Refusals` (one row per check above → expected code) · `TestAuthorize_IdempotentSameKeySameSession` · `TestAuthorize_ConcurrentSameConnector_ExactlyOne` (20 goroutines) · `TestAuthorize_OneWalletTwoConnectors_CannotOverspend` · `TestQRForOtherConnectorRejected` · `TestSessionNotChargingUntilStartTransaction` · `TestRemoteStartRejected_FailsAndReleasesHold` · `TestNoStartTransactionIn60s_Fails` · `TestCustomerCannotStopOthersSession` (404) · `TestTariffSnapshotFrozenAtAuthorization`.
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement.** Row-lock the connector (`SELECT … FOR UPDATE`) inside the authorization tx; the partial unique index (Task 4) is the final guard.
- [ ] **Step 4: Run** — Expected: PASS. Flip P1, P6.
- [ ] **Step 5: Commit** `feat(sessions): state machine and charging authorization`.

### Task 15: Metering, automatic stop, reconciliation

**Files:** Create `backend/internal/sessions/{sink.go,meter.go,watchdog.go,reconcile.go}`, `docs/safety-policy.md` + tests. `*Service` implements `ocpp.SessionSink`.

**Interfaces:** Consumes Task 12 sink types, wallet `DeductAgainstHold`, `money.CostFloorRWF/CostRoundRWF`. Produces `(*Service) OnMeter/OnTransactionStarted/OnTransactionStopped/OnDisconnected/OnConnected/OnStatus` and `(*Service) RunWatchdog(ctx)` (5 s tick) and `(*Service) ReconcileInterrupted(ctx)`; `ReceiptIssuer` interface `Issue(ctx, tx pgx.Tx, sessionID uuid.UUID) error` (implemented in Task 17; wired to a no-op issuer until then, and Task 17 replaces it).

- Rules: `energy = sampleWh − meter_start_wh`; a negative result is ignored and recorded as a `meter_anomaly` event; each tick bills `CostFloorRWF(energy)` with key `session:<id>:cost:<n>` (replays are no-ops); stop when hold remaining ≤ `LowBalanceStopRWF` (`low_balance`), `MaxSessionMinutes` (`max_duration`), `MaxSessionWh` (`max_energy`), connector `Faulted` (`charger_fault`); stop = RemoteStop, state `stop_requested`; rejected → back to `charging`; no answer after 3 tries 10 s apart → `interrupted` + alert; **completed only when `StopTransaction` arrives**; settlement = `CostRoundRWF(final energy)` minus billed, capped by hold remaining (any shortfall stored as `unbilled_rwf` + alert, wallet never negative); hold released; receipt issued in the same tx. Disconnect → `interrupted`; reconnect with queued `StopTransaction` → completed from its final meter; reconnect with connector `Available` and no transaction → completed from the last sample with `stop_reason=lost_contact`; still silent after `InterruptedGrace` → `reconciliation_pending` + alert. `docs/safety-policy.md` documents these rules.

- [ ] **Step 1: Failing tests:** `TestMeter_FloorPerTickRoundAtSettlement` (350/kWh, 1234 Wh → ticks total 431, settlement 432) · `TestMeter_RegressionIgnored` · `TestMeter_DuplicateSampleNoDoubleBilling` · `TestAutoStop_LowBalance` (stops at ≤100 RWF) · `TestAutoStop_MaxDuration` · `TestAutoStop_MaxEnergy` · `TestAutoStop_Fault` · `TestStopConfirmedOnlyOnStopTransaction` · `TestRemoteStopRejected_StaysCharging` · `TestDisconnect_InterruptsThenCompletesOnReconnect` · `TestDisconnect_PastGrace_ReconciliationPendingWithAlert` · `TestSettlement_ShortHold_RecordsUnbilledNeverNegative` · `TestStopTransactionReplayed_NoDoubleSettlement` · `TestWalletLedgerSumEqualsBalanceAfterSession`.
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** — Expected: PASS. Flip P7.
- [ ] **Step 5: Commit** `feat(sessions): metered billing, auto-stop and reconciliation`.

### Task 16: Realtime hub and WebSocket endpoint

**Files:** Create `backend/internal/realtime/{hub.go,ws.go,topics.go}` + tests. Modify `backend/internal/{sessions,payments,stations}` to publish `session.updated`, `payment.updated`, `connector.status`.

**Interfaces:** Produces `(*Hub) Publish(ctx context.Context, topic string, event any) error` (Redis pub/sub fan-out; each event carries `seq`), `POST /api/v1/ws/ticket` → `{ticket}` (30 s, single use, Redis), `GET /api/v1/ws?ticket=` speaking `{"op":"subscribe","topic":"…"}`. Topics: `user:<id>`, `session:<id>`, `station:<id>`, `admin:alerts`. Server pings every 25 s; clients recover state by refetching the REST resource.

- [ ] **Step 1: Failing tests:** `TestWS_TicketSingleUse` · `TestWS_UnauthenticatedRejected` · `TestWS_CustomerCannotSubscribeToOthersSession` · `TestWS_PartnerOnlyOwnStations` · `TestWS_PublishReachesSubscriberAcrossTwoHubs` (miniredis) · `TestWS_SessionUpdatesPublishedOnStateAndEnergyChange` (≤1/s per session).
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement** with `gofiber/contrib/v3/websocket`.
- [ ] **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(realtime): authenticated WebSocket hub`.

### Task 17: Receipts

**Files:** Create `backend/internal/receipts/{service.go,pdf.go,handlers.go}` + tests.

**Interfaces:** Produces `(*Service) Issue(ctx, tx pgx.Tx, sessionID uuid.UUID) error` (idempotent per session; implements `sessions.ReceiptIssuer`); number `ENB-<YYYY>-<6 digits>` per Kigali year from `receipt_counters` (row lock); fields: receipt number, customer, station, connector, session reference, start/end, energy, duration, unit price (from the frozen tariff snapshot), VAT, total, payment reference (`WLT-<settlement ledger entry id>` with method "Prepaid wallet"); VAT-inclusive: `vat = total − total·10000/(10000+vatBps)` rounded half up. Endpoints `GET /api/v1/receipts`, `/receipts/:id`, `/receipts/:id/pdf`.

- [ ] **Step 1: Failing tests:** `TestReceiptNumber_SequentialNoGapsUnderConcurrency` · `TestReceipt_IdempotentPerSession` · `TestReceipt_VATInclusiveMath` (total 432, 1800 bps → VAT 66) · `TestReceipt_UsesSnapshotNotCurrentTariff` · `TestReceipt_OwnerOnly` (404 for others) · `TestReceiptPDF_StartsWithPDFHeader`.
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement** (`codeberg.org/go-pdf/fpdf`).
- [ ] **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(receipts): numbered receipts with VAT and PDF`.

### Task 18: Admin API

**Files:** Create `backend/internal/{admin,audit}/*.go` + tests.

**Interfaces:** Produces `audit.Write(ctx, tx pgx.Tx, actor uuid.UUID, action, target string, detail any) error`, and under `/api/v1/admin` (permissions from Task 5): `GET dashboard` (stations, chargers, online/offline, available connectors, active sessions, today's energy, today's and month revenue **recognized from completed sessions**, customers, failed payments, alerts) · `GET chargers` · `GET sessions` · `POST chargers/:id/{remote-start,remote-stop,reset,change-availability}` (needs `reason`, audited) · `POST organizations` and `POST organizations/:id/members` (hotel manager accounts) · `GET customers?q=`, `GET customers/:id` · `POST customers/:id/wallet/adjust` (`Idempotency-Key`, `reason`, audited) · `POST customers/:id/suspend` · `GET finance/summary` (payment volume, recognized revenue, wallet liabilities, refunds) · `GET finance/reconciliation` · `GET audit-logs`; `?format=csv` on sessions and finance.

- [ ] **Step 1: Failing tests:** `TestDashboard_Counts` · `TestRevenueNotConfusedWithPaymentVolume` (top-up 5000, charge 432 → volume 5000, recognized 432, liability 4568) · `TestRemoteStop_NeedsPermissionReasonAndWritesAudit` · `TestCustomerRole403OnEveryAdminRoute` (table over `app.GetRoutes()`) · `TestWalletAdjust_AuditedAndIdempotent` · `TestSuspendedCustomerCannotAuthorize` · `TestReconciliation_FlagsSuccessfulPaymentWithoutLedgerDeposit` · `TestCSVExport`.
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** — Expected: PASS. Flip P9.
- [ ] **Step 5: Commit** `feat(admin): command-center API with audit trail`.

### Task 19: Partner (hotel) API

**Files:** Create `backend/internal/partner/{billing.go,handlers.go}` + tests.

**Interfaces:** Produces `type SessionBilling struct{ EnergyWh, CostRWF, BuyPerKWh, HostFeePerSession int64; VATBps, RevenueShareBps int32 }` and `Billing(s SessionBilling) (utility, hostFee, share, total int64)` with `utility = round(kWh·buy·(1+vat))` computed in integers from `EnergyWh`, `BuyPerKWh`, `VATBps`; `share = round(cost·RevenueShareBps/10000)`; `total = utility + hostFee + share`; endpoints `GET /api/v1/partner/{summary,chargers,sessions}` (org-scoped; summary periods today/week(Mon)/month/year anchored at Kigali midnight; phones masked `+250 78* *** 123`; sell-price fields never present).

- [ ] **Step 1: Failing tests:** `TestHotelBilling_Formula` (10,000 Wh, buy 150, 1800 bps, cost 3500, share 3000 bps, host fee 500 → utility 1770, share 1050, total 3320) · `TestPartnerCannotSeeOtherOrg` · `TestPartnerResponsesNeverContainSellPrice` · `TestPeriodBoundaries_KigaliMidnight` (22:30 UTC counts the next Kigali day) · `TestRevenueShareSnapshotUsed` · `TestPhoneMasked`.
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** — Expected: PASS. Flip P8.
- [ ] **Step 5: Commit** `feat(partner): hotel billing summary with tenant isolation`.

### Task 20: OpenAPI contract

**Files:** Create `backend/api/openapi.yaml`, `backend/internal/server/openapi_test.go`; serve at `GET /api/v1/openapi.yaml`.

- [ ] **Step 1: Failing tests:** `TestSpecIsValidOpenAPI3` (kin-openapi load + validate) · `TestEveryRegisteredRouteIsDocumented` (every `(method, path)` from `app.GetRoutes()` except `/api/v1/ws` appears in the spec with auth requirement, request/response schemas, error envelope, pagination and rate-limit notes).
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Write the spec** for every route built so far.
- [ ] **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `docs(api): OpenAPI contract with route coverage test`.

### Task 21: Web foundation — theme, i18n, shells, legal pages

**Files:** Create `web/` (Vite React-TS), `web/src/styles/theme.css`, `web/src/lib/{api.ts,ws.ts}`, `web/src/app/{router.tsx,auth.store.ts}`, `web/src/components/{CustomerShell,AdminShell,PartnerShell,Toast,ConfirmDialog,Skeleton,EmptyState}.tsx`, `web/src/i18n/{en,rw,fr}.json`, `web/src/legal/{Terms.tsx,Privacy.tsx,meta.ts}`, `docs/ui-checklist.md`, `web/public/brand/enebula-icon.png`.

**Interfaces:** Produces `api.get/post(path, body?)` (adds access token, retries once via cookie refresh with `X-EBC-CSRF: 1`), `useAuth` Zustand store (access token in memory only), `connectWs(topic, onEvent)` (ticket, reconnect with backoff, resubscribe), `legal/meta.ts` `export const LEGAL_LAST_UPDATED = '2026-12-14'`.

- [ ] **Step 1: Run `ui-consistency:finding-patterns`** over `legacy/app/static/{guest,hotel,ops,dashboard}.html` and write `docs/ui-checklist.md` (reused components, spacing/typography values, validation and error-handling patterns).
- [ ] **Step 2: Failing tests (Vitest):** `i18n.parity.test` (identical key sets in en/rw/fr) · `legal.test` (`/terms` and `/privacy` render without auth in all three languages with the last-updated date) · `signin.legalLinks.test` (links to both pages) · `accountMenu.legalLinks.test` · `privacy.contents.test` (lists phone, name, optional email, wallet and payment records, charging history, IP/device logs; names Law N° 058/2021 and the NCSA; states purpose, recipients, retention, security, user rights) · `api.refresh.test` (401 → one refresh → retry) · `ws.reconnect.test`.
- [ ] **Step 3: Run** `cd web && pnpm test` — Expected: FAIL.
- [ ] **Step 4: Implement.** Tokens in `theme.css`: `--color-brand-600:#00a735`, green scale from the Tailwind green ramp, `--color-navy-900:#0b1d3a`, Inter via `@fontsource-variable/inter`. Legal text is a draft; mark it with a visible build-time comment for counsel review. PWA manifest via `vite-plugin-pwa`.
- [ ] **Step 5: Run** — Expected: PASS; `pnpm build` succeeds.
- [ ] **Step 6: Commit** `feat(web): foundation, brand theme, i18n and legal pages`.

### Task 22: Customer — station map and detail

**Files:** Create `web/src/features/customer/{MapPage,StationCard,FilterSheet,StationDetail}.tsx`, `web/src/features/customer/useGeolocation.ts` + tests.

**Interfaces:** Consumes `GET /api/v1/stations`, `/stations/:id`, WS topic `station:<id>`. `useGeolocation(): { state: 'idle'|'prompt'|'granted'|'denied'|'unavailable'|'timeout'; coords?: {lat:number;lng:number} }`. Default centre from `VITE_DEFAULT_MAP_CENTER`.

- [ ] **Step 1: Failing tests:** `useGeolocation.denied_fallsBackAndShowsBanner` · `MapPage.sendsCoordsOnlyWhenGranted` · `StationCard.showsAllRequiredFields` (name, location, distance, available connectors, connector types, max kW, price/kWh, hours, amenities, operator, status) · `StationCard.neverShowsAvailableForOffline` · `StationDetail.occupiedShowsDurationAndUnconfirmedLabel` (no completion time promised) · `MapPage.filtersAndSearch` · `MapPage.navigationLink` (directions URL to the station's coordinates) · `MapPage.osmAttributionVisible` · `MapPage.clusterWhenManyStations`.
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement** with react-leaflet + react-leaflet-cluster, OSM tiles, list/map toggle, loading skeletons and error/empty states.
- [ ] **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(web): customer station map and detail`.

### Task 23: Customer — QR, sign-in, top-up, charge, live session, receipt

**Files:** Create `web/src/features/customer/{QrLanding,SignIn,Wallet,TopUp,Charge,LiveSession,Receipt,History,Account}.tsx` + tests (MSW).

**Interfaces:** Consumes auth, wallet, payments, charging, receipts endpoints and WS topics `session:<id>`, `user:<id>`. Routes: `/c/:token`, `/signin`, `/wallet`, `/wallet/topup`, `/charge/:connectorId`, `/session/:id`, `/receipts/:id`, `/history`, `/account`.

- [ ] **Step 1: Failing tests:** `QrLanding.connectorTokenGoesToCharge` · `QrLanding.stationTokenListsConnectors` · `QrLanding.revokedShowsNotFound` · `TopUp.minimumEnforced` · `TopUp.staysPendingUntilServerConfirms` (never shows success from a client-side event; polls `GET /payments/:id`) · `TopUp.airtelShowsUnavailableMessage` · `TopUp.showsAmountPhoneProviderReferenceStatus` · `Charge.pinLockedMessage` · `LiveSession.updatesFromWebSocket` (energy, cost, duration, power, wallet balance, station, connector) · `LiveSession.stopShowsStoppingUntilServerCompleted` · `LiveSession.recoversAfterReconnect` (refetches REST) · `Receipt.rendersAndDownloadsPdf` · `SignIn.otpFlow`.
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(web): customer QR charging, wallet and receipts`.

### Task 24: Admin console UI

**Files:** Create `web/src/features/admin/{Dashboard,Stations,Chargers,ChargerDetail,Sessions,Payments,Customers,Organizations,AuditLog}.tsx` + tests.

- [ ] **Step 1: Failing tests:** `AdminNav.rolesSeeOnlyPermittedItems` · `ChargerDetail.remoteStopNeedsConfirmAndReason` · `Chargers.simulatedBadgeShown` (simulated chargers and sessions carry a visible "SIMULATED" tag) · `Dashboard.revenueAndVolumeAreSeparateCards` · `Customers.walletAdjustDialogRequiresReason` · `Payments.reconciliationDifferencesHighlighted` · `Stations.qrStickerDownload`.
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement** (sidebar shell, data tables with filters, `recharts` charts, live status via WS).
- [ ] **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(web): admin command center`.

### Task 25: Partner portal UI

**Files:** Create `web/src/features/partner/{Summary,Chargers,Sessions}.tsx` + tests.

- [ ] **Step 1: Failing tests:** `Summary.showsFourPeriodsAndFormulaBreakdown` · `Sessions.showsMaskedPhones` · `Partner.neverRendersSellPrice` · `PartnerRoutes.redirectNonPartnerRoles`.
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(web): partner portal`.

### Task 26: Deployment files, dev runner, end-to-end, docs, run the app

**Files:** Create `scripts/dev.sh`, `deploy/{docker-compose.yml,nginx.conf,backup.sh}`, `backend/Dockerfile`, `web/Dockerfile`, `.github/workflows/ci.yml`, `backend/e2e/charge_flow_test.go`, `web/e2e/smoke.spec.ts`, `README.md`, `docs/{security,commissioning-dove,user-guide,admin-guide,backup-recovery}.md`.

**Interfaces:** `scripts/dev.sh start|stop|status`: starts private Postgres (Task 4), checks Redis on `:6379` (never starts/stops it), runs `migrate up` and `seed`, starts `fake-nexpay` `:8099` (generates a throwaway Ed25519 key pair into `.env.local`), `api` `:8000`, two simulators (`DOVE-01`, `DOVE-02`), `pnpm dev` `:5173`; PIDs in `.dev/pids`, logs in `.dev/logs/`; `stop` kills only recorded PIDs. Compose uses `postgis/postgis:18-3.6`, `redis:8`, api, web+nginx (TLS, `/api` → `:8000`, `/ocpp/` → `:9000` with WebSocket upgrade, security headers), daily `pg_dump` with retention.

- [ ] **Step 1: Failing tests:** `backend/e2e` (tag `e2e`) `TestChargeFlow_EndToEnd`: OTP sign-up (`OTPDevEcho`) → set PIN → top-up 5000 via fake NexPay `250780000001` → webhook → QR resolve → authorize → simulator meters → auto-stop at the low-balance threshold → receipt issued → `wallet.Verify` passes → admin reconciliation difference 0; `TestChargeFlow_SimulatorDrop_ReconcilesSession`. Playwright `smoke.spec.ts` at 360×800, 768×1024, 1280×800: map renders, top-up reaches confirmed, live session updates.
- [ ] **Step 2: Run** `go test -tags e2e ./e2e/...` — Expected: FAIL.
- [ ] **Step 3: Implement** the files above; write docs: security (RBAC matrix, threat notes, secrets handling), commissioning (the 20 pilot acceptance criteria, each marked **not verified on hardware** with the exact test to perform on the Dove chargers; hardware report open items), user and admin guides, backup/recovery (restore drill steps).
- [ ] **Step 4: Run everything:** `cd backend && go vet ./... && go test ./...`, `go test -tags e2e ./e2e/...`, `cd ../web && pnpm test && pnpm build && pnpm exec playwright test`, `scripts/check-docs.sh` — Expected: all PASS.
- [ ] **Step 5: Run `ui-consistency:verifying`** on every web page against `docs/ui-checklist.md`; fix differences.
- [ ] **Step 6: Start the app:** `scripts/dev.sh start`; check `curl -s localhost:8000/api/v1/health` shows `{"data":{"status":"ok","db":true,"redis":true}}` and `localhost:5173` loads; leave it running; report URLs, the seeded staff login (from `.env.local`), and the open items (PostGIS install, NexPay sandbox key, hardware confirmation).
- [ ] **Step 7: Verify parity:** every row in `docs/parity-with-main.md` is `done` or has a recorded reason; remove `legacy/` only if the owner confirms.
- [ ] **Step 8: Commit** `feat: deployment, dev runner, end-to-end tests and documentation`.
