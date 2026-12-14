"""
Security tests: bcrypt hashing, wallet-PIN hashing, ops-admin auth, and the
production safety check.

These tests exercise the REAL `_get_admin` guard, so they pop the conftest
stub override at the top of each auth test.

Run with:
    .venv/Scripts/pytest tests/test_security.py -v
"""

from fastapi.testclient import TestClient

from app.api.main import app, _get_admin, _make_admin_token, _make_manager_token
from app.config import Settings, DEV_SECRET_KEY
from app.services import security
from app.models import Guest, Payment, PaymentChannel, PaymentStatus

from tests.conftest import TestingSession

client = TestClient(app)


def _real_admin_guard():
    """Remove the conftest stub so the genuine _get_admin runs."""
    app.dependency_overrides.pop(_get_admin, None)


# ---------------------------------------------------------------------------
# Hashing primitives
# ---------------------------------------------------------------------------

def test_bcrypt_roundtrip():
    h = security.hash_secret("correct horse")
    assert h.startswith("$2")
    assert security.verify_secret("correct horse", h)
    assert not security.verify_secret("wrong", h)


def test_hash_is_salted_unique():
    assert security.hash_secret("same") != security.hash_secret("same")


def test_verify_legacy_pbkdf2():
    import hashlib
    salt = "ab" * 16
    dk = hashlib.pbkdf2_hmac("sha256", b"pw", salt.encode(), 100_000).hex()
    legacy = f"{salt}${dk}"
    assert security.verify_secret("pw", legacy)
    assert not security.verify_secret("nope", legacy)
    assert security.needs_rehash(legacy)


def test_verify_legacy_plaintext_pin():
    assert security.verify_secret("1234", "1234")
    assert not security.verify_secret("0000", "1234")
    assert security.needs_rehash("1234")


def test_bcrypt_not_rehashed():
    assert not security.needs_rehash(security.hash_secret("x"))


def test_long_password_not_truncated():
    # bcrypt's 72-byte limit would otherwise make these collide.
    a = "A" * 100
    b = "A" * 100 + "different-tail"
    h = security.hash_secret(a)
    assert security.verify_secret(a, h)
    assert not security.verify_secret(b, h)


# ---------------------------------------------------------------------------
# Wallet PIN is stored hashed
# ---------------------------------------------------------------------------

def _guest_with_payment(phone="+250788123456"):
    db = TestingSession()
    g = Guest(phone=phone, name="T", wallet_balance=10000)
    db.add(g); db.flush()
    p = Payment(guest_id=g.id, amount=10000, channel=PaymentChannel.MTN_MOMO,
                status=PaymentStatus.SUCCESSFUL, external_ref=f"REF-{g.id}")
    db.add(p); db.commit()
    pid, phone_ = p.id, g.phone
    db.close()
    return phone_, pid


def test_pin_stored_as_hash_not_plaintext():
    phone, pid = _guest_with_payment()
    client.post("/api/wallet/pin/set",
                json={"phone": phone, "pin": "1357", "payment_id": pid})
    db = TestingSession()
    g = db.query(Guest).filter(Guest.phone == phone).first()
    stored = g.wallet_pin
    db.close()
    assert stored != "1357"          # not plaintext
    assert stored.startswith("$2")   # bcrypt
    assert security.verify_secret("1357", stored)


def test_pin_verify_still_works_with_hash():
    phone, pid = _guest_with_payment()
    client.post("/api/wallet/pin/set",
                json={"phone": phone, "pin": "2468", "payment_id": pid})
    ok = client.post("/api/wallet/pin/verify",
                     json={"phone": phone, "pin": "2468"})
    bad = client.post("/api/wallet/pin/verify",
                      json={"phone": phone, "pin": "0000"})
    assert ok.status_code == 200
    assert bad.status_code == 401


def test_legacy_plaintext_pin_upgraded_on_verify():
    """A pre-existing plaintext PIN still verifies, and is upgraded to bcrypt."""
    phone, pid = _guest_with_payment(phone="+250788000777")
    # Simulate a legacy row: plaintext PIN written directly.
    db = TestingSession()
    g = db.query(Guest).filter(Guest.phone == phone).first()
    g.wallet_pin = "4321"
    db.commit(); db.close()

    r = client.post("/api/wallet/pin/verify",
                    json={"phone": phone, "pin": "4321"})
    assert r.status_code == 200

    db = TestingSession()
    g = db.query(Guest).filter(Guest.phone == phone).first()
    upgraded = g.wallet_pin
    db.close()
    assert upgraded.startswith("$2")   # now bcrypt


# ---------------------------------------------------------------------------
# Ops-admin auth on protected endpoints
# ---------------------------------------------------------------------------

OPS_ENDPOINTS = [
    ("GET",  "/api/ops/fleet"),
    ("GET",  "/api/ops/chargers/health"),
    ("GET",  "/api/ops/sessions/active"),
    ("GET",  "/api/dashboard/summary"),
    ("GET",  "/api/dashboard/chargers"),
    ("GET",  "/api/dashboard/sessions"),
]


def test_ops_endpoints_reject_unauthenticated():
    _real_admin_guard()
    for method, path in OPS_ENDPOINTS:
        r = client.request(method, path)
        assert r.status_code == 401, f"{path} should require auth, got {r.status_code}"


def test_create_property_rejects_unauthenticated():
    _real_admin_guard()
    r = client.post("/api/ops/properties", json={
        "name": "X", "energy_buy_price": 150, "energy_sell_price": 350,
        "manager_name": "M", "manager_email": "m@x.rw",
        "manager_password": "password123",
    })
    assert r.status_code == 401


def test_ops_endpoints_reject_manager_token():
    """A property-manager token must not unlock fleet-wide endpoints."""
    _real_admin_guard()
    mgr_token = _make_manager_token(manager_id=1, property_id=1)
    r = client.get("/api/ops/fleet",
                   headers={"Authorization": f"Bearer {mgr_token}"})
    assert r.status_code == 403


def test_ops_endpoints_accept_admin_token():
    _real_admin_guard()
    admin_token = _make_admin_token()
    r = client.get("/api/ops/fleet",
                   headers={"Authorization": f"Bearer {admin_token}"})
    assert r.status_code == 200


# ---------------------------------------------------------------------------
# Admin login
# ---------------------------------------------------------------------------

def test_admin_login_disabled_without_password(monkeypatch):
    _real_admin_guard()
    from app.config import settings
    monkeypatch.setattr(settings, "ops_admin_password", "")
    r = client.post("/api/auth/admin/login",
                    json={"email": "admin@enebula.local", "password": "x"})
    assert r.status_code == 403


def test_admin_login_success_and_token_works(monkeypatch):
    _real_admin_guard()
    from app.config import settings
    monkeypatch.setattr(settings, "ops_admin_email", "ops@test.rw")
    monkeypatch.setattr(settings, "ops_admin_password", "s3cret-admin-pw")

    r = client.post("/api/auth/admin/login",
                    json={"email": "ops@test.rw", "password": "s3cret-admin-pw"})
    assert r.status_code == 200
    token = r.json()["token"]
    assert token

    # The issued token unlocks a protected endpoint.
    r2 = client.get("/api/ops/fleet",
                    headers={"Authorization": f"Bearer {token}"})
    assert r2.status_code == 200


def test_admin_login_wrong_password(monkeypatch):
    _real_admin_guard()
    from app.config import settings
    monkeypatch.setattr(settings, "ops_admin_email", "ops@test.rw")
    monkeypatch.setattr(settings, "ops_admin_password", "right")
    r = client.post("/api/auth/admin/login",
                    json={"email": "ops@test.rw", "password": "wrong"})
    assert r.status_code == 401


# ---------------------------------------------------------------------------
# Production safety check
# ---------------------------------------------------------------------------

def test_dev_config_is_safe():
    s = Settings(environment="development")
    assert s.check_production_safety() == []


def test_production_rejects_dev_secret():
    s = Settings(environment="production", secret_key=DEV_SECRET_KEY,
                 ops_admin_password="set")
    problems = s.check_production_safety()
    assert any("SECRET_KEY" in p for p in problems)


def test_production_requires_admin_password():
    s = Settings(environment="production", secret_key="a-real-secret",
                 ops_admin_password="")
    problems = s.check_production_safety()
    assert any("OPS_ADMIN_PASSWORD" in p for p in problems)


def test_production_with_everything_set_is_safe():
    s = Settings(environment="production", secret_key="a-real-secret",
                 ops_admin_password="a-real-pw")
    assert s.check_production_safety() == []
