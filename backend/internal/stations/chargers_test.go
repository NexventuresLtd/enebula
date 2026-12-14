package stations_test

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/stations"
)

var urlSafe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func TestChargerPasswordShownOnce(t *testing.T) {
	a := newAPI(t)
	f := a.fixture("Once Hotel")
	tok := a.admin()

	r := a.do(http.MethodPost, "/api/v1/admin/chargers", tok, map[string]any{
		"station_id": f.station.ID, "identity": "ONCE-02", "name": "Bay 2", "protocol": "ocpp1.6",
		"is_simulated": true, "rated_kw": 7.4,
		"connectors": []map[string]any{{"connector_no": 1, "type": "GBT_AC", "max_power_kw": 7.4}, {"connector_no": 2, "type": "TYPE2"}},
	})
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	pw, _ := r.data()["ocpp_password"].(string)
	require.GreaterOrEqual(t, len(pw), 24)
	assert.Regexp(t, urlSafe, pw)
	ch := r.data()["charger"].(map[string]any)
	assert.Equal(t, "ONCE-02", ch["identity"])
	assert.EqualValues(t, 7.4, ch["rated_kw"])
	assert.Equal(t, true, ch["is_simulated"])
	conns := ch["connectors"].([]any)
	require.Len(t, conns, 2)
	assert.EqualValues(t, 7.4, conns[0].(map[string]any)["max_power_kw"])
	assert.Nil(t, conns[1].(map[string]any)["max_power_kw"])
	id := ch["id"].(string)

	// Stored as bcrypt, never the plaintext.
	var hash string
	require.NoError(t, a.pool.QueryRow(a.ctx,
		`SELECT password_hash FROM charger_credentials WHERE charger_id = $1`, id).Scan(&hash))
	assert.NotContains(t, hash, pw)
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)))
	ok, err := a.svc.VerifyChargerPassword(a.ctx, "ONCE-02", pw)
	require.NoError(t, err)
	assert.True(t, ok)

	// No later read returns it (or its hash).
	partner := a.user(identity.RolePartnerAdmin, &f.org.ID)
	for _, p := range []string{
		"/api/v1/admin/chargers/" + id, "/api/v1/admin/chargers", "/api/v1/admin/chargers?station_id=" + f.station.ID.String(),
		"/api/v1/admin/connectors", "/api/v1/admin/stations/" + f.station.ID.String(),
	} {
		for _, who := range []string{tok, partner} {
			r := a.do(http.MethodGet, p, who, nil)
			require.Equal(t, http.StatusOK, r.status, p)
			assert.NotContains(t, string(r.raw), pw, p)
			assert.NotContains(t, string(r.raw), hash, p)
			assert.NotContains(t, string(r.raw), "ocpp_password", p)
			assert.NotContains(t, string(r.raw), "password_hash", p)
		}
	}
	r = a.do(http.MethodPatch, "/api/v1/admin/chargers/"+id, tok, map[string]any{"name": "Renamed"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.NotContains(t, string(r.raw), pw)
	assert.NotContains(t, string(r.raw), "ocpp_password")

	// Never logged.
	logs := a.logs.String()
	assert.NotContains(t, logs, pw)
	assert.NotContains(t, logs, hash)
}

func TestChargerRotateCredentials(t *testing.T) {
	a := newAPI(t)
	f := a.fixture("Rotate Hotel")
	tok := a.admin()
	old := f.password

	r := a.do(http.MethodPost, "/api/v1/admin/chargers/"+f.charger.ID.String()+"/credentials/rotate", tok, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	pw := r.data()["ocpp_password"].(string)
	require.GreaterOrEqual(t, len(pw), 24)
	assert.NotEqual(t, old, pw)

	ok, err := a.svc.VerifyChargerPassword(a.ctx, f.charger.Identity, old)
	require.NoError(t, err)
	assert.False(t, ok, "the old password stops working")
	ok, err = a.svc.VerifyChargerPassword(a.ctx, f.charger.Identity, pw)
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = a.svc.VerifyChargerPassword(a.ctx, "NO-SUCH", pw)
	require.NoError(t, err)
	assert.False(t, ok)

	r = a.do(http.MethodGet, "/api/v1/admin/chargers/"+f.charger.ID.String(), tok, nil)
	assert.NotContains(t, string(r.raw), pw)
	assert.NotContains(t, a.logs.String(), pw)

	// A partner cannot rotate (403) and nobody can rotate another scope's charger.
	partner := a.user(identity.RolePartnerAdmin, &f.org.ID)
	r = a.do(http.MethodPost, "/api/v1/admin/chargers/"+f.charger.ID.String()+"/credentials/rotate", partner, nil)
	assert.Equal(t, http.StatusForbidden, r.status)
	r = a.do(http.MethodPost, "/api/v1/admin/chargers/"+uuid.NewString()+"/credentials/rotate", tok, nil)
	assert.Equal(t, http.StatusNotFound, r.status)
}

// TestRotateCredentials_CallsHook (R81): a successful rotation tells the
// OCPP gateway (wired in cmd/api) so it drops the live connection; a failed
// one (unknown charger, other scope) does not.
func TestRotateCredentials_CallsHook(t *testing.T) {
	a := newAPI(t)
	f := a.fixture("Hook Hotel")
	other := a.fixture("Other Hook Hotel")
	var (
		mu    sync.Mutex
		calls []uuid.UUID
	)
	a.svc.SetOnCredentialsRotated(func(_ context.Context, id uuid.UUID) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, id)
	})

	_, err := a.svc.RotateCredentials(a.ctx, stations.ScopeAll(), f.charger.ID)
	require.NoError(t, err)
	_, err = a.svc.RotateCredentials(a.ctx, stations.ScopeAll(), uuid.New())
	require.ErrorIs(t, err, stations.ErrNotFound)
	_, err = a.svc.RotateCredentials(a.ctx, stations.ScopeOrg(f.org.ID), other.charger.ID)
	require.ErrorIs(t, err, stations.ErrNotFound)

	mu.Lock()
	assert.Equal(t, []uuid.UUID{f.charger.ID}, calls)
	mu.Unlock()

	a.svc.SetOnCredentialsRotated(nil) // clearing the hook is allowed
	_, err = a.svc.RotateCredentials(a.ctx, stations.ScopeAll(), f.charger.ID)
	require.NoError(t, err)
}

func TestChargerIdentityValidationAndUniqueness(t *testing.T) {
	a := newAPI(t)
	f := a.fixture("Ident Hotel")
	tok := a.admin()
	create := func(body map[string]any) resp {
		b := map[string]any{"station_id": f.station.ID, "identity": "OK-1", "protocol": "ocpp1.6", "rated_kw": 7}
		for k, v := range body {
			b[k] = v
		}
		return a.do(http.MethodPost, "/api/v1/admin/chargers", tok, b)
	}
	for _, bad := range []string{"", "AB", strings.Repeat("A", 41), "DOVE 01", "DOVE:01", "DÖVE-01", "a/b"} {
		r := create(map[string]any{"identity": bad})
		assert.Equal(t, http.StatusBadRequest, r.status, "%q: %s", bad, r.raw)
		assert.Equal(t, "validation_error", r.code(), bad)
	}
	for field, bad := range map[string]any{
		"protocol":     "modbus",
		"rated_kw":     0,
		"station_id":   uuid.New(),
		"connectors":   []map[string]any{{"connector_no": 0, "type": "GBT_AC"}},
		"connectors.1": []map[string]any{{"connector_no": 1, "type": "SCHUKO"}},
		"connectors.2": []map[string]any{{"connector_no": 1, "type": "GBT_AC"}, {"connector_no": 1, "type": "CCS2"}},
		"connectors.3": []map[string]any{{"connector_no": 1, "type": "GBT_AC", "max_power_kw": -1}},
	} {
		key := strings.Split(field, ".")[0]
		r := create(map[string]any{key: bad, "identity": "VAL-" + strings.ReplaceAll(field, ".", "")})
		assert.Equal(t, http.StatusBadRequest, r.status, "%s: %s", field, r.raw)
	}

	r := create(map[string]any{"identity": "a.B_c-3"})
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	r = create(map[string]any{"identity": "a.B_c-3"})
	assert.Equal(t, http.StatusConflict, r.status, "identity is unique")
	assert.NotContains(t, string(r.raw), "ocpp_password")
	var n int
	require.NoError(t, a.pool.QueryRow(a.ctx, `SELECT count(*) FROM charger_credentials`).Scan(&n))
	assert.Equal(t, 2, n, "a refused charger leaves no credential behind")

	// Identity is fixed after creation; protocol and simulation flag can change.
	r = a.do(http.MethodPatch, "/api/v1/admin/chargers/"+f.charger.ID.String(), tok, map[string]any{
		"protocol": "ocpp2.0.1", "is_simulated": false, "rated_kw": 11})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, "ocpp2.0.1", r.data()["protocol"])
	assert.Equal(t, false, r.data()["is_simulated"])
	assert.EqualValues(t, 11, r.data()["rated_kw"])
	r = a.do(http.MethodPatch, "/api/v1/admin/chargers/"+f.charger.ID.String(), tok, map[string]any{"protocol": "x"})
	assert.Equal(t, http.StatusBadRequest, r.status)
	r = a.do(http.MethodPatch, "/api/v1/admin/chargers/"+f.charger.ID.String(), tok, map[string]any{"identity": "NEW-ID"})
	assert.Equal(t, http.StatusBadRequest, r.status, "identity cannot change: %s", r.raw)
}

func TestConnectorsAddAndUpdate(t *testing.T) {
	a := newAPI(t)
	f := a.fixture("Conn Hotel")
	tok := a.admin()

	r := a.do(http.MethodPost, "/api/v1/admin/connectors", tok, map[string]any{
		"charger_id": f.charger.ID, "connector_no": 2, "type": "CCS2", "max_power_kw": 60})
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	assert.Equal(t, "CCS2", r.data()["type"])
	id := r.data()["id"].(string)

	r = a.do(http.MethodPost, "/api/v1/admin/connectors", tok, map[string]any{
		"charger_id": f.charger.ID, "connector_no": 2, "type": "CCS2"})
	assert.Equal(t, http.StatusConflict, r.status)

	r = a.do(http.MethodPatch, "/api/v1/admin/connectors/"+id, tok, map[string]any{"type": "CHADEMO"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, "CHADEMO", r.data()["type"])
	r = a.do(http.MethodPatch, "/api/v1/admin/connectors/"+id, tok, map[string]any{"type": "USB"})
	assert.Equal(t, http.StatusBadRequest, r.status)

	r = a.do(http.MethodGet, "/api/v1/admin/connectors?charger_id="+f.charger.ID.String(), tok, nil)
	require.Equal(t, http.StatusOK, r.status)
	assert.Len(t, r.list(), 2)
	r = a.do(http.MethodGet, "/api/v1/admin/chargers/"+f.charger.ID.String(), tok, nil)
	assert.Len(t, r.data()["connectors"], 2)
}
