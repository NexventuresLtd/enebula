package admin_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/ocpp"
	"github.com/enebula/charge/internal/sessions"
)

// waitBlocked waits until a transaction of this test's database waits for a
// row lock.
func (e *env) waitBlocked() {
	// Runs on the goroutine of the gated transaction: no require here.
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		var n int
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n); err == nil && n > 0 {
			return
		}
	}
	e.t.Error("no transaction waited for a lock")
}

// adjustDuring starts a wallet adjustment while the caller's transaction
// holds the wallet, waits until it queues behind it, and returns where its
// response arrives.
func (e *env) adjustDuring(user uuid.UUID, tok string, amount int64) (func(), <-chan resp) {
	out := make(chan resp, 1)
	return func() {
		go func() {
			out <- e.do(http.MethodPost, adjustPath(user), tok, map[string]any{"amount": amount, "reason": "goodwill"},
				header("Idempotency-Key", uuid.NewString()))
		}()
		e.waitBlocked()
	}, out
}

// A wallet adjustment locks the customer and then the wallet; a settlement
// locks the wallet and then needs the customer's row for the receipt's
// foreign key. Neither may kill the other with a deadlock (40P01).
func TestWalletAdjust_NoDeadlockWithSettlement(t *testing.T) {
	e := newEnv(t)
	s := e.site("Deadlock Hotel")
	u, w, _ := e.customer()
	e.topUp(u, w, 5000)
	id, txID := e.charging(s, u)
	gate, adjusted := e.adjustDuring(u, e.admin(), 100)
	e.g.settle.Store(&gate)

	require.NoError(t, e.ss.OnTransactionStopped(e.ctx, ocpp.StopTx{ChargerID: s.charger.ID, OCPPTxID: txID,
		MeterStopWh: 1000 + 1234, Reason: "Local", At: e.clk.Now()}), "the settlement commits")
	r := <-adjusted
	assert.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	assert.Equal(t, "completed", e.state(id))
	assert.EqualValues(t, 5000-432+100, e.balance(w).Total)
	require.NoError(t, e.ws.Verify(e.ctx, w))
}

// The same against an authorization, which inserts the session (a foreign
// key to the customer) while it holds the wallet.
func TestWalletAdjust_NoDeadlockWithAuthorize(t *testing.T) {
	e := newEnv(t)
	s := e.site("Authorize Deadlock Hotel")
	u, w, _ := e.customer()
	e.topUp(u, w, 5000)
	require.NoError(t, e.ws.SetPIN(e.ctx, u, "1234"))
	e.online(s.charger, time.Second, "Available")
	gate, adjusted := e.adjustDuring(u, e.admin(), 100)
	e.g.authorize.Store(&gate)

	_, err := e.ss.Authorize(e.ctx, sessions.AuthorizeInput{UserID: u, ConnectorID: s.connectors[0].ID, PIN: "1234",
		IdempotencyKey: uuid.NewString()})
	require.NoError(t, err)
	r := <-adjusted
	assert.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	assert.EqualValues(t, 5100, e.balance(w).Total)
	assert.EqualValues(t, 5000, e.balance(w).Held)
}
