package tariff_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/internal/tariff"
)

// t0 is the fixed "now" of the tests.
var t0 = time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)

type env struct {
	t     *testing.T
	ctx   context.Context
	pool  *pgxpool.Pool
	clock *clock.Fake
	svc   *tariff.Service
	seq   int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := dbtest.New(t)
	clk := clock.NewFake(t0)
	svc, err := tariff.NewService(tariff.Options{Pool: pool, Clock: clk})
	require.NoError(t, err)
	return &env{t: t, ctx: context.Background(), pool: pool, clock: clk, svc: svc}
}

// network is one organization with one station, charger and connector.
type network struct {
	orgID, stationID, chargerID, connectorID uuid.UUID
}

func (e *env) network() network {
	e.t.Helper()
	e.seq++
	var n network
	require.NoError(e.t, e.pool.QueryRow(e.ctx,
		`INSERT INTO organizations (name, kind) VALUES ($1, 'partner') RETURNING id`,
		fmt.Sprintf("Org %d", e.seq)).Scan(&n.orgID))
	require.NoError(e.t, e.pool.QueryRow(e.ctx,
		`INSERT INTO stations (organization_id, name, lat, lng) VALUES ($1, 'S', -1.9441, 30.0619) RETURNING id`,
		n.orgID).Scan(&n.stationID))
	require.NoError(e.t, e.pool.QueryRow(e.ctx,
		`INSERT INTO chargers (station_id, identity, rated_kw) VALUES ($1, $2, 7) RETURNING id`,
		n.stationID, fmt.Sprintf("CH-%d", e.seq)).Scan(&n.chargerID))
	require.NoError(e.t, e.pool.QueryRow(e.ctx,
		`INSERT INTO connectors (charger_id, connector_no, type) VALUES ($1, 1, 'GBT_AC') RETURNING id`,
		n.chargerID).Scan(&n.connectorID))
	return n
}

// tariffFor creates a tariff for one target and returns its id.
func (e *env) tariffFor(scope tariff.Scope, target uuid.UUID) uuid.UUID {
	e.t.Helper()
	tf, err := e.svc.CreateTariff(e.ctx, tariff.TariffInput{Name: string(scope), Scope: scope, TargetID: target})
	require.NoError(e.t, err)
	return tf.ID
}

// version adds a version valid from `from` (to optional), created with the
// clock at `from` so it is never "in the past".
func (e *env) version(tariffID uuid.UUID, sell int64, from time.Time, to *time.Time) tariff.Version {
	e.t.Helper()
	e.clock.Set(from)
	defer e.clock.Set(t0)
	v, err := e.svc.AddVersion(e.ctx, tariffID, tariff.VersionInput{
		SellPerKWh: sell, VATBps: 1800, MaxSessionMinutes: 240, MaxSessionWh: 60000,
		ValidFrom: &from, ValidTo: to,
	})
	require.NoError(e.t, err)
	return v
}

func ptr[T any](v T) *T { return &v }
