package sessions

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/db"
)

const (
	// watchdogEvery is RunWatchdog's cadence.
	watchdogEvery = 5 * time.Second
	// stopTries and stopRetryDelay bound an unanswered RemoteStop (R90).
	stopTries      = 3
	stopRetryDelay = 10 * time.Second
	// autoStopCap bounds the automatic (system) stop requests per session
	// (R109); autoStopBackoff is the first wait between them, doubling up to
	// the reconcile interval.
	autoStopCap     = 12
	autoStopBackoff = 5 * time.Second
	// lostContactDefer: an interrupted session whose connector has been
	// Available this long with no StopTransaction is completed as
	// lost_contact (R110).
	lostContactDefer = 45 * time.Second
	// watchBatch bounds each step of a watchdog or reconciler pass.
	watchBatch = 500
)

// RunWatchdog runs CheckLimits every 5 s until ctx ends.
func (s *Service) RunWatchdog(ctx context.Context) {
	s.runEvery(ctx, "watchdog", watchdogEvery, s.CheckLimits)
}

// RunReconciler runs ReconcileInterrupted every `every` until ctx ends.
func (s *Service) RunReconciler(ctx context.Context, every time.Duration) {
	s.runEvery(ctx, "reconciler", every, s.ReconcileInterrupted)
}

func (s *Service) runEvery(ctx context.Context, what string, every time.Duration, pass func(context.Context) (int, error)) {
	ticks := s.watchdogTicks
	if ticks == nil {
		t := time.NewTicker(every)
		defer t.Stop()
		ticks = t.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			n, err := pass(ctx)
			if err != nil && ctx.Err() == nil {
				s.log.Error().Err(err).Str("pass", what).Int("acted", n).Msg("sessions: pass failed")
			}
			if s.afterPass != nil {
				s.afterPass(what, n, err)
			}
		}
	}
}

// CheckLimits is one watchdog pass. In order, each step bounded:
//
//  1. a session whose charger transaction is already stopped (the
//     StopTransaction callback failed) is settled from ocpp_transactions;
//  2. an active session whose charger is not connected (OnDisconnected was
//     missed) is interrupted;
//  3. an interrupted session whose connected charger has reported its
//     connector Available for lostContactDefer (45 s) with no StopTransaction
//     is completed from its last sample as lost_contact (R110);
//  4. a charging session that hit a limit (low balance, MaxSessionMinutes,
//     MaxSessionWh, a Faulted connector) or has a stop pending is stopped,
//     within the automatic-stop backoff and cap (R109);
//  5. a stop_requested session with no RemoteStop loop running (after a
//     restart) gets one.
//
// It returns how many sessions it acted on; a failing session is logged and
// skipped, and the first error is returned after the pass. When ctx ends it
// returns at once.
func (s *Service) CheckLimits(ctx context.Context) (int, error) {
	var (
		n     int
		first error
	)
	note := func(id uuid.UUID, err error) {
		if err == nil || ctx.Err() != nil {
			return
		}
		s.log.Error().Err(err).Str("session_id", id.String()).Msg("sessions: watchdog could not handle a session")
		if first == nil {
			first = err
		}
	}

	// 1. Stopped transactions not settled.
	stopped, err := s.ids(ctx, `SELECT cs.id FROM charging_sessions cs
		JOIN ocpp_transactions t ON t.ocpp_tx_id = cs.ocpp_tx_id
		WHERE cs.state IN ('charging', 'stop_requested', 'stopping', 'interrupted', 'reconciliation_pending')
		  AND t.stopped_at IS NOT NULL ORDER BY cs.id LIMIT $1`, watchBatch)
	if err != nil {
		return 0, err
	}
	for _, id := range stopped {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
			l, ok, err := lockLive(ctx, tx, id)
			if err != nil || !ok || l.txID == nil {
				return err
			}
			var (
				meterStop *int64
				reason    *string
				at        time.Time
			)
			if err := tx.QueryRow(ctx, `SELECT meter_stop_wh, stop_reason, stopped_at FROM ocpp_transactions
				WHERE ocpp_tx_id = $1 AND stopped_at IS NOT NULL`, *l.txID).Scan(&meterStop, &reason, &at); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return nil
				}
				return err
			}
			stop := l.energy
			if meterStop != nil {
				stop = *meterStop
			} else if l.meterStart != nil {
				stop = *l.meterStart + l.energy
			}
			r := ""
			if reason != nil {
				r = *reason
			}
			n++
			return s.stoppedTx(ctx, tx, l, stop, r, at)
		})
		s.changedIf(id, err)
		note(id, err)
	}

	// 2. Chargers that are gone.
	k, err := s.interruptWhere(ctx, `NOT ch.connected`)
	n += k
	if err != nil {
		note(uuid.Nil, err)
	}

	// 3. Lost contact (R110): Available for lostContactDefer, no StopTransaction.
	lost, err := s.ids(ctx, `SELECT cs.id FROM charging_sessions cs
		JOIN connectors cn ON cn.id = cs.connector_id JOIN chargers ch ON ch.id = cn.charger_id
		WHERE `+lostContactWhere+` ORDER BY cs.id LIMIT $2`, s.clock.Now().Add(-lostContactDefer), watchBatch)
	if err != nil {
		return n, err
	}
	for _, id := range lost {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
			l, ok, err := lockLive(ctx, tx, id)
			if err != nil || !ok || l.state != StateInterrupted {
				return err
			}
			var still bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM charging_sessions cs
				JOIN connectors cn ON cn.id = cs.connector_id JOIN chargers ch ON ch.id = cn.charger_id
				WHERE cs.id = $2 AND `+lostContactWhere+`)`, s.clock.Now().Add(-lostContactDefer), id).Scan(&still); err != nil || !still {
				return err
			}
			n++
			return s.lostContact(ctx, tx, l)
		})
		s.changedIf(id, err)
		note(id, err)
	}

	// 4. Limits.
	rows, err := s.pool.Query(ctx, `SELECT `+liveColumns+`, coalesce(cn.ocpp_status, '') = 'Faulted'`+liveFrom+`
		WHERE cs.state = 'charging' ORDER BY cs.started_at, cs.id LIMIT $1`, watchBatch)
	if err != nil {
		return n, fmt.Errorf("sessions: listing charging sessions: %w", err)
	}
	type check struct {
		l       live
		faulted bool
	}
	checks, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (check, error) {
		var c check
		var faulted bool
		l, err := scanLive(faultRow{r, &faulted})
		c.l, c.faulted = l, faulted
		return c, err
	})
	if err != nil {
		return n, fmt.Errorf("sessions: listing charging sessions: %w", err)
	}
	now := s.clock.Now()
	for _, c := range checks {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		if r := s.limitReason(c.l, now, c.faulted); r != "" && s.systemStop(ctx, c.l.id, r) {
			n++
		}
	}

	// 5. Stops whose RemoteStop loop is not running.
	rows, err = s.pool.Query(ctx, `SELECT cs.id, cn.charger_id, cs.ocpp_tx_id FROM charging_sessions cs
		JOIN connectors cn ON cn.id = cs.connector_id
		WHERE cs.state = 'stop_requested' AND cs.ocpp_tx_id IS NOT NULL ORDER BY cs.id LIMIT $1`, watchBatch)
	if err != nil {
		return n, fmt.Errorf("sessions: listing stop_requested sessions: %w", err)
	}
	type pending struct {
		id, chargerID uuid.UUID
		txID          int
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (pending, error) {
		var p pending
		return p, r.Scan(&p.id, &p.chargerID, &p.txID)
	})
	if err != nil {
		return n, fmt.Errorf("sessions: listing stop_requested sessions: %w", err)
	}
	for _, p := range list {
		if s.cmd != nil && s.sendStop(p.id, p.chargerID, p.txID, true) {
			n++
		}
	}
	return n, first
}

// faultRow scans the live columns and one trailing boolean.
type faultRow struct {
	r       pgx.Row
	faulted *bool
}

func (f faultRow) Scan(dest ...any) error { return f.r.Scan(append(dest, f.faulted)...) }

// ids runs a query that returns session ids.
func (s *Service) ids(ctx context.Context, sql string, args ...any) ([]uuid.UUID, error) {
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("sessions: listing sessions: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("sessions: listing sessions: %w", err)
	}
	return out, nil
}
