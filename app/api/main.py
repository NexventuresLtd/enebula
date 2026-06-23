"""
Enebula EV Charging Platform — API Application
================================================

The web layer. Turns the platform's Python services into HTTP endpoints
that the guest web app (and later the dashboards) call.

It also runs the BACKGROUND METERING SCHEDULER: every few seconds it calls
meter_session() on every ACTIVE session, so wallets are billed and low-
balance sessions are stopped automatically without anyone pressing a button.

Run it with:
    uvicorn app.api.main:app --reload

GUEST ENDPOINTS
---------------
  GET  /api/chargers/{code}            look up a charger (after QR scan)
  GET  /api/wallet/{phone}             check a wallet balance
  POST /api/topup/start                start a wallet top-up
  POST /api/topup/{payment_id}/confirm check a top-up's result
  POST /api/sessions/start             start charging
  GET  /api/sessions/{session_id}      live session status (app polls this)
  POST /api/sessions/{session_id}/stop stop charging
"""

import asyncio
import base64
import contextlib
import hashlib
import hmac
import json
import os
import time
from datetime import date, datetime, timedelta, timezone

from fastapi import Depends, FastAPI, Header, HTTPException, Query, Request
from fastapi.responses import FileResponse
from sqlalchemy import func
from sqlalchemy.orm import Session as DbSession

_STATIC_DIR = os.path.join(os.path.dirname(__file__), "..", "static")

from app.config import settings
from app.database import get_db, SessionLocal
from app.charger.ocpp import ocpp_server
from app.models import (
    Charger, ChargerStatus, Guest, Manager, Payment, PaymentStatus,
    Property, Session, SessionState, WalletTransaction,
)
from app.api.schemas import (
    ActiveSessionOpsInfo, AdminLoginRequest, AdminTokenResponse,
    ChargerAdminInfo, ChargerCreateRequest, ChargerDashInfo,
    ChargerHealthInfo, ChargerInfo, ChargerUpdateRequest,
    DashboardSummary, GuestWalletAdminInfo, HotelChargerInfo, HotelSessionInfo,
    HotelSummaryResponse, ManagerLoginRequest, ManagerTokenResponse,
    MessageResponse, PeriodSummary, PinSetRequest, PinVerifyRequest,
    PropertyCreateRequest, PropertyCreatedResponse,
    PropertyOpsInfo, SessionDashInfo, SessionInfo, SessionStartRequest,
    TopupInfo, TopupStartRequest, WalletAdjustRequest, WalletInfo,
    WalletTxnInfo,
)
from app.charger import known_adapter_types
from app.services import payment as payment_service
from app.services import security
from app.services import session as session_service
from app.services import wallet as wallet_service


# ---------------------------------------------------------------------------
# Secret hashing — bcrypt, via app.services.security
# (verify is backward-compatible with the old PBKDF2 / plaintext formats).
# ---------------------------------------------------------------------------

def _hash_password(password: str) -> str:
    return security.hash_secret(password)


def _verify_password(password: str, stored: str) -> bool:
    return security.verify_secret(password, stored)


# ---------------------------------------------------------------------------
# Manager token — signed with the platform secret key (HMAC-SHA256)
# ---------------------------------------------------------------------------

_TOKEN_TTL = 86_400  # 24 hours


def _make_manager_token(manager_id: int, property_id: int) -> str:
    payload = base64.urlsafe_b64encode(
        json.dumps({"mid": manager_id, "pid": property_id,
                    "exp": int(time.time()) + _TOKEN_TTL}).encode()
    ).decode()
    sig = hmac.new(
        settings.secret_key.encode(), payload.encode(), hashlib.sha256
    ).hexdigest()
    return f"{payload}.{sig}"


def _verify_manager_token(token: str) -> dict:
    try:
        payload, sig = token.rsplit(".", 1)
        expected = hmac.new(
            settings.secret_key.encode(), payload.encode(), hashlib.sha256
        ).hexdigest()
        if not hmac.compare_digest(sig, expected):
            raise ValueError
        data = json.loads(base64.urlsafe_b64decode(payload).decode())
        if data["exp"] < int(time.time()):
            raise ValueError("expired")
        return data
    except Exception:
        raise HTTPException(401, "Invalid or expired token. Please sign in again.")


def _get_manager(
    authorization: str = Header(default=None),
    db: DbSession = Depends(get_db),
) -> Manager:
    if not authorization or not authorization.startswith("Bearer "):
        raise HTTPException(401, "Authentication required.")
    data    = _verify_manager_token(authorization.removeprefix("Bearer "))
    if data.get("role") == "admin":
        # Admin tokens carry no manager id — not valid for manager endpoints.
        raise HTTPException(403, "Manager access required.")
    manager = db.query(Manager).filter(Manager.id == data["mid"]).first()
    if manager is None:
        raise HTTPException(401, "Manager account not found.")
    return manager


# ---------------------------------------------------------------------------
# Ops admin token + dependency (fleet-wide console)
# ---------------------------------------------------------------------------

def _make_admin_token() -> str:
    payload = base64.urlsafe_b64encode(
        json.dumps({"role": "admin",
                    "exp": int(time.time()) + _TOKEN_TTL}).encode()
    ).decode()
    sig = hmac.new(
        settings.secret_key.encode(), payload.encode(), hashlib.sha256
    ).hexdigest()
    return f"{payload}.{sig}"


def _get_admin(authorization: str = Header(default=None)) -> dict:
    """Require a valid ops-admin token. Used to guard every fleet-wide and
    property-creation endpoint."""
    if not authorization or not authorization.startswith("Bearer "):
        raise HTTPException(401, "Authentication required.")
    data = _verify_manager_token(authorization.removeprefix("Bearer "))
    if data.get("role") != "admin":
        raise HTTPException(403, "Admin access required.")
    return data


# ---------------------------------------------------------------------------
# Utility: compute the billing breakdown for one completed session
# ---------------------------------------------------------------------------

def _billing(session: Session, revenue_share_percent: float) -> dict:
    """Return the amounts Enebula owes the property for one session."""
    buy     = session.buy_price_per_kwh or 0
    vat     = session.vat_rate or 18.0
    utility = round(session.energy_kwh * buy * (1 + vat / 100))
    share   = round(session.cost * revenue_share_percent / 100)
    host    = session.host_fee or 0
    return {
        "utility_cost":  utility,
        "host_fee":      host,
        "revenue_share": share,
        "total_owed":    utility + host + share,
    }


# How often the background scheduler meters active sessions, in seconds.
# A real deployment might use 30s; we keep it short so testing is quick.
METERING_INTERVAL_SECONDS = 15


# ---------------------------------------------------------------------------
# Background metering scheduler
# ---------------------------------------------------------------------------

async def _metering_loop():
    """
    Runs forever in the background. Every METERING_INTERVAL_SECONDS it meters
    every ACTIVE session once. Each session gets its own short-lived DB
    session; one failing session never blocks the others.
    """
    while True:
        await asyncio.sleep(METERING_INTERVAL_SECONDS)
        try:
            db = SessionLocal()
            try:
                active_ids = [
                    row.id for row in
                    db.query(Session.id)
                      .filter(Session.state == SessionState.ACTIVE)
                      .all()
                ]
            finally:
                db.close()

            for sid in active_ids:
                db = SessionLocal()
                try:
                    session_service.meter_session(db, sid)
                except Exception as exc:  # noqa: BLE001
                    # Log and move on — one bad session must not stop the loop.
                    print(f"[metering] session {sid} error: {exc}")
                finally:
                    db.close()
        except Exception as exc:  # noqa: BLE001
            print(f"[metering] loop error: {exc}")


OCPP_PORT = 9000


@contextlib.asynccontextmanager
async def lifespan(app: FastAPI):
    """
    On boot, optionally start the in-process background workers — the metering
    loop and the OCPP server. These run in exactly ONE process (see
    settings.enable_background_workers); additional web workers must set it
    false so they don't double-bill or fight over the OCPP port.
    """
    # Refuse to start in production with dev-grade secrets.
    problems = settings.check_production_safety()
    if problems:
        raise RuntimeError(
            "Unsafe production configuration:\n  - "
            + "\n  - ".join(problems)
            + "\nSet the required environment variables before starting.")

    task = None
    if settings.enable_background_workers:
        task = asyncio.create_task(_metering_loop())
        print("[startup] metering scheduler running "
              f"(every {METERING_INTERVAL_SECONDS}s)")
        await ocpp_server.start(port=OCPP_PORT)
        print(f"[startup] OCPP server listening on ws://0.0.0.0:{OCPP_PORT}/ocpp/<cp_id>")
    else:
        print("[startup] background workers disabled "
              "(metering loop + OCPP server not started in this process)")

    yield

    if task is not None:
        task.cancel()
        with contextlib.suppress(asyncio.CancelledError):
            await task
        await ocpp_server.stop()


app = FastAPI(title=settings.app_name, lifespan=lifespan)


# ---------------------------------------------------------------------------
# Guest web app — served at /charge/<charger_code>
# The SPA reads the charger code from window.location.pathname itself.
# ---------------------------------------------------------------------------

@app.get("/charge/{code}")
def guest_app(code: str):
    return FileResponse(
        os.path.join(_STATIC_DIR, "guest.html"),
        media_type="text/html",
    )


# ---------------------------------------------------------------------------
# Health check — verifies the process is up AND the database is reachable.
# Returns 503 if the DB is down so load balancers / monitors can react.
# ---------------------------------------------------------------------------

@app.get("/api/health")
def health(db: DbSession = Depends(get_db)):
    from sqlalchemy import text
    try:
        db.execute(text("SELECT 1"))
    except Exception as exc:  # noqa: BLE001
        raise HTTPException(503, f"Database unavailable: {exc}")
    return {
        "status": "ok",
        "message": "Enebula API is running.",
        "background_workers": settings.enable_background_workers,
    }


# ---------------------------------------------------------------------------
# Charger lookup — the guest app calls this right after the QR scan
# ---------------------------------------------------------------------------

@app.get("/api/chargers/{code}", response_model=ChargerInfo)
def get_charger(code: str, db: DbSession = Depends(get_db)):
    charger = db.query(Charger).filter(Charger.code == code).first()
    if charger is None:
        raise HTTPException(404, f"No charger with code '{code}'.")

    prop = db.query(Property).filter(
        Property.id == charger.property_id).first()

    sell_price = (prop.energy_sell_price if prop and prop.energy_sell_price
                  else settings.price_per_kwh)
    return ChargerInfo(
        code=charger.code,
        name=charger.name,
        property_name=prop.name if prop else "Unknown",
        connector_type=charger.connector_type,
        power_kw=charger.power_kw,
        status=charger.status.value,
        price_per_kwh=sell_price,
        currency=settings.currency,
    )


# ---------------------------------------------------------------------------
# Wallet
# ---------------------------------------------------------------------------

@app.get("/api/wallet/{phone}", response_model=WalletInfo)
def get_wallet(phone: str, db: DbSession = Depends(get_db)):
    guest = db.query(Guest).filter(Guest.phone == phone.strip()).first()
    if guest is None:
        return WalletInfo(phone=phone, name=None, balance=0,
                          currency=settings.currency, has_pin=False, pin_locked=False)
    return WalletInfo(
        phone=guest.phone, name=guest.name,
        balance=guest.wallet_balance, currency=settings.currency,
        has_pin=guest.wallet_pin is not None,
        pin_locked=bool(guest.pin_locked),
    )


@app.post("/api/wallet/pin/set", response_model=WalletInfo)
def set_pin(req: PinSetRequest, db: DbSession = Depends(get_db)):
    """Set or reset the wallet PIN. Requires a successful top-up as proof of
    phone ownership — pass the payment_id from the just-confirmed top-up."""
    guest = db.query(Guest).filter(Guest.phone == req.phone.strip()).first()
    if guest is None:
        raise HTTPException(404, "No guest with that phone number.")

    # The payment must belong to this guest and be successful.
    payment = db.query(Payment).filter(
        Payment.id == req.payment_id,
        Payment.guest_id == guest.id,
        Payment.status == PaymentStatus.SUCCESSFUL,
    ).first()
    if payment is None:
        raise HTTPException(
            403, "PIN can only be set after a successful top-up.")

    guest.wallet_pin   = security.hash_secret(req.pin)
    guest.pin_attempts = 0
    guest.pin_locked   = False
    db.commit()
    db.refresh(guest)
    return WalletInfo(
        phone=guest.phone, name=guest.name,
        balance=guest.wallet_balance, currency=settings.currency,
        has_pin=True, pin_locked=False,
    )


@app.post("/api/wallet/pin/verify", response_model=WalletInfo)
def verify_pin(req: PinVerifyRequest, db: DbSession = Depends(get_db)):
    """Verify a wallet PIN. 3 wrong attempts locks the wallet until a top-up."""
    guest = db.query(Guest).filter(Guest.phone == req.phone.strip()).first()
    if guest is None:
        raise HTTPException(404, "No guest with that phone number.")
    if guest.wallet_pin is None:
        raise HTTPException(400, "No PIN set for this account.")
    if guest.pin_locked:
        raise HTTPException(423, "Wallet locked. Top up to unlock.")

    if not security.verify_secret(req.pin, guest.wallet_pin):
        guest.pin_attempts = (guest.pin_attempts or 0) + 1
        if guest.pin_attempts >= 3:
            guest.pin_locked = True
            db.commit()
            raise HTTPException(423, "Wallet locked. Top up to unlock.")
        remaining = 3 - guest.pin_attempts
        db.commit()
        raise HTTPException(
            401,
            f"Wrong PIN. {remaining} attempt{'s' if remaining != 1 else ''} left.",
        )

    # Correct PIN — reset attempts; upgrade any legacy plaintext PIN to bcrypt.
    if security.needs_rehash(guest.wallet_pin):
        guest.wallet_pin = security.hash_secret(req.pin)
    guest.pin_attempts = 0
    db.commit()
    return WalletInfo(
        phone=guest.phone, name=guest.name,
        balance=guest.wallet_balance, currency=settings.currency,
        has_pin=True, pin_locked=False,
    )


# ---------------------------------------------------------------------------
# Top-up
# ---------------------------------------------------------------------------

@app.post("/api/topup/start", response_model=TopupInfo)
def start_topup(req: TopupStartRequest, db: DbSession = Depends(get_db)):
    guest = session_service.get_or_create_guest(db, req.phone, req.name or "")
    db.commit()
    try:
        payment = payment_service.start_topup(
            db, guest, req.amount, channel=req.channel)
    except payment_service.AmountTooLow as exc:
        raise HTTPException(400, str(exc))
    except payment_service.PaymentError as exc:
        raise HTTPException(400, str(exc))

    return TopupInfo(
        payment_id=payment.id, status=payment.status.value,
        amount=payment.amount, channel=payment.channel.value,
        external_ref=payment.external_ref,
    )


@app.post("/api/topup/{payment_id}/confirm", response_model=TopupInfo)
def confirm_topup(payment_id: int, db: DbSession = Depends(get_db)):
    try:
        payment = payment_service.confirm_topup(db, payment_id)
    except payment_service.PaymentError as exc:
        raise HTTPException(404, str(exc))

    return TopupInfo(
        payment_id=payment.id, status=payment.status.value,
        amount=payment.amount, channel=payment.channel.value,
        external_ref=payment.external_ref,
    )


@app.post("/api/payments/callback")
async def payments_callback(request: Request, db: DbSession = Depends(get_db)):
    """
    Async payment confirmation from IntouchPay. The gateway POSTs
    {"jsonpayload": {requesttransactionid, transactionid, responsecode,
    status, statusdesc, referenceno}} and expects a 200 with
    {message, success, request_id}.

    Crediting is exactly-once and idempotent (see payment.apply_callback), so
    a callback racing or duplicating a poll never double-credits a wallet.
    """
    # Optional shared-secret guard: when configured, the registered callback
    # URL must carry ?key=<secret>.
    secret = settings.intouchpay_callback_secret
    if secret and request.query_params.get("key") != secret:
        raise HTTPException(403, "Invalid callback key.")

    try:
        body = await request.json()
    except Exception:
        raise HTTPException(400, "Invalid JSON body.")

    payload = body.get("jsonpayload", body) if isinstance(body, dict) else {}
    request_ref  = str(payload.get("requesttransactionid", "")).strip()
    responsecode = str(payload.get("responsecode", "")).strip()

    if not request_ref:
        raise HTTPException(400, "Missing requesttransactionid.")

    # Translate IntouchPay's code into a success/fail decision.
    from app.services.intouchpay import classify_code
    from app.services.payment_providers import CollectionState
    state = classify_code(responsecode)
    if state == CollectionState.SUCCESSFUL:
        payment_service.apply_callback(db, request_ref, succeeded=True)
    elif state == CollectionState.FAILED:
        payment_service.apply_callback(db, request_ref, succeeded=False)
    # PENDING in a completion callback is unexpected — leave the payment as-is.

    # Always reply in the gateway's expected shape so it stops retrying.
    return {"message": "success", "success": True, "request_id": request_ref}


# ---------------------------------------------------------------------------
# Sessions
# ---------------------------------------------------------------------------

def _session_to_info(db: DbSession, session: Session) -> SessionInfo:
    """Build the SessionInfo response, including charger code and balance."""
    charger = db.query(Charger).filter(
        Charger.id == session.charger_id).first()
    guest = db.query(Guest).filter(Guest.id == session.guest_id).first()
    return SessionInfo(
        session_id=session.id,
        charger_code=charger.code if charger else "?",
        state=session.state.value,
        energy_kwh=session.energy_kwh,
        cost=session.cost,
        price_per_kwh=session.price_per_kwh,
        currency=settings.currency,
        stop_reason=session.stop_reason,
        started_at=session.started_at,
        stopped_at=session.stopped_at,
        wallet_balance=guest.wallet_balance if guest else None,
    )


@app.post("/api/sessions/start", response_model=SessionInfo)
def start_session(req: SessionStartRequest, db: DbSession = Depends(get_db)):
    try:
        session = session_service.start_session(
            db, req.charger_code, req.phone, req.name or "")
    except session_service.ChargerUnavailable as exc:
        raise HTTPException(409, str(exc))
    except session_service.BalanceTooLow as exc:
        raise HTTPException(402, str(exc))
    except session_service.SessionError as exc:
        raise HTTPException(400, str(exc))
    return _session_to_info(db, session)


@app.get("/api/sessions/{session_id}", response_model=SessionInfo)
def get_session(session_id: int, db: DbSession = Depends(get_db)):
    session = db.query(Session).filter(Session.id == session_id).first()
    if session is None:
        raise HTTPException(404, f"No session with id {session_id}.")
    return _session_to_info(db, session)


@app.post("/api/sessions/{session_id}/stop", response_model=SessionInfo)
def stop_session(session_id: int, db: DbSession = Depends(get_db)):
    try:
        session = session_service.stop_session(
            db, session_id, reason="guest_request")
    except session_service.SessionError as exc:
        raise HTTPException(404, str(exc))
    return _session_to_info(db, session)


# ---------------------------------------------------------------------------
# Hotel dashboard — HTML route + three data endpoints
# NOTE: Add authentication before production use.
# ---------------------------------------------------------------------------

@app.get("/dashboard")
def hotel_dashboard():
    return FileResponse(
        os.path.join(_STATIC_DIR, "dashboard.html"),
        media_type="text/html",
    )


@app.get("/api/dashboard/summary", response_model=DashboardSummary)
def dashboard_summary(db: DbSession = Depends(get_db),
                      _admin: dict = Depends(_get_admin)):
    """Revenue, session counts and energy totals for today, this month, all time."""
    # Anchor all periods to UTC midnight so they align with stored datetimes.
    _now_utc = datetime.now(timezone.utc).replace(tzinfo=None)
    _today   = _now_utc.replace(hour=0, minute=0, second=0, microsecond=0)
    _month   = _today.replace(day=1)
    _epoch   = datetime(2000, 1, 1)

    def _totals(since: datetime):
        return (
            db.query(
                func.count(Session.id).label("n"),
                func.coalesce(func.sum(Session.cost), 0).label("rev"),
                func.coalesce(func.sum(Session.energy_kwh), 0).label("kwh"),
            )
            .filter(
                Session.state == SessionState.COMPLETED,
                Session.stopped_at >= since,
            )
            .one()
        )

    today = _totals(_today)
    month = _totals(_month)
    all_t = _totals(_epoch)
    guests = db.query(func.count(Guest.id)).scalar() or 0

    return DashboardSummary(
        today_revenue=int(today.rev),
        today_sessions=int(today.n),
        today_energy_kwh=round(float(today.kwh), 3),
        month_revenue=int(month.rev),
        month_sessions=int(month.n),
        month_energy_kwh=round(float(month.kwh), 3),
        total_revenue=int(all_t.rev),
        total_sessions=int(all_t.n),
        total_guests=int(guests),
    )


@app.get("/api/dashboard/chargers", response_model=list[ChargerDashInfo])
def dashboard_chargers(db: DbSession = Depends(get_db),
                       _admin: dict = Depends(_get_admin)):
    """All chargers with live status and active-session details."""
    chargers = db.query(Charger).order_by(Charger.code).all()
    result = []
    for c in chargers:
        prop = db.query(Property).filter(Property.id == c.property_id).first()
        info = ChargerDashInfo(
            code=c.code,
            name=c.name,
            property_name=prop.name if prop else "Unknown",
            status=c.status.value,
            power_kw=c.power_kw,
            connector_type=c.connector_type,
            adapter_type=c.adapter_type,
            last_seen_at=c.last_seen_at,
        )
        if c.status.value == "occupied":
            active = (
                db.query(Session)
                .filter(Session.charger_id == c.id,
                        Session.state == SessionState.ACTIVE)
                .first()
            )
            if active:
                guest = db.query(Guest).filter(Guest.id == active.guest_id).first()
                info.active_session_id  = active.id
                info.active_guest_phone = guest.phone if guest else None
                info.active_guest_name  = guest.name if guest else None
                info.active_energy_kwh  = active.energy_kwh
                info.active_cost        = active.cost
                info.active_started_at  = active.started_at
        result.append(info)
    return result


@app.get("/api/dashboard/sessions", response_model=list[SessionDashInfo])
def dashboard_sessions(
    limit: int = Query(50, ge=1, le=200),
    offset: int = Query(0, ge=0),
    db: DbSession = Depends(get_db),
    _admin: dict = Depends(_get_admin),
):
    """Recent sessions, newest first."""
    rows = (
        db.query(Session)
        .filter(Session.state.in_([
            SessionState.ACTIVE, SessionState.STOPPING,
            SessionState.COMPLETED, SessionState.FAILED,
        ]))
        .order_by(Session.created_at.desc(), Session.id.desc())
        .limit(limit)
        .offset(offset)
        .all()
    )
    result = []
    for s in rows:
        charger = db.query(Charger).filter(Charger.id == s.charger_id).first()
        guest   = db.query(Guest).filter(Guest.id == s.guest_id).first()
        duration = None
        if s.started_at and s.stopped_at:
            duration = max(0, int(
                (s.stopped_at - s.started_at).total_seconds() / 60))
        result.append(SessionDashInfo(
            id=s.id,
            charger_code=charger.code if charger else "?",
            charger_name=charger.name if charger else None,
            guest_phone=guest.phone if guest else "?",
            guest_name=guest.name if guest else None,
            state=s.state.value,
            energy_kwh=s.energy_kwh,
            cost=s.cost,
            price_per_kwh=s.price_per_kwh,
            stop_reason=s.stop_reason,
            started_at=s.started_at,
            stopped_at=s.stopped_at,
            duration_minutes=duration,
        ))
    return result


# ---------------------------------------------------------------------------
# Ops console — HTML route + three fleet-management endpoints
# NOTE: Add authentication before production use.
# ---------------------------------------------------------------------------

@app.get("/ops")
def ops_console():
    return FileResponse(
        os.path.join(_STATIC_DIR, "ops.html"),
        media_type="text/html",
    )


@app.get("/api/ops/fleet", response_model=list[PropertyOpsInfo])
def ops_fleet(db: DbSession = Depends(get_db),
              _admin: dict = Depends(_get_admin)):
    """Per-property summary: charger counts, revenue, session counts."""
    _today_utc = datetime.now(timezone.utc).replace(
        tzinfo=None, hour=0, minute=0, second=0, microsecond=0)
    result = []
    for prop in db.query(Property).order_by(Property.name).all():
        chargers = db.query(Charger).filter(
            Charger.property_id == prop.id).all()
        cids = [c.id for c in chargers]

        def _sess(since: datetime | None = None):
            q = db.query(
                func.count(Session.id).label("n"),
                func.coalesce(func.sum(Session.cost), 0).label("rev"),
            ).filter(
                Session.charger_id.in_(cids),
                Session.state == SessionState.COMPLETED,
            )
            if since is not None:
                q = q.filter(Session.stopped_at >= since)
            return q.one()

        today = _sess(_today_utc)
        total = _sess()

        result.append(PropertyOpsInfo(
            id=prop.id, name=prop.name, city=prop.city,
            revenue_share_percent=prop.revenue_share_percent,
            is_active=prop.is_active,
            charger_count=len(chargers),
            available_count=sum(1 for c in chargers
                                if c.status.value == "available"),
            occupied_count=sum(1 for c in chargers
                               if c.status.value == "occupied"),
            faulted_count=sum(1 for c in chargers
                              if c.status.value == "faulted"),
            unavailable_count=sum(1 for c in chargers
                                  if c.status.value == "unavailable"),
            today_revenue=int(today.rev),
            today_sessions=int(today.n),
            total_revenue=int(total.rev),
            total_sessions=int(total.n),
        ))
    return result


@app.get("/api/ops/chargers/health", response_model=list[ChargerHealthInfo])
def ops_charger_health(db: DbSession = Depends(get_db),
                       _admin: dict = Depends(_get_admin)):
    """All chargers sorted by urgency: critical → warn → ok."""
    now = datetime.now(timezone.utc).replace(tzinfo=None)
    chargers = db.query(Charger).order_by(Charger.code).all()
    result = []
    for c in chargers:
        prop = db.query(Property).filter(
            Property.id == c.property_id).first()

        mins = None
        if c.last_seen_at:
            mins = max(0, int((now - c.last_seen_at).total_seconds() / 60))

        if c.status.value == "faulted":
            health = "critical"
        elif c.status.value == "unavailable" or (mins is not None and mins > 10):
            health = "warn"
        else:
            health = "ok"

        info = ChargerHealthInfo(
            code=c.code, name=c.name,
            property_name=prop.name if prop else "Unknown",
            property_id=c.property_id,
            status=c.status.value,
            adapter_type=c.adapter_type,
            last_seen_at=c.last_seen_at,
            minutes_since_seen=mins,
            health=health,
        )
        if c.status.value == "occupied":
            active = db.query(Session).filter(
                Session.charger_id == c.id,
                Session.state == SessionState.ACTIVE,
            ).first()
            if active:
                guest = db.query(Guest).filter(
                    Guest.id == active.guest_id).first()
                info.active_session_id  = active.id
                info.active_guest_phone = guest.phone if guest else None
                info.active_energy_kwh  = active.energy_kwh
                info.active_cost        = active.cost
                info.active_started_at  = active.started_at
        result.append(info)

    priority = {"critical": 0, "warn": 1, "ok": 2}
    result.sort(key=lambda x: (priority[x.health], x.code))
    return result


@app.get("/api/ops/sessions/active", response_model=list[ActiveSessionOpsInfo])
def ops_active_sessions(db: DbSession = Depends(get_db),
                        _admin: dict = Depends(_get_admin)):
    """All currently active (or stopping) sessions across the fleet."""
    sessions = (
        db.query(Session)
        .filter(Session.state.in_([SessionState.ACTIVE, SessionState.STOPPING]))
        .order_by(Session.started_at.asc())
        .all()
    )
    result = []
    for s in sessions:
        charger = db.query(Charger).filter(Charger.id == s.charger_id).first()
        guest   = db.query(Guest).filter(Guest.id == s.guest_id).first()
        prop    = (db.query(Property)
                   .filter(Property.id == charger.property_id).first()
                   if charger else None)
        result.append(ActiveSessionOpsInfo(
            id=s.id,
            charger_code=charger.code if charger else "?",
            charger_name=charger.name if charger else None,
            property_name=prop.name if prop else "Unknown",
            guest_phone=guest.phone if guest else "?",
            guest_name=guest.name if guest else None,
            wallet_balance=guest.wallet_balance if guest else 0,
            energy_kwh=s.energy_kwh,
            cost=s.cost,
            price_per_kwh=s.price_per_kwh,
            started_at=s.started_at,
        ))
    return result


# ---------------------------------------------------------------------------
# Property registration (ops console) — admin only
# ---------------------------------------------------------------------------

@app.post("/api/ops/properties", response_model=PropertyCreatedResponse,
          status_code=201)
def create_property(req: PropertyCreateRequest,
                    db: DbSession = Depends(get_db),
                    _admin: dict = Depends(_get_admin)):
    """Create a new property and its manager account in one transaction."""
    email = req.manager_email.strip().lower()
    if db.query(Manager).filter(Manager.email == email).first():
        raise HTTPException(409, f"Manager email '{email}' already exists.")

    prop = Property(
        name=req.name, city=req.city,
        contact_name=req.contact_name, contact_phone=req.contact_phone,
        revenue_share_percent=req.revenue_share_percent,
        energy_buy_price=req.energy_buy_price,
        energy_sell_price=req.energy_sell_price,
        host_fee_per_session=req.host_fee_per_session,
        vat_rate=req.vat_rate,
        is_active=True,
    )
    db.add(prop)
    db.flush()

    manager = Manager(
        property_id=prop.id,
        name=req.manager_name,
        email=email,
        password_hash=_hash_password(req.manager_password),
    )
    db.add(manager)
    db.commit()
    db.refresh(manager)

    return PropertyCreatedResponse(
        property_id=prop.id,
        property_name=prop.name,
        manager_id=manager.id,
        manager_email=manager.email,
    )


# ---------------------------------------------------------------------------
# Charger management (ops console) — admin only
# ---------------------------------------------------------------------------

def _charger_admin_info(db: DbSession, c: Charger) -> ChargerAdminInfo:
    prop = db.query(Property).filter(Property.id == c.property_id).first()
    return ChargerAdminInfo(
        id=c.id, property_id=c.property_id,
        property_name=prop.name if prop else "Unknown",
        code=c.code, name=c.name,
        connector_type=c.connector_type, power_kw=c.power_kw,
        status=c.status.value, adapter_type=c.adapter_type,
        last_seen_at=c.last_seen_at,
    )


@app.post("/api/ops/chargers", response_model=ChargerAdminInfo, status_code=201)
def create_charger(req: ChargerCreateRequest,
                   db: DbSession = Depends(get_db),
                   _admin: dict = Depends(_get_admin)):
    """Add a charger to a property."""
    prop = db.query(Property).filter(Property.id == req.property_id).first()
    if prop is None:
        raise HTTPException(404, f"No property with id {req.property_id}.")

    code = req.code.strip()
    if db.query(Charger).filter(Charger.code == code).first():
        raise HTTPException(409, f"Charger code '{code}' already exists.")

    if req.adapter_type not in known_adapter_types():
        raise HTTPException(
            400, f"Unknown adapter_type '{req.adapter_type}'. "
                 f"Known: {', '.join(known_adapter_types())}.")

    charger = Charger(
        property_id=prop.id,
        code=code,
        name=req.name,
        connector_type=req.connector_type,
        power_kw=req.power_kw,
        adapter_type=req.adapter_type,
        status=ChargerStatus.AVAILABLE,
    )
    db.add(charger)
    db.commit()
    db.refresh(charger)
    return _charger_admin_info(db, charger)


@app.patch("/api/ops/chargers/{code}", response_model=ChargerAdminInfo)
def update_charger(code: str, req: ChargerUpdateRequest,
                   db: DbSession = Depends(get_db),
                   _admin: dict = Depends(_get_admin)):
    """Edit a charger. `code` is immutable (it's on the QR sticker). The key
    use is flipping adapter_type from 'simulator' to 'ocpp' at hardware
    cutover."""
    charger = db.query(Charger).filter(Charger.code == code).first()
    if charger is None:
        raise HTTPException(404, f"No charger with code '{code}'.")

    if req.adapter_type is not None:
        if req.adapter_type not in known_adapter_types():
            raise HTTPException(
                400, f"Unknown adapter_type '{req.adapter_type}'. "
                     f"Known: {', '.join(known_adapter_types())}.")
        charger.adapter_type = req.adapter_type
    if req.name is not None:
        charger.name = req.name
    if req.connector_type is not None:
        charger.connector_type = req.connector_type
    if req.power_kw is not None:
        charger.power_kw = req.power_kw

    db.commit()
    db.refresh(charger)
    return _charger_admin_info(db, charger)


# ---------------------------------------------------------------------------
# Guest wallet — admin lookup + manual adjustment (ops console)
# For the pilot, refunds are handled out-of-band (cash / manual MoMo) and the
# admin records the change here; every change goes through the wallet ledger.
# ---------------------------------------------------------------------------

def _guest_wallet_info(db: DbSession, guest: Guest) -> GuestWalletAdminInfo:
    recent = (
        db.query(WalletTransaction)
        .filter(WalletTransaction.guest_id == guest.id)
        .order_by(WalletTransaction.id.desc())
        .limit(10)
        .all()
    )
    return GuestWalletAdminInfo(
        found=True, phone=guest.phone, name=guest.name,
        balance=guest.wallet_balance, currency=settings.currency,
        recent=[WalletTxnInfo(
            type=t.type.value, amount=t.amount,
            balance_after=t.balance_after, note=t.note,
            created_at=t.created_at,
        ) for t in recent],
    )


@app.get("/api/ops/guests/{phone}", response_model=GuestWalletAdminInfo)
def ops_get_guest(phone: str, db: DbSession = Depends(get_db),
                  _admin: dict = Depends(_get_admin)):
    """Look up a guest's wallet (balance + recent ledger) by phone."""
    guest = db.query(Guest).filter(Guest.phone == phone.strip()).first()
    if guest is None:
        return GuestWalletAdminInfo(found=False, phone=phone.strip(),
                                    currency=settings.currency)
    return _guest_wallet_info(db, guest)


@app.post("/api/ops/guests/{phone}/adjust", response_model=GuestWalletAdminInfo)
def ops_adjust_guest(phone: str, req: WalletAdjustRequest,
                     db: DbSession = Depends(get_db),
                     _admin: dict = Depends(_get_admin)):
    """Apply a signed manual wallet adjustment (e.g. zero leftover balance
    after a cash refund). Recorded as an ADJUSTMENT ledger entry; never lets
    the balance go negative."""
    guest = db.query(Guest).filter(Guest.phone == phone.strip()).first()
    if guest is None:
        raise HTTPException(404, f"No guest with phone '{phone.strip()}'.")
    if req.amount == 0:
        raise HTTPException(400, "Adjustment amount cannot be zero.")
    try:
        wallet_service.adjust(db, guest, req.amount,
                              note=f"Ops adjustment: {req.reason}")
    except wallet_service.InsufficientFunds as exc:
        raise HTTPException(400, str(exc))
    db.commit()
    db.refresh(guest)
    return _guest_wallet_info(db, guest)


# ---------------------------------------------------------------------------
# Manager authentication
# ---------------------------------------------------------------------------

@app.get("/hotel")
def hotel_dashboard_html():
    return FileResponse(
        os.path.join(_STATIC_DIR, "hotel.html"),
        media_type="text/html",
    )


@app.post("/api/auth/manager/login", response_model=ManagerTokenResponse)
def manager_login(req: ManagerLoginRequest, db: DbSession = Depends(get_db)):
    manager = db.query(Manager).filter(
        Manager.email == req.email.strip().lower()).first()
    if not manager or not _verify_password(req.password, manager.password_hash):
        raise HTTPException(401, "Invalid email or password.")
    # Opportunistic upgrade: re-hash legacy (PBKDF2) passwords to bcrypt.
    if security.needs_rehash(manager.password_hash):
        manager.password_hash = security.hash_secret(req.password)
        db.commit()
    prop = db.query(Property).filter(Property.id == manager.property_id).first()
    return ManagerTokenResponse(
        token=_make_manager_token(manager.id, manager.property_id),
        manager_id=manager.id,
        property_id=manager.property_id,
        property_name=prop.name if prop else "",
        manager_name=manager.name,
    )


@app.get("/api/auth/manager/me", response_model=ManagerTokenResponse)
def manager_me(
    mgr: Manager = Depends(_get_manager),
    db: DbSession = Depends(get_db),
):
    prop = db.query(Property).filter(Property.id == mgr.property_id).first()
    return ManagerTokenResponse(
        token="",   # not re-issued here
        manager_id=mgr.id,
        property_id=mgr.property_id,
        property_name=prop.name if prop else "",
        manager_name=mgr.name,
    )


# ---------------------------------------------------------------------------
# Ops admin authentication
# ---------------------------------------------------------------------------

@app.post("/api/auth/admin/login", response_model=AdminTokenResponse)
def admin_login(req: AdminLoginRequest):
    """Sign in as the ops admin. Credentials come from config
    (ops_admin_email / ops_admin_password, env-overridable). Login is
    disabled when no password is configured."""
    if not settings.ops_admin_password:
        raise HTTPException(
            403, "Ops admin login is disabled — no admin password configured.")
    email_ok = (req.email.strip().lower()
                == settings.ops_admin_email.strip().lower())
    pw_ok = hmac.compare_digest(req.password, settings.ops_admin_password)
    if not (email_ok and pw_ok):
        raise HTTPException(401, "Invalid admin credentials.")
    return AdminTokenResponse(
        token=_make_admin_token(), email=settings.ops_admin_email)


@app.get("/api/auth/admin/me", response_model=AdminTokenResponse)
def admin_me(_admin: dict = Depends(_get_admin)):
    return AdminTokenResponse(token="", email=settings.ops_admin_email)


# ---------------------------------------------------------------------------
# Hotel manager dashboard API  (all scoped to the manager's property)
# ---------------------------------------------------------------------------

def _period_summary(db, cids: list[int],
                    since: datetime, revenue_share_pct: float) -> PeriodSummary:
    """Aggregate billing totals for completed sessions since `since` (UTC datetime)."""
    rows = (
        db.query(Session)
        .filter(
            Session.charger_id.in_(cids),
            Session.state == SessionState.COMPLETED,
            Session.stopped_at >= since,
        )
        .all()
    )
    sessions   = len(rows)
    energy_kwh = round(sum(s.energy_kwh for s in rows), 3)
    utility    = sum(_billing(s, revenue_share_pct)["utility_cost"]  for s in rows)
    host_fees  = sum(_billing(s, revenue_share_pct)["host_fee"]      for s in rows)
    rev_share  = sum(_billing(s, revenue_share_pct)["revenue_share"] for s in rows)
    return PeriodSummary(
        sessions=sessions,
        energy_kwh=energy_kwh,
        utility_cost=utility,
        host_fees=host_fees,
        revenue_share=rev_share,
        total_owed=utility + host_fees + rev_share,
    )


@app.get("/api/hotel/summary", response_model=HotelSummaryResponse)
def hotel_summary(
    mgr: Manager = Depends(_get_manager),
    db: DbSession = Depends(get_db),
):
    prop  = db.query(Property).filter(Property.id == mgr.property_id).first()
    cids  = [c.id for c in db.query(Charger).filter(
        Charger.property_id == mgr.property_id).all()]
    share = prop.revenue_share_percent if prop else 0.0

    # All periods anchored to UTC midnight so they align with stored datetimes.
    now_utc = datetime.now(timezone.utc).replace(tzinfo=None)
    today_start = now_utc.replace(hour=0, minute=0, second=0, microsecond=0)
    week_start  = today_start - timedelta(days=today_start.weekday())
    month_start = today_start.replace(day=1)
    year_start  = today_start.replace(month=1, day=1)

    return HotelSummaryResponse(
        today=_period_summary(db, cids, today_start, share),
        week =_period_summary(db, cids, week_start,  share),
        month=_period_summary(db, cids, month_start, share),
        year =_period_summary(db, cids, year_start,  share),
    )


@app.get("/api/hotel/chargers", response_model=list[HotelChargerInfo])
def hotel_chargers(
    mgr: Manager = Depends(_get_manager),
    db: DbSession = Depends(get_db),
):
    chargers = db.query(Charger).filter(
        Charger.property_id == mgr.property_id).order_by(Charger.code).all()
    result = []
    for c in chargers:
        info = HotelChargerInfo(
            code=c.code, name=c.name, status=c.status.value,
            power_kw=c.power_kw, connector_type=c.connector_type,
            last_seen_at=c.last_seen_at,
        )
        if c.status.value == "occupied":
            active = db.query(Session).filter(
                Session.charger_id == c.id,
                Session.state == SessionState.ACTIVE,
            ).first()
            if active:
                guest = db.query(Guest).filter(
                    Guest.id == active.guest_id).first()
                info.active_guest_phone = guest.phone if guest else None
                info.active_energy_kwh  = active.energy_kwh
                info.active_started_at  = active.started_at
        result.append(info)
    return result


@app.get("/api/hotel/sessions", response_model=list[HotelSessionInfo])
def hotel_sessions(
    limit:  int = Query(100, ge=1, le=500),
    offset: int = Query(0, ge=0),
    mgr: Manager = Depends(_get_manager),
    db: DbSession = Depends(get_db),
):
    prop  = db.query(Property).filter(Property.id == mgr.property_id).first()
    share = prop.revenue_share_percent if prop else 0.0
    cids  = [c.id for c in db.query(Charger).filter(
        Charger.property_id == mgr.property_id).all()]

    rows = (
        db.query(Session)
        .filter(
            Session.charger_id.in_(cids),
            Session.state.in_([
                SessionState.ACTIVE, SessionState.COMPLETED, SessionState.FAILED,
            ]),
        )
        .order_by(Session.created_at.desc(), Session.id.desc())
        .limit(limit).offset(offset)
        .all()
    )
    result = []
    for s in rows:
        charger  = db.query(Charger).filter(Charger.id == s.charger_id).first()
        billing  = _billing(s, share)
        duration = None
        if s.started_at and s.stopped_at:
            duration = max(0, int(
                (s.stopped_at - s.started_at).total_seconds() / 60))
        result.append(HotelSessionInfo(
            id=s.id,
            charger_code=charger.code if charger else "?",
            charger_name=charger.name if charger else None,
            state=s.state.value,
            energy_kwh=s.energy_kwh,
            utility_cost=billing["utility_cost"],
            host_fee=billing["host_fee"],
            revenue_share=billing["revenue_share"],
            total_owed=billing["total_owed"],
            stop_reason=s.stop_reason,
            started_at=s.started_at,
            stopped_at=s.stopped_at,
            duration_minutes=duration,
        ))
    return result
