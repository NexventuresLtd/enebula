-- 0015_receipts_contract: what the receipt resource (R85) needs that 0001 left out.
--
-- subtotal_rwf: the amount before VAT (total - vat); prices are VAT-inclusive.
-- connector_no, station_address, customer_phone_masked, simulated: frozen at
-- issue so a receipt never changes when the station is renamed, the connector
-- is renumbered or the customer changes number. The customer's phone is stored
-- masked only (never the full number).
--
-- unbilled_rwf: the shortfall the wallet could not cover (sessions.unbilled_rwf),
-- printed on the PDF and kept for support; it is not part of the R85 JSON.
--
-- A receipt is immutable once issued: UPDATE, DELETE and TRUNCATE are refused by triggers. There are
-- no receipts before this migration (the issuer was a no-op), so the backfill
-- only keeps the NOT NULL step safe on a database that has some.

-- +goose Up
ALTER TABLE receipts
    ADD COLUMN subtotal_rwf bigint,
    ADD COLUMN connector_no integer,
    ADD COLUMN station_address text NOT NULL DEFAULT '',
    ADD COLUMN customer_phone_masked text NOT NULL DEFAULT '',
    ADD COLUMN simulated boolean NOT NULL DEFAULT false,
    ADD COLUMN unbilled_rwf bigint NOT NULL DEFAULT 0 CONSTRAINT receipts_unbilled_nonnegative CHECK (unbilled_rwf >= 0);

UPDATE receipts r SET subtotal_rwf = r.total_rwf - r.vat_rwf,
    connector_no = coalesce((SELECT cn.connector_no FROM connectors cn WHERE cn.id = r.connector_id), 1);

ALTER TABLE receipts
    ALTER COLUMN subtotal_rwf SET NOT NULL,
    ALTER COLUMN connector_no SET NOT NULL,
    ADD CONSTRAINT receipts_subtotal_nonnegative CHECK (subtotal_rwf >= 0),
    ADD CONSTRAINT receipts_connector_no_positive CHECK (connector_no >= 1),
    ADD CONSTRAINT receipts_total_is_subtotal_plus_vat CHECK (total_rwf = subtotal_rwf + vat_rwf);

-- +goose StatementBegin
CREATE FUNCTION receipts_forbid_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'receipts are immutable once issued (% refused)', TG_OP USING ERRCODE = 'integrity_constraint_violation';
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER receipts_immutable BEFORE UPDATE OR DELETE ON receipts
    FOR EACH ROW EXECUTE FUNCTION receipts_forbid_change();
CREATE TRIGGER receipts_no_truncate BEFORE TRUNCATE ON receipts
    FOR EACH STATEMENT EXECUTE FUNCTION receipts_forbid_change();

-- +goose Down
DROP TRIGGER receipts_no_truncate ON receipts;
DROP TRIGGER receipts_immutable ON receipts;
DROP FUNCTION receipts_forbid_change();
ALTER TABLE receipts
    DROP CONSTRAINT receipts_total_is_subtotal_plus_vat,
    DROP CONSTRAINT receipts_connector_no_positive,
    DROP CONSTRAINT receipts_subtotal_nonnegative,
    DROP COLUMN unbilled_rwf,
    DROP COLUMN simulated,
    DROP COLUMN customer_phone_masked,
    DROP COLUMN station_address,
    DROP COLUMN connector_no,
    DROP COLUMN subtotal_rwf;
