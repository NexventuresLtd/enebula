package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/qr"
	"github.com/enebula/charge/internal/wallet"
)

// QRResolver resolves a sticker token (*qr.Service).
type QRResolver interface {
	Resolve(ctx context.Context, token string) (qr.Target, error)
}

// Options are NewService's collaborators. Commander may be nil: the service
// then refuses to start or stop sessions (ErrChargingUnavailable).
type Options struct {
	Pool         *pgxpool.Pool
	Wallet       *wallet.Service
	QR           QRResolver
	Commander    Commander
	Reservations ReservationChecker // defaults to NoReservations{}
	// Receipts issues a completed session's receipt inside the settlement
	// transaction; defaults to NoReceipts{} (Task 17 replaces it).
	Receipts ReceiptIssuer
	Clock    clock.Clock // defaults to clock.Real
	// Cfg supplies LowBalanceStopRWF, OfflineAfter, AuthLifetime,
	// StartTimeout, MaxHoldRWF, OCPPCommandTimeout and InterruptedGrace.
	// The session limits (minutes, Wh) come from the tariff snapshot.
	Cfg    config.Config
	Logger *zerolog.Logger
	// OnChange is told a session's id after every committed change of its
	// state, energy or cost (Task 16: the realtime session.updated event).
	// It runs on the caller's goroutine, sometimes inside a gateway
	// callback, so it must not block or do I/O: it should only queue the
	// id. nil means nobody listens.
	OnChange func(sessionID uuid.UUID)
}

// cmdGrace is added to the gateway's own command timeout for the context a
// command runs under, so the gateway's timer (which records the outcome)
// normally fires first. config.Load requires StartTimeout to exceed both.
const cmdGrace = config.CommandGrace

// writeTimeout bounds the database work after a command answered.
const writeTimeout = 10 * time.Second

// Service runs charging sessions.
type Service struct {
	pool   *pgxpool.Pool
	wallet *wallet.Service
	qr     QRResolver
	cmd    Commander
	resv   ReservationChecker
	rcpt   ReceiptIssuer
	clock  clock.Clock
	cfg    config.Config
	log    zerolog.Logger
	onChng func(sessionID uuid.UUID)

	base   context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup

	// stopping holds the sessions whose RemoteStop loop is running, so the
	// watchdog never starts a second one beside Stop's (under mu).
	stopping map[uuid.UUID]bool
	// orphans holds the orphan transactions whose RemoteStop is in flight.
	orphans map[int]bool

	beforeLock    func()                                          // tests only (export_test.go)
	retryWait     func(ctx context.Context, d time.Duration) bool // waits between RemoteStop tries
	expireHook    func(id uuid.UUID)                              // tests only: before each stalled start
	watchdogTicks <-chan time.Time                                // tests only: replaces the 5 s ticker
	afterPass     func(what string, n int, err error)             // tests only: told after each loop pass
	// afterStaffAudit, tests only: runs after a staff action's audit row and
	// can fail its transaction.
	afterStaffAudit func(action string) error
}

// NewService checks its options and builds the service.
func NewService(o Options) (*Service, error) {
	switch {
	case o.Pool == nil:
		return nil, errors.New("sessions: a database pool is required")
	case o.Wallet == nil:
		return nil, errors.New("sessions: the wallet service is required")
	case o.QR == nil:
		return nil, errors.New("sessions: the QR resolver is required")
	case o.Cfg.AuthLifetime <= 0 || o.Cfg.StartTimeout <= 0 || o.Cfg.StartTimeout >= o.Cfg.AuthLifetime:
		return nil, errors.New("sessions: StartTimeout must be positive and shorter than AuthLifetime")
	case o.Cfg.OCPPCommandTimeout <= 0 || o.Cfg.OfflineAfter <= 0:
		return nil, errors.New("sessions: OCPPCommandTimeout and OfflineAfter must be positive")
	case o.Cfg.StartTimeout <= o.Cfg.OCPPCommandTimeout+cmdGrace:
		return nil, errors.New("sessions: StartTimeout must exceed OCPPCommandTimeout plus the command grace")
	case o.Cfg.InterruptedGrace <= 0 || o.Cfg.ReconcileInterval <= 0 || o.Cfg.LowBalanceStopRWF < 0:
		return nil, errors.New("sessions: InterruptedGrace and ReconcileInterval must be positive and LowBalanceStopRWF not negative")
	}
	s := &Service{pool: o.Pool, wallet: o.Wallet, qr: o.QR, cmd: o.Commander, resv: o.Reservations,
		rcpt: o.Receipts, clock: o.Clock, cfg: o.Cfg, log: zerolog.Nop(), onChng: o.OnChange,
		stopping: map[uuid.UUID]bool{}, orphans: map[int]bool{}}
	if s.resv == nil {
		s.resv = NoReservations{}
	}
	if s.rcpt == nil {
		s.rcpt = NoReceipts{}
	}
	s.retryWait = sleepCtx
	if s.clock == nil {
		s.clock = clock.Real
	}
	if o.Logger != nil {
		s.log = o.Logger.With().Str("component", "sessions").Logger()
	}
	s.base, s.cancel = context.WithCancel(context.Background())
	return s, nil
}

// CanCharge reports whether a Commander is wired, so sessions can start.
func (s *Service) CanCharge() bool { return s.cmd != nil }

// Close cancels the command goroutines and waits for them.
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	s.wg.Wait()
}

// Wait blocks until the command goroutines started so far have finished.
func (s *Service) Wait() { s.wg.Wait() }

// spawn runs fn on the service's own goroutine (R97). A panic is recovered
// and logged (without its value, which could carry an id_tag), so the API
// process survives it.
func (s *Service) spawn(sessionID uuid.UUID, fn func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.wg.Go(func() {
		defer func() {
			if r := recover(); r != nil {
				s.log.Error().Str("session_id", sessionID.String()).Msg("sessions: command goroutine panicked")
			}
		}()
		fn()
	})
	return true
}

// claimStop marks sessionID's RemoteStop loop as running; false when one
// already is.
func (s *Service) claimStop(sessionID uuid.UUID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping[sessionID] {
		return false
	}
	s.stopping[sessionID] = true
	return true
}

func (s *Service) releaseStop(sessionID uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.stopping, sessionID)
}

// claimOrphan marks an orphan transaction's RemoteStop as in flight; false
// when one already is.
func (s *Service) claimOrphan(txID int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.orphans[txID] {
		return false
	}
	s.orphans[txID] = true
	return true
}

func (s *Service) releaseOrphan(txID int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.orphans, txID)
}

// sleepCtx waits d, or less when ctx ends first (then false).
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// errCommandPanicked: the Commander panicked. Whether the command reached the
// charger is unknown, so it is handled like a timeout.
var errCommandPanicked = fmt.Errorf("%w: the commander panicked", ErrCommandTimeout)

// command runs a Commander call, turning a panic into errCommandPanicked.
func (s *Service) command(sessionID uuid.UUID, call func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			s.log.Error().Str("session_id", sessionID.String()).Msg("sessions: commander panicked; outcome unknown")
			err = errCommandPanicked
		}
	}()
	return call()
}

// writeCtx is for the database work that records a command's outcome: it
// outlives the command's own deadline but not the service.
func (s *Service) writeCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(s.base, writeTimeout)
}

const sessionColumns = `
	cs.id, cs.user_id, cs.connector_id, cs.state, cs.ocpp_tx_id, cs.energy_wh, cs.cost_rwf, cs.unbilled_rwf,
	cs.power_w, cs.meter_start_wh, coalesce(cs.stop_reason, ''), cs.tariff_snapshot, cs.simulated,
	ch.id, ch.name, cn.connector_no, cn.type, s.id, s.name, s.organization_id,
	cs.started_at, cs.stopped_at, cs.created_at, r.id`

const sessionFrom = `
	FROM charging_sessions cs
	JOIN connectors cn ON cn.id = cs.connector_id
	JOIN chargers ch ON ch.id = cn.charger_id
	JOIN stations s ON s.id = ch.station_id
	LEFT JOIN receipts r ON r.session_id = cs.id`

func scanSession(row pgx.Row) (Session, error) {
	var (
		out  Session
		snap []byte
	)
	err := row.Scan(&out.ID, &out.UserID, &out.ConnectorID, &out.State, &out.OCPPTxID, &out.EnergyWh, &out.CostRWF,
		&out.UnbilledRWF, &out.PowerW, &out.MeterStartWh, &out.StopReason, &snap, &out.Simulated,
		&out.ChargerID, &out.ChargerName, &out.ConnectorNo, &out.ConnectorType, &out.StationID, &out.StationName, &out.OrgID,
		&out.StartedAt, &out.StoppedAt, &out.CreatedAt, &out.ReceiptID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrSessionNotFound
	}
	if err != nil {
		return Session{}, fmt.Errorf("sessions: reading session: %w", err)
	}
	if err := json.Unmarshal(snap, &out.Tariff); err != nil {
		return Session{}, fmt.Errorf("sessions: reading tariff snapshot: %w", err)
	}
	out.CreatedAt = out.CreatedAt.UTC()
	for _, t := range []*time.Time{out.StartedAt, out.StoppedAt} {
		if t != nil {
			*t = t.UTC()
		}
	}
	return out, nil
}

func (s *Service) load(ctx context.Context, q db.Querier, id uuid.UUID) (Session, error) {
	return scanSession(q.QueryRow(ctx, `SELECT `+sessionColumns+sessionFrom+` WHERE cs.id = $1`, id))
}

// Get returns userID's session id; anyone else's is ErrSessionNotFound.
func (s *Service) Get(ctx context.Context, userID, id uuid.UUID) (Session, error) {
	return scanSession(s.pool.QueryRow(ctx, `SELECT `+sessionColumns+sessionFrom+
		` WHERE cs.id = $1 AND cs.user_id = $2`, id, userID))
}

// List pages through userID's sessions, newest first, with the total count.
func (s *Service) List(ctx context.Context, userID uuid.UUID, limit, offset int) ([]Session, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM charging_sessions WHERE user_id = $1`, userID).
		Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("sessions: counting sessions: %w", err)
	}
	rows, err := s.pool.Query(ctx, `SELECT `+sessionColumns+sessionFrom+`
		WHERE cs.user_id = $1 ORDER BY cs.created_at DESC, cs.id DESC LIMIT $2 OFFSET $3`, userID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("sessions: listing sessions: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Session, error) { return scanSession(r) })
	if err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// move changes session id from one state to another if it is still in
// from, and reports whether it did. set holds extra assignments whose
// placeholders start at $5 (args). The table is checked first.
func move(ctx context.Context, q db.Querier, id uuid.UUID, from, to State, now time.Time, set string, args ...any) (bool, error) {
	if !CanTransition(from, to) {
		return false, fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, from, to)
	}
	tag, err := q.Exec(ctx, `UPDATE charging_sessions SET state = $3, state_changed_at = $4`+set+`
		WHERE id = $1 AND state = $2`, append([]any{id, from, to, now}, args...)...)
	if err != nil {
		return false, fmt.Errorf("sessions: %s -> %s: %w", from, to, err)
	}
	return tag.RowsAffected() == 1, nil
}

// failTx moves a session that never charged to failed, expires its id_tag
// (a late StartTransaction is then refused by the gateway) and releases its
// hold, in tx. It reports whether the session was still in from.
func (s *Service) failTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, from State, reason string) (bool, error) {
	now := s.clock.Now()
	moved, err := move(ctx, tx, id, from, StateFailed, now, `, stop_reason = $5`, reason)
	if err != nil || !moved {
		return false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE charging_authorizations SET expires_at = least(expires_at, $2)
		WHERE session_id = $1`, id, now); err != nil {
		return false, fmt.Errorf("sessions: expiring authorization: %w", err)
	}
	if err := s.releaseHold(ctx, tx, id); err != nil {
		return false, err
	}
	return true, nil
}

// releaseHold releases the session's hold, if it has one.
func (s *Service) releaseHold(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID) error {
	var holdID uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM wallet_holds WHERE session_id = $1`, sessionID).Scan(&holdID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("sessions: finding hold: %w", err)
	}
	if err := s.wallet.ReleaseHold(ctx, tx, holdID); err != nil {
		return fmt.Errorf("sessions: releasing hold: %w", err)
	}
	return nil
}

// fail is failTx in its own transaction.
func (s *Service) fail(ctx context.Context, id uuid.UUID, from State, reason string) (bool, error) {
	var moved bool
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		moved, err = s.failTx(ctx, tx, id, from, reason)
		return err
	})
	if err == nil && moved {
		s.changed(id)
	}
	return moved, err
}
