#pragma once
//
// Enebula ESP32 retrofit firmware — configuration
// ================================================
// Everything site-specific lives here. Fill in the placeholders marked <-- SET.
// Nothing below should be hardcoded elsewhere in the firmware.
//
// Target board: ESP32-WROOM-32 dev module (PlatformIO board = esp32dev).

// =========================================================================
// Wi-Fi
// =========================================================================
#define WIFI_SSID       "YOUR_WIFI_SSID"        // <-- SET
#define WIFI_PASSWORD   "YOUR_WIFI_PASSWORD"    // <-- SET

// =========================================================================
// OCPP — the Enebula platform's OCPP 1.6J WebSocket server
// =========================================================================
// MicroOcpp connects to  <OCPP_BACKEND_URL>/<OCPP_CHARGE_BOX_ID>.
// The platform server (app/charger/ocpp.py) listens on port 9000 at path
// /ocpp and takes the last URL segment as the charge-point id.
//
//   OCPP_BACKEND_URL   = "ws://192.168.1.50:9000/ocpp"   (no trailing slash)
//   OCPP_CHARGE_BOX_ID = "DOVE-01"
//   => connects to       ws://192.168.1.50:9000/ocpp/DOVE-01
//
// Use the LAN IP (or hostname) of the machine running the platform.
// For TLS later, use a wss:// URL and pass a CA cert to mocpp_initialize().
#define OCPP_BACKEND_URL    "ws://YOUR_SERVER_HOST:9000/ocpp"   // <-- SET
#define OCPP_CHARGE_BOX_ID  "DOVE-01"                            // <-- this module's charger code
#define OCPP_CP_MODEL       "Enebula Retrofit v1"
#define OCPP_CP_VENDOR      "Enebula"

// NOTE on Heartbeat interval: per OCPP 1.6 the heartbeat rate is dictated by
// the server's BootNotification response. The platform returns 30 s
// (HEARTBEAT_INTERVAL_S in app/charger/ocpp.py); the device honours whatever
// the server tells it, so change it there if you ever need a different rate.

// =========================================================================
// Build stage — bench-testing discipline (see firmware/README.md)
// =========================================================================
//   1 = Wi-Fi + OCPP BootNotification/Heartbeat only
//   2 = + relay control via RemoteStart/RemoteStop (with the selected meter)
//   3 = + MeterValues + full transaction lifecycle (energy in Start/Stop)
//   4 = + hardware watchdog and connection-loss safe-stop
// Flash one stage, bench-test it, then bump this number and re-flash.
#define FIRMWARE_STAGE   1

// =========================================================================
// Energy meter selection
// =========================================================================
//   0 = MockMeter   — simulated ~7 kW load. Fallback, no hardware needed.
//   1 = Jsy333Meter — real JSY-MK-333 over Modbus/TTL.
#define METER_TYPE            1
#define MOCK_METER_POWER_W    7000.0f   // simulated load while charging (W)

// --- JSY-MK-333 driver tuning ---
#define JSY_POLL_INTERVAL_MS  1000   // how often to poll the meter over Modbus
#define JSY_READ_TIMEOUT_MS   300    // per-read response timeout
#define JSY_DEBUG             1      // 1 = print raw + parsed readings over Serial
                                     //     (VERIFY here before trusting billing;
                                     //      set 0 once calibrated)

// Energy unit (CONFIRMED against the JSY-MK-333 manual): the cumulative
// three-phase active energy at 0x0120-0x0121 is a 32-bit count where
// value = raw/100 in kWh. So 1 count = 0.01 kWh = 10 Wh. We report Wh to OCPP:
//     energy_Wh = raw_count * JSY_ENERGY_WH_PER_COUNT
// Left as a constant so you can still sanity-check on the bench: with
// JSY_DEBUG=1 the raw count and computed Wh/kWh print every poll — confirm
// (raw/100) matches the meter's own kWh display before trusting billing.
#define JSY_ENERGY_WH_PER_COUNT   10.0f

// Total active power at 0x0109-0x010A (CONFIRMED): 32-bit value already in W.
#define JSY_POWER_W_PER_COUNT     1.0f

// =========================================================================
// GPIO pin map (ESP32-WROOM-32 dev board)
// =========================================================================

// --- Relay control output ---
// Drives the relay whose NC contacts sit in parallel with the charger's
// (normally-open) emergency-stop button. See firmware/README.md for wiring.
//   relay DE-ENERGISED -> NC closed  -> E-stop "pressed" -> charging BLOCKED (SAFE)
//   relay ENERGISED     -> NC open    -> E-stop released  -> charging ALLOWED
#define PIN_RELAY        26

// Does a HIGH GPIO level ENERGISE the relay coil?
//   true  -> HIGH energises (allow), LOW de-energises (SAFE)   [active-high module]
//   false -> LOW energises (allow), HIGH de-energises (SAFE)   [active-low module]
// CRITICAL: regardless of this, the wiring MUST leave the relay DE-ENERGISED
// when the GPIO floats during reset/boot. See README §Fail-safe.
#define RELAY_ACTIVE_HIGH   true

// --- Onboard LED, mirrors the relay state for bench visibility ---
#define PIN_STATUS_LED   2     // GPIO2 on most WROOM-32 devkits

// --- UART2 -> JSY-MK-333 (Modbus RTU over TTL). Used while METER_TYPE = 1. ---
#define PIN_JSY_RX       16    // ESP32 RX2  <- meter TX
#define PIN_JSY_TX       17    // ESP32 TX2  -> meter RX
#define JSY_MODBUS_ADDR  1     // JSY-MK-333 default slave address
#define JSY_BAUD         9600  // JSY-MK-333 default baud (8N1)

// =========================================================================
// Timings
// =========================================================================
#define SERIAL_BAUD             115200
#define WIFI_RETRY_MS           500     // delay between Wi-Fi connect polls
#define WIFI_BOOT_TIMEOUT_S     20      // max wait for Wi-Fi at boot, then proceed (relay stays SAFE)
#define METERVALUE_INTERVAL_S   30      // hint; OCPP MeterValueSampleInterval governs actual rate
#define CONN_LOSS_GRACE_S       60      // safe-stop after this much connection loss mid-charge
#define WATCHDOG_TIMEOUT_S      30      // hardware WDT; a loop hang resets the chip -> SAFE
