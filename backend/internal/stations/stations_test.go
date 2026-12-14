package stations_test

import (
	"encoding/json"
	"math"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/stations"
)

func TestStationCreate_ValidatesCoordinates(t *testing.T) {
	a := newAPI(t)
	f := a.fixture("Coord Org")
	tok := a.admin()

	base := func() map[string]any {
		return map[string]any{"organization_id": f.org.ID, "name": "New", "lat": -1.95, "lng": 30.06}
	}
	for _, c := range []struct {
		name string
		mut  func(map[string]any)
	}{
		{"lat too high", func(m map[string]any) { m["lat"] = 91 }},
		{"lat too low", func(m map[string]any) { m["lat"] = -90.0001 }},
		{"lng too high", func(m map[string]any) { m["lng"] = 180.5 }},
		{"lng too low", func(m map[string]any) { m["lng"] = -181 }},
		{"lat missing", func(m map[string]any) { delete(m, "lat") }},
		{"lng missing", func(m map[string]any) { delete(m, "lng") }},
		{"lat null", func(m map[string]any) { m["lat"] = nil }},
		{"lat text", func(m map[string]any) { m["lat"] = "north" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			body := base()
			c.mut(body)
			r := a.do(http.MethodPost, "/api/v1/admin/stations", tok, body)
			assert.Equal(t, http.StatusBadRequest, r.status, "%s", r.raw)
			assert.Contains(t, []string{"validation_error", "bad_request"}, r.code())
		})
	}

	// JSON cannot carry NaN or Inf; the service (used by the seed) refuses them.
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		_, err := a.svc.CreateStation(a.ctx, stations.ScopeAll(), stations.StationInput{
			OrganizationID: f.org.ID, Name: "NaN", Lat: ptr(bad), Lng: ptr(30.0)})
		var ve *stations.ValidationError
		require.ErrorAs(t, err, &ve)
		assert.Equal(t, "lat", ve.Field)
		_, err = a.svc.CreateStation(a.ctx, stations.ScopeAll(), stations.StationInput{
			OrganizationID: f.org.ID, Name: "NaN", Lat: ptr(1.0), Lng: ptr(bad)})
		require.ErrorAs(t, err, &ve)
		assert.Equal(t, "lng", ve.Field)
	}

	// Edges are valid.
	body := base()
	body["lat"], body["lng"] = -90, 180
	r := a.do(http.MethodPost, "/api/v1/admin/stations", tok, body)
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	assert.EqualValues(t, -90, r.data()["lat"])
	assert.EqualValues(t, 180, r.data()["lng"])

	// Updates are validated too.
	id := r.data()["id"].(string)
	r = a.do(http.MethodPatch, "/api/v1/admin/stations/"+id, tok, map[string]any{"lat": 100})
	assert.Equal(t, http.StatusBadRequest, r.status)
	assert.Equal(t, "validation_error", r.code())
}

func TestStationCreate_FieldsAndOpeningHours(t *testing.T) {
	a := newAPI(t)
	f := a.fixture("Hours Org")
	tok := a.admin()

	r := a.do(http.MethodPost, "/api/v1/admin/stations", tok, map[string]any{
		"organization_id": f.org.ID, "name": "  Lobby  ", "address": "KN 3 Ave", "description": "Basement",
		"lat": -1.95, "lng": 30.06, "amenities": []string{"wifi", " cafe ", "wifi"},
		"opening_hours": map[string]any{
			"mon": map[string]string{"open": "08:00", "close": "22:00"},
			"sun": "closed",
		},
	})
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	d := r.data()
	assert.Equal(t, "Lobby", d["name"])
	assert.Equal(t, "KN 3 Ave", d["address"])
	assert.Equal(t, []any{"wifi", "cafe"}, d["amenities"], "trimmed and de-duplicated")
	assert.Equal(t, true, d["enabled"])
	hours, _ := json.Marshal(d["opening_hours"])
	assert.JSONEq(t, `{"mon":{"open":"08:00","close":"22:00"},"sun":"closed"}`, string(hours))

	r = a.do(http.MethodPost, "/api/v1/admin/stations", tok, map[string]any{
		"organization_id": f.org.ID, "name": "Always", "lat": -1.95, "lng": 30.06,
		"opening_hours": map[string]any{"24h": true}})
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	hours, _ = json.Marshal(r.data()["opening_hours"])
	assert.JSONEq(t, `{"24h":true}`, string(hours))

	for name, bad := range map[string]any{
		"unknown day":       map[string]any{"funday": "closed"},
		"bad time":          map[string]any{"mon": map[string]string{"open": "8am", "close": "22:00"}},
		"hour 25":           map[string]any{"mon": map[string]string{"open": "25:00", "close": "26:00"}},
		"close before open": map[string]any{"mon": map[string]string{"open": "22:00", "close": "08:00"}},
		"missing close":     map[string]any{"mon": map[string]string{"open": "08:00"}},
		"extra key":         map[string]any{"mon": map[string]string{"open": "08:00", "close": "09:00", "x": "1"}},
		"24h with days":     map[string]any{"24h": true, "mon": "closed"},
		"24h false":         map[string]any{"24h": false},
		"string day":        map[string]any{"mon": "open"},
		"empty":             map[string]any{},
		"not an object":     []string{"mon"},
	} {
		t.Run(name, func(t *testing.T) {
			r := a.do(http.MethodPost, "/api/v1/admin/stations", tok, map[string]any{
				"organization_id": f.org.ID, "name": "Bad hours " + name, "lat": -1.95, "lng": 30.06, "opening_hours": bad})
			assert.Equal(t, http.StatusBadRequest, r.status, "%s", r.raw)
			assert.Equal(t, "validation_error", r.code())
			assert.Contains(t, r.message(), "opening_hours")
		})
	}

	// Name is unique per organization; unknown organization is refused.
	r = a.do(http.MethodPost, "/api/v1/admin/stations", tok, map[string]any{
		"organization_id": f.org.ID, "name": "Lobby", "lat": -1.95, "lng": 30.06})
	assert.Equal(t, http.StatusConflict, r.status, "%s", r.raw)
	r = a.do(http.MethodPost, "/api/v1/admin/stations", tok, map[string]any{
		"organization_id": uuid.New(), "name": "Ghost", "lat": -1.95, "lng": 30.06})
	assert.Equal(t, http.StatusBadRequest, r.status, "%s", r.raw)
	assert.Equal(t, "validation_error", r.code())
	r = a.do(http.MethodPost, "/api/v1/admin/stations", tok, map[string]any{
		"organization_id": f.org.ID, "name": "", "lat": -1.95, "lng": 30.06})
	assert.Equal(t, http.StatusBadRequest, r.status)
	r = a.do(http.MethodPost, "/api/v1/admin/stations", tok, "not json")
	assert.Equal(t, http.StatusBadRequest, r.status)
}

func TestDisableNotDelete(t *testing.T) {
	a := newAPI(t)
	f := a.fixture("Disable Org")
	tok := a.admin()

	for _, path := range []string{
		"/api/v1/admin/stations/" + f.station.ID.String(),
		"/api/v1/admin/chargers/" + f.charger.ID.String(),
		"/api/v1/admin/connectors/" + f.connector.ID.String(),
		"/api/v1/admin/organizations/" + f.org.ID.String(),
	} {
		r := a.do(http.MethodDelete, path, tok, nil)
		assert.Contains(t, []int{http.StatusNotFound, http.StatusMethodNotAllowed}, r.status, "no DELETE on %s", path)

		r = a.do(http.MethodPatch, path, tok, map[string]any{"enabled": false})
		require.Equal(t, http.StatusOK, r.status, "%s: %s", path, r.raw)
		assert.Equal(t, false, r.data()["enabled"])

		r = a.do(http.MethodGet, path, tok, nil)
		require.Equal(t, http.StatusOK, r.status, "a disabled row is still readable")
		assert.Equal(t, false, r.data()["enabled"])

		r = a.do(http.MethodPatch, path, tok, map[string]any{"enabled": true})
		require.Equal(t, http.StatusOK, r.status)
		assert.Equal(t, true, r.data()["enabled"])
	}

	var n int
	require.NoError(t, a.pool.QueryRow(a.ctx, `SELECT count(*) FROM stations WHERE id = $1`, f.station.ID).Scan(&n))
	assert.Equal(t, 1, n)
}

func TestStationListAndPagination(t *testing.T) {
	a := newAPI(t)
	f1 := a.fixture("List One")
	a.fixture("List Two")
	tok := a.admin()

	r := a.do(http.MethodGet, "/api/v1/admin/stations?limit=1", tok, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Len(t, r.list(), 1)
	assert.EqualValues(t, 2, r.meta()["total"])
	assert.EqualValues(t, 1, r.meta()["limit"])

	r = a.do(http.MethodGet, "/api/v1/admin/stations?organization_id="+f1.org.ID.String(), tok, nil)
	require.Equal(t, http.StatusOK, r.status)
	require.Len(t, r.list(), 1)
	assert.Equal(t, f1.station.ID.String(), r.list()[0].(map[string]any)["id"])

	r = a.do(http.MethodGet, "/api/v1/admin/stations?limit=0", tok, nil)
	assert.Equal(t, http.StatusBadRequest, r.status)
	r = a.do(http.MethodGet, "/api/v1/admin/stations?organization_id=nope", tok, nil)
	assert.Equal(t, http.StatusBadRequest, r.status)
	r = a.do(http.MethodGet, "/api/v1/admin/stations/not-a-uuid", tok, nil)
	assert.Equal(t, http.StatusNotFound, r.status)
}
