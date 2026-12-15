package stations_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/stations"
	"github.com/enebula/charge/internal/tariff"
)

// Kigali city centre; test stations sit at real distances from it.
const kgLat, kgLng = -1.9441, 30.0619

func (a *api) org(name string) stations.Organization {
	a.t.Helper()
	o, err := a.svc.CreateOrganization(a.ctx, stations.OrganizationInput{Name: name, Kind: "partner", City: "Kigali"}, nil)
	require.NoError(a.t, err)
	return o
}

// site creates a station with one charger (rated 7 kW unless a connector
// says otherwise) and the given connectors (one GBT_AC when none).
func (a *api) site(org uuid.UUID, name string, lat, lng float64, conns ...stations.ConnectorInput) (stations.Station, stations.Charger) {
	a.t.Helper()
	st, err := a.svc.CreateStation(a.ctx, stations.ScopeAll(), stations.StationInput{
		OrganizationID: org, Name: name, Address: name + " Road, Kigali", Lat: &lat, Lng: &lng,
	})
	require.NoError(a.t, err)
	if len(conns) == 0 {
		conns = []stations.ConnectorInput{{ConnectorNo: 1, Type: stations.ConnectorGBTAC}}
	}
	a.seq++
	ch, _, err := a.svc.CreateCharger(a.ctx, stations.ScopeAll(), stations.ChargerInput{
		StationID: st.ID, Identity: fmt.Sprintf("SITE-%03d", a.seq), Protocol: "ocpp1.6", IsSimulated: true,
		RatedKW: 7, Connectors: conns,
	})
	require.NoError(a.t, err)
	return st, ch
}

// live marks a charger connected and seen ago, and its connectors with status.
func (a *api) live(ch stations.Charger, ago time.Duration, connected bool, status string) {
	a.t.Helper()
	_, err := a.pool.Exec(a.ctx, `UPDATE chargers SET connected = $2, last_seen_at = now() - make_interval(secs => $3) WHERE id = $1`,
		ch.ID, connected, ago.Seconds())
	require.NoError(a.t, err)
	_, err = a.pool.Exec(a.ctx, `UPDATE connectors SET ocpp_status = $2, status_updated_at = now() WHERE charger_id = $1`, ch.ID, status)
	require.NoError(a.t, err)
}

// price gives a station a tariff selling at sell RWF/kWh.
func (a *api) price(station uuid.UUID, sell int64) {
	a.t.Helper()
	tf, err := a.tf.CreateTariff(a.ctx, tariff.TariffInput{Name: "T", Scope: tariff.ScopeStation, TargetID: station})
	require.NoError(a.t, err)
	_, err = a.tf.AddVersion(a.ctx, tf.ID, tariff.VersionInput{SellPerKWh: sell, VATBps: 1800, MaxSessionMinutes: 240, MaxSessionWh: 100_000})
	require.NoError(a.t, err)
}

func (a *api) discover(query string) resp {
	a.t.Helper()
	return a.do(http.MethodGet, "/api/v1/stations?"+query, "", nil)
}

func names(r resp) []string {
	out := []string{}
	for _, it := range r.list() {
		out = append(out, it.(map[string]any)["name"].(string))
	}
	return out
}

func near(lat, lng float64, rest string) string {
	q := url.Values{}
	q.Set("lat", fmt.Sprint(lat))
	q.Set("lng", fmt.Sprint(lng))
	s := q.Encode()
	if rest != "" {
		s += "&" + rest
	}
	return s
}

func TestNearby_InvalidCoordinates400(t *testing.T) {
	a := newAPI(t)
	for _, tc := range []struct{ query, code string }{
		{"lat=91&lng=30", "invalid_location"},
		{"lat=-90.5&lng=30", "invalid_location"},
		{"lat=-1&lng=181", "invalid_location"},
		{"lat=NaN&lng=30", "invalid_location"},
		{"lat=1&lng=Inf", "invalid_location"},
		{"lat=-Inf&lng=1", "invalid_location"},
		{"lat=abc&lng=30", "invalid_location"},
		{"lat=&lng=30", "invalid_location"},
		{"lat=-1.9", "invalid_location"},
		{"lng=30.0", "invalid_location"},
		{"lat=-1.9&lng=30&radius_km=500", "invalid_radius"},
		{"lat=-1.9&lng=30&radius_km=200.5", "invalid_radius"},
		{"lat=-1.9&lng=30&radius_km=0", "invalid_radius"},
		{"lat=-1.9&lng=30&radius_km=-3", "invalid_radius"},
		{"lat=-1.9&lng=30&radius_km=NaN", "invalid_radius"},
		{"lat=-1.9&lng=30&radius_km=ten", "invalid_radius"},
		{"radius_km=500", "invalid_radius"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			r := a.discover(tc.query)
			assert.Equal(t, http.StatusBadRequest, r.status, "%s", r.raw)
			assert.Equal(t, tc.code, r.code())
		})
	}
	r := a.discover("lat=-1.9&lng=30&radius_km=200")
	assert.Equal(t, http.StatusOK, r.status, "200 km is the maximum, allowed")
}

func TestNearby_NoLocation_AlphabeticalWithoutDistance(t *testing.T) {
	a := newAPI(t)
	o := a.org("Alpha Org")
	a.site(o.ID, "Charlie", kgLat, kgLng)
	a.site(o.ID, "Alpha", kgLat+1, kgLng)
	a.site(o.ID, "Bravo", kgLat-1, kgLng)

	r := a.discover("")
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, []string{"Alpha", "Bravo", "Charlie"}, names(r))
	for _, it := range r.list() {
		_, has := it.(map[string]any)["distance_m"]
		assert.False(t, has, "no distance without a location")
	}
	assert.EqualValues(t, 3, r.meta()["total"])
}

func TestNearby_WithLocation_SortedByDistanceWithinRadius(t *testing.T) {
	a := newAPI(t)
	o := a.org("Dist Org")
	a.site(o.ID, "Ten km", kgLat, kgLng+0.09)
	a.site(o.ID, "One km", kgLat, kgLng+0.009)
	a.site(o.ID, "Huye", -2.5967, 29.7390) // ~81 km
	a.site(o.ID, "Five km", kgLat+0.045, kgLng)

	r := a.discover(near(kgLat, kgLng, ""))
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, []string{"One km", "Five km", "Ten km"}, names(r), "default radius 25 km")
	prev := -1.0
	for _, it := range r.list() {
		d, ok := it.(map[string]any)["distance_m"].(float64)
		require.True(t, ok)
		assert.Equal(t, float64(int64(d)), d, "whole metres")
		assert.GreaterOrEqual(t, d, prev)
		prev = d
	}
	assert.InDelta(t, 1000, r.list()[0].(map[string]any)["distance_m"], 15)

	r = a.discover(near(kgLat, kgLng, "radius_km=100"))
	assert.Equal(t, []string{"One km", "Five km", "Ten km", "Huye"}, names(r))
	r = a.discover(near(kgLat, kgLng, "radius_km=2"))
	assert.Equal(t, []string{"One km"}, names(r))
}

func TestAvailableNowFilter_ExcludesUnverified(t *testing.T) {
	a := newAPI(t)
	o := a.org("Avail Org")
	_, notConnected := a.site(o.ID, "Not connected", kgLat, kgLng)
	_, stale := a.site(o.ID, "Stale", kgLat, kgLng)
	_, verified := a.site(o.ID, "Verified", kgLat, kgLng)
	_, charging := a.site(o.ID, "Charging", kgLat, kgLng)
	_, unknown := a.site(o.ID, "Unknown status", kgLat, kgLng)
	_, maint := a.site(o.ID, "Maintenance", kgLat, kgLng)
	a.live(notConnected, time.Second, false, "Available")
	a.live(stale, 5*time.Minute, true, "Available")
	a.live(verified, 5*time.Second, true, "Available")
	a.live(charging, 5*time.Second, true, "Charging")
	a.live(unknown, 5*time.Second, true, "Bogus")
	a.live(maint, 5*time.Second, true, "Available")
	_, err := a.pool.Exec(a.ctx, `INSERT INTO maintenance_records (charger_id, title) VALUES ($1, 'cable')`, maint.ID)
	require.NoError(t, err)

	r := a.discover("available_now=true")
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, []string{"Verified"}, names(r))
	assert.EqualValues(t, 1, r.meta()["total"])

	all := a.discover("")
	statuses := map[string]string{}
	verifiedFlags := map[string]bool{}
	for _, it := range all.list() {
		st := it.(map[string]any)
		cn := st["connectors"].([]any)[0].(map[string]any)
		statuses[st["name"].(string)] = cn["status"].(string)
		verifiedFlags[st["name"].(string)] = st["status_verified"].(bool)
	}
	assert.Equal(t, map[string]string{
		"Not connected": "offline", "Stale": "offline", "Verified": "available", "Charging": "charging",
		"Unknown status": "unavailable", "Maintenance": "unavailable",
	}, statuses)
	assert.False(t, verifiedFlags["Not connected"])
	assert.False(t, verifiedFlags["Stale"])
	assert.True(t, verifiedFlags["Verified"])

	r = a.discover("available_now=maybe")
	assert.Equal(t, http.StatusBadRequest, r.status)
}

func TestDiscovery_ConnectorTypeAndMinKW(t *testing.T) {
	a := newAPI(t)
	o := a.org("Type Org")
	a.site(o.ID, "AC Hotel", kgLat, kgLng, stations.ConnectorInput{ConnectorNo: 1, Type: stations.ConnectorGBTAC})
	a.site(o.ID, "DC Hub", kgLat, kgLng,
		stations.ConnectorInput{ConnectorNo: 1, Type: stations.ConnectorCCS2, MaxPowerKW: ptr(60.0)},
		stations.ConnectorInput{ConnectorNo: 2, Type: stations.ConnectorType2, MaxPowerKW: ptr(22.0)})

	assert.Equal(t, []string{"DC Hub"}, names(a.discover("connector_type=CCS2")))
	assert.Equal(t, []string{"AC Hotel"}, names(a.discover("connector_type=GBT_AC")))
	assert.Equal(t, []string{"DC Hub"}, names(a.discover("min_kw=50")))
	assert.Equal(t, []string{"AC Hotel", "DC Hub"}, names(a.discover("min_kw=7")))
	assert.Empty(t, names(a.discover("connector_type=TYPE2&min_kw=50")), "one connector must meet every connector filter")

	dc := a.discover("connector_type=CCS2").list()[0].(map[string]any)
	assert.EqualValues(t, 60, dc["max_power_kw"])
	assert.ElementsMatch(t, []any{"CCS2", "TYPE2"}, dc["connector_types"])

	for _, q := range []string{"connector_type=TESLA", "connector_type=", "min_kw=-1", "min_kw=NaN", "min_kw=abc"} {
		r := a.discover(q)
		assert.Equal(t, http.StatusBadRequest, r.status, q)
	}
}

func TestDiscovery_MaxPriceAndNullPrice(t *testing.T) {
	a := newAPI(t)
	o := a.org("Price Org")
	cheap, _ := a.site(o.ID, "Cheap", kgLat, kgLng)
	pricey, _ := a.site(o.ID, "Pricey", kgLat, kgLng)
	a.site(o.ID, "Unpriced", kgLat, kgLng)
	a.price(cheap.ID, 300)
	a.price(pricey.ID, 500)

	assert.Equal(t, []string{"Cheap"}, names(a.discover("max_price=400")))
	assert.Equal(t, []string{"Cheap", "Pricey"}, names(a.discover("max_price=500")))
	assert.Empty(t, names(a.discover("max_price=0")))

	all := a.discover("")
	prices := map[string]any{}
	for _, it := range all.list() {
		st := it.(map[string]any)
		cn := st["connectors"].([]any)[0].(map[string]any)
		v, present := cn["price_per_kwh"]
		require.True(t, present, "price_per_kwh is always present")
		prices[st["name"].(string)] = v
	}
	assert.Equal(t, map[string]any{"Cheap": 300.0, "Pricey": 500.0, "Unpriced": nil}, prices)

	for _, q := range []string{"max_price=-1", "max_price=1.5", "max_price=abc"} {
		assert.Equal(t, http.StatusBadRequest, a.discover(q).status, q)
	}
}

func TestDiscovery_TextSearchEscapesWildcards(t *testing.T) {
	a := newAPI(t)
	o := a.org("Text Org")
	a.site(o.ID, "100% Green", kgLat, kgLng)
	a.site(o.ID, "Under_Score Hub", kgLat, kgLng)
	a.site(o.ID, "Plain", kgLat, kgLng)
	slash, _ := a.site(o.ID, "Slash", kgLat, kgLng)
	addr := `Back\slash Rd`
	_, err := a.svc.UpdateStation(a.ctx, stations.ScopeAll(), slash.ID, stations.StationPatch{Address: &addr})
	require.NoError(t, err)

	q := func(s string) []string { return names(a.discover("q=" + url.QueryEscape(s))) }
	assert.Equal(t, []string{"100% Green"}, q("%"))
	assert.Equal(t, []string{"Under_Score Hub"}, q("_"))
	assert.Equal(t, []string{"Slash"}, q(`\`))
	assert.Equal(t, []string{"100% Green"}, q("GREEN"), "case-insensitive")
	assert.Equal(t, []string{"Plain"}, q("plain road"), "address matches too")
	assert.Equal(t, http.StatusOK, a.discover("q="+strings.Repeat("a", 100)).status)
	r := a.discover("q=" + strings.Repeat("a", 101))
	assert.Equal(t, http.StatusBadRequest, r.status)
}

func TestDiscovery_PaginationTotalAfterFiltering(t *testing.T) {
	a := newAPI(t)
	o := a.org("Page Org")
	for i := 1; i <= 5; i++ {
		a.site(o.ID, fmt.Sprintf("Station %d", i), kgLat, kgLng)
	}
	a.site(o.ID, "Fast", kgLat, kgLng, stations.ConnectorInput{ConnectorNo: 1, Type: stations.ConnectorCCS2})

	r := a.discover("limit=2&offset=2")
	require.Equal(t, http.StatusOK, r.status)
	assert.Equal(t, []string{"Station 2", "Station 3"}, names(r))
	assert.Equal(t, map[string]any{"total": 6.0, "limit": 2.0, "offset": 2.0}, r.meta())

	r = a.discover("connector_type=GBT_AC&limit=2&offset=4")
	assert.Equal(t, []string{"Station 5"}, names(r))
	assert.EqualValues(t, 5, r.meta()["total"], "total counts after filtering")

	r = a.discover("limit=1000")
	assert.EqualValues(t, 100, r.meta()["limit"], "capped")
	assert.Equal(t, http.StatusBadRequest, a.discover("limit=0").status)
}

func TestDiscovery_DisabledHidden(t *testing.T) {
	a := newAPI(t)
	o := a.org("Hide Org")
	visible, ch := a.site(o.ID, "Visible", kgLat, kgLng,
		stations.ConnectorInput{ConnectorNo: 1, Type: stations.ConnectorGBTAC},
		stations.ConnectorInput{ConnectorNo: 2, Type: stations.ConnectorCCS2})
	off := false
	_, err := a.svc.UpdateConnector(a.ctx, stations.ScopeAll(), ch.Connectors[1].ID, stations.ConnectorPatch{Enabled: &off})
	require.NoError(t, err)
	hidden, _ := a.site(o.ID, "Hidden", kgLat, kgLng)
	_, err = a.svc.UpdateStation(a.ctx, stations.ScopeAll(), hidden.ID, stations.StationPatch{Enabled: &off})
	require.NoError(t, err)
	gone := a.org("Gone Org")
	goneSt, _ := a.site(gone.ID, "Org disabled", kgLat, kgLng)
	_, err = a.svc.UpdateOrganization(a.ctx, stations.ScopeAll(), gone.ID, stations.OrganizationPatch{Enabled: &off})
	require.NoError(t, err)

	for _, q := range []string{"", near(kgLat, kgLng, "")} {
		r := a.discover(q)
		assert.Equal(t, []string{"Visible"}, names(r), q)
		conns := r.list()[0].(map[string]any)["connectors"].([]any)
		assert.Len(t, conns, 1, "the disabled connector is not listed")
		assert.NotContains(t, a.discover("connector_type=CCS2").raw, []byte("Visible"))
	}
	assert.Equal(t, http.StatusOK, a.do(http.MethodGet, "/api/v1/stations/"+visible.ID.String(), "", nil).status)
	for _, id := range []string{hidden.ID.String(), goneSt.ID.String(), uuid.NewString(), "not-a-uuid"} {
		r := a.do(http.MethodGet, "/api/v1/stations/"+id, "", nil)
		assert.Equal(t, http.StatusNotFound, r.status, id)
		assert.Equal(t, "not_found", r.code())
	}
}

// forbiddenKeys may never appear as (part of) a key in public payloads.
var forbiddenKeys = []string{"ocpp", "password", "hash", "token", "identity", "credential", "secret"}

// assertNoSecrets walks every key of a decoded JSON value.
func assertNoSecrets(t *testing.T, v any, path string) {
	t.Helper()
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			for _, bad := range forbiddenKeys {
				assert.NotContains(t, strings.ToLower(k), bad, "key %s.%s", path, k)
			}
			assertNoSecrets(t, child, path+"."+k)
		}
	case []any:
		for i, child := range x {
			assertNoSecrets(t, child, fmt.Sprintf("%s[%d]", path, i))
		}
	}
}

func TestDiscovery_CardShapeAndNoSecrets(t *testing.T) {
	a := newAPI(t)
	o := a.org("Card Org")
	st, ch := a.site(o.ID, "Card Station", kgLat, kgLng,
		stations.ConnectorInput{ConnectorNo: 1, Type: stations.ConnectorGBTAC},
		stations.ConnectorInput{ConnectorNo: 2, Type: stations.ConnectorCCS2, MaxPowerKW: ptr(40.0)})
	a.live(ch, time.Second, true, "Available")
	_, err := a.svc.UpdateStation(a.ctx, stations.ScopeAll(), st.ID, stations.StationPatch{
		OpeningHours: json.RawMessage(`{"24h": true}`), Amenities: &[]string{"wifi", "cafe"}})
	require.NoError(t, err)
	_, err = a.svc.UpdateCharger(a.ctx, stations.ScopeAll(), ch.ID, stations.ChargerPatch{Name: ptr("Parking charger 1")})
	require.NoError(t, err)
	a.price(st.ID, 350)

	list := a.discover(near(kgLat, kgLng, ""))
	detail := a.do(http.MethodGet, "/api/v1/stations/"+st.ID.String(), "", nil)
	require.Equal(t, http.StatusOK, detail.status, "%s", detail.raw)

	for name, card := range map[string]map[string]any{"list": list.list()[0].(map[string]any), "detail": detail.data()} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, st.ID.String(), card["id"])
			assert.Equal(t, "Card Station", card["name"])
			assert.Equal(t, "Card Station Road, Kigali", card["address"])
			assert.Equal(t, "Card Org", card["operator"])
			assert.Equal(t, map[string]any{"24h": true}, card["opening_hours"])
			assert.Equal(t, true, card["is_open_now"])
			assert.Equal(t, []any{"wifi", "cafe"}, card["amenities"])
			assert.Equal(t, []any{}, card["photos"])
			assert.EqualValues(t, 2, card["available_connectors"])
			assert.EqualValues(t, 40, card["max_power_kw"])
			assert.ElementsMatch(t, []any{"GBT_AC", "CCS2"}, card["connector_types"])
			assert.Equal(t, false, card["reservation_available"])
			assert.Equal(t, true, card["status_verified"])
			cn := card["connectors"].([]any)[0].(map[string]any)
			assert.Equal(t, map[string]any{
				"id": ch.Connectors[0].ID.String(), "charger_label": "Parking charger 1", "number": 1.0, "type": "GBT_AC", "max_power_kw": 7.0,
				"status": "available", "price_per_kwh": 350.0, "simulated": true,
			}, cn)
			assertNoSecrets(t, card, name)
			for _, k := range []string{"estimated_available_at", "available_at", "eta"} {
				_, has := card[k]
				assert.False(t, has, k)
			}
		})
	}
	_, has := list.list()[0].(map[string]any)["distance_m"]
	assert.True(t, has)
	assert.NotContains(t, string(list.raw), ch.Identity, "the charger identity is not public")
	assert.NotContains(t, string(detail.raw), ch.Identity)
	assert.NotContains(t, string(detail.raw), "Available", "raw OCPP status strings are never exposed")

	// Unknown opening hours: is_open_now is null.
	other, _ := a.site(o.ID, "No Hours", kgLat, kgLng)
	d := a.do(http.MethodGet, "/api/v1/stations/"+other.ID.String(), "", nil).data()
	v, present := d["is_open_now"]
	assert.True(t, present)
	assert.Nil(t, v)
}

func TestIsOpenAt_KigaliTime(t *testing.T) {
	h, err := stations.ParseOpeningHours(json.RawMessage(`{"mon": {"open": "08:00", "close": "22:00"}, "tue": "closed"}`))
	require.NoError(t, err)
	// Monday 2026-12-14; Kigali is UTC+2.
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 12, day, hour, minute, 0, 0, time.UTC) }
	for _, tc := range []struct {
		name string
		at   time.Time
		want bool
	}{
		{"07:59 Kigali (05:59 UTC) closed", at(14, 5, 59), false},
		{"08:00 Kigali (06:00 UTC) open", at(14, 6, 0), true},
		{"21:59 Kigali open", at(14, 19, 59), true},
		{"22:00 Kigali closed", at(14, 20, 0), false},
		{"Tuesday closed", at(15, 10, 0), false},
		{"Wednesday not listed: closed", at(16, 10, 0), false},
		{"Sunday 23:00 UTC is Monday 01:00 Kigali: closed", at(13, 23, 0), false},
	} {
		got := stations.IsOpenAt(h, tc.at)
		require.NotNil(t, got, tc.name)
		assert.Equal(t, tc.want, *got, tc.name)
	}
	assert.Nil(t, stations.IsOpenAt(nil, at(14, 10, 0)), "unknown hours")
	always := &stations.OpeningHours{Always: true}
	assert.True(t, *stations.IsOpenAt(always, at(14, 3, 0)))
	late, err := stations.ParseOpeningHours(json.RawMessage(`{"mon": {"open": "20:00", "close": "24:00"}}`))
	require.NoError(t, err)
	assert.True(t, *stations.IsOpenAt(late, at(14, 21, 59)), "23:59 Kigali, close 24:00")
}
