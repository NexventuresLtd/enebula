-- 0012_tariff_version_guard: valid_to is set once and never moved.
--
-- 0001 let any change of valid_to through, so a closed version could be
-- reopened (valid_to back to NULL) or its end moved, silently rewriting which
-- price applied when. Now the only allowed change to a version is closing an
-- open one: valid_to NULL -> a value (still > valid_from, by the CHECK).
-- Everything else, DELETE included, is refused as before.

-- +goose Up

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION forbid_tariff_version_change() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF (to_jsonb(NEW) - 'valid_to') = (to_jsonb(OLD) - 'valid_to') THEN
            IF NEW.valid_to IS NOT DISTINCT FROM OLD.valid_to THEN
                RETURN NEW;
            END IF;
            IF OLD.valid_to IS NULL AND NEW.valid_to IS NOT NULL THEN
                RETURN NEW;
            END IF;
            RAISE EXCEPTION 'tariff_versions: valid_to is set once (NULL -> value) and never moved or cleared'
                USING HINT = 'Create a new version instead.';
        END IF;
    END IF;
    RAISE EXCEPTION 'tariff_versions are immutable: only valid_to may change (%)', TG_OP
        USING HINT = 'Create a new version instead.';
END
$$;
-- +goose StatementEnd

-- +goose Down

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION forbid_tariff_version_change() RETURNS trigger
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
