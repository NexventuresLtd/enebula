package geo_test

import (
	"context"
	"math"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/internal/geo"
	"github.com/enebula/charge/internal/stations"
)

// world is a database with stations created through the stations service.
type world struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	svc  *stations.Service
	org  uuid.UUID
}

func newWorld(t *testing.T) *world {
	t.Helper()
	pool := dbtest.New(t)
	svc, err := stations.NewService(stations.Options{Pool: pool, Clock: clock.Real, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	ctx := context.Background()
	org, err := svc.CreateOrganization(ctx, stations.OrganizationInput{Name: "Geo Org", Kind: "operator", City: "Kigali"}, nil)
	require.NoError(t, err)
	return &world{t: t, ctx: ctx, pool: pool, svc: svc, org: org.ID}
}

func (w *world) station(name string, lat, lng float64) uuid.UUID {
	w.t.Helper()
	st, err := w.svc.CreateStation(w.ctx, stations.ScopeAll(), stations.StationInput{
		OrganizationID: w.org, Name: name, Lat: &lat, Lng: &lng,
	})
	require.NoError(w.t, err)
	return st.ID
}

func hitIDs(hits []geo.Hit) []uuid.UUID {
	out := make([]uuid.UUID, len(hits))
	for i, h := range hits {
		out[i] = h.StationID
	}
	return out
}

// repos returns the implementations that can run against this database:
// earthdistance always (dev), PostGIS only where the extension is installed.
func repos(t *testing.T, w *world) map[string]geo.Repo {
	return map[string]geo.Repo{"earthdistance": geo.NewEarthdistance(w.pool)}
}

func TestNearby_OrdersByDistance(t *testing.T) {
	w := newWorld(t)
	// Kigali city centre, then stations progressively further east.
	far := w.station("Far", -1.9441, 30.2619)   // ~22 km
	near := w.station("Near", -1.9441, 30.0719) // ~1.1 km
	mid := w.station("Mid", -1.9441, 30.1619)   // ~11 km
	for name, r := range repos(t, w) {
		t.Run(name, func(t *testing.T) {
			hits, err := r.Nearby(w.ctx, geo.NearbyQuery{Lat: -1.9441, Lng: 30.0619, RadiusKm: 50, Limit: 10})
			require.NoError(t, err)
			assert.Equal(t, []uuid.UUID{near, mid, far}, hitIDs(hits))
			for i := 1; i < len(hits); i++ {
				assert.LessOrEqual(t, hits[i-1].DistanceM, hits[i].DistanceM)
			}
			assert.InDelta(t, 1112, hits[0].DistanceM, 15)

			page, err := r.Nearby(w.ctx, geo.NearbyQuery{Lat: -1.9441, Lng: 30.0619, RadiusKm: 50, Limit: 1, Offset: 1})
			require.NoError(t, err)
			assert.Equal(t, []uuid.UUID{mid}, hitIDs(page))
		})
	}
}

func TestNearby_RadiusFilter(t *testing.T) {
	w := newWorld(t)
	inside := w.station("Inside", -1.9441, 30.0619+0.08)     // ~8.9 km
	_ = w.station("Outside", -1.9441, 30.0619+0.10)          // ~11.1 km
	_ = w.station("Other side", 1.9441, -30.0619)            // another continent
	disabled := w.station("Disabled", -1.9441, 30.0619+0.01) // ~1.1 km
	off := false
	_, err := w.svc.UpdateStation(w.ctx, stations.ScopeAll(), disabled, stations.StationPatch{Enabled: &off})
	require.NoError(t, err)
	for name, r := range repos(t, w) {
		t.Run(name, func(t *testing.T) {
			hits, err := r.Nearby(w.ctx, geo.NearbyQuery{Lat: -1.9441, Lng: 30.0619, RadiusKm: 10, Limit: 10})
			require.NoError(t, err)
			assert.Equal(t, []uuid.UUID{disabled, inside}, hitIDs(hits), "radius only; every station")

			hits, err = r.Nearby(w.ctx, geo.NearbyQuery{Lat: -1.9441, Lng: 30.0619, RadiusKm: 10, Limit: 10, EnabledOnly: true})
			require.NoError(t, err)
			assert.Equal(t, []uuid.UUID{inside}, hitIDs(hits), "EnabledOnly drops the disabled station")
			for _, h := range hits {
				assert.LessOrEqual(t, h.DistanceM, 10_000.0)
			}
		})
	}
}

func TestDistance_OneDegreeAtEquator(t *testing.T) {
	w := newWorld(t)
	_ = w.station("Origin", 0, 0)
	east := w.station("One degree east", 0, 1)
	for name, r := range repos(t, w) {
		t.Run(name, func(t *testing.T) {
			hits, err := r.Nearby(w.ctx, geo.NearbyQuery{Lat: 0, Lng: 0, RadiusKm: 200, Limit: 10})
			require.NoError(t, err)
			require.Len(t, hits, 2)
			assert.Equal(t, east, hits[1].StationID)
			const want = 111_190.0 // metres, mean-radius sphere
			assert.InDelta(t, want, hits[1].DistanceM, want*0.005, "got %.0f m", hits[1].DistanceM)
			assert.InDelta(t, 0, hits[0].DistanceM, 0.5)
		})
	}
}

func TestNearby_RefusesInvalidQueries(t *testing.T) {
	w := newWorld(t)
	r := geo.NewEarthdistance(w.pool)
	for name, q := range map[string]geo.NearbyQuery{
		"lat 91":      {Lat: 91, Lng: 0, RadiusKm: 1, Limit: 1},
		"lng -181":    {Lat: 0, Lng: -181, RadiusKm: 1, Limit: 1},
		"NaN":         {Lat: math.NaN(), Lng: 0, RadiusKm: 1, Limit: 1},
		"Inf radius":  {Lat: 0, Lng: 0, RadiusKm: math.Inf(1), Limit: 1},
		"zero radius": {Lat: 0, Lng: 0, RadiusKm: 0, Limit: 1},
		"zero limit":  {Lat: 0, Lng: 0, RadiusKm: 1, Limit: 0},
		"huge limit":  {Lat: 0, Lng: 0, RadiusKm: 1, Limit: geo.MaxLimit + 1},
		"neg offset":  {Lat: 0, Lng: 0, RadiusKm: 1, Limit: 1, Offset: -1},
		"huge radius": {Lat: 0, Lng: 0, RadiusKm: geo.MaxRadiusKm + 1, Limit: 1},
	} {
		_, err := r.Nearby(w.ctx, q)
		assert.ErrorIs(t, err, geo.ErrInvalidQuery, name)
	}
}

// TestPostGIS_Nearby runs the PostGIS implementation where the extension is
// installed. The development cluster has no PostGIS, so here it is skipped
// visibly (not passed): its SQL is covered by TestPostGISSQL and its
// selection by TestChoose.
func TestPostGIS_Nearby(t *testing.T) {
	w := newWorld(t)
	var installed bool
	require.NoError(t, w.pool.QueryRow(w.ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'postgis')`).Scan(&installed))
	if !installed {
		t.Skip("postgis not installed")
	}
	near := w.station("Near", -1.9441, 30.0719)
	far := w.station("Far", -1.9441, 30.2619)
	_ = w.station("Outside", -1.9441, 31.0)
	east := w.station("Equator east", 0, 1)
	_ = east
	r := geo.Detect(w.ctx, w.pool)
	hits, err := r.Nearby(w.ctx, geo.NearbyQuery{Lat: -1.9441, Lng: 30.0619, RadiusKm: 50, Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{near, far}, hitIDs(hits))
}
