// Package stations holds the charging network: organizations (operators and
// partner hotels), stations, chargers with their OCPP credentials, and
// connectors. Every query goes through a Scope so partner and station roles
// only ever see their own organization.
package stations

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/audit"
	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/db"
)

// DefaultBcryptCost is the cost of OCPP password hashes unless
// Options.BcryptCost says otherwise.
const DefaultBcryptCost = 12

// Field limits.
const (
	maxNameLen      = 120
	maxTextLen      = 1000
	maxAmenities    = 30
	maxAmenityLen   = 60
	maxRatedKW      = 99999.99 // numeric(7, 2)
	minKW           = 0.01     // the smallest positive numeric(7, 2)
	maxConnectorNo  = 99
	maxConnectorsAt = 16 // per registration request
)

// Options configure the service.
type Options struct {
	Pool  *pgxpool.Pool
	Clock clock.Clock // defaults to clock.Real

	// BcryptCost is the OCPP password hash cost. Zero means
	// DefaultBcryptCost (12); tests lower it for speed.
	BcryptCost int
}

// Service manages the network.
type Service struct {
	pool  *pgxpool.Pool
	clock clock.Clock
	cost  int
	dummy []byte // compared against for unknown charger identities

	// onRotated is called after a successful credential rotation (R81).
	onRotated atomic.Pointer[func(ctx context.Context, chargerID uuid.UUID)]
}

// SetOnCredentialsRotated registers fn, called after every successful
// RotateCredentials with the charger's id (cmd/api wires it to the OCPP
// gateway's Disconnect, so a live connection authenticated with the old
// password is dropped). nil clears it. Safe to call at any time.
func (s *Service) SetOnCredentialsRotated(fn func(ctx context.Context, chargerID uuid.UUID)) {
	if fn == nil {
		s.onRotated.Store(nil)
		return
	}
	s.onRotated.Store(&fn)
}

// NewService builds the service.
func NewService(o Options) (*Service, error) {
	if o.Pool == nil {
		return nil, errors.New("stations: a database pool is required")
	}
	if o.BcryptCost != 0 && (o.BcryptCost < bcrypt.MinCost || o.BcryptCost > bcrypt.MaxCost) {
		return nil, fmt.Errorf("stations: BcryptCost must be between %d and %d", bcrypt.MinCost, bcrypt.MaxCost)
	}
	cost := o.BcryptCost
	if cost == 0 {
		cost = DefaultBcryptCost
	}
	dummy, err := bcrypt.GenerateFromPassword([]byte("enebula-charger-timing-equaliser"), cost)
	if err != nil {
		return nil, fmt.Errorf("stations: dummy hash: %w", err)
	}
	c := o.Clock
	if c == nil {
		c = clock.Real
	}
	return &Service{pool: o.Pool, clock: c, cost: cost, dummy: dummy}, nil
}

// audited runs fn in a transaction and records action on the target fn
// returns, for the actor carried by ctx (audit.Record), in the same
// transaction: the change and its audit row commit or roll back together.
func (s *Service) audited(ctx context.Context, action string, fn func(tx pgx.Tx) (target string, detail any, err error)) error {
	return db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		target, detail, err := fn(tx)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, action, target, detail)
	})
}

// patched lists the names of the fields a patch sets.
func patched(fields map[string]bool) []string {
	out := []string{}
	for _, name := range []string{"name", "address", "description", "lat", "lng", "opening_hours", "amenities",
		"city", "protocol", "is_simulated", "rated_kw", "type", "max_power_kw", "enabled"} {
		if fields[name] {
			out = append(out, name)
		}
	}
	return out
}

func cleanName(field, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || utf8.RuneCountInString(s) > maxNameLen {
		return "", invalid(field, "must be 1 to %d characters", maxNameLen)
	}
	return s, nil
}

func cleanText(field, s string) (string, error) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxTextLen {
		return "", invalid(field, "must be at most %d characters", maxTextLen)
	}
	return s, nil
}

func checkCoordinate(field string, v *float64, limit float64) error {
	switch {
	case v == nil:
		return invalid(field, "is required")
	case math.IsNaN(*v) || math.IsInf(*v, 0) || *v < -limit || *v > limit:
		return invalid(field, "must be a number from %v to %v", -limit, limit)
	}
	return nil
}

// cleanAmenities trims, refuses blanks and drops duplicates (keeping order).
func cleanAmenities(in []string) ([]string, error) {
	if len(in) > maxAmenities {
		return nil, invalid("amenities", "can list at most %d items", maxAmenities)
	}
	out := []string{}
	seen := map[string]bool{}
	for _, a := range in {
		a = strings.TrimSpace(a)
		if a == "" || utf8.RuneCountInString(a) > maxAmenityLen {
			return nil, invalid("amenities", "items must be 1 to %d characters", maxAmenityLen)
		}
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	return out, nil
}

const stationColumns = `s.id, s.organization_id, s.name, s.address, s.description, s.lat, s.lng,
	s.opening_hours, s.amenities, s.enabled, s.created_at, s.updated_at`

func scanStation(row pgx.Row) (Station, error) {
	var (
		st    Station
		hours string
	)
	err := row.Scan(&st.ID, &st.OrganizationID, &st.Name, &st.Address, &st.Description, &st.Lat, &st.Lng,
		&hours, &st.Amenities, &st.Enabled, &st.CreatedAt, &st.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Station{}, ErrNotFound
	}
	if err != nil {
		return Station{}, err
	}
	st.OpeningHours = decodeHours(hours)
	if st.Amenities == nil {
		st.Amenities = []string{}
	}
	st.CreatedAt, st.UpdatedAt = st.CreatedAt.UTC(), st.UpdatedAt.UTC()
	return st, nil
}

// orgVisible reports whether orgID exists within sc.
func (s *Service) orgVisible(ctx context.Context, q db.Querier, sc Scope, orgID uuid.UUID) (bool, error) {
	args := []any{orgID}
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM organizations o WHERE o.id = $1 AND `+
		sc.filter("o.id", &args)+`)`, args...).Scan(&ok)
	return ok, err
}

// CreateStation adds a station to an organization visible in sc.
// Coordinates are required and range-checked (NaN and Inf refused).
func (s *Service) CreateStation(ctx context.Context, sc Scope, in StationInput) (Station, error) {
	name, err := cleanName("name", in.Name)
	if err != nil {
		return Station{}, err
	}
	address, err := cleanText("address", in.Address)
	if err != nil {
		return Station{}, err
	}
	desc, err := cleanText("description", in.Description)
	if err != nil {
		return Station{}, err
	}
	if err := checkCoordinate("lat", in.Lat, 90); err != nil {
		return Station{}, err
	}
	if err := checkCoordinate("lng", in.Lng, 180); err != nil {
		return Station{}, err
	}
	hours, err := ParseOpeningHours(in.OpeningHours)
	if err != nil {
		return Station{}, err
	}
	hoursText, err := encodeHours(hours)
	if err != nil {
		return Station{}, err
	}
	amenities, err := cleanAmenities(in.Amenities)
	if err != nil {
		return Station{}, err
	}
	ok, err := s.orgVisible(ctx, s.pool, sc, in.OrganizationID)
	if err != nil {
		return Station{}, err
	}
	if !ok {
		return Station{}, invalid("organization_id", "does not match an organization")
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	var st Station
	err = s.audited(ctx, "station.create", func(tx pgx.Tx) (string, any, error) {
		var err error
		st, err = scanStation(tx.QueryRow(ctx, `
		INSERT INTO stations AS s (organization_id, name, address, description, lat, lng, opening_hours, amenities, enabled)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING `+stationColumns,
			in.OrganizationID, name, address, desc, *in.Lat, *in.Lng, hoursText, amenities, enabled))
		if _, dup := db.IsUniqueViolation(err); dup {
			return "", nil, ErrConflict
		}
		if err != nil {
			return "", nil, err
		}
		return "station:" + st.ID.String(), map[string]any{"organization_id": st.OrganizationID, "name": st.Name}, nil
	})
	if err != nil {
		return Station{}, err
	}
	return st, nil
}

// GetStation returns a station visible in sc.
func (s *Service) GetStation(ctx context.Context, sc Scope, id uuid.UUID) (Station, error) {
	args := []any{id}
	return scanStation(s.pool.QueryRow(ctx, `SELECT `+stationColumns+` FROM stations s
		WHERE s.id = $1 AND `+sc.filter("s.organization_id", &args), args...))
}

// FindStationByName returns the station called name in an organization.
func (s *Service) FindStationByName(ctx context.Context, sc Scope, orgID uuid.UUID, name string) (Station, error) {
	args := []any{orgID, strings.TrimSpace(name)}
	return scanStation(s.pool.QueryRow(ctx, `SELECT `+stationColumns+` FROM stations s
		WHERE s.organization_id = $1 AND s.name = $2 AND `+sc.filter("s.organization_id", &args), args...))
}

// ListStations pages through the stations visible in sc, by name.
func (s *Service) ListStations(ctx context.Context, sc Scope, f StationFilter, limit, offset int) ([]Station, int, error) {
	args := []any{}
	where := sc.filter("s.organization_id", &args)
	if f.OrganizationID != uuid.Nil {
		args = append(args, f.OrganizationID)
		where += fmt.Sprintf(" AND s.organization_id = $%d", len(args))
	}
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM stations s WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := s.pool.Query(ctx, `SELECT `+stationColumns+` FROM stations s WHERE `+where+
		fmt.Sprintf(" ORDER BY s.name, s.id LIMIT $%d OFFSET $%d", len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Station, error) { return scanStation(r) })
	return out, total, err
}

// UpdateStation changes a station visible in sc. Disabling (Enabled false)
// is how a station is retired: there is no delete.
func (s *Service) UpdateStation(ctx context.Context, sc Scope, id uuid.UUID, p StationPatch) (Station, error) {
	cur, err := s.GetStation(ctx, sc, id)
	if err != nil {
		return Station{}, err
	}
	if p.Name != nil {
		if cur.Name, err = cleanName("name", *p.Name); err != nil {
			return Station{}, err
		}
	}
	if p.Address != nil {
		if cur.Address, err = cleanText("address", *p.Address); err != nil {
			return Station{}, err
		}
	}
	if p.Description != nil {
		if cur.Description, err = cleanText("description", *p.Description); err != nil {
			return Station{}, err
		}
	}
	if p.Lat != nil {
		if err := checkCoordinate("lat", p.Lat, 90); err != nil {
			return Station{}, err
		}
		cur.Lat = *p.Lat
	}
	if p.Lng != nil {
		if err := checkCoordinate("lng", p.Lng, 180); err != nil {
			return Station{}, err
		}
		cur.Lng = *p.Lng
	}
	if len(p.OpeningHours) > 0 {
		if cur.OpeningHours, err = ParseOpeningHours(p.OpeningHours); err != nil {
			return Station{}, err
		}
	}
	if p.Amenities != nil {
		if cur.Amenities, err = cleanAmenities(*p.Amenities); err != nil {
			return Station{}, err
		}
	}
	if p.Enabled != nil {
		cur.Enabled = *p.Enabled
	}
	hoursText, err := encodeHours(cur.OpeningHours)
	if err != nil {
		return Station{}, err
	}
	args := []any{id, cur.Name, cur.Address, cur.Description, cur.Lat, cur.Lng, hoursText, cur.Amenities, cur.Enabled}
	var st Station
	err = s.audited(ctx, "station.update", func(tx pgx.Tx) (string, any, error) {
		var err error
		st, err = scanStation(tx.QueryRow(ctx, `
		UPDATE stations AS s SET name = $2, address = $3, description = $4, lat = $5, lng = $6,
			opening_hours = $7, amenities = $8, enabled = $9
		WHERE s.id = $1 AND `+sc.filter("s.organization_id", &args)+`
		RETURNING `+stationColumns, args...))
		if _, dup := db.IsUniqueViolation(err); dup {
			return "", nil, ErrConflict
		}
		if err != nil {
			return "", nil, err
		}
		return "station:" + id.String(), map[string]any{"fields": patched(map[string]bool{
			"name": p.Name != nil, "address": p.Address != nil, "description": p.Description != nil,
			"lat": p.Lat != nil, "lng": p.Lng != nil, "opening_hours": len(p.OpeningHours) > 0,
			"amenities": p.Amenities != nil, "enabled": p.Enabled != nil}), "enabled": st.Enabled}, nil
	})
	if err != nil {
		return Station{}, err
	}
	return st, nil
}
