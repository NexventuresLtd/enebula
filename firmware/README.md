# Enebula ESP32 Retrofit Firmware

Firmware for an **ESP32-WROOM-32** that retrofits a non-OCPP EV charger so the
Enebula platform can start it, stop it, and meter its energy. It presents
itself as a standard **OCPP 1.6J** charge point (via the
[MicroOcpp](https://github.com/matth-x/MicroOcpp) library) and controls the
charger by switching **one relay across the charger's emergency-stop line**.

Full design rationale: [`../docs/ESP32_OCPP_RETROFIT_MODULE.md`](../docs/ESP32_OCPP_RETROFIT_MODULE.md).

> This is the **fallback** hardware path (for chargers with no OCPP option).
> Dove's chargers have a manufacturer OCPP module as the primary path — but
> the platform's `OcppAdapter` is identical either way, so this firmware
> connects to exactly the same server endpoint.

---

## The one rule: fail-safe to "charging blocked"

The relay defaults to **de-energised = charging blocked**, and every failure
mode lands there:

| Situation | Relay | Charging |
|---|---|---|
| Power-on / boot | de-energised | blocked (SAFE) |
| Platform authorises a paid session (RemoteStart) | energised | allowed |
| RemoteStop / session end / wallet empty | de-energised | blocked |
| Wi-Fi or OCPP lost | de-energised | blocked |
| Firmware crash / hang (watchdog resets) | de-energised | blocked |

There is no code path that leaves the relay energised after a fault. When in
doubt, the firmware fails to **blocked**.

---

## Wiring

### Relay across the emergency-stop line

The relay's **NC (normally-closed)** contacts go **in parallel with the
charger's normally-open emergency-stop button**:

```
   charger E-stop button (normally-open)
   ──o   o──┐
            ├──  to charger control board
   relay NC ┘
   (across the same two terminals)
```

- **Relay de-energised** → NC **closed** → same as the E-stop being pressed →
  charger **blocked**. This is the default and power-on state.
- **Relay energised** → NC **open** → E-stop released → charger (in **auto-start**
  mode) begins charging when a car is plugged in.

Set `RELAY_ACTIVE_HIGH` in `config.h` to match your relay module
(active-high vs active-low — i.e. which GPIO level energises the coil).

> **Confirm at the charger first** (Step 7.1 in the design doc): verify the
> E-stop line's normally-open/closed behaviour with a multimeter, and that
> auto-start is settable persistently. Wire the relay to match.

### Fail-safe during reset (important)

When the ESP32 resets, its GPIOs briefly go high-impedance (floating). The
relay **must be de-energised while the control pin floats**, or there is a
window where charging is allowed during a crash-reset. Ensure this in hardware:

- Add a pull resistor on the relay control line so the floating level
  **de-energises** the coil (pull-down for an active-high module, pull-up for
  active-low), **and/or** choose a relay module whose input defaults to
  de-energised with no drive.
- Verify it: with the ESP32 held in reset (or unpowered), confirm with a
  multimeter that the relay is de-energised and the charger is blocked.

### Pin map (defaults in `config.h`)

| Signal | GPIO | Notes |
|---|---|---|
| Relay control | **26** | to the relay module IN pin |
| Status LED | **2** | onboard LED, mirrors relay state |
| JSY-MK-333 RX2 | **16** | ESP32 RX ← meter TX (future) |
| JSY-MK-333 TX2 | **17** | ESP32 TX → meter RX (future) |
| Power | — | 230 V→5 V supply (e.g. Hi-Link HLK-5M05) into 5V/GND |

The JSY-MK-333 meter (3-phase, Modbus RTU over TTL) is **not wired yet** — the
firmware ships with a `MockMeter`. UART2 (16/17) is reserved for it.

---

## Configuration

Everything site-specific is in [`src/config.h`](src/config.h). Before building,
set at least:

```c
#define WIFI_SSID          "..."                         // your Wi-Fi
#define WIFI_PASSWORD      "..."
#define OCPP_BACKEND_URL   "ws://<platform-ip>:9000/ocpp" // no trailing slash
#define OCPP_CHARGE_BOX_ID "DOVE-01"                       // this charger's code
```

The device connects to `OCPP_BACKEND_URL/OCPP_CHARGE_BOX_ID`, e.g.
`ws://192.168.1.50:9000/ocpp/DOVE-01`. That's the platform's OCPP WebSocket
server (`app/charger/ocpp.py`, port 9000, path `/ocpp`).

---

## Build & flash (PlatformIO)

PlatformIO, not the Arduino IDE, for a reproducible version-pinned build.

```bash
cd firmware
pio run                          # build
pio run -t upload                # flash over USB
pio device monitor               # serial log @ 115200
# or in one go:
pio run -t upload -t monitor
```

Dependencies (MicroOcpp 1.2.0, ArduinoJson 6.20.1, WebSockets 2.4.1) are pinned
in `platformio.ini` and fetched automatically on first build.

---

## Build in stages

Set `FIRMWARE_STAGE` in `config.h`, flash, bench-test, then bump it. Each stage
is additive and the code for it slots in behind `#if FIRMWARE_STAGE >= N`, so
you only ever have one tested increment running at a time.

### Stage 1 — Wi-Fi + OCPP online  *(default)*

`FIRMWARE_STAGE 1`. No relay switching, no metering — just prove the charge
point comes online.

**Bench test**
1. Run the platform: `uvicorn app.api.main:app` (its OCPP server logs to the
   console).
2. Set `WIFI_*`, `OCPP_BACKEND_URL`, `OCPP_CHARGE_BOX_ID` in `config.h`.
3. `pio run -t upload -t monitor`.
4. **On the ESP32 serial:** Wi-Fi connects (IP printed), then
   `OCPP connecting: ... / DOVE-01`.
5. **On the platform console:** `[ocpp] DOVE-01 connected` and a
   `BootNotification`, then a `Heartbeat` roughly every interval.
   ✅ The platform sees the charger online.

> Heartbeat rate is set by the platform's BootNotification response
> (`HEARTBEAT_INTERVAL_S` in `app/charger/ocpp.py`, currently 30 s). The device
> honours whatever the server tells it; change it there if needed.

### Stage 2 — relay control via RemoteStart/RemoteStop

`FIRMWARE_STAGE 2`. The relay now follows `ocppPermitsCharge()`.

**Bench test** — wire an **LED + resistor** (or a multimeter) on the relay
module's output, NOT a real charger yet.
1. Power on: relay **de-energised** (LED off / NC closed). Confirm this is the
   default before any command.
2. Trigger a `RemoteStartTransaction` from the platform for this charger
   (start a session on `DOVE-01` — set its `adapter_type` to `"ocpp"` and use
   a funded test guest), or send one from any OCPP test tool.
   → serial logs `[relay] ENERGISED -> charging ALLOWED`; LED on.
3. Trigger `RemoteStopTransaction` (stop the session).
   → `[relay] DE-ENERGISED -> SAFE (blocked)`; LED off.
4. **Crash/power test:** mid-"charge", yank the ESP32's USB. Relay must fall to
   de-energised. Re-confirm the floating-on-reset wiring above.

### Stage 3 — MeterValues + full transaction lifecycle

`FIRMWARE_STAGE 3`. The `MockMeter` accrues ~7 kWh-rate energy while the relay
is energised; MicroOcpp samples it into MeterValues and into Start/StopTransaction.

**Bench test**
1. RemoteStart → watch `MeterValues` arrive at the platform with rising energy
   (Wh) during the session.
2. RemoteStop → `StopTransaction` carries the final cumulative reading; the
   platform bills (final − start) Wh.
   ✅ This is the same end-to-end flow already proven with the platform's
   software simulator, now driven by the ESP32.

### Stage 4 — watchdog + connection-loss safety

`FIRMWARE_STAGE 4`. Hardware watchdog (a loop hang resets the chip → SAFE) and
a 60 s connection-loss safe-stop during an active transaction.

**Bench test**
1. Start a session, then disconnect Wi-Fi (power off the AP / change the SSID).
   After `CONN_LOSS_GRACE_S` (60 s) the relay de-energises and the firmware
   ends the transaction locally; the `StopTransaction` is queued and sent when
   the link returns.
2. (Optional) Add a deliberate `while(true){}` in `loop()` to confirm the
   watchdog resets the chip and the relay returns to SAFE. Remove afterwards.

---

## Energy meter — Mock now, JSY-MK-333 later

`EnergyMeter` is an interface with two implementations, selected by
`METER_TYPE` in `config.h`:

- **`MockMeter`** (`METER_TYPE 0`, default) — simulates a constant ~7 kW load,
  accumulating Wh while charging, like the platform's software simulator.
- **`Jsy333Meter`** (`METER_TYPE 1`) — a **stub** for the real 3-phase meter
  over Modbus/TTL. Marked with `TODO`s and the UART2/Modbus structure roughed
  in; **not yet tested — pending hardware.** See the header for the small
  wiring-up task once the meter arrives.

Leave `METER_TYPE 0` until the JSY-MK-333 is in hand and its register map is
verified against the datasheet.

---

## Safety notes

This firmware will eventually switch mains-adjacent relay circuits and bill
real money. The defaults are deliberately conservative:

- The relay is **forced SAFE before anything else** in `setup()`.
- Charging is allowed **only** while the platform's transaction is active
  **and** Wi-Fi is up — otherwise SAFE.
- Verify the **floating-on-reset** wiring (above) so a crash can never leave
  the charger energised.
- Bench-test each stage fully before moving on. Install on a real charger only
  after Stage 4 passes on the bench (design doc Step 7.7, with a qualified
  electrician).
