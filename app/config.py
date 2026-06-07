"""
Enebula EV Charging Platform — Configuration
=============================================

Central settings for the whole platform. Values can be overridden by
environment variables (or a .env file) in a real deployment; the defaults
here are tuned for development.

All money is whole RWF (the Rwandan Franc has no minor unit).
"""

from pydantic_settings import BaseSettings, SettingsConfigDict


# Sentinel dev values that must NOT be used in production.
DEV_SECRET_KEY = "dev-only-change-me"


class Settings(BaseSettings):
    model_config = SettingsConfigDict(env_file=".env", extra="ignore")

    # --- General ---
    app_name: str = "Enebula Charging Platform"
    environment: str = "development"

    # In-process background workers: the metering loop (bills active sessions)
    # and the OCPP WebSocket server. These MUST run in exactly one process —
    # the metering loop would double-bill if duplicated, and the OCPP server
    # binds a single port. Run web workers with this set to false and exactly
    # one "primary" process with it true.
    enable_background_workers: bool = True

    # --- Database ---
    # SQLite for development — a single file, zero setup. Switch this one
    # line to a PostgreSQL URL for production; nothing else changes.
    database_url: str = "sqlite:///./enebula.db"

    # --- Money / billing ---
    currency: str = "RWF"
    min_deposit: int = 5000        # smallest wallet top-up allowed
    price_per_kwh: int = 350       # default charging price, RWF per kWh
    low_balance_stop: int = 100    # auto-stop a session at/below this balance

    # --- Payment provider selection ---
    # "simulator" for development, "intouchpay" once credentials are live.
    payment_provider: str = "simulator"

    # --- IntouchPay (filled in once the merchant account is approved) ---
    intouchpay_username: str = ""
    intouchpay_account_no: str = ""
    intouchpay_partner_password: str = ""
    intouchpay_base_url: str = "https://www.intouchpay.co.rw/api"
    intouchpay_callback_url: str = "http://localhost:8000/api/payments/callback"
    # Optional shared secret guarding the callback endpoint. When set, the
    # registered callback URL must carry ?key=<secret>; callbacks without it
    # are rejected. Leave empty in development.
    intouchpay_callback_secret: str = ""

    # --- Security ---
    # secret_key signs manager/admin auth tokens. MUST be overridden in
    # production (a known key means forgeable tokens).
    secret_key: str = DEV_SECRET_KEY

    # --- Ops admin account (fleet-wide console) ---
    # Set both in production to enable the ops console. If the password is
    # empty, ops admin login is disabled (no admin can sign in).
    ops_admin_email: str = "admin@enebula.local"
    ops_admin_password: str = ""        # empty => ops admin login disabled

    def is_production(self) -> bool:
        return self.environment.lower() not in ("development", "dev", "test")

    def check_production_safety(self) -> list[str]:
        """Return a list of fatal misconfigurations for a production boot.
        Empty list means safe to start."""
        problems: list[str] = []
        if self.is_production():
            if self.secret_key == DEV_SECRET_KEY:
                problems.append(
                    "SECRET_KEY is still the dev default — set a strong unique value.")
            if not self.ops_admin_password:
                problems.append(
                    "OPS_ADMIN_PASSWORD is empty — set it to enable the ops console.")
            if self.payment_provider == "intouchpay" and not self.intouchpay_partner_password:
                problems.append(
                    "payment_provider is 'intouchpay' but IntouchPay credentials are empty.")
        return problems


settings = Settings()
