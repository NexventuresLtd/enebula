"""
Enebula EV Charging Platform — Charger Interface (the hardware contract)
========================================================================

The most important architectural file in the project.

Every charger, whatever its real hardware, hides behind the ChargerAdapter
contract defined here. The rest of the platform only ever talks to this
contract — it never knows what physical hardware is on the other side.

  ChargerAdapter   (abstract — defined here)
      |
      +-- SimulatedChargerAdapter   <- used NOW, for development & testing
      +-- (later) UartAdapter, SmartControllerAdapter, OcppAdapter ...

When real hardware is chosen, we write one small adapter implementing this
contract and plug it in. Nothing else in the platform changes.
"""

from abc import ABC, abstractmethod
from dataclasses import dataclass
from enum import Enum


class ChargerState(str, Enum):
    """The small, hardware-neutral vocabulary of charger states."""
    AVAILABLE = "available"    # idle, ready
    OCCUPIED = "occupied"      # cable connected and/or charging
    FAULTED = "faulted"        # hardware problem
    OFFLINE = "offline"        # adapter cannot reach the charger


@dataclass
class MeterReading:
    """A single energy-meter snapshot from a charger."""
    total_kwh: float           # cumulative meter value, in kWh
    is_charging: bool = False  # whether power is flowing right now


class ChargerError(Exception):
    """Raised when an adapter cannot complete an operation (hardware fault,
    unreachable, etc.). The platform catches this and reacts safely."""
    pass


class ChargerAdapter(ABC):
    """
    Abstract base class. Every concrete charger adapter implements these
    four methods. A Charger row's `adapter_type` field decides which
    concrete adapter the registry builds for it.
    """

    def __init__(self, charger_code: str):
        self.charger_code = charger_code

    @abstractmethod
    def start_charging(self) -> None:
        """Tell the charger to begin delivering power.
        Raise ChargerError if it cannot."""
        ...

    @abstractmethod
    def stop_charging(self) -> None:
        """Tell the charger to stop delivering power.
        Raise ChargerError if it cannot."""
        ...

    @abstractmethod
    def read_meter(self) -> MeterReading:
        """Return the charger's current energy meter reading.
        Raise ChargerError if it cannot be read."""
        ...

    @abstractmethod
    def get_status(self) -> ChargerState:
        """Return the charger's current state.
        Raise ChargerError if the charger is unreachable."""
        ...
