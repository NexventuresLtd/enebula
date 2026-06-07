"""
Enebula EV Charging Platform — Configuration
=============================================

Central settings for the whole platform. Values can be overridden by
environment variables (or a .env file) in a real deployment; the defaults
here are tuned for development.

All money is whole RWF (the Rwandan Franc has no minor unit).
"""

from pydantic_settings import BaseSettings, SettingsConfigDict


class Settings(BaseSettings):
    model_config = SettingsConfigDict(env_file=".env", extra="ignore")

    # --- General ---
    app_name: str = "Enebula Charging Platform"
    environment: str = "development"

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
    secret_key: str = "dev-only-change-me"


settings = Settings()
