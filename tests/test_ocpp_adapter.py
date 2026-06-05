"""
Tests for OcppAdapter + the OCPP 1.6J WebSocket server.

Each test runs a real WebSocket server on a random port and connects a
fake OCPP charge point.  The fake charge point implements exactly the
subset of OCPP 1.6J that a WeGood WiFi module (or the ESP32 retrofit)
would send, so the tests exercise the full path end-to-end without any
real hardware.

Run with:
    .venv/Scripts/pytest tests/test_ocpp_adapter.py -v
"""

import asyncio
import json
import secrets
import threading
import time

import pytest
import websockets

from app.charger.base import ChargerState, MeterReading
from app.charger.ocpp import OcppAdapter, _OcppServer


# ---------------------------------------------------------------------------
# Fake OCPP charge point
# ---------------------------------------------------------------------------

class FakeChargePoint:
    """
    A minimal OCPP 1.6J charge point client.

    Connects to the platform's server, exchanges BootNotification, and then
    responds to RemoteStartTransaction / RemoteStopTransaction as a real
    charger would.
    """

    def __init__(self, cp_id: str, url: str):
        self.cp_id = cp_id
        self.url = url
        self.ws = None
        self.meter_wh = 0          # simulated meter, in Wh
        self.transaction_id = None
        self._stop = False
        self._loop = None
        self._thread = None
        self._ready = threading.Event()

    # -- lifecycle -----------------------------------------------------------

    def start(self):
        self._thread = threading.Thread(target=self._run, daemon=True)
        self._thread.start()
        assert self._ready.wait(timeout=5), "FakeChargePoint did not connect"

    def stop(self):
        self._stop = True
        if self._loop and self._loop.is_running() and self.ws:
            asyncio.run_coroutine_threadsafe(
                self.ws.close(), self._loop
            )
        if self._loop:
            self._loop.call_soon_threadsafe(self._loop.stop)
        if self._thread:
            self._thread.join(timeout=3)

    def _run(self):
        self._loop = asyncio.new_event_loop()
        self._loop.run_until_complete(self._connect())

    async def _connect(self):
        url = f"{self.url}/{self.cp_id}"
        async with websockets.connect(
            url, subprotocols=["ocpp1.6"]
        ) as ws:
            self.ws = ws
            await self._send_call(ws, "BootNotification", {
                "chargePointVendor": "FakeVendor",
                "chargePointModel": "FakeModel",
            })
            # Signal that we're connected and BootNotification is in-flight.
            self._ready.set()
            await self._message_loop(ws)

    async def _message_loop(self, ws):
        async for raw in ws:
            if self._stop:
                break
            msg = json.loads(raw)
            if msg[0] == 3:
                # CALLRESULT — we initiated this CALL; nothing more to do.
                continue
            if msg[0] == 2:
                await self._handle_call(ws, msg)

    async def _handle_call(self, ws, msg):
        unique_id = msg[1]
        action = msg[2]
        payload = msg[3] if len(msg) > 3 else {}

        if action == "RemoteStartTransaction":
            # Accept, then send StatusNotification + StartTransaction.
            await ws.send(json.dumps([3, unique_id, {"status": "Accepted"}]))
            await self._send_call(ws, "StatusNotification", {
                "connectorId": 1,
                "errorCode": "NoError",
                "status": "Charging",
            })
            await self._send_call(ws, "StartTransaction", {
                "connectorId": 1,
                "idTag": "ENEBULA",
                "meterStart": self.meter_wh,
                "timestamp": _now(),
            })

        elif action == "RemoteStopTransaction":
            # Increment meter by 3500 Wh (= 3.5 kWh) to simulate energy use.
            self.meter_wh += 3500
            await ws.send(json.dumps([3, unique_id, {"status": "Accepted"}]))
            await self._send_call(ws, "StatusNotification", {
                "connectorId": 1,
                "errorCode": "NoError",
                "status": "Finishing",
            })
            await self._send_call(ws, "StopTransaction", {
                "transactionId": self.transaction_id or 1,
                "meterStop": self.meter_wh,
                "timestamp": _now(),
                "reason": "Remote",
            })

        else:
            # Generic empty response for anything else.
            await ws.send(json.dumps([3, unique_id, {}]))

    async def _send_call(self, ws, action, payload):
        uid = secrets.token_hex(4)
        await ws.send(json.dumps([2, uid, action, payload]))
        # We don't wait for the server's CALLRESULT here — the message loop
        # will receive it and discard it (msg[0] == 3 path above).
        await asyncio.sleep(0)  # yield so the message loop can process

    def send_meter_values(self, kwh: float):
        """Push a MeterValues message from the charge point to the server."""
        if self._loop and self.ws:
            asyncio.run_coroutine_threadsafe(
                self._push_meter_values(kwh), self._loop
            )

    async def _push_meter_values(self, kwh: float):
        uid = secrets.token_hex(4)
        await self.ws.send(json.dumps([2, uid, "MeterValues", {
            "connectorId": 1,
            "meterValue": [{
                "timestamp": _now(),
                "sampledValue": [{
                    "value": str(int(kwh * 1000)),
                    "measurand": "Energy.Active.Import.Register",
                    "unit": "Wh",
                }],
            }],
        }]))


def _now():
    from datetime import datetime, timezone
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.000Z")


# ---------------------------------------------------------------------------
# Fixtures
# ---------------------------------------------------------------------------

@pytest.fixture
def ocpp_env():
    """
    Spin up an _OcppServer on a random port, yield (server, base_url),
    then tear it down.  Using a fresh server per test keeps them isolated.
    """
    import socket

    # Pick a free port.
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]

    server = _OcppServer()
    loop = asyncio.new_event_loop()
    loop_thread = threading.Thread(target=loop.run_forever, daemon=True)
    loop_thread.start()

    # Start the server in its loop (start() sets server._loop internally).
    fut = asyncio.run_coroutine_threadsafe(
        server.start("127.0.0.1", port), loop
    )
    fut.result(timeout=5)

    base_url = f"ws://127.0.0.1:{port}/ocpp"
    yield server, base_url, loop

    # Tear down: close the server socket, then stop the loop.
    # We don't await wait_closed() because active connections may race
    # against loop shutdown; the daemon thread + GC clean up the rest.
    if server._server:
        loop.call_soon_threadsafe(server._server.close)
    loop.call_soon_threadsafe(loop.stop)
    loop_thread.join(timeout=3)


# ---------------------------------------------------------------------------
# Helper: make an OcppAdapter that uses a specific server + loop
# ---------------------------------------------------------------------------

def make_adapter(server, loop, cp_id):
    """Return an OcppAdapter wired to the given (test) server."""
    adapter = OcppAdapter.__new__(OcppAdapter)
    adapter.charger_code = cp_id

    def _run(coro):
        future = asyncio.run_coroutine_threadsafe(coro, loop)
        try:
            return future.result(timeout=15)
        except TimeoutError:
            from app.charger.base import ChargerError
            raise ChargerError(f"{cp_id}: OCPP call timed out.")

    import types
    adapter.read_meter = types.MethodType(
        lambda self: _read_meter_from(server, self.charger_code), adapter
    )
    adapter.get_status = types.MethodType(
        lambda self: _get_status_from(server, self.charger_code), adapter
    )
    adapter.start_charging = types.MethodType(
        lambda self: _run(server.remote_start(self.charger_code)), adapter
    )
    adapter.stop_charging = types.MethodType(
        lambda self: _run(server.remote_stop(self.charger_code)), adapter
    )
    return adapter


def _read_meter_from(server, cp_id):
    from app.charger.base import ChargerError, MeterReading
    conn = server.get_connection(cp_id)
    if conn is None:
        raise ChargerError(f"Charger {cp_id} is not connected.")
    is_charging = (conn.active_transaction_id is not None
                   or conn.ocpp_status == "Charging")
    return MeterReading(total_kwh=round(conn.meter_kwh, 4),
                        is_charging=is_charging)


def _get_status_from(server, cp_id):
    from app.charger.ocpp import _ocpp_status_to_charger_state
    conn = server.get_connection(cp_id)
    if conn is None:
        return ChargerState.OFFLINE
    return _ocpp_status_to_charger_state(conn.ocpp_status)


# ---------------------------------------------------------------------------
# Tests
# ---------------------------------------------------------------------------

def test_charge_point_connects(ocpp_env):
    """A charge point that connects shows up in the server's registry."""
    server, base_url, loop = ocpp_env
    cp = FakeChargePoint("DOVE-01", base_url)
    cp.start()
    time.sleep(0.3)
    try:
        assert server.get_connection("DOVE-01") is not None
    finally:
        cp.stop()


def test_get_status_offline_when_not_connected(ocpp_env):
    """get_status returns OFFLINE for a charger that has not connected."""
    server, base_url, loop = ocpp_env
    adapter = make_adapter(server, loop, "DOVE-99")
    assert adapter.get_status() == ChargerState.OFFLINE


def test_get_status_available_after_boot(ocpp_env):
    """After BootNotification + StatusNotification(Available), status is AVAILABLE."""
    server, base_url, loop = ocpp_env
    cp = FakeChargePoint("DOVE-01", base_url)
    cp.start()
    time.sleep(0.3)

    # The fake CP sends status via RemoteStart flow; manually push Available.
    async def push_available():
        uid = secrets.token_hex(4)
        await cp.ws.send(json.dumps([2, uid, "StatusNotification", {
            "connectorId": 1,
            "errorCode": "NoError",
            "status": "Available",
        }]))

    asyncio.run_coroutine_threadsafe(push_available(), cp._loop).result(timeout=3)
    time.sleep(0.2)

    adapter = make_adapter(server, loop, "DOVE-01")
    assert adapter.get_status() == ChargerState.AVAILABLE
    cp.stop()


def test_start_charging(ocpp_env):
    """start_charging sends RemoteStartTransaction and the charge point accepts."""
    server, base_url, loop = ocpp_env
    cp = FakeChargePoint("DOVE-01", base_url)
    cp.start()
    time.sleep(0.3)

    adapter = make_adapter(server, loop, "DOVE-01")
    adapter.start_charging()  # must not raise
    time.sleep(0.3)

    conn = server.get_connection("DOVE-01")
    assert conn.active_transaction_id is not None
    assert conn.ocpp_status == "Charging"


def test_stop_charging_updates_meter(ocpp_env):
    """
    stop_charging sends RemoteStopTransaction; the fake CP sends
    StopTransaction with meterStop, and the server records the final kWh.
    """
    server, base_url, loop = ocpp_env
    cp = FakeChargePoint("DOVE-01", base_url)
    cp.start()
    time.sleep(0.3)

    adapter = make_adapter(server, loop, "DOVE-01")
    adapter.start_charging()
    time.sleep(0.3)

    adapter.stop_charging()
    time.sleep(0.3)

    reading = adapter.read_meter()
    # FakeChargePoint adds 3500 Wh (= 3.5 kWh) on stop.
    assert reading.total_kwh == pytest.approx(3.5, abs=0.01)
    assert not reading.is_charging


def test_meter_values_update_live_reading(ocpp_env):
    """
    MeterValues pushed by the charge point mid-session are reflected in
    read_meter() without waiting for StopTransaction.
    """
    server, base_url, loop = ocpp_env
    cp = FakeChargePoint("DOVE-01", base_url)
    cp.start()
    time.sleep(0.3)

    adapter = make_adapter(server, loop, "DOVE-01")
    adapter.start_charging()
    time.sleep(0.2)

    cp.send_meter_values(kwh=1.234)
    time.sleep(0.3)

    reading = adapter.read_meter()
    assert reading.total_kwh == pytest.approx(1.234, abs=0.001)
    assert reading.is_charging

    cp.stop()


def test_read_meter_raises_when_offline(ocpp_env):
    """read_meter raises ChargerError for a charge point that is not connected."""
    from app.charger.base import ChargerError
    server, base_url, loop = ocpp_env
    adapter = make_adapter(server, loop, "DOVE-99")
    with pytest.raises(ChargerError):
        adapter.read_meter()


def test_start_charging_raises_when_offline(ocpp_env):
    """start_charging raises ChargerError if the charge point is not connected."""
    from app.charger.base import ChargerError
    server, base_url, loop = ocpp_env
    adapter = make_adapter(server, loop, "DOVE-99")
    with pytest.raises(ChargerError):
        adapter.start_charging()


def test_reconnect_replaces_stale_connection(ocpp_env):
    """
    If a charge point reconnects (e.g. after a reboot), the server drops
    the old connection and uses the new one.
    """
    server, base_url, loop = ocpp_env

    cp1 = FakeChargePoint("DOVE-01", base_url)
    cp1.start()
    time.sleep(0.3)
    conn_before = server.get_connection("DOVE-01")

    cp2 = FakeChargePoint("DOVE-01", base_url)
    cp2.start()
    time.sleep(0.3)
    conn_after = server.get_connection("DOVE-01")

    assert conn_after is not conn_before
    cp1.stop()
    cp2.stop()
