package sessions

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/audit"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/qr"
	"github.com/enebula/charge/internal/stations"
	"github.com/enebula/charge/internal/tariff"
	"github.com/enebula/charge/internal/wallet"
)

// MaxIdempotencyKeyLen is the longest Idempotency-Key accepted.
const MaxIdempotencyKeyLen = 128

// ErrIdempotencyKey: a key is required, at most MaxIdempotencyKeyLen long.
var ErrIdempotencyKey = errors.New("sessions: an idempotency key of 1 to 128 characters is required")

// Authorize checks that in.UserID may charge on in.ConnectorID now and, if
// so, creates the session in state authorized. Checks, in this order (the
// first that fails is the answer):
//
//  1. the user is a customer, not suspended (ErrAccountSuspended) and has a
//     verified phone (ErrPhoneUnverified: a password account proves its number
//     with a top-up paid from it, R107(3));
//  2. if a QR token is sent, it is live (ErrQRInvalid) and bound to the
//     connector: a connector token to that connector, a station token to any
//     connector of its station (ErrQRMismatch). Without one (R111: the
//     customer tapped a station pin in the app) the check is skipped and
//     nothing else changes: the PIN, the balance and every other check still
//     decide, and the audit row says start "app" instead of "qr";
//  3. organization, station and charger are enabled (ErrConnectorUnavail);
//  4. the connector is enabled (ErrConnectorUnavail);
//  5. it is startable: EffectiveStatus available or preparing (R101), with
//     no open session on it; else ErrConnectorBusy, ErrChargerOffline or
//     ErrConnectorUnavail (maintenance, faulted, unavailable);
//  6. the PIN (ErrInvalidPIN, ErrNoPIN, ErrWrongPIN with attempts left,
//     ErrPINLocked);
//  7. the wallet's available balance is above LowBalanceStopRWF
//     (ErrBalanceTooLow);
//  8. no conflicting reservation (ErrConnectorReserved);
//  9. a tariff resolves (ErrTariffUnavailable);
//  10. the charger is online and no maintenance record is open.
//
// 1-5 are read first; the PIN is verified in its own transaction (a wrong PIN
// must count even though the authorization fails); then one transaction locks
// the connector row, repeats 3-5, runs 7-10 under the wallet lock and writes
// the session, its charging_authorizations row (one-use 16-hex id_tag,
// expiring after AuthLifetime, tariff snapshot, hold amount) and the hold
// (the whole available balance, capped by MaxHoldRWF when set). The partial
// unique index on open sessions per connector is the final guard.
//
// Idempotency: the key is unique per user. Repeating it for the same
// connector, the same way (with a token still bound to it, or again without
// one) returns the existing session, whatever its state, without checking
// the PIN again or placing anything new; for another connector, or for the
// other way (token added or dropped), it is ErrIdempotencyConflict. The PIN is never
// stored, hashed or compared for this.
func (s *Service) Authorize(ctx context.Context, in AuthorizeInput) (Session, error) {
	if in.IdempotencyKey == "" || len(in.IdempotencyKey) > MaxIdempotencyKeyLen {
		return Session{}, ErrIdempotencyKey
	}
	if err := s.checkCustomer(ctx, in.UserID); err != nil { // 1
		return Session{}, err
	}
	if sess, found, err := s.replay(ctx, s.pool, in); found || err != nil {
		return sess, err
	}
	if in.byQR() {
		if err := s.checkQR(ctx, in); err != nil { // 2
			return Session{}, err
		}
	}
	c, err := readConnector(ctx, s.pool, in.ConnectorID, false)
	if err != nil {
		return Session{}, err
	}
	if err := c.startable(s.clock.Now(), s.cfg.OfflineAfter); err != nil { // 3-5
		return Session{}, err
	}
	if err := s.checkPIN(ctx, in.UserID, in.PIN); err != nil { // 6
		return Session{}, err
	}
	if s.beforeLock != nil {
		s.beforeLock()
	}

	var id uuid.UUID
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		id, err = s.authorizeTx(ctx, tx, in)
		return err
	})
	if constraint, dup := db.IsUniqueViolation(err); dup {
		switch constraint {
		case "charging_authorizations_user_id_idempotency_key_key":
			// A concurrent request with this key won (on another connector:
			// on the same one the connector lock serialises them).
			if sess, found, err := s.replay(ctx, s.pool, in); found || err != nil {
				return sess, err
			}
		case "charging_sessions_one_active_per_connector":
			return Session{}, ErrConnectorBusy
		}
	}
	var replayed errReplayed
	if errors.As(err, &replayed) {
		return s.load(ctx, s.pool, replayed.id)
	}
	if err != nil {
		return Session{}, err
	}
	s.changed(id)
	return s.load(ctx, s.pool, id)
}

// errReplayed ends the authorization transaction when the key turned out to
// be taken (by a request that committed while this one waited for the lock).
type errReplayed struct{ id uuid.UUID }

func (errReplayed) Error() string { return "sessions: replayed" }

func (s *Service) authorizeTx(ctx context.Context, tx pgx.Tx, in AuthorizeInput) (uuid.UUID, error) {
	now := s.clock.Now()
	c, err := readConnector(ctx, tx, in.ConnectorID, true)
	if err != nil {
		return uuid.Nil, err
	}
	if sess, found, err := s.replay(ctx, tx, in); err != nil {
		return uuid.Nil, err
	} else if found {
		return uuid.Nil, errReplayed{sess.ID}
	}
	if err := c.startable(now, s.cfg.OfflineAfter); err != nil { // 3-5, again under the lock
		return uuid.Nil, err
	}

	// 7: under the wallet lock, so two sessions of one wallet cannot both
	// see the same money.
	walletID, err := wallet.WalletFor(ctx, tx, in.UserID)
	if err != nil {
		return uuid.Nil, err
	}
	available, err := lockAvailable(ctx, tx, walletID)
	if err != nil {
		return uuid.Nil, err
	}
	if available <= s.cfg.LowBalanceStopRWF {
		return uuid.Nil, ErrBalanceTooLow
	}
	hold := available
	if s.cfg.MaxHoldRWF > 0 {
		hold = min(hold, s.cfg.MaxHoldRWF)
	}

	if busy, err := s.resv.Conflicts(ctx, tx, in.ConnectorID, in.UserID, now); err != nil { // 8
		return uuid.Nil, fmt.Errorf("sessions: checking reservations: %w", err)
	} else if busy {
		return uuid.Nil, ErrConnectorReserved
	}
	snap, err := tariff.Resolve(ctx, tx, in.ConnectorID, now) // 9
	if errors.Is(err, tariff.ErrNoTariff) || errors.Is(err, tariff.ErrConnectorNotFound) {
		return uuid.Nil, ErrTariffUnavailable
	}
	if err != nil {
		return uuid.Nil, err
	}
	if err := c.online(now, s.cfg.OfflineAfter); err != nil { // 10
		return uuid.Nil, err
	}

	snapJSON, err := json.Marshal(snap)
	if err != nil {
		return uuid.Nil, fmt.Errorf("sessions: tariff snapshot: %w", err)
	}
	var id uuid.UUID
	if err := tx.QueryRow(ctx, `INSERT INTO charging_sessions
		(user_id, connector_id, state, state_changed_at, tariff_snapshot, simulated, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $4, $4) RETURNING id`,
		in.UserID, in.ConnectorID, StateAuthorized, now, snapJSON, c.simulated).Scan(&id); err != nil {
		return uuid.Nil, err
	}
	tag, err := newIDTag()
	if err != nil {
		return uuid.Nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO charging_authorizations
		(session_id, user_id, connector_id, charger_id, id_tag, idempotency_key, expires_at, tariff_snapshot, hold_amount, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		id, in.UserID, in.ConnectorID, c.chargerID, tag, in.IdempotencyKey, now.Add(s.cfg.AuthLifetime), snapJSON, hold, now); err != nil {
		return uuid.Nil, err
	}
	if _, err := s.wallet.PlaceHold(ctx, tx, walletID, hold, id, "session:"+id.String()+":hold"); err != nil {
		if errors.Is(err, wallet.ErrInsufficientFunds) {
			return uuid.Nil, ErrBalanceTooLow
		}
		return uuid.Nil, err
	}
	// How the start was proven: replay reads it back as the request's intent.
	// Never the token itself.
	if err := audit.Write(ctx, tx, in.UserID, auditAuthorize, sessionSubject(id), map[string]string{
		"start": string(in.startMode()), "connector_id": in.ConnectorID.String()}); err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

// lockAvailable locks the wallet row and returns its available balance,
// reading the holds in a second statement after the lock is granted (as the
// wallet package does, so a hold committed while waiting is seen).
func lockAvailable(ctx context.Context, tx pgx.Tx, walletID uuid.UUID) (int64, error) {
	var total, held int64
	if err := tx.QueryRow(ctx, `SELECT balance FROM wallets WHERE id = $1 FOR UPDATE`, walletID).Scan(&total); err != nil {
		return 0, fmt.Errorf("sessions: locking wallet: %w", err)
	}
	if err := tx.QueryRow(ctx, `SELECT coalesce(sum(amount - consumed), 0)::bigint FROM wallet_holds
		WHERE wallet_id = $1 AND released_at IS NULL`, walletID).Scan(&held); err != nil {
		return 0, fmt.Errorf("sessions: reading holds: %w", err)
	}
	return max(total-held, 0), nil
}

func newIDTag() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("sessions: random id_tag: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// checkCustomer is check 1 (Require already did it for HTTP; other callers
// rely on this).
func (s *Service) checkCustomer(ctx context.Context, userID uuid.UUID) error {
	var (
		role      string
		suspended bool
		verified  bool
	)
	err := s.pool.QueryRow(ctx, `SELECT role, suspended, phone_verified_at IS NOT NULL FROM users WHERE id = $1`, userID).
		Scan(&role, &suspended, &verified)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrForbidden
	case err != nil:
		return fmt.Errorf("sessions: reading user: %w", err)
	case suspended:
		return ErrAccountSuspended
	case role != "customer":
		return ErrForbidden
	case !verified:
		return ErrPhoneUnverified
	}
	return nil
}

// replay finds the session created earlier under this user's key.
func (s *Service) replay(ctx context.Context, q db.Querier, in AuthorizeInput) (Session, bool, error) {
	var sessionID, connectorID uuid.UUID
	err := q.QueryRow(ctx, `SELECT session_id, connector_id FROM charging_authorizations
		WHERE user_id = $1 AND idempotency_key = $2`, in.UserID, in.IdempotencyKey).Scan(&sessionID, &connectorID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, false, nil
	}
	if err != nil {
		return Session{}, false, fmt.Errorf("sessions: idempotency lookup: %w", err)
	}
	if connectorID != in.ConnectorID {
		return Session{}, true, ErrIdempotencyConflict
	}
	// The request's intent (with or without a token) is part of its
	// fingerprint: the other way round is a different request.
	was, err := s.startModeOf(ctx, q, sessionID)
	if err != nil {
		return Session{}, true, err
	}
	if was != in.startMode() {
		return Session{}, true, ErrIdempotencyConflict
	}
	if in.byQR() {
		if err := s.checkQR(ctx, in); err != nil {
			return Session{}, true, ErrIdempotencyConflict
		}
	}
	sess, err := s.load(ctx, q, sessionID)
	return sess, true, err
}

// startModeOf reads how a session's start was proven from its
// session.authorize audit row. A session without one predates the row, when a
// token was always required: "qr".
func (s *Service) startModeOf(ctx context.Context, q db.Querier, sessionID uuid.UUID) (startMode, error) {
	var mode *string
	err := q.QueryRow(ctx, `SELECT detail ->> 'start' FROM audit_logs WHERE action = $1 AND target = $2
		ORDER BY id LIMIT 1`, auditAuthorize, sessionSubject(sessionID)).Scan(&mode)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && mode == nil) {
		return startByQR, nil
	}
	if err != nil {
		return "", fmt.Errorf("sessions: reading start mode: %w", err)
	}
	return startMode(*mode), nil
}

// checkQR is check 2. Unknown, malformed and revoked tokens are one answer;
// a valid token for another target is another (it reveals nothing the
// sticker does not). An unknown connector id is a mismatch, so connector ids
// cannot be probed without a valid token.
func (s *Service) checkQR(ctx context.Context, in AuthorizeInput) error {
	target, err := s.qr.Resolve(ctx, in.QRToken)
	if errors.Is(err, qr.ErrNotFound) {
		return ErrQRInvalid
	}
	if err != nil {
		return err
	}
	switch target.Kind {
	case qr.KindConnector:
		if target.ID != in.ConnectorID {
			return ErrQRMismatch
		}
		return nil
	case qr.KindStation:
		var stationID uuid.UUID
		err := s.pool.QueryRow(ctx, `SELECT ch.station_id FROM connectors cn JOIN chargers ch ON ch.id = cn.charger_id
			WHERE cn.id = $1`, in.ConnectorID).Scan(&stationID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && stationID != target.ID) {
			return ErrQRMismatch
		}
		return err
	}
	return ErrQRInvalid
}

// checkPIN is check 6.
func (s *Service) checkPIN(ctx context.Context, userID uuid.UUID, pin string) error {
	left, err := s.wallet.VerifyPIN(ctx, userID, pin)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, wallet.ErrPINFormat):
		return ErrInvalidPIN
	case errors.Is(err, wallet.ErrNoPIN):
		return ErrNoPIN
	case errors.Is(err, wallet.ErrWrongPIN):
		return wrongPIN(left)
	case errors.Is(err, wallet.ErrPinLocked):
		return ErrPINLocked
	}
	return err
}

// connector is what checks 3-5 and 10 need of a connector.
type connector struct {
	chargerID                        uuid.UUID
	siteEnabled, chargerEnabled, on  bool
	ocppStatus                       string
	connected, maintenance, occupied bool
	simulated                        bool
	lastSeen                         *time.Time
}

// readConnector reads a connector's state; lock takes its row lock. The
// occupied flag (an open session on it) is a fast, friendly refusal only:
// a session committed by a transaction that did not take this lock (none
// does today) could be missed, and it is the partial unique index
// charging_sessions_one_active_per_connector that decides.
func readConnector(ctx context.Context, q db.Querier, id uuid.UUID, lock bool) (connector, error) {
	sql := `SELECT ch.id, s.enabled AND o.enabled, ch.enabled, cn.enabled, coalesce(cn.ocpp_status, ''),
		       ch.connected, ch.last_seen_at, ch.is_simulated,
		       EXISTS (SELECT 1 FROM maintenance_records m WHERE m.closed_at IS NULL AND m.charger_id = ch.id
		               AND (m.connector_id IS NULL OR m.connector_id = cn.id)),
		       EXISTS (SELECT 1 FROM charging_sessions cs WHERE cs.connector_id = cn.id
		               AND cs.state NOT IN ('completed', 'failed'))
		FROM connectors cn
		JOIN chargers ch ON ch.id = cn.charger_id
		JOIN stations s ON s.id = ch.station_id
		JOIN organizations o ON o.id = s.organization_id
		WHERE cn.id = $1`
	if lock {
		sql += ` FOR UPDATE OF cn`
	}
	var c connector
	err := q.QueryRow(ctx, sql, id).Scan(&c.chargerID, &c.siteEnabled, &c.chargerEnabled, &c.on, &c.ocppStatus,
		&c.connected, &c.lastSeen, &c.simulated, &c.maintenance, &c.occupied)
	if errors.Is(err, pgx.ErrNoRows) {
		// Behind a QR token this is unreachable (checkQR matched it). Without
		// one it is the answer for an id that is not a connector, the same as
		// for a disabled one, so ids cannot be probed.
		return connector{}, ErrConnectorUnavail
	}
	if err != nil {
		return connector{}, fmt.Errorf("sessions: reading connector: %w", err)
	}
	return c, nil
}

func (c connector) chargerState() stations.ChargerState {
	st := stations.ChargerState{Connected: c.connected}
	if c.lastSeen != nil {
		st.LastSeen = *c.lastSeen
	}
	return st
}

// startable is checks 3, 4 and 5.
func (c connector) startable(now time.Time, offlineAfter time.Duration) error {
	if !c.siteEnabled || !c.chargerEnabled || !c.on {
		return ErrConnectorUnavail
	}
	status := stations.EffectiveStatus(stations.ConnectorState{OCPPStatus: c.ocppStatus, Enabled: true,
		MaintenanceOpen: c.maintenance}, c.chargerState(), now, offlineAfter)
	switch status {
	case stations.StatusAvailable, stations.StatusPreparing:
		if c.occupied {
			return ErrConnectorBusy
		}
		return nil
	case stations.StatusCharging, stations.StatusOccupied, stations.StatusFinishing, stations.StatusReserved:
		return ErrConnectorBusy
	case stations.StatusOffline:
		return ErrChargerOffline
	}
	return ErrConnectorUnavail
}

// online is check 10.
func (c connector) online(now time.Time, offlineAfter time.Duration) error {
	st := stations.EffectiveStatus(stations.ConnectorState{OCPPStatus: "Available", Enabled: true}, c.chargerState(),
		now, offlineAfter)
	if st == stations.StatusOffline {
		return ErrChargerOffline
	}
	if c.maintenance {
		return ErrConnectorUnavail
	}
	return nil
}
