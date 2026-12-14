"""
Enebula EV Charging Platform — Charger Adapter Registry
========================================================

Maps a charger's `adapter_type` string to the right adapter class, and
hands the platform a ready-to-use adapter for any charger.

The rest of the platform calls get_adapter(charger) and never needs to know
which concrete adapter class it got back.
"""

from app.charger.base import ChargerAdapter
from app.charger.simulator import SimulatedChargerAdapter
from app.charger.ocpp import OcppAdapter

# adapter_type string  ->  adapter class
_REGISTRY: dict[str, type[ChargerAdapter]] = {
    "simulator": SimulatedChargerAdapter,
    "ocpp": OcppAdapter,
}


def get_adapter(charger) -> ChargerAdapter:
    """
    Return a ready adapter for the given Charger row.

    `charger` is a Charger model instance; its `adapter_type` field decides
    which adapter class is used and its `code` identifies the unit.
    """
    adapter_type = getattr(charger, "adapter_type", "simulator")
    adapter_class = _REGISTRY.get(adapter_type)

    if adapter_class is None:
        raise ValueError(
            f"No charger adapter registered for type '{adapter_type}'. "
            f"Known types: {', '.join(_REGISTRY)}."
        )

    return adapter_class(charger.code)


def register_adapter(adapter_type: str, adapter_class: type[ChargerAdapter]):
    """Register a new adapter type. Used when new hardware support is added."""
    _REGISTRY[adapter_type] = adapter_class


def known_adapter_types() -> list[str]:
    """The adapter_type strings the platform can drive (for validation/UI)."""
    return list(_REGISTRY)
