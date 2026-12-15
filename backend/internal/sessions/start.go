package sessions

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Start asks the charger to start an authorized session: the session moves
// to start_requested (one UPDATE guarded by state = authorized, so of many
// concurrent calls exactly one wins and sends) and RemoteStart is sent from
// the service's own goroutine with the gateway's command timeout. A session
// that is not authorized any more is left alone (nil): Start is idempotent.
//
// The answer decides the next state: Accepted -> starting; Rejected -> failed
// (remote_start_rejected); offline -> failed (charger_offline); both failures
// release the hold and expire the id_tag. A timeout (R90: outcome unknown)
// leaves start_requested: the charger's StartTransaction, or its absence
// within StartTimeout (ExpireStalledStarts), decides. The session charges
// only on the charger's StartTransaction (OnTransactionStarted).
func (s *Service) Start(ctx context.Context, sessionID uuid.UUID) error {
	if s.cmd == nil {
		return ErrChargingUnavailable
	}
	var (
		chargerID   uuid.UUID
		connectorNo int
		tag         string
	)
	err := s.pool.QueryRow(ctx, `SELECT a.charger_id, cn.connector_no, a.id_tag
		FROM charging_authorizations a JOIN connectors cn ON cn.id = a.connector_id
		WHERE a.session_id = $1`, sessionID).Scan(&chargerID, &connectorNo, &tag)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrSessionNotFound
	}
	if err != nil {
		return fmt.Errorf("sessions: reading authorization: %w", err)
	}
	moved, err := move(ctx, s.pool, sessionID, StateAuthorized, StateStartRequested, s.clock.Now(), "")
	if err != nil || !moved {
		return err
	}
	s.changed(sessionID)
	if !s.spawn(sessionID, func() { s.remoteStart(sessionID, chargerID, connectorNo, tag) }) {
		// Shutting down: the session stays start_requested and
		// ExpireStalledStarts fails it and releases the hold.
		s.log.Warn().Str("session_id", sessionID.String()).Msg("sessions: shutting down, RemoteStart not sent")
	}
	return nil
}

func (s *Service) remoteStart(sessionID, chargerID uuid.UUID, connectorNo int, tag string) {
	ctx, cancel := context.WithTimeout(s.base, s.cfg.OCPPCommandTimeout+cmdGrace)
	err := s.command(sessionID, func() error { return s.cmd.RemoteStart(ctx, chargerID, connectorNo, tag) })
	cancel()

	wctx, wcancel := s.writeCtx()
	defer wcancel()
	l := s.log.With().Str("session_id", sessionID.String()).Logger()
	var werr error
	switch classify(err) {
	case outcomeAccepted:
		// Already charging when the StartTransaction beat the answer:
		// nothing to do (the guarded UPDATE matches no row).
		var moved bool
		if moved, werr = move(wctx, s.pool, sessionID, StateStartRequested, StateStarting, s.clock.Now(), ""); moved {
			s.changed(sessionID)
		}
	case outcomeRejected:
		_, werr = s.fail(wctx, sessionID, StateStartRequested, failRemoteStartRejected)
	case outcomeOffline:
		_, werr = s.fail(wctx, sessionID, StateStartRequested, failChargerOffline)
	case outcomeTimeout:
		l.Warn().Err(err).Msg("sessions: RemoteStart outcome unknown; waiting for StartTransaction")
	default:
		l.Error().Err(err).Msg("sessions: RemoteStart could not be sent")
		_, werr = s.fail(wctx, sessionID, StateStartRequested, failRemoteStartError)
	}
	if werr != nil {
		// The session stays start_requested; ExpireStalledStarts fails it
		// and releases the hold.
		l.Error().Err(werr).Msg("sessions: could not record the RemoteStart outcome")
	}
}
