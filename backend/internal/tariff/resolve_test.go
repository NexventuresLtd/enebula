package tariff_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/tariff"
)

func TestTariffResolve_PrecedenceConnectorOverStationOverOrg(t *testing.T) {
	e := newEnv(t)
	n := e.network()
	at := t0.Add(time.Hour)

	orgT := e.tariffFor(tariff.ScopeOrganization, n.orgID)
	e.version(orgT, 300, t0.Add(-time.Hour), nil)
	s, err := tariff.Resolve(e.ctx, e.pool, n.connectorID, at)
	require.NoError(t, err)
	assert.EqualValues(t, 300, s.SellPerKWh, "organization tariff applies when nothing more specific exists")

	stT := e.tariffFor(tariff.ScopeStation, n.stationID)
	stV := e.version(stT, 320, t0.Add(-time.Hour), nil)
	s, err = tariff.Resolve(e.ctx, e.pool, n.connectorID, at)
	require.NoError(t, err)
	assert.EqualValues(t, 320, s.SellPerKWh, "station beats organization")
	assert.Equal(t, stV.ID, s.VersionID)

	coT := e.tariffFor(tariff.ScopeConnector, n.connectorID)
	coV := e.version(coT, 340, t0.Add(-time.Hour), nil)
	s, err = tariff.Resolve(e.ctx, e.pool, n.connectorID, at)
	require.NoError(t, err)
	assert.EqualValues(t, 340, s.SellPerKWh, "connector beats station")
	assert.Equal(t, coV.ID, s.VersionID)
	assert.EqualValues(t, 1800, s.VATBps)
	assert.True(t, s.TaxInclusive)
	assert.EqualValues(t, 240, s.MaxSessionMinutes)
	assert.EqualValues(t, 60000, s.MaxSessionWh)

	// Another network's tariffs never leak in.
	other := e.network()
	_, err = tariff.Resolve(e.ctx, e.pool, other.connectorID, at)
	require.ErrorIs(t, err, tariff.ErrNoTariff)

	_, err = tariff.Resolve(e.ctx, e.pool, uuid.New(), at)
	require.ErrorIs(t, err, tariff.ErrConnectorNotFound)
}

func TestTariffResolve_FutureVersionNotUsed(t *testing.T) {
	e := newEnv(t)
	n := e.network()
	tf := e.tariffFor(tariff.ScopeStation, n.stationID)
	current := e.version(tf, 350, t0, nil)
	future := e.version(tf, 500, t0.Add(48*time.Hour), nil)

	s, err := tariff.Resolve(e.ctx, e.pool, n.connectorID, t0.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, current.ID, s.VersionID, "a scheduled version is not used before its valid_from")

	s, err = tariff.Resolve(e.ctx, e.pool, n.connectorID, t0.Add(48*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, future.ID, s.VersionID, "valid_from is inclusive")

	_, err = tariff.Resolve(e.ctx, e.pool, n.connectorID, t0.Add(-time.Second))
	require.ErrorIs(t, err, tariff.ErrNoTariff, "nothing applies before the first valid_from")
}

func TestTariffResolve_ValidToIsExclusive(t *testing.T) {
	e := newEnv(t)
	n := e.network()
	tf := e.tariffFor(tariff.ScopeOrganization, n.orgID)
	end := t0.Add(2 * time.Hour)
	e.version(tf, 350, t0, &end)

	_, err := tariff.Resolve(e.ctx, e.pool, n.connectorID, end.Add(-time.Nanosecond*1000))
	require.NoError(t, err)
	_, err = tariff.Resolve(e.ctx, e.pool, n.connectorID, end)
	require.ErrorIs(t, err, tariff.ErrNoTariff, "valid_to is exclusive")
}

func TestTariffResolve_FallsThroughWhenMostSpecificHasNoActiveVersion(t *testing.T) {
	e := newEnv(t)
	n := e.network()
	orgT := e.tariffFor(tariff.ScopeOrganization, n.orgID)
	orgV := e.version(orgT, 300, t0, nil)

	// The connector tariff only has a future version; the station tariff has
	// an expired one. Both are skipped.
	coT := e.tariffFor(tariff.ScopeConnector, n.connectorID)
	e.version(coT, 999, t0.Add(72*time.Hour), nil)
	stT := e.tariffFor(tariff.ScopeStation, n.stationID)
	end := t0.Add(30 * time.Minute)
	e.version(stT, 888, t0, &end)

	s, err := tariff.Resolve(e.ctx, e.pool, n.connectorID, t0.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, orgV.ID, s.VersionID)

	// A disabled tariff is skipped too.
	_, err = e.svc.UpdateTariff(e.ctx, orgT, tariff.TariffPatch{Enabled: ptr(false)})
	require.NoError(t, err)
	_, err = tariff.Resolve(e.ctx, e.pool, n.connectorID, t0.Add(time.Hour))
	require.ErrorIs(t, err, tariff.ErrNoTariff)
}

func TestTariffResolve_LatestValidFromWins(t *testing.T) {
	e := newEnv(t)
	n := e.network()
	tf := e.tariffFor(tariff.ScopeOrganization, n.orgID)
	e.version(tf, 300, t0, nil)
	newer := e.version(tf, 310, t0.Add(time.Hour), nil)

	s, err := tariff.Resolve(e.ctx, e.pool, n.connectorID, t0.Add(2*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, newer.ID, s.VersionID)
}

func TestTariffSnapshotIsValueCopy(t *testing.T) {
	e := newEnv(t)
	n := e.network()
	tf := e.tariffFor(tariff.ScopeStation, n.stationID)
	v := e.version(tf, 350, t0, nil)
	_, err := e.svc.AddAgreement(e.ctx, n.orgID, tariff.AgreementInput{
		Model: "revenue_share", RevenueShareBps: 3000, BuyPerKWh: 150, ValidFrom: ptr(t0)})
	require.NoError(t, err)

	captured, err := tariff.Resolve(e.ctx, e.pool, n.connectorID, t0.Add(time.Minute))
	require.NoError(t, err)
	before := captured

	// Later edits: close the version, add a new price and a new agreement.
	e.clock.Set(t0.Add(2 * time.Minute))
	_, err = e.svc.CloseVersion(e.ctx, tf, v.ID, t0.Add(10*time.Minute))
	require.NoError(t, err)
	e.version(tf, 900, t0.Add(10*time.Minute), nil)
	_, err = e.svc.AddAgreement(e.ctx, n.orgID, tariff.AgreementInput{
		Model: "hybrid", RevenueShareBps: 5000, BuyPerKWh: 200, HostFeePerSession: 100, ValidFrom: ptr(t0.Add(10 * time.Minute))})
	require.NoError(t, err)

	assert.Equal(t, before, captured, "a captured snapshot never changes")
	assert.EqualValues(t, 350, captured.SellPerKWh)
	assert.EqualValues(t, 150, captured.BuyPerKWh)
	assert.EqualValues(t, 3000, captured.RevenueShareBps)

	later, err := tariff.Resolve(e.ctx, e.pool, n.connectorID, t0.Add(11*time.Minute))
	require.NoError(t, err)
	assert.EqualValues(t, 900, later.SellPerKWh)
	assert.EqualValues(t, 200, later.BuyPerKWh)
	assert.EqualValues(t, 100, later.HostFeePerSession)
	assert.EqualValues(t, 5000, later.RevenueShareBps)
}

func TestTariffResolve_AgreementPrecedence(t *testing.T) {
	e := newEnv(t)
	n := e.network()
	tf := e.tariffFor(tariff.ScopeOrganization, n.orgID)
	e.version(tf, 350, t0, nil)

	// No agreement: zeros, not an error.
	s, err := tariff.Resolve(e.ctx, e.pool, n.connectorID, t0.Add(time.Hour))
	require.NoError(t, err)
	assert.Zero(t, s.BuyPerKWh)
	assert.Zero(t, s.HostFeePerSession)
	assert.Zero(t, s.RevenueShareBps)
	assert.EqualValues(t, 1800, s.VATBps, "VAT comes from the tariff version")
	assert.Nil(t, s.UtilityVATBps)

	_, err = e.svc.AddAgreement(e.ctx, n.orgID, tariff.AgreementInput{
		Model: "revenue_share", RevenueShareBps: 3000, BuyPerKWh: 150, ValidFrom: ptr(t0)})
	require.NoError(t, err)
	_, err = e.svc.AddAgreement(e.ctx, n.orgID, tariff.AgreementInput{
		Model: "hybrid", RevenueShareBps: 2000, BuyPerKWh: 140, HostFeePerSession: 50,
		StationID: &n.stationID, ValidFrom: ptr(t0.Add(2 * time.Hour))})
	require.NoError(t, err)

	s, err = tariff.Resolve(e.ctx, e.pool, n.connectorID, t0.Add(time.Hour))
	require.NoError(t, err)
	assert.EqualValues(t, 150, s.BuyPerKWh, "org agreement while the station one is still in the future")
	assert.EqualValues(t, 3000, s.RevenueShareBps)

	s, err = tariff.Resolve(e.ctx, e.pool, n.connectorID, t0.Add(3*time.Hour))
	require.NoError(t, err)
	assert.EqualValues(t, 140, s.BuyPerKWh, "station-specific agreement wins over the organization one")
	assert.EqualValues(t, 50, s.HostFeePerSession)
	assert.EqualValues(t, 2000, s.RevenueShareBps)

	// A newer org-level agreement still loses to the station one.
	_, err = e.svc.AddAgreement(e.ctx, n.orgID, tariff.AgreementInput{
		Model: "revenue_share", RevenueShareBps: 4000, BuyPerKWh: 160, ValidFrom: ptr(t0.Add(4 * time.Hour))})
	require.NoError(t, err)
	s, err = tariff.Resolve(e.ctx, e.pool, n.connectorID, t0.Add(5*time.Hour))
	require.NoError(t, err)
	assert.EqualValues(t, 140, s.BuyPerKWh)
}

// The agreement's VAT is kept next to the tariff's, and 0 survives the JSON
// round trip as a rate, not as "absent".
func TestTariffResolve_UtilityVATFromAgreement(t *testing.T) {
	for _, bps := range []int32{0, 500} {
		e := newEnv(t)
		n := e.network()
		e.version(e.tariffFor(tariff.ScopeOrganization, n.orgID), 350, t0, nil)
		_, err := e.svc.AddAgreement(e.ctx, n.orgID, tariff.AgreementInput{
			Model: "revenue_share", RevenueShareBps: 3000, BuyPerKWh: 150, VATBps: ptr(bps), ValidFrom: ptr(t0)})
		require.NoError(t, err)

		s, err := tariff.Resolve(e.ctx, e.pool, n.connectorID, t0.Add(time.Hour))
		require.NoError(t, err)
		raw, err := json.Marshal(s)
		require.NoError(t, err)
		var back tariff.Snapshot
		require.NoError(t, json.Unmarshal(raw, &back))
		assert.Equal(t, s, back)
		require.NotNil(t, back.UtilityVATBps)
		assert.Equal(t, bps, back.UtilityVAT())
		assert.EqualValues(t, 1800, back.VATBps, "the customer's VAT is untouched")
	}

	var old tariff.Snapshot
	require.NoError(t, json.Unmarshal([]byte(`{"vat_bps":1800}`), &old))
	assert.EqualValues(t, 1800, old.UtilityVAT(), "a snapshot without the field falls back")
}

func TestTariffResolve_InsideTransaction(t *testing.T) {
	e := newEnv(t)
	n := e.network()
	err := db.WithTx(e.ctx, e.pool, func(tx pgx.Tx) error {
		// A tariff written in the same, uncommitted transaction is seen.
		var tariffID uuid.UUID
		if err := tx.QueryRow(e.ctx, `INSERT INTO tariffs (name, scope, station_id) VALUES ('tx', 'station', $1) RETURNING id`,
			n.stationID).Scan(&tariffID); err != nil {
			return err
		}
		if _, err := tx.Exec(e.ctx, `INSERT INTO tariff_versions (tariff_id, sell_per_kwh, vat_bps, max_session_minutes, max_session_wh, valid_from)
			VALUES ($1, 410, 1800, 60, 10000, $2)`, tariffID, t0); err != nil {
			return err
		}
		s, err := tariff.Resolve(e.ctx, tx, n.connectorID, t0.Add(time.Minute))
		require.NoError(t, err)
		assert.EqualValues(t, 410, s.SellPerKWh)
		return nil
	})
	require.NoError(t, err)
}
