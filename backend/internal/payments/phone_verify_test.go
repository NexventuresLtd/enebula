package payments_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/payments"
)

// unverifiedCustomer inserts a customer (phone not verified, like a fresh
// password account) with a profile and an empty wallet.
func (e *env) unverifiedCustomer(e164 string) (userID, walletID uuid.UUID) {
	e.t.Helper()
	require.NoError(e.t, e.pool.QueryRow(e.ctx,
		`INSERT INTO users (phone, role) VALUES ($1, 'customer') RETURNING id`, e164).Scan(&userID))
	_, err := e.pool.Exec(e.ctx, `INSERT INTO customer_profiles (user_id) VALUES ($1)`, userID)
	require.NoError(e.t, err)
	require.NoError(e.t, e.pool.QueryRow(e.ctx,
		`INSERT INTO wallets (user_id) VALUES ($1) RETURNING id`, userID).Scan(&walletID))
	return userID, walletID
}

func (e *env) verifiedAt(userID uuid.UUID) *time.Time {
	e.t.Helper()
	var at *time.Time
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT phone_verified_at FROM users WHERE id = $1`, userID).Scan(&at))
	return at
}

// R107(3): a successful top-up paid from the account's own number verifies
// it, once; from another number, or unsuccessful, it does not.
func TestTopupFromOwnNumberVerifiesThePhone(t *testing.T) {
	e := newEnv(t)
	own := randomPhone()
	userID, walletID := e.unverifiedCustomer(own)
	verifications := func() int {
		return e.count(`SELECT count(*) FROM audit_logs WHERE action = 'auth.phone_verified' AND target = $1`,
			"user:"+userID.String())
	}

	// From another number: credited, not verified.
	other := e.start(userID, 5000, phoneMTN)
	e.apply(other.Reference, payments.StatusSuccessful, 5000)
	assert.EqualValues(t, 5000, e.balance(walletID))
	assert.Nil(t, e.verifiedAt(userID), "another number proves nothing about this one")

	// From its own number but failed: not verified.
	failed := e.start(userID, 5000, own)
	e.apply(failed.Reference, payments.StatusFailed, 0)
	assert.Nil(t, e.verifiedAt(userID))

	// From its own number and successful: verified, at the injected clock.
	p := e.start(userID, 5000, own)
	e.apply(p.Reference, payments.StatusSuccessful, 5000)
	at := e.verifiedAt(userID)
	require.NotNil(t, at)
	assert.True(t, at.Equal(e.clk.Now()), "verified at %s, clock %s", at, e.clk.Now())
	assert.Equal(t, 1, verifications())

	// Replays and later top-ups change nothing.
	e.clk.Advance(time.Hour)
	e.apply(p.Reference, payments.StatusSuccessful, 5000)
	again := e.start(userID, 5000, own)
	e.apply(again.Reference, payments.StatusSuccessful, 5000)
	assert.True(t, e.verifiedAt(userID).Equal(*at), "idempotent")
	assert.Equal(t, 1, verifications())
	assert.Equal(t, 1, e.deposits(p.ID))
}

// failingVerifier makes the verification fail, to show it shares the credit's
// transaction.
type failingVerifier struct{}

func (failingVerifier) MarkVerified(context.Context, pgx.Tx, uuid.UUID, string) error {
	return errors.New("verifier down")
}

func TestTopupPhoneVerificationSharesTheCreditTransaction(t *testing.T) {
	e := newEnv(t, func(o *payments.Options) { o.PhoneVerifier = failingVerifier{} })
	own := randomPhone()
	userID, walletID := e.unverifiedCustomer(own)
	p := e.start(userID, 5000, own)
	_, err := e.svc.ApplyStatus(e.ctx, p.Reference, payments.StatusSuccessful,
		payments.ApplyEvidence{Source: payments.SourceWebhook, AmountRWF: 5000})
	require.Error(t, err)
	assert.Zero(t, e.balance(walletID), "no credit without the verification step")
	status, _, _ := e.row(p.ID)
	assert.Equal(t, "pending", status)
}

// An unverified (password) account may top up.
func TestTopupHTTP_UnverifiedAccountMayTopUp(t *testing.T) {
	a := newAPI(t)
	own := randomPhone()
	pair, err := a.ids.Register(a.ctx, own, "correct horse battery", "")
	require.NoError(t, err)
	r := a.do(http.MethodPost, "/api/v1/payments/topups", pair.AccessToken, "key-1", topupBody(5000, own))
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
}
