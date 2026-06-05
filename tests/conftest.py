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

from app.api.main import app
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


@pytest.fixture(autouse=True)
def isolate_db():
    """
    Before each test: point the FastAPI app at our shared engine and create
    all tables fresh.  After each test: drop everything so the next test
    starts clean.
    """
    app.dependency_overrides[get_db] = _override_get_db
    Base.metadata.create_all(bind=engine)
    yield
    Base.metadata.drop_all(bind=engine)
    # Leave override in place — next test's fixture will re-apply it.
