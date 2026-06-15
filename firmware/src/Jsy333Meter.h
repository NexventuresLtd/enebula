#pragma once
#include <Arduino.h>
#include "EnergyMeter.h"
//
// Jsy333Meter — real JSY-MK-333 3-phase energy meter (Modbus RTU over TTL).
// =========================================================================
// STATUS: STUB. NOT YET TESTED — pending the physical meter. Returns 0.
//
// The JSY-MK-333 reports total energy and per-phase power over Modbus RTU on
// a TTL UART. Wiring (see firmware/README.md):
//     meter TX  -> ESP32 RX  (PIN_JSY_RX, default GPIO16 / RX2)
//     meter RX  -> ESP32 TX  (PIN_JSY_TX, default GPIO17 / TX2)
//     common GND, meter at JSY_MODBUS_ADDR, JSY_BAUD baud, 8N1
//
// Wiring it up later is a small, contained task:
//   1. Serial2.begin(_baud, SERIAL_8N1, _rx, _tx);
//   2. Add a Modbus RTU master — e.g. emelianov/modbus-esp8266, or a
//      hand-rolled function-code 0x03 holding-register read with CRC16.
//   3. Read the total-energy register block -> convert to cumulative Wh.
//   4. Read the three per-phase power registers -> sum to total W.
//   5. Verify the exact register addresses and scaling factors against the
//      JSY-MK-333 datasheet (they differ between JSY models — do not assume).
//   6. Poll on an interval in loop() (e.g. every 1-2 s); cache the last good
//      reading so a transient Modbus timeout doesn't disturb billing.
//
// Until implemented, leave METER_TYPE = 0 (MockMeter).
class Jsy333Meter : public EnergyMeter {
public:
    Jsy333Meter(uint8_t rxPin, uint8_t txPin, uint8_t addr, uint32_t baud)
        : _rx(rxPin), _tx(txPin), _addr(addr), _baud(baud) {}

    void begin() override {
        // TODO: Serial2.begin(_baud, SERIAL_8N1, _rx, _tx);
        // TODO: modbus.begin(&Serial2);   // chosen Modbus RTU master library
        Serial.println("[jsy333] STUB meter active — returns 0 Wh. Implement "
                       "the Modbus reads in Jsy333Meter.h before field use.");
    }

    void loop() override {
        // TODO: on an interval, read energy + per-phase power registers over
        //       Modbus and update _energyWh / _powerW. Keep last-good on error.
    }

    float getEnergyWh() override { return _energyWh; }   // TODO: real reading
    float getPowerW()   override { return _powerW;   }   // TODO: real reading

private:
    uint8_t  _rx, _tx, _addr;
    uint32_t _baud;
    float    _energyWh = 0.0f;   // TODO: populate from Modbus
    float    _powerW   = 0.0f;   // TODO: populate from Modbus
};
