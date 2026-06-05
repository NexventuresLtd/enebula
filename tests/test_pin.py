"""
Tests for wallet PIN endpoints.

Run with:
    .venv/Scripts/pytest tests/test_pin.py -v
"""

from fastapi.testclient import TestClient
from app.api.main import app
from app.models import Guest, Payment, PaymentChannel, PaymentStatus

from tests.conftest import TestingSession

client = TestClient(app)


# ---------------------------------------------------------------------------
# Helpers
# ---------------------------------------------------------------------------

def make_guest_with_payment(phone="+250788001001", balance=10000):
    """Create a guest + successful payment directly in the DB."""
    db = TestingSession()
    guest = Guest(phone=phone, name="Tester", wallet_balance=balance)
    db.add(guest)
    db.flush()
    payment = Payment(
        guest_id=guest.id,
        amount=balance,
        channel=PaymentChannel.MTN_MOMO,
        status=PaymentStatus.SUCCESSFUL,
        external_ref=f"ENB-TEST-{guest.id}",
    )
    db.add(payment)
    db.commit()
    pid = payment.id
    gid = guest.id
    db.close()
    return phone, pid, gid


# ---------------------------------------------------------------------------
# GET /api/wallet — has_pin field
# ---------------------------------------------------------------------------

def test_wallet_has_pin_false_for_new_guest():
    make_guest_with_payment()
    r = client.get("/api/wallet/%2B250788001001")
    assert r.status_code == 200
    assert r.json()["has_pin"] is False


def test_wallet_has_pin_true_after_pin_set():
    phone, pid, _ = make_guest_with_payment()
    client.post("/api/wallet/pin/set",
                json={"phone": phone, "pin": "1234", "payment_id": pid})
    r = client.get(f"/api/wallet/{phone}")
    assert r.json()["has_pin"] is True


def test_wallet_returns_has_pin_false_for_unknown_phone():
    r = client.get("/api/wallet/%2B250799999999")
    assert r.status_code == 200
    assert r.json()["has_pin"] is False


# ---------------------------------------------------------------------------
# POST /api/wallet/pin/set
# ---------------------------------------------------------------------------

def test_set_pin_success():
    phone, pid, _ = make_guest_with_payment()
    r = client.post("/api/wallet/pin/set",
                    json={"phone": phone, "pin": "4321", "payment_id": pid})
    assert r.status_code == 200
    data = r.json()
    assert data["has_pin"] is True
    assert data["balance"] == 10000


def test_set_pin_rejects_non_digit():
    phone, pid, _ = make_guest_with_payment()
    r = client.post("/api/wallet/pin/set",
                    json={"phone": phone, "pin": "12ab", "payment_id": pid})
    assert r.status_code == 422


def test_set_pin_rejects_wrong_length():
    phone, pid, _ = make_guest_with_payment()
    r = client.post("/api/wallet/pin/set",
                    json={"phone": phone, "pin": "123", "payment_id": pid})
    assert r.status_code == 422


def test_set_pin_requires_successful_payment():
    """PIN cannot be set without a valid completed payment."""
    phone, pid, _ = make_guest_with_payment()
    r = client.post("/api/wallet/pin/set",
                    json={"phone": phone, "pin": "1234", "payment_id": 99999})
    assert r.status_code == 403


def test_set_pin_unknown_guest():
    r = client.post("/api/wallet/pin/set",
                    json={"phone": "+250799999999", "pin": "1234",
                          "payment_id": 1})
    assert r.status_code == 404


def test_set_pin_can_reset_with_new_payment():
    """A second successful top-up lets the guest change their PIN."""
    phone, pid1, gid = make_guest_with_payment()
    # Set initial PIN.
    client.post("/api/wallet/pin/set",
                json={"phone": phone, "pin": "1111", "payment_id": pid1})

    # Add a second successful payment.
    db = TestingSession()
    p2 = Payment(
        guest_id=gid, amount=5000,
        channel=PaymentChannel.MTN_MOMO,
        status=PaymentStatus.SUCCESSFUL,
        external_ref="ENB-TEST-2",
    )
    db.add(p2)
    db.commit()
    pid2 = p2.id
    db.close()

    # Reset to new PIN.
    r = client.post("/api/wallet/pin/set",
                    json={"phone": phone, "pin": "9999", "payment_id": pid2})
    assert r.status_code == 200

    # Old PIN no longer works.
    r = client.post("/api/wallet/pin/verify",
                    json={"phone": phone, "pin": "1111"})
    assert r.status_code == 401

    # New PIN works.
    r = client.post("/api/wallet/pin/verify",
                    json={"phone": phone, "pin": "9999"})
    assert r.status_code == 200


# ---------------------------------------------------------------------------
# POST /api/wallet/pin/verify
# ---------------------------------------------------------------------------

def test_verify_pin_correct():
    phone, pid, _ = make_guest_with_payment()
    client.post("/api/wallet/pin/set",
                json={"phone": phone, "pin": "5678", "payment_id": pid})
    r = client.post("/api/wallet/pin/verify",
                    json={"phone": phone, "pin": "5678"})
    assert r.status_code == 200
    data = r.json()
    assert data["balance"] == 10000
    assert data["has_pin"] is True


def test_verify_pin_incorrect():
    phone, pid, _ = make_guest_with_payment()
    client.post("/api/wallet/pin/set",
                json={"phone": phone, "pin": "5678", "payment_id": pid})
    r = client.post("/api/wallet/pin/verify",
                    json={"phone": phone, "pin": "0000"})
    assert r.status_code == 401


def test_verify_pin_no_pin_set():
    make_guest_with_payment()
    r = client.post("/api/wallet/pin/verify",
                    json={"phone": "+250788001001", "pin": "1234"})
    assert r.status_code == 400


def test_verify_pin_unknown_guest():
    r = client.post("/api/wallet/pin/verify",
                    json={"phone": "+250799999999", "pin": "1234"})
    assert r.status_code == 404


# ---------------------------------------------------------------------------
# Lockout — 3 wrong attempts
# ---------------------------------------------------------------------------

def test_wrong_pin_shows_remaining_attempts():
    phone, pid, _ = make_guest_with_payment()
    client.post("/api/wallet/pin/set",
                json={"phone": phone, "pin": "1111", "payment_id": pid})

    r = client.post("/api/wallet/pin/verify",
                    json={"phone": phone, "pin": "0000"})
    assert r.status_code == 401
    assert "2 attempts left" in r.json()["detail"]

    r = client.post("/api/wallet/pin/verify",
                    json={"phone": phone, "pin": "0000"})
    assert r.status_code == 401
    assert "1 attempt left" in r.json()["detail"]


def test_locked_after_three_wrong_attempts():
    phone, pid, _ = make_guest_with_payment()
    client.post("/api/wallet/pin/set",
                json={"phone": phone, "pin": "2222", "payment_id": pid})

    for _ in range(3):
        client.post("/api/wallet/pin/verify",
                    json={"phone": phone, "pin": "0000"})

    # Now locked — even correct PIN is rejected
    r = client.post("/api/wallet/pin/verify",
                    json={"phone": phone, "pin": "2222"})
    assert r.status_code == 423


def test_get_wallet_reflects_locked_state():
    phone, pid, _ = make_guest_with_payment()
    client.post("/api/wallet/pin/set",
                json={"phone": phone, "pin": "3333", "payment_id": pid})
    for _ in range(3):
        client.post("/api/wallet/pin/verify",
                    json={"phone": phone, "pin": "0000"})

    r = client.get(f"/api/wallet/{phone}")
    assert r.json()["pin_locked"] is True


def test_set_pin_unlocks_after_lockout():
    phone, pid1, gid = make_guest_with_payment()
    client.post("/api/wallet/pin/set",
                json={"phone": phone, "pin": "4444", "payment_id": pid1})
    for _ in range(3):
        client.post("/api/wallet/pin/verify",
                    json={"phone": phone, "pin": "0000"})

    # Add a second payment to reset via top-up
    db = TestingSession()
    p2 = Payment(guest_id=gid, amount=5000,
                 channel=PaymentChannel.MTN_MOMO,
                 status=PaymentStatus.SUCCESSFUL,
                 external_ref="ENB-LOCK-RESET")
    db.add(p2); db.commit(); pid2 = p2.id; db.close()

    # set_pin resets lock
    r = client.post("/api/wallet/pin/set",
                    json={"phone": phone, "pin": "5555", "payment_id": pid2})
    assert r.status_code == 200
    assert r.json()["pin_locked"] is False

    # New PIN now works
    r = client.post("/api/wallet/pin/verify",
                    json={"phone": phone, "pin": "5555"})
    assert r.status_code == 200
