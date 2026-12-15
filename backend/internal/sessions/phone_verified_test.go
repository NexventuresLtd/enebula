package sessions_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/sessions"
	"github.com/enebula/charge/internal/wallet"
)

// passwordCustomer registers a customer with a password (phone unverified),
// funds the wallet with balance RWF and sets PIN 1234.
func (e *env) passwordCustomer(balance int64) (customer, string) {
	e.t.Helper()
	e164 := randomPhone()
	pair, err := e.ids.Register(e.ctx, e164, "correct horse battery", "")
	require.NoError(e.t, err)
	var c customer
	c.token = pair.AccessToken
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT id FROM users WHERE phone = $1`, e164).Scan(&c.id))
	c.walletID, err = wallet.WalletFor(e.ctx, e.pool, c.id)
	require.NoError(e.t, err)
	e.deposit(c, balance)
	require.NoError(e.t, e.ws.SetPIN(e.ctx, c.id, "1234"), "an unverified account may set its PIN")
	return c, e164
}

// R107(3): an account whose phone is not verified cannot start a session;
// once a top-up from its own number verified it, it can.
func TestStart_RefusedUntilThePhoneIsVerified(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c, e164 := e.passwordCustomer(5000)

	r := e.start(c, s.conn[1], "", "1234")
	assert.Equal(t, http.StatusForbidden, r.status, "%s", r.raw)
	assert.Equal(t, "phone_unverified", r.code())
	assert.Equal(t, "Top up from your phone number to verify it, then start charging.", r.errBody()["message"])
	assert.Zero(t, e.count(`SELECT count(*) FROM charging_sessions WHERE user_id = $1`, c.id), "nothing created")
	assert.Equal(t, int64(5000), e.available(c), "no hold")
	assert.Empty(t, e.cmd.startCalls())

	_, err := e.svc.Authorize(e.ctx, sessions.AuthorizeInput{UserID: c.id, ConnectorID: s.conn[1], PIN: "1234",
		IdempotencyKey: uuid.NewString()})
	assert.ErrorIs(t, err, sessions.ErrPhoneUnverified, "the service refuses too, not only HTTP")

	require.NoError(t, db.WithTx(e.ctx, e.pool, func(tx pgx.Tx) error {
		return identity.PhoneVerifier{}.MarkVerified(e.ctx, tx, c.id, e164)
	}))
	r = e.start(c, s.conn[1], "", "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
}
