package sessions

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/alerts"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/ocpp"
)

// orphanAlert is the staff alert for an accepted transaction no session takes.
const orphanAlert = "orphan_transaction"

// OnTransactionStarted is the gateway's report of an accepted
// StartTransaction (ocpp.SessionSink). It is the only way a session starts
// charging from the charger's side (the reconciler adopts the same way when
// this call was lost): the idTag must match an unused authorization of this
// charger and connector, and the session must be start_requested or starting
// (start_requested passes through starting: the charger may start before
// its RemoteStart answer arrives, or after a timed-out one). It sets
// ocpp_tx_id, meter_start_wh and started_at (the server clock: a charger's
// clock may be wrong) and marks the authorization used (which also expires
// it).
//
// The authorization's expiry is not checked again here: the gateway checked
// it when it accepted the transaction, so a session still waiting to start
// adopts a transaction whose acceptance raced the expiry, and is billed for
// it. Anything else is ignored and logged (the gateway has already answered
// the charger): an unknown or mismatched tag, or a session in another state.
// When the transaction can run with no session to bill it (the
// authorization was already used, the session failed, or the session never
// asked to start), a durable orphan_transaction alert (subject
// session:<id>, never the id_tag) is raised; the reconciler stops such
// transactions (ReconcileInterrupted). A replay is a no-op.
// It never sends a command (R97) and returns quickly.
//
// Locks: the session row, then its authorization (the order failTx uses).
func (s *Service) OnTransactionStarted(ctx context.Context, st ocpp.StartTx) error {
	l := s.log.With().Str("charger_id", st.ChargerID.String()).Int("ocpp_tx_id", st.OCPPTxID).Logger()
	var sessionID uuid.UUID
	err := s.pool.QueryRow(ctx, `SELECT session_id FROM charging_authorizations WHERE id_tag = $1`, st.IDTag).
		Scan(&sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		l.Warn().Msg("sessions: StartTransaction for an unknown idTag ignored")
		return nil
	}
	if err != nil {
		return fmt.Errorf("sessions: finding authorization: %w", err)
	}
	l = l.With().Str("session_id", sessionID.String()).Logger()

	var outcome string
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		outcome, err = s.startedTx(ctx, tx, sessionID, st)
		return err
	})
	if err != nil {
		return err
	}
	s.changed(sessionID)
	if outcome != "" {
		l.Warn().Str("outcome", outcome).Msg("sessions: StartTransaction ignored")
	}
	return nil
}

// startedTx applies st to the session; a non-empty outcome says why not.
func (s *Service) startedTx(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID, st ocpp.StartTx) (string, error) {
	var (
		state State
		txID  *int
	)
	if err := tx.QueryRow(ctx, `SELECT state, ocpp_tx_id FROM charging_sessions WHERE id = $1 FOR UPDATE`, sessionID).
		Scan(&state, &txID); err != nil {
		return "", fmt.Errorf("sessions: locking session: %w", err)
	}
	if txID != nil && *txID == st.OCPPTxID {
		return "", nil // replay (or already adopted by the reconciler)
	}
	var (
		chargerID   uuid.UUID
		connectorNo int
		used        bool
	)
	if err := tx.QueryRow(ctx, `SELECT a.charger_id, cn.connector_no, a.used_at IS NOT NULL
		FROM charging_authorizations a JOIN connectors cn ON cn.id = a.connector_id
		WHERE a.session_id = $1 FOR UPDATE OF a`, sessionID).Scan(&chargerID, &connectorNo, &used); err != nil {
		return "", fmt.Errorf("sessions: locking authorization: %w", err)
	}
	var outcome string
	switch {
	case chargerID != st.ChargerID || connectorNo != st.ConnectorNo:
		return "charger_or_connector_mismatch", nil
	case used:
		outcome = "authorization_used"
	case state == StateStartRequested || state == StateStarting:
		return "", s.adoptTx(ctx, tx, sessionID, state, st.OCPPTxID, st.MeterStartWh)
	default:
		outcome = "session_" + string(state)
	}
	// The gateway accepted a transaction no session will bill: the charger
	// may be delivering energy for free. The reconciler stops it.
	if err := alerts.Raise(ctx, tx, orphanAlert, sessionSubject(sessionID), fmt.Sprintf(
		"Charger %s started OCPP transaction %d for session %s, which cannot take it (%s). "+
			"The reconciler asks the charger to stop it; check the charger and reconcile.",
		st.ChargerID, st.OCPPTxID, sessionID, outcome)); err != nil {
		return "", err
	}
	return outcome, nil
}

// adoptTx moves a start_requested or starting session (locked by the caller)
// to charging with the charger's transaction and marks its authorization
// used. Used is also expired: the gateway authorizes on expires_at, so a used
// tag must not start another (unbilled) transaction later.
func (s *Service) adoptTx(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID, state State, txID int, meterStartWh int64) error {
	now := s.clock.Now()
	if state == StateStartRequested {
		if _, err := move(ctx, tx, sessionID, StateStartRequested, StateStarting, now, ""); err != nil {
			return err
		}
	}
	moved, err := move(ctx, tx, sessionID, StateStarting, StateCharging, now,
		`, ocpp_tx_id = $5, meter_start_wh = $6, started_at = $4`, txID, meterStartWh)
	if err != nil {
		return err
	}
	if !moved {
		return fmt.Errorf("sessions: session %s left starting under its lock", sessionID)
	}
	if _, err := tx.Exec(ctx, `UPDATE charging_authorizations SET used_at = $2, expires_at = least(expires_at, $2)
		WHERE session_id = $1`, sessionID, now); err != nil {
		return fmt.Errorf("sessions: marking authorization used: %w", err)
	}
	return nil
}

// adoptActive adopts, for a session still start_requested or starting, the
// charger transaction its tag started that no session holds yet: the
// gateway accepted it but OnTransactionStarted never got through (a
// database error, a crash). When active is true only a transaction still
// running counts. It locks the session row and reports whether it adopted.
func (s *Service) adoptActive(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID, active bool) (bool, error) {
	var state State
	if err := tx.QueryRow(ctx, `SELECT state FROM charging_sessions WHERE id = $1 FOR UPDATE`, sessionID).
		Scan(&state); err != nil {
		return false, fmt.Errorf("sessions: locking session: %w", err)
	}
	if state != StateStartRequested && state != StateStarting {
		return false, nil
	}
	var (
		txID       int
		meterStart int64
	)
	err := tx.QueryRow(ctx, `SELECT t.ocpp_tx_id, t.meter_start_wh
		FROM charging_authorizations a
		JOIN connectors cn ON cn.id = a.connector_id
		JOIN ocpp_transactions t ON t.id_tag = a.id_tag AND t.charger_id = a.charger_id AND t.connector_no = cn.connector_no
		WHERE a.session_id = $1 AND a.used_at IS NULL AND (NOT $2 OR t.stopped_at IS NULL)
		  AND NOT EXISTS (SELECT 1 FROM charging_sessions x WHERE x.ocpp_tx_id = t.ocpp_tx_id)
		ORDER BY t.started_at DESC, t.ocpp_tx_id DESC LIMIT 1`, sessionID, active).Scan(&txID, &meterStart)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("sessions: finding the session's transaction: %w", err)
	}
	if err := s.adoptTx(ctx, tx, sessionID, state, txID, meterStart); err != nil {
		return false, err
	}
	s.log.Warn().Str("session_id", sessionID.String()).Int("ocpp_tx_id", txID).
		Msg("sessions: adopted a transaction whose StartTransaction was not applied")
	return true, nil
}

// sessionSubject is the alert subject for a session.
func sessionSubject(id uuid.UUID) string { return "session:" + id.String() }
