# 01 - NexPay integration report

Phase 0 report. Date: 2026-12-14.

Enebula Charge takes mobile-money payments through NexPay, using the integration pattern already running in Ijwi.
This report states exactly what that pattern is, what NexPay itself publishes, and how Enebula differs. It is
the reference for plan Tasks 9 (signed client + fake gateway) and 10 (payments service, webhook, reconciler).

Sources, all read-only, none modified: Ijwi `docs/PAYMENTS.md`, `backend/app/services/payments/{nexpay.py,gateway.py}`,
`backend/app/api/routers/nexpay.py`, `backend/app/models/wallet.py`, `backend/app/utils/phone.py`; NexPay `README.md`,
`backend/docs/MTN_INTEGRATION.md`, `backend/internal/{providers/provider.go,phone/phone.go,openapi/*.go}`. Nothing
here is invented; where a source is silent the item is listed under "Unknowns and risks".

## 1. What NexPay is

NexPay is NexVentures' internal payment system for its own projects (no outside merchants). Projects call a signed
JSON API at `https://pay-api.nexventures.net`; the console and docs are at `pay.nexventures.net`. The same API host
serves sandbox and live; the key decides: `pk_test_...` keys use a simulated provider (no real money), `pk_live_...`
keys use real money and exist only once a project is active with live payments enabled. A key pair belongs to one
environment. **NexPay collects from MTN Mobile Money only (078 / 079).** Airtel exists only as a name: NexPay's phone
package knows the 072 / 073 prefixes and its provider interface mentions Airtel Money as a future adapter, but the
only live adapter registered is `mtn_momo` (`internal/app/app.go`). Enebula therefore cannot collect Airtel through
NexPay; Airtel goes through IntouchPay (plan decision) or is refused.

## 2. Configuration (names are fixed)

| Env var | Meaning |
|---|---|
| `NEXPAY_BASE_URL` | default `https://pay-api.nexventures.net` |
| `NEXPAY_KEY_ID` | `pk_test_...` or `pk_live_...`; not a secret |
| `NEXPAY_PRIVATE_KEY` | path to an Ed25519 PKCS#8 PEM, or the PEM itself (`\n` escapes allowed); a secret, never logged, never in an error message |
| `NEXPAY_WEBHOOK_KEY` | NexPay's webhook public key (base64 of 32 bytes); optional, not a secret; if empty the key is fetched |

The project generates its own key pair; the NexPay CTO or super admin registers the public key (at most two active
keys per environment). Enebula has no key yet: sandbox testing needs a `pk_test_` id and a registered key pair
from the owner's CTO. Until then Enebula runs against its own fake (Task 9).

## 3. Request signing

Every request carries `X-NexPay-Key` (key id), `X-NexPay-Timestamp` (Unix seconds), `X-NexPay-Nonce` (16 random
bytes, base64url without padding) and `X-NexPay-Signature` = base64(Ed25519(signing string)). There is no bearer
token. The signing string is these lines joined with `\n`:

```
nexpay-v1
METHOD
target            path and query exactly as sent on the request line
timestamp
nonce
Idempotency-Key   empty line when there is none
hex(sha256(body)) of the exact body bytes (of nothing when there is no body)
```

The body is serialised once (compact JSON, no spaces); those bytes are hashed and sent. Every POST needs an
`Idempotency-Key` (at most 255 characters); the same key with the same body returns the original result, with a
different body answers 409 `idempotency_conflict`; keys are kept 30 days. NexPay refuses with 401 `unknown_key`,
`revoked_key`, `stale_timestamp` (more than 5 minutes from its clock), `bad_signature` or `replay` (nonce reused
within 10 minutes), and 403 `ip_not_allowed` when the key has an IP allow-list. Errors have the shape
`{"error":{"code","message","request_id"}}`; log the `request_id`.

Ijwi's tests check its signer against NexPay's published test vector (`tests/test_nexpay.py`, lines 42 to 62).
Task 9 copies those constants read-only so the Go signer must reproduce the published signature.

## 4. Endpoints Enebula uses

| Call | Detail |
|---|---|
| `POST /api/v1/payments` | Body `{amount, phone, reference, description, callback_url}`. `amount` is a positive whole number of francs (RWF has no minor unit). `phone` is an MSISDN such as `250788123456` (NexPay also accepts `0788123456`). `reference` is yours, at most 100 characters, unique per merchant and type. `description` is shown to the customer, at most 160 characters. `callback_url` is optional (HTTPS in live). Answers **201** with a Transaction in status `PENDING`. `POST /api/v1/collections` is an alias. |
| `GET /api/v1/payments/{id}` | The current Transaction. Used by the reconciler and by status checks. |
| `GET /api/v1/webhook-public-key` | Unauthenticated. `{"algorithm":"Ed25519","public_key":"<base64, 32 bytes>"}`. |

The Transaction carries `id` (uuid), `status`, `reference`, `amount`, `phone`, `provider`, `provider_transaction_id`,
`failure_code` (for example `payer_declined`, `insufficient_funds`, `payer_not_found`, `timeout`), `failure_reason`,
`created_at`, `completed_at`, `expires_at`, and the fee fields `charge`, `merchant_net`, `pricing`. NexPay also
defines `name`, `currency` (default RWF) and `environment` on the request; Ijwi sends none of them and neither
should Enebula without a reason. Errors worth showing to a payer (Ijwi's list): `invalid_phone`, `invalid_request`,
`validation_error`, `payer_not_found`, `amount_too_small`, `amount_too_large`, `limit_exceeded`; `duplicate_reference`
means already requested. `403 live_not_enabled` and `403 merchant_suspended` appear in NexPay's own API text as
project-level switches on NexPay's side. (`payments_blocked` applies to money out only; collections keep working.)

## 5. Retries

Retry only 429, 5xx and network errors, at most 3 attempts. Wait `min(0.5 * 2^attempt, 4)` seconds plus a random
amount between 0 and the same value (Ijwi code); honour `Retry-After`, capped at 4 seconds. Each retry is signed
again with a **new timestamp and nonce** and the **same Idempotency-Key**. Never retry other 4xx (a 401 means the
signature or the clock is wrong). A network error or timeout is **ambiguous**: NexPay may have accepted the
request. Ijwi keeps its row, tells the payer the request could not be confirmed, and lets the webhook or the
reconciler settle it by reference. Ijwi's HTTP timeout is 15 s (5 s to connect).

## 6. Statuses

NexPay statuses: `CREATED`, `PENDING`, `PROCESSING`, `SUCCESSFUL`, `FAILED`, `CANCELLED`, `EXPIRED`, `REVERSED`,
`REFUNDED`. **`PENDING` is not paid.** Only `SUCCESSFUL` is, and it arrives by webhook or by reading
`GET /payments/{id}`. Ijwi's transition rule (`_may_move`):

- any non-final state may move to any state;
- `SUCCESSFUL` may only move to `REFUNDED` / `REVERSED`. A late `EXPIRED` or `FAILED` after `SUCCESSFUL` is ignored.
- `FAILED`, `CANCELLED` and `EXPIRED` may become `SUCCESSFUL` (a late approval by the payer) or refunded;
- `REFUNDED` / `REVERSED` are terminal;
- nothing returns to `PENDING`.

A late approval can arrive up to **24 hours** after `EXPIRED`. Ijwi delivers the order then if it still can.

Enebula's `payments.status` allows `pending, successful, failed, cancelled, expired, reversed, refunded`
(plan Task 4). `CREATED`, `PENDING` and `PROCESSING` must all map to `pending`; the plan's adapter list names only
`SUCCESSFUL, FAILED, CANCELLED, EXPIRED, REFUNDED, REVERSED, PENDING`, so the mapping of `CREATED` / `PROCESSING` has
to be added (see risks).

## 7. Webhooks

Register `POST /api/v1/webhooks/nexpay` (Enebula's route) in the NexPay console, or via `POST /api/v1/webhook-endpoints`,
for `payment.succeeded`, `payment.failed`, `payment.expired`, `payment.refunded`. (Ijwi also subscribes to payroll
events; Enebula does not use payroll.) Delivery is at least once. Verify **before** applying anything:

1. Read the **raw body** before parsing it.
2. `X-NexPay-Timestamp` must be within **300 seconds** of our clock (both directions). Otherwise 401.
3. `X-NexPay-Signature` must be a valid base64 **Ed25519** signature over `timestamp + "." + raw body`, with NexPay's
   public key (`NEXPAY_WEBHOOK_KEY`, else `GET /api/v1/webhook-public-key`). Cache the key; on a failed verification
   refetch it **once** (at most once a minute) in case NexPay rotated it. Otherwise 401.
4. The envelope's `id` must equal the `X-NexPay-Event-Id` header, else 400. The id is **claimed once** in a table with a
   unique key; a duplicate delivery is acknowledged (200) without being applied again.
5. The envelope is `{"id","type","data"}`; `data` is the full Transaction. (Plan ruling for Enebula's fake and adapter:
   `{"id":"evt...","type":"payment.succeeded|failed|expired|refunded","data":{"id","reference","status","amount","failure_code"}}`;
   a `data.type` other than `collection`, when present, is ignored.) Apply it by its **status**, never by event
   order. An unknown reference is acknowledged and has no effect. A `ping` event is acknowledged.
6. Answer 2xx quickly (Ijwi's note: well within 10 seconds). Ijwi replies `{"received": true}` (and `"duplicate": true`).

`data` contains the payer's phone number: personal data, never logged. Ijwi stores no phone in `nexpay_payments`.

## 8. Reconciler and status polling

Ijwi: a job every **5 minutes** re-reads `PENDING` / `PROCESSING` / `CREATED` payments older than 5 minutes (not
checked in the last 5 minutes), and `EXPIRED` / `FAILED` ones under 25 hours old that were never delivered (every
30 minutes), to catch late approvals; a `CREATED` row with no transaction id after 24 hours becomes `FAILED /
unconfirmed`. The apps poll an owner-only status route that re-reads NexPay at most every **20 seconds** while pending.

Enebula (plan Task 10): reconciler every 5 minutes re-reads `pending` rows older than 60 s and
`failed|expired|cancelled` rows newer than 24 h; `GET /api/v1/payments/:id` (owner only) re-reads the provider at
most every 20 s; a payment with no provider answer after 30 minutes and no webhook becomes `expired` with no credit.

## 9. Sandbox

Numbers: `250780000001` succeeds, `...02` declined, `...03` stays pending then expires, `...04` insufficient
funds, `...05` payer not found (rejected at submit). Ijwi's tests play these against a local fake that verifies
every signature. Enebula does the same with `cmd/fake-nexpay` on `:8099` (Task 9): signature check, idempotency,
the five outcomes, `Settle(txID, status)` and signed webhooks.

## 10. How Enebula differs from Ijwi

| Topic | Ijwi | Enebula Charge |
|---|---|---|
| What a payment buys | An order (ticket, Pro, blessing, amplify) delivered once; late success may need a refund from the NexPay console | A **wallet top-up**: the first transition to `successful` credits an immutable ledger entry, always deliverable |
| Wallet ledger | **None.** An organizer's balance is derived (sum of earnings minus cash-outs); no stored-value wallet | `wallet_ledger_entries` (append-only), `wallets.balance >= 0`, idempotency key `payment:<id>:credit`, holds for sessions |
| Networks | MTN only | MTN via NexPay; **Airtel only through IntouchPay** (off unless configured); foreign numbers refused (`invalid_phone`, 422) |
| Reference | `ticket_<id>_<nonce>` etc.; the reference doubles as the Idempotency-Key | `EBC-` + 10 base32 chars; the pending row and a `payment_attempts` row are committed **before** the call |
| Pending threshold | 5 minutes | reconciler reads `pending` older than 60 s (plan) |
| No answer | `CREATED` row waits up to 24 h, then fails | 30 minutes, then `expired` (no credit), still recoverable by a late webhook inside 24 h |
| Money out | Organizer cash-outs through NexPay project payroll (paid at once, no approval at NexPay; Ijwi adds its own admin approval) and withdrawal requests (held for a NexPay approver) | **None** in this stretch. NexPay gives API keys no refund operation (refunds and payouts answer `403 forbidden_for_api_keys`), but project payroll can pay any MTN number, so refunds or hotel settlements by payroll are possible later: a design and risk decision (see risks) |
| Webhook route | `/api/nexpay/webhooks` | `/api/v1/webhooks/nexpay`; event ids claimed in `payment_webhooks` |
| Amount check | `paid < requested` is never delivered (flagged `needs_refund`) | Rule not yet written in the plan (see risks) |

## Unknowns and risks

- **No key exists yet.** Real sandbox behavior (headers on errors, webhook envelope for every event type, the
  `callback_url` behavior) is unverified until the owner's CTO issues a `pk_test_` key and registers a public key.
  Everything above is read from code and NexPay's own published OpenAPI text.
- **Live enablement.** A `pk_live_` key exists only when the NexPay project is active with live payments; MTN's live
  credentials on NexPay's side were still being finalised in NexPay's own docs. Go-live depends on NexPay, not on us.
- **Status mapping gap.** NexPay can return `CREATED` and `PROCESSING`; Task 10 lists neither. An unmapped status must
  never be treated as final or as success: map both to `pending` and log unknown values.
- **Amount mismatch.** Ijwi refuses to deliver when the reported amount is below the requested amount. Task 10 has no
  such rule. Recommended: credit only when the reported `amount` equals the requested amount; otherwise hold the
  payment for manual review.
- **Fees.** NexPay charges per transaction (Ijwi sees 4 % on tickets; `pricing_mode` can be `merchant_absorbs` or
  `customer_pays`). Enebula's rate and mode are unknown. The wallet credit should be the amount the customer paid;
  keep the raw transaction (with `charge` and `merchant_net`) in `payment_attempts` so finance can reconcile.
- **Refunds and money out.** NexPay offers API keys no refund operation: refunds and payouts answer
  `403 forbidden_for_api_keys` and are console money requests. It does let a key send money out through **project
  payroll** (paid at once from the project's available balance, to any MTN number, with no approval step at NexPay) and
  ask for **withdrawals** (held until a NexPay approver releases them). Ijwi's organizer cash-outs run on payroll.
  Returning a customer's unused wallet balance, or paying hotels, by payroll is therefore **possible**; it is not an
  impossibility. Whether to do it, and which approvals, limits, audit trail and idempotency Enebula must add because
  NexPay applies none to payroll, is a design and risk decision for the refund policy and the settlements plan
  (`docs/06-roadmap.md`), alongside the BNR e-money question (`docs/03` section 6). Payroll payouts also carry a
  NexPay charge (Ijwi keeps that fee as a setting, default 250 RWF) and can be stopped by a project payments block.
  Until decided, a manual NexPay console action is the fallback.
- **Retry arithmetic.** The plan says "full jitter"; Ijwi's code adds jitter on top of the backoff (so a wait can
  reach 8 s). Pick one in Task 9 and test it; the Retry-After cap of 4 s is common to both.
- **Clock skew.** Both request signing and webhook verification reject timestamps beyond 300 s; the server clock
  must be NTP-synced.
- **Hosting location of NexPay** and of Enebula's own data is relevant to the data-protection law (`docs/03`).
