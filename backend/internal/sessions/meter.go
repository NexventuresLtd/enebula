package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/money"
	"github.com/enebula/charge/internal/ocpp"
	"github.com/enebula/charge/internal/tariff"
)

// live is a session as metering, settlement and the watchdog need it.
type live struct {
	id, chargerID uuid.UUID
	connectorNo   int
	state         State
	txID          *int
	meterStart    *int64
	energy, cost  int64 // energy_wh; cost_rwf = floor cost of energy so far (tick billing)
	stopReason    *string
	snap          tariff.Snapshot
	startedAt     *time.Time
	holdID        *uuid.UUID // nil when the hold is released (or missing)
	holdLeft      int64      // hold amount - consumed
	balance       int64      // the wallet's balance (unlocked read)
}

// remaining is what the session can still be charged: the hold's rest,
// never more than the wallet holds.
func (l live) remaining() int64 {
	if l.holdID == nil {
		return 0
	}
	return max(min(l.holdLeft, l.balance), 0)
}

const liveColumns = `cs.id, cn.charger_id, cn.connector_no, cs.state, cs.ocpp_tx_id, cs.meter_start_wh, cs.energy_wh,
	cs.cost_rwf, cs.stop_reason, cs.tariff_snapshot, cs.started_at, h.id, coalesce(h.amount - h.consumed, 0),
	coalesce(w.balance, 0)`

const liveFrom = `
	FROM charging_sessions cs
	JOIN connectors cn ON cn.id = cs.connector_id
	LEFT JOIN wallet_holds h ON h.session_id = cs.id AND h.released_at IS NULL
	LEFT JOIN wallets w ON w.id = h.wallet_id`

func scanLive(row pgx.Row) (live, error) {
	var (
		l    live
		snap []byte
	)
	if err := row.Scan(&l.id, &l.chargerID, &l.connectorNo, &l.state, &l.txID, &l.meterStart, &l.energy, &l.cost,
		&l.stopReason, &snap, &l.startedAt, &l.holdID, &l.holdLeft, &l.balance); err != nil {
		return live{}, err
	}
	if err := json.Unmarshal(snap, &l.snap); err != nil {
		return live{}, fmt.Errorf("sessions: reading tariff snapshot: %w", err)
	}
	return l, nil
}

// lockLive locks session id's row (FOR UPDATE OF cs) and reads it.
func lockLive(ctx context.Context, tx pgx.Tx, id uuid.UUID) (live, bool, error) {
	l, err := scanLive(tx.QueryRow(ctx, `SELECT `+liveColumns+liveFrom+` WHERE cs.id = $1 FOR UPDATE OF cs`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return live{}, false, nil
	}
	if err != nil {
		return live{}, false, fmt.Errorf("sessions: locking session: %w", err)
	}
	return l, true, nil
}

// lockByTx locks the session that holds the charger's transaction txID. When
// none does, a session still waiting to start whose tag started it adopts it
// first (OnTransactionStarted was lost). ok is false when no session takes
// the transaction.
func (s *Service) lockByTx(ctx context.Context, tx pgx.Tx, chargerID uuid.UUID, txID int) (live, bool, error) {
	find := func() (live, bool, error) {
		l, err := scanLive(tx.QueryRow(ctx, `SELECT `+liveColumns+liveFrom+`
			WHERE cs.ocpp_tx_id = $1 AND cn.charger_id = $2 FOR UPDATE OF cs`, txID, chargerID))
		if errors.Is(err, pgx.ErrNoRows) {
			return live{}, false, nil
		}
		if err != nil {
			return live{}, false, fmt.Errorf("sessions: locking session: %w", err)
		}
		return l, true, nil
	}
	l, ok, err := find()
	if err != nil || ok {
		return l, ok, err
	}
	var sessionID uuid.UUID
	err = tx.QueryRow(ctx, `SELECT a.session_id FROM ocpp_transactions t
		JOIN charging_authorizations a ON a.id_tag = t.id_tag
		WHERE t.ocpp_tx_id = $1 AND t.charger_id = $2`, txID, chargerID).Scan(&sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return live{}, false, nil
	}
	if err != nil {
		return live{}, false, fmt.Errorf("sessions: finding the transaction's session: %w", err)
	}
	adopted, err := s.adoptActive(ctx, tx, sessionID, false)
	if err != nil || !adopted {
		return live{}, false, err
	}
	return find()
}

// tickKey and settleKey are the deterministic ledger keys (R45). A tick is
// keyed by the cumulative floor cost it bills up to, which only grows, so a
// replayed tick finds its own entry; settlement has its own key so it never
// meets a tick's entry for the same figure.
func tickKey(id uuid.UUID, cumulative int64) string {
	return fmt.Sprintf("session:%s:cost:%d", id, cumulative)
}

func settleKey(id uuid.UUID, cost int64) string {
	return fmt.Sprintf("session:%s:settle:%d", id, cost)
}

// billedRWF is what the session's charges have taken from the wallet.
func billedRWF(ctx context.Context, q db.Querier, id uuid.UUID) (int64, error) {
	var n int64
	if err := q.QueryRow(ctx, `SELECT coalesce(-sum(amount), 0)::bigint FROM wallet_ledger_entries
		WHERE session_id = $1 AND type = 'charge'`, id).Scan(&n); err != nil {
		return 0, fmt.Errorf("sessions: reading billed amount: %w", err)
	}
	return n, nil
}

// OnMeter is a new energy reading of a charger transaction (ocpp.SessionSink).
//
// energy = sample - meter_start_wh. A negative energy (a meter reset) or one
// below the energy already recorded (an out-of-order or regressed sample)
// is ignored and recorded as a meter_anomaly event; an equal one (a
// duplicate) is ignored. Otherwise the energy and power are recorded and the
// tick bills the cumulative floor cost (money.CostFloorRWF) minus what is
// already billed, against the session's hold, under the key
// session:<id>:cost:<cumulative floor cost>.
//
// Samples are billed while the session is charging, stop_requested,
// stopping or reconciliation_pending; a sample for an interrupted session
// means the charger is back and charging, so it resumes first. When a charging session hits a limit
// (low balance, duration, energy) or has a stop pending from before an
// interruption, the stop is sent from the service's own goroutine (R97).
func (s *Service) OnMeter(ctx context.Context, m ocpp.MeterSample) error {
	var (
		id     uuid.UUID
		reason StopReason
	)
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		reason = ""
		l, ok, err := s.lockByTx(ctx, tx, m.ChargerID, m.OCPPTxID)
		if err != nil || !ok {
			return err
		}
		id = l.id
		now := s.clock.Now()
		switch l.state {
		case StateCharging, StateStopRequested, StateStopping:
		case StateInterrupted:
			if err := s.resume(ctx, tx, &l, now); err != nil {
				return err
			}
		case StateReconciliationPending:
			// The charger is back and still delivering, but the session
			// cannot resume (the state table): its samples are still billed
			// against the kept hold, and the reconciler's orphan stop
			// (R105) ends the transaction, whose StopTransaction settles it.
		default:
			return nil
		}
		if l.meterStart == nil {
			return fmt.Errorf("sessions: session %s has no meter start", l.id)
		}
		energy := m.EnergyWh - *l.meterStart
		switch {
		case energy < 0:
			return s.meterAnomaly(ctx, tx, l, "meter_below_start", m.EnergyWh)
		case energy < l.energy:
			return s.meterAnomaly(ctx, tx, l, "meter_regression", m.EnergyWh)
		case energy == l.energy:
			if l.state == StateCharging {
				reason = s.limitReason(l, now, false)
			}
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE charging_sessions SET energy_wh = $2, power_w = $3, last_meter_at = $4
			WHERE id = $1`, l.id, energy, max(m.PowerW, 0), now); err != nil {
			return fmt.Errorf("sessions: recording energy: %w", err)
		}
		l.energy = energy
		if err := s.billTo(ctx, tx, &l); err != nil {
			return err
		}
		if l.state == StateCharging {
			reason = s.limitReason(l, now, false)
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.changed(id)
	if reason != "" {
		s.autoStop(id, reason)
	}
	return nil
}

// resume moves an interrupted session back to charging: the charger is
// back and still delivering. A stop asked before the interruption keeps its
// stop_reason, and limitReason asks for it again.
func (s *Service) resume(ctx context.Context, tx pgx.Tx, l *live, now time.Time) error {
	moved, err := move(ctx, tx, l.id, StateInterrupted, StateCharging, now, "")
	if err != nil {
		return err
	}
	if !moved {
		return fmt.Errorf("sessions: session %s left interrupted under its lock", l.id)
	}
	l.state = StateCharging
	return nil
}

// billTo bills the session up to the floor cost of l.energy (one tick).
// cost_rwf records that cumulative floor cost; a tick runs only when it
// grows, so every tick has its own key and a replay bills nothing. The
// amount is what the ledger says is still unbilled; DeductAgainstHold takes
// at most the hold's rest and the balance (never below zero). Whatever it
// could not take is settled (or recorded as unbilled) at the end.
func (s *Service) billTo(ctx context.Context, tx pgx.Tx, l *live) error {
	n := money.CostFloorRWF(l.energy, l.snap.SellPerKWh)
	if n <= l.cost {
		return nil
	}
	billed, err := billedRWF(ctx, tx, l.id)
	if err != nil {
		return err
	}
	if amount := n - billed; amount > 0 {
		if l.holdID == nil {
			s.log.Error().Str("session_id", l.id.String()).Msg("sessions: a metered session has no open hold; the tick is left unbilled")
		} else {
			take, _, err := s.wallet.DeductAgainstHold(ctx, tx, *l.holdID, amount, tickKey(l.id, n))
			if err != nil {
				return fmt.Errorf("sessions: billing a tick: %w", err)
			}
			l.holdLeft -= take
			l.balance -= take
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE charging_sessions SET cost_rwf = $2 WHERE id = $1`, l.id, n); err != nil {
		return fmt.Errorf("sessions: recording cost: %w", err)
	}
	l.cost = n
	return nil
}

// limitReason is why a charging session must stop now, or "": a stop asked
// before an interruption, then low balance (what is left to charge is at
// most LowBalanceStopRWF), duration (MaxSessionMinutes since started_at),
// energy (MaxSessionWh) and a faulted connector. The limits are the tariff
// snapshot's (positive by the schema; never "0 = unlimited").
func (s *Service) limitReason(l live, now time.Time, faulted bool) StopReason {
	if l.stopReason != nil {
		if r := StopReason(*l.stopReason); r.valid() {
			return r
		}
	}
	switch {
	case l.remaining() <= s.cfg.LowBalanceStopRWF:
		return StopLowBalance
	case l.startedAt != nil && !now.Before(l.startedAt.Add(time.Duration(l.snap.MaxSessionMinutes)*time.Minute)):
		return StopMaxDuration
	case l.energy >= l.snap.MaxSessionWh:
		return StopMaxEnergy
	case faulted:
		return StopChargerFault
	}
	return ""
}

// meterAnomaly records an ignored reading as a charger event of the session.
func (s *Service) meterAnomaly(ctx context.Context, tx pgx.Tx, l live, problem string, registerWh int64) error {
	payload, err := json.Marshal(map[string]any{"problem": problem, "register_wh": registerWh,
		"meter_start_wh": l.meterStart, "energy_wh": l.energy, "ocpp_tx_id": l.txID})
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO charger_events (charger_id, charger_identity, direction, action, payload,
			session_id, simulated)
		SELECT id, identity, 'in', 'meter_anomaly', $2, $3, is_simulated FROM chargers WHERE id = $1`,
		l.chargerID, payload, l.id); err != nil {
		return fmt.Errorf("sessions: recording meter anomaly: %w", err)
	}
	s.log.Warn().Str("session_id", l.id.String()).Str("problem", problem).Msg("sessions: meter reading ignored")
	return nil
}

// autoStop asks for a system stop from the service's own goroutine (R97).
func (s *Service) autoStop(id uuid.UUID, reason StopReason) {
	if !s.spawn(id, func() {
		ctx, cancel := s.writeCtx()
		defer cancel()
		s.systemStop(ctx, id, reason)
	}) {
		s.log.Warn().Str("session_id", id.String()).Msg("sessions: shutting down, automatic stop not sent")
	}
}

// systemStop is Stop by the system, logging what cannot be done.
func (s *Service) systemStop(ctx context.Context, id uuid.UUID, reason StopReason) bool {
	_, err := s.Stop(ctx, System, id, reason)
	switch {
	case err == nil:
		s.log.Info().Str("session_id", id.String()).Str("reason", string(reason)).Msg("sessions: automatic stop")
		return true
	case errors.Is(err, ErrNotStoppable), errors.Is(err, errAutoStopHeld):
		return false
	}
	s.log.Error().Err(err).Str("session_id", id.String()).Msg("sessions: automatic stop failed")
	return false
}
