package payments

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/internal/payments/nexpay"
	"github.com/enebula/charge/internal/payments/nexpay/nexpaytest"
	"github.com/enebula/charge/internal/wallet"

	"github.com/rs/zerolog"
)

// A failing apply must release the webhook claim so the provider's
// redelivery is processed: claim and apply commit or roll back together.
func TestWebhook_FailingApplyReleasesClaim(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	fake := nexpaytest.New(t)
	cfg := fake.ClientConfig()
	cfg.WebhookKey = fake.WebhookPublicKeyBase64()
	client, err := nexpay.NewClient(cfg, nil, clock.Real)
	require.NoError(t, err)
	ws, err := wallet.NewService(wallet.Options{Pool: pool, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	nop := zerolog.Nop()
	prov := NewNexPayProvider(client, nop)
	svc, err := NewService(Options{Pool: pool, Wallet: ws, MinTopupRWF: 5000, Logger: &nop,
		Providers: map[Channel]Provider{ChannelMTNMoMo: prov}})
	require.NoError(t, err)

	var userID, walletID uuid.UUID
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO users (phone, role) VALUES ('+250788000111', 'customer') RETURNING id`).Scan(&userID))
	_, err = pool.Exec(ctx, `INSERT INTO customer_profiles (user_id) VALUES ($1)`, userID)
	require.NoError(t, err)
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO wallets (user_id) VALUES ($1) RETURNING id`, userID).Scan(&walletID))
	p, err := svc.StartTopup(ctx, StartTopupInput{UserID: userID, AmountRWF: 5000, Channel: ChannelMTNMoMo, Phone: "0780000001", IdempotencyKey: "k"})
	require.NoError(t, err)
	tx, err := fake.Settle(p.ProviderRef, "")
	require.NoError(t, err)
	h, body := fake.SignedWebhook("", tx)

	boom := errors.New("injected failure after the credit")
	svc.afterApply = func(context.Context, pgx.Tx, Payment) error { return boom }
	_, err = svc.HandleWebhook(ctx, "nexpay", h, nil, body)
	require.ErrorIs(t, err, boom)
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM payment_webhooks`).Scan(&n))
	assert.Zero(t, n, "the claim rolled back with the failed apply")
	var bal int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT balance FROM wallets WHERE id = $1`, walletID).Scan(&bal))
	assert.Zero(t, bal, "and so did the credit")

	svc.afterApply = nil
	dup, err := svc.HandleWebhook(ctx, "nexpay", h, nil, body)
	require.NoError(t, err)
	assert.False(t, dup, "the redelivery is processed, not treated as a duplicate")
	require.NoError(t, pool.QueryRow(ctx, `SELECT balance FROM wallets WHERE id = $1`, walletID).Scan(&bal))
	assert.EqualValues(t, 5000, bal)
}
