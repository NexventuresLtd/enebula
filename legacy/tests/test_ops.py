"""
Tests for the ops console API endpoints.

Run with:
    .venv/Scripts/pytest tests/test_ops.py -v
"""

import pytest
from fastapi.testclient import TestClient
from datetime import datetime, timezone, timedelta
from sqlalchemy import text

from app.api.main import app
from app.database import Base
from app.models import (
    Charger, ChargerStatus, Guest, Property,
    Session, SessionState,
)

from tests.conftest import TestingSession, engine

client = TestClient(app)


# ── Seed helpers ──────────────────────────────────────────────────────────

def _now():
    return datetime.now(timezone.utc).replace(tzinfo=None)


def seed_world(num_chargers=2, occupied=False):
    """Seed one property with chargers; optionally make charger 0 occupied."""
    db = TestingSession()
    prop = Property(name="TestHotel", city="Kigali",
                    revenue_share_percent=30.0, is_active=True)
    db.add(prop); db.flush()
    chargers = []
    for i in range(num_chargers):
        status = ChargerStatus.OCCUPIED if (occupied and i == 0) else ChargerStatus.AVAILABLE
        c = Charger(property_id=prop.id,
                    code=f"TH-0{i+1}", name=f"Bay {i+1}",
                    status=status, power_kw=7.0,
                    connector_type="GBT", adapter_type="simulator",
                    last_seen_at=_now() - timedelta(minutes=2))
        db.add(c); chargers.append(c)
    db.flush()
    pid, cids = prop.id, [c.id for c in chargers]

    if occupied:
        guest = Guest(phone="+250788001001", name="Tester", wallet_balance=5000)
        db.add(guest); db.flush()
        s = Session(guest_id=guest.id, charger_id=cids[0],
                    state=SessionState.ACTIVE, price_per_kwh=350,
                    energy_kwh=1.5, cost=525,
                    started_at=_now() - timedelta(minutes=15))
        db.add(s)

    db.commit(); db.close()
    return pid, cids


def seed_completed(charger_id, cost=350, energy_kwh=1.0):
    db = TestingSession()
    guest = db.query(Guest).first()
    if not guest:
        guest = Guest(phone="+250788999999", wallet_balance=0)
        db.add(guest); db.flush()
    stopped = _now()
    s = Session(guest_id=guest.id, charger_id=charger_id,
                state=SessionState.COMPLETED, price_per_kwh=350,
                energy_kwh=energy_kwh, cost=cost,
                stop_reason="guest_request",
                started_at=stopped - timedelta(hours=1),
                stopped_at=stopped)
    db.add(s); db.commit(); db.close()


# ── /api/ops/fleet ────────────────────────────────────────────────────────

def test_fleet_returns_properties():
    seed_world()
    r = client.get("/api/ops/fleet")
    assert r.status_code == 200
    data = r.json()
    assert len(data) == 1
    assert data[0]["name"] == "TestHotel"


def test_fleet_charger_counts():
    seed_world(num_chargers=2)
    data = client.get("/api/ops/fleet").json()
    p = data[0]
    assert p["charger_count"]    == 2
    assert p["available_count"]  == 2
    assert p["occupied_count"]   == 0
    assert p["faulted_count"]    == 0


def test_fleet_occupied_count():
    seed_world(num_chargers=2, occupied=True)
    data = client.get("/api/ops/fleet").json()
    p = data[0]
    assert p["occupied_count"]  == 1
    assert p["available_count"] == 1


def test_fleet_revenue_totals():
    _, cids = seed_world()
    seed_completed(cids[0], cost=350)
    seed_completed(cids[0], cost=700)
    data = client.get("/api/ops/fleet").json()
    p = data[0]
    assert p["today_revenue"]  == 1050
    assert p["today_sessions"] == 2
    assert p["total_revenue"]  == 1050
    assert p["total_sessions"] == 2


def test_fleet_revenue_share():
    data_before = client.get("/api/ops/fleet").json()
    assert data_before == []  # empty DB
    seed_world()
    data = client.get("/api/ops/fleet").json()
    assert data[0]["revenue_share_percent"] == 30.0


# ── /api/ops/chargers/health ──────────────────────────────────────────────

def test_health_all_chargers_returned():
    seed_world(num_chargers=2)
    data = client.get("/api/ops/chargers/health").json()
    assert len(data) == 2


def test_health_ok_for_recently_seen():
    seed_world()
    data = client.get("/api/ops/chargers/health").json()
    # last_seen_at is 2 min ago → health = "ok"
    assert all(c["health"] == "ok" for c in data)


def test_health_warn_for_stale_charger():
    db = TestingSession()
    prop = Property(name="H", city="K", revenue_share_percent=30, is_active=True)
    db.add(prop); db.flush()
    c = Charger(property_id=prop.id, code="ST-01", name="Stale",
                status=ChargerStatus.AVAILABLE, power_kw=7.0,
                connector_type="GBT", adapter_type="simulator",
                last_seen_at=_now() - timedelta(minutes=20))
    db.add(c); db.commit(); db.close()
    data = client.get("/api/ops/chargers/health").json()
    assert data[0]["health"] == "warn"


def test_health_critical_for_faulted():
    db = TestingSession()
    prop = Property(name="H", city="K", revenue_share_percent=30, is_active=True)
    db.add(prop); db.flush()
    c = Charger(property_id=prop.id, code="FT-01", name="Faulted",
                status=ChargerStatus.FAULTED, power_kw=7.0,
                connector_type="GBT", adapter_type="simulator")
    db.add(c); db.commit(); db.close()
    data = client.get("/api/ops/chargers/health").json()
    assert data[0]["health"] == "critical"


def test_health_sorted_critical_first():
    db = TestingSession()
    prop = Property(name="H", city="K", revenue_share_percent=30, is_active=True)
    db.add(prop); db.flush()
    c_ok  = Charger(property_id=prop.id, code="ZZ-OK", status=ChargerStatus.AVAILABLE,
                    power_kw=7, connector_type="GBT", adapter_type="simulator",
                    last_seen_at=_now())
    c_bad = Charger(property_id=prop.id, code="AA-BAD", status=ChargerStatus.FAULTED,
                    power_kw=7, connector_type="GBT", adapter_type="simulator")
    db.add_all([c_ok, c_bad]); db.commit(); db.close()
    data = client.get("/api/ops/chargers/health").json()
    assert data[0]["health"] == "critical"
    assert data[0]["code"]   == "AA-BAD"


def test_health_shows_active_session_on_occupied():
    seed_world(num_chargers=2, occupied=True)
    data = client.get("/api/ops/chargers/health").json()
    occ = next(c for c in data if c["status"] == "occupied")
    assert occ["active_session_id"]  is not None
    assert occ["active_guest_phone"] == "+250788001001"
    assert occ["active_energy_kwh"]  == pytest.approx(1.5)


def test_health_includes_adapter_type():
    seed_world()
    data = client.get("/api/ops/chargers/health").json()
    assert data[0]["adapter_type"] == "simulator"


# ── /api/ops/sessions/active ──────────────────────────────────────────────

def test_active_sessions_empty():
    r = client.get("/api/ops/sessions/active")
    assert r.status_code == 200
    assert r.json() == []


def test_active_sessions_returns_live():
    seed_world(num_chargers=2, occupied=True)
    data = client.get("/api/ops/sessions/active").json()
    assert len(data) == 1
    s = data[0]
    assert s["guest_phone"]    == "+250788001001"
    assert s["charger_code"]   == "TH-01"
    assert s["property_name"]  == "TestHotel"
    assert s["energy_kwh"]     == pytest.approx(1.5)
    assert s["wallet_balance"] == 5000


def test_active_sessions_does_not_include_completed():
    _, cids = seed_world()
    seed_completed(cids[0])
    data = client.get("/api/ops/sessions/active").json()
    assert data == []


# ── /ops HTML route ───────────────────────────────────────────────────────

def test_ops_html_served():
    r = client.get("/ops")
    assert r.status_code == 200
    assert "text/html" in r.headers["content-type"]
    assert b"Fleet ops" in r.content
    assert b"enebula" in r.content.lower()
