#pragma once
//
// EnergyMeter — the meter abstraction.
// ====================================
// The firmware reports energy to the platform through this interface; it
// does not care which physical (or simulated) meter is behind it.
//
// Implementations:
//   MockMeter   — simulates a ~7 kW load (default; no hardware).
//   Jsy333Meter — real JSY-MK-333 3-phase meter over Modbus/TTL (pending hw).
//
// getEnergyWh() returns a CUMULATIVE, monotonically increasing lifetime
// reading in watt-hours — MicroOcpp takes the difference across a transaction
// to bill it. getPowerW() is the instantaneous load in watts.
class EnergyMeter {
public:
    virtual ~EnergyMeter() {}

    virtual void  begin() = 0;
    virtual void  loop()  = 0;            // call frequently from loop()
    virtual float getEnergyWh() = 0;      // cumulative lifetime energy, Wh
    virtual float getPowerW()   = 0;      // instantaneous power, W

    // Hint: is a charging load currently present? SIMULATED meters use this to
    // know when to accumulate energy. REAL hardware meters measure the actual
    // current and ignore it (default no-op).
    virtual void  setCharging(bool /*active*/) {}
};
