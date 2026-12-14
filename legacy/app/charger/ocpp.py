"""
Enebula EV Charging Platform — OCPP 1.6J Charger Adapter
=========================================================

Implements the ChargerAdapter contract for any OCPP 1.6J charge point —
whether a manufacturer's add-on WiFi module (primary path for Dove Hotel,
see docs/MANUFACTURER_INTEGRATION.md) or the ESP32 retrofit module
(fallback, see docs/ESP32_OCPP_RETROFIT_MODULE.md).

ARCHITECTURE
------------
A single WebSocket server listens for charger connections.  Each charge
point connects *out* to us using its configured Pile Number (= charger
code, e.g. "DOVE-01") as the last segment of the WebSocket URL:

    ws://<host>:<port>/ocpp/<charge_point_id>

The server maintains a registry of connected charge points.  When the
platform calls start_charging() or stop_charging() on an OcppAdapter
instance, it finds the charge point in the registry and sends the
appropriate OCPP CALL message, then waits (with a timeout) for the
CALLRESULT.

OCPP message framing (OCPP 1.6J, §3):
    CALL:        [2, "<unique_id>", "<Action>", {<payload>}]
    CALLRESULT:  [3, "<unique_id>", {<payload>}]
    CALLERROR:   [4, "<unique_id>", "<errorCode>", "<desc>", {}]

Starting the server
-------------------
Call ocpp_server.start() once at application startup.  The API lifespan
hook in app/api/main.py handles this.  The server runs on the port set by
OCPP_PORT (default 9000) and is separate from the HTTP API server.
"""

import asyncio
import json
import logging
import secrets
import time
from dataclasses import dataclass, field
from typing import Optional

import websockets

from app.charger.base import (
    ChargerAdapter, ChargerError, ChargerState, MeterReading,
)
from app.config import settings

log = logging.getLogger(__name__)

# Heartbeat interval (seconds) returned to chargers in the BootNotification
# response. Per OCPP 1.6 this dictates how often each charge point sends a
# Heartbeat, so it's the single knob that controls heartbeat cadence.
HEARTBEAT_INTERVAL_S = 30

# ---------------------------------------------------------------------------
# Per-connection state
# ---------------------------------------------------------------------------

@dataclass
class _ChargePointConnection:
    """All mutable state for one connected charge point."""
    cp_id: str
    ws: object  # websockets ServerConnection (asyncio API)

    # Latest status received via StatusNotification.
    ocpp_status: str = "Unknown"

    # Latest meter value received via MeterValues or StopTransaction, kWh.
    meter_kwh: float = 0.0

    # Transaction id assigned by us (counter) when we start a session.
    active_transaction_id: Optional[int] = None

    # Pending CALL messages waiting for a CALLRESULT:
    #   unique_id -> asyncio.Future
    pending: dict = field(default_factory=dict)

    # When the charge point last sent any message.
    last_seen: float = field(default_factory=time.time)


# ---------------------------------------------------------------------------
# The server singleton
# ---------------------------------------------------------------------------

class _OcppServer:
    """
    Manages the OCPP 1.6J WebSocket server and the registry of connected
    charge points.  One instance for the whole process — accessed via the
    module-level `ocpp_server` object below.
    """

    def __init__(self):
        self._connections: dict[str, _ChargePointConnection] = {}
        self._lock = asyncio.Lock()
        self._server = None
        self._transaction_counter = 1
        self._loop: Optional[asyncio.AbstractEventLoop] = None

    # -- lifecycle -----------------------------------------------------------

    async def start(self, host: str = "0.0.0.0", port: int = 9000):
        """Start the WebSocket server.  Call once at application startup."""
        self._loop = asyncio.get_running_loop()
        self._server = await websockets.serve(
            self._handle_connection,
            host,
            port,
            subprotocols=["ocpp1.6"],
            ping_interval=30,
            ping_timeout=10,
        )
        log.info("[ocpp] server listening on ws://%s:%d/ocpp/<cp_id>",
                 host, port)

    async def stop(self):
        if self._server:
            self._server.close()
            await self._server.wait_closed()

    # -- connection handler --------------------------------------------------

    async def _handle_connection(self, ws):
        """
        Called by websockets for each new charge point connection.
        Path is expected to be  /ocpp/<cp_id>.
        """
        # Extract charge point id from the URL path (websockets 12+ API).
        path = ws.request.path if hasattr(ws, "request") else getattr(ws, "path", "")
        cp_id = path.strip("/").split("/")[-1]
        if not cp_id:
            log.warning("[ocpp] rejected connection with empty cp_id, path=%s",
                        path)
            await ws.close(1008, "Missing charge point id in URL path")
            return

        conn = _ChargePointConnection(cp_id=cp_id, ws=ws)
        async with self._lock:
            if cp_id in self._connections:
                # Close the stale connection before replacing it.
                old = self._connections[cp_id]
                try:
                    await old.ws.close(1001, "Replaced by new connection")
                except Exception:
                    pass
            self._connections[cp_id] = conn

        log.info("[ocpp] %s connected", cp_id)
        try:
            await self._message_loop(conn)
        except websockets.exceptions.ConnectionClosed:
            log.info("[ocpp] %s disconnected", cp_id)
        except Exception as exc:
            log.exception("[ocpp] %s error: %s", cp_id, exc)
        finally:
            async with self._lock:
                if self._connections.get(cp_id) is conn:
                    del self._connections[cp_id]

    # -- message loop --------------------------------------------------------

    async def _message_loop(self, conn: _ChargePointConnection):
        async for raw in conn.ws:
            conn.last_seen = time.time()
            try:
                msg = json.loads(raw)
            except json.JSONDecodeError:
                log.warning("[ocpp] %s invalid JSON: %s", conn.cp_id, raw[:120])
                continue

            if not isinstance(msg, list) or len(msg) < 3:
                continue

            msg_type = msg[0]

            if msg_type == 2:
                # CALL from charge point — handle it.
                await self._handle_call(conn, msg)
            elif msg_type == 3:
                # CALLRESULT — resolve the pending future.
                unique_id = msg[1]
                payload = msg[2] if len(msg) > 2 else {}
                fut = conn.pending.pop(unique_id, None)
                if fut and not fut.done():
                    fut.set_result(payload)
            elif msg_type == 4:
                # CALLERROR — resolve the pending future with an exception.
                unique_id = msg[1]
                error_code = msg[2] if len(msg) > 2 else "GenericError"
                description = msg[3] if len(msg) > 3 else ""
                fut = conn.pending.pop(unique_id, None)
                if fut and not fut.done():
                    fut.set_exception(
                        ChargerError(f"OCPP error {error_code}: {description}"))

    # -- inbound CALL handlers -----------------------------------------------

    async def _handle_call(self, conn: _ChargePointConnection, msg: list):
        unique_id = msg[1]
        action = msg[2]
        payload = msg[3] if len(msg) > 3 else {}

        handler = {
            "BootNotification": self._on_boot_notification,
            "Heartbeat": self._on_heartbeat,
            "StatusNotification": self._on_status_notification,
            "MeterValues": self._on_meter_values,
            "StartTransaction": self._on_start_transaction,
            "StopTransaction": self._on_stop_transaction,
        }.get(action)

        if handler:
            response_payload = await handler(conn, payload)
        else:
            log.debug("[ocpp] %s unhandled action: %s", conn.cp_id, action)
            response_payload = {}

        await conn.ws.send(json.dumps([3, unique_id, response_payload]))

    async def _on_boot_notification(self, conn, payload):
        log.info("[ocpp] %s BootNotification: %s", conn.cp_id, payload)
        return {
            "status": "Accepted",
            "currentTime": _iso_utcnow(),
            "interval": HEARTBEAT_INTERVAL_S,
        }

    async def _on_heartbeat(self, conn, payload):
        return {"currentTime": _iso_utcnow()}

    async def _on_status_notification(self, conn, payload):
        conn.ocpp_status = payload.get("status", "Unknown")
        log.info("[ocpp] %s status: %s", conn.cp_id, conn.ocpp_status)
        return {}

    async def _on_meter_values(self, conn, payload):
        kwh = _extract_kwh(payload.get("meterValue", []))
        if kwh is not None:
            conn.meter_kwh = kwh
            log.debug("[ocpp] %s meter: %.4f kWh", conn.cp_id, kwh)
        return {}

    async def _on_start_transaction(self, conn, payload):
        # The charge point is informing us it started. Accept and echo back
        # a transaction id (we use the one we assigned when we sent
        # RemoteStartTransaction).
        txn_id = conn.active_transaction_id or self._next_transaction_id()
        conn.active_transaction_id = txn_id
        kwh = _meter_value_from_start_stop(payload)
        if kwh is not None:
            conn.meter_kwh = kwh
        log.info("[ocpp] %s StartTransaction txn=%d", conn.cp_id, txn_id)
        return {
            "transactionId": txn_id,
            "idTagInfo": {"status": "Accepted"},
        }

    async def _on_stop_transaction(self, conn, payload):
        kwh = _meter_value_from_start_stop(payload)
        if kwh is not None:
            conn.meter_kwh = kwh
        conn.active_transaction_id = None
        log.info("[ocpp] %s StopTransaction kwh=%.4f", conn.cp_id,
                 conn.meter_kwh)
        return {"idTagInfo": {"status": "Accepted"}}

    # -- outbound CALLs ------------------------------------------------------

    async def _send_call(self, conn: _ChargePointConnection,
                         action: str, payload: dict,
                         timeout: float = 10.0) -> dict:
        """Send an OCPP CALL and await the CALLRESULT."""
        unique_id = secrets.token_hex(8)
        loop = asyncio.get_running_loop()
        fut: asyncio.Future = loop.create_future()
        conn.pending[unique_id] = fut
        await conn.ws.send(json.dumps([2, unique_id, action, payload]))
        try:
            return await asyncio.wait_for(fut, timeout=timeout)
        except asyncio.TimeoutError:
            conn.pending.pop(unique_id, None)
            raise ChargerError(
                f"Charger {conn.cp_id} did not respond to {action} "
                f"within {timeout}s")

    # -- public API used by OcppAdapter --------------------------------------

    def get_connection(self, cp_id: str) -> Optional[_ChargePointConnection]:
        return self._connections.get(cp_id)

    async def remote_start(self, cp_id: str) -> None:
        conn = self._require_connection(cp_id)
        txn_id = self._next_transaction_id()
        conn.active_transaction_id = txn_id
        result = await self._send_call(conn, "RemoteStartTransaction", {
            "connectorId": 1,
            "idTag": "ENEBULA",
        })
        status = result.get("status", "")
        if status != "Accepted":
            conn.active_transaction_id = None
            raise ChargerError(
                f"Charger {cp_id} rejected RemoteStartTransaction: {status}")

    async def remote_stop(self, cp_id: str) -> None:
        conn = self._require_connection(cp_id)
        txn_id = conn.active_transaction_id
        if txn_id is None:
            # No active transaction known to us — send stop with id 0 as a
            # best-effort; many charge points accept this.
            txn_id = 0
        result = await self._send_call(conn, "RemoteStopTransaction", {
            "transactionId": txn_id,
        })
        status = result.get("status", "")
        if status != "Accepted":
            raise ChargerError(
                f"Charger {cp_id} rejected RemoteStopTransaction: {status}")
        conn.active_transaction_id = None

    def _require_connection(self, cp_id: str) -> _ChargePointConnection:
        conn = self._connections.get(cp_id)
        if conn is None:
            raise ChargerError(
                f"Charger {cp_id} is not connected to the OCPP server.")
        return conn

    def _next_transaction_id(self) -> int:
        txn_id = self._transaction_counter
        self._transaction_counter += 1
        return txn_id


# Module-level singleton — imported by OcppAdapter and the API lifespan hook.
ocpp_server = _OcppServer()


# ---------------------------------------------------------------------------
# OcppAdapter — the ChargerAdapter implementation
# ---------------------------------------------------------------------------

class OcppAdapter(ChargerAdapter):
    """
    ChargerAdapter for any OCPP 1.6J charge point.

    Registered under adapter_type "ocpp".  The charger's `code` field must
    match the charge point id the hardware uses in its WebSocket URL path.

    All four contract methods run synchronously from the platform's
    perspective (they block the caller) but do their work via async calls
    to the OCPP server.  We bridge the sync/async boundary by running the
    coroutine in the event loop that owns the OCPP server.
    """

    def __init__(self, charger_code: str):
        super().__init__(charger_code)

    def _run(self, coro):
        """Run `coro` in the OCPP server's event loop, blocking until done."""
        loop = ocpp_server._loop
        if loop is None or not loop.is_running():
            raise ChargerError(
                f"OCPP server event loop is not running. "
                f"Did ocpp_server.start() get called at startup?")
        future = asyncio.run_coroutine_threadsafe(coro, loop)
        try:
            return future.result(timeout=15)
        except TimeoutError:
            raise ChargerError(
                f"Charger {self.charger_code}: OCPP call timed out.")

    # -- ChargerAdapter contract ---------------------------------------------

    def start_charging(self) -> None:
        self._run(ocpp_server.remote_start(self.charger_code))

    def stop_charging(self) -> None:
        self._run(ocpp_server.remote_stop(self.charger_code))

    def read_meter(self) -> MeterReading:
        conn = ocpp_server.get_connection(self.charger_code)
        if conn is None:
            raise ChargerError(
                f"Charger {self.charger_code} is not connected.")
        is_charging = (conn.active_transaction_id is not None
                       or conn.ocpp_status == "Charging")
        return MeterReading(
            total_kwh=round(conn.meter_kwh, 4),
            is_charging=is_charging,
        )

    def get_status(self) -> ChargerState:
        conn = ocpp_server.get_connection(self.charger_code)
        if conn is None:
            return ChargerState.OFFLINE
        return _ocpp_status_to_charger_state(conn.ocpp_status)


# ---------------------------------------------------------------------------
# Helpers
# ---------------------------------------------------------------------------

def _iso_utcnow() -> str:
    from datetime import datetime, timezone
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.000Z")


def _extract_kwh(meter_values: list) -> Optional[float]:
    """
    Pull the Energy.Active.Import.Register reading (kWh) out of an OCPP
    meterValue array.  Returns None if no such reading is present.
    """
    for mv in meter_values:
        for sv in mv.get("sampledValue", []):
            measurand = sv.get("measurand", "Energy.Active.Import.Register")
            unit = sv.get("unit", "Wh")
            if measurand == "Energy.Active.Import.Register":
                try:
                    raw = float(sv["value"])
                except (KeyError, ValueError):
                    continue
                # OCPP default unit for this measurand is Wh; convert to kWh.
                if unit in ("Wh", ""):
                    return raw / 1000.0
                return raw  # already kWh
    return None


def _meter_value_from_start_stop(payload: dict) -> Optional[float]:
    """Extract kWh from a StartTransaction or StopTransaction payload."""
    raw = payload.get("meterStart") or payload.get("meterStop")
    if raw is not None:
        try:
            # OCPP spec: meterStart/meterStop are in Wh.
            return float(raw) / 1000.0
        except (TypeError, ValueError):
            pass
    return None


def _ocpp_status_to_charger_state(ocpp_status: str) -> ChargerState:
    return {
        "Available": ChargerState.AVAILABLE,
        "Preparing": ChargerState.OCCUPIED,
        "Charging": ChargerState.OCCUPIED,
        "SuspendedEV": ChargerState.OCCUPIED,
        "SuspendedEVSE": ChargerState.OCCUPIED,
        "Finishing": ChargerState.OCCUPIED,
        "Reserved": ChargerState.OCCUPIED,
        "Faulted": ChargerState.FAULTED,
        "Unavailable": ChargerState.OFFLINE,
    }.get(ocpp_status, ChargerState.OFFLINE)


