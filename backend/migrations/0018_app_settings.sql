-- Settings an administrator changes while the system runs.

-- +goose Up

CREATE TABLE app_settings (
    key         text PRIMARY KEY,
    value       bigint NOT NULL,
    updated_by  uuid REFERENCES users (id) ON DELETE SET NULL,
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- +goose Down

DROP TABLE app_settings;
