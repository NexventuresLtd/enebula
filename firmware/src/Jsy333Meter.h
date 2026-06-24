#pragma once
#include <Arduino.h>
#include "EnergyMeter.h"
#include "config.h"
//
// Jsy333Meter — real JSY-MK-333 3-phase energy meter (Modbus RTU over TTL).
// =========================================================================
// 50 A, built-in CTs, 3-phase. Read over UART2 with a hand-rolled Modbus RTU
// master (function code 0x03, read holding registers) — no external Modbus
// library, so the billing path stays small and fully auditable.
//
// Wiring (config.h / README): meter TX -> ESP32 RX (PIN_JSY_RX, GPIO16),
// meter RX -> ESP32 TX (PIN_JSY_TX, GPIO17), common GND, meter at
// JSY_MODBUS_ADDR, JSY_BAUD (9600 8N1).
//
// Register map (CONFIRMED against the JSY-MK-333 manual). FC 0x03, addr 0x01:
//   0x0109-0x010A  TOTAL 3-phase active power   (32-bit, watts)   <- live power
//   0x0120-0x0121  TOTAL 3-phase active energy  (32-bit, raw/100 = kWh) <- energy
// These are the COMBINED three-phase totals — no need to read/sum the per-phase
// registers.
//
// Energy is the meter's LIFETIME cumulative value. We do NOT reset or clear the
// meter's registers per session. Session energy is measured as
// (reading_now - reading_at_session_start): OCPP/MicroOcpp captures the start
// reading at StartTransaction and bills the difference — the same baseline
// approach the platform's session service already uses (meter_start). So
// reporting the raw cumulative reading is exactly what's wanted.
// getEnergyWh() converts the raw count to Wh via JSY_ENERGY_WH_PER_COUNT.
//
// Robustness: reads are CRC-checked; on any read failure the LAST GOOD value
// is held (never reverts to 0), so a transient Modbus glitch can't corrupt a
// session's energy. begin() does an initial blocking read so a valid reading
// exists before any transaction starts.

// --- JSY register addresses ---
static const uint16_t JSY_REG_TOTAL_ACTIVE_POWER  = 0x0109;  // 32-bit
static const uint16_t JSY_REG_TOTAL_ACTIVE_ENERGY = 0x0120;  // 32-bit

class Jsy333Meter : public EnergyMeter {
public:
    Jsy333Meter(uint8_t rxPin, uint8_t txPin, uint8_t addr, uint32_t baud)
        : _rx(rxPin), _tx(txPin), _addr(addr), _baud(baud) {}

    void begin() override {
        Serial2.begin(_baud, SERIAL_8N1, _rx, _tx);
        Serial.printf("[jsy333] Modbus on UART2 (RX=%u TX=%u, addr=%u, %lu 8N1)\n",
                      _rx, _tx, _addr, (unsigned long)_baud);

        // Initial blocking read (a few tries) so we have a valid baseline
        // before any transaction can start.
        for (int i = 0; i < 5; i++) {
            if (_poll()) {
                Serial.printf("[jsy333] initial read OK: %.0f W, %.1f Wh "
                              "(%.4f kWh)\n", _powerW, _energyWh,
                              _energyWh / 1000.0f);
                _haveReading = true;
                return;
            }
            delay(100);
        }
        Serial.println("[jsy333] WARNING: no initial reading — check wiring/"
                       "address/baud. Will keep retrying; energy stays 0 until "
                       "a read succeeds. DO NOT trust billing until JSY_DEBUG "
                       "shows sane values.");
    }

    void loop() override {
        if (millis() - _lastPoll < JSY_POLL_INTERVAL_MS) return;
        _lastPoll = millis();
        _poll();
    }

    // Cumulative lifetime energy (Wh) and instantaneous total power (W).
    float getEnergyWh() override { return _energyWh; }
    float getPowerW()   override { return _powerW; }

private:
    // One poll cycle: read total power + total energy, hold last-good on error.
    bool _poll() {
        uint32_t rawP = 0, rawE = 0;
        const bool okP = _readU32(JSY_REG_TOTAL_ACTIVE_POWER,  rawP);
        const bool okE = _readU32(JSY_REG_TOTAL_ACTIVE_ENERGY, rawE);

        if (okP) _powerW   = (float)rawP * JSY_POWER_W_PER_COUNT;
        if (okE) { _energyWh = (float)rawE * JSY_ENERGY_WH_PER_COUNT;
                   _haveReading = true; }

        if (okP || okE) _consecFails = 0;
        else            _consecFails++;

#if JSY_DEBUG
        Serial.printf("[jsy333] P:%s raw=%lu -> %.0f W | E:%s raw=%lu -> "
                      "%.1f Wh (%.4f kWh)%s\n",
                      okP ? "ok " : "ERR", (unsigned long)rawP, _powerW,
                      okE ? "ok " : "ERR", (unsigned long)rawE, _energyWh,
                      _energyWh / 1000.0f,
                      (_consecFails ? "   [last-good held]" : ""));
#endif
        return okP && okE;
    }

    // Read `count` 16-bit holding registers starting at `startReg` (FC 0x03).
    bool _readRegisters(uint16_t startReg, uint16_t count, uint16_t* out) {
        uint8_t req[8];
        req[0] = _addr;
        req[1] = 0x03;
        req[2] = (uint8_t)(startReg >> 8);
        req[3] = (uint8_t)(startReg & 0xFF);
        req[4] = (uint8_t)(count >> 8);
        req[5] = (uint8_t)(count & 0xFF);
        const uint16_t crc = _crc16(req, 6);
        req[6] = (uint8_t)(crc & 0xFF);     // CRC low byte first
        req[7] = (uint8_t)(crc >> 8);

        while (Serial2.available()) Serial2.read();   // flush stale bytes
        Serial2.write(req, 8);
        Serial2.flush();                              // wait for TX complete

        // Response: addr, func, byteCount, data(2*count), crcLo, crcHi
        const uint8_t expected = 5 + 2 * count;
        uint8_t resp[80];
        if (expected > sizeof(resp)) return false;

        uint8_t n = 0;
        const uint32_t deadline = millis() + JSY_READ_TIMEOUT_MS;
        while (n < expected && (int32_t)(deadline - millis()) > 0) {
            if (Serial2.available()) resp[n++] = (uint8_t)Serial2.read();
        }
        if (n < expected)                  return false;   // timeout
        if (resp[0] != _addr)              return false;   // wrong slave
        if (resp[1] != 0x03)               return false;   // exception/func mismatch
        if (resp[2] != (uint8_t)(2 * count)) return false; // byte-count mismatch

        const uint16_t calc = _crc16(resp, 3 + 2 * count);
        const uint16_t got  = (uint16_t)resp[3 + 2 * count] |
                              ((uint16_t)resp[4 + 2 * count] << 8);
        if (calc != got)                   return false;   // CRC fail

        for (uint16_t i = 0; i < count; i++) {
            out[i] = ((uint16_t)resp[3 + 2 * i] << 8) | resp[3 + 2 * i + 1];
        }
        return true;
    }

    // Read a 32-bit value (two registers, high word first per the JSY map).
    bool _readU32(uint16_t reg, uint32_t& out) {
        uint16_t r[2];
        if (!_readRegisters(reg, 2, r)) return false;
        out = ((uint32_t)r[0] << 16) | (uint32_t)r[1];
        return true;
    }

    // Modbus RTU CRC16 (poly 0xA001).
    static uint16_t _crc16(const uint8_t* d, size_t len) {
        uint16_t crc = 0xFFFF;
        for (size_t i = 0; i < len; i++) {
            crc ^= d[i];
            for (int b = 0; b < 8; b++) {
                if (crc & 0x0001) { crc >>= 1; crc ^= 0xA001; }
                else              { crc >>= 1; }
            }
        }
        return crc;
    }

    uint8_t  _rx, _tx, _addr;
    uint32_t _baud;
    float    _energyWh    = 0.0f;     // cumulative Wh (last good)
    float    _powerW      = 0.0f;     // instantaneous W (last good)
    bool     _haveReading = false;
    uint32_t _consecFails = 0;
    uint32_t _lastPoll    = 0;
};
