package wallet_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/internal/wallet"
)

// env is one migrated test database with a wallet service on it.
type env struct {
	t           *testing.T
	ctx         context.Context
	pool        *pgxpool.Pool
	svc         *wallet.Service
	connectorID uuid.UUID // lazily created; sessions hang off it
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := dbtest.New(t)
	svc, err := wallet.NewService(wallet.Options{Pool: pool, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	return &env{t: t, ctx: context.Background(), pool: pool, svc: svc}
}

func randomPhone() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("+25078%07d", (uint32(b[0])<<24|uint32(b[1])<<16|uint32(b[2])<<8|uint32(b[3]))%10000000)
}

// customer inserts a customer with a profile and an empty wallet, as the
// first OTP sign-in does.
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

// session inserts a finished charging session for userID (finished so that
// any number can share the one test connector).
func (e *env) session(userID uuid.UUID) uuid.UUID {
	e.t.Helper()
	if e.connectorID == uuid.Nil {
		var orgID, stationID, chargerID uuid.UUID
		require.NoError(e.t, e.pool.QueryRow(e.ctx,
			`INSERT INTO organizations (name, kind) VALUES ('Dove Hotel', 'partner') RETURNING id`).Scan(&orgID))
		require.NoError(e.t, e.pool.QueryRow(e.ctx,
			`INSERT INTO stations (organization_id, name, lat, lng) VALUES ($1, 'Dove', -1.9441, 30.0619) RETURNING id`,
			orgID).Scan(&stationID))
		require.NoError(e.t, e.pool.QueryRow(e.ctx,
			`INSERT INTO chargers (station_id, identity, rated_kw) VALUES ($1, 'SIM-WALLET-1', 7) RETURNING id`,
			stationID).Scan(&chargerID))
		require.NoError(e.t, e.pool.QueryRow(e.ctx,
			`INSERT INTO connectors (charger_id, connector_no, type) VALUES ($1, 1, 'GBT_AC') RETURNING id`,
			chargerID).Scan(&e.connectorID))
	}
	var id uuid.UUID
	require.NoError(e.t, e.pool.QueryRow(e.ctx,
		`INSERT INTO charging_sessions (user_id, connector_id, state, tariff_snapshot)
		 VALUES ($1, $2, 'completed', '{}') RETURNING id`, userID, e.connectorID).Scan(&id))
	return id
}

// tx runs fn in its own transaction.
func (e *env) tx(fn func(pgx.Tx) error) error {
	return db.WithTx(e.ctx, e.pool, fn)
}

func (e *env) deposit(walletID uuid.UUID, amount int64, key string) (wallet.Entry, error) {
	var out wallet.Entry
	err := e.tx(func(tx pgx.Tx) error {
		var err error
		out, err = e.svc.Deposit(e.ctx, tx, walletID, amount, key, wallet.Ref{Note: "test deposit"})
		return err
	})
	return out, err
}

func (e *env) mustDeposit(walletID uuid.UUID, amount int64) wallet.Entry {
	e.t.Helper()
	en, err := e.deposit(walletID, amount, "dep:"+uuid.NewString())
	require.NoError(e.t, err)
	return en
}

func (e *env) deduct(walletID uuid.UUID, amount int64, key string) (wallet.Entry, error) {
	var out wallet.Entry
	err := e.tx(func(tx pgx.Tx) error {
		var err error
		out, err = e.svc.Deduct(e.ctx, tx, walletID, amount, key, wallet.Ref{})
		return err
	})
	return out, err
}

func (e *env) adjust(walletID uuid.UUID, signed int64, key string) (wallet.Entry, error) {
	var out wallet.Entry
	err := e.tx(func(tx pgx.Tx) error {
		var err error
		out, err = e.svc.Adjust(e.ctx, tx, walletID, signed, key, wallet.Ref{Note: "correction"})
		return err
	})
	return out, err
}

func (e *env) refund(walletID uuid.UUID, amount int64, key string) (wallet.Entry, error) {
	var out wallet.Entry
	err := e.tx(func(tx pgx.Tx) error {
		var err error
		out, err = e.svc.Refund(e.ctx, tx, walletID, amount, key, wallet.Ref{})
		return err
	})
	return out, err
}

func (e *env) reverse(entryID int64, key string) (wallet.Entry, error) {
	var out wallet.Entry
	err := e.tx(func(tx pgx.Tx) error {
		var err error
		out, err = e.svc.Reverse(e.ctx, tx, entryID, key)
		return err
	})
	return out, err
}

func (e *env) placeHold(walletID uuid.UUID, amount int64, sessionID uuid.UUID, key string) (wallet.Hold, error) {
	var out wallet.Hold
	err := e.tx(func(tx pgx.Tx) error {
		var err error
		out, err = e.svc.PlaceHold(e.ctx, tx, walletID, amount, sessionID, key)
		return err
	})
	return out, err
}

func (e *env) deductAgainstHold(holdID uuid.UUID, amount int64, key string) (int64, wallet.Entry, error) {
	var (
		taken int64
		out   wallet.Entry
	)
	err := e.tx(func(tx pgx.Tx) error {
		var err error
		taken, out, err = e.svc.DeductAgainstHold(e.ctx, tx, holdID, amount, key)
		return err
	})
	return taken, out, err
}

func (e *env) releaseHold(holdID uuid.UUID) error {
	return e.tx(func(tx pgx.Tx) error { return e.svc.ReleaseHold(e.ctx, tx, holdID) })
}

func (e *env) balance(walletID uuid.UUID) wallet.Balance {
	e.t.Helper()
	b, err := e.svc.Balance(e.ctx, walletID)
	require.NoError(e.t, err)
	return b
}

func (e *env) entryCount(walletID uuid.UUID) int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.pool.QueryRow(e.ctx,
		`SELECT count(*) FROM wallet_ledger_entries WHERE wallet_id = $1`, walletID).Scan(&n))
	return n
}

func (e *env) totalEntries() int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT count(*) FROM wallet_ledger_entries`).Scan(&n))
	return n
}

func (e *env) holdState(holdID uuid.UUID) (consumed int64, released bool) {
	e.t.Helper()
	require.NoError(e.t, e.pool.QueryRow(e.ctx,
		`SELECT consumed, released_at IS NOT NULL FROM wallet_holds WHERE id = $1`, holdID).Scan(&consumed, &released))
	return consumed, released
}
