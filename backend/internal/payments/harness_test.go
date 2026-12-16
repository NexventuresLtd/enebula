package payments_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/internal/payments"
	"github.com/enebula/charge/internal/payments/nexpay"
	"github.com/enebula/charge/internal/payments/nexpay/nexpaytest"
	"github.com/enebula/charge/internal/wallet"
)

// Sandbox numbers (NexPay's documented outcomes) and ordinary ones.
const (
	phoneOK       = "0780000001" // SUCCESSFUL when settled
	phoneExpires  = "0780000003" // EXPIRED when settled
	phoneRejected = "0780000005" // FAILED payer_not_found at submission
	phoneMTN      = "0788123456" // any other MTN number succeeds when settled
	phoneAirtel   = "0728123456"
)

// syncBuffer is a goroutine-safe log sink.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type env struct {
	t      *testing.T
	ctx    context.Context
	pool   *pgxpool.Pool
	clk    *clock.Fake
	fake   *nexpaytest.Server
	client *nexpay.Client
	prov   *payments.NexPayProvider
	wallet *wallet.Service
	mr     *miniredis.Miniredis
	rdb    *redis.Client
	logs   *syncBuffer
	logger zerolog.Logger
	svc    *payments.Service
	opts   payments.Options
}

type envOpt func(*payments.Options)

func withMinTopup(n int64) envOpt { return func(o *payments.Options) { o.MinTopupRWF = n } }
func withBatch(n int) envOpt      { return func(o *payments.Options) { o.ReconcileBatch = n } }
func withReference(ref string) envOpt {
	return func(o *payments.Options) { o.NewReference = func() (string, error) { return ref, nil } }
}
func withProvider(ch payments.Channel, p payments.Provider) envOpt {
	return func(o *payments.Options) { o.Providers[ch] = p }
}
func withoutRedis() envOpt { return func(o *payments.Options) { o.Redis = nil } }

func newEnv(t *testing.T, opts ...envOpt) *env {
	t.Helper()
	pool := dbtest.New(t)
	fake := nexpaytest.New(t)
	cfg := fake.ClientConfig()
	cfg.WebhookKey = fake.WebhookPublicKeyBase64()
	noWait := func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	client, err := nexpay.NewClient(cfg, nil, clock.Real, nexpay.WithSleep(noWait))
	require.NoError(t, err)
	logs := &syncBuffer{}
	logger := zerolog.New(logs)
	prov := payments.NewNexPayProvider(client, logger)
	ws, err := wallet.NewService(wallet.Options{Pool: pool, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	clk := clock.NewFake(time.Now().UTC().Truncate(time.Microsecond))
	o := payments.Options{
		Pool: pool, Wallet: ws, Redis: rdb, Clock: clk, MinTopupRWF: 5000, Logger: &logger,
		Providers: map[payments.Channel]payments.Provider{payments.ChannelMTNMoMo: prov},
	}
	for _, fn := range opts {
		fn(&o)
	}
	svc, err := payments.NewService(o)
	require.NoError(t, err)
	return &env{t: t, ctx: context.Background(), pool: pool, clk: clk, fake: fake, client: client, prov: prov,
		wallet: ws, mr: mr, rdb: rdb, logs: logs, logger: logger, svc: svc, opts: o}
}

func randomPhone() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("+25078%07d", (uint32(b[0])<<24|uint32(b[1])<<16|uint32(b[2])<<8|uint32(b[3]))%10000000)
}

// customer inserts a customer with a profile and an empty wallet.
func (e *env) customer() (userID, walletID uuid.UUID) {
	e.t.Helper()
	require.NoError(e.t, e.pool.QueryRow(e.ctx,
		`INSERT INTO users (phone, role) VALUES ($1, 'customer') RETURNING id`, randomPhone()).Scan(&userID))
	_, err := e.pool.Exec(e.ctx, `INSERT INTO customer_profiles (user_id) VALUES ($1)`, userID)
	require.NoError(e.t, err)
	require.NoError(e.t, e.pool.QueryRow(e.ctx,
		`INSERT INTO wallets (user_id) VALUES ($1) RETURNING id`, userID).Scan(&walletID))
	return userID, walletID
}

func (e *env) start(userID uuid.UUID, amount int64, ph string) payments.Payment {
	e.t.Helper()
	p, err := e.svc.StartTopup(e.ctx, payments.StartTopupInput{
		UserID: userID, AmountRWF: amount, Channel: payments.ChannelMTNMoMo, Phone: ph, IdempotencyKey: uuid.NewString(),
	})
	require.NoError(e.t, err)
	return p
}

// startAirtel starts a top-up on the channel only old payments and the tests' own providers use.
func (e *env) startAirtel(userID uuid.UUID, amount int64) payments.Payment {
	e.t.Helper()
	p, err := e.svc.StartTopup(e.ctx, payments.StartTopupInput{
		UserID: userID, AmountRWF: amount, Channel: payments.ChannelAirtelMoney, Phone: phoneAirtel, IdempotencyKey: uuid.NewString(),
	})
	require.NoError(e.t, err)
	return p
}

func (e *env) apply(ref string, st payments.Status, amount int64) payments.Payment {
	e.t.Helper()
	p, err := e.svc.ApplyStatus(e.ctx, ref, st, payments.ApplyEvidence{Source: payments.SourceWebhook, AmountRWF: amount})
	require.NoError(e.t, err)
	return p
}

func (e *env) balance(walletID uuid.UUID) int64 {
	e.t.Helper()
	var b int64
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT balance FROM wallets WHERE id = $1`, walletID).Scan(&b))
	return b
}

// deposits counts the payment's deposit entries.
func (e *env) deposits(paymentID uuid.UUID) int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.pool.QueryRow(e.ctx,
		`SELECT count(*) FROM wallet_ledger_entries WHERE payment_id = $1 AND type = 'deposit'`, paymentID).Scan(&n))
	return n
}

func (e *env) row(id uuid.UUID) (status, failure string, providerRef *string) {
	e.t.Helper()
	var fc *string
	require.NoError(e.t, e.pool.QueryRow(e.ctx,
		`SELECT status, failure_code, provider_ref FROM payments WHERE id = $1`, id).Scan(&status, &fc, &providerRef))
	if fc != nil {
		failure = *fc
	}
	return status, failure, providerRef
}

func (e *env) alerts(code string) int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.pool.QueryRow(e.ctx,
		`SELECT count(*) FROM notifications WHERE kind = 'alert' AND code = $1`, code).Scan(&n))
	return n
}

func (e *env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.pool.QueryRow(e.ctx, sql, args...).Scan(&n))
	return n
}

// fakeTx is the fake NexPay's transaction for reference.
func (e *env) fakeTx(reference string) nexpay.Transaction {
	e.t.Helper()
	for _, tx := range e.fake.Transactions() {
		if tx.Reference == reference {
			return tx
		}
	}
	e.t.Fatalf("no fake transaction for %s", reference)
	return nexpay.Transaction{}
}

func (e *env) settle(reference, status string) nexpay.Transaction {
	e.t.Helper()
	tx, err := e.fake.Settle(e.fakeTx(reference).ID, status)
	require.NoError(e.t, err)
	return tx
}

func (e *env) posts() int {
	n := 0
	for _, r := range e.fake.Requests() {
		if r.Method == "POST" {
			n++
		}
	}
	return n
}

func (e *env) tx(fn func(pgx.Tx) error) error { return db.WithTx(e.ctx, e.pool, fn) }

// lockPIN sets a PIN and locks it with three wrong guesses.
func (e *env) lockPIN(userID uuid.UUID) {
	e.t.Helper()
	require.NoError(e.t, e.wallet.SetPIN(e.ctx, userID, "1234"))
	for range wallet.MaxPINAttempts {
		_, _ = e.wallet.VerifyPIN(e.ctx, userID, "0000")
	}
	st, err := e.wallet.PINStatus(e.ctx, userID)
	require.NoError(e.t, err)
	require.True(e.t, st.Locked)
}
