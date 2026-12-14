package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/db/dbtest"
)

var (
	_ db.Querier = (*pgxpool.Pool)(nil)
	_ db.Querier = (pgx.Tx)(nil)
)

func TestOpen_EmptyURL(t *testing.T) {
	_, err := db.Open(context.Background(), "")
	require.Error(t, err)
}

func TestOpen_ErrorDoesNotLeakPassword(t *testing.T) {
	_, err := db.Open(context.Background(), "postgres://someone:s3cret-pw@127.0.0.1:1/nothing?sslmode=disable&connect_timeout=1")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "s3cret-pw")
}

func TestWithTx_CommitsAndRollsBack(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	_, err := pool.Exec(ctx, `CREATE TABLE tx_probe (v int)`)
	require.NoError(t, err)

	require.NoError(t, db.WithTx(ctx, pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO tx_probe VALUES (1)`)
		return err
	}))

	boom := errors.New("boom")
	err = db.WithTx(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO tx_probe VALUES (2)`); err != nil {
			return err
		}
		return boom
	})
	require.ErrorIs(t, err, boom)

	assert.Panics(t, func() {
		_ = db.WithTx(ctx, pool, func(tx pgx.Tx) error {
			_, _ = tx.Exec(ctx, `INSERT INTO tx_probe VALUES (3)`)
			panic("bug")
		})
	})

	var values []int
	rows, err := pool.Query(ctx, `SELECT v FROM tx_probe ORDER BY v`)
	require.NoError(t, err)
	values, err = pgx.CollectRows(rows, pgx.RowTo[int])
	require.NoError(t, err)
	assert.Equal(t, []int{1}, values, "only the committed transaction is visible")
}

func TestIsCheckViolation(t *testing.T) {
	pool := dbtest.New(t)
	_, err := pool.Exec(context.Background(), `INSERT INTO organizations (name, kind) VALUES ('X', 'neither')`)
	c, ok := db.IsCheckViolation(err)
	assert.True(t, ok)
	assert.Equal(t, "organizations_kind_valid", c)
	_, ok = db.IsCheckViolation(errors.New("other"))
	assert.False(t, ok)
}
