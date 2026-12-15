# Admin API

Every route under `/api/v1/admin`, for the web console. The paths below omit the `/api/v1` prefix. Each route in this
file is checked against the running router by `TestAdminAPIDoc_ListsEveryRoute`.

## Conventions

- **Auth**: `Authorization: Bearer <access token>` from `POST /api/v1/auth/staff/login {"email","password"}`. That reply
  and `GET /auth/me` carry the user's `role`, `org_id` and `permissions`; use `permissions` to hide controls.
- **Success**: `{"data": ..., "meta": ...}`. `meta` is present on lists only.
- **Error**: `{"error": {"code": "reason_required", "message": "...", "request_id": "..."}}`. Branch on `code`.
- **Paging** (where marked *paged*): `?limit=` (default 20, max 100) `&offset=`; reply `meta: {"total", "limit", "offset"}`.
- **Types**: money is whole RWF, energy whole Wh, ids are UUID strings unless shown as numbers, times are RFC 3339.
  Samples write `"uuid"` for an id. `x | null` means the field is always present and may be null.
- **Request bodies** are strict JSON: an unknown field is `400`.
- **Phones** are always masked (`+25078*****01`). Search by the number the customer gives you.
- **Reason**: every POST/PATCH in part 1 needs `"reason"` (3 to 200 characters after trimming), kept in the audit trail.
  Without it: `422 reason_required`. Part 2 (network and tariff setup) is audited too, but takes no reason and
  refuses the field.

### Who sees what

| Permission | Roles |
|---|---|
| `chargers:read` | super_admin, enebula_admin, operations_manager, support_agent, station_manager, partner_admin, partner_staff |
| `chargers:control` | super_admin, enebula_admin, operations_manager, station_manager |
| `stations:write`, `tariffs:write`, `finance:read`, `audit:read` | super_admin, enebula_admin, operations_manager |
| `customers:read` | super_admin, enebula_admin, operations_manager, support_agent |
| `wallet:adjust`, `orgs:write` | super_admin, enebula_admin |

Customers get `403` on every admin route. station_manager, partner_admin and partner_staff see only their own
organization: another organization's item answers `404`, like one that does not exist. Routes marked **network** are for
Enebula staff only (`403` for those three roles).

### Errors any route can return

| Status | code | When |
|---|---|---|
| 400 | `bad_request`, `invalid_body`, `validation_error`, `invalid_pagination` | malformed JSON, unknown field, bad value or query parameter |
| 401 | `unauthorized` | missing, expired or outdated token: refresh or sign in |
| 403 | `forbidden`, `account_suspended`, `password_change_required` | missing permission; the signed-in account is suspended; it still has a temporary password (`POST /auth/password` first) |
| 404 | `not_found` | unknown, malformed or out-of-scope id |
| 422 | `reason_required`, `validation_error` | missing reason; a value that is not acceptable |
| 500 | `internal_error` | our fault; show the `request_id` |

# Part 1. Console

## Dashboard

### `GET /admin/dashboard`

`chargers:read`, network. Today and this month are Africa/Kigali periods. Revenue is what completed sessions charged,
never top-up volume; revenue and energy count on the day the session was settled.

**The revenue fields are `null` for a caller without `finance:read`** (support_agent): hide the card, do not show 0.
Sessions on simulated chargers and payments through the simulator are left out of every figure here and shown only in
`simulated`.

```json
{"data": {
  "as_of": "2026-12-14T10:00:00Z", "timezone": "Africa/Kigali",
  "day_start": "2026-12-13T22:00:00Z", "month_start": "2026-11-30T22:00:00Z",
  "stations": 2,
  "chargers": {"total": 2, "online": 1, "offline": 1},
  "connectors": {"total": 4, "available": 1},
  "active_sessions": 1,
  "energy_today_wh": 1234, "revenue_today_rwf": 432, "revenue_month_rwf": 1482,
  "customers": 2, "failed_payments_today": 1,
  "simulated": {"active_sessions": 0, "energy_today_wh": 0, "revenue_today_rwf": 0, "revenue_month_rwf": 0,
    "failed_payments_today": 0},
  "alerts": {"open": 1, "latest": [{"...": "an Alert, see Alerts; at most 5"}]},
  "daily": [{"date": "2026-12-14", "sessions": 1, "energy_wh": 1234, "revenue_rwf": 432,
    "simulated": {"sessions": 0, "energy_wh": 0, "revenue_rwf": 0}}]
}}
```

`daily` is the last 14 Kigali days, oldest first, today last; a day without sessions is all zero. Its `revenue_rwf`
fields are `null` without `finance:read` too.

## Fleet (chargers with health)

### `GET /admin/fleet`

`chargers:read`, paged. Filter: `?station_id=uuid`. Returns a list of FleetCharger.

### `GET /admin/fleet/:id`

`chargers:read`. Returns one FleetCharger:

```json
{"data": {
  "id": "uuid", "station_id": "uuid", "identity": "DOVE-01", "name": "Lobby", "protocol": "ocpp1.6",
  "is_simulated": false, "rated_kw": 7, "enabled": true,
  "vendor": "string | null", "model": "string | null", "serial_number": "string | null",
  "firmware_version": "string | null", "last_boot_at": "time | null", "last_seen_at": "time | null",
  "connected": true, "created_at": "time", "updated_at": "time",
  "station_name": "Dove Station", "organization_id": "uuid", "online": true, "active_sessions": 1,
  "connectors": [{
    "id": "uuid", "charger_id": "uuid", "connector_no": 1, "type": "GBT_AC", "max_power_kw": 7,
    "enabled": true, "ocpp_status": "Available", "ocpp_error": null, "status_updated_at": "time | null",
    "created_at": "time", "updated_at": "time", "effective_status": "available"
  }]
}}
```

Show `online` and `effective_status`, not `connected` and `ocpp_status` (the raw values behind them).
`effective_status`: `available`, `occupied`, `reserved`, `preparing`, `charging`, `finishing`, `offline`, `faulted`,
`unavailable`.

## Charger commands

All need `chargers:control`, within the caller's organization.

### `POST /admin/chargers/:id/remote-start`

Sends the start of a session the customer has **already authorized** on this charger. The console cannot start a charge
for a customer who has not.

Request `{"reason": "App crashed", "session_id": "uuid"}`. Reply `202`:

```json
{"data": {"charger_id": "uuid", "session_id": "uuid", "state": "start_requested"}}
```

Errors: `422 session_required`, `404 session_not_found`, `409 not_startable`, `409 customer_suspended` (suspended since
authorizing), `503 charging_unavailable`.

### `POST /admin/chargers/:id/remote-stop`

Request `{"reason": "Customer called", "session_id": "uuid", "connector_no": 1}`. Both selectors are optional; give one
when several sessions are charging. Reply `202`:

```json
{"data": {"charger_id": "uuid", "session_id": "uuid", "state": "stop_requested"}}
```

`state` can already be `stopping`. Stopping a session that was already asked to stop is accepted: no second command goes
out, and the reason is added to the audit trail. The session is `completed`, and charged, only when the charger confirms: poll
`GET /admin/sessions/:id` or listen to the realtime session topic.
Errors: `409 no_active_session`, `409 session_required`, `409 not_stoppable`, `503 charging_unavailable`.

### `POST /admin/chargers/:id/reset`

Request `{"reason": "Frozen screen", "hard": false}` (`hard` optional, default false).

### `POST /admin/chargers/:id/change-availability`

Request `{"reason": "Maintenance", "connector_no": 1, "available": false}`. `available` is required; `connector_no` 0 or
absent is the whole charger.

Reset and change-availability reply alike:

```json
{"data": {"charger_id": "uuid", "status": "accepted"}}
```

`200 accepted`. `202` with `"status": "outcome_unknown"`: the charger did not answer in time and may still obey; tell
the user to check its status rather than to retry at once. Errors: `409 charger_rejected`, `409 charger_offline`,
`502 command_failed`, `503 controller_unavailable`.

## Sessions and receipts

### `GET /admin/sessions`

`chargers:read`, paged, newest first. Filter: `?state=` one of `active` (everything not finished), `created`,
`payment_pending`, `authorized`, `start_requested`, `starting`, `charging`, `stop_requested`, `stopping`, `completed`,
`failed`, `interrupted`, `reconciliation_pending`. `?format=csv` downloads up to 10,000 rows (see CSV). Returns a list
of Session.

### `GET /admin/sessions/:id`

`chargers:read`. Returns one Session:

```json
{"data": {
  "id": "uuid", "state": "completed", "user_id": "uuid", "customer_phone": "+25078*****01",
  "station_id": "uuid", "station_name": "Dove Station", "charger_id": "uuid", "charger_identity": "DOVE-01",
  "connector_id": "uuid", "connector_no": 1, "ocpp_tx_id": 1001,
  "energy_wh": 1234, "cost_rwf": 432, "unbilled_rwf": 0, "stop_reason": "admin",
  "receipt_id": "uuid", "receipt_number": "ENB-2026-000001", "simulated": false,
  "started_at": "time | null", "stopped_at": "time | null", "created_at": "time"
}}
```

`ocpp_tx_id`, `stop_reason`, `receipt_id` and `receipt_number` can be null. The customer paid
`cost_rwf - unbilled_rwf`.

### `POST /admin/sessions/:id/resolve`

`wallet:adjust`. Ends a session in `reconciliation_pending` (its charger went silent).

```json
{"reason": "Meter read on site", "action": "settle", "final_energy_wh": 1234}
```

- `settle`: charge up to `final_energy_wh`, the session's total energy (not the charger's meter register). Required, at
  least the recorded `energy_wh`, at most 1,000,000. Never takes more than the session's wallet hold. When the charger's
  own final reading is already stored, that reading is used: `final_energy_wh` may be left out, and a different value is
  refused with `409 final_energy_mismatch`, whose error object also carries `charger_energy_wh` (offer it to the user).
- `release`: charge nothing more. What was already billed stays. Omit `final_energy_wh`.

Replies `200` with the Session, now `completed` (`stop_reason` `admin_settled` or `admin_released`).
Errors: `422 invalid_action`, `422 final_energy_required`, `422 final_energy_below_recorded`,
`409 final_energy_mismatch`, `409 not_reconciliation_pending`, `409 no_hold` (release it instead),
`404 session_not_found`. If the charger's own reading arrives later and differs, a `late_stop_transaction` alert gives
both figures.

### `GET /admin/receipts/:id`

`chargers:read`.

```json
{"data": {
  "id": "uuid", "number": "ENB-2026-000001", "session_id": "uuid",
  "customer": {"phone_masked": "+25078*****01"},
  "station": {"name": "Dove Station", "address": "KN 3 Ave"}, "connector": {"number": 1},
  "started_at": "time", "ended_at": "time", "duration_s": 1800, "energy_wh": 1234,
  "unit_price_rwf_kwh": 350, "subtotal_rwf": 432, "vat_rwf": 0, "vat_bps": 0, "total_rwf": 432,
  "payment_reference": "WLT-42", "payment_method": "Prepaid wallet", "fiscal_status": "not_ebm", "simulated": false
}}
```

## Alerts

### `GET /admin/alerts`

`chargers:read`, paged, newest first. `?resolved=false` (default, open alerts) or `true`. Organization roles see the
alerts about their own stations, chargers, connectors and sessions. Returns a list of Alert:

```json
{"data": [{
  "id": "uuid", "code": "reconciliation_pending", "severity": "warning", "message": "string",
  "subject_id": "session:uuid", "session_id": null, "charger_id": null, "organization_id": null,
  "created_at": "time", "resolved_at": "time | null", "resolved_by": "uuid | null"
}], "meta": {"total": 1, "limit": 20, "offset": 0}}
```

Link from `subject_id` (`session:`, `payment:`, `charger:`... then the id); the three id fields are usually null.
`severity`: `info`, `warning`, `critical`. The codes are listed in `docs/safety-policy.md` section 7.

### `POST /admin/alerts/:id/acknowledge`

`chargers:control`. Request `{"reason": "Checked on site"}`. Replies `200` with the Alert, `resolved_at` set.
Error: `409 already_acknowledged`. If the problem happens again, a new alert opens.

## Customers

### `GET /admin/customers`

`customers:read`. `?q=` a phone in any spelling or its first digits, or part of a name or email; empty lists the newest.
Not paged: at most 100, `meta: {"total", "limit"}` where `total` is the number returned.

```json
{"data": [{
  "id": "uuid", "phone": "+25078*****01", "email": "string | null", "full_name": "string",
  "suspended": false, "balance_rwf": 4568, "created_at": "time"
}], "meta": {"total": 1, "limit": 100}}
```

### `GET /admin/customers/:id`

`customers:read`. The latest 20 of each list. `wallet` is null when there is none.

```json
{"data": {
  "customer": {
    "id": "uuid", "phone": "+25078*****01", "email": null, "full_name": "string", "suspended": false,
    "balance_rwf": 4568, "created_at": "time", "suspended_at": "time | null", "last_login_at": "time | null",
    "phone_verified_at": "time | null", "has_password": true, "must_change_password": false,
    "sign_in_locked_until": "time | null",
    "pin": {"has_pin": true, "locked": false}
  },
  "wallet": {"id": "uuid", "balance_rwf": 4568, "held_rwf": 0, "available_rwf": 4568},
  "ledger": [{
    "id": 42, "type": "adjustment", "amount_rwf": -500, "balance_after_rwf": 4568, "note": "string",
    "payment_id": "uuid | null", "session_id": "uuid | null", "reverses_entry_id": "number | null",
    "created_by": "uuid | null", "created_at": "time"
  }],
  "sessions": [{"...": "a Session"}],
  "payments": [{
    "id": "uuid", "reference": "EBC-AB12CD34EF", "provider": "nexpay", "channel": "mtn_momo", "amount_rwf": 5000,
    "credited_rwf": "number | null", "status": "successful", "failure_code": "string | null",
    "phone": "+25078*****01", "created_at": "time", "status_changed_at": "time"
  }]
}}
```

Ledger `type`: `deposit`, `charge`, `refund`, `adjustment`, `reversal`. Payment `status`: `pending`, `successful`,
`failed`, `cancelled`, `expired`, `reversed`, `refunded`.

### `POST /admin/customers/:id/wallet/adjust`

`wallet:adjust`, network. Header `Idempotency-Key` (1 to 128 visible ASCII characters): generate one per form, and keep
it when retrying. Request `{"amount": -500, "reason": "Duplicate credit"}`; `amount` is non-zero, negative debits.
The customer sees the entry as "Adjustment by Enebula support", never the reason.

```json
{"data": {"entry": {"...": "a ledger entry"}, "balance_rwf": 4068, "replayed": false}}
```

`201` when applied; `200` with `"replayed": true` for a repeat of the same request (the original entry).
Errors: `422 idempotency_key_required`, `409 idempotency_conflict` (key already used with another amount or reason),
`409 insufficient_funds`: a debit may take at most the **available** balance, never money held for a charging session.
There is no override; wait for the session to end. The error then carries both amounts:

```json
{"error": {"code": "insufficient_funds", "message": "string", "request_id": "string", "held_rwf": 3000,
  "available_rwf": 2000}}
```

### `POST /admin/customers/:id/suspend`

`wallet:adjust`, network. Request `{"reason": "Fraud check"}`. Signs the customer out everywhere and blocks the account.
Reply `{"data": {"id": "uuid", "suspended": true}}`. Error: `409 already_suspended`.

### `POST /admin/customers/:id/unsuspend`

`wallet:adjust`, network. Request `{"reason": "Resolved"}`. Reply `{"data": {"id": "uuid", "suspended": false}}`.
Error: `409 not_suspended`.

### `POST /admin/customers/:id/pin/reset`

`customers:read` and `wallet:adjust`, network. Request `{"reason": "Forgot PIN, identity checked"}`. Clears the wallet
PIN and its lock; the customer sets a new one in the app.

```json
{"data": {"id": "uuid", "pin": {"has_pin": false, "locked": false}}}
```

### `POST /admin/customers/:id/password/reset`

`customers:read` and `wallet:adjust`, network. Request `{"reason": "Forgot password, identity checked"}`. Sets a random
temporary password, lifts a sign-in lock and signs the customer out on every device. The password is in this one reply
(`Cache-Control: no-store`) and nowhere else: show it once, to be read to the customer. They must choose their own at the
next sign-in (`403 password_change_required` until then). Check who the caller is first; the reason is audited.

```json
{"data": {"id": "uuid", "temporary_password": "string"}}
```

## Finance

### `GET /admin/finance/summary`

`finance:read`, network. `?from=` and `?to=`: `YYYY-MM-DD` (Kigali days, both included) or RFC 3339 times (`to`
excluded); both optional. `?format=csv`.

```json
{"data": {
  "from": "time | null", "to": "time | null",
  "payment_volume_rwf": 5000, "successful_payments": 1,
  "refunds_rwf": 0, "refunded_payments": 0, "refunds_not_reversed_rwf": 0,
  "recognized_revenue_rwf": 432, "completed_sessions": 1, "energy_wh": 1234, "unbilled_rwf": 0,
  "billed_unfinished_rwf": 0, "opening_billed_unfinished_rwf": 0,
  "adjustment_credits_rwf": 0, "adjustment_debits_rwf": 0, "other_movements_rwf": 0,
  "opening_liability_rwf": 0, "closing_liability_rwf": 4568,
  "wallet_liabilities_rwf": 4568, "wallets": 1,
  "simulated": {
    "payment_volume_rwf": 0, "successful_payments": 0,
    "refunds_rwf": 0, "refunded_payments": 0, "refunds_not_reversed_rwf": 0,
    "recognized_revenue_rwf": 0, "completed_sessions": 0, "energy_wh": 0, "unbilled_rwf": 0,
    "billed_unfinished_rwf": 0, "opening_billed_unfinished_rwf": 0, "net_wallet_rwf": 0
  }
}}
```

All amounts are positive or zero, except `other_movements_rwf` and `simulated.net_wallet_rwf`, which are signed. Each
movement counts on the date it was written to the wallet ledger, so a closed month never changes: a December refund of a
November top-up is a December refund, and November's volume stays.

| Field | Meaning |
|---|---|
| `payment_volume_rwf`, `successful_payments` | top-ups credited to wallets in the period. Never label this revenue |
| `refunds_rwf`, `refunded_payments` | top-ups refunded by the provider and taken back out of the wallet in the period |
| `refunds_not_reversed_rwf` | refunded by the provider in the period but **not** taken back (the customer had spent it). Not part of `refunds_rwf`, and not in the sum below: no wallet moved |
| `recognized_revenue_rwf`, `completed_sessions`, `energy_wh`, `unbilled_rwf` | sessions settled in the period; `unbilled_rwf` is not part of the revenue |
| `billed_unfinished_rwf` | already taken from wallets for sessions not yet settled at the end of the period; not revenue yet |
| `opening_billed_unfinished_rwf` | the same, at the start of the period (0 without `from`) |
| `adjustment_credits_rwf`, `adjustment_debits_rwf` | staff wallet adjustments, up and down |
| `other_movements_rwf` | any other ledger entry, net; normally 0 |
| `opening_liability_rwf`, `closing_liability_rwf` | what all wallets held at the start and at the end of the period |
| `wallet_liabilities_rwf`, `wallets` | what all wallets hold **now**; the period does not change it. Equals `closing_liability_rwf` without `to` |
| `simulated` | simulated sessions and simulator payments, left out of every flow above. `net_wallet_rwf` is what they left in the wallets, which the liability figures do include |

The figures add up exactly:

```
closing_liability = opening_liability
  + payment_volume - refunds
  - recognized_revenue - (billed_unfinished - opening_billed_unfinished)
  + adjustment_credits - adjustment_debits + other_movements
  + simulated.net_wallet
```

In the CSV the simulated rows are named `simulated_<field>`.

### `GET /admin/finance/reconciliation`

`finance:read`, network. `?format=csv`. Not paged: at most `limit_per_reason` (1,000) per reason, and `truncated` is true
when a reason has more (say so on screen). An empty list means the books agree.

```json
{"data": [{
  "reason": "payment_without_credit", "payment_id": "uuid | null", "reference": "string | null",
  "wallet_id": "uuid | null", "expected_rwf": 7000, "actual_rwf": 0
}], "meta": {"total": 1, "checked_at": "time", "truncated": false, "limit_per_reason": 1000}}
```

`reason`: `payment_without_credit`, `credit_without_successful_payment`, `credited_amount_mismatch`,
`refund_not_reversed`, `ledger_balance_mismatch`.

## Audit trail

### `GET /admin/audit-logs`

`audit:read`, paged, newest first. Filters, all exact: `?actor_id=uuid`, `?action=wallet.adjust`,
`?target=session:uuid`, and `?from=`, `?to=` as in Finance.

```json
{"data": [{
  "id": 7, "actor_id": "uuid | null", "actor_role": "string | null", "action": "wallet.adjust",
  "target": "user:uuid", "detail": {"reason": "string"}, "created_at": "time"
}], "meta": {"total": 1, "limit": 20, "offset": 0}}
```

A null `actor_id` is the system. `detail` varies by action. For `session.stop` the staff text is `detail.note`.

## Staff accounts

### `GET /admin/users`

`orgs:write`, network, paged. Every staff account by name: Enebula's own team (`organization_id` null) and the staff of
organizations. Customers are not included. Filters: `?q=` (part of the name, email or organization), `?role=`,
`?status=active|suspended`.

```json
{"data": [{"id": "uuid", "email": "agent@enebula.example", "full_name": "Support Agent", "role": "support_agent",
  "organization_id": null, "organization_name": null, "suspended": false, "must_change_password": true,
  "password_managed": false, "last_login_at": null, "created_at": "time"}]}
```

`password_managed`: the password comes from `OPS_ADMIN_PASSWORD` and cannot be reset here.

### `GET /admin/users/summary`

`orgs:write`, network. `waiting_first_sign_in` counts the active accounts that never signed in.

```json
{"data": {"total": 4, "suspended": 1, "waiting_first_sign_in": 1, "by_role": {"super_admin": 1, "support_agent": 0}}}
```

### `POST /admin/users`

`orgs:write`, network. Creates any staff account. `organization_id` is required for `partner_admin`, `partner_staff` and
`station_manager`, and refused for the other roles. Only a super_admin creates a super_admin (`403 forbidden`).

```json
{"email": "agent@enebula.example", "full_name": "Support Agent", "role": "support_agent", "reason": "New hire"}
```

Reply `201`: `user` (as in the list) and `initial_password`, shown this once. Error: `409 email_taken`.

### `GET /admin/organizations/:id/members`

`orgs:write`, network, paged. Returns a list of Member (the `user` object below).

### `POST /admin/organizations/:id/members`

`orgs:write`, network. Creates a hotel account. `role`: `partner_admin`, `partner_staff` or `station_manager`.

```json
{"email": "manager@hotel.example", "full_name": "Hotel Manager", "role": "partner_admin", "reason": "Onboarding"}
```

Reply `201`:

```json
{"data": {
  "user": {
    "id": "uuid", "email": "manager@hotel.example", "full_name": "Hotel Manager", "role": "partner_admin",
    "organization_id": "uuid", "suspended": false, "last_login_at": null, "created_at": "time"
  },
  "initial_password": "shown this once"
}}
```

Show `initial_password` once with a copy button and never store it: it cannot be read again. Its
owner must change it at the first sign-in (`403 password_change_required` until then). Error: `409 email_taken`.

### `PATCH /admin/users/:id/role`

`orgs:write`, network. Request `{"role": "support_agent", "reason": "Moved to support"}`. Signs the user out everywhere.

```json
{"data": {"id": "uuid", "from": "customer", "role": "support_agent", "changed": true}}
```

`changed` is false when the user already had the role. Errors: `403 cannot_change_own_role`, `403 forbidden` (only a
super_admin may create or change a super_admin), `409 last_super_admin` (suspended ones do not count),
`409 customer_not_settled` (a customer with a balance, a hold or a session in progress cannot become staff).

### `POST /admin/users/:id/suspend`

`orgs:write`, network. Staff accounts only; a customer is `404` here (use `/admin/customers/:id/suspend`). Request
`{"reason": "Left the company"}`. Signs the user out everywhere and blocks the account. Reply
`{"data": {"id": "uuid", "suspended": true}}`. Errors: `403 cannot_suspend_self`, `403 forbidden` (only a super_admin may
suspend a super_admin), `409 last_super_admin`, `409 already_suspended`.

### `POST /admin/users/:id/unsuspend`

`orgs:write`, network. Same rules. Request `{"reason": "Came back"}`. Reply
`{"data": {"id": "uuid", "suspended": false}}`. Errors: `403 forbidden`, `409 not_suspended`.

### `POST /admin/users/:id/password/reset`

`orgs:write`, network. Staff accounts only (a customer is `404`). Request `{"reason": "Lost password"}`; same reply and
effect as the customer reset. Errors: `403 cannot_reset_own_password`, `403 forbidden` (only a super_admin resets a
super_admin), `409 password_managed` (the operations account: its password is `OPS_ADMIN_PASSWORD`).

## CSV

`?format=csv` works on `GET /admin/sessions`, `GET /admin/finance/summary` and `GET /admin/finance/reconciliation`, with
the same access and filters as the JSON. It is an attachment, so fetch it with the bearer header and save the blob; a
plain link has no token. When rows are missing, the response header `X-Truncated` is `true` (else `false`) and the last
row starts with `TRUNCATED:` and says what is missing; for sessions, ask again with `?offset=`. Text cells starting with
`=`, `+`, `-`, `@`, tab, carriage return or line feed get a leading `'` so a
spreadsheet does not run them (masked phones therefore show as `'+25078...`).

# Part 2. Network and tariff setup

No `reason` here. Creates reply `201`, reads and changes `200`. PATCH fields are all optional. There is no delete:
send `{"enabled": false}`. A duplicate answers `409 conflict`.

## Organizations

### `GET /admin/organizations`

`chargers:read`, paged.

### `GET /admin/organizations/:id`

`chargers:read`. Returns an Organization:

```json
{"data": {"id": "uuid", "name": "Dove Hotel", "kind": "partner", "city": "Kigali", "enabled": true,
  "created_at": "time", "updated_at": "time"}}
```

### `POST /admin/organizations`

`orgs:write`. `kind`: `operator` or `partner`. `city` and `agreement` (an Agreement request, below) are optional; the
reply is the Organization, with `agreement` when one was given.

```json
{"name": "Dove Hotel", "kind": "partner", "city": "Kigali", "agreement": {"model": "revenue_share",
  "revenue_share_bps": 3000, "energy_buy_price_rwf_kwh": 150, "host_fee_per_session_rwf": 0}}
```

### `PATCH /admin/organizations/:id`

`orgs:write`. Request `{"name", "city", "enabled"}`. Returns the Organization.

### `GET /admin/organizations/:id/agreements`

`tariffs:write`. Not paged, no `meta`. Returns a list of Agreement.

### `POST /admin/organizations/:id/agreements`

`tariffs:write`. `model`: `revenue_share`, `host_fee` or `hybrid`. `vat_bps`, `station_id` (one station only),
`valid_from` and `valid_to` are optional. Percentages are basis points: 3000 is 30%.

```json
{"model": "revenue_share", "revenue_share_bps": 3000, "energy_buy_price_rwf_kwh": 150, "host_fee_per_session_rwf": 0,
 "vat_bps": 1800, "station_id": null, "valid_from": null, "valid_to": null}
```

Returns an Agreement:

```json
{"data": {"id": "uuid", "organization_id": "uuid", "station_id": null, "model": "revenue_share",
  "revenue_share_bps": 3000, "energy_buy_price_rwf_kwh": 150, "host_fee_per_session_rwf": 0, "vat_bps": 1800,
  "valid_from": "time", "valid_to": "time | null", "created_by": "uuid | null", "created_at": "time"}}
```

## Stations

### `GET /admin/stations`

`chargers:read`, paged. Filter: `?organization_id=uuid`.

### `GET /admin/stations/:id`

`chargers:read`. Returns a Station:

```json
{"data": {"id": "uuid", "organization_id": "uuid", "name": "Dove Station", "address": "KN 3 Ave", "description": "",
  "lat": -1.9441, "lng": 30.0619, "opening_hours": {"24h": true}, "amenities": ["wifi"], "enabled": true,
  "created_at": "time", "updated_at": "time"}}
```

`opening_hours` is null (not given), `{"24h": true}`, or days `mon` to `sun`:
`{"mon": {"open": "08:00", "close": "22:00"}, "sun": "closed"}`. A day left out is closed.

### `POST /admin/stations`

`stations:write`. `organization_id`, `name`, `lat` and `lng` are required. Returns the Station.

```json
{"organization_id": "uuid", "name": "Dove Station", "address": "", "description": "", "lat": -1.9441, "lng": 30.0619,
 "opening_hours": {"24h": true}, "amenities": [], "enabled": true}
```

### `PATCH /admin/stations/:id`

`stations:write`. The same fields except `organization_id`, which cannot change. `"opening_hours": null` clears them.

### `POST /admin/stations/:id/qr`

`stations:write`. No body. Issues a new QR code and **cancels the previous one**: printed stickers stop working, so
confirm first. Replies with the sticker as `image/png`; with `?format=json`:

```json
{"data": {"url": "https://...", "token": "string"}}
```

## Chargers

For lists with health, prefer `/admin/fleet`.

### `GET /admin/chargers`

`chargers:read`, paged. Filter: `?station_id=uuid`.

### `GET /admin/chargers/:id`

`chargers:read`. Returns a Charger: the FleetCharger without `station_name`, `organization_id`, `online`,
`active_sessions` and the connectors' `effective_status`.

### `POST /admin/chargers`

`stations:write`. `protocol`: `ocpp1.6` (default), `ocpp2.0.1` or `simulator`. `identity` is the OCPP id and never
changes. Connector `type`: `GBT_AC`, `GBT_DC`, `CCS2`, `TYPE2` or `CHADEMO`.

```json
{"station_id": "uuid", "identity": "DOVE-01", "name": "Lobby", "protocol": "ocpp1.6", "is_simulated": false,
 "rated_kw": 7, "enabled": true, "connectors": [{"connector_no": 1, "type": "GBT_AC", "max_power_kw": 7}]}
```

Reply `201`; `ocpp_password` is shown this once:

```json
{"data": {"charger": {"...": "a Charger"}, "ocpp_password": "shown this once"}}
```

### `PATCH /admin/chargers/:id`

`stations:write`. Request `{"name", "protocol", "is_simulated", "rated_kw", "enabled"}`. Returns the Charger.

### `POST /admin/chargers/:id/credentials/rotate`

`stations:write`. No body. The old password stops working and the charger is disconnected: confirm first.

```json
{"data": {"charger_id": "uuid", "ocpp_password": "shown this once"}}
```

## Connectors

### `GET /admin/connectors`

`chargers:read`, paged. Filter: `?charger_id=uuid`.

### `GET /admin/connectors/:id`

`chargers:read`. Returns a Connector: one entry of `connectors` in FleetCharger, without `effective_status`.

### `POST /admin/connectors`

`stations:write`. Request `{"charger_id": "uuid", "connector_no": 2, "type": "CCS2", "max_power_kw": null}`. Returns the
Connector.

### `PATCH /admin/connectors/:id`

`stations:write`. Request `{"type", "max_power_kw", "enabled"}`. Returns the Connector.

### `POST /admin/connectors/:id/qr`

`stations:write`. Like `POST /admin/stations/:id/qr`, for one connector.

## Tariffs

The most specific tariff wins: connector, then station, then organization. Prices live in versions; a version's price
never changes, so add a new version instead.

### `GET /admin/tariffs`

`tariffs:write`, paged. Filters: `?scope=` `connector`, `station` or `organization`, and `?target_id=uuid`.

### `GET /admin/tariffs/:id`

`tariffs:write`. Returns a Tariff with its versions:

```json
{"data": {"id": "uuid", "name": "Hotel rate", "scope": "organization", "target_id": "uuid", "enabled": true,
  "created_at": "time", "updated_at": "time", "versions": [{
    "id": "uuid", "tariff_id": "uuid", "sell_per_kwh": 350, "vat_bps": 1800, "tax_inclusive": true,
    "max_session_minutes": 240, "max_session_wh": 60000, "valid_from": "time", "valid_to": "time | null",
    "created_by": "uuid | null", "created_at": "time"}]}}
```

`versions` is left out when it is empty or not loaded.

### `POST /admin/tariffs`

`tariffs:write`. Request `{"name": "Hotel rate", "scope": "organization", "target_id": "uuid"}`. Returns the Tariff,
which has no price until a version is added. `409 conflict`: the target already has a tariff.

### `PATCH /admin/tariffs/:id`

`tariffs:write`. Request `{"name", "enabled"}`. Returns the Tariff.

### `POST /admin/tariffs/:id/versions`

`tariffs:write`. `tax_inclusive` (default true), `valid_from` (default now) and `valid_to` are optional. Returns the
version.

```json
{"sell_per_kwh": 350, "vat_bps": 1800, "tax_inclusive": true, "max_session_minutes": 240, "max_session_wh": 60000,
 "valid_from": null, "valid_to": null}
```

### `PATCH /admin/tariffs/:id/versions/:versionId`

`tariffs:write`. Closes an open version: `{"valid_to": "2027-01-01T00:00:00Z"}`. Returns the version. Error:
`409 version_closed`.
