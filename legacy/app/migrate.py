"""
Enebula EV Charging Platform — Database Migrations
===================================================

Brings an EXISTING SQLite development database up to date with columns added
since it was created. Safe to re-run — it skips columns that already exist.

    python -m app.migrate

NOT for PostgreSQL: a production Postgres database should be created fresh with
`python -m app.init_db`, which builds every table from the current models via
Base.metadata.create_all (dialect-agnostic). The statements below use
SQLite-specific DDL, so this script no-ops on any other dialect.
"""

from sqlalchemy import inspect, text

from app.database import engine


def migrate():
    if engine.dialect.name != "sqlite":
        print(f"Migration skipped: dialect is '{engine.dialect.name}', not "
              "sqlite. Create the database fresh with `python -m app.init_db`.")
        return

    def has_column(table: str, column: str) -> bool:
        # Re-inspect live each call: a cached inspector goes stale after DDL,
        # which would let an ADD and a later DROP of the same column conflict.
        return any(c["name"] == column
                   for c in inspect(engine).get_columns(table))

    def has_table(table: str) -> bool:
        return table in inspect(engine).get_table_names()

    changed = False

    with engine.connect() as conn:
        # ── guests ───────────────────────────────────────────────────
        if not has_column("guests", "wallet_pin"):
            conn.execute(text("ALTER TABLE guests ADD COLUMN wallet_pin VARCHAR(4)"))
            conn.commit(); print("Migration: added guests.wallet_pin"); changed = True

        if not has_column("guests", "pin_attempts"):
            conn.execute(text(
                "ALTER TABLE guests ADD COLUMN pin_attempts INTEGER NOT NULL DEFAULT 0"))
            conn.commit(); print("Migration: added guests.pin_attempts"); changed = True

        if not has_column("guests", "pin_locked"):
            conn.execute(text(
                "ALTER TABLE guests ADD COLUMN pin_locked BOOLEAN NOT NULL DEFAULT 0"))
            conn.commit(); print("Migration: added guests.pin_locked"); changed = True

        # ── properties ───────────────────────────────────────────────
        for col, defn in [
            ("energy_buy_price",        "INTEGER NOT NULL DEFAULT 150"),
            ("energy_sell_price",       "INTEGER NOT NULL DEFAULT 350"),
            ("host_fee_per_session",    "INTEGER NOT NULL DEFAULT 0"),
            ("vat_rate",                "REAL    NOT NULL DEFAULT 18.0"),
        ]:
            if not has_column("properties", col):
                conn.execute(text(f"ALTER TABLE properties ADD COLUMN {col} {defn}"))
                conn.commit(); print(f"Migration: added properties.{col}"); changed = True

        # ── sessions ─────────────────────────────────────────────────
        for col, defn in [
            ("buy_price_per_kwh", "INTEGER DEFAULT 0"),
            ("host_fee",          "INTEGER NOT NULL DEFAULT 0"),
            ("vat_rate",          "REAL    NOT NULL DEFAULT 18.0"),
        ]:
            if not has_column("sessions", col):
                conn.execute(text(f"ALTER TABLE sessions ADD COLUMN {col} {defn}"))
                conn.commit(); print(f"Migration: added sessions.{col}"); changed = True

        # ── drop the old parking columns: host_fee now covers both
        # hosting and parking. (Only fires on DBs created before the merge.)
        if has_column("properties", "parking_fee_per_session"):
            conn.execute(text(
                "ALTER TABLE properties DROP COLUMN parking_fee_per_session"))
            conn.commit()
            print("Migration: dropped properties.parking_fee_per_session")
            changed = True

        if has_column("sessions", "parking_fee"):
            conn.execute(text("ALTER TABLE sessions DROP COLUMN parking_fee"))
            conn.commit()
            print("Migration: dropped sessions.parking_fee")
            changed = True

        # ── managers (new table) ──────────────────────────────────────
        if not has_table("managers"):
            conn.execute(text("""
                CREATE TABLE managers (
                    id            INTEGER PRIMARY KEY AUTOINCREMENT,
                    property_id   INTEGER NOT NULL REFERENCES properties(id),
                    name          VARCHAR(200),
                    email         VARCHAR(200) NOT NULL UNIQUE,
                    password_hash VARCHAR(300) NOT NULL,
                    created_at    DATETIME NOT NULL DEFAULT (datetime('now'))
                )
            """))
            conn.execute(text(
                "CREATE INDEX ix_managers_email ON managers (email)"))
            conn.commit(); print("Migration: created managers table"); changed = True

    if not changed:
        print("Database already up to date.")


if __name__ == "__main__":
    migrate()
