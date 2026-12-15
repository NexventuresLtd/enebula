package ocpp

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/core"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/types"

	"github.com/enebula/charge/internal/db"
)

// OnStartTransaction (R82). In one database transaction:
//
//  1. a replay (same charger, connector, idTag, timestamp and meterStart:
//     a charger re-sending a queued message) gets the transaction id it got
//     the first time, Accepted, and the sink is not called again;
//  2. otherwise the idTag must have an unexpired authorization for this
//     charger AND connector, and must not already be in an open transaction
//     (ConcurrentTx); else the answer is Invalid/ConcurrentTx with a freshly
//     allocated (never recorded) transaction id, as OCPP 1.6 requires an id
//     in every answer: the charger will stop that transaction, and its
//     StopTransaction finds no transaction (answered normally, no sink call);
//  3. an accepted start is recorded in ocpp_transactions (the unique key
//     settles concurrent duplicates: exactly one row, one sink call).
//
// The sink hears about it only after the commit.
func (v *v16) OnStartTransaction(key string, req *core.StartTransactionRequest) (conf *core.StartTransactionConfirmation, err error) {
	defer v.recovered("StartTransaction", &err)
	c, ctx, end, err := v.begin(key, "StartTransaction")
	if err != nil {
		return nil, err
	}
	defer end()
	if c.bootRejected.Load() {
		return nil, errBootRejected()
	}
	startedAt := req.Timestamp.UTC()
	meterStart := int64(req.MeterStart)
	tag := req.IdTag

	var (
		txID     int
		status   = types.AuthorizationStatusAccepted
		notify   bool
		validTag = idTagFormat.MatchString(tag)
	)
	err = db.WithTx(ctx, v.g.pool, func(tx pgx.Tx) error {
		notify = false
		// 1. A duplicate is answered first, whatever the tag's state now
		// (used or expired): Invalid would make the charger stop a
		// legitimate session.
		replay, err := v.g.startReplay(ctx, tx, c, req.ConnectorId, tag, startedAt, meterStart, validTag)
		if err != nil || replay != 0 {
			txID, status = replay, types.AuthorizationStatusAccepted
			return err
		}
		// 2. Only a new transaction is authorized.
		if hook := testHookBeforeStartAuth.Load(); hook != nil {
			(*hook)()
		}
		ok, err := v.g.tagAuthorized(ctx, tx, c, tag, req.ConnectorId)
		if err != nil {
			return err
		}
		if ok {
			if hook := testHookBeforeStartBusy.Load(); hook != nil {
				(*hook)()
			}
			var busy bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ocpp_transactions
				WHERE charger_id = $1 AND id_tag = $2 AND stopped_at IS NULL)`, c.chargerID, tag).Scan(&busy); err != nil {
				return err
			}
			if busy {
				ok, status = false, types.AuthorizationStatusConcurrentTx
			}
		} else {
			status = types.AuthorizationStatusInvalid
		}
		if !ok {
			// Before ANY refusal, look for the original once more: a
			// duplicate whose original committed after step 1 (and whose
			// tag the sink may or may not have marked used yet) must still
			// be answered Accepted with the original's id, whichever
			// statement order the race produced. Each lookup is a new
			// READ COMMITTED statement.
			replay, err := v.g.startReplay(ctx, tx, c, req.ConnectorId, tag, startedAt, meterStart, validTag)
			if err != nil {
				return err
			}
			if replay != 0 {
				txID, status = replay, types.AuthorizationStatusAccepted
				return nil
			}
		}
		if !ok {
			return tx.QueryRow(ctx, `SELECT nextval('ocpp_transaction_seq')`).Scan(&txID)
		}
		status = types.AuthorizationStatusAccepted
		err = tx.QueryRow(ctx, `INSERT INTO ocpp_transactions (charger_id, connector_no, id_tag, meter_start_wh, started_at)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT ON CONSTRAINT ocpp_transactions_start_key DO NOTHING
			RETURNING ocpp_tx_id`, c.chargerID, req.ConnectorId, tag, meterStart, startedAt).Scan(&txID)
		if errors.Is(err, pgx.ErrNoRows) {
			// A concurrent duplicate committed first: answer its id.
			return tx.QueryRow(ctx, `SELECT ocpp_tx_id FROM ocpp_transactions WHERE charger_id = $1 AND connector_no = $2
				AND id_tag = $3 AND started_at = $4 AND meter_start_wh = $5`,
				c.chargerID, req.ConnectorId, tag, startedAt, meterStart).Scan(&txID)
		}
		if err != nil {
			return err
		}
		notify = true
		return nil
	})
	if err != nil {
		v.g.log.Error().Err(err).Msg("ocpp: could not store StartTransaction")
		return nil, errStore()
	}
	if notify {
		st := StartTx{ChargerID: c.chargerID, ConnectorNo: req.ConnectorId, IDTag: tag,
			MeterStartWh: meterStart, At: startedAt, OCPPTxID: txID}
		v.g.callSink("OnTransactionStarted", c.chargerID, func(ctx context.Context) error {
			return v.g.sink.OnTransactionStarted(ctx, st)
		})
	}
	return core.NewStartTransactionConfirmation(types.NewIdTagInfo(status), txID), nil
}

// OnStopTransaction records the first stop of a known transaction of this
// charger and tells the sink; a replay (already stopped) or an unknown id is
// answered normally and changes nothing. transactionData samples are stored
// as meter values (deduplicated) without sink calls: the stop carries the
// final reading. A stop timestamp before the start (a charger clock reset) is
// stored as the start time, so the row stays valid and the charger is never
// refused forever.
func (v *v16) OnStopTransaction(key string, req *core.StopTransactionRequest) (conf *core.StopTransactionConfirmation, err error) {
	defer v.recovered("StopTransaction", &err)
	c, ctx, end, err := v.begin(key, "StopTransaction")
	if err != nil {
		return nil, err
	}
	defer end()
	if c.bootRejected.Load() {
		return nil, errBootRejected()
	}
	reason := string(req.Reason)
	if reason == "" {
		reason = string(core.ReasonLocal) // OCPP 1.6: an omitted reason means Local
	}
	stoppedAt := req.Timestamp.UTC()
	var (
		stop   StopTx
		notify bool
		anom   bool
	)
	err = db.WithTx(ctx, v.g.pool, func(tx pgx.Tx) error {
		notify, anom = false, false
		var (
			connectorNo int
			startedAt   time.Time
			meterStart  int64
			stopped     *time.Time
		)
		err := tx.QueryRow(ctx, `SELECT connector_no, started_at, meter_start_wh, stopped_at FROM ocpp_transactions
			WHERE ocpp_tx_id = $1 AND charger_id = $2 FOR UPDATE`, req.TransactionId, c.chargerID).
			Scan(&connectorNo, &startedAt, &meterStart, &stopped)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // unknown (or another charger's): recorded in charger_events only
		}
		if err != nil {
			return err
		}
		if len(req.TransactionData) > 0 {
			if _, err := v.g.storeMeterValues(ctx, tx, c, connectorNo, &req.TransactionId, req.TransactionData); err != nil {
				return err
			}
		}
		if stopped != nil {
			return nil // replay
		}
		at := stoppedAt
		if at.Before(startedAt) {
			at = startedAt
		}
		if _, err := tx.Exec(ctx, `UPDATE ocpp_transactions SET stopped_at = $2, meter_stop_wh = $3, stop_reason = $4
			WHERE ocpp_tx_id = $1`, req.TransactionId, at, int64(req.MeterStop), reason); err != nil {
			return err
		}
		anom = int64(req.MeterStop) < meterStart
		stop = StopTx{ChargerID: c.chargerID, OCPPTxID: req.TransactionId, MeterStopWh: int64(req.MeterStop),
			Reason: reason, At: at}
		notify = true
		return nil
	})
	if err != nil {
		v.g.log.Error().Err(err).Msg("ocpp: could not store StopTransaction")
		return nil, errStore()
	}
	if anom {
		v.g.events.add(eventRow{chargerID: &c.chargerID, identity: c.identity, direction: "in", action: "meter_anomaly",
			payload:   mustJSON(map[string]any{"ocpp_tx_id": req.TransactionId, "problem": "meter_stop_below_meter_start"}),
			simulated: c.simulated})
	}
	if notify {
		v.g.callSink("OnTransactionStopped", c.chargerID, func(ctx context.Context) error {
			return v.g.sink.OnTransactionStopped(ctx, stop)
		})
	}
	return core.NewStopTransactionConfirmation(), nil
}

// OnMeterValues stores the energy and power readings (deduplicated by the
// charger_meter_values key, so a replay stores nothing new) and tells the
// sink about each new energy reading of a known transaction: the message's
// transactionId if it is this charger's, else the open transaction of the
// connector. Old timestamps are accepted as they are.
func (v *v16) OnMeterValues(key string, req *core.MeterValuesRequest) (conf *core.MeterValuesConfirmation, err error) {
	defer v.recovered("MeterValues", &err)
	c, ctx, end, err := v.begin(key, "MeterValues")
	if err != nil {
		return nil, err
	}
	defer end()
	if c.bootRejected.Load() {
		return nil, errBootRejected()
	}
	var samples []MeterSample
	err = db.WithTx(ctx, v.g.pool, func(tx pgx.Tx) error {
		txID, err := v.g.meterTransaction(ctx, tx, c, req.ConnectorId, req.TransactionId)
		if err != nil {
			return err
		}
		samples, err = v.g.storeMeterValues(ctx, tx, c, req.ConnectorId, txID, req.MeterValue)
		return err
	})
	if err != nil {
		v.g.log.Error().Err(err).Msg("ocpp: could not store MeterValues")
		return nil, errStore()
	}
	for _, s := range samples {
		v.g.callSink("OnMeter", c.chargerID, func(ctx context.Context) error { return v.g.sink.OnMeter(ctx, s) })
	}
	return core.NewMeterValuesConfirmation(), nil
}

// meterTransaction resolves the transaction meter values belong to (nil:
// none known). A transactionId that is not this charger's is not trusted.
func (g *Gateway) meterTransaction(ctx context.Context, tx pgx.Tx, c *conn, connectorNo int, given *int) (*int, error) {
	var id int
	var err error
	if given != nil {
		err = tx.QueryRow(ctx, `SELECT ocpp_tx_id FROM ocpp_transactions WHERE ocpp_tx_id = $1 AND charger_id = $2`,
			*given, c.chargerID).Scan(&id)
	} else if connectorNo > 0 {
		err = tx.QueryRow(ctx, `SELECT ocpp_tx_id FROM ocpp_transactions WHERE charger_id = $1 AND connector_no = $2
			AND stopped_at IS NULL ORDER BY started_at DESC, ocpp_tx_id DESC LIMIT 1`, c.chargerID, connectorNo).Scan(&id)
	} else {
		return nil, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// storeMeterValues inserts the usable readings of values and returns, for a
// known transaction, one sample per meterValue whose energy reading is new.
func (g *Gateway) storeMeterValues(ctx context.Context, tx pgx.Tx, c *conn, connectorNo int, txID *int,
	values []types.MeterValue) ([]MeterSample, error) {
	var out []MeterSample
	for _, mv := range values {
		if mv.Timestamp == nil {
			continue
		}
		at := mv.Timestamp.UTC()
		var (
			energy, power   int64
			newEnergy, seen bool
		)
		for _, sv := range mv.SampledValue {
			r, ok := parseSampledValue(sampledValue{Value: sv.Value, Measurand: string(sv.Measurand), Unit: string(sv.Unit),
				Phase: string(sv.Phase), Location: string(sv.Location), Format: string(sv.Format)})
			if !ok {
				continue
			}
			tag, err := tx.Exec(ctx, `INSERT INTO charger_meter_values
				(charger_id, connector_no, ocpp_tx_id, sampled_at, measurand, value, unit, simulated)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
				ON CONFLICT ON CONSTRAINT charger_meter_values_dedupe DO NOTHING`,
				c.chargerID, connectorNo, txID, at, r.measurand, r.value, r.unit, c.simulated)
			if err != nil {
				return nil, err
			}
			switch r.measurand {
			case measurandEnergy:
				if !seen {
					energy, seen, newEnergy = r.value, true, tag.RowsAffected() == 1
				}
			case measurandPower:
				power = r.value
			}
		}
		if txID != nil && seen && newEnergy {
			out = append(out, MeterSample{ChargerID: c.chargerID, ConnectorNo: connectorNo, OCPPTxID: *txID,
				EnergyWh: energy, PowerW: power, At: at})
		}
	}
	return out, nil
}

// testHookBeforeStartAuth, when set, runs between a StartTransaction's
// duplicate lookup and its authorization. Tests only.
var testHookBeforeStartAuth atomic.Pointer[func()]

// testHookBeforeStartBusy, when set, runs after the tag check passed and
// before the busy-connector query. Tests only.
var testHookBeforeStartBusy atomic.Pointer[func()]

// startReplay returns the transaction id of an earlier StartTransaction with
// the same charger, connector, idTag, timestamp and meterStart (0: none).
func (g *Gateway) startReplay(ctx context.Context, tx pgx.Tx, c *conn, connectorNo int, tag string,
	startedAt time.Time, meterStart int64, validTag bool) (int, error) {
	if !validTag { // never stored
		return 0, nil
	}
	var id int
	err := tx.QueryRow(ctx, `SELECT ocpp_tx_id FROM ocpp_transactions WHERE charger_id = $1 AND connector_no = $2
		AND id_tag = $3 AND started_at = $4 AND meter_start_wh = $5`,
		c.chargerID, connectorNo, tag, startedAt, meterStart).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return id, err
}
