package geo

import "context"

// earthdistanceNearbySQL uses the cube + earthdistance extensions. earth_box
// is a bounding cube around the point that can use the GiST index
// stations_earth_gist on ll_to_earth(lat, lng) (0002_spatial); it is a
// superset of the circle, so the exact great-circle earth_distance (metres,
// on a sphere of radius earth() = 6378168 m) filters again. ll_to_earth
// takes latitude first.
//
// $1 lat, $2 lng, $3 radius (m), $4 enabled only, $5 limit, $6 offset.
const earthdistanceNearbySQL = `
	SELECT s.id, earth_distance(ll_to_earth($1::float8, $2::float8), ll_to_earth(s.lat, s.lng)) AS distance_m
	FROM stations s
	WHERE earth_box(ll_to_earth($1::float8, $2::float8), $3::float8) @> ll_to_earth(s.lat, s.lng)
	  AND earth_distance(ll_to_earth($1::float8, $2::float8), ll_to_earth(s.lat, s.lng)) <= $3::float8
	  AND (NOT $4::boolean OR s.enabled)
	ORDER BY distance_m, s.id
	LIMIT $5 OFFSET $6`

// earthdistanceRepo is the implementation for databases without PostGIS.
type earthdistanceRepo struct{ q querier }

// NewEarthdistance returns the earthdistance implementation (Detect
// normally chooses).
func NewEarthdistance(q querier) Repo { return &earthdistanceRepo{q: q} }

func (r *earthdistanceRepo) Nearby(ctx context.Context, q NearbyQuery) ([]Hit, error) {
	return nearby(ctx, r.q, earthdistanceNearbySQL, q)
}
