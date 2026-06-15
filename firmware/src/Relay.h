#pragma once
#include <Arduino.h>
//
// Fail-safe relay across the charger's emergency-stop line.
// ========================================================
//   DE-ENERGISED = SAFE = charging BLOCKED   (default / power-on / fault state)
//   ENERGISED    =        charging ALLOWED
//
// The relay's NC contacts are in parallel with the charger's normally-open
// emergency-stop button:
//   de-energised -> NC closed -> E-stop line closed -> charger blocked (SAFE)
//   energised    -> NC open   -> E-stop released     -> charger auto-starts
//
// The GPIO level that ENERGISES the coil depends on the relay module
// (active-high vs active-low) — passed as `activeHigh`. begin() forces the
// SAFE (de-energised) state immediately, before anything else runs.
//
// SAFETY INVARIANT: there must be no code path that leaves the relay
// energised after a fault, disconnect, or crash. The whole design fails to
// "charging blocked".
class Relay {
public:
    Relay(uint8_t pin, bool activeHigh)
        : _pin(pin), _activeHigh(activeHigh), _energised(false) {}

    // Configure the pin and force the SAFE (de-energised) state.
    void begin() {
        _energised = false;
        pinMode(_pin, OUTPUT);
        _write();                       // de-energised
    }

    void energise() {                   // allow charging
        if (!_energised) { _energised = true;  _write(); }
    }

    void deEnergise() {                 // SAFE — block charging
        if (_energised) { _energised = false; _write(); }
    }

    bool isEnergised() const { return _energised; }

private:
    void _write() {
        // energised -> active level ; de-energised -> inactive level
        const uint8_t level = _energised ? (_activeHigh ? HIGH : LOW)
                                         : (_activeHigh ? LOW  : HIGH);
        digitalWrite(_pin, level);
    }

    uint8_t _pin;
    bool    _activeHigh;
    bool    _energised;
};
