# Charging safety policy

Date: 2026-12-14. Scope: what the backend does to keep a charging session safe for the customer's money and for the
charger, from the moment the charger starts a transaction until the session is settled. Code: `backend/internal/sessions`
(`meter.go`, `sink.go`, `watchdog.go`, `reconcile.go`, `stop.go`, `expire.go`, `onstart.go`). Each rule below names the
test that proves it.

Units: money is whole RWF (`int64`), energy is Wh (`int64`); there are no floats. All time comes from the injected clock.

## 1. Metering and billing

- **Energy** = the charger's energy register reading − `meter_start_wh` (the reading in its StartTransaction).
- A reading **below the start** (a meter reset) or **below the energy already recorded** (out of order, a regression) is
  ignored and recorded as a `meter_anomaly` charger event for the session. Energy never goes down and is never negative.
  A reading equal to the recorded energy (a duplicate) is ignored silently. (`TestMeter_RegressionIgnored`)
- **Each tick** bills `floor(energy × price / 1000)` cumulatively: the amount taken is that cumulative floor cost minus
  what the wallet ledger already shows as billed for the session, against the session's hold, under the deterministic
  key `session:<id>:cost:<cumulative floor cost>`. The cumulative cost only grows, so every tick has its own key and a
  replayed tick bills nothing. (`TestMeter_FloorPerTickRoundAtSettlement`, `TestMeter_DuplicateSampleNoDoubleBilling`,
  `TestMeter_ConcurrentSamplesBillOnce`)
- A tick never takes more than the hold's rest or the wallet balance: **the wallet never goes negative**.
- Samples are billed while the session is `charging`, `stop_requested` or `stopping` (the car draws until the charger
  actually stops), and also while it is `reconciliation_pending` (it cannot resume, but a charger that comes back still
  delivering is billed against the kept hold until the orphan stop of section 6 ends the transaction). A sample for an
  `interrupted` session resumes it to `charging` first.

## 2. Automatic stop

The charging session is stopped (RemoteStop, state `stop_requested`) when one of these holds. Low balance, duration and
energy are checked after every billed meter sample and by the watchdog every 5 s; a fault is acted on when the
StatusNotification arrives and, from the stored connector status, by the watchdog:

| Reason | Condition | Test |
|---|---|---|
| `low_balance` | what is left to charge (the hold's rest, at most the wallet balance) ≤ `LOW_BALANCE_STOP_RWF` (default 100) | `TestAutoStop_LowBalance` |
| `max_duration` | `max_session_minutes` of the tariff snapshot have passed since the session started | `TestAutoStop_MaxDuration` |
| `max_energy` | energy ≥ `max_session_wh` of the tariff snapshot | `TestAutoStop_MaxEnergy` |
| `charger_fault` | the connector (or the whole charger, connector 0) reports `Faulted` | `TestAutoStop_Fault` |

The limits are the tariff version's, copied into the session at authorization. They are always positive (the schema
refuses 0); there is no "0 = unlimited". Unplugging the cable makes the charger end the transaction itself
(`EVDisconnected`), which completes the session normally (`TestAutoStop_CableUnplugged`).

Commands are never sent from inside a charger callback: the callback decides, and the command goes out from the
service's own goroutine (R97).

**Backoff and cap on automatic stops (R109).** The first automatic stop of a session is asked at once. While the
charger keeps the session charging (it rejected the RemoteStop, or a stop was lost to an interruption), the next
automatic ask waits 5 s, then 10 s, 20 s, ... doubling, at most `RECONCILE_INTERVAL`, after the previous one. A
session gets at most **12** automatic asks; after that one `remote_stop_rejected_persistent` alert is raised and no
more automatic stops are sent. The asks are counted from the session's system `session.stop` audit rows (each carries
the injected-clock time it was asked; the lookup uses the `audit_logs.target` index), so the count survives restarts.
A customer's own stop and a staff stop are never held back or capped.
(`TestAutoStopRejected_BackoffAndCap`)

## 3. Stopping

- **A session is completed only when the charger's StopTransaction arrives.** An accepted RemoteStop moves it to
  `stopping`; it is still metered and its hold is kept. (`TestStopConfirmedOnlyOnStopTransaction`)
- **Rejected** RemoteStop: the session goes back to `charging` (reason cleared) and staff get a `remote_stop_rejected`
  alert; while a limit still holds, the watchdog asks again within the backoff and cap of section 2.
  (`TestRemoteStopRejected_StaysCharging`)
- **No answer** (timeout, charger offline, or a crash in the command path: the outcome is unknown, R90): RemoteStop is
  tried 3 times, 10 s apart, while the session stays `stop_requested`. After the third unanswered try the session is
  `interrupted` and staff get a `remote_stop_unanswered` alert; it keeps its stop reason, so if the charger comes back
  charging the stop is asked again. A StopTransaction arriving between tries ends the retries.
  (`TestRemoteStopUnanswered_RetriedThenInterrupted`, `TestRemoteStopRetry_EndsWhenStopTransactionArrives`)
- An accepted stop with no StopTransaction within `INTERRUPTED_GRACE` becomes `interrupted` (alert
  `stop_transaction_missing`). (`TestStoppingWithoutStopTransaction_InterruptedAfterGrace`)
- After a restart, the watchdog resumes the RemoteStop of any `stop_requested` session (never two at once).
  (`TestWatchdog_ResumesAStopWithNoLoop`)

## 4. Settlement

On the StopTransaction, in **one database transaction**:

1. final energy = the stop reading − meter start (a lower or negative reading keeps the last good energy and is recorded
   as a `meter_anomaly`);
2. cost = `round(final energy × price / 1000)` (half up);
3. cost − already billed is taken from the hold under the key `session:<id>:settle:<cost>`, at most the hold's rest
   and the balance. Any shortfall is stored as `unbilled_rwf` and raises an `unbilled_shortfall` alert; the wallet never
   goes negative (`TestSettlement_ShortHold_RecordsUnbilledNeverNegative`);
4. the session is `completed` (stop reason: the one asked for, else the charger's);
5. the hold is released;
6. the receipt is issued. If the receipt fails the whole settlement rolls back, and the watchdog settles the session
   from the recorded StopTransaction on its next pass
   (`TestSettlement_ReceiptFailureRollsBack_WatchdogSettlesLater`).

A replayed StopTransaction settles nothing more and issues no second receipt
(`TestStopTransactionReplayed_NoDoubleSettlement`). After every session the ledger sums to the balance and no hold is
left (`TestWalletLedgerSumEqualsBalanceAfterSession`).

## 5. Losing the charger

| Event | Effect | Test |
|---|---|---|
| Connection lost (or the charger shows as disconnected to the watchdog) | every `charging`, `stop_requested` or `stopping` session on it becomes `interrupted` | `TestDisconnect_InterruptsThenCompletesOnReconnect`, `TestWatchdog_InterruptsSessionsOfDisconnectedCharger` |
| Reconnect, queued StopTransaction | completed and settled from its final reading | `TestDisconnect_InterruptsThenCompletesOnReconnect` |
| Reconnect, meter values or `Charging` status | back to `charging`, billing resumes | `TestDisconnect_ReconnectStillCharging_Resumes` |
| Reconnect, connector `Available` | nothing at once: chargers often report Available before flushing a queued StopTransaction, which then settles the session from its real reading (`stop_reason` from the charger) | `TestLostContact_StopTransactionInsideWindowSettlesNormally` |
| Connector continuously `Available` since the interruption for 45 s (`lostContactDefer`) with no StopTransaction | the watchdog completes the session from the last sample, `stop_reason = lost_contact`, alert `lost_contact` (energy after the last sample is not billed); any other status restarts the 45 s; a StopTransaction arriving later with more energy raises `late_stop_transaction` and bills nothing | `TestLostContact_AfterDeferFromLastSample`, `TestLostContact_StatusChangeRestartsWindow`, `TestReconnect_AvailableNoTransaction_LostContact` |
| Still silent after `INTERRUPTED_GRACE` (default 10 min) | `reconciliation_pending` on the first reconciler pass after the grace, so between the grace and grace + `RECONCILE_INTERVAL` (10 to 15 min by default); alert `reconciliation_pending`; the hold is kept until staff resolve it or a StopTransaction settles it (completed, hold released, receipt issued) | `TestDisconnect_PastGrace_ReconciliationPendingWithAlert`, `TestReconciliationPending_ReconnectStillCharging` |

## 5b. Staff resolution of `reconciliation_pending` (Task 18)

`POST /api/v1/admin/sessions/:id/resolve` `{reason, action, final_energy_wh?}` (permission `wallet:adjust`, within the
caller's organization scope) ends a session left `reconciliation_pending` (`sessions.Service.Resolve`). The change and its
`session.resolve` audit row (with the reason, the energy and the amounts before and after) commit in one transaction.

| Action | Effect | Test |
|---|---|---|
| `settle` | the normal settlement of section 4 from the final energy staff read off the charger (`final_energy_wh`, 0 to 1,000,000 Wh, never below the energy already recorded): the cost is taken from the kept hold, at most the hold's rest and the balance (shortfall: `unbilled_rwf` + `unbilled_shortfall`), the hold is released, the receipt issued; `stop_reason = admin_settled` | `TestResolve_SettleFromFinalReading`, `TestResolve_SettleCappedByHold` |
| `settle` without an open hold | **refused** (`409 no_hold`): the ticks were not billed against a hold and nothing can be taken safely; staff release the session and, if the customer owes money, make an audited wallet adjustment | `TestResolve_SettleWithoutHoldRefused` |
| `release` | completed with nothing more charged: the ticks already billed stay (`cost_rwf` = what was billed, `unbilled_rwf` 0), the hold is released, the receipt issued; `stop_reason = admin_released` | `TestResolve_ReleaseChargesNothingMore` |

When the gateway already stored the charger's StopTransaction (`ocpp_transactions.meter_stop_wh`), `settle` uses that
reading: `final_energy_wh` may be left out, and a different typed value is refused (`409 final_energy_mismatch`)
(`TestResolve_SettleUsesStoredChargerReading`, `TestResolve_StoredReadingBelowRecorded`).

A StopTransaction that arrives after a staff resolution bills nothing; when it reports more energy than was billed it
raises `late_stop_transaction`, as after a `lost_contact` completion (`TestResolve_SettleFromFinalReading`). After
`admin_settled`, a **lower** reading raises it too, with both figures: staff may have mistyped the reading and charged
too much (`TestResolve_LaterLowerReadingRaisesAlert`). A failing
audit row rolls the resolution back (`TestResolve_AuditInSameTransaction`).

Console remote start and stop also go through the sessions service (Task 18): a remote stop is `Stop` with the staff
actor (`stop_reason = admin`, the staff reason in the `session.stop` audit row), so sections 3 and 4 apply unchanged;
a remote start only sends the start of a customer's own **authorized** session (its hold, tariff snapshot and id_tag),
never a start without one (`sessions.Service.StaffStart`). Reset and ChangeAvailability go straight to the gateway, from
the request (never from a sink callback, R97), after their audit row committed; a timeout answers `202
outcome_unknown` (R90).

## 6. Reconciliation (every `RECONCILE_INTERVAL`, default 5 min)

- **Adoption**: a session still waiting to start whose charger transaction is running (its StartTransaction callback
  was lost) is moved to `charging` instead of failing and releasing its hold; the start-timeout expiry does the same.
  (`TestReconcile_AdoptsStartingSessionWithActiveTransaction`, `TestExpireStalledStarts_AdoptsInsteadOfFailing`,
  `TestStopTransactionBeforeAdoption_Settles`)
- **Orphan transactions** (R105): a charger transaction still running that no `charging`, `stop_requested`, `stopping`
  or `interrupted` session holds (a failed or never-started session, a used authorization, a `reconciliation_pending`
  session) is asked to stop: alert `orphan_transaction` (subject `session:<id>`, or `ocpp_transaction:<n>` when no
  session owns the tag), then RemoteStop.
  - Only transactions on **connected** chargers are selected: an offline charger cannot be reached, so its orphans keep
    their attempts and are stopped on the first pass after it reconnects.
  - An attempt is counted (durably, as an `orphan_remote_stop` charger event with its outcome) only when the command was
    actually sent: an `ErrOffline` answer counts nothing. At most 3 counted attempts per transaction; one whose
    RemoteStop is still in flight is not sent again.
  - At most 20 transactions per pass, least recently attempted first, then oldest, so the same rows are not picked
    every pass.
  - A transaction whose session completed as `lost_contact` is not an orphan: its charger reported the connector free.
  - A `reconciliation_pending` session cannot resume (the state table), so its still-running transaction is an orphan:
    this stop is what ends it, and its StopTransaction settles the session.

  (`TestReconcile_OrphanTransactionStopped`, `TestReconcile_OrphansBoundedPerPass`,
  `TestOrphan_DisconnectedChargerConsumesNoAttempt`, `TestOrphan_OfflineAnswerConsumesNoAttempt`,
  `TestOrphan_BoundHoldsForUnansweredConnectedCharger`, `TestOrphan_LeastRecentlyAttemptedFirst`,
  `TestReconciliationPending_ReconnectStillCharging`, `TestLateStartAfterAuthorizationExpired_Orphan`)

## 7. Alerts

Staff alerts are `notifications` rows (kind `alert`). The subject of a session alert is `session:<id>`.
Deduplication is by `kind:subject` with a plain UNIQUE key: **one open alert per kind and subject**. Until staff
acknowledge it (`POST /api/v1/admin/alerts/:id/acknowledge`, Task 18, which clears the key), a second episode on the same
session (for example a second rejected stop after the charger was reached again) raises nothing new; staff must read
the session, not only the alert list. After the acknowledgement the same problem opens a new alert. Alert texts carry ids and amounts only: never an id_tag, a token or a phone number.

| Kind | Raised when |
|---|---|
| `orphan_transaction` | a charger transaction runs with no session to bill it |
| `remote_stop_rejected` | the charger refused a RemoteStop |
| `remote_stop_rejected_persistent` | 12 automatic stops were asked and the session is still charging; no more are sent |
| `remote_stop_unanswered` | 3 RemoteStop tries got no answer |
| `stop_transaction_missing` | an accepted stop produced no StopTransaction within the grace |
| `reconciliation_pending` | an interrupted session stayed silent past the grace |
| `lost_contact` | a session was completed from its last sample |
| `late_stop_transaction` | a StopTransaction arrived after a `lost_contact` completion or a staff resolution with more energy, or with less than staff settled |
| `unbilled_shortfall` | settlement could not take the whole cost |

## 8. Deployment constraint: one gateway instance per database

The watchdog interrupts every active session whose charger is marked `connected = false`, and the gateway clears
`connected` for every charger when it starts (`resetStale`). A second API process on the same database would therefore
mark the first instance's chargers disconnected and its watchdog would interrupt their sessions. Run exactly one API
(gateway) process per database; horizontal scaling needs connection ownership per instance first.

The realtime hub (client WebSocket, `docs/realtime.md`) relies on the same constraint: it is in-process, so an event
reaches only the sockets of the process that produced it. A second process would need Redis pub/sub fan-out behind
`realtime.Publisher` first.

## 8a. Starting without a QR token (R111)

`POST /api/v1/charging/sessions` takes `qr_token` as an optional field. A customer who taps a station pin in the app
may start without scanning the sticker (the key missing, `null` or `""` all mean "no token"). When a token is sent it
is checked exactly as before (`qr_invalid` for an unknown, malformed or revoked token, `qr_mismatch` for another
connector or station). **The trade-off: without a token the proof that the customer is physically at the charger is
dropped.** Nothing else is relaxed or reordered: the customer still needs the wallet PIN (wrong or locked PIN is
refused as ever), a balance above `LOW_BALANCE_STOP_RWF`, an active account, a startable connector (available or
preparing), an online charger, a tariff and no other open session on the connector. An authorized connector nobody
plugs into is not left held: the session fails with `start_timeout` after `START_TIMEOUT` and its hold is released
(`ExpireStalledStarts`). The audit row `session.authorize` records `start: "qr"` or
`start: "app"` (never the token), and the idempotency fingerprint treats the two as different intents: the same
`Idempotency-Key` with a token added or dropped is `idempotency_conflict`. A session authorized before this row
existed replays as `qr`. (`TestAppStart_*` in `backend/internal/sessions/app_start_test.go`)

## 9. Open items

- The session limits in the seed (720 min / 84,000 Wh) are placeholders for the owner to confirm (R50).
- Staff resolution of `reconciliation_pending` sessions: done in Task 18 (section 5b).

## Data retention

The public privacy text (`web/src/legal/locales/*.json`) promises that one-time codes are deleted about a day
after use or expiry and that sign-in tokens are deleted about a month after they expire or are revoked. The
retention worker (`backend/internal/retention`, started from `cmd/api`) makes that true. If you change a default
below, change the privacy text in every language too.

| What | Deleted when | Setting (default) |
|---|---|---|
| `otp_codes` | consumed or expired, and the later of the consumed and expiry times is older than the window | `OTP_RETENTION` (24h) |
| `refresh_tokens` | the row expired or was revoked (whichever came first) longer ago than the window | `TOKEN_RETENTION` (720h, 30 days) |

- A pass runs at start and then every `RETENTION_INTERVAL` (default 1h). A Postgres advisory lock means two
  processes never purge at once; a process that finds it held skips that pass.
- Tokens go row by row. A live row never matches. A used but unexpired row stays until it expires plus the window,
  so the reuse window is unchanged. `revokeFamily` sets `revoked_at` on every unrevoked row of the family, so the
  "family revoked" check keeps working inside the window. Rotated rows are never revoked, they only expire, so a
  per-family rule would keep a daily-refreshing customer's old rows forever. The one behaviour lost: replaying a
  token more than `TOKEN_RETENTION` past its expiry returns plain invalid instead of revoking the family
  (accepted).
- Each statement deletes at most 1000 rows, loops until a short batch, and a pass stops after 100 batches per
  statement (the next pass continues). One log line per pass reports counts only, never codes, phones or tokens.
- Not purged, and an open policy item: `audit_logs`, the wallet ledger, receipts, payments and charger events.
