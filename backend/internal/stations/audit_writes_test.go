package stations_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/stations"
)

type auditRow struct {
	actor  *uuid.UUID
	action string
	target string
	detail string
}

func (a *api) audits() []auditRow {
	a.t.Helper()
	rows, err := a.pool.Query(a.ctx, `SELECT actor_id, action, target, detail::text FROM audit_logs ORDER BY id`)
	require.NoError(a.t, err)
	defer rows.Close()
	var out []auditRow
	for rows.Next() {
		var r auditRow
		require.NoError(a.t, rows.Scan(&r.actor, &r.action, &r.target, &r.detail))
		out = append(out, r)
	}
	require.NoError(a.t, rows.Err())
	return out
}

// Every network and tariff write made through the API is audited with its
// actor, in the transaction of the change, and never with a secret.
func TestNetworkAndTariffWrites_Audited(t *testing.T) {
	a := newAPI(t)
	tok := a.admin()
	var actor uuid.UUID
	require.NoError(t, a.pool.QueryRow(a.ctx, `SELECT id FROM users WHERE role = 'super_admin'`).Scan(&actor))

	must := func(status int, r resp) map[string]any {
		t.Helper()
		require.Equal(t, status, r.status, "%s", r.raw)
		return r.data()
	}
	org := must(201, a.do(http.MethodPost, "/api/v1/admin/organizations", tok, map[string]any{
		"name": "Audit Hotel", "kind": "partner", "city": "Kigali",
		"agreement": map[string]any{"model": "revenue_share", "revenue_share_bps": 3000,
			"energy_buy_price_rwf_kwh": 150, "host_fee_per_session_rwf": 0}}))
	orgID := org["id"].(string)
	must(200, a.do(http.MethodPatch, "/api/v1/admin/organizations/"+orgID, tok, map[string]any{"city": "Musanze"}))
	st := must(201, a.do(http.MethodPost, "/api/v1/admin/stations", tok, map[string]any{
		"organization_id": orgID, "name": "Lobby", "lat": -1.95, "lng": 30.06}))
	stID := st["id"].(string)
	must(200, a.do(http.MethodPatch, "/api/v1/admin/stations/"+stID, tok, map[string]any{"enabled": false}))
	created := must(201, a.do(http.MethodPost, "/api/v1/admin/chargers", tok, map[string]any{
		"station_id": stID, "identity": "AUDIT-01", "protocol": "ocpp1.6", "rated_kw": 7}))
	ch := created["charger"].(map[string]any)
	chID := ch["id"].(string)
	password1 := created["ocpp_password"].(string)
	must(200, a.do(http.MethodPatch, "/api/v1/admin/chargers/"+chID, tok, map[string]any{"protocol": "ocpp2.0.1"}))
	rotated := must(200, a.do(http.MethodPost, "/api/v1/admin/chargers/"+chID+"/credentials/rotate", tok, nil))
	password2 := rotated["ocpp_password"].(string)
	cn := must(201, a.do(http.MethodPost, "/api/v1/admin/connectors", tok, map[string]any{
		"charger_id": chID, "connector_no": 1, "type": "GBT_AC"}))
	cnID := cn["id"].(string)
	must(200, a.do(http.MethodPatch, "/api/v1/admin/connectors/"+cnID, tok, map[string]any{"enabled": false}))
	tf := must(201, a.do(http.MethodPost, "/api/v1/admin/tariffs", tok, map[string]any{
		"name": "Hotel", "scope": "organization", "target_id": orgID}))
	tfID := tf["id"].(string)
	must(200, a.do(http.MethodPatch, "/api/v1/admin/tariffs/"+tfID, tok, map[string]any{"name": "Hotel rate"}))
	v := must(201, a.do(http.MethodPost, "/api/v1/admin/tariffs/"+tfID+"/versions", tok, map[string]any{
		"sell_per_kwh": 350, "vat_bps": 1800, "max_session_minutes": 240, "max_session_wh": 60000}))
	must(200, a.do(http.MethodPatch, "/api/v1/admin/tariffs/"+tfID+"/versions/"+v["id"].(string), tok,
		map[string]any{"valid_to": "2099-01-01T00:00:00Z"}))
	must(201, a.do(http.MethodPost, "/api/v1/admin/organizations/"+orgID+"/agreements", tok, map[string]any{
		"model": "revenue_share", "revenue_share_bps": 2500, "energy_buy_price_rwf_kwh": 150, "host_fee_per_session_rwf": 0}))

	got := map[string]string{}
	for _, r := range a.audits() {
		require.NotNil(t, r.actor, r.action)
		assert.Equal(t, actor, *r.actor, r.action)
		for _, secret := range []string{password1, password2, "password", "hash"} {
			assert.NotContains(t, r.detail, secret, r.action)
		}
		var d map[string]any
		require.NoError(t, json.Unmarshal([]byte(r.detail), &d))
		got[r.action] = r.target
	}
	assert.Equal(t, map[string]string{
		"organization.create":        "organization:" + orgID,
		"organization.update":        "organization:" + orgID,
		"station.create":             "station:" + stID,
		"station.update":             "station:" + stID,
		"charger.create":             "charger:" + chID,
		"charger.update":             "charger:" + chID,
		"charger.credentials_rotate": "charger:" + chID,
		"connector.create":           "connector:" + cnID,
		"connector.update":           "connector:" + cnID,
		"tariff.create":              "tariff:" + tfID,
		"tariff.update":              "tariff:" + tfID,
		"tariff.version_add":         "tariff:" + tfID,
		"tariff.version_close":       "tariff:" + tfID,
		"agreement.create":           "organization:" + orgID,
	}, got)
}

// A refused write leaves no audit row; system writes (no actor: the seed)
// are not audited.
func TestNetworkWrites_RefusedOrSystemNotAudited(t *testing.T) {
	a := newAPI(t)
	f := a.fixture("System Hotel") // through the service, without an actor
	assert.Empty(t, a.audits())
	other := a.user(identity.RoleOperationsManager, nil)
	r := a.do(http.MethodPatch, "/api/v1/admin/stations/"+uuid.NewString(), other, map[string]any{"name": "x"})
	assert.Equal(t, http.StatusNotFound, r.status)
	r = a.do(http.MethodPatch, "/api/v1/admin/chargers/"+f.charger.ID.String(), other, map[string]any{"rated_kw": -1})
	assert.Equal(t, http.StatusBadRequest, r.status)
	_, err := a.svc.UpdateStation(a.ctx, stations.ScopeOrg(uuid.New()), f.station.ID, stations.StationPatch{Name: ptr("y")})
	assert.ErrorIs(t, err, stations.ErrNotFound)
	for _, row := range a.audits() {
		assert.False(t, strings.HasSuffix(row.action, ".update"), "refused update audited: %v", row)
	}
	assert.Empty(t, a.audits())
}
