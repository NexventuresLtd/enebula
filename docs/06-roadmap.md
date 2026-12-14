# 06 - Roadmap

Phase 0 report. Date: 2026-12-14. Sources: the spec ("First stretch", "Non-goals") and the first-stretch plan
(Tasks 1 to 26). The owner's full prompt ("PROJECT: ENEBULA CHARGE", 22 sections, 7 phases) is **not in the
repository**; the only phase names the spec records are Phase 0 (reports) and Phase 1 (foundation). The labels for
Phases 2 to 6 below are this report's grouping of the capabilities the plan builds and the items it defers, in the
order the spec says later phases follow. Reconcile them with the prompt before treating them as the owner's wording.

## 1. The seven phases

| Phase | Theme | Status |
|---|---|---|
| 0 | Investigation and reports: repository, NexPay, hardware, Rwanda regulation, architecture, database, roadmap, parity checklist | **First stretch** (Tasks 1, 2) |
| 1 | Foundation: Go API, migrations, PostgreSQL and Redis, OTP auth, RBAC, OpenAPI, web foundation | **First stretch** (Tasks 3, 4, 5, 20, 21) |
| 2 | Customer charging core: station map, QR, wallet, NexPay top-up, PIN | **First stretch**, vertical slice (Tasks 6 to 11, 22, 23) |
| 3 | Charger network and sessions: OCPP 1.6J gateway, simulator, session state machine, metering, auto-stop, realtime, receipts | **First stretch**, vertical slice (Tasks 12 to 17) |
| 4 | Operations and partners: admin command center, hotel partner portal, audit trail, deployment | **First stretch**, basic (Tasks 18, 19, 24, 25, 26) |
| 5 | Commercial extensions: reservations, partner settlements, vehicles, fleet accounts | **Deferred** (section 4) |
| 6 | Optimisation and interoperability: solar and smart charging, OCPI roaming, OCPP 2.0.1, multi-currency, load testing | **Deferred** (section 4) |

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
| `sudo apt install postgresql-18-postgis-3` | owner | PostGIS path | until then local dev uses `earthdistance` |
| NexPay `pk_test_` key id and registered Ed25519 public key | owner's CTO | real sandbox testing | `docs/01` |
| NexPay live enablement and fee terms for the Enebula project | NexPay | real money | `docs/01` |
| Manufacturer answers to the questionnaire; real rating (7 or 22 kW) | manufacturer, owner | connecting the real chargers | `docs/02` |
| Dove's real coordinates (seed uses a Kigali city-centre placeholder) | owner | map accuracy | seed prints a warning |
| RURA licence analysis, who is the licensee, grid approval | owner, counsel | commercial operation | `docs/03` section 2 |
| NCSA controller registration; hosting location; authorization to store abroad if needed | owner, counsel | processing personal data | `docs/03` section 1 |
| Accountant: VAT registration and treatment, EBM obligation, tariff VAT-inclusive assumption | accountant | receipts, pricing | `docs/03` section 4 |
| BNR view on the prepaid wallet (e-money) | counsel | holding customer funds | `docs/03` section 6 |
| Native review of Kinyarwanda and French text; counsel review of Terms and Privacy | owner | launch | texts are drafts |
| Real SMS provider for OTP | owner | production sign-in | the plan has a log-only sender for development |
| Hotel utility invoice (the real buy price) | Dove Hotel | partner billing | `docs/03` section 3 |

## 4. Deferred items

Each has module boundaries or schema room already, so it can be added without a rewrite. Each gets its own plan.

| Item | Why deferred | Hook already in the design | Needs before it starts |
|---|---|---|---|
| **Reservations** | engine, no-show policy and OCPP `ReserveNow` are a project of their own | `ReservationChecker` interface with a no-op `NoReservations{}`; connector status `reserved`; authorization check "no conflicting reservation" | reservations table, hold semantics, cancellation and no-show rules, charger support for `ReserveNow` (`docs/02`) |
| **Partner settlements** | the first stretch only *reports* what each hotel is owed (Task 19) | `partner_agreements`, per-session tariff snapshot with revenue share, `partner.Billing` | paying hotels means money out: NexPay payroll or withdrawal requests (`docs/01`), approvals, statements, tax treatment |
| **Vehicles** | needs a vehicle registry and compatibility rules | `ConnectorType` enum, customer profile | vehicle table, plug-compatibility filter, estimated availability |
| **Fleet accounts** | multi-user wallets and invoicing | `organizations`, `organization_members`, roles | fleet wallet design, per-driver limits, invoices (EBM) |
| **Solar and smart charging** | needs OCPP charging profiles and a grid or solar data source | `Handler` seam per OCPP version; `rated_kw`; `power_w` on sessions | `SetChargingProfile` support on hardware, load-balancing policy. **RURA Article 23 expects smart-charging capability from public stations** (`docs/03`), which may pull this forward |
| **OCPI (roaming)** | needs a hub or partner and a stable public data model | stations, connectors, tariffs and status are already first-class | OCPI module mapping, tariff export, credentials, RSB standard status |
| OCPP 2.0.1 | version seam only | `Handler` per version, negotiated per connection | a charger that speaks it |
| Multi-currency | RWF only | integer money, currency not yet a column | decision on whether it is ever needed |
| Load testing | non-goal for the stretch | - | realistic charger and customer counts |

Also not built, from the regulatory and hardware findings:

| Item | Source |
|---|---|
| Fiscal EBM invoice integration (VSDC) | `docs/03` section 4.2 |
| Data-subject request tooling (access, rectification, erasure within 30 days) | `docs/03` section 1.3 |
| Complaint intake with 24-hour target; RURA incident (1 h / 48 h) and uptime reporting | `docs/03` section 2 |
| Customer refunds to mobile money (needs NexPay console action, no API) | `docs/01` |
| Worker election so more than one API replica can run | `docs/04` |
| Real-hardware commissioning at Dove (20 acceptance tests) | `docs/02`, `docs/commissioning-dove.md` |
| Airtel collection through NexPay, if NexPay ever adds it | `docs/01` |

## 5. Suggested order after the first stretch

1. **Make Dove real:** manufacturer answers, one charger on the real module, run the 20 acceptance tests, then the
   second. Nothing else is worth much until real hardware proves the OCPP assumptions in `docs/02`.
2. **Close the legal gaps that block charging for money:** RURA licence, NCSA registration and hosting decision,
   accountant opinions (VAT, EBM), counsel on the wallet. Run in parallel with step 1 because lead times are long.
3. **Go live at Dove with a real NexPay key** and monitor reconciliation daily.
4. **Operations hardening:** complaints, RURA reporting, data-subject requests, worker election, backups drill.
5. **Commercial extensions in this order of expected value:** partner settlements (hotels expect payouts), then
   reservations, then fleet and vehicles; **smart charging** earlier if RURA's expectation applies to Dove.
6. **Interoperability:** OCPI and OCPP 2.0.1 once at least two sites and two manufacturers exist.

## Unknowns and risks

- **Phase labels are provisional** (see the top). If the owner's seven phases are different, sections 1 and 4 need
  re-cutting; the content of the deferred list does come from the spec and plan, not from guesswork.
- **Single-pilot risk.** Everything proven so far is proven on simulators and fakes. The first real charger and the
  first real NexPay payment may each surface problems that reorder this roadmap.
- **Regulatory timing.** The RURA regulation's 12-month transition (ending about 29 June 2027) and the new e-invoicing
  order can force licence and EBM work earlier than the commercial extensions (`docs/03`).
- **Settlement is the long pole for hotels.** Without partner payouts the hotel's revenue share is reporting only; the
  mechanism (NexPay payroll) carries approval and tax questions not yet answered.
- **Hardware dependency.** The manufacturer's module is a single-vendor, single-contact dependency; the ESP32 fallback
  exists but its stages 2 to 4 are not bench-tested (`docs/00`).
- **Owner decisions not yet made:** retention periods, refund policy, the buy price, the legal text, who holds licences.
