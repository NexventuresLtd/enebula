"""
Tests for the IntouchPay payment provider and the async callback endpoint.

The provider's HTTP calls are mocked with an injected fake client, so these
tests verify our request building, response classification, reference packing,
and exactly-once callback crediting WITHOUT hitting the real gateway.

(Real end-to-end verification against the IntouchPay sandbox is a separate
manual step — see issue #1.)

Run with:
    .venv/Scripts/pytest tests/test_intouchpay.py -v
"""

import hashlib

import pytest
from fastapi.testclient import TestClient

from app.api.main import app
from app.config import settings
from app.models import (
    Guest, Payment, PaymentChannel, PaymentStatus, WalletTransaction,
)
from app.services import payment as payment_service
from app.services import intouchpay as ip
from app.services.intouchpay import (
    IntouchPayProvider, classify_code, message_for_code,
    pack_reference, unpack_reference,
)
from app.services.payment_providers import CollectionRequest, CollectionState

from tests.conftest import TestingSession

client = TestClient(app)


# ---------------------------------------------------------------------------
# Fake httpx client
# ---------------------------------------------------------------------------

class _FakeResponse:
    def __init__(self, json_body, status=200):
        self._json = json_body
        self.status_code = status

    def json(self):
        return self._json

    def raise_for_status(self):
        if self.status_code >= 400:
            import httpx
            raise httpx.HTTPStatusError("error", request=None, response=None)


class _FakeClient:
    """Records the last POST and returns a queued response (or raises)."""
    def __init__(self, response=None, raises=None):
        self.response = response
        self.raises = raises
        self.calls = []

    def post(self, url, data=None, json=None, timeout=None):
        self.calls.append({"url": url, "data": data, "json": json})
        if self.raises:
            raise self.raises
        return self.response


@pytest.fixture
def creds(monkeypatch):
    """Configure IntouchPay credentials for the provider under test."""
    monkeypatch.setattr(settings, "intouchpay_username", "bob")
    monkeypatch.setattr(settings, "intouchpay_account_no", "250160000011")
    monkeypatch.setattr(settings, "intouchpay_partner_password", "secretpw")
    monkeypatch.setattr(settings, "intouchpay_base_url",
                        "https://www.intouchpay.co.rw/api")
    monkeypatch.setattr(settings, "intouchpay_callback_url",
                        "https://enebula.rw/api/payments/callback")


# ---------------------------------------------------------------------------
# Pure helpers
# ---------------------------------------------------------------------------

def test_classify_code():
    assert classify_code("01")   == CollectionState.SUCCESSFUL
    assert classify_code("2001") == CollectionState.SUCCESSFUL
    assert classify_code("1000") == CollectionState.PENDING
    assert classify_code("1005") == CollectionState.FAILED
    assert classify_code("")     == CollectionState.FAILED


def test_message_for_code():
    assert "Insufficient" in message_for_code("1005")
    assert message_for_code("9999", "fallback") == "fallback"


def test_reference_pack_unpack():
    ref = pack_reference("ENB-123", "6004994884")
    assert unpack_reference(ref) == ("ENB-123", "6004994884")
    # Robust to a missing gateway id.
    assert unpack_reference("ENB-123") == ("ENB-123", "")


def test_password_matches_spec(creds):
    p = IntouchPayProvider()
    ts = "20161231115242"
    expected = hashlib.sha256(
        ("bob" + "250160000011" + "secretpw" + ts).encode()).hexdigest()
    assert p._password(ts) == expected


def test_timestamp_format(creds):
    p = IntouchPayProvider()
    ts = p._timestamp()
    assert len(ts) == 14 and ts.isdigit()   # yyyymmddhhmmss


def test_phone_normalized(creds):
    p = IntouchPayProvider()
    assert p._normalize_phone("+250788123456") == "250788123456"
    assert p._normalize_phone(" 250788123456 ") == "250788123456"


# ---------------------------------------------------------------------------
# request_collection
# ---------------------------------------------------------------------------

def test_request_collection_pending(creds):
    fake = _FakeClient(_FakeResponse({
        "status": "Pending", "success": True, "responsecode": "1000",
        "transactionid": 1425, "requesttransactionid": "ENB-1",
        "message": "Transaction Pending",
    }))
    p = IntouchPayProvider(client=fake)
    res = p.request_collection(CollectionRequest(
        amount=10000, phone="+250788123456", internal_reference="ENB-1"))

    assert res.state == CollectionState.PENDING
    assert res.provider_reference == "ENB-1|1425"
    # The request was form-encoded with the right fields.
    sent = fake.calls[0]["data"]
    assert sent["username"] == "bob"
    assert sent["mobilephone"] == "250788123456"
    assert sent["requesttransactionid"] == "ENB-1"
    assert sent["amount"] == 10000
    assert sent["callbackurl"].endswith("/api/payments/callback")
    assert len(sent["password"]) == 64   # sha256 hexdigest


def test_request_collection_instant_success(creds):
    fake = _FakeClient(_FakeResponse({
        "responsecode": "01", "success": True, "transactionid": 99,
    }))
    p = IntouchPayProvider(client=fake)
    res = p.request_collection(CollectionRequest(
        amount=5000, phone="250788000000", internal_reference="ENB-2"))
    assert res.state == CollectionState.SUCCESSFUL
    assert res.provider_reference == "ENB-2|99"


def test_request_collection_declined(creds):
    fake = _FakeClient(_FakeResponse({
        "responsecode": "1005", "success": False, "transactionid": 0,
    }))
    p = IntouchPayProvider(client=fake)
    res = p.request_collection(CollectionRequest(
        amount=5000, phone="250788000000", internal_reference="ENB-3"))
    assert res.state == CollectionState.FAILED
    assert "Insufficient" in res.message


def test_request_collection_network_error(creds):
    import httpx
    fake = _FakeClient(raises=httpx.ConnectError("boom"))
    p = IntouchPayProvider(client=fake)
    res = p.request_collection(CollectionRequest(
        amount=5000, phone="250788000000", internal_reference="ENB-4"))
    assert res.state == CollectionState.FAILED
    assert "gateway" in res.message.lower()


def test_request_collection_no_credentials(monkeypatch):
    monkeypatch.setattr(settings, "intouchpay_username", "")
    monkeypatch.setattr(settings, "intouchpay_account_no", "")
    monkeypatch.setattr(settings, "intouchpay_partner_password", "")
    p = IntouchPayProvider()
    res = p.request_collection(CollectionRequest(
        amount=5000, phone="250788000000", internal_reference="ENB-5"))
    assert res.state == CollectionState.FAILED
    assert "credential" in res.message.lower()


# ---------------------------------------------------------------------------
# check_status
# ---------------------------------------------------------------------------

def test_check_status_successful(creds):
    fake = _FakeClient(_FakeResponse({
        "success": True, "responsecode": "01", "status": "Successfull",
        "message": "Successful",
    }))
    p = IntouchPayProvider(client=fake)
    res = p.check_status("ENB-1|1425")
    assert res.state == CollectionState.SUCCESSFUL
    # Status check is sent as JSON with both ids.
    sent = fake.calls[0]["json"]
    assert sent["requesttransactionid"] == "ENB-1"
    assert sent["transactionid"] == "1425"


def test_check_status_pending(creds):
    fake = _FakeClient(_FakeResponse({
        "success": True, "responsecode": "1000", "status": "Pending",
    }))
    p = IntouchPayProvider(client=fake)
    assert p.check_status("ENB-1|1425").state == CollectionState.PENDING


def test_check_status_network_error_stays_pending(creds):
    import httpx
    fake = _FakeClient(raises=httpx.ConnectError("boom"))
    p = IntouchPayProvider(client=fake)
    # A failed status check must NOT mark a possibly-paid top-up as failed.
    assert p.check_status("ENB-1|1425").state == CollectionState.PENDING


# ---------------------------------------------------------------------------
# Callback endpoint  (POST /api/payments/callback)
# ---------------------------------------------------------------------------

def _seed_pending_payment(phone="+250788111222", amount=10000,
                          ref="ENB-CB-1"):
    db = TestingSession()
    g = Guest(phone=phone, name="T", wallet_balance=0)
    db.add(g); db.flush()
    p = Payment(guest_id=g.id, amount=amount, channel=PaymentChannel.MTN_MOMO,
                status=PaymentStatus.PENDING, external_ref=ref)
    db.add(p); db.commit()
    db.close()
    return ref


def _balance(phone):
    db = TestingSession()
    g = db.query(Guest).filter(Guest.phone == phone).first()
    bal = g.wallet_balance if g else None
    db.close()
    return bal


def test_callback_success_credits_wallet():
    _seed_pending_payment(phone="+250788111222", amount=10000, ref="ENB-CB-1")
    r = client.post("/api/payments/callback", json={"jsonpayload": {
        "requesttransactionid": "ENB-CB-1",
        "transactionid": "6004994884",
        "responsecode": "01",
        "status": "Successfull",
    }})
    assert r.status_code == 200
    assert r.json()["success"] is True
    assert _balance("+250788111222") == 10000


def test_callback_is_idempotent():
    _seed_pending_payment(phone="+250788333444", amount=8000, ref="ENB-CB-2")
    body = {"jsonpayload": {"requesttransactionid": "ENB-CB-2",
                            "transactionid": "x", "responsecode": "01",
                            "status": "Successfull"}}
    client.post("/api/payments/callback", json=body)
    client.post("/api/payments/callback", json=body)   # duplicate delivery
    client.post("/api/payments/callback", json=body)
    # Credited exactly once.
    assert _balance("+250788333444") == 8000


def test_callback_failure_marks_failed_no_credit():
    _seed_pending_payment(phone="+250788555666", amount=5000, ref="ENB-CB-3")
    r = client.post("/api/payments/callback", json={"jsonpayload": {
        "requesttransactionid": "ENB-CB-3", "transactionid": "x",
        "responsecode": "1005", "status": "Failed",
    }})
    assert r.status_code == 200
    assert _balance("+250788555666") == 0
    db = TestingSession()
    pmt = db.query(Payment).filter(Payment.external_ref == "ENB-CB-3").first()
    status = pmt.status
    db.close()
    assert status == PaymentStatus.FAILED


def test_callback_unknown_ref_still_200():
    r = client.post("/api/payments/callback", json={"jsonpayload": {
        "requesttransactionid": "NOPE", "responsecode": "01",
    }})
    assert r.status_code == 200   # don't make the gateway retry forever


def test_callback_missing_ref_400():
    r = client.post("/api/payments/callback", json={"jsonpayload": {
        "responsecode": "01",
    }})
    assert r.status_code == 400


def test_callback_secret_guard(monkeypatch):
    monkeypatch.setattr(settings, "intouchpay_callback_secret", "s3cr3t")
    _seed_pending_payment(phone="+250788777888", amount=6000, ref="ENB-CB-4")

    # Without the key -> rejected, no credit.
    r = client.post("/api/payments/callback", json={"jsonpayload": {
        "requesttransactionid": "ENB-CB-4", "responsecode": "01"}})
    assert r.status_code == 403
    assert _balance("+250788777888") == 0

    # With the key -> accepted, credited.
    r = client.post("/api/payments/callback?key=s3cr3t", json={"jsonpayload": {
        "requesttransactionid": "ENB-CB-4", "responsecode": "01"}})
    assert r.status_code == 200
    assert _balance("+250788777888") == 6000


# ---------------------------------------------------------------------------
# apply_callback exactly-once at the service layer
# ---------------------------------------------------------------------------

def test_apply_callback_unknown_ref_returns_none():
    db = TestingSession()
    assert payment_service.apply_callback(db, "MISSING", succeeded=True) is None
    db.close()


def test_apply_callback_credits_once_then_guards():
    _seed_pending_payment(phone="+250788999000", amount=7000, ref="ENB-CB-5")
    db = TestingSession()
    payment_service.apply_callback(db, "ENB-CB-5", succeeded=True)
    db.close()
    # Second call (e.g. callback after a poll already settled it) is a no-op.
    db = TestingSession()
    payment_service.apply_callback(db, "ENB-CB-5", succeeded=True)
    db.close()
    assert _balance("+250788999000") == 7000
    # One DEPOSIT ledger row only.
    db = TestingSession()
    g = db.query(Guest).filter(Guest.phone == "+250788999000").first()
    n = db.query(WalletTransaction).filter(
        WalletTransaction.guest_id == g.id).count()
    db.close()
    assert n == 1
