"""
Enebula EV Charging Platform — Database Connection
===================================================

Sets up the SQLAlchemy engine, the session factory, and the declarative
Base that every model inherits from.
"""

from sqlalchemy import create_engine
from sqlalchemy.orm import declarative_base, sessionmaker

from app.config import settings

# The declarative base — every ORM model inherits from this.
Base = declarative_base()

# The engine. check_same_thread is a SQLite-only quirk, harmless in dev.
_connect_args = {}
if settings.database_url.startswith("sqlite"):
    _connect_args = {"check_same_thread": False}

engine = create_engine(settings.database_url, connect_args=_connect_args)

# The session factory. Each request/operation gets its own DB session.
SessionLocal = sessionmaker(autocommit=False, autoflush=False, bind=engine)


def get_db():
    """
    FastAPI dependency: yields a database session and always closes it,
    even if the request raises an error.
    """
    db = SessionLocal()
    try:
        yield db
    finally:
        db.close()
