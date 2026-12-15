// Package tariff holds what a charge costs: tariffs (one per connector,
// station or organization), their immutable versions, the partner agreements
// that say what Enebula pays a host, and Resolve, which turns all of that into
// the Snapshot a session keeps.
package tariff

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/db"
)

// Errors Resolve returns.
var (
	// ErrNoTariff: no enabled tariff of the connector, its station or its
	// organization has a version active at the given time.
	ErrNoTariff = errors.New("tariff: no active tariff for this connector")
	// ErrConnectorNotFound: the connector does not exist.
	ErrConnectorNotFound = errors.New("tariff: connector not found")
)

// Snapshot is the price of one session, copied by value when the session is
// authorized: later tariff or agreement changes never alter it. Money is whole
// RWF, energy Wh, rates basis points.
//
// SellPerKWh, VATBps, TaxInclusive and the session limits come from the
// tariff version; BuyPerKWh, HostFeePerSession, RevenueShareBps and
// UtilityVATBps from the partner agreement active for the station (zero, and
// nil for UtilityVATBps, when there is none).
//
// VATBps is the VAT inside the customer's price (receipts). UtilityVATBps is
// the VAT on the energy reimbursed to the host; read it with UtilityVAT.
type Snapshot struct {
	VersionID         uuid.UUID `json:"version_id"`
	SellPerKWh        int64     `json:"sell_per_kwh"`
	BuyPerKWh         int64     `json:"buy_per_kwh"`
	HostFeePerSession int64     `json:"host_fee_per_session"`
	VATBps            int32     `json:"vat_bps"`
	RevenueShareBps   int32     `json:"revenue_share_bps"`
	TaxInclusive      bool      `json:"tax_inclusive"`
	MaxSessionMinutes int32     `json:"max_session_minutes"`
	MaxSessionWh      int64     `json:"max_session_wh"`
	// nil: no agreement, or a session authorized before the field existed. 0 is a real rate.
	UtilityVATBps *int32 `json:"utility_vat_bps,omitempty"`
}

// UtilityVAT is the VAT rate, in basis points, on the energy reimbursed to the
// host. Snapshots without the agreement's own rate fall back to VATBps.
func (s Snapshot) UtilityVAT() int32 {
	if s.UtilityVATBps != nil {
		return *s.UtilityVATBps
	}
	return s.VATBps
}

// Resolve returns the price of charging on connectorID at time at. It only
// reads, so it can run on the pool or inside the caller's transaction.
//
// Precedence: the connector's tariff, then its station's, then its
// organization's. A tariff counts only when it is enabled and has a version
// active at at: the latest valid_from <= at whose valid_to is NULL or > at.
// A scope with no active version (only future or expired ones) is skipped and
// the next one is tried; none at all is ErrNoTariff.
//
// The agreement is the latest active partner_agreements row for the station
// (station-specific rows win over organization-wide ones). Without one the
// buy price, host fee and revenue share are zero: the station is Enebula's own.
func Resolve(ctx context.Context, q db.Querier, connectorID uuid.UUID, at time.Time) (Snapshot, error) {
	var stationID, orgID uuid.UUID
	err := q.QueryRow(ctx, `
		SELECT s.id, s.organization_id
		FROM connectors c
		JOIN chargers ch ON ch.id = c.charger_id
		JOIN stations s ON s.id = ch.station_id
		WHERE c.id = $1`, connectorID).Scan(&stationID, &orgID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Snapshot{}, ErrConnectorNotFound
	}
	if err != nil {
		return Snapshot{}, fmt.Errorf("tariff: connector: %w", err)
	}

	var s Snapshot
	err = q.QueryRow(ctx, `
		SELECT v.id, v.sell_per_kwh, v.vat_bps, v.tax_inclusive, v.max_session_minutes, v.max_session_wh
		FROM tariff_versions v
		JOIN tariffs t ON t.id = v.tariff_id
		WHERE t.enabled
		  AND ((t.scope = 'connector' AND t.connector_id = $1)
		    OR (t.scope = 'station' AND t.station_id = $2)
		    OR (t.scope = 'organization' AND t.organization_id = $3))
		  AND v.valid_from <= $4
		  AND (v.valid_to IS NULL OR v.valid_to > $4)
		ORDER BY CASE t.scope WHEN 'connector' THEN 0 WHEN 'station' THEN 1 ELSE 2 END,
		         v.valid_from DESC, v.id DESC
		LIMIT 1`, connectorID, stationID, orgID, at).Scan(
		&s.VersionID, &s.SellPerKWh, &s.VATBps, &s.TaxInclusive, &s.MaxSessionMinutes, &s.MaxSessionWh)
	if errors.Is(err, pgx.ErrNoRows) {
		return Snapshot{}, ErrNoTariff
	}
	if err != nil {
		return Snapshot{}, fmt.Errorf("tariff: version: %w", err)
	}

	err = q.QueryRow(ctx, `
		SELECT buy_per_kwh, host_fee_per_session, revenue_share_bps, vat_bps
		FROM partner_agreements
		WHERE organization_id = $1
		  AND (station_id IS NULL OR station_id = $2)
		  AND valid_from <= $3
		  AND (valid_to IS NULL OR valid_to > $3)
		ORDER BY (station_id IS NOT NULL) DESC, valid_from DESC, id DESC
		LIMIT 1`, orgID, stationID, at).Scan(&s.BuyPerKWh, &s.HostFeePerSession, &s.RevenueShareBps, &s.UtilityVATBps)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		// No agreement: zeros (documented above), not an error.
	case err != nil:
		return Snapshot{}, fmt.Errorf("tariff: agreement: %w", err)
	}
	return s, nil
}
