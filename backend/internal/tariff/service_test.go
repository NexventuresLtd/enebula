package tariff_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/tariff"
)

func requireValidation(t *testing.T, err error, field string) {
	t.Helper()
	var ve *tariff.ValidationError
	require.ErrorAs(t, err, &ve)
	assert.Equal(t, field, ve.Field, "%s", ve.Message)
}

func TestTariffVersion_CloseOnceNeverMoveOrReopen(t *testing.T) {
	e := newEnv(t)
	n := e.network()
	tf := e.tariffFor(tariff.ScopeOrganization, n.orgID)
	v := e.version(tf, 350, t0, nil)

	_, err := e.svc.CloseVersion(e.ctx, tf, v.ID, t0.Add(-time.Hour))
	requireValidation(t, err, "valid_to")

	closed, err := e.svc.CloseVersion(e.ctx, tf, v.ID, t0.Add(time.Hour))
	require.NoError(t, err)
	require.NotNil(t, closed.ValidTo)
	assert.True(t, closed.ValidTo.Equal(t0.Add(time.Hour)))

	_, err = e.svc.CloseVersion(e.ctx, tf, v.ID, t0.Add(2*time.Hour))
	require.ErrorIs(t, err, tariff.ErrVersionClosed, "a closed version is never moved")

	_, err = e.svc.CloseVersion(e.ctx, uuid.New(), v.ID, t0.Add(2*time.Hour))
	require.ErrorIs(t, err, tariff.ErrNotFound, "the version must belong to the tariff")

	// The database refuses it too (0012 guard).
	_, err = e.pool.Exec(e.ctx, `UPDATE tariff_versions SET valid_to = NULL WHERE id = $1`, v.ID)
	requireRaise(t, err)
	_, err = e.pool.Exec(e.ctx, `UPDATE tariff_versions SET valid_to = valid_to + interval '1 hour' WHERE id = $1`, v.ID)
	requireRaise(t, err)
	_, err = e.pool.Exec(e.ctx, `UPDATE tariff_versions SET sell_per_kwh = 1 WHERE id = $1`, v.ID)
	requireRaise(t, err)
	_, err = e.pool.Exec(e.ctx, `DELETE FROM tariff_versions WHERE id = $1`, v.ID)
	requireRaise(t, err)

	open := e.version(tf, 360, t0.Add(time.Hour), nil)
	_, err = e.pool.Exec(e.ctx, `UPDATE tariff_versions SET valid_to = valid_from + interval '1 day' WHERE id = $1`, open.ID)
	require.NoError(t, err, "closing an open version is allowed")
}

func requireRaise(t *testing.T, err error) {
	t.Helper()
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, "P0001", pgErr.Code, pgErr.Message)
}

func TestTariffVersion_Validation(t *testing.T) {
	e := newEnv(t)
	n := e.network()
	tf := e.tariffFor(tariff.ScopeOrganization, n.orgID)
	good := func() tariff.VersionInput {
		return tariff.VersionInput{SellPerKWh: 350, VATBps: 1800, MaxSessionMinutes: 240, MaxSessionWh: 60000}
	}
	cases := []struct {
		field string
		mut   func(*tariff.VersionInput)
	}{
		{"sell_per_kwh", func(v *tariff.VersionInput) { v.SellPerKWh = -1 }},
		{"vat_bps", func(v *tariff.VersionInput) { v.VATBps = 10001 }},
		{"vat_bps", func(v *tariff.VersionInput) { v.VATBps = -1 }},
		{"max_session_minutes", func(v *tariff.VersionInput) { v.MaxSessionMinutes = 0 }},
		{"max_session_wh", func(v *tariff.VersionInput) { v.MaxSessionWh = 0 }},
		{"valid_from", func(v *tariff.VersionInput) { v.ValidFrom = ptr(t0.Add(-time.Hour)) }},
		{"valid_to", func(v *tariff.VersionInput) { v.ValidFrom = ptr(t0.Add(time.Hour)); v.ValidTo = ptr(t0.Add(time.Hour)) }},
	}
	for _, c := range cases {
		in := good()
		c.mut(&in)
		_, err := e.svc.AddVersion(e.ctx, tf, in)
		requireValidation(t, err, c.field)
	}

	v, err := e.svc.AddVersion(e.ctx, tf, good())
	require.NoError(t, err)
	assert.True(t, v.ValidFrom.Equal(t0), "valid_from defaults to now")
	assert.True(t, v.TaxInclusive, "tax-inclusive by default")

	_, err = e.svc.AddVersion(e.ctx, uuid.New(), good())
	require.ErrorIs(t, err, tariff.ErrNotFound)
}

func TestTariffCreate_OnePerTargetAndValidTarget(t *testing.T) {
	e := newEnv(t)
	n := e.network()
	e.tariffFor(tariff.ScopeStation, n.stationID)
	_, err := e.svc.CreateTariff(e.ctx, tariff.TariffInput{Name: "again", Scope: tariff.ScopeStation, TargetID: n.stationID})
	require.ErrorIs(t, err, tariff.ErrConflict)

	e.tariffFor(tariff.ScopeOrganization, n.orgID)
	list, total, err := e.svc.ListTariffs(e.ctx, tariff.TariffFilter{Scope: tariff.ScopeStation}, 20, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, total)
	require.Len(t, list, 1)
	assert.Equal(t, n.stationID, list[0].TargetID)
	list, total, err = e.svc.ListTariffs(e.ctx, tariff.TariffFilter{TargetID: n.orgID}, 20, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, total)
	assert.Equal(t, tariff.ScopeOrganization, list[0].Scope)

	_, err = e.svc.CreateTariff(e.ctx, tariff.TariffInput{Name: "x", Scope: "planet", TargetID: n.stationID})
	requireValidation(t, err, "scope")
	_, err = e.svc.CreateTariff(e.ctx, tariff.TariffInput{Name: "x", Scope: tariff.ScopeConnector, TargetID: uuid.New()})
	requireValidation(t, err, "target_id")
	_, err = e.svc.CreateTariff(e.ctx, tariff.TariffInput{Name: " ", Scope: tariff.ScopeConnector, TargetID: n.connectorID})
	requireValidation(t, err, "name")
}

func TestAgreement_Validation(t *testing.T) {
	e := newEnv(t)
	n := e.network()
	other := e.network()
	good := func() tariff.AgreementInput {
		return tariff.AgreementInput{Model: "revenue_share", RevenueShareBps: 3000, BuyPerKWh: 150}
	}
	cases := []struct {
		field string
		mut   func(*tariff.AgreementInput)
	}{
		{"model", func(a *tariff.AgreementInput) { a.Model = "barter" }},
		{"revenue_share_bps", func(a *tariff.AgreementInput) { a.RevenueShareBps = 10001 }},
		{"revenue_share_bps", func(a *tariff.AgreementInput) { a.RevenueShareBps = -1 }},
		{"vat_bps", func(a *tariff.AgreementInput) { a.VATBps = ptr(int32(10001)) }},
		{"energy_buy_price_rwf_kwh", func(a *tariff.AgreementInput) { a.BuyPerKWh = -1 }},
		{"host_fee_per_session_rwf", func(a *tariff.AgreementInput) { a.HostFeePerSession = -5 }},
		{"valid_to", func(a *tariff.AgreementInput) { a.ValidFrom = ptr(t0); a.ValidTo = ptr(t0) }},
		{"station_id", func(a *tariff.AgreementInput) { a.StationID = &other.stationID }},
	}
	for _, c := range cases {
		in := good()
		c.mut(&in)
		_, err := e.svc.AddAgreement(e.ctx, n.orgID, in)
		requireValidation(t, err, c.field)
	}
	a, err := e.svc.AddAgreement(e.ctx, n.orgID, tariff.AgreementInput{Model: "revenue_share", RevenueShareBps: 10000})
	require.NoError(t, err, "bps bounds are inclusive")
	assert.EqualValues(t, 1800, a.VATBps, "VAT defaults to the database default")
	_, err = e.svc.AddAgreement(e.ctx, uuid.New(), good())
	require.ErrorIs(t, err, tariff.ErrNotFound)
}

// TestAgreementStationMustBelongToOrganization: the 0011 composite foreign
// key refuses a station of another organization even without the service.
func TestAgreementStationMustBelongToOrganization(t *testing.T) {
	e := newEnv(t)
	n, other := e.network(), e.network()
	_, err := e.pool.Exec(e.ctx, `INSERT INTO partner_agreements (organization_id, station_id, buy_per_kwh, revenue_share_bps)
		VALUES ($1, $2, 150, 3000)`, n.orgID, other.stationID)
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, "partner_agreements_station_same_org_fkey", pgErr.ConstraintName)
	_, err = e.pool.Exec(e.ctx, `INSERT INTO partner_agreements (organization_id, station_id, buy_per_kwh, revenue_share_bps, model)
		VALUES ($1, $2, 150, 3000, 'barter')`, n.orgID, n.stationID)
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, "partner_agreements_model_valid", pgErr.ConstraintName)
}
