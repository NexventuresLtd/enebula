# Parity with main

Enebula Charge (branch `enebula-charge`) rebuilds the platform in Go + React. Every behavior of the
Python app on `main` must be preserved, or changed on purpose and listed under "Deliberate changes
from main" below. The Python app lives unchanged in `legacy/` until every row here is verified.

Status values: `todo` (not yet implemented in the Go/React app), `done` (the named target test
passes), or a recorded reason if a row is intentionally not carried over. A task flips its rows to
`done` when its named test passes. Task 26 checks that no row is left at `todo`.

| ID | main behavior | target (task / test name) | status |
|----|---------------|---------------------------|--------|
| P1 | QR to charge flow: a customer scans a charger QR, lands on the charge page for that connector and starts a session (deliberate change: opaque QR tokens replace `/charge/<code>`, see below) | Task 14 `TestQRForOtherConnectorRejected`, `TestQRScanToCharging_FullPath` (QR token -> authorize -> RemoteStart -> StartTransaction -> charging, with a fake gateway Commander; the real gateway is wired in Task 15); Task 8 QR tests `TestQR_UnknownAndRevokedIdentical`, `TestQR_RegenerateRevokesOld`, `TestQR_TokenContainsNoUUID`, `TestQR_ResolveRateLimited`, `TestQRURL` | done |
| P2 | Minimum top-up of 5000 RWF; deposits are positive amounts only | Task 6 `TestDeposit_PositiveOnly`; Task 10 `TestStartTopup_BelowMinimum` | done |
| P3 | Wallet PIN is 4 digits, stored as a bcrypt hash; 3 wrong attempts lock the wallet (HTTP 423); a successful top-up unlocks it | Task 6 `TestPinMustBeFourDigits`, `TestPinLockout`; Task 10 `TestTopupUnlocksPIN` | done |
| P4 | Append-only wallet ledger: the sum of entries equals the balance and the balance is never negative | Task 6 `TestLedgerSumEqualsBalance`, `TestConcurrentDeductions_NeverNegative` | done |
| P5 | Exactly-once top-up credit, even when the provider callback races the confirm/status check | Task 10 `TestApplyStatus_CreditsOnce_UnderRace`, `TestWebhook_DuplicateAckedNotReapplied`, `TestFlow_CreditedExactlyOnceUnderRacingDeliveries` | done |
| P6 | Sell price, buy price, host fee and VAT are locked (snapshotted) per session when it is authorized | Task 14 `TestTariffSnapshotFrozenAtAuthorization` | done |
| P7 | Meter tick floors to whole RWF, the final settlement rounds; auto-stop when balance is 100 RWF or less, cable unplugged, fault, or charger offline | Task 15 `TestMeter_FloorPerTickRoundAtSettlement`, `TestAutoStop_LowBalance`, `TestAutoStop_Fault`, `TestDisconnect_InterruptsThenCompletesOnReconnect` | done |
| P8 | Hotel dashboard: summary for today / week / month / year, chargers, sessions; formula `utility = round(kWh * buy * (1 + vat))`, `share = round(cost * share%)`, `host fee` per session, `total = sum`; the sell price is never shown to the hotel | Task 19 `TestHotelBilling_Formula`, `TestPartnerResponsesNeverContainSellPrice`, `TestPartnerCannotSeeOtherOrg`, `TestPeriodBoundaries_KigaliMidnight`, `TestRevenueShareSnapshotUsed`, `TestPhoneMasked` (contract: `docs/partner-api.md`) | done |
| P9 | Ops console: fleet and charger health, active sessions, property + manager registration, add charger and edit its protocol, guest wallet lookup and manual adjustment | Task 18 admin API (UI in Task 24): fleet and health `TestFleet_HealthAndScope`, `TestDashboard_Counts`; active sessions `TestSessions_ListFilterAndScope`; property `TestOrganizationCreate_WithAgreement` (Task 7) + manager `TestMemberCreation_PasswordShownOnceAndWorksForStaffLogin`; add charger `TestChargerPasswordShownOnce`, edit protocol `TestChargerIdentityValidationAndUniqueness` (Task 7), audited `TestNetworkAndTariffWrites_Audited`; guest wallet lookup `TestCustomers_SearchAndDetail`, manual adjustment `TestWalletAdjust_AuditedAndIdempotent` (deliberate change: every adjustment needs a reason and an `Idempotency-Key` and writes an audit row; legacy F8 had a ledger note only) | done |
| P10 | OCPP 1.6J gateway with Heartbeat interval 30 s | Task 12 `TestBoot_AcceptedInterval30`, `TestHeartbeatMonitor_Offline90s` (also `TestRemoteStart_Accepted_Rejected_Timeout`, `TestCommands_OtherKinds`, `TestStatusNotificationPersisted`, `TestMeterValues_PersistedAndDeduplicated`, `TestStartTransaction_DuplicateReturnsSameTxID`, `TestStopTransaction_NormalReplayUnknown`). Verified against the OCPP 1.6 specification with the in-process `ocpp-go` charge point only: the pilot hardware is not verified (commissioning, `docs/02` section 5.1) | done |
| P11 | Charger simulator | Task 13 | done |
| P12 | QR sticker generator (PNG has no caption; the human-readable label (connector/charger code + station name) is added by the Task 26 print tooling before the final parity check) | Task 8 `TestSticker_IsPNG` | done |
| P13 | Production safety check: refuses default secret, empty ops admin password, missing provider credentials | Task 3 `TestProductionProblems` | done |
| P14 | IntouchPay MoMo and Airtel payments, callback protected by a `?key=` secret (deliberate change: IntouchPay collects Airtel only, see below) | Task 11 `TestIntouchPay_<legacy case>` (one per case in `legacy/tests/test_intouchpay.py`: `ClassifyCode`, `MessageForCode`, `ReferencePackUnpack`, `PasswordMatchesSpec`, `TimestampFormat`, `PhoneNormalized`, `RequestCollectionPending`, `RequestCollectionInstantSuccess`, `RequestCollectionDeclined`, `RequestCollectionNetworkError`, `RequestCollectionNoCredentials`, `CheckStatusSuccessful`, `CheckStatusPending`, `CheckStatusNetworkErrorStaysPending`, `CallbackSuccessCreditsWallet`, `CallbackIsIdempotent`, `CallbackFailureMarksFailedNoCredit`, `CallbackUnknownRefStill200`, `CallbackMissingRef400`, `CallbackSecretGuard`, `ApplyCallbackUnknownRefReturnsNone`, `ApplyCallbackCreditsOnceThenGuards`), `TestCallback_WrongKeyRejected` | done |
| P15 | Manager / admin sign-in with email + password (bcrypt) | Task 5 `TestStaffLogin_BcryptCost12` | done |
| P16 | ESP32 firmware (`firmware/`) is untouched | Task 26 check: `git diff main -- firmware` is empty (checked 2026-12-15) | done |
| P17 | PostgreSQL deployment and runbook | Task 26 (deploy files, `docs/backup-recovery.md`, compose): written; the images and the restore drill have not been run on a server yet | done |

## Deliberate changes from main

These are intentional differences, not parity gaps:

- Opaque QR tokens replace the `/charge/<code>` URLs. The old stickers were never printed, so
  there is nothing in the field to keep working.
- Hotel reporting periods (today / week / month / year) are anchored at Africa/Kigali midnight, not
  UTC.
- The revenue share is snapshotted per session when it is authorized; main read the current value
  when the report was built.
- Hotel managers see masked customer phone numbers.
- `adapter_type` becomes `protocol`.
- The ops admin is a `super_admin` row in `users` (bcrypt cost 12), created or re-hashed at startup
  from `OPS_ADMIN_EMAIL` / `OPS_ADMIN_PASSWORD`; main compared the password with the environment
  value on every login. An empty `OPS_ADMIN_PASSWORD` no longer disables the account (it changes
  nothing); production still refuses to boot without one (P13). Managers and the ops admin share one
  staff login endpoint, and the refresh token lives in an `HttpOnly; SameSite=Strict` cookie.

- IntouchPay collects **Airtel Money only**; MTN MoMo goes to NexPay. Main used IntouchPay for
  both networks. An Airtel number is refused on the MTN channel and vice versa (`invalid_phone`).
- IntouchPay outcomes are read more cautiously than on main: a network error or timeout on
  `requestpayment` leaves the payment pending (main marked it failed; the gateway may have created
  it), an empty or unknown response code is pending (main: failed), a callback claiming success is
  confirmed with a signed `gettransactionstatus` read before the wallet is credited (a failed
  callback is confirmed the same way before it ends a payment), and an ambiguous submission is
  never re-sent by default: it expires unconfirmed after 30 minutes with a staff alert unless a
  confirmed callback settles it (`INTOUCHPAY_ALLOW_RESUBMIT=true` allows one re-send, after a
  status check). A confirming read never uses the gateway id from a callback: a payment with no
  stored provider reference is confirmed only by a status read keyed on our reference, and there
  "transaction does not exist" or an unknown code is read as unknown, never as failed. If the real
  gateway cannot answer such a read, a genuine late success for that payment is not credited
  automatically: it expires after 30 minutes with a `payment_unconfirmed` staff alert and staff
  settle it by hand (see the commissioning questions in `docs/INTOUCHPAY_INTEGRATION.md`). Webhook bodies are bounded by the server-wide 1 MiB limit; declared bodies over
  64 KiB are refused before parsing.
- The IntouchPay callback moves to `POST /api/v1/webhooks/intouchpay`; a wrong key answers 401
  (main: 403) and the key is required in production (main: optional).

## Legacy test run

Command (run from `legacy/`, venv kept outside the repo):

```
cd legacy && /tmp/claude-1000/s/415975196566/scratchpad/legacy-venv/bin/python -m pytest -q
```

Result: `153 passed, 15 warnings in 52.48s` on Python 3.14.8. The install of `requirements.txt`
(plus `pytest`) succeeded on Python 3.14 with no wheel failures. The warnings are
`PytestUnhandledThreadExceptionWarning` noise from the OCPP test client's socket closing at
teardown (`ConnectionClosedError: no close frame received or sent`); they do not fail a test. Run
after the move to `legacy/` to confirm the app and tests still work from their new location.
