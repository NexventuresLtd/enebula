-- 0014_ocpp_transactions: the OCPP gateway's record of every transaction a
-- charger started and the CSMS accepted (R82).
--
-- ocpp_tx_id is the transactionId sent back in StartTransaction.conf, taken
-- from ocpp_transaction_seq. The unique key is what a charger replays when it
-- re-sends a queued StartTransaction after a reconnect (same connector, idTag,
-- timestamp and meterStart): the replay gets the same id and the session sink
-- is not told twice. stopped_at is set once, by the first StopTransaction;
-- a replayed StopTransaction finds it set and changes nothing.
--
-- meter_stop_wh is stored as reported (a meter reset can make it lower than
-- meter_start_wh; the sessions layer guards energy, never this table).

-- +goose Up
CREATE TABLE ocpp_transactions (
    ocpp_tx_id      integer PRIMARY KEY DEFAULT nextval('ocpp_transaction_seq'),
    charger_id      uuid NOT NULL REFERENCES chargers (id) ON DELETE RESTRICT,
    connector_no    integer NOT NULL CONSTRAINT ocpp_transactions_connector_no_nonnegative CHECK (connector_no >= 0),
    id_tag          text NOT NULL,
    meter_start_wh  bigint NOT NULL CONSTRAINT ocpp_transactions_meter_start_nonnegative CHECK (meter_start_wh >= 0),
    started_at      timestamptz NOT NULL,
    stopped_at      timestamptz,
    meter_stop_wh   bigint,
    stop_reason     text,
    created_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT ocpp_transactions_times_ordered CHECK (stopped_at IS NULL OR stopped_at >= started_at),
    CONSTRAINT ocpp_transactions_start_key UNIQUE (charger_id, connector_no, id_tag, started_at, meter_start_wh)
);
CREATE INDEX ocpp_transactions_active_idx ON ocpp_transactions (charger_id, connector_no) WHERE stopped_at IS NULL;

-- +goose Down
DROP TABLE IF EXISTS ocpp_transactions;
