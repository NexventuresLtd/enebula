"""
Tests for the ops guest-wallet lookup + manual adjustment (pilot refund tool).

The conftest stubs _get_admin; the admin-required check is exercised explicitly
at the end.

Run with:
    .venv/Scripts/pytest tests/test_wallet_admin.py -v
"""

from fastapi.testclient import TestClient

from app.api.main import app, _get_admin
from app.models import Guest, WalletTransaction, TxnType
from app.services import wallet as wallet_service

from tests.conftest import TestingSession

client = TestClient(app)


def seed_guest(phone="+250788000001", balance=5000, name="Tester"):
    db = TestingSession()
    g = Guest(phone=phone, name=name, wallet_balance=balance)
    db.add(g); db.commit()
    db.close()
    return phone


def balance_of(phone):
    db = TestingSession()
    g = db.query(Guest).filter(Guest.phone == phone).first()
    bal = g.wallet_balance if g else None
    db.close()
    return bal


# ---------------------------------------------------------------------------
# Lookup
# ---------------------------------------------------------------------------

def test_lookup_existing_guest():
    seed_guest(balance=4500)
    r = client.get("/api/ops/guests/%2B250788000001")
    assert r.status_code == 200
    d = r.json()
    assert d["found"] is True
    assert d["balance"] == 4500
    assert d["currency"] == "RWF"


def test_lookup_unknown_guest_returns_found_false():
    r = client.get("/api/ops/guests/%2B250799999999")
    assert r.status_code == 200
    d = r.json()
    assert d["found"] is False
    assert d["balance"] == 0


def test_lookup_includes_recent_ledger():
    phone = seed_guest(balance=10000)
    # apply a couple of adjustments to populate the ledger
    client.post(f"/api/ops/guests/{phone}/adjust",
                json={"amount": -2000, "reason": "test refund part 1"})
    r = client.get(f"/api/ops/guests/{phone}")
    recent = r.json()["recent"]
    assert len(recent) >= 1
    assert recent[0]["type"] == "adjustment"
    assert recent[0]["amount"] == -2000
    assert recent[0]["balance_after"] == 8000
    assert "test refund" in recent[0]["note"]


# ---------------------------------------------------------------------------
# Adjustment
# ---------------------------------------------------------------------------

def test_adjust_negative_reduces_balance():
    phone = seed_guest(balance=5000)
    r = client.post(f"/api/ops/guests/{phone}/adjust",
                    json={"amount": -1500, "reason": "cash refund of leftover"})
    assert r.status_code == 200
    assert r.json()["balance"] == 3500
    assert balance_of(phone) == 3500


def test_adjust_zero_out_balance_for_refund():
    phone = seed_guest(balance=4500)
    r = client.post(f"/api/ops/guests/{phone}/adjust",
                    json={"amount": -4500, "reason": "full cash refund at checkout"})
    assert r.status_code == 200
    assert r.json()["balance"] == 0


def test_adjust_positive_adds_balance():
    phone = seed_guest(balance=1000)
    r = client.post(f"/api/ops/guests/{phone}/adjust",
                    json={"amount": 2000, "reason": "correct undercount"})
    assert r.status_code == 200
    assert r.json()["balance"] == 3000


def test_adjust_cannot_go_negative():
    phone = seed_guest(balance=1000)
    r = client.post(f"/api/ops/guests/{phone}/adjust",
                    json={"amount": -5000, "reason": "too much"})
    assert r.status_code == 400
    assert balance_of(phone) == 1000   # unchanged


def test_adjust_zero_amount_rejected():
    phone = seed_guest(balance=1000)
    r = client.post(f"/api/ops/guests/{phone}/adjust",
                    json={"amount": 0, "reason": "noop"})
    assert r.status_code in (400, 422)


def test_adjust_requires_reason():
    phone = seed_guest(balance=1000)
    r = client.post(f"/api/ops/guests/{phone}/adjust", json={"amount": -100})
    assert r.status_code == 422   # reason required


def test_adjust_unknown_guest():
    r = client.post("/api/ops/guests/%2B250700000000/adjust",
                    json={"amount": -100, "reason": "x"})
    assert r.status_code == 404


def test_adjust_recorded_as_adjustment_in_ledger():
    phone = seed_guest(balance=5000)
    client.post(f"/api/ops/guests/{phone}/adjust",
                json={"amount": -2500, "reason": "cash returned"})
    db = TestingSession()
    g = db.query(Guest).filter(Guest.phone == phone).first()
    txns = db.query(WalletTransaction).filter(
        WalletTransaction.guest_id == g.id).all()
    types = [t.type for t in txns]
    notes = [t.note for t in txns]
    db.close()
    assert TxnType.ADJUSTMENT in types
    assert any("cash returned" in (n or "") for n in notes)


def test_wallet_service_adjust_direct():
    """Unit-level: the wallet.adjust primitive keeps balance and ledger agreeing."""
    db = TestingSession()
    g = Guest(phone="+250788123123", name="X", wallet_balance=3000)
    db.add(g); db.flush()
    wallet_service.adjust(db, g, -1000, note="t")
    db.commit()
    assert g.wallet_balance == 2000
    last = (db.query(WalletTransaction)
            .filter(WalletTransaction.guest_id == g.id)
            .order_by(WalletTransaction.id.desc()).first())
    assert last.balance_after == 2000
    assert last.type == TxnType.ADJUSTMENT
    db.close()


# ---------------------------------------------------------------------------
# Auth (real guard)
# ---------------------------------------------------------------------------

def test_wallet_endpoints_require_admin():
    app.dependency_overrides.pop(_get_admin, None)
    seed_guest()
    r1 = client.get("/api/ops/guests/%2B250788000001")
    r2 = client.post("/api/ops/guests/%2B250788000001/adjust",
                     json={"amount": -100, "reason": "x"})
    assert r1.status_code == 401
    assert r2.status_code == 401
