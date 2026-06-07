# Enebula EV Charging Platform — production image
FROM python:3.12-slim

ENV PYTHONUNBUFFERED=1 \
    PYTHONDONTWRITEBYTECODE=1 \
    PIP_NO_CACHE_DIR=1

WORKDIR /app

# Install dependencies first for better layer caching.
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt

# App code.
COPY . .

# Run as a non-root user.
RUN useradd --create-home --uid 10001 enebula && chown -R enebula:enebula /app
USER enebula

# 8000 = HTTP API + web app, 9000 = OCPP WebSocket (chargers connect here).
EXPOSE 8000 9000

ENTRYPOINT ["./docker-entrypoint.sh"]
