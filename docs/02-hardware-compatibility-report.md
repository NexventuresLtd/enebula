# 02 - Hardware compatibility report

Phase 0 report. Date: 2026-12-14.

Scope: the two chargers at Dove Hotel Kigali, the manufacturer's OCPP module, and the rule that keeps
hardware-specific behavior out of the platform core. Hardware facts are copied from `docs/MANUFACTURER_INTEGRATION.md`
(written before this branch). **Nothing in this report has been verified on a physical charger**, and the platform
must not claim OCPP support at Dove until it is (spec, "Anti-goals").

## 1. Facts as recorded (source: `docs/MANUFACTURER_INTEGRATION.md`)

| Item | Recorded fact |
|---|---|
| Manufacturer | WeGood / weguyun.com (Chinese OEM) |
| Companion app | WeGoodCharger (iOS, Android, WeChat mini-program) |
| Units at Dove | "two x 22 kW three-phase GB/T chargers, typically operated around 7 kW" |
| Add-on | Manufacturer-supplied WiFi OCPP module, latest known version v4.0; "installs into a slot already present on the charger" |
| Configuration | WeGoodCharger app, "PlatformSetting" screen: choose platform type "OCPP (1.6)", enter the server **host address**, **port** and a **Pile Number** (the charger's identifier on our platform) |
| Firmware | The OCPP feature requires charger firmware **20.0 or above** |
| Direction | The module connects **out** from the charger to our server; the platform hosts the OCPP endpoint |
| Manufacturer's technical team (quoted in that doc) | "OCPP module can realize remote operation, but it needs network support. At present, we haven't built an overseas commercial platform ourselves. We can only ensure that the data you need is uploaded to your commercial platform." |
| Status in that doc | "confirmed at the strategic level; awaiting operational details from the manufacturer" |

The doc's own reading of the quote ("start, stop, status, metering") is an interpretation by the team, not a manufacturer
statement. The follow-up message it drafts (seven questions) has not been answered.

## 2. The rating discrepancy: 22 kW three-phase versus 7 kW

| Source | Says |
|---|---|
| `docs/MANUFACTURER_INTEGRATION.md` sections 1 and 3; `docs/ESP32_OCPP_RETROFIT_MODULE.md` section 1 | 22 kW three-phase GB/T, typically run around 7 kW |
| `legacy/README.md`, `legacy/app/init_db.py` seed, `legacy/app/charger/simulator.py` | 7 kW (`power_kw=7.0`, "two 7 kW GB/T chargers") |
| Owner's prompt (via the spec) | 7 kW |

These can all be true at once (a 22 kW three-phase nameplate on a unit limited by its supply or setting to about
7 kW) or not (the units may be 7 kW single-phase, or the doc may be wrong). The record does not say. It matters
for: `chargers.rated_kw` and the "max kW" shown to customers, the connector's rated current, the three-phase versus
single-phase meter, supply sizing and the RURA licence file (`docs/03`), MeterValues scaling, and load management.

**Rule until resolved:** the seed uses 7 kW with `is_simulated: true` (plan Task 7), clearly a placeholder. A physical
charger row is created only after its nameplate and the manufacturer's answer are recorded. **How to resolve:**
photograph the nameplate and serial label; read the model, firmware and rated power from the WeGoodCharger app; ask the
manufacturer with the serial numbers; confirm with a clamp-meter reading during a charge. Record the result in
`docs/commissioning-dove.md` (Task 26) and update this report.

## 3. Every unverified hardware claim

Each line is an assumption someone has made, in the docs or in the plan, that has not been tested on the Dove units.
IDs are used by `docs/commissioning-dove.md`.

| ID | Claim or assumption | Where it appears | What would verify it |
|---|---|---|---|
| U1 | Rated power is 22 kW three-phase, run at about 7 kW (or is 7 kW) | MANUFACTURER_INTEGRATION, owner's prompt | Nameplate, app, manufacturer, clamp meter |
| U2 | Model and serial numbers | not recorded anywhere | Photograph the labels |
| U3 | Current firmware is 20.0 or above | MANUFACTURER_INTEGRATION section 6 (open) | Read in the WeGoodCharger app or ask with serials |
| U4 | These exact chargers have the module slot and accept the v4.0 module | MANUFACTURER_INTEGRATION question 1 | Written manufacturer confirmation |
| U5 | Module price, lead time and shipping to Rwanda | question 2 | Quote |
| U6 | The module speaks standard OCPP 1.6J (JSON over WebSocket) with the messages the platform needs | questions 4 and 6 | Manufacturer message list, then a live connection test |
| U7 | "Remote operation" means RemoteStartTransaction and RemoteStopTransaction actually work | team's reading of one quote | Test on a real unit |
| U8 | The module can present per-charger credentials (HTTP Basic auth) and use TLS (`wss`) | **not documented at all**: only host, port, Pile Number are listed | Manufacturer answer; test |
| U9 | The Pile Number becomes the last URL path segment `/ocpp/<id>` | legacy `ocpp.py` assumes it | Test connection and read the request path |
| U10 | A single connector with `connectorId` 1 | legacy hard-codes `connectorId: 1` | `StatusNotification` from a real unit |
| U11 | MeterValues carry `Energy.Active.Import.Register`, unit Wh (kWh is converted), at a usable interval | legacy `_extract_kwh`, plan Task 12 | Capture real `MeterValues` |
| U12 | Energy meter is certified (class 1 or better, tamper-proof) | question 5; RURA Annexes I/II require it for billing | Certificate or datasheet |
| U13 | The charger can be set to refuse power until a RemoteStart (no plug-and-charge, no free vend) | assumed by the whole payment design | Configuration test: plug in a vehicle with no session |
| U14 | App control (WeGoodCharger) and platform control can coexist, or the platform connection is exclusive | question 6 | Manufacturer answer; test |
| U15 | Behavior when the connection drops mid-session (continues, stops, queues the transaction) | platform assumes continue-then-reconcile (plan Task 15) | Pull the network during a test charge |
| U16 | Whether the chargers are AC or DC (GB/T has both) | plan seeds `GBT_AC` | Nameplate, connector inspection |
| U17 | Wi-Fi coverage at the bays, uplink reliability, outbound port access | not assessed | Site survey with the hotel's IT |
| U18 | Charger type approval / conformity certificate for Rwanda | RURA Annex V lists it for a construction permit (`docs/03`) | Certificate from the manufacturer or RSB |

U1, U8, U13 and U15 can each change the design, not just the schedule.

## 4. The manufacturer-adapter isolation rule

This is the rule every later task follows.

1. **The core speaks OCPP 1.6J and nothing vendor-specific.** The `ocpp` gateway (Task 12) exposes
   `RemoteStart`, `RemoteStop`, `ChangeAvailability`, `Reset` and feeds the `SessionSink` (connect, disconnect,
   status, start, meter, stop). Sessions, wallet, tariffs and receipts never see which manufacturer sent a message.
2. **If a charger does not support standard OCPP 1.6J, or needs quirks, it sits behind a documented adapter.** One
   package per manufacturer, selected by `chargers.protocol` (the successor to main's `adapter_type`). The adapter
   only translates (units, connector ids, missing messages, authentication). It has its own tests and its own
   page in `docs/` saying what it changes and why. Business rules never move into an adapter.
3. **Never fabricate hardware capability.** A capability is "no" until evidenced on the unit. Concretely: no
   estimated or interpolated meter values, no assumed "started" or "stopped", no "available" without a live
   connection (`EffectiveStatus`, Task 8). Simulated telemetry is flagged `simulated` in every record and shown as
   SIMULATED in the UI; it is never mixed with real telemetry.
4. **A lost or silent charger is a stated condition, not a guess.** The session stays unresolved
   (`interrupted`, then `reconciliation_pending` after the grace period) and an alert is raised.
5. **Capability facts live with the charger's commissioning record** (`docs/commissioning-dove.md`) until a schema
   column is justified by a feature that uses it.

Fallback hardware: if a future site has chargers with no OCPP path, the ESP32 retrofit
(`docs/ESP32_OCPP_RETROFIT_MODULE.md`, `firmware/`) presents itself as a standard OCPP 1.6J charge point and fails to
"charging blocked". It is not needed for Dove and is untouched by this work (parity row P16).

## 5. What the platform currently assumes about OCPP

All of the following are assumptions until U6 to U15 are closed.

| Assumption | Origin |
|---|---|
| WebSocket subprotocol `ocpp1.6`, path `/ocpp/{chargerIdentity}`, charger initiates the connection | legacy `ocpp.py`, plan Task 12 |
| HTTP Basic auth per charger, plain connections refused except loopback unless TLS terminates at Nginx | plan Task 12 (new; main had no auth) |
| `BootNotification` answered `Accepted` with `interval` 30; offline after 90 s of silence | plan constants |
| Start by `RemoteStartTransaction` with a one-use `idTag` (16 hex, 2-minute expiry); session is `charging` only when the charger sends `StartTransaction` | plan Tasks 12, 14 |
| Stop by `RemoteStopTransaction`; a session is `completed` only on `StopTransaction` | plan Task 15 |
| Energy from `MeterValues` `Energy.Active.Import.Register`, kWh converted to Wh, `meterStart`/`meterStop` in Wh | legacy `_extract_kwh`, plan Task 12 |
| `Heartbeat`, `StatusNotification`, `Authorize`, `ChangeAvailability`, `Reset` supported | plan Task 12 |

### 5.1 What the Task 12 gateway does that the hardware must be checked against

The gateway (`backend/internal/ocpp`) implements the OCPP 1.6 specification; none of this has been tested
against a WeGood charger or its WiFi module. Check each at commissioning (U6 to U15):

| Gateway behaviour | Unknown |
|---|---|
| Upgrade needs HTTP Basic auth with username = Pile Number = path identity (exact case); in production a plain `ws://` upgrade is accepted only through the trusted Nginx with `X-Forwarded-Proto: https` | U8, U9 |
| Only subprotocol `ocpp1.6` is accepted; a client that offers none is refused (400) | U6 |
| Frames over 64 KiB close the connection; more than 50 calls per second are refused | U6, U11 |
| Energy readings: only `Energy.Active.Import.Register` without a phase (default measurand), unit `Wh` or `kWh` (and power `W`/`kW`); per-phase, `SignedData` and other measurands are kept only in the raw event | U11 |
| Values below 1 Wh (for example `12.3456` kWh) are truncated, never rounded up | U11 |
| A `StopTransaction` timestamp earlier than the start (a clock reset) is stored as the start time; `meterStop` below `meterStart` is kept and flagged `meter_anomaly` | U15 |
| A queued `StartTransaction` replayed after a reconnect gets the same transaction id | U15 |
| Silence (no frame, no WebSocket ping) for more than 90 s closes the connection | U15, U17 |
| `ChangeAvailability` answered `Scheduled` is treated as not accepted | U7 |

## 6. Commissioning questionnaire for the manufacturer

Send in writing, with the two serial numbers. Replaces and extends the seven questions in
`docs/MANUFACTURER_INTEGRATION.md` section 3. Names of configuration keys are those of the OCPP 1.6 specification;
ask which the module supports.

**A. Identity and compatibility**
1. Model, rated power per phase, number of phases and AC/DC type of each unit; confirm the nameplate (U1, U16).
2. Does the module (v4.0 or current) fit these exact units? Price, lead time to Kigali, warranty effect (U4, U5).
3. Current firmware of each unit and how to read it. Firmware 20.0 or above is required: update procedure, cost,
   who performs it (U3).

**B. OCPP version and messages**
4. Exact OCPP version and transport (1.6J over WebSocket, subprotocol string). Is 2.0.1 on the roadmap?
5. Supported messages, both directions: `BootNotification`, `Heartbeat`, `StatusNotification`, `Authorize`,
   `StartTransaction`, `StopTransaction`, `MeterValues`, `RemoteStartTransaction`, `RemoteStopTransaction`,
   `ChangeAvailability`, `Reset`, `TriggerMessage`, `GetConfiguration`, `ChangeConfiguration`, `UnlockConnector`,
   `DataTransfer` (any vendor extensions). Any non-standard behavior (U6, U7).
6. Connector ids: how many connectors per unit, which id each gun uses, and how `connectorId` 0 is used (U10).
7. `RemoteStartTransaction`: is `connectorId` required, how is `idTag` handled (length, case), what is returned when
   no vehicle is plugged in, and does the transaction start on plug-in afterwards.

**C. Authentication and security**
8. Can the module send HTTP Basic credentials in the WebSocket upgrade, and use `wss` (TLS version, certificate
   validation, custom CA)? Which OCPP security profile is supported (U8)?
9. Is the Pile Number placed as the last path segment of the URL, and what characters are allowed (U9)?
10. Can charging be set to require remote authorisation (no plug-and-charge, no free mode)? Which configuration keys:
    `AuthorizeRemoteTxRequests`, `LocalPreAuthorize`, `LocalAuthorizeOffline` (U13).

**D. Metering**
11. `MeterValues`: measurands sent (energy import register, power, current, voltage), **units (Wh or kWh)**, context,
    sampling interval, and the keys `MeterValuesSampledData`, `MeterValueSampleInterval`, `ClockAlignedDataInterval` (U11).
12. Is the final reading sent in `StopTransaction` (`meterStop`, transaction data)? Is the register monotonic and does it
    survive a reboot?
13. Meter accuracy class and certification (MID, OIML or equivalent), tamper protection, calibration interval (U12).

**E. Behavior under failure**
14. Connection loss during a transaction: does the unit keep charging, stop, or queue messages and the transaction?
    Reconnect and retry back-off; is `StopTransactionOnEVSideDisconnect` honored (U15)?
15. `HeartbeatInterval` the unit honors; WebSocket ping interval; clock source and time zone.
16. Can the WeGoodCharger app keep working alongside the platform connection, or is the connection exclusive (U14)?

**F. Network**
17. Wi-Fi bands supported (2.4 GHz only?), DHCP or static IP, DNS name or IP for the server, outbound port(s) needed
    (U17).

**G. Documents**
18. The module's technical documentation, supported-message list, firmware release notes, a type-approval or
    conformity certificate for Rwanda (U18), installation drawings, and access to a test unit or test platform.

## Unknowns and risks

- **Credentials may not be possible (U8).** The plan's gateway refuses chargers without the right password. If the
  module cannot present Basic auth, the choices are a per-charger secret in the URL path, a source-IP allow-list, or a
  reverse proxy in front. Each weakens or reroutes the design; decide only after the manufacturer answers.
- **Plug-and-charge would bypass payment (U13).** If the units start delivering power on plug-in, no software can
  enforce prepayment. This is the single most important question.
- **Metering legality (U12).** RURA Annexes I and II require certified class 1 energy meters for billing
  (`docs/03`). An uncertified in-charger meter would block a licence or force a separate meter.
- **Three-phase versus single-phase (U1).** The wrong rating gives wrong "max kW" labels and may mean a wrong meter
  assumption.
- **Manufacturer responsiveness.** `docs/MANUFACTURER_INTEGRATION.md` section 6 still lists "send the follow-up
  message" as an open item, and the manufacturer's last recorded reply is "some months" old. The module is a
  single-vendor dependency, and the manufacturer says it has no overseas platform of its own.
- **No hardware has been touched.** Every Dove charger row in the first stretch is a simulator and says so. The
  20 pilot acceptance criteria in `docs/commissioning-dove.md` will all start as "not verified on hardware".
- **Stale doc.** `docs/MANUFACTURER_INTEGRATION.md` section 5 says the `OcppAdapter` is "to be written"; it exists in
  `legacy/` and is being rebuilt in Go (Task 12).
