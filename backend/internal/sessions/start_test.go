package sessions_test

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/ocpp"
	"github.com/enebula/charge/internal/sessions"
)

// TestQRScanToCharging_FullPath (P1): QR token -> authorize -> RemoteStart ->
// StartTransaction -> charging, through the HTTP API and the sink.
func TestQRScanToCharging_FullPath(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	r := e.start(c, s.conn[2], e.stationToken(s.stationID), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	id := r.id()
	e.settle()
	calls := e.cmd.startCalls()
	require.Len(t, calls, 1)
	assert.Equal(t, startCall{s.chargerID, 2, e.idTag(id)}, calls[0])
	assert.Equal(t, sessions.StateStarting, e.state(id))

	e.clk.Advance(5 * time.Second)
	require.NoError(t, e.svc.OnTransactionStarted(e.ctx, e.startTx(s, 2, id, 41)))
	g := e.get(c.token, id)
	require.Equal(t, http.StatusOK, g.status, "%s", g.raw)
	assert.Equal(t, "charging", g.data()["state"])
	assert.Equal(t, true, g.data()["stoppable"])
	assert.NotNil(t, g.data()["started_at"])
	var (
		txID       int
		meterStart int64
		used       bool
	)
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT cs.ocpp_tx_id, cs.meter_start_wh, a.used_at IS NOT NULL
		FROM charging_sessions cs JOIN charging_authorizations a ON a.session_id = cs.id WHERE cs.id = $1`, id).
		Scan(&txID, &meterStart, &used))
	assert.Equal(t, 41, txID)
	assert.Equal(t, int64(1000), meterStart)
	assert.True(t, used, "the authorization is marked used")
	assert.False(t, e.holdReleased(id))
	assertAuthExpired(t, e, id) // a used id_tag never authorizes another transaction
	assert.Zero(t, e.count(`SELECT count(*) FROM notifications WHERE code = 'orphan_transaction'`))
}

func TestSessionNotChargingUntilStartTransaction(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	assert.Contains(t, []any{"authorized", "start_requested", "starting"}, r.data()["state"])
	assert.Nil(t, r.data()["started_at"])
	e.settle()
	id := r.id()
	assert.Equal(t, sessions.StateStarting, e.state(id), "Accepted RemoteStart: starting, not charging")
	e.clk.Advance(30 * time.Second)
	assert.Equal(t, sessions.StateStarting, e.state(id))
	g := e.get(c.token, id).data()
	assert.Equal(t, "starting", g["state"])
	assert.Equal(t, false, g["stoppable"])
	assert.EqualValues(t, 0, g["duration_s"])

	require.NoError(t, e.svc.OnTransactionStarted(e.ctx, e.startTx(s, 1, id, 7)))
	assert.Equal(t, sessions.StateCharging, e.state(id))
}

func TestRemoteStartRejected_FailsAndReleasesHold(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	e.cmd.setStartErr(fmt.Errorf("%w: answered Rejected", ocpp.ErrRejected))
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	e.settle()
	id := r.id()
	assert.Equal(t, sessions.StateFailed, e.state(id))
	assert.Equal(t, "remote_start_rejected", e.stopReason(id))
	assert.True(t, e.holdReleased(id))
	assert.Equal(t, int64(5000), e.available(c))
	assertAuthExpired(t, e, id)

	// The connector is free again.
	e.cmd.setStartErr(nil)
	r = e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	assert.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
}

func TestRemoteStartOffline_FailsAndReleasesHold(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	e.cmd.setStartErr(fmt.Errorf("%w: RemoteStartTransaction", ocpp.ErrOffline))
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	e.settle()
	assert.Equal(t, sessions.StateFailed, e.state(r.id()))
	assert.Equal(t, "charger_offline", e.stopReason(r.id()))
	assert.True(t, e.holdReleased(r.id()))
	assert.Equal(t, int64(5000), e.available(c))
	assertAuthExpired(t, e, r.id())
}

// TestRemoteStartTimeout_StaysStartRequested (R90): the outcome is unknown,
// so the session waits for the StartTransaction window.
func TestRemoteStartTimeout_StaysStartRequested(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	e.cmd.setStartErr(fmt.Errorf("%w: RemoteStartTransaction", ocpp.ErrTimeout))
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	e.settle()
	id := r.id()
	assert.Equal(t, sessions.StateStartRequested, e.state(id))
	assert.False(t, e.holdReleased(id))
	assert.Zero(t, e.available(c))

	// The charger did start after all.
	require.NoError(t, e.svc.OnTransactionStarted(e.ctx, e.startTx(s, 1, id, 9)))
	assert.Equal(t, sessions.StateCharging, e.state(id))
}

// TestNoStartTransactionIn60s_Fails: a session asked to start that is not
// charging within START_TIMEOUT (injected clock) is failed, its hold
// released and its id_tag expired.
func TestNoStartTransactionIn60s_Fails(t *testing.T) {
	for _, startErr := range []error{nil, ocpp.ErrTimeout} {
		t.Run(fmt.Sprint(startErr), func(t *testing.T) {
			e := newEnv(t)
			s := e.site()
			c := e.customer(5000)
			e.cmd.setStartErr(startErr)
			r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
			require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
			e.settle()
			id := r.id()

			e.clk.Advance(e.cfg.StartTimeout - time.Second)
			n, err := e.svc.ExpireStalledStarts(e.ctx)
			require.NoError(t, err)
			assert.Zero(t, n)
			assert.NotEqual(t, sessions.StateFailed, e.state(id))

			e.clk.Advance(2 * time.Second)
			n, err = sessions.NewWorker(e.svc, time.Second, nil).Tick(e.ctx)
			require.NoError(t, err)
			assert.Equal(t, 1, n)
			assert.Equal(t, sessions.StateFailed, e.state(id))
			assert.Equal(t, "start_timeout", e.stopReason(id))
			assert.True(t, e.holdReleased(id))
			assert.Equal(t, int64(5000), e.available(c))
			assertAuthExpired(t, e, id)

			// A late StartTransaction changes nothing.
			require.NoError(t, e.svc.OnTransactionStarted(e.ctx, e.startTx(s, 1, id, 3)))
			assert.Equal(t, sessions.StateFailed, e.state(id))

			n, err = e.svc.ExpireStalledStarts(e.ctx)
			require.NoError(t, err)
			assert.Zero(t, n, "already failed")
		})
	}
}

func TestExpireStalledStarts_LeavesChargingAlone(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	id := e.charging(s, e.customer(5000), 5)
	e.clk.Advance(time.Hour)
	n, err := e.svc.ExpireStalledStarts(e.ctx)
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Equal(t, sessions.StateCharging, e.state(id))
}

func TestWorker_RunTicksUntilCancelled(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	sess, err := e.svc.Authorize(e.ctx, sessions.AuthorizeInput{UserID: c.id, ConnectorID: s.conn[1],
		QRToken: e.connectorToken(s.conn[1]), PIN: "1234", IdempotencyKey: uuid.NewString()})
	require.NoError(t, err)
	e.clk.Advance(e.cfg.StartTimeout + time.Second)

	ticks := make(chan time.Time)
	ticked := make(chan int)
	w := sessions.NewWorker(e.svc, time.Hour, nil)
	sessions.SetWorkerHooks(w, ticks, func(n int, err error) { assert.NoError(t, err); ticked <- n })
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	ticks <- e.clk.Now()
	assert.Equal(t, 1, <-ticked)
	assert.Equal(t, sessions.StateFailed, e.state(sess.ID))
	ticks <- e.clk.Now()
	assert.Equal(t, 0, <-ticked)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not stop")
	}
}

func TestStartTransaction_ReplayIdempotent(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	id := e.charging(s, e.customer(5000), 11)
	var startedAt time.Time
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT started_at FROM charging_sessions WHERE id = $1`, id).Scan(&startedAt))
	e.clk.Advance(time.Minute)
	st := e.startTx(s, 1, id, 11)
	require.NoError(t, e.svc.OnTransactionStarted(e.ctx, st))
	st.OCPPTxID = 12
	require.NoError(t, e.svc.OnTransactionStarted(e.ctx, st), "a second transaction for a used tag is ignored")
	var (
		again time.Time
		txID  int
	)
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT started_at, ocpp_tx_id FROM charging_sessions WHERE id = $1`, id).
		Scan(&again, &txID))
	assert.True(t, startedAt.Equal(again))
	assert.Equal(t, 11, txID)
	assert.Equal(t, sessions.StateCharging, e.state(id))
}

func TestStartTransaction_MismatchOrExpiredIgnored(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	other := e.site()
	c := e.customer(5000)
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	e.settle()
	id := r.id()

	cases := map[string]func(*ocpp.StartTx){
		"unknown tag":       func(st *ocpp.StartTx) { st.IDTag = "0123456789abcdef" },
		"malformed tag":     func(st *ocpp.StartTx) { st.IDTag = "nope" },
		"another charger":   func(st *ocpp.StartTx) { st.ChargerID = other.chargerID },
		"another connector": func(st *ocpp.StartTx) { st.ConnectorNo = 2 },
	}
	for name, mut := range cases {
		st := e.startTx(s, 1, id, 21)
		mut(&st)
		require.NoError(t, e.svc.OnTransactionStarted(e.ctx, st), name)
		assert.Equal(t, sessions.StateStarting, e.state(id), name)
	}

	e.clk.Advance(e.cfg.AuthLifetime + time.Second)
	require.NoError(t, e.svc.OnTransactionStarted(e.ctx, e.startTx(s, 1, id, 22)))
	assert.Equal(t, sessions.StateStarting, e.state(id), "expired authorization")
	assert.Zero(t, e.count(`SELECT count(*) FROM notifications WHERE code = 'orphan_transaction'`),
		"a mismatch or an expired tag is not an orphan of this session")
}

// TestCommandsNeverSentSynchronously (R97): RemoteStart runs on the service's
// own goroutine: the HTTP request returns while the command is still
// waiting, and OnTransactionStarted sends no command at all.
func TestCommandsNeverSentSynchronously(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	e.cmd.gate = make(chan struct{})
	e.cmd.entered = make(chan struct{}, 1)
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	select {
	case <-e.cmd.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("RemoteStart was never sent")
	}
	assert.EqualValues(t, 1, e.cmd.inFlight.Load(), "the request returned while the command still waits")
	id := r.id()
	assert.Equal(t, sessions.StateStartRequested, e.state(id))

	// The charger's StartTransaction can arrive before the RemoteStart answer.
	done := make(chan error, 1)
	go func() { done <- e.svc.OnTransactionStarted(e.ctx, e.startTx(s, 1, id, 31)) }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("OnTransactionStarted blocked")
	}
	assert.Len(t, e.cmd.startCalls(), 1)
	assert.Empty(t, e.cmd.stopCalls())
	assert.Equal(t, sessions.StateCharging, e.state(id))

	close(e.cmd.gate)
	e.settle()
	assert.Equal(t, sessions.StateCharging, e.state(id), "a late Accepted does not move a charging session back")
}

// TestDoubleTapStart_OneRemoteStart: concurrent Start calls on one authorized
// session send exactly one command.
func TestDoubleTapStart_OneRemoteStart(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	sess, err := e.svc.Authorize(e.ctx, sessions.AuthorizeInput{UserID: c.id, ConnectorID: s.conn[1],
		QRToken: e.connectorToken(s.conn[1]), PIN: "1234", IdempotencyKey: uuid.NewString()})
	require.NoError(t, err)
	assert.Equal(t, sessions.StateAuthorized, sess.State)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { assert.NoError(t, e.svc.Start(e.ctx, sess.ID)) })
	}
	wg.Wait()
	e.settle()
	assert.Len(t, e.cmd.startCalls(), 1)
	assert.Equal(t, sessions.StateStarting, e.state(sess.ID))
}

func TestStart_WithoutCommander_503(t *testing.T) {
	e := newEnv(t, withoutCommander())
	s := e.site()
	c := e.customer(5000)
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	assert.Equal(t, http.StatusServiceUnavailable, r.status)
	assert.Equal(t, "charging_unavailable", r.code())
	assert.Zero(t, e.count(`SELECT count(*) FROM charging_sessions`))
	assert.Equal(t, int64(5000), e.available(c))
}

func assertAuthExpired(t *testing.T, e *env, id uuid.UUID) {
	t.Helper()
	var expires time.Time
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT expires_at FROM charging_authorizations WHERE session_id = $1`, id).
		Scan(&expires))
	assert.False(t, expires.After(e.clk.Now()), "the id_tag no longer authorizes a StartTransaction")
}
