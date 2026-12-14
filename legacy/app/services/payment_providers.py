"""
Enebula EV Charging Platform — Payment Providers
=================================================

Every payment service hides behind the PaymentProvider contract, exactly
as every charger hides behind ChargerAdapter.

  PaymentProvider          (abstract — the contract)
      |
      +-- SimulatedProvider   <- used NOW, for development and testing
      +-- IntouchPayProvider  <- the real one (in intouchpay.py)

Which provider is used is decided by one config setting. The whole top-up
flow is built and tested today with the simulator; switching to the real
IntouchPay API later changes one config value and nothing else.
"""

import random
import string
from abc import ABC, abstractmethod
from dataclasses import dataclass
from enum import Enum


class CollectionState(str, Enum):
    """The outcome of a collection request."""
    PENDING = "pending"        # accepted, awaiting the guest's PIN approval
    SUCCESSFUL = "successful"  # money received
    FAILED = "failed"          # rejected, no funds, timeout, etc.


@dataclass
class CollectionRequest:
    """What the platform gives a provider to start a collection."""
    amount: int
    phone: str
    internal_reference: str
    description: str = "Enebula wallet top-up"


@dataclass
class CollectionResult:
    """What a provider returns after a request or a status check."""
    state: CollectionState
    provider_reference: str = ""
    message: str = ""


class PaymentProvider(ABC):
    """Abstract base class for a mobile money payment provider."""

    @abstractmethod
    def request_collection(self, request: CollectionRequest) -> CollectionResult:
        """Ask the mobile money service to collect money from the guest.
        Usually returns PENDING (guest must still approve on their phone)."""
        ...

    @abstractmethod
    def check_status(self, provider_reference: str) -> CollectionResult:
        """Ask the provider for the current state of a collection."""
        ...


class SimulatedProvider(PaymentProvider):
    """
    A fake payment provider for development. No real money moves.

    A collection starts PENDING. A test calls approve() or reject() to
    simulate the guest's action on their phone. If auto_approve is True,
    a still-pending collection is treated as approved on the next
    check_status — so simple flows "just work".
    """

    def __init__(self, auto_approve: bool = True):
        self.auto_approve = auto_approve
        self._collections: dict[str, CollectionState] = {}

    def _new_reference(self) -> str:
        suffix = "".join(random.choices(string.digits, k=10))
        return f"SIM-{suffix}"

    def request_collection(self, request: CollectionRequest) -> CollectionResult:
        if request.amount <= 0:
            return CollectionResult(state=CollectionState.FAILED,
                                    message="Amount must be positive.")
        ref = self._new_reference()
        self._collections[ref] = CollectionState.PENDING
        return CollectionResult(
            state=CollectionState.PENDING,
            provider_reference=ref,
            message="Collection accepted (simulated). Awaiting approval.",
        )

    def check_status(self, provider_reference: str) -> CollectionResult:
        state = self._collections.get(provider_reference)
        if state is None:
            return CollectionResult(state=CollectionState.FAILED,
                                    provider_reference=provider_reference,
                                    message="Unknown reference.")
        if state == CollectionState.PENDING and self.auto_approve:
            state = CollectionState.SUCCESSFUL
            self._collections[provider_reference] = state
        return CollectionResult(state=state,
                                provider_reference=provider_reference,
                                message=f"Simulated status: {state.value}.")

    # -- test helpers: simulate what the guest does on their phone ----------

    def approve(self, provider_reference: str):
        """Simulate the guest entering their PIN and approving."""
        if provider_reference in self._collections:
            self._collections[provider_reference] = CollectionState.SUCCESSFUL

    def reject(self, provider_reference: str):
        """Simulate the guest cancelling, or having no funds."""
        if provider_reference in self._collections:
            self._collections[provider_reference] = CollectionState.FAILED
