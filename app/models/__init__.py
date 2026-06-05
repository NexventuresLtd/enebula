"""
Enebula EV Charging Platform — Database Models
================================================

Six tables:
  Property           — a hotel/property hosting chargers (e.g. Dove Hotel)
  Charger            — one physical charging unit
  Guest              — a person who charges, identified by phone number
  Session            — one charging event, from start to stop
  WalletTransaction  — append-only ledger of every wallet money movement
  Payment            — money coming in from MoMo/Airtel top-ups

Money is whole RWF (integer). Energy is kWh (float).
"""

from datetime import datetime, timezone
from enum import Enum as PyEnum

from sqlalchemy import (
    Boolean, Column, DateTime, Enum, Float, ForeignKey, Integer, String,
)
from sqlalchemy.orm import relationship

from app.database import Base


def _utcnow():
    return datetime.now(timezone.utc)


# ---------------------------------------------------------------------------
# Enums
# ---------------------------------------------------------------------------

class ChargerStatus(str, PyEnum):
    AVAILABLE = "available"        # idle, ready for a guest
    OCCUPIED = "occupied"          # a session is in progress
    UNAVAILABLE = "unavailable"    # offline / unreachable
    FAULTED = "faulted"            # hardware fault


class SessionState(str, PyEnum):
    PENDING = "pending"            # created, charger asked to start
    ACTIVE = "active"              # power flowing, wallet being metered
    STOPPING = "stopping"          # stop requested, awaiting confirmation
    COMPLETED = "completed"        # finished cleanly, cost settled
    FAILED = "failed"              # charger never started


class TxnType(str, PyEnum):
    DEPOSIT = "deposit"            # money in, from a top-up (+)
    CHARGE = "charge"              # energy consumed (-)
    REFUND = "refund"              # money returned to guest (-)
    ADJUSTMENT = "adjustment"      # manual correction (+/-)


class PaymentStatus(str, PyEnum):
    PENDING = "pending"
    SUCCESSFUL = "successful"
    FAILED = "failed"


class PaymentChannel(str, PyEnum):
    MTN_MOMO = "mtn_momo"
    AIRTEL_MONEY = "airtel_money"


# ---------------------------------------------------------------------------
# Property — a hotel hosting chargers
# ---------------------------------------------------------------------------

class Property(Base):
    __tablename__ = "properties"

    id = Column(Integer, primary_key=True)
    name = Column(String(200), nullable=False)
    city = Column(String(100))
    contact_name = Column(String(200))
    contact_phone = Column(String(20))

    # Financial parameters — all set at onboarding, can be updated by ops.
    revenue_share_percent   = Column(Float,   default=30.0, nullable=False)
    energy_buy_price     = Column(Integer, default=150,  nullable=False)  # RWF/kWh (REG tariff)
    energy_sell_price    = Column(Integer, default=350,  nullable=False)  # RWF/kWh (guest-facing, NOT shown to hotel)
    host_fee_per_session = Column(Integer, default=0,    nullable=False)  # RWF per session (hosting + parking combined)
    vat_rate             = Column(Float,   default=18.0, nullable=False)  # % (REG VAT)

    is_active = Column(Boolean, default=True, nullable=False)
    created_at = Column(DateTime, default=_utcnow, nullable=False)

    chargers = relationship("Charger", back_populates="property")
    managers = relationship("Manager", back_populates="property")

    def __repr__(self):
        return f"<Property {self.id} '{self.name}'>"


# ---------------------------------------------------------------------------
# Manager — property manager login account
# ---------------------------------------------------------------------------

class Manager(Base):
    __tablename__ = "managers"

    id           = Column(Integer, primary_key=True)
    property_id  = Column(Integer, ForeignKey("properties.id"), nullable=False)
    name         = Column(String(200))
    email        = Column(String(200), unique=True, nullable=False, index=True)
    password_hash = Column(String(300), nullable=False)
    created_at   = Column(DateTime, default=_utcnow, nullable=False)

    property = relationship("Property", back_populates="managers")

    def __repr__(self):
        return f"<Manager {self.email}>"


# ---------------------------------------------------------------------------
# Charger — one physical charging unit
# ---------------------------------------------------------------------------

class Charger(Base):
    __tablename__ = "chargers"

    id = Column(Integer, primary_key=True)
    property_id = Column(Integer, ForeignKey("properties.id"), nullable=False)

    # Short code printed on the QR sticker, e.g. "DOVE-01".
    code = Column(String(40), unique=True, nullable=False, index=True)
    name = Column(String(100))                        # "Dove - Bay 1"

    connector_type = Column(String(20), default="GBT")
    power_kw = Column(Float, default=7.0)

    status = Column(Enum(ChargerStatus), default=ChargerStatus.AVAILABLE,
                    nullable=False)

    # Which hardware adapter drives this charger: "simulator" today;
    # later "retrofit_uart", "smart_controller", "ocpp", etc.
    adapter_type = Column(String(40), default="simulator", nullable=False)

    last_seen_at = Column(DateTime)
    created_at = Column(DateTime, default=_utcnow, nullable=False)

    property = relationship("Property", back_populates="chargers")
    sessions = relationship("Session", back_populates="charger")

    def __repr__(self):
        return f"<Charger {self.code} {self.status.value}>"


# ---------------------------------------------------------------------------
# Guest — a person who charges. Identified by phone number.
# ---------------------------------------------------------------------------

class Guest(Base):
    __tablename__ = "guests"

    id = Column(Integer, primary_key=True)
    phone = Column(String(20), unique=True, nullable=False, index=True)
    name = Column(String(200))

    # The prepaid wallet balance lives directly on the guest, in whole RWF.
    # It is ONLY ever changed via the wallet service.
    wallet_balance = Column(Integer, default=0, nullable=False)

    # 4-digit PIN protecting the wallet. Set after first top-up; nullable for
    # guests created before the PIN feature was introduced.
    # TODO: hash with bcrypt before go-live (currently plaintext for the pilot).
    wallet_pin     = Column(String(4),  nullable=True)
    pin_attempts   = Column(Integer,    default=0,     nullable=False)
    pin_locked     = Column(Boolean,    default=False,  nullable=False)

    created_at = Column(DateTime, default=_utcnow, nullable=False)

    sessions = relationship("Session", back_populates="guest")
    transactions = relationship("WalletTransaction", back_populates="guest")
    payments = relationship("Payment", back_populates="guest")

    def __repr__(self):
        return f"<Guest {self.id} {self.phone} bal={self.wallet_balance}>"


# ---------------------------------------------------------------------------
# Session — one charging event
# ---------------------------------------------------------------------------

class Session(Base):
    __tablename__ = "sessions"

    id = Column(Integer, primary_key=True)
    guest_id = Column(Integer, ForeignKey("guests.id"), nullable=False)
    charger_id = Column(Integer, ForeignKey("chargers.id"), nullable=False)

    state = Column(Enum(SessionState), default=SessionState.PENDING,
                   nullable=False)

    # Pricing — all locked in at session start so billing is correct
    # even if property rates change later.
    price_per_kwh     = Column(Integer, nullable=False)    # sell price (guest-facing)
    buy_price_per_kwh = Column(Integer, default=0)         # REG buy price for utility calc
    host_fee          = Column(Integer, default=0, nullable=False)  # host/parking fee for this session
    vat_rate          = Column(Float,   default=18.0, nullable=False)  # VAT at session time

    # Meter readings in kWh. energy_kwh = (current meter) - meter_start.
    meter_start = Column(Float)
    energy_kwh = Column(Float, default=0.0, nullable=False)

    # Running cost actually charged to the wallet, whole RWF.
    cost = Column(Integer, default=0, nullable=False)

    # Why the session ended: "guest_request", "low_balance",
    # "cable_unplugged", "charger_fault", "charger_offline", etc.
    stop_reason = Column(String(60))

    created_at = Column(DateTime, default=_utcnow, nullable=False)
    started_at = Column(DateTime)
    stopped_at = Column(DateTime)

    guest = relationship("Guest", back_populates="sessions")
    charger = relationship("Charger", back_populates="sessions")

    def __repr__(self):
        return (f"<Session {self.id} {self.state.value} "
                f"{self.energy_kwh}kWh {self.cost}RWF>")


# ---------------------------------------------------------------------------
# WalletTransaction — append-only ledger
# ---------------------------------------------------------------------------

class WalletTransaction(Base):
    __tablename__ = "wallet_transactions"

    id = Column(Integer, primary_key=True)
    guest_id = Column(Integer, ForeignKey("guests.id"), nullable=False)

    type = Column(Enum(TxnType), nullable=False)

    # Signed amount, whole RWF. Positive = money in, negative = money out.
    amount = Column(Integer, nullable=False)

    # Wallet balance immediately after this transaction was applied.
    balance_after = Column(Integer, nullable=False)

    # Optional links to what caused the transaction.
    session_id = Column(Integer, ForeignKey("sessions.id"))
    payment_id = Column(Integer, ForeignKey("payments.id"))

    note = Column(String(300))
    created_at = Column(DateTime, default=_utcnow, nullable=False)

    guest = relationship("Guest", back_populates="transactions")

    def __repr__(self):
        return f"<WalletTxn {self.type.value} {self.amount:+d}>"


# ---------------------------------------------------------------------------
# Payment — money coming in from MoMo / Airtel
# ---------------------------------------------------------------------------

class Payment(Base):
    __tablename__ = "payments"

    id = Column(Integer, primary_key=True)
    guest_id = Column(Integer, ForeignKey("guests.id"), nullable=False)

    amount = Column(Integer, nullable=False)          # whole RWF
    channel = Column(Enum(PaymentChannel), nullable=False)
    status = Column(Enum(PaymentStatus), default=PaymentStatus.PENDING,
                    nullable=False)

    # Our unique reference, sent to the provider so callbacks can be matched.
    external_ref = Column(String(60), unique=True, index=True)
    # The provider's own reference, returned to us.
    provider_ref = Column(String(120), index=True)

    created_at = Column(DateTime, default=_utcnow, nullable=False)
    completed_at = Column(DateTime)

    guest = relationship("Guest", back_populates="payments")

    def __repr__(self):
        return f"<Payment {self.external_ref} {self.status.value}>"
