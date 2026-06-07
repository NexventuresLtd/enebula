"""
Enebula EV Charging Platform — Payment Service
===============================================

Handles guest wallet top-ups. Sits between three things:
  - the payment PROVIDER (IntouchPay, or the simulator)  -> moves the money
  - the PAYMENT records in the database                  -> the paper trail
  - the WALLET service                                   -> credits the guest

THE FLOW
--------
  start_topup()    Create a PENDING Payment row, ask the provider to
                   collect money from the guest's phone.
  confirm_topup()  Check whether a PENDING payment has succeeded. If so,
                   mark it SUCCESSFUL and credit the wallet. Safe to call
                   repeatedly — credits the wallet EXACTLY ONCE.

Two steps because mobile money is not instant: the guest must approve the
collection on their handset with a PIN before the money actually moves.
"""

import secrets
from datetime import datetime, timezone

from sqlalchemy.orm import Session as DbSession

from app.config import settings
from app.models import Guest, Payment, PaymentStatus, PaymentChannel
from app.services import wallet
from app.services.payment_providers import (
    CollectionRequest, CollectionState, PaymentProvider, SimulatedProvider,
)


def _utcnow() -> datetime:
    return datetime.now(timezone.utc)


class PaymentError(Exception):
    """Base class for payment problems."""
    pass


class AmountTooLow(PaymentError):
    """The requested top-up is below the minimum deposit."""
    pass


# Callers pass a friendly short string; we map it to the PaymentChannel enum.
CHANNEL_MTN = "mtn"
CHANNEL_AIRTEL = "airtel"
VALID_CHANNELS = (CHANNEL_MTN, CHANNEL_AIRTEL)

_CHANNEL_MAP = {
    CHANNEL_MTN: PaymentChannel.MTN_MOMO,
    CHANNEL_AIRTEL: PaymentChannel.AIRTEL_MONEY,
}


# --- Provider selection (a singleton) --------------------------------------

_provider_instance: PaymentProvider | None = None


def get_provider() -> PaymentProvider:
    """
    Return the active payment provider. Controlled by settings.payment_provider:
      "simulator"  -> SimulatedProvider (development)
      "intouchpay" -> IntouchPayProvider (real money; needs credentials)
    """
    global _provider_instance
    if _provider_instance is not None:
        return _provider_instance

    choice = getattr(settings, "payment_provider", "simulator")
    if choice == "intouchpay":
        from app.services.intouchpay import IntouchPayProvider
        _provider_instance = IntouchPayProvider()
    else:
        _provider_instance = SimulatedProvider(auto_approve=True)
    return _provider_instance


def set_provider(provider: PaymentProvider):
    """Override the provider — used by tests to inject a controlled fake."""
    global _provider_instance
    _provider_instance = provider


def _new_external_reference() -> str:
    """A unique reference we attach to every payment, sent to the provider
    so callbacks and our records can always be matched up."""
    stamp = _utcnow().strftime("%Y%m%d%H%M%S")
    rand = secrets.token_hex(3).upper()
    return f"ENB-{stamp}-{rand}"


def start_topup(db: DbSession, guest: Guest, amount: int,
                channel: str) -> Payment:
    """
    Begin a wallet top-up. `channel` must be "mtn" or "airtel".
    Returns the Payment row, usually PENDING — call confirm_topup() after.
    """
    if amount < settings.min_deposit:
        raise AmountTooLow(
            f"Minimum top-up is {settings.min_deposit} RWF, got {amount}.")
    if channel not in VALID_CHANNELS:
        raise PaymentError(
            f"Unknown payment channel '{channel}'. "
            f"Expected one of: {', '.join(VALID_CHANNELS)}.")

    external_ref = _new_external_reference()
    payment = Payment(
        guest_id=guest.id,
        amount=amount,
        channel=_CHANNEL_MAP[channel],
        status=PaymentStatus.PENDING,
        external_ref=external_ref,
        created_at=_utcnow(),
    )
    db.add(payment)
    db.flush()

    provider = get_provider()
    result = provider.request_collection(CollectionRequest(
        amount=amount,
        phone=guest.phone,
        internal_reference=external_ref,
        description=f"Enebula wallet top-up ({amount} RWF)",
    ))

    payment.provider_ref = result.provider_reference
    if result.state == CollectionState.FAILED:
        payment.status = PaymentStatus.FAILED
        payment.completed_at = _utcnow()

    db.commit()
    db.refresh(payment)
    return payment


def confirm_topup(db: DbSession, payment_id: int) -> Payment:
    """
    Check whether a PENDING payment has been approved, and if so credit the
    wallet. SAFE TO CALL REPEATEDLY — if the payment is already resolved,
    returns immediately without touching the wallet again. This guarantees
    a top-up credits the wallet exactly once.
    """
    payment = db.query(Payment).filter(Payment.id == payment_id).first()
    if payment is None:
        raise PaymentError(f"No payment with id {payment_id}.")

    if payment.status != PaymentStatus.PENDING:
        return payment  # the exactly-once guard

    provider = get_provider()
    result = provider.check_status(payment.provider_ref)

    if result.state == CollectionState.SUCCESSFUL:
        guest = db.query(Guest).filter(Guest.id == payment.guest_id).first()
        payment.status = PaymentStatus.SUCCESSFUL
        payment.completed_at = _utcnow()
        wallet.deposit(db, guest, payment.amount,
                       note=f"Top-up via {payment.channel.value}",
                       payment_id=payment.id)
    elif result.state == CollectionState.FAILED:
        payment.status = PaymentStatus.FAILED
        payment.completed_at = _utcnow()

    db.commit()
    db.refresh(payment)
    return payment


def apply_callback(db: DbSession, external_ref: str,
                   succeeded: bool) -> Payment | None:
    """
    Apply an async payment result delivered by the provider's callback/webhook.

    Provider-neutral: the caller has already decided `succeeded` from the
    provider's own response codes. Looks the payment up by our external_ref
    (which we sent as the provider's request transaction id).

    SAFE TO CALL REPEATEDLY and safe against a racing confirm_topup() — an
    already-resolved payment is returned untouched, so the wallet is credited
    EXACTLY ONCE. Returns None if no payment matches the reference.
    """
    payment = (db.query(Payment)
               .filter(Payment.external_ref == external_ref)
               .first())
    if payment is None:
        return None

    if payment.status != PaymentStatus.PENDING:
        return payment  # the exactly-once guard

    if succeeded:
        guest = db.query(Guest).filter(Guest.id == payment.guest_id).first()
        payment.status = PaymentStatus.SUCCESSFUL
        payment.completed_at = _utcnow()
        wallet.deposit(db, guest, payment.amount,
                       note=f"Top-up via {payment.channel.value} (callback)",
                       payment_id=payment.id)
    else:
        payment.status = PaymentStatus.FAILED
        payment.completed_at = _utcnow()

    db.commit()
    db.refresh(payment)
    return payment
