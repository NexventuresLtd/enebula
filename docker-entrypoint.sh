#!/bin/sh
# Enebula container entrypoint.
#
# Creates tables (and seeds the pilot data on a fresh database — init_db is
# idempotent and skips seeding when a property already exists), then starts a
# SINGLE uvicorn process. It must be a single process: the metering loop and
# OCPP server are in-process and run in exactly one process (see
# settings.enable_background_workers).
set -e

echo "[entrypoint] initialising database..."
python -m app.init_db

echo "[entrypoint] starting API on :8000 (OCPP on :9000)..."
exec uvicorn app.api.main:app --host 0.0.0.0 --port 8000
