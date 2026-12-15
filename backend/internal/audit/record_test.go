package audit_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/audit"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/db/dbtest"
)

// Record writes for the actor carried by the context, and nothing for a
// context without one (the seed, internal callers).
func TestRecord_ActorFromContext(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	var actor uuid.UUID
	require.NoError(t, pool.QueryRow(ctx,
		`INSERT INTO users (email, role) VALUES ('net@example.test', 'operations_manager') RETURNING id`).Scan(&actor))

	_, ok := audit.ActorFrom(ctx)
	assert.False(t, ok)
	require.NoError(t, db.WithTx(ctx, pool, func(tx pgx.Tx) error { return audit.Record(ctx, tx, "station.update", "station:x", nil) }))
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs`).Scan(&n))
	assert.Zero(t, n, "no actor, no row")

	actx := audit.WithActor(ctx, actor)
	got, ok := audit.ActorFrom(actx)
	require.True(t, ok)
	assert.Equal(t, actor, got)
	require.NoError(t, db.WithTx(ctx, pool, func(tx pgx.Tx) error {
		return audit.Record(actx, tx, "station.update", "station:x", map[string]any{"fields": []string{"name"}})
	}))
	r := lastRow(t, pool)
	require.NotNil(t, r.actor)
	assert.Equal(t, actor, *r.actor)
	assert.Equal(t, "operations_manager", *r.role)
	assert.Equal(t, "station.update", r.action)

	_, ok = audit.ActorFrom(audit.WithActor(ctx, uuid.Nil))
	assert.False(t, ok, "the nil id is not an actor")
}
