package sessions

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/alerts"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/ocpp"
)

// orphanAlert is the staff alert for an accepted transaction no session takes.
const orphanAlert = "orphan_transaction"

// OnTransactionStarted is the gateway's report of an accepted
// StartTransaction (ocpp.SessionSink; Task 15 adds the other callbacks). It
// is the only way a session becomes charging: the idTag must match an
// unused, unexpired authorization of this charger and connector, and the
// session must be start_requested or starting (start_requested passes
// through starting: the charger may start before its RemoteStart answer
// arrives, or after a timed-out one). It sets ocpp_tx_id, meter_start_wh and
// started_at (the server clock: a charger's clock may be wrong) and marks
// the authorization used.
//
// Anything else is ignored and logged (the gateway has already answered the
// charger): an unknown or mismatched tag, an expired authorization, a session
// in another state. When the authorization was already used or the session
// failed, a durable orphan_transaction alert (subject: the session, never the
// id_tag) is raised as well. A replay of the same transaction is a no-op.
// Marking the authorization used also expires it.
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
	if outcome != "" {
		l.Warn().Str("outcome", outcome).Msg("sessions: StartTransaction ignored")
	}
	return nil
}

// startedTx applies st to the session; a non-empty outcome says why not.
func (s *Service) startedTx(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID, st ocpp.StartTx) (string, error) {
	now := s.clock.Now()
	var (
		state State
		txID  *int
	)
	if err := tx.QueryRow(ctx, `SELECT state, ocpp_tx_id FROM charging_sessions WHERE id = $1 FOR UPDATE`, sessionID).
		Scan(&state, &txID); err != nil {
		return "", fmt.Errorf("sessions: locking session: %w", err)
	}
	if txID != nil && *txID == st.OCPPTxID {
		return "", nil // replay
	}
	var (
		chargerID   uuid.UUID
		connectorNo int
		expires     time.Time
		used        bool
	)
	if err := tx.QueryRow(ctx, `SELECT a.charger_id, cn.connector_no, a.expires_at, a.used_at IS NOT NULL
		FROM charging_authorizations a JOIN connectors cn ON cn.id = a.connector_id
		WHERE a.session_id = $1 FOR UPDATE OF a`, sessionID).Scan(&chargerID, &connectorNo, &expires, &used); err != nil {
		return "", fmt.Errorf("sessions: locking authorization: %w", err)
	}
	switch {
	case chargerID != st.ChargerID || connectorNo != st.ConnectorNo:
		return "charger_or_connector_mismatch", nil
	case used || state == StateFailed:
		// The gateway accepted a transaction no session will bill: the
		// charger may be delivering energy for free. Staff must stop it
		// and reconcile (Task 15 automates this).
		outcome := "authorization_used"
		if !used {
			outcome = "session_failed"
		}
		if err := alerts.Raise(ctx, tx, orphanAlert, sessionID.String(), fmt.Sprintf(
			"Charger %s started OCPP transaction %d for session %s, which cannot take it (%s). "+
				"Stop the transaction on the charger and reconcile.",
			st.ChargerID, st.OCPPTxID, sessionID, outcome)); err != nil {
			return "", err
		}
		return outcome, nil
	case !expires.After(now):
		return "authorization_expired", nil
	}

	switch state {
	case StateStartRequested:
		if _, err := move(ctx, tx, sessionID, StateStartRequested, StateStarting, now, ""); err != nil {
			return "", err
		}
	case StateStarting:
	default:
		return "session_" + string(state), nil
	}
	moved, err := move(ctx, tx, sessionID, StateStarting, StateCharging, now,
		`, ocpp_tx_id = $5, meter_start_wh = $6, started_at = $4`, st.OCPPTxID, st.MeterStartWh)
	if err != nil {
		return "", err
	}
	if !moved {
		return "", fmt.Errorf("sessions: session %s left starting under its lock", sessionID)
	}
	// Used is also expired: the gateway authorizes on expires_at, so a used
	// tag must not start another (unbilled) transaction later.
	if _, err := tx.Exec(ctx, `UPDATE charging_authorizations SET used_at = $2, expires_at = least(expires_at, $2)
		WHERE session_id = $1`, sessionID, now); err != nil {
		return "", fmt.Errorf("sessions: marking authorization used: %w", err)
	}
	return "", nil
}
