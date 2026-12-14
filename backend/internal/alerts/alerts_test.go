package alerts_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/alerts"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/db/dbtest"
)

func TestRaise_WritesStaffAlert(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	require.NoError(t, alerts.Raise(ctx, pool, "amount_mismatch", "payment:abc", "requested 5000, reported 4000"))

	var kind, code, severity, message, subject string
	var userID *string
	require.NoError(t, pool.QueryRow(ctx, `SELECT kind, code, severity, message, data->>'subject_id', user_id::text
		FROM notifications`).Scan(&kind, &code, &severity, &message, &subject, &userID))
	assert.Equal(t, "alert", kind)
	assert.Equal(t, "amount_mismatch", code)
	assert.Equal(t, "warning", severity)
	assert.Equal(t, "requested 5000, reported 4000", message)
	assert.Equal(t, "payment:abc", subject)
	assert.Nil(t, userID, "an alert is for staff: no recipient user")
}

func TestRaise_SameKindAndSubjectOnce(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	for range 3 {
		require.NoError(t, alerts.Raise(ctx, pool, "amount_mismatch", "payment:abc", "x"))
	}
	require.NoError(t, alerts.Raise(ctx, pool, "amount_mismatch", "payment:def", "x"))
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM notifications`).Scan(&n))
	assert.Equal(t, 2, n, "one open alert per kind and subject")
}

func TestRaise_RedactsPhoneNumbers(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	require.NoError(t, alerts.Raise(ctx, pool, "k", "s", "payer +250788123456 / 0788123456 / 250788123456 paid 5000"))
	var message string
	require.NoError(t, pool.QueryRow(ctx, `SELECT message FROM notifications`).Scan(&message))
	assert.NotContains(t, message, "788123456")
	assert.Contains(t, message, "5000", "amounts are kept")
}

func TestRaise_InCallerTransactionAndValidation(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	err := db.WithTx(ctx, pool, func(tx pgx.Tx) error {
		require.NoError(t, alerts.Raise(ctx, tx, "k", "s", "d"))
		return assert.AnError
	})
	require.ErrorIs(t, err, assert.AnError)
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM notifications`).Scan(&n))
	assert.Zero(t, n, "rolled back with the caller")
	require.Error(t, alerts.Raise(ctx, pool, "", "s", "d"), "kind is required")
}
