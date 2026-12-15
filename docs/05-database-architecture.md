# 05 - Database architecture

Phase 0 report. Date: 2026-12-14. Source: plan Task 4 (table list, constraints, schema tests), the spec, and the
column decisions made for this stretch (section 4). Task 4 has since built the schema
(`backend/migrations/0001_core.sql`, `0002_spatial.go`); the migration is authoritative, and this report was corrected
to match it (section 4b lists the column names other tasks should use).

## 1. Principles

- **PostgreSQL 18**, one private dev instance on `:5436`; migrations by goose: `0001_core.sql` (all tables, keys,
  checks, indexes) and `0002_spatial.go` (a Go migration for the spatial index).
- **Keys:** UUID v7 everywhere (`uuid primary key default uuidv7()`, PostgreSQL 18 built-in), except the append-only
  ledger and event tables, which use `bigint generated always as identity`: `wallet_ledger_entries`, `charger_events`,
  `charger_meter_values`, `payment_webhooks`, `audit_logs`.
- **Money** is `bigint` whole RWF; **energy** is `bigint` Wh; power is `bigint` W. No `float`, `real`, `numeric` for
  either. The only non-integer columns are `stations.lat`/`lng` (`double precision`) and the nameplate rating
  `chargers.rated_kw` (`numeric(7,2)`, so 7.4 kW and 11 kW units fit); `TestMoneyAndEnergyColumnsAreBigint` enforces this. Basis points (`VATBps`, `RevenueShareBps`) are integers (1800 = 18 %).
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
| `users` | account: `phone` (unique, E.164-checked), optional `email` (`citext`, unique), `role` (one of 8: `super_admin`, `enebula_admin`, `operations_manager`, `station_manager`, `partner_admin`, `partner_staff`, `customer`, `support_agent`), `password_hash` (staff, bcrypt cost 12), `suspended` + `suspended_at`, `last_login_at`; at least one of phone/email |
| `customer_profiles` | customer details: `full_name`, wallet PIN state (`pin_hash`, `pin_failed_attempts`, `pin_locked_at`, `pin_updated_at`); keyed by `user_id` |
| `refresh_tokens` | `token_hash` (SHA-256, `bytea`, 32 bytes), `family_id` for reuse detection, `expires_at` (30 days), `used_at` (rotated), `revoked_at` |
| `otp_codes` | `code_hash`, `phone`, `expires_at` (5 minutes), `attempts` (max 5, in code), `consumed_at` |

### Tenancy
| Table | Holds |
|---|---|
| `organizations` | operators and hotel partners (e.g. Dove Hotel): `name` (unique), `kind` (`operator`, `partner`), `enabled` |
| `organization_members` | user, organization, role within it; the basis of tenant scoping on every partner query |

### Network (stations to connectors)
| Table | Holds |
|---|---|
| `stations` | `organization_id`, `name` (unique per organization), `address`, `description`, `lat`, `lng` (plain columns, range-checked), `opening_hours`, `amenities text[]`, `enabled`; plus `geog` from `0002` when PostGIS is present |
| `station_photos` | image references for a station |
| `chargers` | one physical unit: `station_id`, `identity` (the OCPP charge-point id, unique), `name`, `protocol` (`ocpp1.6`, `ocpp2.0.1`, `simulator`), `is_simulated`, `rated_kw`, `enabled`, BootNotification fields (`vendor`, `model`, `serial_number`, `firmware_version`, `last_boot_at`), `last_seen_at`, `connected` |
| `charger_credentials` | per-charger OCPP password, bcrypt, shown once at creation |
| `charger_connections` | connection history: connected/disconnected times, remote address, protocol version negotiated |
| `charger_events` | every inbound and outbound OCPP call and gateway event (`auth_failed`, `meter_anomaly`): `charger_id` (NULL for an unknown identity), `charger_identity`, `direction` (`in`/`out`), `action`, `message_type` (2/3/4), `message_id`, `payload jsonb`, `error_code`, `session_id`, `simulated`; `bigint` identity |
| `charger_meter_values` | persisted `MeterValues` samples: `connector_no`, `ocpp_tx_id`, `session_id`, `sampled_at`, `measurand`, `value` + `unit` (`Wh` or `W`), `simulated`; unique `NULLS NOT DISTINCT (charger_id, connector_no, ocpp_tx_id, sampled_at, measurand)` for dedupe; `bigint` identity |
| `connectors` | connector number, `ConnectorType` (`GBT_AC`, `GBT_DC`, `CCS2`, `TYPE2`, `CHADEMO`), `enabled`, `ocpp_status`, `ocpp_error`, `status_updated_at` |
| `qr_tokens` | `kind` (`station` or `connector`), target in `station_id` or `connector_id` (checked against kind), `token_hash` (SHA-256, `bytea`, unique), `revoked_at`; one live token per target (partial unique index) |
| `maintenance_records` | `charger_id`, optional `connector_id` (NULL = whole charger), `title`, `notes`, `opened_at`, `closed_at`; an open record (`closed_at IS NULL`) makes a connector `unavailable` and blocks authorization |

### Pricing
| Table | Holds |
|---|---|
| `tariffs` | `name`, `scope` (`connector`, `station`, `organization`) and exactly one of `connector_id`/`station_id`/`organization_id`; at most one tariff per target |
| `tariff_versions` | immutable (trigger: only `valid_to` may change) versions with `valid_from`/`valid_to`: `sell_per_kwh`, `vat_bps`, `tax_inclusive`, `max_session_minutes`, `max_session_wh` (both required, > 0) |
| `partner_agreements` | per partner organization: `buy_per_kwh`, `host_fee_per_session`, `revenue_share_bps`, `valid_from`/`valid_to`; the active row feeds `tariff.Resolve` |

### Money
| Table | Holds |
|---|---|
| `wallets` | one per customer (`user_id` unique): `balance bigint not null`, with `CHECK (balance >= 0)` |
| `wallet_ledger_entries` | append-only entries (trigger rejects UPDATE, DELETE, TRUNCATE): `type` (`deposit`, `charge`, `refund`, `reversal`, `adjustment`), signed `amount` (sign checked per type), `balance_after >= 0`, globally unique `idempotency_key`, optional `payment_id`, `session_id`, `reverses_entry_id` (required for, and only for, reversals; unique), `note`, `created_by` |
| `wallet_holds` | a reservation against a wallet for one session (`session_id` unique): `amount > 0`, `consumed` (0..amount), unique `idempotency_key`, `released_at`; remaining = amount - consumed |
| `payments` | one top-up: unique `reference` (`EBC-` + 10 of `[A-Z0-9]`), `provider`, `provider_ref` (unique per provider), `channel` (`mtn_momo`, `airtel_money`), `amount`, `status`, unique `idempotency_key`, `failure_code`, `status_changed_at`, `last_checked_at` |
| `payment_attempts` | each provider call: `idempotency_key` (unique), `requested_at`, `responded_at`, `http_status`, `outcome`, `provider_status`, `failure_code`, `raw_response jsonb` (fees, codes) |
| `payment_webhooks` | each webhook: `event_id` claimed once (globally unique), `provider`, `event_type`, `reference`, `payment_id` (may be NULL until linked), `payload`, `processed_at`, `outcome`; `bigint` identity |

### Charging
| Table | Holds |
|---|---|
| `charging_sessions` | see section 3 |
| `charging_authorizations` | the one-use `id_tag` (16 lowercase hex, unique), `session_id` (unique), `user_id`, `connector_id`, `charger_id`, `idempotency_key` (unique per user), `expires_at` (2 minutes), `used_at`, `tariff_snapshot`, `hold_amount` |

### Documents and operations
| Table | Holds |
|---|---|
| `receipts` | one per completed session (`session_id` unique): `number` (unique), `user_id`, `station_id`, `connector_id`, frozen `station_name`/`connector_label`, `started_at`, `stopped_at`, `energy_wh`, `duration_seconds`, `unit_price_per_kwh` (from the snapshot), `vat_bps`, `vat_rwf`, `total_rwf`, `payment_reference` (`WLT-<settlement entry id>`), `payment_method`, `settlement_entry_id`, `issued_at`; added by `0015`: `subtotal_rwf` (total = subtotal + vat), `connector_no`, `station_address`, `customer_phone_masked`, `simulated`, `unbilled_rwf`; immutable (UPDATE, DELETE, TRUNCATE refused by triggers) |
| `receipt_counters` | `(year int primary key, last_value bigint)` per Kigali year, row-locked to issue gap-free numbers `ENB-<YYYY>-<6 digits>` |
| `notifications` | `kind` (`alert`, `message`), `code` (`unresolved_session`, `unbilled_shortfall`, `lost_contact`, ...), `severity`, `message`, `data jsonb`, optional `user_id`/`organization_id`/`session_id`/`charger_id`, `dedupe_key` (unique, makes `alerts.Raise` idempotent), `read_at`, `resolved_at`, `resolved_by` |
| `audit_logs` | `actor_id` (NULL = system), `actor_role`, `action`, `target`, `detail jsonb`, `ip`, `request_id`; written in the same transaction as the privileged action; `bigint` identity |

Also: the sequence `ocpp_transaction_seq` (OCPP transaction ids) and goose's own version table.

## 3. `charging_sessions`

Columns named by the plan: `user_id`, `connector_id`, `state`, `ocpp_tx_id`, `meter_start_wh`, `energy_wh`, `cost_rwf`,
`unbilled_rwf`, `tariff_snapshot jsonb`, `stop_reason`, `started_at`, `stopped_at`. Added for this stretch:
`settlement_entry_id bigint` (FK to the ledger) and `power_w bigint not null default 0` (section 4), plus
`state_changed_at` (timeouts: 60 s start, interrupted grace), `meter_stop_wh`, `last_meter_at`, `simulated`.
`ocpp_tx_id` is `integer`, unique, drawn from `ocpp_transaction_seq` (`AS integer`, the OCPP 1.6 wire type).
`stop_reason` is free text (a `StopReason` or the charger's own OCPP reason).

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

### 4b. Naming decisions made in Task 4

- The ledger's idempotency column is `wallet_ledger_entries.idempotency_key` (not `key`); it is globally unique.
- The wallet PIN lives on `customer_profiles` (keyed by `user_id`), not on `wallets`.
- Token and QR hashes are raw SHA-256 `bytea` (32 bytes, checked); OTP `code_hash` is `text`.
- Payments store the amount in `payments.amount` (whole RWF).
- `0002` marks extensions it creates with a comment and its down drops only those; the dev cluster installs `cube`
  and `earthdistance` up front (they need a superuser), so they survive a down there.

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
| Payment status vocabulary | `CHECK (status IN ('pending','successful','failed','cancelled','expired','reversed','refunded'))` | `TestPaymentStatusChecked` (and Task 10) |
| Session state vocabulary | `CHECK` on the 12 states | `TestSessionStateChecked` (and Task 14 `TestTransitionTable`) |
| Webhook event claimed once | unique `payment_webhooks.event_id` | `TestWebhookEventIdUnique` (and Task 10) |
| Ledger sign per type, reversal target | checks on `wallet_ledger_entries` | `TestLedgerEntrySignMatchesType` |
| Hold bounds | `amount > 0`, `0 <= consumed <= amount`, one hold per session | `TestWalletHoldBounds` |
| Authorization id_tag and idempotency | unique `id_tag` (16 hex), unique `(user_id, idempotency_key)` | `TestChargingAuthorizationUniques` |
| Receipt per session, unique number | unique `session_id`, unique `number`, `receipt_counters` keyed by year | `TestReceiptUniques` |
| Meter samples de-duplicated | unique `NULLS NOT DISTINCT` key on `charger_meter_values` | `TestMeterValuesDeduplicated` |
| QR token hash unique, one live per target | unique `token_hash`, partial unique indexes | `TestQRTokenConstraints` |
| Roles, unique phone/email | role check, unique phone (E.164), unique `citext` email | `TestUserConstraints` |
| Protocol and connector vocabularies | checks on `chargers.protocol`, `connectors.type` | `TestChargerAndConnectorVocabulary` |
| Tariff versions immutable | trigger; only `valid_to` may change | `TestTariffVersionsImmutable` |
| Integer money and energy | column types | `TestMoneyAndEnergyColumnsAreBigint` |
| No cascading delete of financial rows | FKs `ON DELETE RESTRICT` | `TestFinancialForeignKeysRestrict` |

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
`charging_sessions(user_id, created_at)` and `(connector_id) WHERE active` (the partial unique index);
`charger_events(charger_id, id)` and `charger_meter_values(charger_id, sampled_at)` (and a session reference) for history
views; `chargers(last_seen_at)` for the monitor; `qr_tokens(token_hash)`; `refresh_tokens(token_hash)`;
`tariffs` unique per target and `tariff_versions(tariff_id, valid_from)` for `Resolve`; `audit_logs(created_at)`; a GiST index on the station location.

## 8. Personal data held (feeds the privacy page, `docs/03`)

| Data | Table |
|---|---|
| Phone number, optional email, name | `users`, `customer_profiles` |
| Wallet PIN (bcrypt hash only), OTP (hash only), staff password (bcrypt) | `customer_profiles`, `otp_codes`, `users` |
| Payment and wallet records (amounts, references, channel; any payer number is kept masked or not at all) | `payments`, `payment_attempts`, `wallet_ledger_entries` |
| Charging history (station, connector, energy, times) | `charging_sessions`, `receipts` |
| IP address and device details in logs | `audit_logs`, request logs |
| **Not stored:** customer coordinates (used for the nearby query only), NexPay private key, plain OTP or PIN | - |

## Unknowns and risks

- **The migration is authoritative.** If a name here ever differs from `0001_core.sql`, correct this report.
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
- **Payer phone.** The payer's mobile-money number can differ from the account phone. What is stored (full, masked or
  none) is undecided; NexPay keeps its own record, and Ijwi stores none (`docs/01`).
- **Fee accounting.** NexPay's charge on a top-up is not a column in the plan; keep the raw transaction in
  `payment_attempts` so finance can reconcile (`docs/01`).
