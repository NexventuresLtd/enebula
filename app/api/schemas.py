"""
Enebula EV Charging Platform — API Schemas
============================================

Pydantic models that define exactly what data each API endpoint accepts
and returns. They are separate from the database models because what a
guest's phone sends over the network is not shaped like a database row.

FastAPI uses these to validate every incoming request automatically and to
document the API.
"""

from datetime import datetime

from pydantic import BaseModel, Field, field_validator


# ---------------------------------------------------------------------------
# Charger
# ---------------------------------------------------------------------------

class ChargerInfo(BaseModel):
    """What the guest app shows after scanning a charger's QR code."""
    code: str
    name: str | None = None
    property_name: str
    connector_type: str
    power_kw: float
    status: str
    price_per_kwh: int
    currency: str


# ---------------------------------------------------------------------------
# Wallet
# ---------------------------------------------------------------------------

class WalletInfo(BaseModel):
    phone: str
    name: str | None = None
    balance: int
    currency: str
    has_pin: bool = False
    pin_locked: bool = False


class PinSetRequest(BaseModel):
    phone: str
    pin: str = Field(..., min_length=4, max_length=4)
    payment_id: int

    @field_validator("pin")
    @classmethod
    def digits_only(cls, v: str) -> str:
        if not v.isdigit():
            raise ValueError("PIN must be 4 digits.")
        return v


class PinVerifyRequest(BaseModel):
    phone: str
    pin: str = Field(..., min_length=4, max_length=4)

    @field_validator("pin")
    @classmethod
    def digits_only(cls, v: str) -> str:
        if not v.isdigit():
            raise ValueError("PIN must be 4 digits.")
        return v


# ---------------------------------------------------------------------------
# Top-up
# ---------------------------------------------------------------------------

class TopupStartRequest(BaseModel):
    phone: str = Field(..., description="Guest mobile money number, "
                                        "international format e.g. 250788123456")
    amount: int = Field(..., description="Whole RWF to top up")
    channel: str = Field(..., description="'mtn' or 'airtel'")
    name: str | None = None


class TopupInfo(BaseModel):
    payment_id: int
    status: str
    amount: int
    channel: str
    external_ref: str | None = None


# ---------------------------------------------------------------------------
# Session
# ---------------------------------------------------------------------------

class SessionStartRequest(BaseModel):
    charger_code: str
    phone: str
    name: str | None = None


class SessionInfo(BaseModel):
    """The live session screen the guest app polls."""
    session_id: int
    charger_code: str
    state: str
    energy_kwh: float
    cost: int
    price_per_kwh: int
    currency: str
    stop_reason: str | None = None
    started_at: datetime | None = None
    stopped_at: datetime | None = None
    # The guest's wallet balance, handy to show right on the session screen.
    wallet_balance: int | None = None


# ---------------------------------------------------------------------------
# Hotel dashboard
# ---------------------------------------------------------------------------

class DashboardSummary(BaseModel):
    today_revenue: int
    today_sessions: int
    today_energy_kwh: float
    month_revenue: int
    month_sessions: int
    month_energy_kwh: float
    total_revenue: int
    total_sessions: int
    total_guests: int


class ChargerDashInfo(BaseModel):
    code: str
    name: str | None
    property_name: str
    status: str
    power_kw: float
    connector_type: str
    adapter_type: str
    last_seen_at: datetime | None
    # Populated only when charger is occupied
    active_session_id: int | None = None
    active_guest_phone: str | None = None
    active_guest_name: str | None = None
    active_energy_kwh: float | None = None
    active_cost: int | None = None
    active_started_at: datetime | None = None


class SessionDashInfo(BaseModel):
    id: int
    charger_code: str
    charger_name: str | None
    guest_phone: str
    guest_name: str | None
    state: str
    energy_kwh: float
    cost: int
    price_per_kwh: int
    stop_reason: str | None
    started_at: datetime | None
    stopped_at: datetime | None
    duration_minutes: int | None


# ---------------------------------------------------------------------------
# Manager auth
# ---------------------------------------------------------------------------

class ManagerLoginRequest(BaseModel):
    email: str
    password: str


class ManagerTokenResponse(BaseModel):
    token: str
    manager_id: int
    property_id: int
    property_name: str
    manager_name: str | None


class AdminLoginRequest(BaseModel):
    email: str
    password: str


class AdminTokenResponse(BaseModel):
    token: str
    email: str


# ---------------------------------------------------------------------------
# Property registration (ops console)
# ---------------------------------------------------------------------------

class PropertyCreateRequest(BaseModel):
    name: str
    city: str | None = None
    contact_name: str | None = None
    contact_phone: str | None = None
    revenue_share_percent: float = 0.0
    energy_buy_price: int = 150
    energy_sell_price: int = 350
    host_fee_per_session: int = 0     # hosting fee per session (includes parking)
    vat_rate: float = 18.0
    manager_name: str
    manager_email: str
    manager_password: str = Field(..., min_length=8)


class PropertyCreatedResponse(BaseModel):
    property_id: int
    property_name: str
    manager_id: int
    manager_email: str


# ---------------------------------------------------------------------------
# Charger management (ops console)
# ---------------------------------------------------------------------------

class ChargerCreateRequest(BaseModel):
    property_id: int
    code: str = Field(..., min_length=1, max_length=40)
    name: str | None = None
    connector_type: str = "GBT"
    power_kw: float = Field(7.0, gt=0)
    adapter_type: str = "simulator"


class ChargerUpdateRequest(BaseModel):
    # All optional — only the provided fields change. `code` is immutable
    # (it's printed on the QR sticker).
    name: str | None = None
    connector_type: str | None = None
    power_kw: float | None = Field(None, gt=0)
    adapter_type: str | None = None


class ChargerAdminInfo(BaseModel):
    id: int
    property_id: int
    property_name: str
    code: str
    name: str | None
    connector_type: str
    power_kw: float
    status: str
    adapter_type: str
    last_seen_at: datetime | None


# ---------------------------------------------------------------------------
# Guest wallet admin (ops console) — manual adjustment / refund recording
# ---------------------------------------------------------------------------

class WalletTxnInfo(BaseModel):
    type: str               # deposit | charge | refund | adjustment
    amount: int             # signed RWF
    balance_after: int
    note: str | None
    created_at: datetime | None


class GuestWalletAdminInfo(BaseModel):
    found: bool
    phone: str
    name: str | None = None
    balance: int = 0
    currency: str
    recent: list[WalletTxnInfo] = []


class WalletAdjustRequest(BaseModel):
    amount: int = Field(..., description="Signed RWF; positive adds, negative removes. Non-zero.")
    reason: str = Field(..., min_length=1, description="Why (audit trail), e.g. 'cash refund of leftover balance'")


# ---------------------------------------------------------------------------
# Hotel manager dashboard
# ---------------------------------------------------------------------------

class PeriodSummary(BaseModel):
    sessions: int
    energy_kwh: float
    utility_cost: int       # energy × buy_price × (1 + vat/100)
    host_fees: int          # host/parking fee (combined)
    revenue_share: int      # cost × (share% / 100)
    total_owed: int         # utility + host_fees + revenue_share


class HotelSummaryResponse(BaseModel):
    today: PeriodSummary
    week: PeriodSummary
    month: PeriodSummary
    year: PeriodSummary


class HotelSessionInfo(BaseModel):
    id: int
    charger_code: str
    charger_name: str | None
    state: str
    energy_kwh: float
    # Billing — sell price intentionally omitted
    utility_cost: int
    host_fee: int       # host/parking fee (combined)
    revenue_share: int
    total_owed: int
    stop_reason: str | None
    started_at: datetime | None
    stopped_at: datetime | None
    duration_minutes: int | None


class HotelChargerInfo(BaseModel):
    code: str
    name: str | None
    status: str
    power_kw: float
    connector_type: str
    last_seen_at: datetime | None
    active_guest_phone: str | None = None
    active_energy_kwh: float | None = None
    active_started_at: datetime | None = None


# ---------------------------------------------------------------------------
# Ops console
# ---------------------------------------------------------------------------

class PropertyOpsInfo(BaseModel):
    id: int
    name: str
    city: str | None
    revenue_share_percent: float
    is_active: bool
    charger_count: int
    available_count: int
    occupied_count: int
    faulted_count: int
    unavailable_count: int
    today_revenue: int
    today_sessions: int
    total_revenue: int
    total_sessions: int


class ChargerHealthInfo(BaseModel):
    code: str
    name: str | None
    property_name: str
    property_id: int
    status: str
    adapter_type: str
    last_seen_at: datetime | None
    minutes_since_seen: int | None  # None = never seen
    health: str                      # "ok" | "warn" | "critical"
    active_session_id: int | None = None
    active_guest_phone: str | None = None
    active_energy_kwh: float | None = None
    active_cost: int | None = None
    active_started_at: datetime | None = None


class ActiveSessionOpsInfo(BaseModel):
    id: int
    charger_code: str
    charger_name: str | None
    property_name: str
    guest_phone: str
    guest_name: str | None
    wallet_balance: int
    energy_kwh: float
    cost: int
    price_per_kwh: int
    started_at: datetime | None


# ---------------------------------------------------------------------------
# Generic
# ---------------------------------------------------------------------------

class MessageResponse(BaseModel):
    message: str
