package sessions

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/alerts"
	"github.com/enebula/charge/internal/db"
)

const (
	// maxOrphanAttempts bounds the RemoteStops sent for one orphan
	// transaction (counted durably in charger_events); maxOrphansPerPass
	// bounds the orphans handled in one pass.
	maxOrphanAttempts = 3
	maxOrphansPerPass = 20
	// orphanStopAction is the charger_events action recording an attempt.
	orphanStopAction = "orphan_remote_stop"
)

// ReconcileInterrupted is one reconciler pass (cmd/api: every
// ReconcileInterval). In order, each step bounded:
//
//  1. adoption: a start_requested or starting session whose tag has a
//     running charger transaction takes it and charges (its
//     StartTransaction callback was lost);
//  2. a session stopping (RemoteStop accepted) for longer than
//     InterruptedGrace with no StopTransaction is interrupted (alert
//     stop_transaction_missing);
//  3. a session interrupted for longer than InterruptedGrace (the charger
//     stayed silent) becomes reconciliation_pending (alert
//     reconciliation_pending); its hold stays until staff resolve it or the
//     charger's StopTransaction settles it;
//  4. orphan transactions (R105): a charger transaction still running that
//     no session in charging, stop_requested, stopping or interrupted holds
//     (and that no session waiting to start is about to adopt) is asked to
//     stop: alert orphan_transaction, then RemoteStop from the service's own
//     goroutine, at most maxOrphanAttempts times per transaction and
//     maxOrphansPerPass transactions per pass. A session completed as
//     lost_contact does not count: its charger said the connector is free.
//
// It returns how many sessions or transactions it acted on; a failing one is
// logged and skipped and the first error returned after the pass.
func (s *Service) ReconcileInterrupted(ctx context.Context) (int, error) {
	var (
		n     int
		first error
	)
	note := func(id uuid.UUID, err error) {
		if err == nil || ctx.Err() != nil {
			return
		}
		s.log.Error().Err(err).Str("session_id", id.String()).Msg("sessions: reconciler could not handle a session")
		if first == nil {
			first = err
		}
	}

	// 1. Adoption.
	starting, err := s.ids(ctx, `SELECT DISTINCT cs.id FROM charging_sessions cs
		JOIN charging_authorizations a ON a.session_id = cs.id
		JOIN ocpp_transactions t ON t.id_tag = a.id_tag AND t.stopped_at IS NULL
		WHERE cs.state IN ('start_requested', 'starting') ORDER BY cs.id LIMIT $1`, watchBatch)
	if err != nil {
		return 0, err
	}
	for _, id := range starting {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
			adopted, err := s.adoptActive(ctx, tx, id, true)
			if adopted {
				n++
			}
			return err
		})
		s.changedIf(id, err)
		note(id, err)
	}

	cutoff := s.clock.Now().Add(-s.cfg.InterruptedGrace)
	// 2. and 3. Past the grace.
	for _, step := range []struct {
		from, to    State
		kind, about string
	}{
		{StateStopping, StateInterrupted, alertStopMissing,
			"The charger accepted RemoteStop for session %s but sent no StopTransaction within the grace period; the session is interrupted."},
		{StateInterrupted, StateReconciliationPending, alertReconcilePending,
			"Session %s has been interrupted longer than the grace period with no word from its charger; reconcile it (its hold is kept)."},
	} {
		ids, err := s.ids(ctx, `SELECT id FROM charging_sessions WHERE state = $1 AND state_changed_at <= $2
			ORDER BY state_changed_at, id LIMIT $3`, step.from, cutoff, watchBatch)
		if err != nil {
			return n, err
		}
		for _, id := range ids {
			if ctx.Err() != nil {
				return n, ctx.Err()
			}
			err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
				moved, err := move(ctx, tx, id, step.from, step.to, s.clock.Now(), `, power_w = 0`)
				if err != nil || !moved {
					return err
				}
				n++
				return alerts.Raise(ctx, tx, step.kind, sessionSubject(id), fmt.Sprintf(step.about, id))
			})
			s.changedIf(id, err)
			note(id, err)
		}
	}

	// 4. Orphan transactions.
	k, err := s.stopOrphans(ctx)
	n += k
	if err != nil && first == nil {
		first = err
	}
	return n, first
}

type orphan struct {
	txID      int
	chargerID uuid.UUID
	sessionID *uuid.UUID
	attempt   int
}

// stopOrphans is step 4 of ReconcileInterrupted. Only orphans on connected
// chargers are selected (an offline charger cannot be reached and must not
// use up its attempts), least recently attempted first, then oldest, so the
// same rows are not picked every pass; one whose RemoteStop is still in
// flight is skipped. The alert is raised here; the attempt is counted when
// the command was actually sent (stopOrphan).
func (s *Service) stopOrphans(ctx context.Context) (int, error) {
	if s.cmd == nil {
		return 0, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT t.ocpp_tx_id, t.charger_id, a.session_id, att.n
		FROM ocpp_transactions t
		JOIN chargers ch ON ch.id = t.charger_id AND ch.connected
		LEFT JOIN charging_authorizations a ON a.id_tag = t.id_tag
		CROSS JOIN LATERAL (SELECT count(*)::int AS n, max(e.id) AS last FROM charger_events e
			WHERE e.charger_id = t.charger_id AND e.action = $1
			  AND e.payload->>'ocpp_tx_id' = t.ocpp_tx_id::text) att
		WHERE t.stopped_at IS NULL AND att.n < $2
		  AND NOT EXISTS (SELECT 1 FROM charging_sessions cs WHERE cs.ocpp_tx_id = t.ocpp_tx_id
			AND (cs.state IN ('charging', 'stop_requested', 'stopping', 'interrupted')
			     OR (cs.state = 'completed' AND cs.stop_reason = $3)))
		  AND NOT EXISTS (SELECT 1 FROM charging_sessions cs WHERE cs.id = a.session_id
			AND cs.state IN ('start_requested', 'starting') AND cs.ocpp_tx_id IS NULL)
		ORDER BY att.last NULLS FIRST, t.started_at, t.ocpp_tx_id LIMIT $4`,
		orphanStopAction, maxOrphanAttempts, stopReasonLostContact, maxOrphansPerPass)
	if err != nil {
		return 0, fmt.Errorf("sessions: finding orphan transactions: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (orphan, error) {
		var o orphan
		return o, r.Scan(&o.txID, &o.chargerID, &o.sessionID, &o.attempt)
	})
	if err != nil {
		return 0, fmt.Errorf("sessions: finding orphan transactions: %w", err)
	}
	n := 0
	var first error
	for _, o := range list {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		if !s.claimOrphan(o.txID) {
			continue
		}
		o.attempt++
		if err := alerts.Raise(ctx, s.pool, orphanAlert, o.subject(), fmt.Sprintf(
			"Charger %s is running OCPP transaction %d that no charging session bills. The reconciler asks it to stop "+
				"(at most %d times); if it keeps running, stop it on the charger and reconcile.",
			o.chargerID, o.txID, maxOrphanAttempts)); err != nil {
			s.releaseOrphan(o.txID)
			s.log.Error().Err(err).Int("ocpp_tx_id", o.txID).Msg("sessions: could not raise an orphan alert")
			if first == nil {
				first = err
			}
			continue
		}
		if s.spawn(o.key(), func() { defer s.releaseOrphan(o.txID); s.stopOrphan(o) }) {
			n++
		} else {
			s.releaseOrphan(o.txID)
		}
	}
	return n, first
}

func (o orphan) key() uuid.UUID {
	if o.sessionID != nil {
		return *o.sessionID
	}
	return uuid.Nil
}

func (o orphan) subject() string {
	if o.sessionID != nil {
		return sessionSubject(*o.sessionID)
	}
	return fmt.Sprintf("ocpp_transaction:%d", o.txID)
}

// stopOrphan sends one RemoteStop for an orphan transaction and counts the
// attempt (durably, so the bound survives restarts) unless the gateway
// answered that the charger is not connected: then nothing was sent. No
// session state changes: the charger's StopTransaction is recorded by the
// gateway (and settles a reconciliation_pending session).
func (s *Service) stopOrphan(o orphan) {
	ctx, cancel := context.WithTimeout(s.base, s.cfg.OCPPCommandTimeout+cmdGrace)
	err := s.command(o.key(), func() error { return s.cmd.RemoteStop(ctx, o.chargerID, o.txID) })
	cancel()
	l := s.log.With().Str("charger_id", o.chargerID.String()).Int("ocpp_tx_id", o.txID).Int("attempt", o.attempt).Logger()
	out := classify(err)
	if out == outcomeOffline {
		l.Warn().Err(err).Msg("sessions: orphan transaction's charger is offline; attempt not counted")
		return
	}
	wctx, wcancel := s.writeCtx()
	defer wcancel()
	if werr := s.recordOrphanAttempt(wctx, o, err); werr != nil {
		l.Error().Err(werr).Msg("sessions: could not record an orphan stop attempt")
	}
	if err != nil {
		l.Warn().Err(err).Msg("sessions: RemoteStop for an orphan transaction not accepted")
		return
	}
	l.Info().Msg("sessions: RemoteStop for an orphan transaction accepted")
}

// recordOrphanAttempt writes the attempt as a charger event.
func (s *Service) recordOrphanAttempt(ctx context.Context, o orphan, cmdErr error) error {
	outcome := "accepted"
	switch classify(cmdErr) {
	case outcomeRejected:
		outcome = "rejected"
	case outcomeTimeout:
		outcome = "no_answer"
	case outcomeNotSent:
		outcome = "not_sent"
	}
	payload, err := json.Marshal(map[string]any{"ocpp_tx_id": o.txID, "attempt": o.attempt, "outcome": outcome})
	if err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO charger_events (charger_id, charger_identity, direction, action, payload,
			session_id, simulated)
		SELECT id, identity, 'out', $2, $3, $4, is_simulated FROM chargers WHERE id = $1`,
		o.chargerID, orphanStopAction, payload, o.sessionID); err != nil {
		return fmt.Errorf("sessions: recording orphan stop: %w", err)
	}
	return nil
}
