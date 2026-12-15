package stations

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/audit"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/tariff"
)

const orgColumns = `o.id, o.name, o.kind, o.city, o.enabled, o.created_at, o.updated_at`

func scanOrg(row pgx.Row) (Organization, error) {
	var o Organization
	err := row.Scan(&o.ID, &o.Name, &o.Kind, &o.City, &o.Enabled, &o.CreatedAt, &o.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Organization{}, ErrNotFound
	}
	o.CreatedAt, o.UpdatedAt = o.CreatedAt.UTC(), o.UpdatedAt.UTC()
	return o, err
}

// CreateOrganization registers an organization and, when in.Agreement is
// set, its first partner agreement, in one transaction: either both exist or
// neither does. createdBy is recorded on the agreement.
func (s *Service) CreateOrganization(ctx context.Context, in OrganizationInput, createdBy *uuid.UUID) (Organization, error) {
	name, err := cleanName("name", in.Name)
	if err != nil {
		return Organization{}, err
	}
	if !orgKinds[in.Kind] {
		return Organization{}, invalid("kind", "must be operator or partner")
	}
	city, err := cleanText("city", in.City)
	if err != nil {
		return Organization{}, err
	}
	if len(city) > maxNameLen {
		return Organization{}, invalid("city", "must be at most %d characters", maxNameLen)
	}
	now := s.clock.Now()
	if in.Agreement != nil {
		if err := tariff.ValidateAgreement(*in.Agreement, now); err != nil {
			return Organization{}, agreementError(err)
		}
	}
	var out Organization
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		o, err := scanOrg(tx.QueryRow(ctx, `INSERT INTO organizations AS o (name, kind, city)
			VALUES ($1, $2, $3) RETURNING `+orgColumns, name, in.Kind, city))
		if _, dup := db.IsUniqueViolation(err); dup {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		detail := map[string]any{"name": o.Name, "kind": o.Kind}
		if in.Agreement != nil {
			ag := *in.Agreement
			ag.CreatedBy = createdBy
			a, err := tariff.CreateAgreement(ctx, tx, now, o.ID, ag)
			if err != nil {
				return agreementError(err)
			}
			o.Agreement = &a
			detail["agreement_id"] = a.ID
		}
		out = o
		return audit.Record(ctx, tx, "organization.create", "organization:"+o.ID.String(), detail)
	})
	return out, err
}

// agreementError turns a tariff validation error into this package's, with
// the field named as it is in the registration body.
func agreementError(err error) error {
	var ve *tariff.ValidationError
	if errors.As(err, &ve) {
		return &ValidationError{Field: "agreement." + ve.Field, Message: "agreement." + ve.Message}
	}
	return err
}

// GetOrganization returns an organization visible in sc.
func (s *Service) GetOrganization(ctx context.Context, sc Scope, id uuid.UUID) (Organization, error) {
	args := []any{id}
	return scanOrg(s.pool.QueryRow(ctx, `SELECT `+orgColumns+` FROM organizations o
		WHERE o.id = $1 AND `+sc.filter("o.id", &args), args...))
}

// FindOrganizationByName returns the organization called name.
func (s *Service) FindOrganizationByName(ctx context.Context, sc Scope, name string) (Organization, error) {
	args := []any{strings.TrimSpace(name)}
	return scanOrg(s.pool.QueryRow(ctx, `SELECT `+orgColumns+` FROM organizations o
		WHERE o.name = $1 AND `+sc.filter("o.id", &args), args...))
}

// ListOrganizations pages through the organizations visible in sc, by name.
func (s *Service) ListOrganizations(ctx context.Context, sc Scope, limit, offset int) ([]Organization, int, error) {
	args := []any{}
	where := sc.filter("o.id", &args)
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM organizations o WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := s.pool.Query(ctx, `SELECT `+orgColumns+` FROM organizations o WHERE `+where+
		fmt.Sprintf(" ORDER BY o.name, o.id LIMIT $%d OFFSET $%d", len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Organization, error) { return scanOrg(r) })
	return out, total, err
}

// UpdateOrganization renames, moves or disables an organization visible in
// sc. Disabling is how one is retired: there is no delete.
func (s *Service) UpdateOrganization(ctx context.Context, sc Scope, id uuid.UUID, p OrganizationPatch) (Organization, error) {
	var name, city *string
	if p.Name != nil {
		n, err := cleanName("name", *p.Name)
		if err != nil {
			return Organization{}, err
		}
		name = &n
	}
	if p.City != nil {
		c, err := cleanText("city", *p.City)
		if err != nil {
			return Organization{}, err
		}
		if len(c) > maxNameLen {
			return Organization{}, invalid("city", "must be at most %d characters", maxNameLen)
		}
		city = &c
	}
	args := []any{id, name, city, p.Enabled}
	var o Organization
	err := s.audited(ctx, "organization.update", func(tx pgx.Tx) (string, any, error) {
		var err error
		o, err = scanOrg(tx.QueryRow(ctx, `
		UPDATE organizations AS o SET name = COALESCE($2, o.name), city = COALESCE($3, o.city),
			enabled = COALESCE($4, o.enabled)
		WHERE o.id = $1 AND `+sc.filter("o.id", &args)+` RETURNING `+orgColumns, args...))
		if _, dup := db.IsUniqueViolation(err); dup {
			return "", nil, ErrConflict
		}
		if err != nil {
			return "", nil, err
		}
		return "organization:" + id.String(), map[string]any{"fields": patched(map[string]bool{
			"name": p.Name != nil, "city": p.City != nil, "enabled": p.Enabled != nil}), "enabled": o.Enabled}, nil
	})
	if err != nil {
		return Organization{}, err
	}
	return o, nil
}
