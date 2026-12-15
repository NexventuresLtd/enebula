package tariff

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/enebula/charge/internal/audit"
	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/db"
)

// Service errors.
var (
	ErrNotFound      = errors.New("tariff: not found")
	ErrConflict      = errors.New("tariff: this target already has a tariff")
	ErrVersionClosed = errors.New("tariff: this version is already closed")
)

// ValidationError is a refused input; Field names the request field.
type ValidationError struct{ Field, Message string }

func (e *ValidationError) Error() string { return e.Message }

func invalid(field, format string, args ...any) error {
	return &ValidationError{Field: field, Message: field + " " + fmt.Sprintf(format, args...)}
}

// pastTolerance is how far in the past a valid_from may lie: enough for a
// clock difference between the admin's browser and the server, too little to
// re-price sessions that already happened.
const pastTolerance = 5 * time.Minute

const maxNameLen = 120

// Scope is what a tariff applies to (tariffs.scope).
type Scope string

// The scopes, most specific first.
const (
	ScopeConnector    Scope = "connector"
	ScopeStation      Scope = "station"
	ScopeOrganization Scope = "organization"
)

func (s Scope) valid() bool {
	return s == ScopeConnector || s == ScopeStation || s == ScopeOrganization
}

// targetTable is the table a scope's target lives in.
func (s Scope) targetTable() string {
	switch s {
	case ScopeConnector:
		return "connectors"
	case ScopeStation:
		return "stations"
	}
	return "organizations"
}

// Options configure the service.
type Options struct {
	Pool  *pgxpool.Pool
	Clock clock.Clock // defaults to clock.Real
}

// Service manages tariffs, versions and partner agreements.
type Service struct {
	pool  *pgxpool.Pool
	clock clock.Clock
}

// NewService builds the service.
func NewService(o Options) (*Service, error) {
	if o.Pool == nil {
		return nil, errors.New("tariff: a database pool is required")
	}
	c := o.Clock
	if c == nil {
		c = clock.Real
	}
	return &Service{pool: o.Pool, clock: c}, nil
}

// Tariff is one tariff and, from GetTariff, its versions (newest valid_from first).
type Tariff struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	Scope     Scope     `json:"scope"`
	TargetID  uuid.UUID `json:"target_id"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Versions  []Version `json:"versions,omitempty"`
}

// Version is one immutable price version.
type Version struct {
	ID                uuid.UUID  `json:"id"`
	TariffID          uuid.UUID  `json:"tariff_id"`
	SellPerKWh        int64      `json:"sell_per_kwh"`
	VATBps            int32      `json:"vat_bps"`
	TaxInclusive      bool       `json:"tax_inclusive"`
	MaxSessionMinutes int32      `json:"max_session_minutes"`
	MaxSessionWh      int64      `json:"max_session_wh"`
	ValidFrom         time.Time  `json:"valid_from"`
	ValidTo           *time.Time `json:"valid_to"`
	CreatedBy         *uuid.UUID `json:"created_by"`
	CreatedAt         time.Time  `json:"created_at"`
}

// TariffInput creates a tariff for one target.
type TariffInput struct {
	Name     string
	Scope    Scope
	TargetID uuid.UUID
}

// TariffPatch changes a tariff; nil fields are left alone.
type TariffPatch struct {
	Name    *string
	Enabled *bool
}

// TariffFilter narrows ListTariffs; zero values do not filter.
type TariffFilter struct {
	Scope    Scope
	TargetID uuid.UUID
}

// VersionInput adds a version. ValidFrom nil means now; TaxInclusive nil
// means the database default (true).
type VersionInput struct {
	SellPerKWh        int64
	VATBps            int32
	TaxInclusive      *bool
	MaxSessionMinutes int32
	MaxSessionWh      int64
	ValidFrom         *time.Time
	ValidTo           *time.Time
	CreatedBy         *uuid.UUID
}

func cleanName(field, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || utf8.RuneCountInString(s) > maxNameLen {
		return "", invalid(field, "must be 1 to %d characters", maxNameLen)
	}
	return s, nil
}

const tariffColumns = `id, name, scope, COALESCE(connector_id, station_id, organization_id), enabled, created_at, updated_at`

func scanTariff(row pgx.Row) (Tariff, error) {
	var t Tariff
	err := row.Scan(&t.ID, &t.Name, &t.Scope, &t.TargetID, &t.Enabled, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Tariff{}, ErrNotFound
	}
	t.CreatedAt, t.UpdatedAt = t.CreatedAt.UTC(), t.UpdatedAt.UTC()
	return t, err
}

// CreateTariff creates a tariff (no versions yet). A target has at most one
// tariff: a second one is ErrConflict.
func (s *Service) CreateTariff(ctx context.Context, in TariffInput) (Tariff, error) {
	name, err := cleanName("name", in.Name)
	if err != nil {
		return Tariff{}, err
	}
	if !in.Scope.valid() {
		return Tariff{}, invalid("scope", "must be connector, station or organization")
	}
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+in.Scope.targetTable()+` WHERE id = $1)`,
		in.TargetID).Scan(&exists); err != nil {
		return Tariff{}, err
	}
	if !exists {
		return Tariff{}, invalid("target_id", "does not match a %s", in.Scope)
	}
	var org, station, connector *uuid.UUID
	switch in.Scope {
	case ScopeConnector:
		connector = &in.TargetID
	case ScopeStation:
		station = &in.TargetID
	default:
		org = &in.TargetID
	}
	var t Tariff
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		t, err = scanTariff(tx.QueryRow(ctx, `
		INSERT INTO tariffs (name, scope, organization_id, station_id, connector_id)
		VALUES ($1, $2, $3, $4, $5) RETURNING `+tariffColumns, name, in.Scope, org, station, connector))
		if _, dup := db.IsUniqueViolation(err); dup {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, "tariff.create", "tariff:"+t.ID.String(),
			map[string]any{"name": t.Name, "scope": in.Scope, "target_id": in.TargetID})
	})
	if err != nil {
		return Tariff{}, err
	}
	return t, nil
}

// UpdateTariff renames, enables or disables a tariff. A disabled tariff is
// skipped by Resolve.
func (s *Service) UpdateTariff(ctx context.Context, id uuid.UUID, p TariffPatch) (Tariff, error) {
	var name *string
	if p.Name != nil {
		n, err := cleanName("name", *p.Name)
		if err != nil {
			return Tariff{}, err
		}
		name = &n
	}
	var t Tariff
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		t, err = scanTariff(tx.QueryRow(ctx, `
		UPDATE tariffs SET name = COALESCE($2, name), enabled = COALESCE($3, enabled)
		WHERE id = $1 RETURNING `+tariffColumns, id, name, p.Enabled))
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, "tariff.update", "tariff:"+id.String(),
			map[string]any{"name": t.Name, "enabled": t.Enabled})
	})
	if err != nil {
		return Tariff{}, err
	}
	return t, nil
}

// GetTariff returns a tariff with its versions.
func (s *Service) GetTariff(ctx context.Context, id uuid.UUID) (Tariff, error) {
	t, err := scanTariff(s.pool.QueryRow(ctx, `SELECT `+tariffColumns+` FROM tariffs WHERE id = $1`, id))
	if err != nil {
		return Tariff{}, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+versionColumns+` FROM tariff_versions
		WHERE tariff_id = $1 ORDER BY valid_from DESC, id DESC`, id)
	if err != nil {
		return Tariff{}, err
	}
	t.Versions, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Version, error) { return scanVersion(r) })
	return t, err
}

// FindTariff returns the tariff of one target, or ErrNotFound.
func (s *Service) FindTariff(ctx context.Context, scope Scope, target uuid.UUID) (Tariff, error) {
	return scanTariff(s.pool.QueryRow(ctx, `SELECT `+tariffColumns+` FROM tariffs
		WHERE scope = $1 AND COALESCE(connector_id, station_id, organization_id) = $2`, scope, target))
}

// ListTariffs pages through tariffs (without versions), newest first.
func (s *Service) ListTariffs(ctx context.Context, f TariffFilter, limit, offset int) ([]Tariff, int, error) {
	var scope *Scope
	if f.Scope != "" {
		scope = &f.Scope
	}
	var target *uuid.UUID
	if f.TargetID != uuid.Nil {
		target = &f.TargetID
	}
	const where = ` WHERE ($1::text IS NULL OR scope = $1)
		AND ($2::uuid IS NULL OR COALESCE(connector_id, station_id, organization_id) = $2)`
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM tariffs`+where, scope, target).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+tariffColumns+` FROM tariffs`+where+`
		ORDER BY created_at DESC, id DESC LIMIT $3 OFFSET $4`, scope, target, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Tariff, error) { return scanTariff(r) })
	return out, total, err
}

const versionColumns = `id, tariff_id, sell_per_kwh, vat_bps, tax_inclusive, max_session_minutes, max_session_wh,
	valid_from, valid_to, created_by, created_at`

func scanVersion(row pgx.Row) (Version, error) {
	var v Version
	err := row.Scan(&v.ID, &v.TariffID, &v.SellPerKWh, &v.VATBps, &v.TaxInclusive, &v.MaxSessionMinutes,
		&v.MaxSessionWh, &v.ValidFrom, &v.ValidTo, &v.CreatedBy, &v.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Version{}, ErrNotFound
	}
	v.ValidFrom, v.CreatedAt = v.ValidFrom.UTC(), v.CreatedAt.UTC()
	if v.ValidTo != nil {
		t := v.ValidTo.UTC()
		v.ValidTo = &t
	}
	return v, err
}

// AddVersion adds a price version to a tariff. A future valid_from schedules
// a change; a valid_from more than a few minutes in the past is refused, so
// no version re-prices the past. The session limits must be positive (the
// schema's safety caps; there is no "unlimited").
func (s *Service) AddVersion(ctx context.Context, tariffID uuid.UUID, in VersionInput) (Version, error) {
	now := s.clock.Now()
	from := now
	if in.ValidFrom != nil {
		from = in.ValidFrom.UTC()
	}
	switch {
	case in.SellPerKWh < 0:
		return Version{}, invalid("sell_per_kwh", "must be 0 or more")
	case in.VATBps < 0 || in.VATBps > 10000:
		return Version{}, invalid("vat_bps", "must be from 0 to 10000")
	case in.MaxSessionMinutes <= 0:
		return Version{}, invalid("max_session_minutes", "must be more than 0")
	case in.MaxSessionWh <= 0:
		return Version{}, invalid("max_session_wh", "must be more than 0")
	case from.Before(now.Add(-pastTolerance)):
		return Version{}, invalid("valid_from", "cannot be in the past")
	case in.ValidTo != nil && !in.ValidTo.After(from):
		return Version{}, invalid("valid_to", "must be after valid_from")
	}
	var v Version
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		v, err = scanVersion(tx.QueryRow(ctx, `
		INSERT INTO tariff_versions (tariff_id, sell_per_kwh, vat_bps, tax_inclusive, max_session_minutes,
			max_session_wh, valid_from, valid_to, created_by)
		VALUES ($1, $2, $3, COALESCE($4, true), $5, $6, $7, $8, $9)
		RETURNING `+versionColumns,
			tariffID, in.SellPerKWh, in.VATBps, in.TaxInclusive, in.MaxSessionMinutes, in.MaxSessionWh, from, in.ValidTo, in.CreatedBy))
		if c, fk := db.IsForeignKeyViolation(err); fk && strings.Contains(c, "tariff_id") {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, "tariff.version_add", "tariff:"+tariffID.String(), map[string]any{
			"version_id": v.ID, "sell_per_kwh": in.SellPerKWh, "vat_bps": in.VATBps, "valid_from": v.ValidFrom,
			"valid_to": v.ValidTo})
	})
	if err != nil {
		return Version{}, err
	}
	return v, nil
}

// CloseVersion ends an open version at validTo: the one change a version
// allows. A version already closed is ErrVersionClosed (its end is never
// moved or cleared); validTo must be after valid_from and not in the past.
func (s *Service) CloseVersion(ctx context.Context, tariffID, versionID uuid.UUID, validTo time.Time) (Version, error) {
	validTo = validTo.UTC()
	var out Version
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		v, err := scanVersion(tx.QueryRow(ctx, `SELECT `+versionColumns+` FROM tariff_versions
			WHERE id = $1 AND tariff_id = $2 FOR UPDATE`, versionID, tariffID))
		if err != nil {
			return err
		}
		switch {
		case v.ValidTo != nil:
			return ErrVersionClosed
		case !validTo.After(v.ValidFrom):
			return invalid("valid_to", "must be after valid_from")
		case validTo.Before(s.clock.Now().Add(-pastTolerance)):
			return invalid("valid_to", "cannot be in the past")
		}
		out, err = scanVersion(tx.QueryRow(ctx, `UPDATE tariff_versions SET valid_to = $2 WHERE id = $1
			RETURNING `+versionColumns, versionID, validTo))
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, "tariff.version_close", "tariff:"+tariffID.String(),
			map[string]any{"version_id": versionID, "valid_to": validTo})
	})
	return out, err
}
