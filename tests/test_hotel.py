"""
Tests for manager auth, property registration, and hotel dashboard API.

Run with:
    .venv/Scripts/pytest tests/test_hotel.py -v
"""

from fastapi.testclient import TestClient
from datetime import datetime, timezone, timedelta

from app.api.main import app, _hash_password
from app.models import (
    Charger, ChargerStatus, Guest, Manager, Property,
    Session, SessionState,
)

from tests.conftest import TestingSession

_charger_seq = 0  # unique charger codes across the run

client = TestClient(app)


# ── Seed helpers ──────────────────────────────────────────────────────────

def _now():
    return datetime.now(timezone.utc).replace(tzinfo=None)


def seed_property_and_manager(
    name="Test Hotel", share=30.0, buy=150, sell=350,
    host_fee=500, vat=18.0,
    email="mgr@test.rw", password="testpass1234",
):
    global _charger_seq
    _charger_seq += 1
    code = f"TH-{_charger_seq:02d}"

    db = TestingSession()
    prop = Property(
        name=name, city="Kigali",
        revenue_share_percent=share,
        energy_buy_price=buy, energy_sell_price=sell,
        host_fee_per_session=host_fee,
        vat_rate=vat, is_active=True,
    )
    db.add(prop); db.flush()
    mgr = Manager(
        property_id=prop.id, name="Tester", email=email,
        password_hash=_hash_password(password),
    )
    db.add(mgr); db.flush()
    c1 = Charger(property_id=prop.id, code=code, name="Bay 1",
                 status=ChargerStatus.AVAILABLE, power_kw=7.0,
                 connector_type="GBT", adapter_type="simulator")
    db.add(c1); db.commit()
    pid, mid, cid = prop.id, mgr.id, c1.id
    db.close()
    return pid, mid, cid


def seed_session(charger_id, property_id, cost=350, energy=1.0,
                 buy=150, host=500, vat=18.0,
                 mins_ago=30):
    db = TestingSession()
    guest = Guest(phone="+250788000001", wallet_balance=0)
    db.add(guest); db.flush()
    stopped = _now()
    started = stopped - timedelta(hours=1)
    s = Session(
        guest_id=guest.id, charger_id=charger_id,
        state=SessionState.COMPLETED, price_per_kwh=350,
        buy_price_per_kwh=buy, host_fee=host,
        vat_rate=vat, energy_kwh=energy, cost=cost,
        stop_reason="guest_request",
        started_at=started, stopped_at=stopped,
    )
    db.add(s); db.commit(); sid = s.id; db.close()
    return sid


def get_token(email="mgr@test.rw", password="testpass1234"):
    r = client.post("/api/auth/manager/login",
                    json={"email": email, "password": password})
    return r.json().get("token", "")


def auth(token):
    return {"Authorization": f"Bearer {token}"}


# ── Property registration ─────────────────────────────────────────────────

def test_create_property_success():
    r = client.post("/api/ops/properties", json={
        "name": "New Hotel", "city": "Musanze",
        "revenue_share_percent": 25.0,
        "energy_buy_price": 150, "energy_sell_price": 380,
        "host_fee_per_session": 300,
        "vat_rate": 18.0,
        "manager_name": "Alice", "manager_email": "alice@newhotel.rw",
        "manager_password": "securepass123",
    })
    assert r.status_code == 201
    d = r.json()
    assert d["property_name"] == "New Hotel"
    assert d["manager_email"] == "alice@newhotel.rw"
    assert "property_id" in d
    assert "manager_id"  in d


def test_create_property_duplicate_email():
    seed_property_and_manager(email="dup@test.rw")
    r = client.post("/api/ops/properties", json={
        "name": "Another Hotel",
        "energy_buy_price":150, "energy_sell_price":350,
        "manager_name":"Bob", "manager_email":"dup@test.rw",
        "manager_password":"password123",
    })
    assert r.status_code == 409


def test_create_property_short_password():
    r = client.post("/api/ops/properties", json={
        "name": "H", "energy_buy_price":150, "energy_sell_price":350,
        "manager_name":"B", "manager_email":"b@h.rw",
        "manager_password":"short",
    })
    assert r.status_code == 422


# ── Manager auth ──────────────────────────────────────────────────────────

def test_login_success():
    seed_property_and_manager()
    r = client.post("/api/auth/manager/login",
                    json={"email":"mgr@test.rw","password":"testpass1234"})
    assert r.status_code == 200
    d = r.json()
    assert "token" in d
    assert d["property_name"] == "Test Hotel"


def test_login_wrong_password():
    seed_property_and_manager()
    r = client.post("/api/auth/manager/login",
                    json={"email":"mgr@test.rw","password":"wrong"})
    assert r.status_code == 401


def test_login_unknown_email():
    r = client.post("/api/auth/manager/login",
                    json={"email":"nobody@test.rw","password":"pass1234"})
    assert r.status_code == 401


def test_me_returns_property():
    seed_property_and_manager()
    token = get_token()
    r = client.get("/api/auth/manager/me", headers=auth(token))
    assert r.status_code == 200
    assert r.json()["property_name"] == "Test Hotel"


def test_unauthenticated_request_rejected():
    r = client.get("/api/hotel/summary")
    assert r.status_code == 401


def test_bad_token_rejected():
    r = client.get("/api/hotel/summary",
                   headers={"Authorization": "Bearer invalid.token"})
    assert r.status_code == 401


# ── Hotel summary ─────────────────────────────────────────────────────────

def test_summary_empty():
    seed_property_and_manager()
    token = get_token()
    r = client.get("/api/hotel/summary", headers=auth(token))
    assert r.status_code == 200
    d = r.json()
    for p in ["today","week","month","year"]:
        assert d[p]["sessions"] == 0
        assert d[p]["total_owed"] == 0


def test_summary_billing_calculation():
    pid, mid, cid = seed_property_and_manager(
        share=30.0, buy=150, host_fee=500, vat=18.0)
    seed_session(cid, pid, cost=350, energy=1.0,
                 buy=150, host=500, vat=18.0)

    token = get_token()

    # Verify sessions endpoint sees the session before checking summary
    sr = client.get("/api/hotel/sessions", headers=auth(token))
    assert sr.status_code == 200
    sessions = sr.json()
    assert len(sessions) >= 1, \
        f"Expected at least 1 session from /hotel/sessions, got {sessions}"

    # Billing breakdown on the session itself
    s = sessions[0]
    assert s["utility_cost"]  == 177    # 1 kWh × 150 × 1.18
    assert s["host_fee"]      == 500    # combined host/parking fee
    assert s["revenue_share"] == 105    # 350 × 30%
    assert s["total_owed"]    == 177 + 500 + 105
    assert "parking_fee" not in s       # parking merged into host_fee

    # Summary must aggregate correctly
    r = client.get("/api/hotel/summary", headers=auth(token))
    d = r.json()["today"]
    assert d["sessions"]      == 1
    assert d["utility_cost"]  == 177
    assert d["host_fees"]     == 500
    assert d["revenue_share"] == 105
    assert d["total_owed"]    == 177 + 500 + 105
    assert "parking_fees" not in d


def test_summary_only_shows_own_property():
    """Manager A cannot see Manager B's sessions."""
    pid1, mid1, cid1 = seed_property_and_manager(
        name="Hotel A", email="a@test.rw")
    pid2, mid2, cid2 = seed_property_and_manager(
        name="Hotel B", email="b@test.rw")
    seed_session(cid2, pid2, cost=1000, energy=2.0)

    token_a = get_token(email="a@test.rw")
    r = client.get("/api/hotel/summary", headers=auth(token_a))
    assert r.json()["today"]["sessions"] == 0  # Hotel A has no sessions


def test_summary_four_periods_present():
    seed_property_and_manager()
    token = get_token()
    r = client.get("/api/hotel/summary", headers=auth(token))
    assert set(r.json().keys()) == {"today", "week", "month", "year"}


# ── Hotel chargers ────────────────────────────────────────────────────────

def test_chargers_scoped_to_property():
    pid1, _, _ = seed_property_and_manager(name="A", email="a@test.rw")
    pid2, _, _ = seed_property_and_manager(name="B", email="b@test.rw")
    token_a = get_token(email="a@test.rw")
    r = client.get("/api/hotel/chargers", headers=auth(token_a))
    # Only Hotel A's charger (TH-01 from first seed)
    assert all(c["code"].startswith("TH") for c in r.json())
    assert len(r.json()) == 1


def test_chargers_no_sell_price_exposed():
    seed_property_and_manager()
    token = get_token()
    r = client.get("/api/hotel/chargers", headers=auth(token))
    charger = r.json()[0]
    # sell price must NOT appear in the charger response
    assert "price_per_kwh" not in charger
    assert "sell_price" not in charger
    assert "energy_sell" not in str(charger)


# ── Hotel sessions ────────────────────────────────────────────────────────

def test_sessions_no_sell_price():
    pid, mid, cid = seed_property_and_manager()
    seed_session(cid, pid)
    token = get_token()
    r = client.get("/api/hotel/sessions", headers=auth(token))
    s = r.json()[0]
    assert "price_per_kwh" not in s
    assert "cost" not in s          # guest-facing cost hidden
    # billing fields present
    assert "utility_cost" in s
    assert "host_fee"      in s
    assert "total_owed"    in s


def test_sessions_billing_fields():
    pid, mid, cid = seed_property_and_manager(
        buy=150, host_fee=500, share=30.0, vat=18.0)
    seed_session(cid, pid, cost=350, energy=1.0,
                 buy=150, host=500, vat=18.0)
    token = get_token()
    s = client.get("/api/hotel/sessions", headers=auth(token)).json()[0]
    assert s["utility_cost"]  == 177
    assert s["host_fee"]      == 500
    assert s["revenue_share"] == 105
    assert s["total_owed"]    == 177 + 500 + 105


def test_sessions_scoped_to_property():
    pid1, _, cid1 = seed_property_and_manager(name="A", email="a@test.rw")
    pid2, _, cid2 = seed_property_and_manager(name="B", email="b@test.rw")
    seed_session(cid2, pid2)  # session belongs to B

    token_a = get_token(email="a@test.rw")
    r = client.get("/api/hotel/sessions", headers=auth(token_a))
    assert r.json() == []           # A sees nothing


# ── /hotel HTML route ─────────────────────────────────────────────────────

def test_hotel_html_served():
    r = client.get("/hotel")
    assert r.status_code == 200
    assert "text/html" in r.headers["content-type"]
    assert b"Partner dashboard" in r.content
