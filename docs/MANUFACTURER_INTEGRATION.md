# Enebula — Manufacturer OCPP Module Integration (Primary Hardware Path)

**Status: confirmed at the strategic level; awaiting operational details
from the manufacturer.**

This is the primary path to bringing the Dove Hotel chargers under
Enebula platform control. The chargers' manufacturer sells an official
WiFi OCPP 1.6 add-on module that connects the chargers to any third-party
OCPP server. No custom hardware retrofit is needed for Dove.

The `ESP32_OCPP_RETROFIT_MODULE.md` document remains in the repo as a
fallback design for future hotels with chargers from manufacturers that do
not offer such a module.

---

## 1. The hardware

**Charger manufacturer:** WeGood / weguyun.com (Chinese OEM).
**Companion app:** WeGoodCharger (iOS / Android / WeChat mini-program).
**Existing units at Dove:** two × 22 kW three-phase GB/T chargers, typically
operated around 7 kW.

**Add-on module:** WiFi OCPP module (manufacturer-supplied, latest known
version: v4.0). Installs into a slot already present on the charger.
Configured through the WeGoodCharger app's "PlatformSetting" screen.

---

## 2. What we know

### From the manufacturer's own documentation
("Connect WiFi directly to third-party platforms" PDF):

- The OCPP module is configured by the user via the WeGoodCharger app.
- Configuration is straightforward: select "OCPP (1.6)" as platform type,
  enter the Enebula server's **host address**, **port**, and a **Pile
  Number** (the charger's identifier on our platform).
- The OCPP feature requires charger firmware version **20.0 or above**.
- The module connects out from the charger to our server (the platform
  hosts the OCPP endpoint, chargers initiate the connection).

### From the manufacturer's technical team
(message received some months ago):

> "OCPP module can realize remote operation, but it needs network support.
>  At present, we haven't built an overseas commercial platform ourselves.
>  We can only ensure that the data you need is uploaded to your commercial
>  platform."

Translation: the OCPP module supports real remote operation (start, stop,
status, metering), not just reporting. The manufacturer doesn't run an
overseas cloud you'd rent — but they explicitly support the model where
their chargers connect to *your* (Enebula's) platform.

---

## 3. What we still need from the manufacturer

A focused follow-up message is needed to nail down the operational details.
Draft message to send:

> Hello,
>
> We operate two of your 22 kW three-phase GB/T chargers at Dove Hotel in
> Kigali, Rwanda, and we want to integrate them with our own OCPP 1.6
> charging management platform.
>
> Could you please confirm:
>
> 1. **Compatibility.** Do our existing chargers support the WiFi OCPP
>    module described in your "Connect WiFi directly to third-party
>    platforms" documentation? We can send a photo, serial number, or
>    model number to confirm.
>
> 2. **Module cost & lead time.** Price per WiFi OCPP module (v4.0 or
>    current version), and shipping time to Rwanda.
>
> 3. **Firmware requirement.** The documentation says OCPP requires device
>    firmware version 20.0 or above. Can you tell us the current firmware
>    version of our chargers from their serial numbers, and whether
>    updating it is included or extra?
>
> 4. **OCPP coverage.** Which OCPP 1.6 messages does the module support?
>    Specifically: BootNotification, Heartbeat, StatusNotification,
>    StartTransaction, StopTransaction, MeterValues, RemoteStartTransaction,
>    RemoteStopTransaction.
>
> 5. **Metering accuracy.** Is the energy reported via MeterValues from a
>    metrologically certified meter (MID or equivalent)?
>
> 6. **Connection model.** Does the module use standard OCPP-J (JSON over
>    WebSocket)? Can it report to our platform AND remain controllable
>    from the WeGoodCharger app, or is the connection exclusive?
>
> 7. **Documentation.** Could you share the technical documentation for
>    the OCPP module — supported messages, configuration steps, any
>    known limitations?
>
> Thank you.

---

## 4. Deployment sequence at Dove (once details are confirmed)

1. **Order modules.** Two units, one per charger. Confirm pricing and
   lead time first.
2. **Confirm firmware.** Each charger must be at v20.0+. Update if needed.
3. **Build the platform's `OcppAdapter`.** Software task — happens in
   parallel, does not wait for the modules to arrive. Develop against
   open-source OCPP 1.6 simulators (e.g. SteVe, MicroOcpp simulator).
4. **Install modules** (electrician + technician). Slot the module into
   each charger, power on, verify it shows up in the WeGoodCharger app.
5. **Configure** via WeGoodCharger app → PlatformSetting → OCPP (1.6) →
   enter Enebula server host, port, and the assigned charger code
   (e.g. `DOVE-01`).
6. **Verify** the charger connects to the Enebula OCPP endpoint. Run
   one end-to-end test session: pay via the guest app → platform sends
   RemoteStartTransaction → charger starts → MeterValues flow in →
   guest stops → RemoteStopTransaction → final readings settled.
7. **Change `adapter_type` in the database** for that charger row from
   `"simulator"` to `"ocpp"`. The platform is now driving real hardware.
8. **Side-by-side period:** one charger automated, one still manual.
   Compare for two weeks. Fix anything found.
9. **Migrate the second charger.**

---

## 5. What this means for the software platform

Only one new component is needed in the software repo: the `OcppAdapter`.

- **Location:** `app/charger/ocpp.py` (to be written).
- **Implements:** the existing `ChargerAdapter` contract — `start_charging`,
  `stop_charging`, `read_meter`, `get_status`.
- **Internals:** maintains the OCPP 1.6J WebSocket server endpoint;
  routes incoming `StartTransaction` / `StopTransaction` / `MeterValues`
  / `StatusNotification` / `Heartbeat` from chargers; sends outgoing
  `RemoteStartTransaction` / `RemoteStopTransaction` when the platform
  asks; mirrors the relevant state into the charger record in the DB.
- **Registers** itself in `app/charger/__init__.py` under the
  `adapter_type` key `"ocpp"`.

Everything else — sessions, wallet, payments, API, the guest app yet to be
built — stays exactly as it is. That is the whole point of the
`ChargerAdapter` contract.

---

## 6. Status & open items

**Resolved (strategic level):**
- Hardware path: buy the manufacturer's WiFi OCPP module.
- Communication: standard OCPP 1.6 (JSON over WebSocket).
- Software gap: build one `OcppAdapter`; nothing else changes.

**Open — Mz to do:**
- Send the follow-up message in §3 to the manufacturer.
- Find and report each charger's current firmware version (via the
  WeGoodCharger app — look in the device's "status" or "info" screens,
  or ask the manufacturer with the serial numbers).
- Obtain pricing and confirm order timing.

**Open — software side (does not wait for the above):**
- Build the `OcppAdapter` against an open-source OCPP 1.6 test client.
- Build the guest web app, hotel dashboard, ops console.
