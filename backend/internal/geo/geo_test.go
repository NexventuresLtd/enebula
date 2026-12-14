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

// installed reports what the test database offers: the earthdistance
// functions (cube + earthdistance) and the postgis extension.
func installed(t *testing.T, w *world) (earthdistance, postgis bool) {
	t.Helper()
	require.NoError(t, w.pool.QueryRow(w.ctx, `SELECT
		to_regproc('ll_to_earth') IS NOT NULL,
		EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'postgis')`).Scan(&earthdistance, &postgis))
	return earthdistance, postgis
}

// repos returns every implementation this database can run: earthdistance
// when ll_to_earth exists (dev cluster), PostGIS when the extension is
// installed (production image). Neither is a broken test environment.
func repos(t *testing.T, w *world) map[string]geo.Repo {
	t.Helper()
	ed, pg := installed(t, w)
	out := map[string]geo.Repo{}
	if ed {
		out["earthdistance"] = geo.NewEarthdistance(w.pool)
	}
	if pg {
		out["postgis"] = geo.NewPostGIS(w.pool)
	}
	if len(out) == 0 {
		t.Fatal("geo: the test database has neither earthdistance (ll_to_earth) nor postgis; migration 0002 did not run correctly")
	}
	return out
}

// eachRepo runs check against every available implementation, each on a
// fresh database whose fixtures setup creates.
func eachRepo(t *testing.T, setup func(*world) func(*testing.T, geo.Repo)) {
	t.Helper()
	probe := newWorld(t)
	for name := range repos(t, probe) {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			check := setup(w)
			check(t, repos(t, w)[name])
		})
	}
}

// Kigali city centre.
const kgLat, kgLng = -1.9441, 30.0619

// oneDegreeAtEquator is 1 degree of longitude at the equator in metres:
// 111.32 km on the WGS 84 spheroid (PostGIS) and on earthdistance's sphere
// of radius 6378168 m; asserted within 0.5 %.
const oneDegreeAtEquator = 111_320.0

func orderingCase(w *world) func(*testing.T, geo.Repo) {
	far := w.station("Far", kgLat, kgLng+0.2)    // ~22 km
	near := w.station("Near", kgLat, kgLng+0.01) // ~1.1 km
	mid := w.station("Mid", kgLat, kgLng+0.1)    // ~11 km
	return func(t *testing.T, r geo.Repo) {
		hits, err := r.Nearby(w.ctx, geo.NearbyQuery{Lat: kgLat, Lng: kgLng, RadiusKm: 50, Limit: 10})
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{near, mid, far}, hitIDs(hits))
		for i := 1; i < len(hits); i++ {
			assert.LessOrEqual(t, hits[i-1].DistanceM, hits[i].DistanceM)
		}
		require.Len(t, hits, 3)
		assert.InDelta(t, 1112, hits[0].DistanceM, 15)
		assert.InDelta(t, 11_125, hits[1].DistanceM, 11_125*0.005)
		assert.InDelta(t, 22_250, hits[2].DistanceM, 22_250*0.005)

		page, err := r.Nearby(w.ctx, geo.NearbyQuery{Lat: kgLat, Lng: kgLng, RadiusKm: 50, Limit: 1, Offset: 1})
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{mid}, hitIDs(page))
	}
}

func radiusCase(w *world) func(*testing.T, geo.Repo) {
	inside := w.station("Inside", kgLat, kgLng+0.08)     // ~8.9 km
	_ = w.station("Outside", kgLat, kgLng+0.10)          // ~11.1 km
	_ = w.station("Other side", -kgLat, -kgLng)          // another continent
	disabled := w.station("Disabled", kgLat, kgLng+0.01) // ~1.1 km
	off := false
	_, err := w.svc.UpdateStation(w.ctx, stations.ScopeAll(), disabled, stations.StationPatch{Enabled: &off})
	require.NoError(w.t, err)
	return func(t *testing.T, r geo.Repo) {
		hits, err := r.Nearby(w.ctx, geo.NearbyQuery{Lat: kgLat, Lng: kgLng, RadiusKm: 10, Limit: 10})
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{disabled, inside}, hitIDs(hits), "radius only; every station")

		hits, err = r.Nearby(w.ctx, geo.NearbyQuery{Lat: kgLat, Lng: kgLng, RadiusKm: 10, Limit: 10, EnabledOnly: true})
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{inside}, hitIDs(hits), "EnabledOnly drops the disabled station")
		for _, h := range hits {
			assert.LessOrEqual(t, h.DistanceM, 10_000.0)
		}
	}
}

func equatorCase(w *world) func(*testing.T, geo.Repo) {
	_ = w.station("Origin", 0, 0)
	east := w.station("One degree east", 0, 1)
	return func(t *testing.T, r geo.Repo) {
		hits, err := r.Nearby(w.ctx, geo.NearbyQuery{Lat: 0, Lng: 0, RadiusKm: 200, Limit: 10})
		require.NoError(t, err)
		require.Len(t, hits, 2)
		assert.Equal(t, east, hits[1].StationID)
		assert.InDelta(t, oneDegreeAtEquator, hits[1].DistanceM, oneDegreeAtEquator*0.005, "got %.0f m", hits[1].DistanceM)
		assert.InDelta(t, 0, hits[0].DistanceM, 0.5)
	}
}

func TestNearby_OrdersByDistance(t *testing.T)     { eachRepo(t, orderingCase) }
func TestNearby_RadiusFilter(t *testing.T)         { eachRepo(t, radiusCase) }
func TestDistance_OneDegreeAtEquator(t *testing.T) { eachRepo(t, equatorCase) }

func TestNearby_RefusesInvalidQueries(t *testing.T) {
	w := newWorld(t)
	for name, r := range repos(t, w) {
		t.Run(name, func(t *testing.T) {
			for what, q := range map[string]geo.NearbyQuery{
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
				assert.ErrorIs(t, err, geo.ErrInvalidQuery, what)
			}
		})
	}
}

// TestPostGIS_Nearby runs every geo case against the PostGIS implementation
// chosen by Detect where the extension is installed. The development
// cluster has no PostGIS, so here it is skipped visibly (not passed); its
// SQL text is covered by TestPostGISSQL and its selection by TestChoose.
func TestPostGIS_Nearby(t *testing.T) {
	probe := newWorld(t)
	if _, pg := installed(t, probe); !pg {
		t.Skip("postgis not installed")
	}
	for name, setup := range map[string]func(*world) func(*testing.T, geo.Repo){
		"ordering and distances": orderingCase, "radius and EnabledOnly": radiusCase, "one degree at the equator": equatorCase,
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			check := setup(w)
			check(t, geo.Detect(w.ctx, w.pool)) // production selection: must be PostGIS here
		})
	}
}
