-- 0001_core: the Enebula Charge core schema.
--
-- Conventions (docs/05-database-architecture.md):
--   * keys: uuid default uuidv7() (PostgreSQL 18 built-in); append-only ledger,
--     event and meter tables use bigint identity
--   * money: bigint whole RWF; energy: bigint Wh; power: bigint W
--     (chargers.rated_kw is a nameplate rating, numeric)
--   * timestamps: timestamptz; created_at/updated_at default now()
--   * rows that explain money are never cascaded away: ON DELETE RESTRICT
--   * constraints are named so code and tests can recognise them
--
-- Sections: 1 extensions and helpers · 2 identity · 3 tenancy · 4 network ·
-- 5 pricing · 6 wallet and payments · 7 charging · 8 OCPP telemetry ·
-- 9 documents and operations · 10 deferred foreign keys

-- +goose Up

-- ============================================================================
-- 1. Extensions and helpers
-- ============================================================================

-- citext (case-insensitive email) is a trusted extension: the database owner
-- can create it. It is marked so that down drops it only if this created it.
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'citext') THEN
        CREATE EXTENSION citext;
        COMMENT ON EXTENSION citext IS 'created by enebula migration 0001_core';
    END IF;
END
$$;
-- +goose StatementEnd

-- Keeps updated_at honest on every UPDATE.
-- +goose StatementBegin
CREATE FUNCTION set_updated_at() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    NEW.updated_at := now();
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- Raised by append-only tables on UPDATE, DELETE and TRUNCATE.
-- +goose StatementBegin
CREATE FUNCTION forbid_ledger_change() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION '% is append-only: % is not allowed', TG_TABLE_NAME, TG_OP
        USING HINT = 'Correct a wallet with a new reversal or adjustment entry.';
END
$$;
-- +goose StatementEnd

-- Tariff versions are immutable; the only allowed change is closing one by
-- setting valid_to.
-- +goose StatementBegin
CREATE FUNCTION forbid_tariff_version_change() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE'
       AND (to_jsonb(NEW) - 'valid_to') = (to_jsonb(OLD) - 'valid_to') THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'tariff_versions are immutable: only valid_to may change (%)', TG_OP
        USING HINT = 'Create a new version instead.';
END
$$;
-- +goose StatementEnd

-- ============================================================================
-- 2. Identity
-- ============================================================================

CREATE TABLE users (
    id             uuid PRIMARY KEY DEFAULT uuidv7(),
    phone          text CONSTRAINT users_phone_key UNIQUE
                        CONSTRAINT users_phone_e164 CHECK (phone ~ '^\+[1-9][0-9]{6,14}$'),
    email          citext CONSTRAINT users_email_key UNIQUE,
    role           text NOT NULL DEFAULT 'customer'
                        CONSTRAINT users_role_valid CHECK (role IN (
                            'super_admin', 'enebula_admin', 'operations_manager', 'station_manager',
                            'partner_admin', 'partner_staff', 'customer', 'support_agent')),
    password_hash  text,                  -- staff only, bcrypt cost 12
    suspended      boolean NOT NULL DEFAULT false,
    suspended_at   timestamptz,
    last_login_at  timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT users_phone_or_email CHECK (phone IS NOT NULL OR email IS NOT NULL),
    CONSTRAINT users_suspended_at_set CHECK (suspended = (suspended_at IS NOT NULL))
);
CREATE INDEX users_role_idx ON users (role);
CREATE INDEX users_created_at_idx ON users (created_at);

-- Customer details and the wallet PIN state (PIN lives here, keyed by user).
CREATE TABLE customer_profiles (
    user_id              uuid PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    full_name            text NOT NULL DEFAULT '',
    pin_hash             text,            -- bcrypt; never the PIN
    pin_failed_attempts  integer NOT NULL DEFAULT 0
                              CONSTRAINT customer_profiles_pin_attempts_nonnegative CHECK (pin_failed_attempts >= 0),
    pin_locked_at        timestamptz,     -- set after 3 wrong PINs; cleared by UnlockPIN
    pin_updated_at       timestamptz,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now()
);

-- Opaque refresh tokens, stored as SHA-256; rotated per use. Presenting a
-- token that was already used (used_at set) revokes its whole family.
CREATE TABLE refresh_tokens (
    id          uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id     uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    family_id   uuid NOT NULL,
    token_hash  bytea NOT NULL CONSTRAINT refresh_tokens_token_hash_key UNIQUE
                     CONSTRAINT refresh_tokens_token_hash_sha256 CHECK (octet_length(token_hash) = 32),
    expires_at  timestamptz NOT NULL,
    used_at     timestamptz,
    revoked_at  timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX refresh_tokens_user_id_idx ON refresh_tokens (user_id);
CREATE INDEX refresh_tokens_family_id_idx ON refresh_tokens (family_id);

-- One-time login codes, hashed; 5 min TTL and 5 attempts enforced in code.
CREATE TABLE otp_codes (
    id           uuid PRIMARY KEY DEFAULT uuidv7(),
    phone        text NOT NULL CONSTRAINT otp_codes_phone_e164 CHECK (phone ~ '^\+[1-9][0-9]{6,14}$'),
    code_hash    text NOT NULL,
    expires_at   timestamptz NOT NULL,
    attempts     integer NOT NULL DEFAULT 0 CONSTRAINT otp_codes_attempts_nonnegative CHECK (attempts >= 0),
    consumed_at  timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX otp_codes_phone_created_at_idx ON otp_codes (phone, created_at);

-- ============================================================================
-- 3. Tenancy
-- ============================================================================

CREATE TABLE organizations (
    id          uuid PRIMARY KEY DEFAULT uuidv7(),
    name        text NOT NULL CONSTRAINT organizations_name_key UNIQUE,
    kind        text NOT NULL CONSTRAINT organizations_kind_valid CHECK (kind IN ('operator', 'partner')),
    enabled     boolean NOT NULL DEFAULT true,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- The basis of tenant scoping on every partner query.
CREATE TABLE organization_members (
    organization_id  uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    user_id          uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role             text NOT NULL CONSTRAINT organization_members_role_valid CHECK (role IN (
                         'super_admin', 'enebula_admin', 'operations_manager', 'station_manager',
                         'partner_admin', 'partner_staff', 'customer', 'support_agent')),
    created_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (organization_id, user_id)
);
CREATE INDEX organization_members_user_id_idx ON organization_members (user_id);

-- ============================================================================
-- 4. Network: stations, chargers, connectors, QR tokens, maintenance
-- ============================================================================

-- Plain lat/lng; 0002_spatial adds the spatial index (and geog with PostGIS).
CREATE TABLE stations (
    id               uuid PRIMARY KEY DEFAULT uuidv7(),
    organization_id  uuid NOT NULL REFERENCES organizations (id) ON DELETE RESTRICT,
    name             text NOT NULL,
    address          text NOT NULL DEFAULT '',
    description      text NOT NULL DEFAULT '',
    lat              double precision NOT NULL CONSTRAINT stations_lat_range CHECK (lat BETWEEN -90 AND 90),
    lng              double precision NOT NULL CONSTRAINT stations_lng_range CHECK (lng BETWEEN -180 AND 180),
    opening_hours    text NOT NULL DEFAULT '',
    amenities        text[] NOT NULL DEFAULT '{}',
    enabled          boolean NOT NULL DEFAULT true,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT stations_organization_id_name_key UNIQUE (organization_id, name)
);
CREATE INDEX stations_name_idx ON stations (name);

CREATE TABLE station_photos (
    id          uuid PRIMARY KEY DEFAULT uuidv7(),
    station_id  uuid NOT NULL REFERENCES stations (id) ON DELETE CASCADE,
    url         text NOT NULL,
    caption     text NOT NULL DEFAULT '',
    sort_order  integer NOT NULL DEFAULT 0,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX station_photos_station_id_idx ON station_photos (station_id, sort_order);

-- One physical unit. identity is the OCPP charge-point id in /ocpp/{identity}.
-- connected/last_seen_at are written by the gateway and read by EffectiveStatus.
CREATE TABLE chargers (
    id                uuid PRIMARY KEY DEFAULT uuidv7(),
    station_id        uuid NOT NULL REFERENCES stations (id) ON DELETE RESTRICT,
    identity          text NOT NULL CONSTRAINT chargers_identity_key UNIQUE
                           CONSTRAINT chargers_identity_format CHECK (identity ~ '^[A-Za-z0-9._:-]{1,64}$'),
    name              text NOT NULL DEFAULT '',
    protocol          text NOT NULL DEFAULT 'ocpp1.6'
                           CONSTRAINT chargers_protocol_valid CHECK (protocol IN ('ocpp1.6', 'ocpp2.0.1', 'simulator')),
    is_simulated      boolean NOT NULL DEFAULT false,
    rated_kw          numeric(7, 2) NOT NULL CONSTRAINT chargers_rated_kw_positive CHECK (rated_kw > 0),
    enabled           boolean NOT NULL DEFAULT true,
    vendor            text,               -- from BootNotification
    model             text,
    serial_number     text,
    firmware_version  text,
    last_boot_at      timestamptz,
    last_seen_at      timestamptz,
    connected         boolean NOT NULL DEFAULT false,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX chargers_station_id_idx ON chargers (station_id);
CREATE INDEX chargers_last_seen_at_idx ON chargers (last_seen_at);

-- OCPP Basic-auth password, bcrypt; shown once at creation.
CREATE TABLE charger_credentials (
    charger_id     uuid PRIMARY KEY REFERENCES chargers (id) ON DELETE CASCADE,
    password_hash  text NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);

-- Connection history (Redis holds the live flag; this is the record).
CREATE TABLE charger_connections (
    id               uuid PRIMARY KEY DEFAULT uuidv7(),
    charger_id       uuid NOT NULL REFERENCES chargers (id) ON DELETE RESTRICT,
    connected_at     timestamptz NOT NULL DEFAULT now(),
    disconnected_at  timestamptz,
    remote_addr      text,
    protocol         text,                -- negotiated WebSocket subprotocol
    close_reason     text,
    CONSTRAINT charger_connections_times_ordered CHECK (disconnected_at IS NULL OR disconnected_at >= connected_at)
);
CREATE INDEX charger_connections_charger_id_idx ON charger_connections (charger_id, connected_at DESC);

-- ocpp_status/ocpp_error: last StatusNotification (null when none).
CREATE TABLE connectors (
    id                 uuid PRIMARY KEY DEFAULT uuidv7(),
    charger_id         uuid NOT NULL REFERENCES chargers (id) ON DELETE RESTRICT,
    connector_no       integer NOT NULL CONSTRAINT connectors_connector_no_positive CHECK (connector_no >= 1),
    type               text NOT NULL CONSTRAINT connectors_type_valid
                            CHECK (type IN ('GBT_AC', 'GBT_DC', 'CCS2', 'TYPE2', 'CHADEMO')),
    enabled            boolean NOT NULL DEFAULT true,
    ocpp_status        text,
    ocpp_error         text,
    status_updated_at  timestamptz,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT connectors_charger_id_connector_no_key UNIQUE (charger_id, connector_no)
);

-- Opaque QR tokens (SHA-256 stored). Exactly one live token per target.
CREATE TABLE qr_tokens (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    kind          text NOT NULL CONSTRAINT qr_tokens_kind_valid CHECK (kind IN ('station', 'connector')),
    station_id    uuid REFERENCES stations (id) ON DELETE RESTRICT,
    connector_id  uuid REFERENCES connectors (id) ON DELETE RESTRICT,
    token_hash    bytea NOT NULL CONSTRAINT qr_tokens_token_hash_key UNIQUE
                       CONSTRAINT qr_tokens_token_hash_sha256 CHECK (octet_length(token_hash) = 32),
    revoked_at    timestamptz,
    created_by    uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT qr_tokens_target_matches_kind CHECK (
        (kind = 'station' AND station_id IS NOT NULL AND connector_id IS NULL)
        OR (kind = 'connector' AND connector_id IS NOT NULL AND station_id IS NULL))
);
CREATE UNIQUE INDEX qr_tokens_one_live_per_station ON qr_tokens (station_id)
    WHERE kind = 'station' AND revoked_at IS NULL;
CREATE UNIQUE INDEX qr_tokens_one_live_per_connector ON qr_tokens (connector_id)
    WHERE kind = 'connector' AND revoked_at IS NULL;

-- An open record (closed_at IS NULL) makes the charger, or one connector of it,
-- unavailable and blocks authorization.
CREATE TABLE maintenance_records (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    charger_id    uuid NOT NULL REFERENCES chargers (id) ON DELETE RESTRICT,
    connector_id  uuid REFERENCES connectors (id) ON DELETE RESTRICT,   -- NULL: the whole charger
    title         text NOT NULL,
    notes         text NOT NULL DEFAULT '',
    opened_at     timestamptz NOT NULL DEFAULT now(),
    closed_at     timestamptz,
    opened_by     uuid REFERENCES users (id) ON DELETE SET NULL,
    closed_by     uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT maintenance_records_times_ordered CHECK (closed_at IS NULL OR closed_at >= opened_at)
);
CREATE INDEX maintenance_records_open_charger_idx ON maintenance_records (charger_id) WHERE closed_at IS NULL;
CREATE INDEX maintenance_records_open_connector_idx ON maintenance_records (connector_id) WHERE closed_at IS NULL;

-- ============================================================================
-- 5. Pricing
-- ============================================================================

-- A tariff applies to exactly one connector, station or organization
-- (Resolve precedence: connector > station > organization).
CREATE TABLE tariffs (
    id               uuid PRIMARY KEY DEFAULT uuidv7(),
    name             text NOT NULL,
    scope            text NOT NULL CONSTRAINT tariffs_scope_valid
                          CHECK (scope IN ('connector', 'station', 'organization')),
    organization_id  uuid REFERENCES organizations (id) ON DELETE RESTRICT,
    station_id       uuid REFERENCES stations (id) ON DELETE RESTRICT,
    connector_id     uuid REFERENCES connectors (id) ON DELETE RESTRICT,
    enabled          boolean NOT NULL DEFAULT true,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT tariffs_target_matches_scope CHECK (
        (scope = 'organization' AND organization_id IS NOT NULL AND station_id IS NULL AND connector_id IS NULL)
        OR (scope = 'station' AND station_id IS NOT NULL AND organization_id IS NULL AND connector_id IS NULL)
        OR (scope = 'connector' AND connector_id IS NOT NULL AND organization_id IS NULL AND station_id IS NULL))
);
CREATE UNIQUE INDEX tariffs_one_per_organization ON tariffs (organization_id) WHERE scope = 'organization';
CREATE UNIQUE INDEX tariffs_one_per_station ON tariffs (station_id) WHERE scope = 'station';
CREATE UNIQUE INDEX tariffs_one_per_connector ON tariffs (connector_id) WHERE scope = 'connector';

-- Immutable versions; the latest valid_from <= at < valid_to (NULL = open) wins.
CREATE TABLE tariff_versions (
    id                   uuid PRIMARY KEY DEFAULT uuidv7(),
    tariff_id            uuid NOT NULL REFERENCES tariffs (id) ON DELETE RESTRICT,
    sell_per_kwh         bigint NOT NULL CONSTRAINT tariff_versions_sell_nonnegative CHECK (sell_per_kwh >= 0),
    vat_bps              integer NOT NULL CONSTRAINT tariff_versions_vat_bps_range CHECK (vat_bps BETWEEN 0 AND 10000),
    tax_inclusive        boolean NOT NULL DEFAULT true,
    max_session_minutes  integer NOT NULL CONSTRAINT tariff_versions_max_minutes_positive CHECK (max_session_minutes > 0),
    max_session_wh       bigint NOT NULL CONSTRAINT tariff_versions_max_wh_positive CHECK (max_session_wh > 0),
    valid_from           timestamptz NOT NULL,
    valid_to             timestamptz,
    created_by           uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at           timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT tariff_versions_valid_range CHECK (valid_to IS NULL OR valid_to > valid_from)
);
CREATE INDEX tariff_versions_tariff_id_valid_from_idx ON tariff_versions (tariff_id, valid_from DESC);
CREATE TRIGGER tariff_versions_immutable
    BEFORE UPDATE OR DELETE ON tariff_versions
    FOR EACH ROW EXECUTE FUNCTION forbid_tariff_version_change();

-- Per partner: what Enebula pays and shares. The active row (valid_from <= at
-- < valid_to) feeds tariff.Resolve; values are snapshotted per session.
CREATE TABLE partner_agreements (
    id                    uuid PRIMARY KEY DEFAULT uuidv7(),
    organization_id       uuid NOT NULL REFERENCES organizations (id) ON DELETE RESTRICT,
    buy_per_kwh           bigint NOT NULL CONSTRAINT partner_agreements_buy_nonnegative CHECK (buy_per_kwh >= 0),
    host_fee_per_session  bigint NOT NULL DEFAULT 0
                               CONSTRAINT partner_agreements_host_fee_nonnegative CHECK (host_fee_per_session >= 0),
    revenue_share_bps     integer NOT NULL
                               CONSTRAINT partner_agreements_share_range CHECK (revenue_share_bps BETWEEN 0 AND 10000),
    valid_from            timestamptz NOT NULL DEFAULT now(),
    valid_to              timestamptz,
    created_by            uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at            timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT partner_agreements_valid_range CHECK (valid_to IS NULL OR valid_to > valid_from)
);
CREATE INDEX partner_agreements_organization_id_idx ON partner_agreements (organization_id, valid_from DESC);

-- ============================================================================
-- 6. Wallet and payments
-- ============================================================================

-- balance changes only with a ledger entry, in the same transaction, under
-- SELECT ... FOR UPDATE on this row.
CREATE TABLE wallets (
    id          uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id     uuid NOT NULL CONSTRAINT wallets_user_id_key UNIQUE REFERENCES users (id) ON DELETE RESTRICT,
    balance     bigint NOT NULL DEFAULT 0 CONSTRAINT wallets_balance_nonnegative CHECK (balance >= 0),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- One top-up. reference: EBC- + 10 base32 characters.
CREATE TABLE payments (
    id               uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id          uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    reference        text NOT NULL CONSTRAINT payments_reference_key UNIQUE
                          CONSTRAINT payments_reference_format CHECK (reference ~ '^EBC-[A-Z0-9]{10}$'),
    provider         text NOT NULL,       -- nexpay | intouchpay | simulator
    provider_ref     text,
    channel          text NOT NULL CONSTRAINT payments_channel_valid CHECK (channel IN ('mtn_momo', 'airtel_money')),
    amount           bigint NOT NULL CONSTRAINT payments_amount_positive CHECK (amount > 0),
    status           text NOT NULL DEFAULT 'pending' CONSTRAINT payments_status_valid CHECK (status IN (
                          'pending', 'successful', 'failed', 'cancelled', 'expired', 'reversed', 'refunded')),
    idempotency_key  text NOT NULL CONSTRAINT payments_idempotency_key_key UNIQUE,
    failure_code     text,
    status_changed_at timestamptz NOT NULL DEFAULT now(),
    last_checked_at  timestamptz,         -- last provider re-read (GET throttle, reconciler)
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX payments_provider_ref_key ON payments (provider, provider_ref) WHERE provider_ref IS NOT NULL;
CREATE INDEX payments_status_created_at_idx ON payments (status, created_at);
CREATE INDEX payments_user_id_created_at_idx ON payments (user_id, created_at DESC);

-- Each provider call, committed before the call is made.
CREATE TABLE payment_attempts (
    id               uuid PRIMARY KEY DEFAULT uuidv7(),
    payment_id       uuid NOT NULL REFERENCES payments (id) ON DELETE RESTRICT,
    provider         text NOT NULL,
    idempotency_key  text NOT NULL CONSTRAINT payment_attempts_idempotency_key_key UNIQUE,
    requested_at     timestamptz NOT NULL DEFAULT now(),
    responded_at     timestamptz,
    http_status      integer,
    outcome          text,                -- accepted | rejected | ambiguous | error
    provider_status  text,
    failure_code     text,
    raw_response     jsonb,               -- provider transaction (fees, codes) for finance reconciliation
    created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX payment_attempts_payment_id_idx ON payment_attempts (payment_id);

-- Webhook deliveries; event_id is claimed once (duplicate-delivery guard).
-- payment_id may be NULL when the event arrives before it can be linked.
CREATE TABLE payment_webhooks (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    provider      text NOT NULL,
    event_id      text NOT NULL CONSTRAINT payment_webhooks_event_id_key UNIQUE,
    event_type    text,
    reference     text,
    payment_id    uuid REFERENCES payments (id) ON DELETE RESTRICT,
    payload       jsonb NOT NULL,
    received_at   timestamptz NOT NULL DEFAULT now(),
    processed_at  timestamptz,
    outcome       text
);
CREATE INDEX payment_webhooks_payment_id_idx ON payment_webhooks (payment_id);
CREATE INDEX payment_webhooks_reference_idx ON payment_webhooks (reference);

-- ============================================================================
-- 7. Charging
-- ============================================================================

-- States and transitions: sessions.CanTransition (Task 14). The partial unique
-- index below keeps one non-finished session per connector: interrupted and
-- reconciliation_pending still occupy it until resolved.
CREATE TABLE charging_sessions (
    id                   uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id              uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    connector_id         uuid NOT NULL REFERENCES connectors (id) ON DELETE RESTRICT,
    state                text NOT NULL DEFAULT 'created' CONSTRAINT charging_sessions_state_valid CHECK (state IN (
                              'created', 'payment_pending', 'authorized', 'start_requested', 'starting', 'charging',
                              'stop_requested', 'stopping', 'completed', 'failed', 'interrupted',
                              'reconciliation_pending')),
    state_changed_at     timestamptz NOT NULL DEFAULT now(),
    ocpp_tx_id           integer CONSTRAINT charging_sessions_ocpp_tx_id_key UNIQUE,
    meter_start_wh       bigint CONSTRAINT charging_sessions_meter_start_nonnegative CHECK (meter_start_wh >= 0),
    meter_stop_wh        bigint CONSTRAINT charging_sessions_meter_stop_nonnegative CHECK (meter_stop_wh >= 0),
    energy_wh            bigint NOT NULL DEFAULT 0 CONSTRAINT charging_sessions_energy_nonnegative CHECK (energy_wh >= 0),
    power_w              bigint NOT NULL DEFAULT 0 CONSTRAINT charging_sessions_power_nonnegative CHECK (power_w >= 0),
    cost_rwf             bigint NOT NULL DEFAULT 0 CONSTRAINT charging_sessions_cost_nonnegative CHECK (cost_rwf >= 0),
    unbilled_rwf         bigint NOT NULL DEFAULT 0 CONSTRAINT charging_sessions_unbilled_nonnegative CHECK (unbilled_rwf >= 0),
    tariff_snapshot      jsonb NOT NULL,  -- value copy taken at authorization
    stop_reason          text,            -- StopReason, or the charger's OCPP reason
    simulated            boolean NOT NULL DEFAULT false,
    settlement_entry_id  bigint,          -- FK added in section 10; receipt payment ref WLT-<id>
    last_meter_at        timestamptz,
    started_at           timestamptz,
    stopped_at           timestamptz,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT charging_sessions_times_ordered CHECK (stopped_at IS NULL OR started_at IS NULL OR stopped_at >= started_at)
);
CREATE UNIQUE INDEX charging_sessions_one_active_per_connector ON charging_sessions (connector_id)
    WHERE state NOT IN ('completed', 'failed');
CREATE INDEX charging_sessions_user_id_created_at_idx ON charging_sessions (user_id, created_at DESC);
CREATE INDEX charging_sessions_connector_id_created_at_idx ON charging_sessions (connector_id, created_at DESC);
CREATE INDEX charging_sessions_state_idx ON charging_sessions (state) WHERE state NOT IN ('completed', 'failed');
CREATE INDEX charging_sessions_created_at_idx ON charging_sessions (created_at);

-- The one-use OCPP id_tag (16 hex, 2-minute expiry) issued with a session.
CREATE TABLE charging_authorizations (
    id               uuid PRIMARY KEY DEFAULT uuidv7(),
    session_id       uuid NOT NULL CONSTRAINT charging_authorizations_session_id_key UNIQUE
                          REFERENCES charging_sessions (id) ON DELETE RESTRICT,
    user_id          uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    connector_id     uuid NOT NULL REFERENCES connectors (id) ON DELETE RESTRICT,
    charger_id       uuid NOT NULL REFERENCES chargers (id) ON DELETE RESTRICT,
    id_tag           text NOT NULL CONSTRAINT charging_authorizations_id_tag_key UNIQUE
                          CONSTRAINT charging_authorizations_id_tag_format CHECK (id_tag ~ '^[0-9a-f]{16}$'),
    idempotency_key  text NOT NULL,
    expires_at       timestamptz NOT NULL,
    used_at          timestamptz,
    tariff_snapshot  jsonb NOT NULL,
    hold_amount      bigint NOT NULL CONSTRAINT charging_authorizations_hold_positive CHECK (hold_amount > 0),
    created_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT charging_authorizations_user_id_idempotency_key_key UNIQUE (user_id, idempotency_key)
);
CREATE INDEX charging_authorizations_charger_id_idx ON charging_authorizations (charger_id);

-- Append-only money movements. Signed amount (credit > 0, debit < 0);
-- idempotency_key is global (payment:<id>:credit, session:<id>:cost:<n>, ...).
CREATE TABLE wallet_ledger_entries (
    id                 bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    wallet_id          uuid NOT NULL REFERENCES wallets (id) ON DELETE RESTRICT,
    type               text NOT NULL CONSTRAINT wallet_ledger_entries_type_valid
                            CHECK (type IN ('deposit', 'charge', 'refund', 'reversal', 'adjustment')),
    amount             bigint NOT NULL,
    balance_after      bigint NOT NULL CONSTRAINT wallet_ledger_entries_balance_after_nonnegative CHECK (balance_after >= 0),
    idempotency_key    text NOT NULL CONSTRAINT wallet_ledger_entries_idempotency_key_key UNIQUE,
    payment_id         uuid REFERENCES payments (id) ON DELETE RESTRICT,
    session_id         uuid REFERENCES charging_sessions (id) ON DELETE RESTRICT,
    reverses_entry_id  bigint CONSTRAINT wallet_ledger_entries_reverses_entry_id_key UNIQUE
                            REFERENCES wallet_ledger_entries (id) ON DELETE RESTRICT,
    note               text NOT NULL DEFAULT '',
    created_by         uuid REFERENCES users (id) ON DELETE RESTRICT,   -- staff for adjustments
    created_at         timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT wallet_ledger_entries_amount_sign CHECK (
        (type IN ('deposit', 'refund') AND amount > 0)
        OR (type = 'charge' AND amount < 0)
        OR (type IN ('reversal', 'adjustment') AND amount <> 0)),
    CONSTRAINT wallet_ledger_entries_reversal_target CHECK ((type = 'reversal') = (reverses_entry_id IS NOT NULL))
);
CREATE INDEX wallet_ledger_entries_wallet_id_id_idx ON wallet_ledger_entries (wallet_id, id);
CREATE INDEX wallet_ledger_entries_payment_id_idx ON wallet_ledger_entries (payment_id) WHERE payment_id IS NOT NULL;
CREATE INDEX wallet_ledger_entries_session_id_idx ON wallet_ledger_entries (session_id) WHERE session_id IS NOT NULL;
CREATE INDEX wallet_ledger_entries_created_at_idx ON wallet_ledger_entries (created_at);
CREATE TRIGGER wallet_ledger_entries_append_only
    BEFORE UPDATE OR DELETE ON wallet_ledger_entries
    FOR EACH ROW EXECUTE FUNCTION forbid_ledger_change();
CREATE TRIGGER wallet_ledger_entries_no_truncate
    BEFORE TRUNCATE ON wallet_ledger_entries
    FOR EACH STATEMENT EXECUTE FUNCTION forbid_ledger_change();

-- A reservation against a wallet for one session; remaining = amount - consumed.
CREATE TABLE wallet_holds (
    id               uuid PRIMARY KEY DEFAULT uuidv7(),
    wallet_id        uuid NOT NULL REFERENCES wallets (id) ON DELETE RESTRICT,
    session_id       uuid NOT NULL CONSTRAINT wallet_holds_session_id_key UNIQUE
                          REFERENCES charging_sessions (id) ON DELETE RESTRICT,
    amount           bigint NOT NULL CONSTRAINT wallet_holds_amount_positive CHECK (amount > 0),
    consumed         bigint NOT NULL DEFAULT 0
                          CONSTRAINT wallet_holds_consumed_bounds CHECK (consumed >= 0 AND consumed <= amount),
    idempotency_key  text NOT NULL CONSTRAINT wallet_holds_idempotency_key_key UNIQUE,
    released_at      timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX wallet_holds_open_wallet_idx ON wallet_holds (wallet_id) WHERE released_at IS NULL;

-- ============================================================================
-- 8. OCPP telemetry
-- ============================================================================

-- OCPP transaction ids (int32 on the wire).
CREATE SEQUENCE ocpp_transaction_seq AS integer START WITH 1 MINVALUE 1 NO CYCLE;

-- Every inbound and outbound OCPP call, plus gateway-side events (auth
-- failures, meter anomalies). charger_id is NULL when the identity is unknown.
CREATE TABLE charger_events (
    id                bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    charger_id        uuid REFERENCES chargers (id) ON DELETE RESTRICT,
    charger_identity  text NOT NULL,      -- as presented on the connection
    direction         text NOT NULL CONSTRAINT charger_events_direction_valid CHECK (direction IN ('in', 'out')),
    action            text NOT NULL,      -- OCPP action (BootNotification, ...) or event name (auth_failed, meter_anomaly)
    message_type      smallint CONSTRAINT charger_events_message_type_valid CHECK (message_type IN (2, 3, 4)),
    message_id        text,
    payload           jsonb NOT NULL DEFAULT '{}',
    error_code        text,
    session_id        uuid REFERENCES charging_sessions (id) ON DELETE RESTRICT,
    simulated         boolean NOT NULL DEFAULT false,
    created_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX charger_events_charger_id_id_idx ON charger_events (charger_id, id);
CREATE INDEX charger_events_session_id_idx ON charger_events (session_id) WHERE session_id IS NOT NULL;
CREATE INDEX charger_events_created_at_idx ON charger_events (created_at);

-- MeterValues samples, energy in Wh and power in W, de-duplicated (a NULL
-- ocpp_tx_id counts as a value for the dedupe key).
CREATE TABLE charger_meter_values (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    charger_id    uuid NOT NULL REFERENCES chargers (id) ON DELETE RESTRICT,
    connector_no  integer NOT NULL CONSTRAINT charger_meter_values_connector_no_nonnegative CHECK (connector_no >= 0),
    ocpp_tx_id    integer,
    session_id    uuid REFERENCES charging_sessions (id) ON DELETE RESTRICT,
    sampled_at    timestamptz NOT NULL,
    measurand     text NOT NULL,          -- Energy.Active.Import.Register | Power.Active.Import
    value         bigint NOT NULL,
    unit          text NOT NULL CONSTRAINT charger_meter_values_unit_valid CHECK (unit IN ('Wh', 'W')),
    simulated     boolean NOT NULL DEFAULT false,
    created_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT charger_meter_values_dedupe UNIQUE NULLS NOT DISTINCT
        (charger_id, connector_no, ocpp_tx_id, sampled_at, measurand)
);
CREATE INDEX charger_meter_values_charger_id_sampled_at_idx ON charger_meter_values (charger_id, sampled_at);
CREATE INDEX charger_meter_values_session_id_sampled_at_idx ON charger_meter_values (session_id, sampled_at)
    WHERE session_id IS NOT NULL;

-- ============================================================================
-- 9. Documents and operations
-- ============================================================================

-- One per completed session. Frozen copy of what was printed: names and prices
-- come from the session's tariff snapshot, not the current tables.
CREATE TABLE receipts (
    id                   uuid PRIMARY KEY DEFAULT uuidv7(),
    number               text NOT NULL CONSTRAINT receipts_number_key UNIQUE
                              CONSTRAINT receipts_number_format CHECK (number ~ '^ENB-[0-9]{4}-[0-9]{6,}$'),
    session_id           uuid NOT NULL CONSTRAINT receipts_session_id_key UNIQUE
                              REFERENCES charging_sessions (id) ON DELETE RESTRICT,
    user_id              uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    station_id           uuid NOT NULL REFERENCES stations (id) ON DELETE RESTRICT,
    connector_id         uuid NOT NULL REFERENCES connectors (id) ON DELETE RESTRICT,
    station_name         text NOT NULL,
    connector_label      text NOT NULL,
    started_at           timestamptz NOT NULL,
    stopped_at           timestamptz NOT NULL,
    energy_wh            bigint NOT NULL CONSTRAINT receipts_energy_nonnegative CHECK (energy_wh >= 0),
    duration_seconds     bigint NOT NULL CONSTRAINT receipts_duration_nonnegative CHECK (duration_seconds >= 0),
    unit_price_per_kwh   bigint NOT NULL CONSTRAINT receipts_unit_price_nonnegative CHECK (unit_price_per_kwh >= 0),
    vat_bps              integer NOT NULL CONSTRAINT receipts_vat_bps_range CHECK (vat_bps BETWEEN 0 AND 10000),
    vat_rwf              bigint NOT NULL CONSTRAINT receipts_vat_nonnegative CHECK (vat_rwf >= 0),
    total_rwf            bigint NOT NULL CONSTRAINT receipts_total_nonnegative CHECK (total_rwf >= 0),
    payment_reference    text NOT NULL,   -- WLT-<settlement ledger entry id>
    payment_method       text NOT NULL DEFAULT 'Prepaid wallet',
    settlement_entry_id  bigint REFERENCES wallet_ledger_entries (id) ON DELETE RESTRICT,
    issued_at            timestamptz NOT NULL DEFAULT now(),
    created_at           timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT receipts_vat_within_total CHECK (vat_rwf <= total_rwf)
);
CREATE INDEX receipts_user_id_issued_at_idx ON receipts (user_id, issued_at DESC);
CREATE INDEX receipts_station_id_idx ON receipts (station_id);

-- Per Kigali year; row-locked to hand out gap-free receipt numbers.
CREATE TABLE receipt_counters (
    year        integer CONSTRAINT receipt_counters_pkey PRIMARY KEY
                     CONSTRAINT receipt_counters_year_range CHECK (year BETWEEN 2000 AND 9999),
    last_value  bigint NOT NULL CONSTRAINT receipt_counters_last_value_nonnegative CHECK (last_value >= 0)
);

-- Staff alerts (kind 'alert', alerts.Raise) and customer messages.
-- dedupe_key lets Raise be idempotent (e.g. one alert per session and code).
CREATE TABLE notifications (
    id               uuid PRIMARY KEY DEFAULT uuidv7(),
    kind             text NOT NULL CONSTRAINT notifications_kind_valid CHECK (kind IN ('alert', 'message')),
    code             text NOT NULL,       -- unresolved_session | unbilled_shortfall | lost_contact | ...
    severity         text NOT NULL DEFAULT 'info'
                          CONSTRAINT notifications_severity_valid CHECK (severity IN ('info', 'warning', 'critical')),
    message          text NOT NULL DEFAULT '',
    data             jsonb NOT NULL DEFAULT '{}',
    user_id          uuid REFERENCES users (id) ON DELETE CASCADE,            -- recipient; NULL = staff
    organization_id  uuid REFERENCES organizations (id) ON DELETE CASCADE,
    session_id       uuid REFERENCES charging_sessions (id) ON DELETE RESTRICT,
    charger_id       uuid REFERENCES chargers (id) ON DELETE RESTRICT,
    dedupe_key       text CONSTRAINT notifications_dedupe_key_key UNIQUE,
    read_at          timestamptz,
    resolved_at      timestamptz,
    resolved_by      uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX notifications_open_alerts_idx ON notifications (created_at DESC) WHERE kind = 'alert' AND resolved_at IS NULL;
CREATE INDEX notifications_user_id_created_at_idx ON notifications (user_id, created_at DESC) WHERE user_id IS NOT NULL;

-- Written in the same transaction as the privileged action.
CREATE TABLE audit_logs (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    actor_id    uuid REFERENCES users (id) ON DELETE RESTRICT,   -- NULL = system
    actor_role  text,
    action      text NOT NULL,
    target      text NOT NULL,
    detail      jsonb NOT NULL DEFAULT '{}',
    ip          inet,
    request_id  text,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_logs_created_at_idx ON audit_logs (created_at);
CREATE INDEX audit_logs_actor_id_idx ON audit_logs (actor_id, created_at);
CREATE INDEX audit_logs_target_idx ON audit_logs (target);

-- ============================================================================
-- 10. Deferred foreign keys and updated_at triggers
-- ============================================================================

ALTER TABLE charging_sessions
    ADD CONSTRAINT charging_sessions_settlement_entry_id_fkey
    FOREIGN KEY (settlement_entry_id) REFERENCES wallet_ledger_entries (id) ON DELETE RESTRICT;

CREATE TRIGGER users_set_updated_at BEFORE UPDATE ON users
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER customer_profiles_set_updated_at BEFORE UPDATE ON customer_profiles
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER organizations_set_updated_at BEFORE UPDATE ON organizations
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER stations_set_updated_at BEFORE UPDATE ON stations
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER chargers_set_updated_at BEFORE UPDATE ON chargers
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER charger_credentials_set_updated_at BEFORE UPDATE ON charger_credentials
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER connectors_set_updated_at BEFORE UPDATE ON connectors
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER maintenance_records_set_updated_at BEFORE UPDATE ON maintenance_records
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER tariffs_set_updated_at BEFORE UPDATE ON tariffs
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER wallets_set_updated_at BEFORE UPDATE ON wallets
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER payments_set_updated_at BEFORE UPDATE ON payments
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER charging_sessions_set_updated_at BEFORE UPDATE ON charging_sessions
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER wallet_holds_set_updated_at BEFORE UPDATE ON wallet_holds
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- +goose Down

ALTER TABLE charging_sessions DROP CONSTRAINT IF EXISTS charging_sessions_settlement_entry_id_fkey;

DROP TABLE IF EXISTS audit_logs;
DROP TABLE IF EXISTS notifications;
DROP TABLE IF EXISTS receipt_counters;
DROP TABLE IF EXISTS receipts;
DROP TABLE IF EXISTS charger_meter_values;
DROP TABLE IF EXISTS charger_events;
DROP SEQUENCE IF EXISTS ocpp_transaction_seq;
DROP TABLE IF EXISTS wallet_holds;
-- The append-only triggers fire on DELETE/TRUNCATE, not on DROP TABLE.
DROP TABLE IF EXISTS wallet_ledger_entries;
DROP TABLE IF EXISTS charging_authorizations;
DROP TABLE IF EXISTS charging_sessions;
DROP TABLE IF EXISTS payment_webhooks;
DROP TABLE IF EXISTS payment_attempts;
DROP TABLE IF EXISTS payments;
DROP TABLE IF EXISTS wallets;
DROP TABLE IF EXISTS partner_agreements;
DROP TABLE IF EXISTS tariff_versions;
DROP TABLE IF EXISTS tariffs;
DROP TABLE IF EXISTS maintenance_records;
DROP TABLE IF EXISTS qr_tokens;
DROP TABLE IF EXISTS connectors;
DROP TABLE IF EXISTS charger_connections;
DROP TABLE IF EXISTS charger_credentials;
DROP TABLE IF EXISTS chargers;
DROP TABLE IF EXISTS station_photos;
DROP TABLE IF EXISTS stations;
DROP TABLE IF EXISTS organization_members;
DROP TABLE IF EXISTS organizations;
DROP TABLE IF EXISTS otp_codes;
DROP TABLE IF EXISTS refresh_tokens;
DROP TABLE IF EXISTS customer_profiles;
DROP TABLE IF EXISTS users;

DROP FUNCTION IF EXISTS forbid_tariff_version_change();
DROP FUNCTION IF EXISTS forbid_ledger_change();
DROP FUNCTION IF EXISTS set_updated_at();

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_extension
               WHERE extname = 'citext'
                 AND obj_description(oid, 'pg_extension') = 'created by enebula migration 0001_core') THEN
        DROP EXTENSION citext;
    END IF;
END
$$;
-- +goose StatementEnd
