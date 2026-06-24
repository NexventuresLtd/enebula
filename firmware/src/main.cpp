//
// Enebula ESP32 retrofit firmware
// ===============================
// Turns a non-OCPP EV charger into an OCPP 1.6J charge point the Enebula
// platform can start, stop, and meter — by switching one relay across the
// charger's emergency-stop line and reporting energy over OCPP.
//
// Built in stages (set FIRMWARE_STAGE in config.h, flash, bench-test, repeat):
//   1  Wi-Fi + OCPP BootNotification/Heartbeat
//   2  + relay control via RemoteStart/RemoteStop
//   3  + MeterValues + full transaction lifecycle
//   4  + watchdog and connection-loss safe-stop
//
// SAFETY: the relay defaults to DE-ENERGISED (= charging blocked). Any boot,
// fault, disconnect, or crash leaves it there. See Relay.h and README.
//
// OCPP is handled by the MicroOcpp library (matth-x/MicroOcpp) — we do not
// implement OCPP by hand.

#include <Arduino.h>
#include <WiFi.h>
#include <MicroOcpp.h>

#include "config.h"
#include "Relay.h"
#include "EnergyMeter.h"
#if METER_TYPE == 0
  #include "MockMeter.h"
#else
  #include "Jsy333Meter.h"
#endif

#if FIRMWARE_STAGE >= 4
  #include "esp_task_wdt.h"
#endif

// --- Hardware objects ---------------------------------------------------
static Relay relay(PIN_RELAY, RELAY_ACTIVE_HIGH);

#if METER_TYPE == 0
  static MockMeter meter(MOCK_METER_POWER_W);
#else
  static Jsy333Meter meter(PIN_JSY_RX, PIN_JSY_TX, JSY_MODBUS_ADDR, JSY_BAUD);
#endif

// =========================================================================
// Wi-Fi
// =========================================================================
static void connectWiFiBlocking() {
    WiFi.mode(WIFI_STA);
    WiFi.begin(WIFI_SSID, WIFI_PASSWORD);
    Serial.printf("[wifi] connecting to \"%s\"", WIFI_SSID);
    const unsigned long deadline = millis() + (unsigned long)WIFI_BOOT_TIMEOUT_S * 1000UL;
    while (WiFi.status() != WL_CONNECTED && millis() < deadline) {
        delay(WIFI_RETRY_MS);
        Serial.print(".");
    }
    if (WiFi.status() == WL_CONNECTED) {
        Serial.printf("\n[wifi] connected, IP %s\n", WiFi.localIP().toString().c_str());
    } else {
        // Proceed anyway — the relay is already SAFE and MicroOcpp + the
        // reconnect logic below will keep trying. Never block charging on
        // Wi-Fi being up; block it on Wi-Fi being DOWN.
        Serial.println("\n[wifi] not connected yet — continuing, will retry.");
    }
}

// Non-blocking reconnect, called every loop.
static void ensureWiFi() {
    if (WiFi.status() == WL_CONNECTED) return;
    static unsigned long lastTry = 0;
    if (millis() - lastTry < 2000) return;       // throttle reconnect attempts
    lastTry = millis();
    Serial.println("[wifi] disconnected — reconnecting...");
    WiFi.disconnect();
    WiFi.begin(WIFI_SSID, WIFI_PASSWORD);
}

// =========================================================================
// Stage 2+: relay follows the OCPP charge permission, fail-safe
// =========================================================================
#if FIRMWARE_STAGE >= 2
static void syncRelay() {
    // ocppPermitsCharge() is true only while the platform has an authorised,
    // running transaction for this connector (set by RemoteStartTransaction,
    // cleared by RemoteStopTransaction / session end). We additionally require
    // Wi-Fi to be up: if we can't hear the platform, fail to SAFE.
    const bool permit = ocppPermitsCharge();
    const bool wifiOk = (WiFi.status() == WL_CONNECTED);
    const bool allow  = permit && wifiOk;

    if (allow) relay.energise();      // release E-stop -> charger auto-starts
    else       relay.deEnergise();    // SAFE -> charging blocked

    digitalWrite(PIN_STATUS_LED, relay.isEnergised() ? HIGH : LOW);

    // Log only on change.
    static int last = -1;
    if ((int)relay.isEnergised() != last) {
        last = relay.isEnergised();
        Serial.printf("[relay] %s  (ocppPermitsCharge=%d wifi=%d)\n",
            relay.isEnergised() ? "ENERGISED -> charging ALLOWED"
                                : "DE-ENERGISED -> SAFE (blocked)",
            permit, wifiOk);
    }
}
#endif

// =========================================================================
// Stage 4: connection-loss safe-stop + hardware watchdog
// =========================================================================
#if FIRMWARE_STAGE >= 4
static void setupWatchdog() {
    // If loop() hangs longer than the timeout the chip resets, which re-runs
    // setup() and forces the relay SAFE. (Core 2.x API; core 3.x uses an
    // esp_task_wdt_config_t struct instead.)
    esp_task_wdt_init(WATCHDOG_TIMEOUT_S, true /* panic & reset on timeout */);
    esp_task_wdt_add(NULL);                         // watch the Arduino loopTask
    Serial.printf("[wdt] hardware watchdog armed (%d s)\n", WATCHDOG_TIMEOUT_S);
}

static void connectionLossSafety() {
    static unsigned long lostSince = 0;
    const bool connected = (WiFi.status() == WL_CONNECTED);

    if (connected) { lostSince = 0; return; }

    if (lostSince == 0) lostSince = millis();
    const unsigned long downMs = millis() - lostSince;

    if (isTransactionActive() &&
        downMs > (unsigned long)CONN_LOSS_GRACE_S * 1000UL) {
        Serial.printf("[safety] connection lost for %lus during an active "
                      "transaction -> safe stop\n", downMs / 1000);
        relay.deEnergise();                          // immediate SAFE state
        endTransaction(nullptr, "PowerLoss");        // MicroOcpp queues the
                                                     // StopTransaction for when
                                                     // the link returns.
        lostSince = millis();                        // avoid repeat-firing
    }
}
#endif

// =========================================================================
// setup
// =========================================================================
void setup() {
    Serial.begin(SERIAL_BAUD);
    delay(200);
    Serial.println();
    Serial.println("====================================================");
    Serial.printf("[boot] Enebula ESP32 retrofit  (stage %d, meter %s)\n",
                  FIRMWARE_STAGE, METER_TYPE == 0 ? "MOCK" : "JSY333");
    Serial.println("====================================================");

    // ---- SAFETY FIRST: force the relay SAFE before anything else ----
    relay.begin();                    // de-energised = charging blocked
    pinMode(PIN_STATUS_LED, OUTPUT);
    digitalWrite(PIN_STATUS_LED, LOW);
    Serial.println("[boot] relay -> SAFE (de-energised, charging blocked)");

    meter.begin();

    connectWiFiBlocking();

    // ---- OCPP (MicroOcpp) ----
    Serial.printf("[boot] OCPP connecting: %s / %s\n",
                  OCPP_BACKEND_URL, OCPP_CHARGE_BOX_ID);
    mocpp_initialize(OCPP_BACKEND_URL, OCPP_CHARGE_BOX_ID,
                     OCPP_CP_MODEL, OCPP_CP_VENDOR);

#if FIRMWARE_STAGE >= 2
    // No cable-detect sensing on this retrofit: report the connector as always
    // ready so RemoteStart/RemoteStop fully drive the session. (Available and
    // Preparing collapse — acceptable for v1; see design doc §6.5.)
    setConnectorPluggedInput([]() -> bool { return true; });
#endif

#if FIRMWARE_STAGE >= 3
    // Feed cumulative energy (Wh) and power (W) to OCPP. MicroOcpp samples
    // these into MeterValues during a transaction and stamps the meter reading
    // into StartTransaction / StopTransaction. Energy input is int Wh.
    setEnergyMeterInput([]() -> int   { return (int) meter.getEnergyWh(); });
    setPowerMeterInput ([]() -> float { return       meter.getPowerW();  });
#endif

#if FIRMWARE_STAGE >= 4
    setupWatchdog();
#endif

    Serial.println("[boot] setup complete.\n");
}

// =========================================================================
// loop
// =========================================================================
void loop() {
    ensureWiFi();        // reconnect Wi-Fi on drop
    mocpp_loop();        // OCPP: boot, heartbeat, status, messages, metervalues

#if FIRMWARE_STAGE >= 2
    syncRelay();         // relay follows ocppPermitsCharge(), fail-safe
#endif

    // Poll the meter on EVERY stage so its readings (and the JSY_DEBUG raw
    // dump) are visible over Serial even before they feed OCPP at Stage 3.
    // For the JSY this is a real Modbus read; for the MockMeter it advances
    // the simulated accumulator. setCharging() only matters to the MockMeter
    // (the JSY measures actual current) and is only meaningful once a session
    // can run, so it's gated to Stage 3.
#if FIRMWARE_STAGE >= 3
    meter.setCharging(relay.isEnergised());
#endif
    meter.loop();

#if FIRMWARE_STAGE >= 4
    connectionLossSafety();
    esp_task_wdt_reset();                      // feed the watchdog
#endif
}
