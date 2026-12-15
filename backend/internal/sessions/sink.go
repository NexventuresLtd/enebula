package sessions

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/alerts"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/money"
	"github.com/enebula/charge/internal/ocpp"
)

// *Service is the gateway's SessionSink. Every callback only reads and
// writes the database; commands go out from the service's own goroutines
// (R97).
var _ ocpp.SessionSink = (*Service)(nil)

// ReceiptIssuer issues a completed session's receipt inside the settlement
// transaction (Task 17 implements it); an error rolls the settlement back.
type ReceiptIssuer interface {
	Issue(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID) error
}

// NoReceipts issues nothing. It is wired until Task 17 replaces it.
type NoReceipts struct{}

// Issue does nothing.
func (NoReceipts) Issue(context.Context, pgx.Tx, uuid.UUID) error { return nil }

// Staff alert kinds (notifications.code). The subject is always session:<id>
// for a session, or ocpp_transaction:<n> for a transaction no session holds.
const (
	alertUnbilled           = "unbilled_shortfall"
	alertLostContact        = "lost_contact"
	alertLateStop           = "late_stop_transaction"
	alertStopRejected       = "remote_stop_rejected"
	alertStopPersistent     = "remote_stop_rejected_persistent"
	alertStopUnanswered     = "remote_stop_unanswered"
	alertStopMissing        = "stop_transaction_missing"
	alertReconcilePending   = "reconciliation_pending"
	stopReasonLostContact   = string(StopLostContact)
	ocppStatusFaulted       = "Faulted"
	ocppStatusCharging      = "Charging"
	ocppStatusSuspendedEV   = "SuspendedEV"
	ocppStatusSuspendedEVSE = "SuspendedEVSE"
)

// OnConnected changes nothing by itself: what a reconnected charger says
// next decides an interrupted session (a queued StopTransaction completes
// it, a meter sample or Charging status resumes it, Available with no
// transaction completes it as lost_contact; silence past InterruptedGrace
// makes it reconciliation_pending).
func (s *Service) OnConnected(_ context.Context, chargerID uuid.UUID) error {
	s.log.Debug().Str("charger_id", chargerID.String()).Msg("sessions: charger connected")
	return nil
}

// OnDisconnected interrupts every charging, stop_requested or stopping
// session on the charger: it can no longer be metered or stopped. Each move
// is guarded by the state it leaves.
func (s *Service) OnDisconnected(ctx context.Context, chargerID uuid.UUID) error {
	_, err := s.interruptWhere(ctx, `cn.charger_id = $1`, chargerID)
	return err
}

// interruptWhere moves the active sessions matching cond to interrupted.
func (s *Service) interruptWhere(ctx context.Context, cond string, args ...any) (int, error) {
	type row struct {
		id    uuid.UUID
		state State
	}
	rows, err := s.pool.Query(ctx, `SELECT cs.id, cs.state FROM charging_sessions cs
		JOIN connectors cn ON cn.id = cs.connector_id JOIN chargers ch ON ch.id = cn.charger_id
		WHERE cs.state IN ('charging', 'stop_requested', 'stopping') AND `+cond+`
		ORDER BY cs.id LIMIT 500`, args...)
	if err != nil {
		return 0, fmt.Errorf("sessions: finding sessions to interrupt: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		return x, r.Scan(&x.id, &x.state)
	})
	if err != nil {
		return 0, fmt.Errorf("sessions: finding sessions to interrupt: %w", err)
	}
	n := 0
	for _, x := range list {
		moved, err := move(ctx, s.pool, x.id, x.state, StateInterrupted, s.clock.Now(), `, power_w = 0`)
		if err != nil {
			return n, err
		}
		if moved {
			n++
			s.changed(x.id)
			s.log.Warn().Str("session_id", x.id.String()).Msg("sessions: charger lost; session interrupted")
		}
	}
	return n, nil
}

// OnStatus reacts to a connector status (connectorNo 0: the whole charger):
//
//   - Faulted: each charging session there is stopped (charger_fault), from
//     the service's own goroutine;
//   - Charging, SuspendedEV or SuspendedEVSE on a connector whose session is
//     interrupted: the charger is back and still charging, so it resumes.
//
// Available is NOT acted on here: chargers often report Available on
// reconnect before flushing a queued StopTransaction, which must settle the
// session from its real final reading. The watchdog completes an interrupted
// session as lost_contact only once its connector has stayed Available for
// lostContactDefer with no StopTransaction (R110).
func (s *Service) OnStatus(ctx context.Context, chargerID uuid.UUID, connectorNo int, status, _ string, _ time.Time) error {
	cond := `cn.charger_id = $1 AND ($2 = 0 OR cn.connector_no = $2)`
	switch status {
	case ocppStatusFaulted:
		ids, err := s.sessionsWhere(ctx, StateCharging, cond, chargerID, connectorNo)
		if err != nil {
			return err
		}
		for _, id := range ids {
			s.autoStop(id, StopChargerFault)
		}
	case ocppStatusCharging, ocppStatusSuspendedEV, ocppStatusSuspendedEVSE:
		if connectorNo == 0 {
			return nil
		}
		ids, err := s.sessionsWhere(ctx, StateInterrupted, cond, chargerID, connectorNo)
		if err != nil {
			return err
		}
		for _, id := range ids {
			var reason StopReason
			err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
				reason = ""
				l, ok, err := lockLive(ctx, tx, id)
				if err != nil || !ok || l.state != StateInterrupted {
					return err
				}
				if err := s.resume(ctx, tx, &l, s.clock.Now()); err != nil {
					return err
				}
				reason = s.limitReason(l, s.clock.Now(), false)
				return nil
			})
			if err != nil {
				return err
			}
			s.changed(id)
			if reason != "" {
				s.autoStop(id, reason)
			}
		}
	}
	return nil
}

// lostContactWhere selects interrupted sessions whose connected charger has
// reported their connector Available since the interruption, continuously
// (status_updated_at moves on every status) up to $1.
const lostContactWhere = `cs.state = 'interrupted' AND ch.connected AND cn.ocpp_status = 'Available'
	AND cn.status_updated_at >= cs.state_changed_at AND cn.status_updated_at <= $1`

// sessionsWhere lists the ids of sessions in state matching cond.
func (s *Service) sessionsWhere(ctx context.Context, state State, cond string, args ...any) ([]uuid.UUID, error) {
	rows, err := s.pool.Query(ctx, `SELECT cs.id FROM charging_sessions cs
		JOIN connectors cn ON cn.id = cs.connector_id
		WHERE cs.state = '`+string(state)+`' AND `+cond+` ORDER BY cs.id LIMIT 500`, args...)
	if err != nil {
		return nil, fmt.Errorf("sessions: listing %s sessions: %w", state, err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("sessions: listing %s sessions: %w", state, err)
	}
	return ids, nil
}

// lostContact completes an interrupted session from its last sample.
func (s *Service) lostContact(ctx context.Context, tx pgx.Tx, l live) error {
	if err := s.settle(ctx, tx, l, l.energy, nil, stopReasonLostContact, true, s.clock.Now()); err != nil {
		return err
	}
	return alerts.Raise(ctx, tx, alertLostContact, sessionSubject(l.id), fmt.Sprintf(
		"Session %s was completed from its last meter reading (%d Wh) after its charger came back with the "+
			"connector available and no transaction. Energy after that reading was not billed.", l.id, l.energy))
}

// OnTransactionStopped is the charger's StopTransaction (ocpp.SessionSink):
// the only way a charging, stop_requested, stopping, interrupted or
// reconciliation_pending session completes with the charger's own final
// reading. It settles in one transaction (settle). The gateway passes on only
// the first StopTransaction of a transaction; a later one for a completed
// session changes nothing (see lateStop).
func (s *Service) OnTransactionStopped(ctx context.Context, st ocpp.StopTx) error {
	var id uuid.UUID
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		id = uuid.Nil
		l, ok, err := s.lockByTx(ctx, tx, st.ChargerID, st.OCPPTxID)
		if err != nil {
			return err
		}
		if !ok {
			s.log.Warn().Str("charger_id", st.ChargerID.String()).Int("ocpp_tx_id", st.OCPPTxID).
				Msg("sessions: StopTransaction for a transaction no session holds")
			return nil
		}
		id = l.id
		return s.stoppedTx(ctx, tx, l, st.MeterStopWh, st.Reason, st.At)
	})
	if err == nil {
		s.changed(id)
	}
	return err
}

// stoppedTx completes the locked session l from the charger's final reading.
func (s *Service) stoppedTx(ctx context.Context, tx pgx.Tx, l live, meterStop int64, reason string, at time.Time) error {
	switch l.state {
	case StateCharging, StateStopRequested, StateStopping, StateInterrupted, StateReconciliationPending:
	case StateCompleted:
		return s.lateStop(ctx, tx, l, meterStop)
	default:
		return nil
	}
	final, problem := finalEnergy(l, meterStop)
	if problem != "" {
		if err := s.meterAnomaly(ctx, tx, l, problem, meterStop); err != nil {
			return err
		}
	}
	var stop *int64
	if meterStop >= 0 {
		stop = &meterStop
	}
	return s.settle(ctx, tx, l, final, stop, reason, false, at)
}

// finalEnergy is the session energy a final register reading gives. A reading
// below the meter start or below the energy already recorded is an anomaly
// (problem names it): the recorded energy stands.
func finalEnergy(l live, meterStop int64) (wh int64, problem string) {
	if l.meterStart == nil {
		return l.energy, ""
	}
	switch e := meterStop - *l.meterStart; {
	case e < 0:
		return l.energy, "meter_stop_below_start"
	case e < l.energy:
		return l.energy, "meter_stop_regression"
	default:
		return e, ""
	}
}

// lateStop: a StopTransaction for a session already completed without one:
// as lost_contact (its charger reported the connector Available before the
// queued stop) or by a staff resolution (admin_settled, admin_released).
// Nothing is billed any more (the hold is released and the
// receipt issued); energy beyond what was billed raises an alert, and so does
// a reading below what staff settled: they may have mistyped it and charged
// the customer too much.
func (s *Service) lateStop(ctx context.Context, tx pgx.Tx, l live, meterStop int64) error {
	if l.stopReason == nil || l.meterStart == nil {
		return nil
	}
	switch *l.stopReason {
	case stopReasonLostContact, stopReasonAdminSettled, stopReasonAdminReleased:
	default:
		return nil
	}
	reported := meterStop - *l.meterStart
	extra := reported - l.energy
	if extra < 0 && *l.stopReason == stopReasonAdminSettled {
		return alerts.Raise(ctx, tx, alertLateStop, sessionSubject(l.id), fmt.Sprintf(
			"Session %s was settled by staff at %d Wh; the charger's StopTransaction arrived later and reports only "+
				"%d Wh. The customer may have been charged too much: check the reading and correct the wallet.",
			l.id, l.energy, reported))
	}
	if extra <= 0 {
		return nil
	}
	return alerts.Raise(ctx, tx, alertLateStop, sessionSubject(l.id), fmt.Sprintf(
		"Session %s was completed as %s; the charger's StopTransaction arrived later and reports %d Wh "+
			"more than was billed. Reconcile with the customer.", l.id, *l.stopReason, extra))
}

// settle completes the locked session l with final energy finalWh, in tx:
//
//  1. cost = money.CostRoundRWF(final energy) (the ticks floored);
//  2. cost minus what the ledger says is billed is taken from the hold
//     (DeductAgainstHold, key session:<id>:settle:<cost>), at most the
//     hold's rest and the balance, so the wallet never goes negative; any
//     shortfall is stored as unbilled_rwf and raises unbilled_shortfall;
//  3. the session moves to completed (stop_reason: the reason asked for
//     when there was one, else the charger's; override forces reason);
//  4. the hold is released;
//  5. the receipt is issued (ReceiptIssuer), in the same transaction.
func (s *Service) settle(ctx context.Context, tx pgx.Tx, l live, finalWh int64, meterStop *int64, reason string,
	override bool, at time.Time) error {
	now := s.clock.Now()
	cost := money.CostRoundRWF(finalWh, l.snap.SellPerKWh)
	billed, err := billedRWF(ctx, tx, l.id)
	if err != nil {
		return err
	}
	var entryID *int64
	if d := cost - billed; d > 0 && l.holdID != nil {
		take, e, err := s.wallet.DeductAgainstHold(ctx, tx, *l.holdID, d, settleKey(l.id, cost))
		if err != nil {
			return fmt.Errorf("sessions: settling: %w", err)
		}
		if take > 0 {
			entryID = &e.ID
			billed += take
		}
	}
	unbilled := max(cost-billed, 0)
	if entryID == nil {
		if err := tx.QueryRow(ctx, `SELECT max(id) FROM wallet_ledger_entries WHERE session_id = $1 AND type = 'charge'`,
			l.id).Scan(&entryID); err != nil {
			return fmt.Errorf("sessions: finding the last charge: %w", err)
		}
	}
	if !override && l.stopReason != nil {
		reason = *l.stopReason
	}
	stoppedAt := at
	if stoppedAt.IsZero() || stoppedAt.After(now) {
		stoppedAt = now
	}
	if l.startedAt != nil && stoppedAt.Before(*l.startedAt) {
		stoppedAt = *l.startedAt
	}
	// The clock is read again: the session is settled no earlier than its last
	// charge was written, so at any instant finance counts that charge either as
	// billed on an unfinished session or as revenue, never as neither.
	moved, err := move(ctx, tx, l.id, l.state, StateCompleted, s.clock.Now(), `, energy_wh = $5, cost_rwf = $6,
		unbilled_rwf = $7, meter_stop_wh = $8, stopped_at = $9, stop_reason = $10, power_w = 0,
		settlement_entry_id = $11`, finalWh, cost, unbilled, meterStop, stoppedAt, reason, entryID)
	if err != nil {
		return err
	}
	if !moved {
		return fmt.Errorf("sessions: session %s left %s under its lock", l.id, l.state)
	}
	if unbilled > 0 {
		if err := alerts.Raise(ctx, tx, alertUnbilled, sessionSubject(l.id), fmt.Sprintf(
			"Session %s cost %d RWF; its hold covered %d RWF, so %d RWF is unbilled.",
			l.id, cost, billed, unbilled)); err != nil {
			return err
		}
	}
	if err := s.releaseHold(ctx, tx, l.id); err != nil {
		return err
	}
	if err := s.rcpt.Issue(ctx, tx, l.id); err != nil {
		return fmt.Errorf("sessions: issuing receipt: %w", err)
	}
	s.log.Info().Str("session_id", l.id.String()).Int64("energy_wh", finalWh).Int64("cost_rwf", cost).
		Int64("unbilled_rwf", unbilled).Msg("sessions: session completed")
	return nil
}
