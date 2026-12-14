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
  actually stops).

## 2. Automatic stop

The charging session is stopped (RemoteStop, state `stop_requested`) when, checked on every meter sample and by the
watchdog every 5 s:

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

## 3. Stopping

- **A session is completed only when the charger's StopTransaction arrives.** An accepted RemoteStop moves it to
  `stopping`; it is still metered and its hold is kept. (`TestStopConfirmedOnlyOnStopTransaction`)
- **Rejected** RemoteStop: the session goes back to `charging` (reason cleared) and staff get a `remote_stop_rejected`
  alert; while a limit still holds, the watchdog asks again. (`TestRemoteStopRejected_StaysCharging`)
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
| Reconnect, connector `Available` and no transaction | completed from the last sample, `stop_reason = lost_contact`, alert `lost_contact` (energy after the last sample is not billed); a StopTransaction arriving later with more energy raises `late_stop_transaction` and bills nothing | `TestReconnect_AvailableNoTransaction_LostContact` |
| Still silent after `INTERRUPTED_GRACE` (default 10 min) | `reconciliation_pending`, alert `reconciliation_pending`; the hold is kept until staff resolve it or a StopTransaction settles it | `TestDisconnect_PastGrace_ReconciliationPendingWithAlert` |

## 6. Reconciliation (every `RECONCILE_INTERVAL`, default 5 min)

- **Adoption**: a session still waiting to start whose charger transaction is running (its StartTransaction callback
  was lost) is moved to `charging` instead of failing and releasing its hold; the start-timeout expiry does the same.
  (`TestReconcile_AdoptsStartingSessionWithActiveTransaction`, `TestExpireStalledStarts_AdoptsInsteadOfFailing`,
  `TestStopTransactionBeforeAdoption_Settles`)
- **Orphan transactions** (R105): a charger transaction still running that no `charging`, `stop_requested`, `stopping`
  or `interrupted` session holds (a failed or never-started session, a used authorization, a `reconciliation_pending`
  session) is asked to stop: alert `orphan_transaction` (subject `session:<id>`, or `ocpp_transaction:<n>` when no
  session owns the tag), then RemoteStop. At most 3 attempts per transaction (counted durably as `orphan_remote_stop`
  charger events) and 20 transactions per pass. A transaction whose session completed as `lost_contact` is not an
  orphan: its charger reported the connector free. (`TestReconcile_OrphanTransactionStopped`,
  `TestReconcile_OrphansBoundedPerPass`, `TestLateStartAfterAuthorizationExpired_Orphan`)

## 7. Alerts

Staff alerts are `notifications` rows (kind `alert`), one open alert per kind and subject. The subject of a session
alert is `session:<id>`. Alert texts carry ids and amounts only: never an id_tag, a token or a phone number.

| Kind | Raised when |
|---|---|
| `orphan_transaction` | a charger transaction runs with no session to bill it |
| `remote_stop_rejected` | the charger refused a RemoteStop |
| `remote_stop_unanswered` | 3 RemoteStop tries got no answer |
| `stop_transaction_missing` | an accepted stop produced no StopTransaction within the grace |
| `reconciliation_pending` | an interrupted session stayed silent past the grace |
| `lost_contact` | a session was completed from its last sample |
| `late_stop_transaction` | a StopTransaction arrived after a `lost_contact` completion with more energy |
| `unbilled_shortfall` | settlement could not take the whole cost |

## 8. Open items

- The session limits in the seed (720 min / 84,000 Wh) are placeholders for the owner to confirm (R50).
- Staff resolution of `reconciliation_pending` sessions (release or settle the kept hold) is part of the admin console
  (Task 18).
