package stations_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// User input never yields a 500: strict bodies, power at least 0.01 kW
// (numeric(7, 2) would round 0.001 to 0 and trip the check constraint), and
// names counted in characters, not bytes.
func TestStrictBodiesAndInputBounds(t *testing.T) {
	a := newAPI(t)
	f := a.fixture("Strict Hotel")
	tok := a.admin()
	charger := func(extra map[string]any) resp {
		b := map[string]any{"station_id": f.station.ID, "identity": "STRICT-01", "protocol": "ocpp1.6", "rated_kw": 7}
		for k, v := range extra {
			b[k] = v
		}
		return a.do(http.MethodPost, "/api/v1/admin/chargers", tok, b)
	}

	for _, kw := range []float64{0.001, 0.004} {
		r := charger(map[string]any{"rated_kw": kw})
		assert.Equal(t, http.StatusBadRequest, r.status, "rated_kw %v: %s", kw, r.raw)
		r = charger(map[string]any{"rated_kw": 7, "connectors": []map[string]any{{"connector_no": 1, "type": "GBT_AC", "max_power_kw": kw}}})
		assert.Equal(t, http.StatusBadRequest, r.status, "max_power_kw %v: %s", kw, r.raw)
	}

	r := charger(map[string]any{"rated_kw": 7, "colour": "green"})
	assert.Equal(t, http.StatusBadRequest, r.status)
	assert.Equal(t, "invalid_body", r.code())

	r = a.do(http.MethodPost, "/api/v1/admin/stations", tok, `{"organization_id": "`+f.org.ID.String()+`", "name": "X", "lat": 1, "lng": 2} trailing`)
	assert.Equal(t, http.StatusBadRequest, r.status)
	assert.Equal(t, "invalid_body", r.code())

	r = a.do(http.MethodPatch, "/api/v1/admin/stations/"+f.station.ID.String(), tok, `{"nmae": "typo"}`)
	assert.Equal(t, http.StatusBadRequest, r.status)
	assert.Equal(t, "invalid_body", r.code())

	r = a.do(http.MethodPost, "/api/v1/admin/tariffs", tok, `{"name": "T", "scope": "station", "target_id": "`+f.station.ID.String()+`", "extra": 1}`)
	assert.Equal(t, http.StatusBadRequest, r.status)
	assert.Equal(t, "invalid_body", r.code())

	// 120 two-byte characters fit; 121 do not.
	r = charger(map[string]any{"name": strings.Repeat("é", 120)})
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	ch := r.data()["charger"].(map[string]any)
	r = a.do(http.MethodPatch, "/api/v1/admin/chargers/"+ch["id"].(string), tok, map[string]any{"name": strings.Repeat("é", 121)})
	assert.Equal(t, http.StatusBadRequest, r.status)
	assert.Equal(t, "validation_error", r.code())
	r = a.do(http.MethodPatch, "/api/v1/admin/chargers/"+ch["id"].(string), tok, map[string]any{"name": strings.Repeat("ü", 120)})
	assert.Equal(t, http.StatusOK, r.status, "%s", r.raw)
}
