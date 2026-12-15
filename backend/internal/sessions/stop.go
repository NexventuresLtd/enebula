package sessions

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/alerts"
	"github.com/enebula/charge/internal/audit"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/stations"
)

// Stop asks the charger to stop a charging session. Who may:
//
//   - a customer: only their own session (anyone else's is
//     ErrSessionNotFound, like one that does not exist);
//   - staff holding chargers:control, within their organization scope
//     (stations.ScopeFor; out of scope is ErrSessionNotFound, no permission
//     ErrForbidden);
//   - System (Task 15's auto-stop).
//
// Staff and system stops are written to audit_logs in the same transaction; a
// staff stop of a session already stop_requested too (repeated), so every
// reason given is kept.
//
// charging -> stop_requested (stop_reason = reason) and RemoteStop is sent
// from the service's own goroutine: Accepted -> stopping; Rejected -> back
// to charging (stop_reason cleared); no answer -> retried, then interrupted
// (remoteStop). A session already stop_requested is returned as it is, with
// no second command (a double tap). Any other state is ErrNotStoppable. The
// session ends (completed, settlement) only on the charger's StopTransaction.
func (s *Service) Stop(ctx context.Context, actor Actor, sessionID uuid.UUID, reason StopReason) (Session, error) {
	if !reason.valid() {
		return Session{}, ErrInvalidStopReason
	}
	if s.cmd == nil {
		return Session{}, ErrChargingUnavailable
	}
	if !actor.system && !actor.isCustomer() && !identity.Can(actor.principal.Role, identity.PermChargersControl) {
		return Session{}, ErrForbidden
	}
	var (
		send, held bool
		chargerID  uuid.UUID
		txID       int
	)
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		send, held = false, false
		var (
			state  State
			owner  uuid.UUID
			org    uuid.UUID
			ocppTx *int
		)
		err := tx.QueryRow(ctx, `SELECT cs.state, cs.user_id, s.organization_id, ch.id, cs.ocpp_tx_id
			FROM charging_sessions cs
			JOIN connectors cn ON cn.id = cs.connector_id
			JOIN chargers ch ON ch.id = cn.charger_id
			JOIN stations s ON s.id = ch.station_id
			WHERE cs.id = $1 FOR UPDATE OF cs`, sessionID).Scan(&state, &owner, &org, &chargerID, &ocppTx)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSessionNotFound
		}
		if err != nil {
			return fmt.Errorf("sessions: locking session: %w", err)
		}
		if !actor.may(owner, org) {
			return ErrSessionNotFound
		}
		switch state {
		case StateStopRequested:
			if actor.system || actor.isCustomer() {
				return nil
			}
			detail := map[string]any{"reason": string(reason), "via": "staff", "repeated": true}
			if actor.note != "" {
				detail["note"] = actor.note
			}
			return audit.Write(ctx, tx, actor.principal.UserID, "session.stop", sessionSubject(sessionID), detail)
		case StateCharging:
		default:
			return ErrNotStoppable
		}
		if ocppTx == nil {
			return fmt.Errorf("sessions: charging session %s has no OCPP transaction", sessionID)
		}
		txID = *ocppTx
		if actor.system {
			ok, err := s.autoStopAllowed(ctx, tx, sessionID)
			if err != nil {
				return err
			}
			if !ok {
				held = true
				return nil
			}
		}
		if _, err := move(ctx, tx, sessionID, StateCharging, StateStopRequested, s.clock.Now(),
			`, stop_reason = $5`, string(reason)); err != nil {
			return err
		}
		send = true
		if actor.isCustomer() {
			return nil
		}
		detail := map[string]string{"reason": string(reason), "via": "staff"}
		if actor.note != "" {
			detail["note"] = actor.note
		}
		if actor.system {
			// "at" (the injected clock) times the automatic-stop backoff.
			detail["via"], detail["at"] = "system", s.clock.Now().Format(time.RFC3339Nano)
		}
		return audit.Write(ctx, tx, actor.principal.UserID, "session.stop", sessionSubject(sessionID), detail)
	})
	if err != nil {
		return Session{}, err
	}
	if held {
		return Session{}, errAutoStopHeld
	}
	if send {
		s.changed(sessionID)
		s.sendStop(sessionID, chargerID, txID, false)
	}
	return s.load(ctx, s.pool, sessionID)
}

// errAutoStopHeld: an automatic stop was not asked now (backoff, or the cap
// was reached). Only the system actor gets it.
var errAutoStopHeld = errors.New("sessions: automatic stop held back")

// autoStopAllowed decides an automatic (system) stop of a charging session
// (R109): the first is asked at once; after n of them the next waits
// autoStopBackoff·2^(n-1), at most ReconcileInterval, since the last; after
// autoStopCap of them no more are asked and one
// remote_stop_rejected_persistent alert is raised. The asks are counted from
// the system session.stop audit rows of the session (audit_logs_target_idx,
// so the count reads a few rows and survives restarts). Customer and staff
// stops are never held.
func (s *Service) autoStopAllowed(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID) (bool, error) {
	var (
		n    int
		last *time.Time
	)
	if err := tx.QueryRow(ctx, `SELECT count(*), max((detail->>'at')::timestamptz) FROM audit_logs
		WHERE target = $1 AND action = 'session.stop' AND actor_id IS NULL AND detail->>'via' = 'system'`,
		sessionSubject(sessionID)).Scan(&n, &last); err != nil {
		return false, fmt.Errorf("sessions: counting automatic stops: %w", err)
	}
	if n >= autoStopCap {
		return false, alerts.Raise(ctx, tx, alertStopPersistent, sessionSubject(sessionID), fmt.Sprintf(
			"Session %s was asked to stop automatically %d times and is still charging; no more automatic stops "+
				"will be sent. Stop it on the charger or from the console.", sessionID, autoStopCap))
	}
	if n == 0 || last == nil {
		return true, nil
	}
	wait := s.cfg.ReconcileInterval
	if n-1 < 30 {
		wait = min(autoStopBackoff<<(n-1), wait)
	}
	return !s.clock.Now().Before(last.Add(wait)), nil
}

// may reports whether the actor may act on a session of owner at a station
// of org.
func (a Actor) may(owner, org uuid.UUID) bool {
	switch {
	case a.system:
		return true
	case a.isCustomer():
		return owner == a.principal.UserID
	}
	sc := stations.ScopeFor(a.principal)
	if sc.All() {
		return true
	}
	o, ok := sc.Org()
	return ok && o == org
}

// sendStop starts the RemoteStop loop for a stop_requested session from the
// service's own goroutine, unless one is already running for it, and
// reports whether it started one. recheck makes the loop confirm the session
// is still stop_requested first (the watchdog's list may be older than a
// loop that just finished).
func (s *Service) sendStop(sessionID, chargerID uuid.UUID, txID int, recheck bool) bool {
	if !s.claimStop(sessionID) {
		return false
	}
	if !s.spawn(sessionID, func() {
		defer s.releaseStop(sessionID)
		if recheck {
			if still, err := s.inState(sessionID, StateStopRequested); err != nil || !still {
				return
			}
		}
		s.remoteStop(sessionID, chargerID, txID)
	}) {
		s.releaseStop(sessionID)
		s.log.Warn().Str("session_id", sessionID.String()).Msg("sessions: shutting down, RemoteStop not sent")
		return false
	}
	return true
}

// remoteStop sends RemoteStop and records the answer:
//
//   - Accepted: stop_requested -> stopping (completed only on the charger's
//     StopTransaction);
//   - Rejected: back to charging, stop_reason cleared, alert
//     remote_stop_rejected (the watchdog asks again while a limit holds);
//   - no answer (timeout, offline, a panicking commander: the outcome is
//     unknown, R90): tried stopTries times, stopRetryDelay apart, while the
//     session is still stop_requested; after the last unanswered try it is
//     interrupted (alert remote_stop_unanswered), keeping its stop_reason so
//     the stop is asked again if the charger comes back charging;
//   - not sent at all: back to charging.
func (s *Service) remoteStop(sessionID, chargerID uuid.UUID, txID int) {
	l := s.log.With().Str("session_id", sessionID.String()).Logger()
	for try := 1; ; try++ {
		ctx, cancel := context.WithTimeout(s.base, s.cfg.OCPPCommandTimeout+cmdGrace)
		err := s.command(sessionID, func() error { return s.cmd.RemoteStop(ctx, chargerID, txID) })
		cancel()

		out := classify(err)
		if (out == outcomeTimeout || out == outcomeOffline) && try < stopTries {
			l.Warn().Err(err).Int("try", try).Msg("sessions: RemoteStop not confirmed; trying again")
			if !s.retryWait(s.base, stopRetryDelay) {
				return // shutting down: the watchdog resumes the loop after a restart
			}
			if still, err := s.inState(sessionID, StateStopRequested); err != nil || !still {
				if err != nil {
					l.Error().Err(err).Msg("sessions: could not read the session before retrying RemoteStop")
				}
				return
			}
			continue
		}
		if err := s.recordStop(sessionID, out, err); err != nil {
			l.Error().Err(err).Msg("sessions: could not record the RemoteStop outcome")
		}
		return
	}
}

// inState reports whether the session is in state.
func (s *Service) inState(id uuid.UUID, state State) (bool, error) {
	ctx, cancel := s.writeCtx()
	defer cancel()
	var cur State
	if err := s.pool.QueryRow(ctx, `SELECT state FROM charging_sessions WHERE id = $1`, id).Scan(&cur); err != nil {
		return false, err
	}
	return cur == state, nil
}

// recordStop records RemoteStop's final outcome, in one transaction with its
// alert.
func (s *Service) recordStop(sessionID uuid.UUID, out outcome, cmdErr error) error {
	ctx, cancel := s.writeCtx()
	defer cancel()
	now := s.clock.Now()
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		switch out {
		case outcomeAccepted:
			_, err := move(ctx, tx, sessionID, StateStopRequested, StateStopping, now, "")
			return err
		case outcomeRejected:
			moved, err := move(ctx, tx, sessionID, StateStopRequested, StateCharging, now, `, stop_reason = NULL`)
			if err != nil || !moved {
				return err
			}
			return alerts.Raise(ctx, tx, alertStopRejected, sessionSubject(sessionID), fmt.Sprintf(
				"The charger rejected RemoteStop for session %s; it is still charging.", sessionID))
		case outcomeTimeout, outcomeOffline:
			moved, err := move(ctx, tx, sessionID, StateStopRequested, StateInterrupted, now, `, power_w = 0`)
			if err != nil || !moved {
				return err
			}
			s.log.Warn().Err(cmdErr).Str("session_id", sessionID.String()).
				Msg("sessions: RemoteStop unanswered after every try; session interrupted")
			return alerts.Raise(ctx, tx, alertStopUnanswered, sessionSubject(sessionID), fmt.Sprintf(
				"RemoteStop for session %s was not answered after %d tries; the session is interrupted and the "+
					"charger may still be charging.", sessionID, stopTries))
		}
		s.log.Error().Err(cmdErr).Str("session_id", sessionID.String()).Msg("sessions: RemoteStop could not be sent")
		_, err := move(ctx, tx, sessionID, StateStopRequested, StateCharging, now, `, stop_reason = NULL`)
		return err
	})
	if err == nil {
		s.changed(sessionID)
	}
	return err
}
