package tariff

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/audit"
	"github.com/enebula/charge/internal/db"
)

// The agreement models (partner_agreements_model_valid, migration 0011).
var agreementModels = map[string]bool{"revenue_share": true, "host_fee": true, "hybrid": true}

// AgreementInput is one partner agreement version: what Enebula pays a host.
// The JSON names are the property-registration ones. VATBps nil means the
// database default (1800); ValidFrom nil means now. StationID set makes it
// apply to that station only (it must belong to the organization).
type AgreementInput struct {
	Model             string     `json:"model"`
	RevenueShareBps   int32      `json:"revenue_share_bps"`
	BuyPerKWh         int64      `json:"energy_buy_price_rwf_kwh"`
	HostFeePerSession int64      `json:"host_fee_per_session_rwf"`
	VATBps            *int32     `json:"vat_bps"`
	StationID         *uuid.UUID `json:"station_id"`
	ValidFrom         *time.Time `json:"valid_from"`
	ValidTo           *time.Time `json:"valid_to"`
	CreatedBy         *uuid.UUID `json:"-"`
}

// Agreement is one stored agreement version.
type Agreement struct {
	ID                uuid.UUID  `json:"id"`
	OrganizationID    uuid.UUID  `json:"organization_id"`
	StationID         *uuid.UUID `json:"station_id"`
	Model             string     `json:"model"`
	RevenueShareBps   int32      `json:"revenue_share_bps"`
	BuyPerKWh         int64      `json:"energy_buy_price_rwf_kwh"`
	HostFeePerSession int64      `json:"host_fee_per_session_rwf"`
	VATBps            int32      `json:"vat_bps"`
	ValidFrom         time.Time  `json:"valid_from"`
	ValidTo           *time.Time `json:"valid_to"`
	CreatedBy         *uuid.UUID `json:"created_by"`
	CreatedAt         time.Time  `json:"created_at"`
}

const agreementColumns = `id, organization_id, station_id, model, revenue_share_bps, buy_per_kwh,
	host_fee_per_session, vat_bps, valid_from, valid_to, created_by, created_at`

func scanAgreement(row pgx.Row) (Agreement, error) {
	var a Agreement
	err := row.Scan(&a.ID, &a.OrganizationID, &a.StationID, &a.Model, &a.RevenueShareBps, &a.BuyPerKWh,
		&a.HostFeePerSession, &a.VATBps, &a.ValidFrom, &a.ValidTo, &a.CreatedBy, &a.CreatedAt)
	a.ValidFrom, a.CreatedAt = a.ValidFrom.UTC(), a.CreatedAt.UTC()
	if a.ValidTo != nil {
		t := a.ValidTo.UTC()
		a.ValidTo = &t
	}
	return a, err
}

// ValidateAgreement checks an agreement against the time now without touching
// the database (the station's organization is checked on insert).
func ValidateAgreement(in AgreementInput, now time.Time) error {
	from := now
	if in.ValidFrom != nil {
		from = in.ValidFrom.UTC()
	}
	switch {
	case !agreementModels[in.Model]:
		return invalid("model", "must be revenue_share, host_fee or hybrid")
	case in.RevenueShareBps < 0 || in.RevenueShareBps > 10000:
		return invalid("revenue_share_bps", "must be from 0 to 10000")
	case in.VATBps != nil && (*in.VATBps < 0 || *in.VATBps > 10000):
		return invalid("vat_bps", "must be from 0 to 10000")
	case in.BuyPerKWh < 0:
		return invalid("energy_buy_price_rwf_kwh", "must be 0 or more")
	case in.HostFeePerSession < 0:
		return invalid("host_fee_per_session_rwf", "must be 0 or more")
	case from.Before(now.Add(-pastTolerance)):
		return invalid("valid_from", "cannot be in the past")
	case in.ValidTo != nil && !in.ValidTo.After(from):
		return invalid("valid_to", "must be after valid_from")
	}
	return nil
}

// CreateAgreement validates and inserts an agreement for orgID on q, so the
// organization registration can add the first one in its own transaction.
// An unknown organization is ErrNotFound; a station of another organization
// is a validation error on station_id.
func CreateAgreement(ctx context.Context, q db.Querier, now time.Time, orgID uuid.UUID, in AgreementInput) (Agreement, error) {
	if err := ValidateAgreement(in, now); err != nil {
		return Agreement{}, err
	}
	var exists bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM organizations WHERE id = $1)`, orgID).Scan(&exists); err != nil {
		return Agreement{}, err
	}
	if !exists {
		return Agreement{}, ErrNotFound
	}
	if in.StationID != nil {
		if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM stations WHERE id = $1 AND organization_id = $2)`,
			*in.StationID, orgID).Scan(&exists); err != nil {
			return Agreement{}, err
		}
		if !exists {
			return Agreement{}, invalid("station_id", "is not a station of this organization")
		}
	}
	from := now
	if in.ValidFrom != nil {
		from = in.ValidFrom.UTC()
	}
	// vat_bps is left out when not given, so the column default applies.
	vatCol, vatVal := "", ""
	args := []any{orgID, in.StationID, in.Model, in.RevenueShareBps, in.BuyPerKWh, in.HostFeePerSession,
		from, in.ValidTo, in.CreatedBy}
	if in.VATBps != nil {
		vatCol, vatVal = ", vat_bps", ", $10"
		args = append(args, *in.VATBps)
	}
	a, err := scanAgreement(q.QueryRow(ctx, `
		INSERT INTO partner_agreements (organization_id, station_id, model, revenue_share_bps, buy_per_kwh,
			host_fee_per_session, valid_from, valid_to, created_by`+vatCol+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9`+vatVal+`)
		RETURNING `+agreementColumns, args...))
	return a, err
}

// AddAgreement adds an agreement version to an organization.
func (s *Service) AddAgreement(ctx context.Context, orgID uuid.UUID, in AgreementInput) (Agreement, error) {
	var a Agreement
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if a, err = CreateAgreement(ctx, tx, s.clock.Now(), orgID, in); err != nil {
			return err
		}
		return audit.Record(ctx, tx, "agreement.create", "organization:"+orgID.String(), map[string]any{
			"agreement_id": a.ID, "station_id": in.StationID, "revenue_share_bps": in.RevenueShareBps})
	})
	if err != nil {
		return Agreement{}, err
	}
	return a, nil
}

// ListAgreements returns an organization's agreements, newest valid_from
// first; ErrNotFound when the organization does not exist.
func (s *Service) ListAgreements(ctx context.Context, orgID uuid.UUID) ([]Agreement, error) {
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM organizations WHERE id = $1)`, orgID).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	rows, err := s.pool.Query(ctx, `SELECT `+agreementColumns+` FROM partner_agreements
		WHERE organization_id = $1 ORDER BY valid_from DESC, id DESC`, orgID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Agreement, error) { return scanAgreement(r) })
}
