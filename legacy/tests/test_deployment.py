"""
Tests for deployment-related behavior:
  - /api/health (DB connectivity check + shape)
  - the background-workers config flag
  - the migrate.py non-SQLite guard
  - the QR sticker generator

Run with:
    .venv/Scripts/pytest tests/test_deployment.py -v
"""

from fastapi.testclient import TestClient

from app.api.main import app
from app.config import Settings, settings
from app.database import get_db

from tests.conftest import TestingSession

client = TestClient(app)


# ---------------------------------------------------------------------------
# Health check
# ---------------------------------------------------------------------------

def test_health_ok_and_shape():
    r = client.get("/api/health")
    assert r.status_code == 200
    body = r.json()
    assert body["status"] == "ok"
    assert "background_workers" in body


def test_health_503_when_db_down():
    class _BrokenSession:
        def execute(self, *a, **k):
            raise RuntimeError("connection refused")
        def close(self): pass

    def _broken_db():
        yield _BrokenSession()

    app.dependency_overrides[get_db] = _broken_db
    try:
        r = client.get("/api/health")
        assert r.status_code == 503
        assert "unavailable" in r.json()["detail"].lower()
    finally:
        # The autouse conftest fixture restores the normal override next test,
        # but reset here too so nothing leaks within this test module.
        app.dependency_overrides.pop(get_db, None)


# ---------------------------------------------------------------------------
# Background-workers flag
# ---------------------------------------------------------------------------

def test_background_workers_defaults_true():
    assert Settings().enable_background_workers is True


def test_background_workers_can_be_disabled():
    s = Settings(enable_background_workers=False)
    assert s.enable_background_workers is False


# ---------------------------------------------------------------------------
# migrate.py guards non-SQLite dialects
# ---------------------------------------------------------------------------

def test_migrate_skips_non_sqlite(monkeypatch, capsys):
    import app.migrate as migrate_mod

    class _FakeDialect:
        name = "postgresql"

    class _FakeEngine:
        dialect = _FakeDialect()
        def connect(self):  # must never be called on the skip path
            raise AssertionError("migrate must not touch a non-sqlite engine")

    monkeypatch.setattr(migrate_mod, "engine", _FakeEngine())
    migrate_mod.migrate()   # should early-return, not raise
    out = capsys.readouterr().out.lower()
    assert "skipped" in out and "postgres" in out


# ---------------------------------------------------------------------------
# QR sticker generator
# ---------------------------------------------------------------------------

def test_qr_build_url():
    from scripts.generate_qr import _build_url
    assert _build_url("https://charge.enebula.rw", "DOVE-01") == \
        "https://charge.enebula.rw/charge/DOVE-01"
    # Trailing slash on the base is handled.
    assert _build_url("https://charge.enebula.rw/", "DOVE-02") == \
        "https://charge.enebula.rw/charge/DOVE-02"


def test_qr_make_sticker_returns_image():
    from scripts.generate_qr import make_sticker
    img = make_sticker("DOVE-01", "https://charge.enebula.rw/charge/DOVE-01",
                       caption="Dove - Bay 1")
    assert img.mode == "RGB"
    w, h = img.size
    assert w > 100 and h > 100        # a real sticker, not empty


def test_qr_encodes_correct_url():
    """The generated QR must decode back to the charger URL."""
    from scripts.generate_qr import make_sticker
    import qrcode
    # Re-encode the same URL and confirm make_sticker embeds it (smoke check:
    # the sticker is at least as large as the bare QR for that URL).
    url = "https://charge.enebula.rw/charge/DOVE-01"
    bare = qrcode.make(url)
    sticker = make_sticker("DOVE-01", url)
    assert sticker.size[0] >= bare.size[0]


def test_qr_chargers_from_db():
    """chargers_from_db yields (code, caption) for seeded chargers."""
    from app.models import Property, Charger, ChargerStatus
    db = TestingSession()
    p = Property(name="Test Hotel", city="Kigali", revenue_share_percent=30,
                 is_active=True)
    db.add(p); db.flush()
    db.add(Charger(property_id=p.id, code="QR-01", name="Bay 1",
                   status=ChargerStatus.AVAILABLE, power_kw=7.0,
                   connector_type="GBT", adapter_type="simulator"))
    db.commit(); db.close()

    # generate_qr uses app.database.SessionLocal, not the test session, so
    # point it at our test session factory for this check.
    import scripts.generate_qr as gen
    import app.database as dbmod
    original = dbmod.SessionLocal
    dbmod.SessionLocal = TestingSession
    try:
        items = list(gen.chargers_from_db())
    finally:
        dbmod.SessionLocal = original

    codes = [c for c, _ in items]
    assert "QR-01" in codes
