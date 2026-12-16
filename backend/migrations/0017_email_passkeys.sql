-- One-time codes sent by e-mail, passkeys (WebAuthn) and the record of the
-- notification e-mails already sent.

-- +goose Up

ALTER TABLE users ADD COLUMN email_language text NOT NULL DEFAULT 'en'
    CONSTRAINT users_email_language_valid CHECK (email_language IN ('en', 'fr', 'rw'));

CREATE TABLE email_codes (
    id           uuid PRIMARY KEY DEFAULT uuidv7(),
    email        citext NOT NULL,
    purpose      text NOT NULL CONSTRAINT email_codes_purpose_valid CHECK (purpose IN ('login', 'reset', 'link')),
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    code_hash    text NOT NULL,
    expires_at   timestamptz NOT NULL,
    attempts     integer NOT NULL DEFAULT 0 CONSTRAINT email_codes_attempts_nonnegative CHECK (attempts >= 0),
    consumed_at  timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX email_codes_email_purpose_idx ON email_codes (email, purpose, created_at);
CREATE INDEX email_codes_user_id_idx ON email_codes (user_id);

CREATE TABLE passkeys (
    id             uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id        uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    credential_id  bytea NOT NULL CONSTRAINT passkeys_credential_id_key UNIQUE,
    credential     jsonb NOT NULL,  -- public key, counter and flags; no secret
    name           text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    last_used_at   timestamptz
);
CREATE INDEX passkeys_user_id_idx ON passkeys (user_id);

CREATE TABLE email_notifications (
    kind     text NOT NULL,
    ref      text NOT NULL,
    sent_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (kind, ref)
);

-- +goose Down

DROP TABLE email_notifications;
DROP TABLE passkeys;
DROP TABLE email_codes;
ALTER TABLE users DROP COLUMN email_language;
