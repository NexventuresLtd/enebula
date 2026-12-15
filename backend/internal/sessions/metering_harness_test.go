package sessions_test

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/ocpp"
	"github.com/enebula/charge/internal/sessions"
)

// retryWaits replaces the 10 s wait between RemoteStop tries: it records
// each wait and returns at once, or, with a gate, waits for the test.
type retryWaits struct {
	mu    sync.Mutex
	waits []time.Duration
	gate  chan struct{}
	in    chan struct{}
}

func (r *retryWaits) wait(ctx context.Context, d time.Duration) bool {
	r.mu.Lock()
	r.waits = append(r.waits, d)
	gate, in := r.gate, r.in
	r.mu.Unlock()
	if in != nil {
		select {
		case in <- struct{}{}:
		default:
		}
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return false
		}
	}
	return ctx.Err() == nil
}

func (r *retryWaits) list() []time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]time.Duration(nil), r.waits...)
}

// hold makes the next waits block until release is called.
func (r *retryWaits) hold() (entered <-chan struct{}, release func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gate, r.in = make(chan struct{}), make(chan struct{}, 4)
	g := r.gate
	return r.in, func() { close(g) }
}

// receiptsSpy is a ReceiptIssuer that records each call and what the
// session looked like inside the settlement transaction.
type receiptsSpy struct {
	mu     sync.Mutex
	calls  []uuid.UUID
	states []string
	fail   atomic.Bool
}

var errReceipt = errorString("receipt store down")

type errorString string

func (e errorString) Error() string { return string(e) }

func (r *receiptsSpy) Issue(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID) error {
	var state string
	if err := tx.QueryRow(ctx, `SELECT state FROM charging_sessions WHERE id = $1`, sessionID).Scan(&state); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, sessionID)
	r.states = append(r.states, state)
	if r.fail.Load() {
		return errReceipt
	}
	return nil
}

func (r *receiptsSpy) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func withReceipts(r sessions.ReceiptIssuer) envOpt {
	return func(o *sessions.Options) { o.Receipts = r }
}

// meter feeds one energy sample (register value, Wh) for txID on connector 1.
func (e *env) meter(s site, txID int, registerWh int64) {
	e.t.Helper()
	require.NoError(e.t, e.svc.OnMeter(e.ctx, ocpp.MeterSample{ChargerID: s.chargerID, ConnectorNo: 1,
		OCPPTxID: txID, EnergyWh: registerWh, PowerW: 7000, At: e.clk.Now()}))
}

// stopTx records the StopTransaction in ocpp_transactions, as the gateway
// does, and tells the service.
func (e *env) stopTx(s site, txID int, meterStopWh int64, reason string) {
	e.t.Helper()
	e.exec(`UPDATE ocpp_transactions SET stopped_at = $2, meter_stop_wh = $3, stop_reason = $4
		WHERE ocpp_tx_id = $1 AND stopped_at IS NULL`, txID, e.clk.Now(), meterStopWh, reason)
	require.NoError(e.t, e.svc.OnTransactionStopped(e.ctx, ocpp.StopTx{ChargerID: s.chargerID, OCPPTxID: txID,
		MeterStopWh: meterStopWh, Reason: reason, At: e.clk.Now()}))
}

type ledgerLine struct {
	Key    string
	Amount int64
}

// ledger lists the session's charge entries, oldest first.
func (e *env) ledger(sessionID uuid.UUID) []ledgerLine {
	e.t.Helper()
	rows, err := e.pool.Query(e.ctx, `SELECT idempotency_key, amount FROM wallet_ledger_entries
		WHERE session_id = $1 ORDER BY id`, sessionID)
	require.NoError(e.t, err)
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ledgerLine])
	require.NoError(e.t, err)
	return out
}

func (e *env) billed(sessionID uuid.UUID) int64 {
	e.t.Helper()
	var n int64
	for _, l := range e.ledger(sessionID) {
		n -= l.Amount
	}
	return n
}

type sessionMoney struct {
	EnergyWh, CostRWF, UnbilledRWF, PowerW int64
	MeterStopWh                            *int64
	SettlementEntryID                      *int64
	StoppedAt                              *time.Time
}

func (e *env) money(sessionID uuid.UUID) sessionMoney {
	e.t.Helper()
	var m sessionMoney
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT energy_wh, cost_rwf, unbilled_rwf, power_w, meter_stop_wh,
		settlement_entry_id, stopped_at FROM charging_sessions WHERE id = $1`, sessionID).
		Scan(&m.EnergyWh, &m.CostRWF, &m.UnbilledRWF, &m.PowerW, &m.MeterStopWh, &m.SettlementEntryID, &m.StoppedAt))
	return m
}

// alerts counts open staff alerts of kind about subject.
func (e *env) alerts(kind, subject string) int {
	e.t.Helper()
	return e.count(`SELECT count(*) FROM notifications WHERE kind = 'alert' AND code = $1
		AND data->>'subject_id' = $2`, kind, subject)
}

func subject(id uuid.UUID) string { return "session:" + id.String() }

func (e *env) anomalies(sessionID uuid.UUID) int {
	e.t.Helper()
	return e.count(`SELECT count(*) FROM charger_events WHERE action = 'meter_anomaly' AND session_id = $1`, sessionID)
}

// stopsFor counts RemoteStop calls for txID.
func (e *env) stopsFor(txID int) int {
	n := 0
	for _, c := range e.cmd.stopCalls() {
		if c.TxID == txID {
			n++
		}
	}
	return n
}
