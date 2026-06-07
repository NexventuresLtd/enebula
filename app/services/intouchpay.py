"""
Enebula EV Charging Platform — IntouchPay Provider
===================================================

The real mobile-money provider. Implements the PaymentProvider contract
(see payment_providers.py) against the IntouchPay HTTP gateway, which moves
MTN MoMo and Airtel Money in Rwanda.

Spec: "HTTP Interface to IntouchPay Payments Gateway" (official PDF).

FLOW
----
  request_collection()  -> POST /requestpayment/   (form-encoded)
        gateway replies "Pending" (responsecode 1000); the guest then
        approves on their phone with a PIN.
  Confirmation reaches us two ways, whichever comes first:
    1. the gateway POSTs our callback URL with the final status, OR
    2. we poll  check_status() -> POST /gettransactionstatus/  (JSON).

AUTH
----
  password = sha256(username + accountno + partnerpassword + timestamp)
  timestamp = current UTC time as "yyyymmddhhmmss".
  The same timestamp string is sent alongside the password so the gateway
  can recompute and verify it.

RESPONSE CODES (from the spec)
------------------------------
  "1000"  Pending
  "01"    Successful (payment)
  "2001"  Successful (deposit — not used here)
  others  failure, e.g. 1005 insufficient funds, 1002 not registered,
          0005 invalid password, 2400 duplicate transaction id, ...
"""

import hashlib
import logging
from datetime import datetime, timezone

import httpx

from app.config import settings
from app.services.payment_providers import (
    CollectionRequest, CollectionResult, CollectionState, PaymentProvider,
)

log = logging.getLogger(__name__)

# IntouchPay response codes -> our CollectionState.
_SUCCESS_CODES = {"01", "2001"}
_PENDING_CODES = {"1000"}

# A few common failure codes, mapped to friendly messages.
_FAILURE_MESSAGES = {
    "1002": "This number is not registered for mobile money.",
    "1005": "Insufficient funds.",
    "1100": "Number not supported on this mobile money network.",
    "1200": "Invalid number.",
    "2200": "Amount below the allowed minimum.",
    "2300": "Amount above the allowed maximum.",
    "2400": "Duplicate transaction.",
    "0005": "Invalid merchant password (check IntouchPay credentials).",
    "0008": "Failed to authenticate with IntouchPay.",
    "3100": "Transaction does not exist.",
}

# We pack the gateway's transaction id together with our request id into the
# single provider_reference string the platform stores, so check_status() has
# both values it needs. Format: "<requesttransactionid>|<transactionid>".
_REF_SEP = "|"


def pack_reference(request_txn_id: str, gateway_txn_id: str) -> str:
    return f"{request_txn_id}{_REF_SEP}{gateway_txn_id}"


def unpack_reference(provider_reference: str) -> tuple[str, str]:
    request_txn_id, _, gateway_txn_id = provider_reference.partition(_REF_SEP)
    return request_txn_id, gateway_txn_id


def classify_code(responsecode: str) -> CollectionState:
    """Map an IntouchPay responsecode to a CollectionState."""
    code = str(responsecode)
    if code in _SUCCESS_CODES:
        return CollectionState.SUCCESSFUL
    if code in _PENDING_CODES:
        return CollectionState.PENDING
    return CollectionState.FAILED


def message_for_code(responsecode: str, fallback: str = "") -> str:
    return _FAILURE_MESSAGES.get(str(responsecode), fallback)


class IntouchPayProvider(PaymentProvider):
    """Live MoMo/Airtel collections via the IntouchPay gateway."""

    def __init__(self, *, timeout: float = 30.0,
                 client: httpx.Client | None = None):
        self.username         = settings.intouchpay_username
        self.account_no       = settings.intouchpay_account_no
        self.partner_password = settings.intouchpay_partner_password
        self.base_url         = settings.intouchpay_base_url.rstrip("/")
        self.callback_url     = settings.intouchpay_callback_url
        self.timeout          = timeout
        # Injectable for tests; otherwise a client is created per request.
        self._client = client

        if not (self.username and self.account_no and self.partner_password):
            log.warning("[intouchpay] credentials are not fully configured — "
                        "collections will fail until they are set.")

    # -- auth helpers --------------------------------------------------------

    def _timestamp(self) -> str:
        return datetime.now(timezone.utc).strftime("%Y%m%d%H%M%S")

    def _password(self, timestamp: str) -> str:
        raw = f"{self.username}{self.account_no}{self.partner_password}{timestamp}"
        return hashlib.sha256(raw.encode("utf-8")).hexdigest()

    @staticmethod
    def _normalize_phone(phone: str) -> str:
        """IntouchPay wants the MSISDN without a leading '+', e.g. 250788...."""
        return phone.strip().lstrip("+").replace(" ", "")

    # -- HTTP ----------------------------------------------------------------

    def _post(self, path: str, *, data=None, json=None) -> dict:
        url = f"{self.base_url}{path}"
        if self._client is not None:
            resp = self._client.post(url, data=data, json=json,
                                     timeout=self.timeout)
        else:
            with httpx.Client(timeout=self.timeout) as client:
                resp = client.post(url, data=data, json=json)
        resp.raise_for_status()
        return resp.json()

    # -- PaymentProvider contract -------------------------------------------

    def request_collection(self, request: CollectionRequest) -> CollectionResult:
        if request.amount <= 0:
            return CollectionResult(state=CollectionState.FAILED,
                                    message="Amount must be positive.")
        if not (self.username and self.account_no and self.partner_password):
            return CollectionResult(
                state=CollectionState.FAILED,
                message="IntouchPay credentials are not configured.")

        timestamp = self._timestamp()
        payload = {
            "username":            self.username,
            "timestamp":           timestamp,
            "amount":              request.amount,
            "password":            self._password(timestamp),
            "mobilephone":         self._normalize_phone(request.phone),
            "requesttransactionid": request.internal_reference,
            "accountno":           self.account_no,
            "callbackurl":         self.callback_url,
        }

        try:
            # requestpayment is documented as an http-form post.
            body = self._post("/requestpayment/", data=payload)
        except httpx.HTTPError as exc:
            log.warning("[intouchpay] requestpayment HTTP error: %s", exc)
            return CollectionResult(
                state=CollectionState.FAILED,
                message="Could not reach the payment gateway. Please retry.")

        code = str(body.get("responsecode", ""))
        state = classify_code(code)
        gateway_txn = str(body.get("transactionid", ""))
        ref = pack_reference(request.internal_reference, gateway_txn)

        if state == CollectionState.FAILED:
            return CollectionResult(
                state=state, provider_reference=ref,
                message=message_for_code(code, body.get("message", "")
                                         or "Payment request was declined."))
        # PENDING (normal) or instantly SUCCESSFUL.
        return CollectionResult(
            state=state, provider_reference=ref,
            message=body.get("message", "Awaiting approval on your phone."))

    def check_status(self, provider_reference: str) -> CollectionResult:
        request_txn_id, gateway_txn_id = unpack_reference(provider_reference)
        if not request_txn_id:
            return CollectionResult(state=CollectionState.FAILED,
                                    provider_reference=provider_reference,
                                    message="Missing transaction reference.")

        timestamp = self._timestamp()
        payload = {
            "username":             self.username,
            "timestamp":            timestamp,
            "password":             self._password(timestamp),
            "requesttransactionid": request_txn_id,
            "transactionid":        gateway_txn_id,
        }

        try:
            # gettransactionstatus is documented with a JSON body.
            body = self._post("/gettransactionstatus/", json=payload)
        except httpx.HTTPError as exc:
            log.warning("[intouchpay] gettransactionstatus HTTP error: %s", exc)
            # Unknown — keep it PENDING so the platform can poll again later
            # rather than wrongly marking a paid top-up as failed.
            return CollectionResult(
                state=CollectionState.PENDING,
                provider_reference=provider_reference,
                message="Status check failed; will retry.")

        code = str(body.get("responsecode", ""))
        state = classify_code(code)
        return CollectionResult(
            state=state, provider_reference=provider_reference,
            message=body.get("message", "") or message_for_code(code))
