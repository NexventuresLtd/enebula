package geo

import "context"

// postgisNearbySQL uses the generated stations.geog column (geography,
// SRID 4326, from 0002_spatial) and its GiST index stations_geog_gist.
// ST_MakePoint takes x = longitude first, then y = latitude. On geography,
// ST_DWithin and ST_Distance work in metres on the spheroid.
//
// $1 lat, $2 lng, $3 radius (m), $4 enabled only, $5 limit, $6 offset.
const postgisNearbySQL = `
	SELECT s.id, ST_Distance(s.geog, p.pt) AS distance_m
	FROM stations s,
	     (SELECT ST_SetSRID(ST_MakePoint($2::float8, $1::float8), 4326)::geography AS pt) p
	WHERE ST_DWithin(s.geog, p.pt, $3::float8)
	  AND (NOT $4::boolean OR s.enabled)
	ORDER BY distance_m, s.id
	LIMIT $5 OFFSET $6`

// postgisRepo is the production implementation. It cannot run on the dev
// machine (no PostGIS); TestPostGIS_Nearby exercises it where it is installed.
type postgisRepo struct{ q querier }

// NewPostGIS returns the PostGIS implementation (Detect normally chooses).
func NewPostGIS(q querier) Repo { return &postgisRepo{q: q} }

func (r *postgisRepo) Nearby(ctx context.Context, q NearbyQuery) ([]Hit, error) {
	return nearby(ctx, r.q, postgisNearbySQL, q)
}
