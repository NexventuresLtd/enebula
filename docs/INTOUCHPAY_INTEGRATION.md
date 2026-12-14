# Enebula — IntouchPay Integration

The real mobile-money path: guest wallet top-ups via **IntouchPay**, which
moves MTN MoMo and Airtel Money in Rwanda. Implemented in
`app/services/intouchpay.py` behind the existing `PaymentProvider` contract,
so switching from the simulator is a config change.

Reference: *HTTP Interface to IntouchPay Payments Gateway* (official PDF).

---

## 1. How it fits

```
guest app ──POST /api/topup/start──► payment.start_topup()
                                        └─► IntouchPayProvider.request_collection()
                                              └─► POST /requestpayment/  (Pending)

confirmation, whichever arrives first:
  (a) IntouchPay ──POST /api/payments/callback──► payment.apply_callback()
  (b) guest app ──POST /api/topup/{id}/confirm──► IntouchPayProvider.check_status()
                                              └─► POST /gettransactionstatus/
```

Crediting is **exactly-once**: whether the callback or a poll settles a
payment first, the wallet is credited a single time (guarded on the payment
status; see `payment.confirm_topup` / `payment.apply_callback`).

---

## 2. Going live

Set these (env / `.env`) and restart:

```
PAYMENT_PROVIDER=intouchpay
INTOUCHPAY_USERNAME=<your merchant username>
INTOUCHPAY_ACCOUNT_NO=<your account number>
INTOUCHPAY_PARTNER_PASSWORD=<your partner password>
INTOUCHPAY_BASE_URL=https://www.intouchpay.co.rw/api
INTOUCHPAY_CALLBACK_URL=https://<your-domain>/api/payments/callback?key=<secret>
INTOUCHPAY_CALLBACK_SECRET=<secret>      # optional but recommended
```

`get_provider()` (in `app/services/payment.py`) then returns the
`IntouchPayProvider` automatically.

**Securing the callback** (it credits wallets): set `INTOUCHPAY_CALLBACK_SECRET`
and include `?key=<secret>` in the registered callback URL — callbacks without
the matching key are rejected (403). Also restrict the endpoint to IntouchPay's
source IPs at the network layer where possible.

---

## 3. Protocol details (as implemented)

**Auth** — every request carries a password:
```
timestamp = UTC now, "yyyymmddhhmmss"
password  = sha256(username + accountno + partnerpassword + timestamp).hexdigest()
```
The same `timestamp` is sent alongside so the gateway can re-verify.

**RequestPayment** — `POST /requestpayment/`, form-encoded:
`username, timestamp, amount, password, mobilephone, requesttransactionid,
accountno, callbackurl`. We send our `external_ref` (e.g. `ENB-…`) as
`requesttransactionid`. The phone is normalised to MSISDN without `+`
(`250788…`). Response: `{status, success, responsecode, transactionid, message}`.

**GetTransactionStatus** — `POST /gettransactionstatus/`, JSON body:
`username, timestamp, password, requesttransactionid, transactionid`.

**Callback** — IntouchPay POSTs `{"jsonpayload": {requesttransactionid,
transactionid, responsecode, status, statusdesc, referenceno}}`. We reply
`{"message": "success", "success": true, "request_id": "<ref>"}`.

We pack `requesttransactionid` and the gateway's `transactionid` into the
single `provider_reference` the platform stores (`"<ourref>|<gatewayid>"`), so
status polls have both ids.

**Response codes** → state:
| code | meaning | state |
|---|---|---|
| `1000` | Pending | PENDING |
| `01` | Successful (payment) | SUCCESSFUL |
| `2001` | Successful (deposit) | SUCCESSFUL |
| `1005` | Insufficient funds | FAILED |
| `1002` | Number not registered | FAILED |
| others | various failures | FAILED |

---

## 4. Still to verify (issue #1)

The adapter is built and unit-tested with a mocked HTTP client (22 tests in
`tests/test_intouchpay.py`). It has **not** yet been run against the real
gateway. Before go-live:

- [ ] Obtain sandbox/live credentials from IntouchPay.
- [ ] Run one real top-up on a test MSISDN; confirm the `requestpayment`
      request format is accepted (form vs JSON — the spec shows form post).
- [ ] Confirm the callback fires and our endpoint settles the payment.
- [ ] Confirm `gettransactionstatus` returns the expected codes for
      pending / successful / failed.
- [ ] Confirm the timestamp format the gateway expects (`yyyymmddhhmmss`).

---

## 5. Commissioning questions for IntouchPay (Go rebuild, branch `enebula-charge`)

The Go adapter (`backend/internal/payments/intouchpay`) takes the cautious reading on every point
below. Ask IntouchPay before go-live, and revisit `INTOUCHPAY_ALLOW_RESUBMIT` (default `false`)
and the payment_unconfirmed handling with the answers:

1. Does `/gettransactionstatus/` accept an empty `transactionid` and look the payment up by
   `requesttransactionid` alone? Until this is confirmed, a payment whose `requestpayment`
   answer was lost can only be settled by staff (it expires after 30 minutes with a
   `payment_unconfirmed` alert), and re-submission stays disabled.
2. What are the response field names of `/gettransactionstatus/` (and of `/requestpayment/`)?
   Does the status answer echo `requesttransactionid` / `transactionid`, and does it carry the
   amount? (When echoed ids are present the adapter requires them to match.)
3. What exactly do `3100` (transaction does not exist) and `2400` (duplicate transaction) mean:
   is 3100 returned for a request id the gateway does know when no `transactionid` is sent, and
   is a repeated `requesttransactionid` always rejected with 2400 (never collected twice)?
4. Which timezone is the `timestamp` in (the adapter sends UTC, as the legacy app did)?
5. Is a duplicate `requesttransactionid` rejected by the gateway in every case, including after
   a timeout on the first request?
