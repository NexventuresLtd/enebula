package sessions

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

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
// Staff and system stops are written to audit_logs in the same transaction.
//
// charging -> stop_requested (stop_reason = reason) and RemoteStop is sent
// from the service's own goroutine: Accepted -> stopping; Rejected -> back
// to charging (stop_reason cleared); timeout or offline -> stays
// stop_requested (Task 15 retries and reconciles). A session already
// stop_requested is returned as it is, with no second command (a double
// tap). Any other state is ErrNotStoppable. The session ends (completed,
// settlement) on the charger's StopTransaction, in Task 15.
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
		send      bool
		chargerID uuid.UUID
		txID      int
	)
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		send = false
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
			return nil
		case StateCharging:
		default:
			return ErrNotStoppable
		}
		if ocppTx == nil {
			return fmt.Errorf("sessions: charging session %s has no OCPP transaction", sessionID)
		}
		txID = *ocppTx
		if _, err := move(ctx, tx, sessionID, StateCharging, StateStopRequested, s.clock.Now(),
			`, stop_reason = $5`, string(reason)); err != nil {
			return err
		}
		send = true
		if actor.isCustomer() {
			return nil
		}
		via := "staff"
		if actor.system {
			via = "system"
		}
		return audit.Write(ctx, tx, actor.principal.UserID, "session.stop", "session:"+sessionID.String(),
			map[string]string{"reason": string(reason), "via": via})
	})
	if err != nil {
		return Session{}, err
	}
	if send && !s.spawn(sessionID, func() { s.remoteStop(sessionID, chargerID, txID) }) {
		s.log.Warn().Str("session_id", sessionID.String()).Msg("sessions: shutting down, RemoteStop not sent")
	}
	return s.load(ctx, s.pool, sessionID)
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

func (s *Service) remoteStop(sessionID, chargerID uuid.UUID, txID int) {
	ctx, cancel := context.WithTimeout(s.base, s.cfg.OCPPCommandTimeout+cmdGrace)
	err := s.command(sessionID, func() error { return s.cmd.RemoteStop(ctx, chargerID, txID) })
	cancel()

	wctx, wcancel := s.writeCtx()
	defer wcancel()
	l := s.log.With().Str("session_id", sessionID.String()).Logger()
	var werr error
	switch classify(err) {
	case outcomeAccepted:
		_, werr = move(wctx, s.pool, sessionID, StateStopRequested, StateStopping, s.clock.Now(), "")
	case outcomeRejected:
		_, werr = move(wctx, s.pool, sessionID, StateStopRequested, StateCharging, s.clock.Now(), `, stop_reason = NULL`)
	case outcomeTimeout, outcomeOffline:
		l.Warn().Err(err).Msg("sessions: RemoteStop not confirmed; the session stays stop_requested")
	default:
		l.Error().Err(err).Msg("sessions: RemoteStop could not be sent")
		_, werr = move(wctx, s.pool, sessionID, StateStopRequested, StateCharging, s.clock.Now(), `, stop_reason = NULL`)
	}
	if werr != nil {
		l.Error().Err(werr).Msg("sessions: could not record the RemoteStop outcome")
	}
}
