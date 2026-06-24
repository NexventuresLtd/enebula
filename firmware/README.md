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
| JSY-MK-333 RX2 | **16** | ESP32 RX ← meter TTL **TX** |
| JSY-MK-333 TX2 | **17** | ESP32 TX → meter TTL **RX** |
| Power | — | 230 V→5 V supply (e.g. Hi-Link HLK-5M05) into 5V/GND |

### JSY-MK-333 energy meter (Modbus RTU over TTL)

3-phase, 50 A built-in CTs. Wired to **UART2**: meter TTL **TX → GPIO16**, meter
TTL **RX → GPIO17**, common **GND**. Comms: **9600 8N1, Modbus address 0x01,
function 0x03**. Selected by `METER_TYPE 1` in `config.h` (the default now);
set `METER_TYPE 0` to fall back to the `MockMeter`.

- **Galvanic isolation:** the meter's TTL interface is isolated from the mains
  side (>2500 V), so the ESP32 connects directly to it safely — no extra
  isolator needed on the data lines.
- **Three-wire wiring quirk (important):** in the 3-wire configuration, **phase
  B connects to the meter's N terminal**, and the meter's **B terminal is left
  unused**. Wire L1→A, L2→**N** (not B), L3→C. Get this right or the per-phase
  and total readings will be wrong. (Mains wiring is for the qualified
  electrician at install; the totals we bill on come from this being correct.)
- **What the firmware reads:** the combined 3-phase totals only —
  total active power `0x0109-0x010A` (W) and cumulative total active energy
  `0x0120-0x0121` (`raw/100` = kWh, reported to OCPP as Wh). No per-phase
  summing needed.
- **Cumulative, never reset:** the firmware never clears the meter's energy
  registers. It reports the lifetime cumulative reading; the platform bills
  each session as `(reading_now − reading_at_session_start)` — the same
  `meter_start` baseline the session service already uses.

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

`FIRMWARE_STAGE 3`. The selected meter feeds MicroOcpp, which samples it into
MeterValues and into Start/StopTransaction. With `METER_TYPE 1` (JSY-MK-333)
this is the real meter; with `METER_TYPE 0` the `MockMeter` accrues a simulated
~7 kW load.

**Verify the meter first (before trusting billing).** The meter is polled on
every stage, and with `JSY_DEBUG 1` it prints each reading over Serial:
```
[jsy333] P:ok  raw=2310 -> 2310 W | E:ok  raw=12345 -> 123450.0 Wh (123.4500 kWh)
```
1. With no load: power should read ~0 W; energy should match the meter's own
   display as `raw/100` kWh. With a known load (e.g. a heater or the car
   charging): power should track it, energy should climb.
2. Confirm `raw/100` equals the meter's kWh display. If it doesn't, adjust
   `JSY_ENERGY_WH_PER_COUNT` in `config.h`. `P:ERR`/`E:ERR` lines mean a failed
   Modbus read (check wiring / address / baud) — the last good value is held.

**Then the session flow**
1. RemoteStart → `MeterValues` arrive at the platform with the energy reading
   during the session.
2. RemoteStop → `StopTransaction` carries the final cumulative reading; the
   platform bills `(final − start)` — the meter is never reset, so this baseline
   difference is the session's energy (same as the software simulator flow).
   ✅ Same end-to-end flow already proven with the simulator, now metered by the
   real JSY-MK-333.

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

## Energy meter

`EnergyMeter` is an interface with two implementations, selected by
`METER_TYPE` in `config.h`:

- **`Jsy333Meter`** (`METER_TYPE 1`, **default**) — the real JSY-MK-333 3-phase
  meter over Modbus RTU/TTL (see the wiring section above). Reads the combined
  3-phase total power (`0x0109`) and cumulative total energy (`0x0120`) with a
  small hand-rolled Modbus FC-0x03 master (CRC-checked, no external library, so
  the billing path is auditable). Holds the last-good reading on a transient
  Modbus error so a glitch can't corrupt a session's energy.
- **`MockMeter`** (`METER_TYPE 0`) — simulates a constant ~7 kW load,
  accumulating Wh while charging. Use it to fall back to bench testing without
  the meter.

The Modbus protocol logic (CRC-16/MODBUS, request framing, 32-bit register
combine, and the `raw/100 kWh → Wh` scaling) was validated on the host against
the spec's check value; confirm the live readings against the meter's own
display with `JSY_DEBUG 1` before trusting them for billing.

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
