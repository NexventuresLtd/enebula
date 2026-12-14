-- 0003_wallet_guards: wallet holds may only move forward.
--
-- A hold reserves part of a wallet for one session (remaining = amount -
-- consumed). The wallet service only ever raises consumed and releases a hold
-- once; this trigger makes the database refuse anything else, so no code path
-- (or hand-run SQL) can give held money back to a hold, re-open a released
-- hold, move a hold to another wallet or session, or erase one:
--   * consumed may rise, never fall, and not change after release
--   * released_at may be set once (NULL -> value) and never changed or cleared
--   * id, wallet_id, session_id, amount, idempotency_key and created_at are fixed
--   * DELETE and TRUNCATE are refused

-- +goose Up

-- +goose StatementBegin
CREATE FUNCTION guard_wallet_hold_change() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP <> 'UPDATE' THEN
        RAISE EXCEPTION 'wallet_holds rows cannot be removed: % is not allowed', TG_OP
            USING HINT = 'Release the hold instead.';
    END IF;
    IF NEW.id IS DISTINCT FROM OLD.id
       OR NEW.wallet_id IS DISTINCT FROM OLD.wallet_id
       OR NEW.session_id IS DISTINCT FROM OLD.session_id
       OR NEW.amount IS DISTINCT FROM OLD.amount
       OR NEW.idempotency_key IS DISTINCT FROM OLD.idempotency_key
       OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION 'wallet_holds: id, wallet_id, session_id, amount, idempotency_key and created_at are immutable'
            USING HINT = 'Place a new hold instead.';
    END IF;
    IF NEW.consumed < OLD.consumed THEN
        RAISE EXCEPTION 'wallet_holds: consumed may only rise (% -> %)', OLD.consumed, NEW.consumed;
    END IF;
    IF OLD.released_at IS NOT NULL THEN
        IF NEW.released_at IS DISTINCT FROM OLD.released_at THEN
            RAISE EXCEPTION 'wallet_holds: released_at is set once and never changed';
        END IF;
        IF NEW.consumed <> OLD.consumed THEN
            RAISE EXCEPTION 'wallet_holds: a released hold cannot be consumed';
        END IF;
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER wallet_holds_guard
    BEFORE UPDATE OR DELETE ON wallet_holds
    FOR EACH ROW EXECUTE FUNCTION guard_wallet_hold_change();
CREATE TRIGGER wallet_holds_no_truncate
    BEFORE TRUNCATE ON wallet_holds
    FOR EACH STATEMENT EXECUTE FUNCTION guard_wallet_hold_change();

-- +goose Down

DROP TRIGGER IF EXISTS wallet_holds_no_truncate ON wallet_holds;
DROP TRIGGER IF EXISTS wallet_holds_guard ON wallet_holds;
DROP FUNCTION IF EXISTS guard_wallet_hold_change();
