package stations_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/identity"
)

func TestOrganizationCreate_WithAgreement(t *testing.T) {
	a := newAPI(t)
	tok := a.admin()

	r := a.do(http.MethodPost, "/api/v1/admin/organizations", tok, map[string]any{
		"name": "Dove Hotel", "kind": "partner", "city": "Kigali",
		"agreement": map[string]any{"model": "revenue_share", "revenue_share_bps": 3000,
			"energy_buy_price_rwf_kwh": 150, "host_fee_per_session_rwf": 0, "vat_bps": 1800},
	})
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	d := r.data()
	assert.Equal(t, "Dove Hotel", d["name"])
	assert.Equal(t, "Kigali", d["city"])
	assert.Equal(t, "partner", d["kind"])
	ag := d["agreement"].(map[string]any)
	assert.EqualValues(t, 3000, ag["revenue_share_bps"])
	assert.EqualValues(t, 150, ag["energy_buy_price_rwf_kwh"])
	assert.EqualValues(t, 1800, ag["vat_bps"])
	assert.Equal(t, "revenue_share", ag["model"])
	orgID := d["id"].(string)

	r = a.do(http.MethodGet, "/api/v1/admin/organizations/"+orgID+"/agreements", tok, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Len(t, r.list(), 1)

	// Same name again: conflict.
	r = a.do(http.MethodPost, "/api/v1/admin/organizations", tok, map[string]any{"name": "Dove Hotel", "kind": "partner"})
	assert.Equal(t, http.StatusConflict, r.status)
}

func TestOrganizationCreate_AgreementValidationIsAtomic(t *testing.T) {
	a := newAPI(t)
	tok := a.admin()
	for name, ag := range map[string]map[string]any{
		"share over 100%":   {"model": "revenue_share", "revenue_share_bps": 10001},
		"negative share":    {"model": "revenue_share", "revenue_share_bps": -1},
		"vat over 100%":     {"model": "revenue_share", "revenue_share_bps": 1, "vat_bps": 10001},
		"negative buy":      {"model": "revenue_share", "energy_buy_price_rwf_kwh": -1},
		"negative host fee": {"model": "host_fee", "host_fee_per_session_rwf": -1},
		"unknown model":     {"model": "barter"},
		"missing model":     {"revenue_share_bps": 1},
	} {
		t.Run(name, func(t *testing.T) {
			r := a.do(http.MethodPost, "/api/v1/admin/organizations", tok, map[string]any{
				"name": "Atomic " + name, "kind": "partner", "agreement": ag})
			assert.Equal(t, http.StatusBadRequest, r.status, "%s", r.raw)
			assert.Equal(t, "validation_error", r.code())
			var n int
			require.NoError(t, a.pool.QueryRow(a.ctx, `SELECT count(*) FROM organizations WHERE name = $1`,
				"Atomic "+name).Scan(&n))
			assert.Zero(t, n, "no organization is left behind without its agreement")
		})
	}
	for _, body := range []map[string]any{
		{"name": "", "kind": "partner"},
		{"name": "X", "kind": "landlord"},
	} {
		r := a.do(http.MethodPost, "/api/v1/admin/organizations", tok, body)
		assert.Equal(t, http.StatusBadRequest, r.status, "%v", body)
	}
}

func TestAgreementEndpoint_StationAgreement(t *testing.T) {
	a := newAPI(t)
	f := a.fixture("Agree Hotel")
	other := a.fixture("Other Hotel")
	ops := a.user(identity.RoleOperationsManager, nil)

	r := a.do(http.MethodPost, "/api/v1/admin/organizations/"+f.org.ID.String()+"/agreements", ops, map[string]any{
		"model": "hybrid", "revenue_share_bps": 2500, "energy_buy_price_rwf_kwh": 140, "host_fee_per_session_rwf": 200,
		"station_id": f.station.ID})
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	assert.Equal(t, f.station.ID.String(), r.data()["station_id"])

	r = a.do(http.MethodPost, "/api/v1/admin/organizations/"+f.org.ID.String()+"/agreements", ops, map[string]any{
		"model": "hybrid", "revenue_share_bps": 2500, "station_id": other.station.ID})
	assert.Equal(t, http.StatusBadRequest, r.status, "a station of another organization: %s", r.raw)

	r = a.do(http.MethodPost, "/api/v1/admin/organizations/"+f.org.ID.String()+"/agreements", ops, map[string]any{
		"model": "revenue_share", "revenue_share_bps": 2500, "valid_from": "2020-01-01T00:00:00Z"})
	assert.Equal(t, http.StatusBadRequest, r.status, "no back-dated agreements: %s", r.raw)

	// operations_manager can add agreements but not create organizations.
	r = a.do(http.MethodPost, "/api/v1/admin/organizations", ops, map[string]any{"name": "Nope", "kind": "partner"})
	assert.Equal(t, http.StatusForbidden, r.status)
}
