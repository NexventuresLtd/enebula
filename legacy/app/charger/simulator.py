"""
Enebula EV Charging Platform — Simulated Charger Adapter
=========================================================

A FAKE charger that behaves like a real 7 kW unit, so the whole platform
can be built and tested without physical hardware.

It implements the exact ChargerAdapter contract a real charger will. When
"charging", its meter climbs over time the honest way — power x time. The
platform cannot tell it apart from real hardware.

State is persisted to a small JSON file so a simulated session survives a
server restart during development.
"""

import json
import os
import time
from threading import Lock

from app.charger.base import (
    ChargerAdapter, ChargerError, ChargerState, MeterReading,
)

# Where simulator state is kept between restarts.
_STATE_FILE = "sim_chargers.json"
_file_lock = Lock()

# The power a simulated charger delivers while active.
_SIMULATED_POWER_KW = 7.0


def _load_state() -> dict:
    if not os.path.exists(_STATE_FILE):
        return {}
    try:
        with open(_STATE_FILE, "r") as f:
            return json.load(f)
    except (json.JSONDecodeError, OSError):
        return {}


def _save_state(state: dict) -> None:
    try:
        with open(_STATE_FILE, "w") as f:
            json.dump(state, f, indent=2)
    except OSError:
        pass


class SimulatedChargerAdapter(ChargerAdapter):
    """A virtual 7 kW charger.

    Energy model: while charging, every meter read works out how many hours
    have elapsed since charging began and adds power x time kWh.
    """

    def __init__(self, charger_code: str):
        super().__init__(charger_code)
        # Make sure this charger has an entry in the persisted state.
        with _file_lock:
            state = _load_state()
            if charger_code not in state:
                state[charger_code] = {
                    "is_charging": False,
                    "meter_kwh": 0.0,
                    "charge_started_at": None,
                    "faulted": False,
                }
                _save_state(state)

    # -- internal helpers ---------------------------------------------------

    def _get(self) -> dict:
        return _load_state().get(self.charger_code, {})

    def _put(self, charger_state: dict) -> None:
        state = _load_state()
        state[self.charger_code] = charger_state
        _save_state(state)

    def _advance_meter(self, cs: dict) -> dict:
        """Bring the meter up to date based on elapsed charging time."""
        if cs.get("is_charging") and cs.get("charge_started_at") is not None:
            elapsed_hours = (time.time() - cs["charge_started_at"]) / 3600
            cs["meter_kwh"] = cs.get("meter_kwh", 0.0) + (
                _SIMULATED_POWER_KW * elapsed_hours)
            cs["charge_started_at"] = time.time()
        return cs

    # -- the four contract methods -----------------------------------------

    def start_charging(self) -> None:
        with _file_lock:
            cs = self._get()
            if cs.get("faulted"):
                raise ChargerError(
                    f"Charger {self.charger_code} is faulted.")
            if cs.get("is_charging"):
                raise ChargerError(
                    f"Charger {self.charger_code} is already charging.")
            cs["is_charging"] = True
            cs["charge_started_at"] = time.time()
            self._put(cs)

    def stop_charging(self) -> None:
        with _file_lock:
            cs = self._get()
            if cs.get("is_charging"):
                cs = self._advance_meter(cs)
                cs["is_charging"] = False
                cs["charge_started_at"] = None
                self._put(cs)

    def read_meter(self) -> MeterReading:
        with _file_lock:
            cs = self._get()
            if cs.get("faulted"):
                raise ChargerError(
                    f"Charger {self.charger_code} is faulted.")
            cs = self._advance_meter(cs)
            self._put(cs)
            return MeterReading(
                total_kwh=round(cs.get("meter_kwh", 0.0), 4),
                is_charging=cs.get("is_charging", False),
            )

    def get_status(self) -> ChargerState:
        with _file_lock:
            cs = self._get()
            if cs.get("faulted"):
                return ChargerState.FAULTED
            if cs.get("is_charging"):
                return ChargerState.OCCUPIED
            return ChargerState.AVAILABLE

    # -- test helpers (not part of the contract) ---------------------------

    def fast_forward(self, kwh: float) -> None:
        """Pretend `kwh` of energy has been delivered, instantly."""
        with _file_lock:
            cs = self._get()
            cs["meter_kwh"] = cs.get("meter_kwh", 0.0) + kwh
            self._put(cs)

    def simulate_fault(self) -> None:
        """Force the charger into a faulted state."""
        with _file_lock:
            cs = self._get()
            cs["faulted"] = True
            cs["is_charging"] = False
            self._put(cs)

    def clear_fault(self) -> None:
        with _file_lock:
            cs = self._get()
            cs["faulted"] = False
            self._put(cs)
