# Enebula — ESP32 OCPP Retrofit Module

**A fallback hardware workstream of the Enebula EV Charging Platform.**

> **Status: ON HOLD — kept as a contingency, not the primary path.**
>
> When this document was first written, we believed the chargers at Dove
> Hotel were generic OEM units with no path to OCPP, so we scoped a custom
> ESP32-based retrofit module. We later discovered (see `MANUFACTURER_INTEGRATION.md`)
> that the actual manufacturer — WeGood / weguyun.com — sells an official
> WiFi OCPP 1.6 add-on module for these exact chargers, and has confirmed
> it can connect to a third-party platform like Enebula.
>
> **The primary hardware path is therefore: buy the manufacturer's official
> OCPP module, install it, configure it to point at the Enebula server.**
> No custom hardware needed for Dove.
>
> This document is kept and maintained because the design is still useful
> for **future hotels with chargers from other manufacturers that do not
> sell an OCPP module.** The architecture below — ESP32 as a standard
> OCPP 1.6J charge point, control via the charger's own emergency-stop
> interlock, independent three-phase metering — is generic and will work
> on most chargers. Build it only when a hotel comes onboard with hardware
> that genuinely needs it.

---

## 1. The problem this would solve

The chargers at Dove Hotel are generic Chinese OEM **22 kW three-phase**
GB/T units, typically operated around 7 kW in practice. They work, but
they are operated manually and they do not support OCPP — the platform
cannot start them, stop them, or read their energy consumption.

Replacing them wastes a working hardware investment. This module retrofits
them: a small device added inside each charger that gives it the one
capability it lacks — being controllable over the internet — by adding
**independent sensing** and **one control point** that the charger's own
firmware already understands.

---

## 2. The two key decisions that define the design

### 2.1 The module presents itself as an OCPP 1.6J charge point

The ESP32 talks to the Enebula platform as a standard OCPP 1.6J charge
point. Why this matters: the platform will eventually host several kinds
of charger — these retrofitted units, commercial OCPP AC chargers, future
DC chargers. If the ESP32 speaks OCPP, **every charger type uses the same
one path** into the platform: the platform's `OcppAdapter`. One protocol,
one adapter, no separate scheme for retrofitted units.

OCPP 1.6J (JSON over WebSocket) is light enough for an ESP32, has mature
client libraries, and is the realistic standard for AC charging today.
OCPP 2.0.1 is heavier and its ESP32 support story is thinner — leave it
for later, for hardware that needs it.

### 2.2 Control is via the charger's emergency-stop interlock

The original plan was to tap the charger's main board over UART. That
turned out to be infeasible — the protocol is proprietary and could not be
decoded. Instead, the ESP32 uses a control point the charger already
understands: its **emergency-stop circuit**, combined with the charger's
**"auto-start" mode**.

The behaviour observed on these chargers:
- The emergency button is a true interlock: while engaged, charging
  **cannot start** AND any active session stops.
- The charger has an "auto-start" mode: with that set, the charger begins
  charging on its own whenever a car is plugged in — no RFID tap, no
  button press needed.

Combine those two and one relay across the emergency-stop line gives the
ESP32 full two-way control:

| ESP32 relay state | Effect on charger |
|---|---|
| Emergency line **engaged** (default) | Charging blocked. A plugged-in car sits idle. |
| Emergency line **released** | Charger (in auto-start) begins charging immediately. |
| Re-engage during a session | Charger does its own graceful stop. |

This is better than the contactor approach originally scoped:
- No need to switch 22 kW on the power path — only a low-voltage signal pair.
- The charger does its own pilot-signal handshake with the car for both
  start and stop — exactly as it was designed to.
- The module is **charger-agnostic**: works on any charger with an
  emergency interlock and an auto-start setting. Important for expanding
  to more hotels with mixed hardware.

### 2.3 The fail-safe property (critical)

The ESP32's **resting, unpowered state must be "emergency engaged."**
If the ESP32 crashes, loses power, or loses connectivity, the emergency
line falls back to engaged and the charger stops or refuses to start.
The safe state is the default state.

This requires deliberate wiring:
- Emergency-stop circuits are almost always **normally-closed** for
  safety (break the wire = stop). Confirm with a multimeter on the
  actual charger before designing the relay circuit.
- The ESP32's relay must be wired so the relay's **de-energised** state
  matches the charger's "stopped" condition. Energise the relay to allow
  charging; de-energise it (the default on power loss) to block it.

---

## 3. Independent sensing — the metering side

Because the charger's main board cannot be queried, the ESP32 measures
power consumption with its **own** instruments fitted inside the charger
enclosure. It does not trust or read anything from the charger's logic.

This is a clean architecture: the ESP32 is a parallel observer of the AC
power path. It reports what it measures, the platform bills based on what
the ESP32 reports.

The charger is **three-phase 22 kW**, so:
- Sensing must cover all three phases (L1, L2, L3).
- Total energy is the sum across all three phases.
- A purpose-built three-phase energy meter is strongly preferred over raw
  current/voltage sensors with ESP32-side calculations — see meter
  options in §5 below. The meter touches billing; getting it right matters.

---

## 4. How the module fits the overall system

```
   Guest's phone                 Enebula Platform              Retrofit module
   (QR scan, web app)             (cloud server)                (inside charger)
        |                             |                              |
        |  HTTP                       |   OCPP 1.6J                  |
        +-----------> [ API layer ]   |   (WebSocket + JSON)         |
                          |           |                              |
                          v           |                              |
                   [ session service ]<------ OcppAdapter -----------+
                   [ wallet service  ]        (one adapter,          |
                   [ payment service ]         all OCPP hardware)    |
                                                                     v
                                              [ ESP32 + 3-phase meter +        ]
                                              [ relay across E-stop interlock  ]
                                                                     |
                                                                     v
                                                          [ existing 22 kW charger ]
                                                          [ (set to auto-start)    ]
```

The software platform already talks only to an abstract `ChargerAdapter`.
The `OcppAdapter` is one implementation of that contract. The retrofit
module is one device the `OcppAdapter` talks to. Nothing in the session,
wallet, or payment services changes when retrofitted chargers come online.

---

## 5. Bill of materials (per charger)

Indicative — exact parts confirmed during the bench build.

| Component | Purpose | Notes |
|---|---|---|
| ESP32 dev module (e.g. WROOM-32) | OCPP client, control logic | Wi-Fi built in; later add 4G if needed |
| **3-phase energy meter — TBD** | Measure kWh across L1, L2, L3 | See meter options below |
| Relay module, low-voltage signal-rated | Switch the emergency-stop line | Must be wired fail-safe (§2.3) |
| 230 V → 5 V power supply, small | Power the ESP32 from mains | e.g. Hi-Link HLK-5M05 — take from one phase + N |
| Status sensing inputs | Detect cable connected / fault if available | Depends on what the charger exposes |
| Enclosure, terminals, wiring, fuse | Safe, tidy installation inside the charger | Match the charger's existing IP rating |

### Meter options — to be confirmed on the Kigali market

The meter is the only unresolved variable. Three realistic options:

**Option A — DIN-rail 3-phase Modbus meter (recommended where available).**
Examples: SDM630-Modbus, DTS238-7 ZN/S, Eastron SDM72D-M-3P. The ESP32
reads kWh, instantaneous power, voltage, and current per phase over
RS485 Modbus RTU. Factory-calibrated, purpose-built for billing,
typically MID-certified. Lead approach if sourceable in Kigali.

**Option B — DIN-rail 3-phase meter with pulse output.** Cheaper and
simpler. Emits one pulse per fixed amount of energy (e.g. 1000 imp/kWh).
ESP32 counts pulses. No live power/voltage/current data, only cumulative
kWh — but that's all billing strictly needs. Good fallback if Modbus
meters are scarce or expensive locally.

**Option C — Raw 3-phase current transformers + voltage sensing into the
ESP32.** Cheapest in parts, most flexible. The ESP32 computes power from
raw samples. Listed for completeness but **not recommended** for a system
that touches money: you own the three-phase calculation, calibration, and
accuracy across all conditions. Save for a specialised use case.

**Action:** check Kigali suppliers, decide between Options A and B based
on availability and price. The rest of this document does not change
based on which is chosen.

---

## 6. Firmware responsibilities

The ESP32 firmware, broken into clear modules:

1. **Connectivity.** Maintain Wi-Fi (later 4G), reconnect on drop.
   Default to safe state (emergency engaged) during outages.
2. **OCPP client.** Hold the WebSocket to the platform. Implement the
   OCPP 1.6J message set:
   - Outgoing: BootNotification, Heartbeat, StatusNotification,
     MeterValues, StartTransaction, StopTransaction.
   - Incoming: RemoteStartTransaction, RemoteStopTransaction,
     ChangeConfiguration, Reset.
3. **Energy metering.** Read the chosen meter (Modbus or pulse counting).
   Accumulate kWh. Provide readings to the OCPP client at MeterValues
   intervals (typically every 30–60 seconds during a session).
4. **Power control.** Drive the emergency-stop relay open/closed. Enforce
   the fail-safe default: de-energised relay = emergency engaged = no
   charging. Energise the relay only while a session is authorised.
5. **Status reporting.** Map observable conditions to OCPP charge-point
   states (Available, Preparing, Charging, Finishing, Faulted). Without
   cable-connected sensing, "Available" and "Preparing" may collapse —
   acceptable for a first version.
6. **Local safety.** Independent of the platform:
   - On boot: relay de-energised, no charging.
   - On connection loss mid-session: re-engage emergency after a defined
     grace period (e.g. 60 s), stopping the session safely.
   - On any sensed fault: re-engage emergency immediately, send a
     `StatusNotification` with `Faulted` when connectivity returns.

---

## 7. Build sequence (bench first, charger last)

A deliberate, test-each-step sequence — same discipline as the software
platform.

**Step 7.1 — Confirm the charger's E-stop and auto-start behaviour.**
Already partly done. Final checks at the charger:
- Confirm normally-closed vs normally-open on the emergency line
  (multimeter across the button's terminals, button not pressed).
- Confirm the latching behaviour (twist-release vs momentary).
- Confirm auto-start mode is settable persistently in the charger's
  app/config, not just per-session.

**Step 7.2 — Source the meter.** Check the Kigali market, pick Option A
or B from §5, order one for the bench.

**Step 7.3 — ESP32 OCPP client on the bench.** No power switching yet,
no meter yet. Get an ESP32 connecting to the Enebula platform as an OCPP
1.6J charge point: BootNotification, Heartbeat, StatusNotification.
Prove the platform's `OcppAdapter` (built in parallel by the software
track) sees the ESP32 as a registered charger.

**Step 7.4 — Add the meter.** Wire the meter to the ESP32 (Modbus RS485
or pulse input depending on the option chosen). Read kWh correctly.
Send MeterValues to the platform. Verify accuracy against a known
single-phase test load first, then a three-phase load if available.

**Step 7.5 — Add the emergency-stop relay.** Wire the relay across a
**simulated** emergency-stop circuit (a bench switch — NOT yet a real
charger). Verify:
- Relay default (unpowered ESP32) = emergency engaged.
- RemoteStartTransaction → relay energises → emergency released.
- RemoteStopTransaction → relay de-energises → emergency re-engaged.
- ESP32 power-cycled mid-session → relay falls to safe state.

**Step 7.6 — Integrated bench test.** Full cycle on the bench: platform
starts a session → relay releases emergency → meter reports kWh in
MeterValues → platform stops → relay re-engages emergency → final
StopTransaction with cumulative kWh. This is the exact end-to-end flow
already proven with the software simulator, now with real hardware.

**Step 7.7 — Install on one charger at Dove.** Qualified electrician
does the work. Wire the meter into the AC path, wire the relay across
the real emergency-stop line, power the ESP32 from mains. Set the
charger to permanent auto-start. Verify one full real charging session
end-to-end, with a real car if possible.

**Step 7.8 — Side-by-side stability period.** Run one charger
automated, one still manual, for a defined period (e.g. two weeks).
Compare uptime, billing accuracy, guest experience. Fix anything found.

**Step 7.9 — Second charger, then done.** Retrofit the second charger
once the first is stable. Both Dove chargers controllable by the platform.

---

## 8. What this needs on the software side

The only new piece on the **software** platform is the `OcppAdapter` —
a new file in `app/charger/` implementing the existing `ChargerAdapter`
contract, registered under the adapter type `"ocpp"`. A charger row's
`adapter_type` is changed from `"simulator"` to `"ocpp"` and the platform
talks to the real retrofitted charger instead of the simulator. Nothing
in the session, wallet, or payment services changes.

The `OcppAdapter` can be built and tested against an OCPP simulator
(plenty exist as open-source tools) **before the ESP32 firmware is
ready** — the two tracks stay decoupled, exactly as the software and
hardware tracks have all along.

---

## 9. Status & open items

Firmware build has **started** — see [`../firmware/`](../firmware/). Stage 1
(Wi-Fi + OCPP BootNotification/Heartbeat to the platform) is implemented with
PlatformIO + MicroOcpp, with the fail-safe relay control, the energy-meter
abstraction (MockMeter now, JSY-MK-333 stub for later), and the watchdog /
connection-loss safety structured to slot in as Stages 2–4. Bench-test
instructions per stage are in `firmware/README.md`.

**Resolved:**
- Architecture: ESP32 as OCPP 1.6J charge point.
- Control: relay across emergency-stop interlock + charger in auto-start.
- Sensing: independent three-phase metering inside the charger enclosure.
- Fail-safe: relay default state = emergency engaged = no charging.

**Open — Mz to confirm:**
- Three-phase energy meter choice (Option A or B, after Kigali market check).
- Final electrical details of the emergency-stop line on the actual
  chargers (normally-closed/open, latching, voltage on the line).

**First action when build starts:** Step 7.1 — final electrical
confirmation at the charger.
