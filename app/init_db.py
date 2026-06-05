"""
Enebula EV Charging Platform — Database Initialisation & Seeding
=================================================================

Run this once to create all tables and seed the pilot data:

    python -m app.init_db

It is safe to run repeatedly — it will not duplicate seed data.
"""

from app.database import Base, engine, SessionLocal
from app.models import Property, Charger, ChargerStatus


def init_db():
    # Create every table defined on the models.
    Base.metadata.create_all(bind=engine)
    print("Tables created.")

    db = SessionLocal()
    try:
        # If a property already exists, assume seeding was done.
        if db.query(Property).first() is not None:
            print("Seed data already present — skipping.")
            return

        # --- Seed: Dove Hotel Kigali, the pilot property ---
        dove = Property(
            name="Dove Hotel Kigali",
            city="Kigali",
            contact_name="Dove Hotel Management",
            contact_phone="250788000000",
            revenue_share_percent=30.0,
            is_active=True,
        )
        db.add(dove)
        db.flush()  # assigns dove.id

        # --- Seed: the two 7 kW GB/T chargers at Dove ---
        db.add_all([
            Charger(
                property_id=dove.id,
                code="DOVE-01",
                name="Dove - Bay 1",
                connector_type="GBT",
                power_kw=7.0,
                status=ChargerStatus.AVAILABLE,
                adapter_type="simulator",
            ),
            Charger(
                property_id=dove.id,
                code="DOVE-02",
                name="Dove - Bay 2",
                connector_type="GBT",
                power_kw=7.0,
                status=ChargerStatus.AVAILABLE,
                adapter_type="simulator",
            ),
        ])

        db.commit()
        print("Seed data created: Dove Hotel Kigali + 2 chargers.")
    finally:
        db.close()


if __name__ == "__main__":
    init_db()
