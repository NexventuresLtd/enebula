# 06 - Roadmap

Phase 0 report. Date: 2026-12-14. Sources: the owner's seven phases (Phase 0 to Phase 7, as the owner defined them),
the spec ("First stretch", "Non-goals") and the first-stretch plan (Tasks 1 to 26). This roadmap maps the first
stretch onto those phases and lists what is left for each.

## 1. The owner's phases and this stretch

"Delivered" below means built and tested in software against simulators and fakes. It does not mean proven on real
hardware or with real money (see section 2.1).

| Phase | Owner's scope | Delivered in this stretch (tasks) | Not in this stretch | Status |
|---|---|---|---|---|
| 0 | Existing environment investigation: inspect the Enebula project, the Ijwi NexPay implementation, the NexPay architecture, research the charging hardware, review OCPP docs, review Rwanda regulations, produce architecture documentation, identify unknowns and technical risks | All of it as seven reports in `docs/00` to `docs/06` plus `scripts/check-docs.sh` and the parity checklist (Tasks 1, 2); every report ends with its unknowns and risks | The OCPP 1.6 specification itself was not re-fetched; the reports rest on main's adapter, the plan, and the manufacturer's documents (`docs/02`) | **Done** |
| 1 | Foundation: project setup, Go Fiber backend, React frontend, PostgreSQL and PostGIS, Redis, authentication, RBAC, database migrations, API documentation | Go skeleton, config, envelope, health, rate limit (3); private PostgreSQL, migrations, 31 tables (4); OTP auth, tokens, RBAC (5); OpenAPI contract (20); React web foundation, theme, i18n, legal pages (21) | The PostGIS code path is written but runs only once the extension is installed; local dev uses the `earthdistance` fallback | **Done** (PostGIS pending install) |
| 2 | Charging infrastructure: station management, charger management, OCPP gateway, charger simulator, connector monitoring, live status | Organizations, stations, chargers, connectors, tariffs, Dove seed (7); effective status (8); OCPP 1.6J gateway (12); simulator (13); realtime hub (16); admin charger controls (18); admin UI (24) | Real-hardware proof at Dove; OCPP 2.0.1 (only the version seam exists); a maintenance workflow (Phase 6) | **Mostly delivered**, on simulators only |
| 3 | Payments: NexPay integration, MTN and Airtel support as available, payment verification, prepaid wallets, financial ledger, reconciliation | Wallet ledger, holds, PIN (6); NexPay signed client and fake (9); top-ups, verified webhook, reconciler (10); IntouchPay (Airtel) and simulator providers (11); finance reconciliation view (18) | Real NexPay sandbox or live proof (needs a key); Airtel through NexPay (NexPay cannot collect it); refunds and any money out (section 4) | **Mostly delivered**, against the fake gateway |
| 4 | Customer charging: customer application, station discovery map, QR scanning, customer identification, charging authorization, session monitoring, automatic charging termination, receipts | Discovery search and QR tokens (8); OTP identification (5); authorization and state machine (14); metering, auto-stop, reconciliation (15); live session over WebSocket (16); receipts (17); customer PWA: map, QR, top-up, charge, live session, receipt (22, 23) | Vehicles and plug-compatibility (section 4); fiscal EBM invoices (`docs/03`) | **Mostly delivered**, on simulated chargers |
| 5 | Reservations: availability calculation, reservation engine, distance-based booking rules, booking fees, expiration and grace periods, notifications | Only the hooks: `ReservationChecker` with a no-op `NoReservations{}`, connector status `reserved`, the `notifications` table | Everything else | **Deferred** |
| 6 | Business operations: administration dashboard, partner portal, station revenue, settlements, analytics, maintenance | Admin command-center API and UI with audit trail (18, 24); hotel partner billing and portal with tenant isolation (19, 25); station revenue as recognized revenue and per-hotel amounts owed | Settlements (paying hotels), analytics, maintenance (the `maintenance_records` table exists and blocks a connector when open, but there is no workflow) | **Basic slice** (dashboards); settlements, analytics, maintenance deferred |
| 7 | Production readiness: security audit, load testing, payment reconciliation testing, OCPP conformance testing, backup and recovery, deployment automation, monitoring, documentation | Inputs only (Task 26): Compose, Nginx, a daily `pg_dump` script, CI workflow, end-to-end tests, `docs/security.md`, `docs/backup-recovery.md`, user and admin guides | The phase itself: independent security audit, load tests, reconciliation tests against the real NexPay sandbox and live, OCPP conformance on the real module, a restore drill, monitoring and alerting, deployment automation beyond the compose file, documentation sign-off | **Deferred** |

## 2. What the first stretch delivers

The owner can open it in a browser and go: map, then QR, then NexPay top-up (against a local fake), then charge a
**simulated** OCPP charger, watch a live session, see it stop automatically at low balance, and get a receipt, with
admin and hotel-partner dashboards. It runs locally (`scripts/dev.sh start`), and main's behavior is reproduced and
ticked off in `docs/parity-with-main.md`.

| Block | Tasks | Delivers |
|---|---|---|
| Repo and reports | 1, 2 | `legacy/`, parity checklist, these seven reports and `scripts/check-docs.sh` |
| Backend foundation | 3, 4, 5 | config, envelope, health, rate limit; private database and 31 tables; OTP login, tokens, RBAC |
| Money | 6, 9, 10, 11 | wallet ledger, holds, PIN; NexPay signed client + fake; top-ups, webhook, reconciler; IntouchPay and simulator providers |
| Network | 7, 8, 12, 13 | stations, chargers, tariffs, Dove seed; discovery and QR; OCPP gateway; charger simulator |
| Charging | 14, 15, 16, 17 | state machine and authorization; metering, auto-stop, reconciliation; WebSocket hub; receipts |
| Operations | 18, 19, 20 | admin API with audit; partner billing with tenant isolation; OpenAPI contract |
| Web | 21 to 25 | theme, i18n (en, rw, fr), legal pages; customer, admin and partner UIs |
| Ship | 26 | Compose, dev runner, end-to-end tests, docs, the app left running |

### 2.1 Done means

- every row of `docs/parity-with-main.md` is `done` or has a recorded reason; `firmware/` is unchanged;
- `scripts/check-docs.sh`, `go vet`, `go test`, the e2e charge flow, `pnpm test`, `pnpm build` and Playwright pass;
- the app is running and the owner has the URLs, the seeded staff login and the list of open items below;
- **nothing is claimed about real hardware**: every Dove charger in the seed is `is_simulated: true` and each of the 20
  pilot acceptance criteria in `docs/commissioning-dove.md` is marked "not verified on hardware".

## 3. Dependencies on people outside the code

These gate the real go-live and cannot be done by the build.

| Item | Owner | Needed for | Detail |
|---|---|---|---|
| `sudo apt install postgresql-18-postgis-3` | owner | PostGIS path (Phase 1) | until then local dev uses `earthdistance` |
| NexPay `pk_test_` key id and registered Ed25519 public key | owner's CTO | real sandbox testing (Phase 3, Phase 7) | `docs/01` |
| NexPay live enablement and fee terms for the Enebula project | NexPay | real money (Phase 3) | `docs/01` |
| Manufacturer answers to the questionnaire; real rating (7 or 22 kW) | manufacturer, owner | connecting the real chargers (Phase 2, Phase 7 conformance) | `docs/02` |
| Dove's real coordinates (seed uses a Kigali city-centre placeholder) | owner | map accuracy (Phase 4) | seed prints a warning |
| RURA licence analysis, who is the licensee, grid approval | owner, counsel | commercial operation | `docs/03` section 2 |
| NCSA controller registration; hosting location; authorization to store abroad if needed | owner, counsel | processing personal data | `docs/03` section 1 |
| Accountant: VAT registration and treatment, EBM obligation, tariff VAT-inclusive assumption | accountant | receipts, pricing (Phase 4, Phase 6) | `docs/03` section 4 |
| BNR view on the prepaid wallet (e-money) | counsel | holding customer funds (Phase 3) | `docs/03` section 6 |
| Native review of Kinyarwanda and French text; counsel review of Terms and Privacy | owner | launch | texts are drafts |
| Real SMS provider for OTP | owner | production sign-in (Phase 4, Phase 7) | the plan has a log-only sender for development |
| Hotel utility invoice (the real buy price) | Dove Hotel | partner billing (Phase 6) | `docs/03` section 3 |

## 4. Deferred items, attached to their phases

Each has module boundaries or schema room already, so it can be added without a rewrite. Each gets its own plan.

### 4.1 Inside the owner's phases

| Phase | Item | Why deferred | Hook already in the design | Needs before it starts |
|---|---|---|---|---|
| 5 | **Reservations** (availability calculation, reservation engine, distance-based booking rules, booking fees, expiration and grace periods, notifications) | the engine, no-show policy and OCPP `ReserveNow` are a project of their own | `ReservationChecker` interface with a no-op `NoReservations{}`; connector status `reserved`; authorization check "no conflicting reservation"; `notifications` table | reservations table, hold semantics, fee and no-show rules, a real notification channel (SMS), charger support for `ReserveNow` (`docs/02`). **Conflict to resolve:** distance-based booking needs the customer's position, and the plan decision is that customer coordinates are used for the query and never stored (`docs/03` section 1.4) |
| 6 | **Partner settlements** | the first stretch only *reports* what each hotel is owed (Task 19) | `partner_agreements`, per-session tariff snapshot with revenue share, `partner.Billing` | paying hotels means money out. NexPay lets a project's API key send money out by project payroll (paid at once from the project balance, to any MTN number, with no approval step at NexPay) or by withdrawal requests (held until a NexPay approver releases them). Payroll is the path Ijwi uses for organizer cash-outs (`docs/01`), so settlements are **possible**; which route, and which approvals, limits, audit and statements Enebula adds itself, plus tax treatment, is a design and risk decision for the settlements plan |
| 6 | **Analytics** | needs real usage data and a decision on what the owner measures | sessions, ledger, events and meter values are stored with timestamps; admin dashboard counters | metrics definitions, reporting tables or views, Kigali-time reporting periods (already the convention) |
| 6 | **Maintenance** | a workflow and notifications are a feature of their own | `maintenance_records` table; an open record makes a connector `unavailable` and blocks authorization; alerts via `alerts.Raise` | admin API and UI to open, assign and close records; link to RURA incident reporting (`docs/03` section 2) |
| 7 | **Security audit** | needs a stable system and an independent reviewer | `docs/security.md`, RBAC matrix, rate limits, production start-up checks (Tasks 3, 5, 26) | an external or independent review, secrets and key-rotation drill |
| 7 | **Load testing** | non-goal for the stretch | - | realistic charger and customer counts; worker election if more than one API replica is needed (`docs/04`) |
| 7 | **Payment reconciliation testing** | needs the real NexPay sandbox and live | fake gateway, reconciler, admin reconciliation view | a `pk_test_` key, then a supervised live top-up; daily reconciliation report (`docs/01`) |
| 7 | **OCPP conformance testing** | needs the real charger module | simulator; the assumptions list in `docs/02` section 5 | manufacturer answers, the 20 pilot acceptance tests at Dove, an OCPP 1.6 test tool run |
| 7 | **Backup and recovery** | the stretch writes the script and the procedure, not the drill | daily `pg_dump` with retention (Compose), `docs/backup-recovery.md` | a restore drill on a clean host with timings recorded |
| 7 | **Deployment automation** | the stretch ships a Compose file and CI only | `deploy/`, `.github/workflows/ci.yml` | a target host, TLS, secrets handling, a repeatable release and rollback |
| 7 | **Monitoring** | not in the plan beyond `GET /api/v1/health` and structured logs | health endpoint, JSON logs with request ids, `alerts` | metrics, uptime checks, alert routing, the 97 % uptime figure RURA expects (`docs/03`) |
| 7 | **Documentation** | the stretch writes the guides, not their sign-off | `docs/` set, OpenAPI, user and admin guides | review by the people who will run the system; counsel review of legal text |

### 4.2 Beyond the seven phases, and where each one attaches

| Item | Attaches to | Why there | Needs before it starts |
|---|---|---|---|
| **Vehicles** (registry, plug compatibility, estimated availability) | **Phase 4 follow-up** | a customer-side feature: it feeds station discovery and authorization. The estimated-availability part also uses Phase 5's availability calculation | vehicle table, plug-compatibility filter in discovery |
| **Fleet accounts** | **Phase 6 expansion**, after settlements | needs organization wallets, invoicing (EBM) and per-driver limits, which build on Phase 6's partner and finance work | fleet wallet design, invoices |
| **Solar and smart charging** | **beyond Phase 7** | needs OCPP charging profiles on real hardware and a grid or solar data source, and a production-proven network. **RURA Article 23 expects smart-charging capability from public stations** (`docs/03`); if it applies to Dove this moves up | `SetChargingProfile` support, load-balancing policy |
| **OCPI (roaming)** | **beyond Phase 7** | needs a hub or partner, a stable public data model and at least two sites | OCPI module mapping, tariff export, credentials, RSB standard status |
| OCPP 2.0.1 | beyond Phase 7 (a Phase 2 follow-up) | a charger that speaks it must exist first | `Handler` per version already negotiated per connection |
| Multi-city and multi-site scale-out | beyond Phase 7 | depends on load testing and worker election | per-site licences (RURA is per site, `docs/03`) |
| Multi-currency | beyond Phase 7 | RWF only today | decision on whether it is ever needed |

Also not built, from the regulatory and hardware findings:

| Item | Phase | Source |
|---|---|---|
| Fiscal EBM invoice integration (VSDC) | 4 follow-up, 6 | `docs/03` section 4.2 |
| Data-subject request tooling (access, rectification, erasure within 30 days) | 6 | `docs/03` section 1.3 |
| Complaint intake with 24-hour target; RURA incident (1 h / 48 h) and uptime reporting | 6 | `docs/03` section 2 |
| Customer refunds to mobile money: NexPay gives API keys no refund operation; payroll could pay a number, so this is a policy and risk decision, not a technical impossibility | 3 follow-up | `docs/01` |
| Worker election so more than one API replica can run | 7 | `docs/04` |
| Real-hardware commissioning at Dove (20 acceptance tests) | 2 and 7 | `docs/02`, `docs/commissioning-dove.md` |
| Airtel collection through NexPay, if NexPay ever adds it | 3 follow-up | `docs/01` |

## 5. Suggested order after the first stretch

1. **Make Dove real (Phase 2 on hardware):** manufacturer answers, one charger on the real module, run the 20
   acceptance tests, then the second. Nothing else is worth much until real hardware proves the OCPP assumptions in
   `docs/02`.
2. **Close the legal gaps that block charging for money:** RURA licence, NCSA registration and hosting decision,
   accountant opinions (VAT, EBM), counsel on the wallet. Run in parallel with step 1 because lead times are long.
3. **Do the money-facing part of Phase 7 first:** security audit, payment reconciliation testing against the NexPay
   sandbox, a backup restore drill, minimum monitoring, OCPP conformance on the real module. Only then take real money.
4. **Go live at Dove with a real NexPay key (Phase 3 on live)** and monitor reconciliation daily.
5. **Phase 6 completion:** partner settlements first (hotels expect payouts), then maintenance, complaints, RURA
   reporting, data-subject requests and analytics.
6. **Phase 5 reservations**, then the **Phase 4 follow-up** (vehicles), then the rest of Phase 7 (load testing, deployment
   automation) before adding sites.
7. **Expansion:** fleet accounts, **smart charging** earlier if RURA's expectation applies to Dove, then OCPI and
   OCPP 2.0.1 once at least two sites and two manufacturers exist.

## Unknowns and risks

- **Phase 7 is entirely ahead.** The stretch ships only first versions of its inputs. "Running locally" must not be read
  as production-ready; real-money go-live should wait for at least the security audit, reconciliation testing against
  NexPay, and a restore drill.
- **Single-pilot risk.** Everything proven so far is proven on simulators and fakes. The first real charger and the
  first real NexPay payment may each surface problems that reorder this roadmap.
- **Regulatory timing.** The RURA regulation's 12-month transition (ending about 29 June 2027) and the new e-invoicing
  order can force licence and EBM work earlier than Phases 5 and 6 (`docs/03`).
- **Settlement is the long pole for hotels.** Without partner payouts the hotel's revenue share is reporting only.
  NexPay payroll can pay hotels but applies no approval of its own, so Enebula must supply approvals, limits, audit
  and statements, and the tax treatment is not yet answered.
- **Booking versus location privacy.** Phase 5's distance-based rules conflict with the decision not to store customer
  coordinates; one of them has to change, with a privacy-policy consequence (`docs/03`).
- **Hardware dependency.** The manufacturer's module is a single-vendor, single-contact dependency; the ESP32 fallback
  exists but its stages 2 to 4 are not bench-tested (`docs/00`).
- **OCPP specification not re-read.** Phase 0's review of OCPP documents covered the manufacturer's documents and the
  protocol subset main and the plan use; the OCPP 1.6 specification itself, including configuration key names quoted in
  `docs/02`, should be checked against the manufacturer's supported list.
- **Owner decisions not yet made:** retention periods, refund policy, the buy price, the legal text, who holds licences.
