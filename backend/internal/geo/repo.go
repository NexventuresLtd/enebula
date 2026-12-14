// Package geo finds stations near a point. Two implementations share one
// interface: PostGIS (production image, stations.geog with a GiST index) and
// cube + earthdistance (the private dev cluster, a GiST index on
// ll_to_earth(lat, lng)). Detect picks the one the connected database
// supports; migration 0002_spatial created the matching column and index.
//
// Distances are metres and radii kilometres, as float64: geographic values,
// not money or energy.
package geo

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog/log"

	"github.com/enebula/charge/internal/db"
)

// Bounds every query is held to, whatever the caller allows.
const (
	MaxRadiusKm = 20_000.0 // about half the Earth's circumference
	MaxLimit    = 1000
)

// ErrInvalidQuery is a query outside the bounds (coordinates out of range,
// NaN or Inf, radius not positive, limit or offset out of range).
var ErrInvalidQuery = errors.New("geo: invalid nearby query")

// NearbyQuery asks for the stations within RadiusKm of (Lat, Lng), nearest
// first, paged by Limit and Offset.
type NearbyQuery struct {
	Lat, Lng, RadiusKm float64
	Limit, Offset      int

	// EnabledOnly restricts the search to enabled stations (public
	// discovery passes true; the organization check is the caller's).
	EnabledOnly bool
}

// Hit is one station and its distance from the query point in metres.
type Hit struct {
	StationID uuid.UUID
	DistanceM float64
}

// Repo finds stations near a point.
type Repo interface {
	Nearby(ctx context.Context, q NearbyQuery) ([]Hit, error)
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func (q NearbyQuery) validate() error {
	switch {
	case !finite(q.Lat) || q.Lat < -90 || q.Lat > 90,
		!finite(q.Lng) || q.Lng < -180 || q.Lng > 180,
		!finite(q.RadiusKm) || q.RadiusKm <= 0 || q.RadiusKm > MaxRadiusKm,
		q.Limit < 1 || q.Limit > MaxLimit,
		q.Offset < 0:
		return fmt.Errorf("%w: %+v", ErrInvalidQuery, q)
	}
	return nil
}

// querier is what the repos need (db.Querier: a pool or a transaction).
type querier = db.Querier

// nearby runs one of the two nearby statements. Both take the same
// parameters: $1 lat, $2 lng, $3 radius in metres, $4 enabled only,
// $5 limit, $6 offset.
func nearby(ctx context.Context, q querier, sql string, nq NearbyQuery) ([]Hit, error) {
	if err := nq.validate(); err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, sql, nq.Lat, nq.Lng, nq.RadiusKm*1000, nq.EnabledOnly, nq.Limit, nq.Offset)
	if err != nil {
		return nil, fmt.Errorf("geo: nearby: %w", err)
	}
	hits, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Hit, error) {
		var h Hit
		err := r.Scan(&h.StationID, &h.DistanceM)
		return h, err
	})
	if err != nil {
		return nil, fmt.Errorf("geo: nearby: %w", err)
	}
	return hits, nil
}

// spatialCheck reports whether the PostGIS branch is usable.
type spatialCheck func(ctx context.Context, q querier) (bool, error)

// postgisReady: the postgis extension is installed in this database (not
// merely available: only a superuser can create it, so the app never
// assumes it) and migration 0002 added stations.geog.
func postgisReady(ctx context.Context, q querier) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT
		EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'postgis')
		AND EXISTS (SELECT 1 FROM pg_attribute
			WHERE attrelid = to_regclass('stations') AND attname = 'geog' AND NOT attisdropped)`).Scan(&ok)
	return ok, err
}

// Detect returns the PostGIS repo when PostGIS is installed in the connected
// database (with stations.geog), else the earthdistance repo. If the check
// itself fails (database unreachable at boot), the choice is made on the
// first Nearby call instead of guessing.
func Detect(ctx context.Context, pool *pgxpool.Pool) Repo {
	return detect(ctx, pool, postgisReady)
}

func detect(ctx context.Context, q querier, check spatialCheck) Repo {
	ok, err := check(ctx, q)
	if err != nil {
		log.Warn().Err(err).Msg("geo: cannot tell whether PostGIS is installed yet; deciding on first use")
		return &lazyRepo{q: q, check: check}
	}
	return choose(ok, q)
}

func choose(postgis bool, q querier) Repo {
	if postgis {
		log.Info().Str("geo", "postgis").Msg("geo: using PostGIS")
		return &postgisRepo{q: q}
	}
	log.Info().Str("geo", "earthdistance").Msg("geo: using earthdistance")
	return &earthdistanceRepo{q: q}
}

// lazyRepo makes the PostGIS/earthdistance choice on first use, retrying
// the check until it succeeds.
type lazyRepo struct {
	q     querier
	check spatialCheck

	mu   sync.Mutex
	repo Repo
}

func (l *lazyRepo) resolve(ctx context.Context) (Repo, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.repo != nil {
		return l.repo, nil
	}
	ok, err := l.check(ctx, l.q)
	if err != nil {
		return nil, fmt.Errorf("geo: detecting PostGIS: %w", err)
	}
	l.repo = choose(ok, l.q)
	return l.repo, nil
}

func (l *lazyRepo) Nearby(ctx context.Context, q NearbyQuery) ([]Hit, error) {
	r, err := l.resolve(ctx)
	if err != nil {
		return nil, err
	}
	return r.Nearby(ctx, q)
}
