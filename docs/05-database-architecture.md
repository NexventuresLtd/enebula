# 05 - Database architecture

Phase 0 report. Date: 2026-12-14. Source: plan Task 4 (table list, constraints, schema tests), the spec, and the
column decisions made for this stretch (section 4). Exact columns beyond those named here are the builder's
call in Task 4 (spec, "Left to the builder"); this report fixes the tables, the rules the schema must enforce, and
the columns other tasks already depend on.

## 1. Principles

- **PostgreSQL 18**, one private dev instance on `:5436`; migrations by goose: `0001_core.sql` (all tables, keys,
  checks, indexes) and `0002_spatial.go` (a Go migration for the spatial index).
- **Keys:** UUID v7 everywhere, except the ledger and event tables, which use `bigint generated ... as identity`
  (the plan names "ledger/events"; `wallet_ledger_entries`, `charger_events` and `charger_meter_values` are treated
  that way here unless Task 4 decides otherwise).
- **Money** is `bigint` whole RWF; **energy** is `bigint` Wh; power is `bigint` W. No `float`, `real`, `numeric` for
  either. Basis points (`VATBps`, `RevenueShareBps`) are integers (1800 = 18 %).
- **Time:** `timestamptz`, stored in UTC. Reporting periods (today, week, month, year, receipt year) are computed in
  `Africa/Kigali`.
- **Money state changes only through the ledger.** `wallets.balance` is updated in the same transaction as the entry
  that explains it, under `SELECT ... FOR UPDATE` on the wallet row.
- **Nothing is deleted** that explains money or a charger event; rows are disabled (`enabled = false`) or revoked.
- **Simulated data is marked.** `chargers.is_simulated boolean not null`; events, meter values and sessions that came
  from a simulator carry the flag so they can never be mistaken for hardware telemetry.

## 2. Tables (31)

### Identity and access
| Table | Holds |
|---|---|
| `users` | account: phone (unique, E.164), optional email, role (one of 8: `super_admin`, `enebula_admin`, `operations_manager`, `station_manager`, `partner_admin`, `partner_staff`, `customer`, `support_agent`), staff password hash (bcrypt cost 12), suspended flag |
| `customer_profiles` | customer details: name, wallet PIN hash and attempt/lock state (stored here or on `wallets`; Task 4 decides) |
| `refresh_tokens` | SHA-256 of the opaque token, family id for reuse detection, expiry (30 days), revoked flag |
| `otp_codes` | hashed code, phone, expiry (5 minutes), attempts (max 5) |

### Tenancy
| Table | Holds |
|---|---|
| `organizations` | operators and hotel partners (e.g. Dove Hotel) |
| `organization_members` | user, organization, role within it; the basis of tenant scoping on every partner query |

### Network (stations to connectors)
| Table | Holds |
|---|---|
| `stations` | name, address, `lat`, `lng` (plain columns, range-checked), `enabled`, hours, amenities; plus `geog` from `0002` |
| `station_photos` | image references for a station |
| `chargers` | one physical unit: station, identity (the OCPP charge-point id), `protocol`, `is_simulated`, `rated_kw`, `enabled`, `last_seen_at`, `connected` |
| `charger_credentials` | per-charger OCPP password, bcrypt, shown once at creation |
| `charger_connections` | connection history: connected/disconnected times, remote address, protocol version negotiated |
| `charger_events` | every inbound and outbound OCPP call, with the `simulated` flag; `bigint` identity |
| `charger_meter_values` | persisted, de-duplicated `MeterValues` samples (Wh, W); `bigint` identity |
| `connectors` | connector number, `ConnectorType` (`GBT_AC`, `GBT_DC`, `CCS2`, `TYPE2`, `CHADEMO`), `enabled`, `ocpp_status`, `ocpp_error`, `status_updated_at` |
| `qr_tokens` | kind (`station` or `connector`), target id, SHA-256 of the token, revoked flag |
| `maintenance_records` | open and closed maintenance; an open record makes a connector `unavailable` and blocks authorization |

### Pricing
| Table | Holds |
|---|---|
| `tariffs` | a named tariff scoped to a connector, station or organization |
| `tariff_versions` | immutable versions with `valid_from`/`valid_to`: sell price per kWh, VAT bps, `TaxInclusive`, `MaxSessionMinutes`, `MaxSessionWh` |
| `partner_agreements` | per partner: buy price per kWh, host fee per session, revenue share (bps); the active row feeds `tariff.Resolve` |

### Money
| Table | Holds |
|---|---|
| `wallets` | one per customer: `balance bigint not null`, with `CHECK (balance >= 0)` |
| `wallet_ledger_entries` | append-only entries: type (`deposit`, `charge`, `refund`, `reversal`, `adjustment`), signed amount, `balance_after`, unique idempotency `key`, optional payment and session references, note |
| `wallet_holds` | a reservation against a wallet for one session: amount, consumed; remaining = amount - consumed |
| `payments` | one top-up: unique `reference` (`EBC-` + 10 base32), provider and provider reference, channel (`mtn_momo`, `airtel_money`), amount, `status` |
| `payment_attempts` | each provider call: idempotency key (unique), request time, outcome, raw provider transaction (fees, failure code) |
| `payment_webhooks` | each webhook event id, claimed once (unique); the duplicate-delivery guard |

### Charging
| Table | Holds |
|---|---|
| `charging_sessions` | see section 3 |
| `charging_authorizations` | the one-use `id_tag` (16 hex), charger, expiry (2 minutes), tariff snapshot JSON, hold amount |

### Documents and operations
| Table | Holds |
|---|---|
| `receipts` | one per completed session (idempotent): number, customer, station, connector, energy, duration, unit price from the frozen snapshot, VAT, total, payment reference `WLT-<settlement entry id>` |
| `receipt_counters` | per Kigali year, row-locked to issue gap-free numbers `ENB-<YYYY>-<6 digits>` |
| `notifications` | alerts (`kind = 'alert'`, written by `alerts.Raise`: unresolved session, unbilled shortfall, lost contact) and customer messages |
| `audit_logs` | actor, action, target, detail JSON; written in the same transaction as the privileged action |

Also: the sequence `ocpp_transaction_seq` (OCPP transaction ids) and goose's own version table.

## 3. `charging_sessions`

Columns named by the plan: `user_id`, `connector_id`, `state`, `ocpp_tx_id`, `meter_start_wh`, `energy_wh`, `cost_rwf`,
`unbilled_rwf`, `tariff_snapshot jsonb`, `stop_reason`, `started_at`, `stopped_at`. Added for this stretch:
`settlement_entry_id bigint` and `power_w bigint not null default 0` (section 4).

- `state` is checked against the 12 states: `created`, `payment_pending`, `authorized`, `start_requested`, `starting`,
  `charging`, `stop_requested`, `stopping`, `completed`, `failed`, `interrupted`, `reconciliation_pending`.
  Transitions are validated in code (`sessions.CanTransition`), not only by the check.
- The tariff snapshot is a **value copy** taken at authorization, so later tariff edits never change a session,
  its receipt, or the partner billing (including the revenue share, snapshotted per session).
- `energy_wh = last sample - meter_start_wh`; a negative result is never stored (recorded as a `meter_anomaly` event).

## 4. Columns decided for this stretch

| Table | Column | Type | Why |
|---|---|---|---|
| `connectors` | `ocpp_status` | `text` | last `StatusNotification` status string; `""` or null when none. Input to `EffectiveStatus` (`ConnectorState.OCPPStatus`) |
| `connectors` | `ocpp_error` | `text` | last reported error code (for fault display and the `Faulted` stop) |
| `connectors` | `status_updated_at` | `timestamptz` | when the status last changed |
| `chargers` | `last_seen_at` | `timestamptz` | last message from the charger; the heartbeat monitor marks it offline after 90 s of silence |
| `chargers` | `connected` | `boolean not null default false` | gateway writes on connect and disconnect (mirrors Redis `ebc:charger:<id>:online`); input to `EffectiveStatus` (`ChargerState.Connected`) |
| `charging_sessions` | `settlement_entry_id` | `bigint` | the final settlement ledger entry; the receipt's payment reference is `WLT-<this id>` |
| `charging_sessions` | `power_w` | `bigint not null default 0` | latest power for the live-session view |

## 5. Constraints the schema must enforce (and the test that proves each)

| Rule | Mechanism | Test in `schema_test.go` |
|---|---|---|
| Migrations apply and reverse | goose up and down | `TestMigrationsUpAndDown` |
| Ledger is immutable | trigger raising on `UPDATE` and `DELETE` of `wallet_ledger_entries` | `TestLedgerIsImmutable` |
| Balance never negative | `CHECK (balance >= 0)` on `wallets` | `TestNegativeBalanceRejected` |
| One active session per connector | partial unique index on `charging_sessions(connector_id) WHERE state NOT IN ('completed','failed')` | `TestOneActiveSessionPerConnector` |
| Payment reference and idempotency key unique | unique constraints on `payments.reference` and the attempt's key | `TestPaymentReferenceAndIdempotencyKeyUnique` |
| Ledger idempotency | unique `key` on `wallet_ledger_entries` | `TestLedgerIdempotencyKeyUnique` |
| Coordinates valid | `CHECK (lat BETWEEN -90 AND 90)`, `CHECK (lng BETWEEN -180 AND 180)` on `stations` | `TestStationCoordinatesChecked` |
| Spatial index exists | `0002_spatial.go`: PostGIS `geog` + GiST if the extension is available, else `cube` + `earthdistance` and a GiST index on `ll_to_earth(lat,lng)` | `TestSpatialIndexExists` |
| Simulated flag is mandatory | `chargers.is_simulated boolean not null` | `TestChargerFlagsSimulated` |
| Payment status vocabulary | `CHECK (status IN ('pending','successful','failed','cancelled','expired','reversed','refunded'))` | covered by Task 10 tests |
| Session state vocabulary | `CHECK` on the 12 states | covered by Task 14 `TestTransitionTable` |
| Webhook event claimed once | unique event id on `payment_webhooks` | Task 10 `TestWebhook_DuplicateAckedNotReapplied` |

Note the partial index: a session in `interrupted` or `reconciliation_pending` still occupies its connector. That is
deliberate; a connector with an unresolved paid session must not be sold again until someone resolves it.

## 6. Relationships (summary)

```
users 1-1 customer_profiles          users 1-1 wallets (customers)       users n-n organizations (organization_members)
organizations 1-n stations 1-n chargers 1-n connectors
chargers 1-1 charger_credentials     chargers 1-n charger_connections / charger_events / charger_meter_values
stations/connectors 1-n qr_tokens    organizations/stations/connectors 1-n tariffs 1-n tariff_versions
organizations 1-n partner_agreements
wallets 1-n wallet_ledger_entries    wallets 1-n wallet_holds             users 1-n payments 1-n payment_attempts
payments 1-n payment_webhooks (by event id; may arrive before the row is linked)
users + connectors -> charging_sessions -> charging_authorizations, wallet_holds, receipts (1 per session),
charging_sessions.settlement_entry_id -> wallet_ledger_entries
```

## 7. Indexes the queries need

`payments(status, created_at)` for the reconciler; `payments(user_id, created_at)`; `wallet_ledger_entries(wallet_id, id)`;
`charging_sessions(user_id, started_at)` and `(connector_id) WHERE active` (the partial unique index);
`charger_events(charger_id, id)` and `charger_meter_values(charger_id, sampled_at)` (and a session reference) for history
views; `chargers(last_seen_at)` for the monitor; `qr_tokens(token_hash)`; `refresh_tokens(token_hash)`;
`tariff_versions(scope, scope_id, valid_from)` for `Resolve`; `audit_logs(created_at)`; a GiST index on the station location.

## 8. Personal data held (feeds the privacy page, `docs/03`)

| Data | Table |
|---|---|
| Phone number, optional email, name | `users`, `customer_profiles` |
| Wallet PIN (bcrypt hash only), OTP (hash only), staff password (bcrypt) | `customer_profiles` or `wallets`, `otp_codes`, `users` |
| Payment and wallet records (amounts, references, channel; any payer number is kept masked or not at all) | `payments`, `payment_attempts`, `wallet_ledger_entries` |
| Charging history (station, connector, energy, times) | `charging_sessions`, `receipts` |
| IP address and device details in logs | `audit_logs`, request logs |
| **Not stored:** customer coordinates (used for the nearby query only), NexPay private key, plain OTP or PIN | - |

## Unknowns and risks

- **Columns beyond the plan are not final.** Task 4 may add what its tests need; this report lists only what other
  tasks already rely on. If a name here differs from Task 4's migration, the migration is authoritative and this
  report should be corrected.
- **Immutable ledger by trigger.** A trigger protects against application mistakes and ordinary SQL, not against a
  database superuser. Backups, restricted roles and `Verify` (ledger sum equals balance) are the other controls.
- **Partial-index stuck sessions.** A session that never leaves `reconciliation_pending` blocks its connector. An
  admin action to resolve it (with an audit row) is required; the plan has the alert but the resolution endpoint
  should be confirmed in Task 18.
- **Growth.** `charger_events` and `charger_meter_values` grow with every message (a meter sample every few seconds
  per charging session). No retention or partitioning is planned for the pilot; set a retention rule before many sites.
- **Retention periods** for personal data, receipts and audit logs are undecided (owner and counsel); ledger and
  receipts likely must be kept for tax purposes, which conflicts with erasure requests and needs a documented rule.
- **PostGIS migration untested locally.** Until the extension exists, only the `earthdistance` branch of `0002` runs.
- **PIN location.** Whether the PIN state lives on `customer_profiles` or `wallets` is open and affects the Task 6 tests.
- **Payer phone.** The payer's mobile-money number can differ from the account phone. What is stored (full, masked or
  none) is undecided; NexPay keeps its own record, and Ijwi stores none (`docs/01`).
- **Fee accounting.** NexPay's charge on a top-up is not a column in the plan; keep the raw transaction in
  `payment_attempts` so finance can reconcile (`docs/01`).
