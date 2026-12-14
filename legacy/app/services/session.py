"""
Enebula EV Charging Platform — Session Service
===============================================

The brain of the platform. Manages a charging session's lifecycle:
starting it, metering it while power flows, and stopping it.

SESSION LIFECYCLE
-----------------
    PENDING -> ACTIVE -> STOPPING -> COMPLETED
                                 -> FAILED   (if the charger never starts)

MONEY
-----
All money is whole RWF. Energy is float kWh. Cost = energy x price. The
metering loop charges only whole RWF each tick and carries the fractional
remainder forward, so a long session never loses or invents money.
"""

from datetime import datetime, timezone

from sqlalchemy.orm import Session as DbSession

from app.config import settings
from app.models import Guest, Charger, Property, Session, ChargerStatus, SessionState
from app.charger import get_adapter
from app.charger.base import ChargerError
from app.services import wallet


def _utcnow() -> datetime:
    return datetime.now(timezone.utc)


# ---------------------------------------------------------------------------
# Errors
# ---------------------------------------------------------------------------

class SessionError(Exception):
    """Base class for problems starting or stopping a session."""
    pass


class ChargerUnavailable(SessionError):
    """The charger cannot accept a new session right now."""
    pass


class BalanceTooLow(SessionError):
    """The guest's wallet does not hold enough to start charging."""
    pass


# ---------------------------------------------------------------------------
# Guest lookup
# ---------------------------------------------------------------------------

def get_or_create_guest(db: DbSession, phone: str, name: str = "") -> Guest:
    """Find a guest by phone, or create a new one with an empty wallet.
    Phone is the identity — international format without '+', e.g.
    "250788123456"."""
    phone = phone.strip()
    guest = db.query(Guest).filter(Guest.phone == phone).first()
    if guest is None:
        guest = Guest(phone=phone, name=name, wallet_balance=0)
        db.add(guest)
        db.flush()
    return guest


# ---------------------------------------------------------------------------
# START a session
# ---------------------------------------------------------------------------

def start_session(db: DbSession, charger_code: str, guest_phone: str,
                   guest_name: str = "") -> Session:
    """
    Start a charging session. Returns the ACTIVE session.
    Raises ChargerUnavailable or BalanceTooLow on the refusal cases.
    """
    charger = db.query(Charger).filter(Charger.code == charger_code).first()
    if charger is None:
        raise SessionError(f"No charger with code '{charger_code}'.")

    if charger.status != ChargerStatus.AVAILABLE:
        raise ChargerUnavailable(
            f"Charger {charger_code} is '{charger.status.value}', "
            f"not available.")

    # Guard against a charger that already has an unfinished session.
    open_session = (
        db.query(Session)
        .filter(Session.charger_id == charger.id)
        .filter(Session.state.in_([SessionState.PENDING,
                                   SessionState.ACTIVE,
                                   SessionState.STOPPING]))
        .first()
    )
    if open_session is not None:
        raise ChargerUnavailable(
            f"Charger {charger_code} already has an open session "
            f"(#{open_session.id}).")

    guest = get_or_create_guest(db, guest_phone, guest_name)

    if guest.wallet_balance <= settings.low_balance_stop:
        raise BalanceTooLow(
            f"Wallet balance {guest.wallet_balance} RWF is at or below the "
            f"minimum of {settings.low_balance_stop} RWF needed to start "
            f"charging. Please top up.")

    # Pull per-property pricing (falls back to global config if not set).
    prop = db.query(Property).filter(
        Property.id == charger.property_id).first()
    sell_price = prop.energy_sell_price    if prop else settings.price_per_kwh
    buy_price  = prop.energy_buy_price    if prop else 0
    host_fee   = prop.host_fee_per_session if prop else 0
    vat_rate   = prop.vat_rate             if prop else 18.0

    adapter = get_adapter(charger)
    try:
        adapter.start_charging()
        meter = adapter.read_meter()
    except ChargerError as exc:
        failed = Session(
            guest_id=guest.id,
            charger_id=charger.id,
            state=SessionState.FAILED,
            price_per_kwh=sell_price,
            buy_price_per_kwh=buy_price,
            host_fee=host_fee,
            vat_rate=vat_rate,
            stop_reason="charger_start_failed",
            created_at=_utcnow(),
        )
        db.add(failed)
        db.commit()
        raise ChargerUnavailable(
            f"Charger {charger_code} could not start: {exc}")

    now = _utcnow()
    session = Session(
        guest_id=guest.id,
        charger_id=charger.id,
        state=SessionState.ACTIVE,
        energy_kwh=0.0,
        price_per_kwh=sell_price,      # sell price — locked at session start
        buy_price_per_kwh=buy_price,   # REG buy price — locked at session start
        host_fee=host_fee,
        vat_rate=vat_rate,
        cost=0,
        meter_start=meter.total_kwh,
        started_at=now,
        created_at=now,
    )
    db.add(session)

    charger.status = ChargerStatus.OCCUPIED
    charger.last_seen_at = now

    db.commit()
    db.refresh(session)
    return session


# ---------------------------------------------------------------------------
# STOP a session
# ---------------------------------------------------------------------------

def stop_session(db: DbSession, session_id: int,
                 reason: str = "guest_request") -> Session:
    """Stop an active session and settle the final cost. Returns the
    COMPLETED session."""
    session = db.query(Session).filter(Session.id == session_id).first()
    if session is None:
        raise SessionError(f"No session with id {session_id}.")

    if session.state in (SessionState.COMPLETED, SessionState.FAILED):
        return session  # already finished

    if session.state not in (SessionState.ACTIVE, SessionState.STOPPING,
                             SessionState.PENDING):
        raise SessionError(
            f"Session {session_id} is '{session.state.value}', "
            f"cannot stop it.")

    session.state = SessionState.STOPPING

    charger = db.query(Charger).filter(
        Charger.id == session.charger_id).first()
    guest = db.query(Guest).filter(Guest.id == session.guest_id).first()
    adapter = get_adapter(charger)

    # Final meter reading, then stop the hardware.
    final_meter = None
    try:
        final_meter = adapter.read_meter().total_kwh
    except ChargerError:
        final_meter = None
    try:
        adapter.stop_charging()
    except ChargerError:
        pass  # still close the session in our records

    # Compute final energy delivered.
    if final_meter is not None and session.meter_start is not None:
        total_energy = max(0.0, final_meter - session.meter_start)
    else:
        total_energy = session.energy_kwh
    session.energy_kwh = round(total_energy, 4)

    # Settle the final cost: charge only the slice not yet billed by the loop.
    total_cost = round(session.energy_kwh * session.price_per_kwh)
    remaining = total_cost - session.cost
    if remaining > 0:
        taken, _ = wallet.deduct_available(
            db, guest, remaining,
            note=f"Final settlement, session #{session.id}",
            session_id=session.id)
        session.cost = session.cost + taken

    now = _utcnow()
    session.state = SessionState.COMPLETED
    session.stop_reason = reason
    session.stopped_at = now

    if charger.status == ChargerStatus.OCCUPIED:
        charger.status = ChargerStatus.AVAILABLE
    charger.last_seen_at = now

    db.commit()
    db.refresh(session)
    return session


# ---------------------------------------------------------------------------
# THE METERING LOOP — one tick per call
# ---------------------------------------------------------------------------

def meter_session(db: DbSession, session_id: int) -> Session:
    """
    Run one metering tick for an ACTIVE session. Reads the meter, bills the
    wallet for new energy, and stops the session automatically if the wallet
    is low, the cable was unplugged, or the charger faulted/went offline.

    Returns the session — COMPLETED if this tick caused a stop, else ACTIVE.
    """
    session = db.query(Session).filter(Session.id == session_id).first()
    if session is None:
        raise SessionError(f"No session with id {session_id}.")

    if session.state != SessionState.ACTIVE:
        return session  # only ACTIVE sessions get metered

    charger = db.query(Charger).filter(
        Charger.id == session.charger_id).first()
    guest = db.query(Guest).filter(Guest.id == session.guest_id).first()
    adapter = get_adapter(charger)

    # Read the charger.
    try:
        status = adapter.get_status()
        reading = adapter.read_meter()
    except ChargerError:
        charger.status = ChargerStatus.UNAVAILABLE
        db.commit()
        return stop_session(db, session_id, reason="charger_offline")

    charger.last_seen_at = _utcnow()

    # Bill for energy used so far.
    total_energy = max(0.0, reading.total_kwh - (session.meter_start or 0.0))
    session.energy_kwh = round(total_energy, 4)

    exact_total_cost = total_energy * session.price_per_kwh
    billable_total = int(exact_total_cost)        # floor to whole RWF
    owed = billable_total - session.cost
    if owed >= 1:
        taken, _ = wallet.deduct_available(
            db, guest, owed,
            note=f"Energy charge, session #{session.id}",
            session_id=session.id)
        session.cost = session.cost + taken

    # Decide whether to stop.
    if status.value == "available":
        db.commit()
        return stop_session(db, session_id, reason="cable_unplugged")
    if status.value == "faulted":
        charger.status = ChargerStatus.FAULTED
        db.commit()
        return stop_session(db, session_id, reason="charger_fault")
    if guest.wallet_balance <= settings.low_balance_stop:
        db.commit()
        return stop_session(db, session_id, reason="low_balance")

    db.commit()
    db.refresh(session)
    return session
