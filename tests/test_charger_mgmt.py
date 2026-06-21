"""
Tests for ops charger management: create + edit (notably flipping
adapter_type simulator <-> ocpp for the hardware cutover).

The conftest stubs _get_admin, so these focus on behavior; auth is covered in
test_security.py.

Run with:
    .venv/Scripts/pytest tests/test_charger_mgmt.py -v
"""

from fastapi.testclient import TestClient

from app.api.main import app, _get_admin
from app.models import Property, Charger

from tests.conftest import TestingSession

client = TestClient(app)


def seed_property(name="Test Hotel"):
    db = TestingSession()
    p = Property(name=name, city="Kigali", revenue_share_percent=30,
                 is_active=True)
    db.add(p); db.commit()
    pid = p.id
    db.close()
    return pid


# ---------------------------------------------------------------------------
# Create
# ---------------------------------------------------------------------------

def test_create_charger_success():
    pid = seed_property()
    r = client.post("/api/ops/chargers", json={
        "property_id": pid, "code": "TH-01", "name": "Bay 1",
        "connector_type": "GBT", "power_kw": 7.0, "adapter_type": "simulator",
    })
    assert r.status_code == 201
    d = r.json()
    assert d["code"] == "TH-01"
    assert d["property_id"] == pid
    assert d["status"] == "available"
    assert d["adapter_type"] == "simulator"


def test_create_charger_defaults():
    pid = seed_property()
    r = client.post("/api/ops/chargers", json={"property_id": pid, "code": "TH-02"})
    assert r.status_code == 201
    d = r.json()
    assert d["connector_type"] == "GBT"
    assert d["power_kw"] == 7.0
    assert d["adapter_type"] == "simulator"


def test_create_charger_duplicate_code():
    pid = seed_property()
    client.post("/api/ops/chargers", json={"property_id": pid, "code": "DUP-1"})
    r = client.post("/api/ops/chargers", json={"property_id": pid, "code": "DUP-1"})
    assert r.status_code == 409


def test_create_charger_unknown_property():
    r = client.post("/api/ops/chargers", json={"property_id": 9999, "code": "X-1"})
    assert r.status_code == 404


def test_create_charger_invalid_adapter_type():
    pid = seed_property()
    r = client.post("/api/ops/chargers", json={
        "property_id": pid, "code": "BAD-1", "adapter_type": "nonsense"})
    assert r.status_code == 400
    assert "adapter_type" in r.json()["detail"]


def test_create_charger_rejects_nonpositive_power():
    pid = seed_property()
    r = client.post("/api/ops/chargers", json={
        "property_id": pid, "code": "P-1", "power_kw": 0})
    assert r.status_code == 422   # pydantic gt=0


def test_create_charger_persists():
    pid = seed_property()
    client.post("/api/ops/chargers", json={"property_id": pid, "code": "PERSIST-1"})
    db = TestingSession()
    c = db.query(Charger).filter(Charger.code == "PERSIST-1").first()
    exists = c is not None
    db.close()
    assert exists


# ---------------------------------------------------------------------------
# Update
# ---------------------------------------------------------------------------

def test_update_charger_flip_to_ocpp():
    """The hardware-cutover use case."""
    pid = seed_property()
    client.post("/api/ops/chargers", json={
        "property_id": pid, "code": "CUT-01", "adapter_type": "simulator"})
    r = client.patch("/api/ops/chargers/CUT-01", json={"adapter_type": "ocpp"})
    assert r.status_code == 200
    assert r.json()["adapter_type"] == "ocpp"

    # Verify persisted.
    db = TestingSession()
    c = db.query(Charger).filter(Charger.code == "CUT-01").first()
    at = c.adapter_type
    db.close()
    assert at == "ocpp"


def test_update_charger_fields():
    pid = seed_property()
    client.post("/api/ops/chargers", json={"property_id": pid, "code": "ED-01"})
    r = client.patch("/api/ops/chargers/ED-01", json={
        "name": "Renamed Bay", "power_kw": 22.0, "connector_type": "Type2"})
    assert r.status_code == 200
    d = r.json()
    assert d["name"] == "Renamed Bay"
    assert d["power_kw"] == 22.0
    assert d["connector_type"] == "Type2"


def test_update_charger_partial_leaves_others():
    pid = seed_property()
    client.post("/api/ops/chargers", json={
        "property_id": pid, "code": "PARTIAL-1", "name": "Keep",
        "power_kw": 7.0})
    client.patch("/api/ops/chargers/PARTIAL-1", json={"power_kw": 11.0})
    r = client.patch("/api/ops/chargers/PARTIAL-1", json={})  # no-op
    d = r.json()
    assert d["name"] == "Keep"        # unchanged
    assert d["power_kw"] == 11.0      # from the earlier patch


def test_update_charger_unknown_code():
    r = client.patch("/api/ops/chargers/NOPE", json={"adapter_type": "ocpp"})
    assert r.status_code == 404


def test_update_charger_invalid_adapter_type():
    pid = seed_property()
    client.post("/api/ops/chargers", json={"property_id": pid, "code": "IV-01"})
    r = client.patch("/api/ops/chargers/IV-01", json={"adapter_type": "bogus"})
    assert r.status_code == 400


# ---------------------------------------------------------------------------
# Auth (real guard, not the stub)
# ---------------------------------------------------------------------------

def test_charger_endpoints_require_admin():
    app.dependency_overrides.pop(_get_admin, None)   # use the real guard
    try:
        r1 = client.post("/api/ops/chargers", json={"property_id": 1, "code": "A-1"})
        r2 = client.patch("/api/ops/chargers/A-1", json={"adapter_type": "ocpp"})
        assert r1.status_code == 401
        assert r2.status_code == 401
    finally:
        pass  # conftest re-applies the stub next test
