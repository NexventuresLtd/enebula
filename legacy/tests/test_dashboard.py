"""
Tests for the hotel dashboard API endpoints.

Run with:
    .venv/Scripts/pytest tests/test_dashboard.py -v
"""

import pytest
from fastapi.testclient import TestClient
from app.api.main import app
from app.models import (
    Charger, ChargerStatus, Guest, Property,
    Session, SessionState, Payment, PaymentChannel, PaymentStatus,
)
from datetime import datetime, timezone, timedelta

# Shared engine + session factory come from conftest.py (autouse fixture
# isolate_db handles table creation, teardown, and override_get_db).
from tests.conftest import TestingSession

client = TestClient(app)


# ── Seed helpers ──────────────────────────────────────────────────────────

def _now():
    return datetime.now(timezone.utc).replace(tzinfo=None)


def seed_property_and_chargers():
    db = TestingSession()
    prop = Property(name="Test Hotel", city="Kigali",
                    revenue_share_percent=30.0, is_active=True)
    db.add(prop); db.flush()
    c1 = Charger(property_id=prop.id, code="TEST-01", name="Bay 1",
                 status=ChargerStatus.AVAILABLE, power_kw=7.0,
                 connector_type="GBT", adapter_type="simulator")
    c2 = Charger(property_id=prop.id, code="TEST-02", name="Bay 2",
                 status=ChargerStatus.AVAILABLE, power_kw=7.0,
                 connector_type="GBT", adapter_type="simulator")
    db.add_all([c1, c2]); db.commit()
    ids = (prop.id, c1.id, c2.id)
    db.close()
    return ids


def seed_completed_session(charger_id, guest_phone="+250788001001",
                            cost=350, energy_kwh=1.0,
                            minutes_ago_stopped=10):
    db = TestingSession()
    guest = db.query(Guest).filter(Guest.phone == guest_phone).first()
    if not guest:
        guest = Guest(phone=guest_phone, name="Tester",
                      wallet_balance=10000)
        db.add(guest); db.flush()

    stopped = _now() - timedelta(minutes=minutes_ago_stopped)
    started = stopped - timedelta(minutes=60)
    s = Session(
        guest_id=guest.id,
        charger_id=charger_id,
        state=SessionState.COMPLETED,
        price_per_kwh=350,
        energy_kwh=energy_kwh,
        cost=cost,
        stop_reason="guest_request",
        started_at=started,
        stopped_at=stopped,
    )
    db.add(s); db.commit(); sid = s.id; db.close()
    return sid


def seed_active_session(charger_id, guest_phone="+250788002002"):
    db = TestingSession()
    guest = db.query(Guest).filter(Guest.phone == guest_phone).first()
    if not guest:
        guest = Guest(phone=guest_phone, name="Active Guest", wallet_balance=5000)
        db.add(guest); db.flush()
    charger = db.query(Charger).filter(Charger.id == charger_id).first()
    charger.status = ChargerStatus.OCCUPIED
    s = Session(
        guest_id=guest.id,
        charger_id=charger_id,
        state=SessionState.ACTIVE,
        price_per_kwh=350,
        energy_kwh=2.5,
        cost=875,
        started_at=_now() - timedelta(minutes=20),
    )
    db.add(s); db.commit(); sid = s.id; db.close()
    return sid


# ── Tests: /api/dashboard/summary ────────────────────────────────────────

def test_summary_empty_db():
    seed_property_and_chargers()
    r = client.get("/api/dashboard/summary")
    assert r.status_code == 200
    d = r.json()
    assert d["today_revenue"]   == 0
    assert d["today_sessions"]  == 0
    assert d["month_revenue"]   == 0
    assert d["total_sessions"]  == 0


def test_summary_counts_completed_sessions():
    _, c1_id, _ = seed_property_and_chargers()
    seed_completed_session(c1_id, cost=350, energy_kwh=1.0)
    seed_completed_session(c1_id, cost=700, energy_kwh=2.0)

    r = client.get("/api/dashboard/summary")
    d = r.json()
    assert d["today_sessions"]  == 2
    assert d["today_revenue"]   == 1050
    assert d["month_sessions"]  == 2
    assert d["total_sessions"]  == 2
    assert d["total_revenue"]   == 1050
    assert abs(d["today_energy_kwh"] - 3.0) < 0.01


def test_summary_total_guests():
    _, c1_id, _ = seed_property_and_chargers()
    seed_completed_session(c1_id, guest_phone="+250788001001")
    seed_completed_session(c1_id, guest_phone="+250788001002")
    r = client.get("/api/dashboard/summary")
    assert r.json()["total_guests"] == 2


def test_summary_active_sessions_not_counted_in_revenue():
    _, c1_id, _ = seed_property_and_chargers()
    seed_active_session(c1_id)
    r = client.get("/api/dashboard/summary")
    d = r.json()
    # Active session cost should NOT appear in revenue (session is not COMPLETED)
    assert d["today_revenue"] == 0
    assert d["today_sessions"] == 0


# ── Tests: /api/dashboard/chargers ───────────────────────────────────────

def test_chargers_returns_all():
    seed_property_and_chargers()
    r = client.get("/api/dashboard/chargers")
    assert r.status_code == 200
    data = r.json()
    assert len(data) == 2
    codes = {c["code"] for c in data}
    assert "TEST-01" in codes
    assert "TEST-02" in codes


def test_charger_available_has_no_session_fields():
    seed_property_and_chargers()
    r = client.get("/api/dashboard/chargers")
    avail = next(c for c in r.json() if c["status"] == "available")
    assert avail["active_session_id"]   is None
    assert avail["active_guest_phone"]  is None


def test_charger_occupied_shows_active_session():
    _, c1_id, _ = seed_property_and_chargers()
    seed_active_session(c1_id, guest_phone="+250788002002")

    r = client.get("/api/dashboard/chargers")
    occ = next(c for c in r.json() if c["status"] == "occupied")
    assert occ["active_session_id"] is not None
    assert occ["active_guest_phone"] == "+250788002002"
    assert occ["active_energy_kwh"] == pytest.approx(2.5)
    assert occ["active_cost"] == 875


def test_chargers_include_property_name():
    seed_property_and_chargers()
    r = client.get("/api/dashboard/chargers")
    assert r.json()[0]["property_name"] == "Test Hotel"


# ── Tests: /api/dashboard/sessions ───────────────────────────────────────

def test_sessions_empty():
    r = client.get("/api/dashboard/sessions")
    assert r.status_code == 200
    assert r.json() == []


def test_sessions_newest_first():
    _, c1_id, _ = seed_property_and_chargers()
    seed_completed_session(c1_id, minutes_ago_stopped=30)
    seed_completed_session(c1_id, minutes_ago_stopped=5)
    sessions = client.get("/api/dashboard/sessions").json()
    assert len(sessions) == 2
    # Most-recently-stopped session must come first (compare stopped_at strings;
    # ISO format sorts correctly and is more robust than ID comparison).
    assert sessions[0]["stopped_at"] > sessions[1]["stopped_at"]


def test_sessions_include_guest_and_charger_info():
    _, c1_id, _ = seed_property_and_chargers()
    seed_completed_session(c1_id, guest_phone="+250788001001")
    sessions = client.get("/api/dashboard/sessions").json()
    s = sessions[0]
    assert s["guest_phone"] == "+250788001001"
    assert s["charger_code"] == "TEST-01"
    assert s["charger_name"] == "Bay 1"


def test_sessions_duration_calculated():
    _, c1_id, _ = seed_property_and_chargers()
    seed_completed_session(c1_id, minutes_ago_stopped=5)  # started 65 min ago
    sessions = client.get("/api/dashboard/sessions").json()
    assert sessions[0]["duration_minutes"] == 60


def test_sessions_active_included():
    _, c1_id, _ = seed_property_and_chargers()
    seed_active_session(c1_id)
    sessions = client.get("/api/dashboard/sessions").json()
    active = [s for s in sessions if s["state"] == "active"]
    assert len(active) == 1
    assert active[0]["duration_minutes"] is None  # no stopped_at yet


def test_sessions_limit_and_offset():
    _, c1_id, _ = seed_property_and_chargers()
    for _ in range(5):
        seed_completed_session(c1_id)
    r1 = client.get("/api/dashboard/sessions?limit=2").json()
    r2 = client.get("/api/dashboard/sessions?limit=2&offset=2").json()
    assert len(r1) == 2
    assert len(r2) == 2
    assert r1[0]["id"] != r2[0]["id"]


# ── Tests: /dashboard route ───────────────────────────────────────────────

def test_dashboard_html_route():
    r = client.get("/dashboard")
    assert r.status_code == 200
    assert "text/html" in r.headers["content-type"]
    assert b"enebula" in r.content.lower()
    assert b"dashboard" in r.content.lower()
