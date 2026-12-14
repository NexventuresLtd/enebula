"""
Shared test infrastructure.

All FastAPI-based test files (test_dashboard, test_pin, test_hotel, test_ops)
use this single shared in-memory engine so that `app.dependency_overrides[get_db]`
is set consistently for every test, regardless of import order.

test_ocpp_adapter.py is exempt — it doesn't use FastAPI TestClient.
"""

import sys
import os

# Ensure project root is on the path (needed when running from any directory).
sys.path.insert(0, os.path.dirname(os.path.dirname(__file__)))

import pytest
from sqlalchemy import create_engine
from sqlalchemy.orm import sessionmaker
from sqlalchemy.pool import StaticPool

from app.api.main import app, _get_admin
from app.database import Base, get_db
from app import models as _models  # noqa: F401 — registers ORM classes with Base.metadata

# ---------------------------------------------------------------------------
# Single shared in-memory engine for the whole test run.
# Each test gets fresh tables via the isolate_db fixture below.
# ---------------------------------------------------------------------------

engine = create_engine(
    "sqlite:///:memory:",
    connect_args={"check_same_thread": False},
    poolclass=StaticPool,
)
TestingSession = sessionmaker(bind=engine)


def _override_get_db():
    db = TestingSession()
    try:
        yield db
    finally:
        db.close()


def _stub_admin():
    """Pretend every request carries a valid ops-admin token. Data tests use
    this so they don't each have to log in; auth tests pop it to exercise the
    real `_get_admin` (see tests/test_security.py)."""
    return {"role": "admin", "test": True}


@pytest.fixture(autouse=True)
def isolate_db():
    """
    Before each test: point the FastAPI app at our shared engine, stub the
    ops-admin guard, and create all tables fresh.  After each test: drop
    everything so the next test starts clean.
    """
    app.dependency_overrides[get_db] = _override_get_db
    app.dependency_overrides[_get_admin] = _stub_admin
    Base.metadata.create_all(bind=engine)
    yield
    Base.metadata.drop_all(bind=engine)
    # Overrides are re-applied by the next test's fixture.
