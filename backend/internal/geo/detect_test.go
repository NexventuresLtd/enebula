package geo

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nopQuerier satisfies db.Querier; the branch tests never reach the database.
type nopQuerier struct{}

func (nopQuerier) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("unused")
}
func (nopQuerier) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("unused")
}
func (nopQuerier) QueryRow(context.Context, string, ...any) pgx.Row { return nil }

func TestChoose(t *testing.T) {
	ctx := context.Background()
	installed := func(ok bool, err error) spatialCheck {
		return func(context.Context, querier) (bool, error) { return ok, err }
	}

	r := detect(ctx, nopQuerier{}, installed(true, nil))
	assert.IsType(t, &postgisRepo{}, r, "postgis installed (with stations.geog): PostGIS")

	r = detect(ctx, nopQuerier{}, installed(false, nil))
	assert.IsType(t, &earthdistanceRepo{}, r, "no postgis: earthdistance")

	// Detection fails (database briefly unreachable): decide on first use.
	calls := 0
	check := func(context.Context, querier) (bool, error) {
		calls++
		if calls == 1 {
			return false, errors.New("connection refused")
		}
		return true, nil
	}
	r = detect(ctx, nopQuerier{}, check)
	lz, ok := r.(*lazyRepo)
	require.True(t, ok, "an undecided repo, not a guess")
	got, err := lz.resolve(ctx)
	require.NoError(t, err)
	assert.IsType(t, &postgisRepo{}, got)
	_, err = lz.resolve(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, calls, "decided once, then cached")
}

// The PostGIS query cannot run on the dev machine; its text is checked here.
func TestPostGISSQL(t *testing.T) {
	sql := strings.Join(strings.Fields(postgisNearbySQL), " ")
	assert.Contains(t, sql, "ST_SetSRID(ST_MakePoint($2::float8, $1::float8), 4326)::geography",
		"longitude ($2) first, latitude ($1) second")
	assert.Contains(t, sql, "ST_DWithin(s.geog, p.pt, $3::float8)", "metres on the geography, uses the GiST index")
	assert.Contains(t, sql, "ST_Distance(s.geog, p.pt)")
	assert.Regexp(t, regexp.MustCompile(`ORDER BY distance_m, s\.id`), sql)
	assert.Contains(t, sql, "LIMIT $5 OFFSET $6")
	assert.NotContains(t, sql, "ST_MakePoint($1", "latitude must never be the x coordinate")
}

func TestEarthdistanceSQL(t *testing.T) {
	sql := strings.Join(strings.Fields(earthdistanceNearbySQL), " ")
	assert.Contains(t, sql, "earth_box(ll_to_earth($1::float8, $2::float8), $3::float8) @> ll_to_earth(s.lat, s.lng)",
		"the indexed expression, latitude first as ll_to_earth expects")
	assert.Contains(t, sql, "earth_distance(ll_to_earth($1::float8, $2::float8), ll_to_earth(s.lat, s.lng))")
}
