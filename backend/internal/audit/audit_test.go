package audit_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/audit"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/db/dbtest"
)

type row struct {
	actor  *uuid.UUID
	role   *string
	action string
	target string
	detail []byte
}

func lastRow(t *testing.T, q db.Querier) row {
	t.Helper()
	var r row
	require.NoError(t, q.QueryRow(context.Background(), `SELECT actor_id, actor_role, action, target, detail
		FROM audit_logs ORDER BY id DESC LIMIT 1`).Scan(&r.actor, &r.role, &r.action, &r.target, &r.detail))
	return r
}

func TestWrite(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	var actor uuid.UUID
	require.NoError(t, pool.QueryRow(ctx,
		`INSERT INTO users (email, role) VALUES ('ops@example.test', 'operations_manager') RETURNING id`).Scan(&actor))

	type detail struct {
		Kind   string    `json:"kind"`
		Target uuid.UUID `json:"target_id"`
		Count  int       `json:"count"`
	}
	in := detail{Kind: "station", Target: uuid.New(), Count: 2}
	require.NoError(t, db.WithTx(ctx, pool, func(tx pgx.Tx) error {
		return audit.Write(ctx, tx, actor, "qr.issue", "station:"+in.Target.String(), in)
	}))

	r := lastRow(t, pool)
	require.NotNil(t, r.actor)
	assert.Equal(t, actor, *r.actor)
	require.NotNil(t, r.role)
	assert.Equal(t, "operations_manager", *r.role, "the actor's role at the time is recorded")
	assert.Equal(t, "qr.issue", r.action)
	assert.Equal(t, "station:"+in.Target.String(), r.target)
	var out detail
	require.NoError(t, json.Unmarshal(r.detail, &out))
	assert.Equal(t, in, out, "detail round-trips through jsonb")
}

func TestWrite_SystemActorAndEmptyDetail(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	require.NoError(t, db.WithTx(ctx, pool, func(tx pgx.Tx) error { return audit.Write(ctx, tx, uuid.Nil, "system.reconcile", "payments", nil) }))
	r := lastRow(t, pool)
	assert.Nil(t, r.actor, "uuid.Nil is the system: actor_id NULL")
	assert.Nil(t, r.role)
	assert.JSONEq(t, `{}`, string(r.detail))
}

func TestWrite_InCallerTransaction(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	err := db.WithTx(ctx, pool, func(tx pgx.Tx) error {
		require.NoError(t, audit.Write(ctx, tx, uuid.Nil, "x.y", "t", map[string]int{"n": 1}))
		return assert.AnError // roll back
	})
	require.ErrorIs(t, err, assert.AnError)
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs`).Scan(&n))
	assert.Zero(t, n, "rolled back with the action it records")
}

func TestWrite_Refuses(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	assert.Error(t, db.WithTx(ctx, pool, func(tx pgx.Tx) error { return audit.Write(ctx, tx, uuid.Nil, "", "t", nil) }), "action required")
	assert.Error(t, db.WithTx(ctx, pool, func(tx pgx.Tx) error { return audit.Write(ctx, tx, uuid.Nil, "a", "", nil) }), "target required")
	assert.Error(t, db.WithTx(ctx, pool, func(tx pgx.Tx) error { return audit.Write(ctx, tx, uuid.Nil, "a", "t", func() {}) }), "detail must marshal")
}
