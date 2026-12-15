package sessions_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/ocpp"
	"github.com/enebula/charge/internal/sessions"
)

// TestExpireStalledStarts_AuthorizedNeverStarted: a session whose
// RemoteStart was never sent (a crash between the commit and Start) is
// failed and its hold released.
func TestExpireStalledStarts_AuthorizedNeverStarted(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	sess, err := e.svc.Authorize(e.ctx, sessions.AuthorizeInput{UserID: c.id, ConnectorID: s.conn[1],
		QRToken: e.connectorToken(s.conn[1]), PIN: "1234", IdempotencyKey: uuid.NewString()})
	require.NoError(t, err)
	assert.Zero(t, e.available(c))
	e.clk.Advance(e.cfg.StartTimeout + time.Second)
	n, err := e.svc.ExpireStalledStarts(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, sessions.StateFailed, e.state(sess.ID))
	assert.Equal(t, "start_timeout", e.stopReason(sess.ID))
	assert.True(t, e.holdReleased(sess.ID))
	assert.Equal(t, int64(5000), e.available(c))
	assertAuthExpired(t, e, sess.ID)
	assert.Empty(t, e.cmd.startCalls())
}

// TestExpireStalledStarts_ContinuesPastPoisonedSession: one session that
// cannot be failed does not stop the others; the first error is returned.
func TestExpireStalledStarts_ContinuesPastPoisonedSession(t *testing.T) {
	e := newEnv(t)
	var ids []uuid.UUID
	var cs []customer
	for range 3 {
		s := e.site()
		c := e.customer(5000)
		sess, err := e.svc.Authorize(e.ctx, sessions.AuthorizeInput{UserID: c.id, ConnectorID: s.conn[1],
			QRToken: e.connectorToken(s.conn[1]), PIN: "1234", IdempotencyKey: uuid.NewString()})
		require.NoError(t, err)
		ids = append(ids, sess.ID)
		cs = append(cs, c)
		e.clk.Advance(time.Second)
	}
	e.exec(`CREATE FUNCTION poison() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN IF NEW.id = '` + ids[0].String() + `' THEN RAISE EXCEPTION 'poisoned'; END IF; RETURN NEW; END $$`)
	e.exec(`CREATE TRIGGER poison BEFORE UPDATE ON charging_sessions FOR EACH ROW EXECUTE FUNCTION poison()`)
	e.clk.Advance(e.cfg.StartTimeout + time.Second)

	n, err := e.svc.ExpireStalledStarts(e.ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "poisoned")
	assert.Equal(t, 2, n)
	assert.Equal(t, sessions.StateAuthorized, e.state(ids[0]))
	assert.False(t, e.holdReleased(ids[0]), "the poisoned session's transaction rolled back whole")
	for i := 1; i < 3; i++ {
		assert.Equal(t, sessions.StateFailed, e.state(ids[i]))
		assert.Equal(t, int64(5000), e.available(cs[i]))
	}
}

// TestCommanderPanic_UnknownOutcome: a panicking Commander does not take the
// process down; the session is treated as an unknown outcome (it stays
// start_requested with its hold) and later commands still work.
func TestCommanderPanic_UnknownOutcome(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	e.cmd.panics.Store(true)
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	e.settle()
	assert.Equal(t, sessions.StateStartRequested, e.state(r.id()))
	assert.False(t, e.holdReleased(r.id()))

	e.cmd.panics.Store(false)
	c2 := e.customer(5000)
	r2 := e.start(c2, s.conn[2], e.connectorToken(s.conn[2]), "1234")
	require.Equal(t, http.StatusCreated, r2.status, "%s", r2.raw)
	e.settle()
	assert.Equal(t, sessions.StateStarting, e.state(r2.id()))

	// A panicking RemoteStop is an unknown outcome: retried, then the
	// session is interrupted (R90).
	oc := e.customer(5000)
	id := e.charging(e.site(), oc, 77)
	e.cmd.panics.Store(true)
	require.Equal(t, http.StatusAccepted, e.stop(oc.token, id).status)
	e.settle()
	assert.Equal(t, sessions.StopTries, e.stopsFor(77))
	assert.Equal(t, sessions.StateInterrupted, e.state(id))
}

// TestLateStartFailureAfterCharging: a Rejected or Offline RemoteStart answer
// that arrives after the charger already started does not fail the session
// or release its hold.
func TestLateStartFailureAfterCharging(t *testing.T) {
	for _, late := range []error{ocpp.ErrRejected, ocpp.ErrOffline} {
		t.Run(late.Error(), func(t *testing.T) {
			e := newEnv(t)
			s := e.site()
			c := e.customer(5000)
			e.cmd.gate = make(chan struct{})
			e.cmd.entered = make(chan struct{}, 1)
			r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
			require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
			<-e.cmd.entered
			id := r.id()
			require.NoError(t, e.svc.OnTransactionStarted(e.ctx, e.startTx(s, 1, id, 88)))
			e.cmd.setStartErr(fmt.Errorf("%w: late", late))
			close(e.cmd.gate)
			e.settle()
			assert.Equal(t, sessions.StateCharging, e.state(id))
			assert.False(t, e.holdReleased(id))
			b := e.balance(c)
			assert.Equal(t, int64(5000), b.Held)
			assert.Zero(t, b.Available)
		})
	}
}

// TestOrphanTransactionAlert: when the gateway accepted a transaction that
// no session takes (its session failed, or its authorization was already
// used), a durable staff alert is raised, naming the session but never the
// id_tag.
func TestOrphanTransactionAlert(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	alert := func(id uuid.UUID) (int, string) {
		var (
			n   int
			msg string
		)
		require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT count(*), coalesce(max(message), '') FROM notifications
			WHERE kind = 'alert' AND code = 'orphan_transaction' AND data->>'subject_id' = $1`, subject(id)).Scan(&n, &msg))
		return n, msg
	}

	// Used authorization: a second transaction for the same tag.
	used := e.charging(s, e.customer(5000), 91)
	tag := e.idTag(used)
	st := e.startTx(s, 1, used, 92)
	require.NoError(t, e.svc.OnTransactionStarted(e.ctx, st))
	n, msg := alert(used)
	assert.Equal(t, 1, n)
	assert.NotContains(t, msg, tag)
	assert.Equal(t, sessions.StateCharging, e.state(used))

	// Failed session: the charger started after the session was given up.
	e.cmd.setStartErr(ocpp.ErrRejected)
	r := e.start(e.customer(5000), s.conn[2], e.connectorToken(s.conn[2]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	e.settle()
	failed := r.id()
	require.Equal(t, sessions.StateFailed, e.state(failed))
	ftag := e.idTag(failed)
	require.NoError(t, e.svc.OnTransactionStarted(e.ctx, e.startTx(s, 2, failed, 93)))
	n, msg = alert(failed)
	assert.Equal(t, 1, n)
	assert.NotContains(t, msg, ftag)
	assert.Equal(t, sessions.StateFailed, e.state(failed))
}
