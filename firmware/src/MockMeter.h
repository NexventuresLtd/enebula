#pragma once
#include <Arduino.h>
#include "EnergyMeter.h"
//
// MockMeter — a simulated constant load for bench testing without hardware.
// =========================================================================
// While charging is active it accumulates energy = power x elapsed time,
// exactly like the platform's software charger simulator. This makes the
// bench flow behave like a real session so the end-to-end OCPP lifecycle can
// be proven before the real JSY-MK-333 arrives.
class MockMeter : public EnergyMeter {
public:
    explicit MockMeter(float powerW) : _powerW(powerW) {}

    void begin() override {
        _energyWh = 0.0f;
        _charging = false;
        _lastMs   = millis();
    }

    void setCharging(bool active) override { _charging = active; }

    void loop() override {
        const unsigned long now = millis();
        const float dtHours = (now - _lastMs) / 3600000.0f;   // ms -> hours
        _lastMs = now;
        if (_charging) {
            _energyWh += _powerW * dtHours;                   // Wh += W * h
        }
    }

    float getEnergyWh() override { return _energyWh; }
    float getPowerW()   override { return _charging ? _powerW : 0.0f; }

private:
    float         _powerW;
    float         _energyWh = 0.0f;
    bool          _charging = false;
    unsigned long _lastMs   = 0;
};
