package sessions_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/sessions"
)

// TestSessionJSON_Golden: the exact R85 session resource.
func TestSessionJSON_Golden(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 61)
	started := e.clk.Now()
	e.clk.Advance(90 * time.Second)

	g := e.get(c.token, id)
	require.Equal(t, http.StatusOK, g.status, "%s", g.raw)
	want := map[string]any{
		"id":    id.String(),
		"state": "charging",
		"connector": map[string]any{
			"id": s.conn[1].String(), "charger_label": "Parking charger", "number": 1, "type": "GBT_AC",
		},
		"station":           map[string]any{"id": s.stationID.String(), "name": s.stationName},
		"started_at":        started.UTC().Format(time.RFC3339Nano),
		"stopped_at":        nil,
		"duration_s":        90,
		"energy_wh":         0,
		"cost_rwf":          0,
		"power_w":           0,
		"price_per_kwh_rwf": 350,
		"wallet":            map[string]any{"available_rwf": 0},
		"stop_reason":       nil,
		"stoppable":         true,
		"receipt_id":        nil,
		"simulated":         true,
	}
	raw, err := json.Marshal(want)
	require.NoError(t, err)
	var norm map[string]any
	require.NoError(t, json.Unmarshal(raw, &norm))
	assert.Equal(t, norm, g.data())
	assert.Nil(t, g.body["meta"])
}

// TestResponses_NeverExposeSecrets: no id_tag, idempotency key, hold id or
// tariff internals in any session response.
func TestResponses_NeverExposeSecrets(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	key := "secret-key-" + uuid.NewString()
	r := e.startKey(c, key, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	id := r.id()
	e.settle()
	var holdID uuid.UUID
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT id FROM wallet_holds WHERE session_id = $1`, id).Scan(&holdID))
	tag := e.idTag(id)
	for _, body := range [][]byte{r.raw, e.get(c.token, id).raw,
		e.request(http.MethodGet, sessionsPath, c.token, nil, nil).raw, e.stop(c.token, id).raw} {
		text := string(body)
		for _, secret := range []string{tag, key, holdID.String(), "tariff_snapshot", "version_id", "id_tag", "idempotency",
			"buy_per_kwh", "revenue_share"} {
			assert.NotContains(t, text, secret)
		}
	}
}

func TestList_NewestFirstWithTotal(t *testing.T) {
	e := newEnv(t)
	c := e.customer(50000)
	var ids []uuid.UUID
	for range 3 {
		s := e.site()
		r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
		require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
		ids = append(ids, r.id())
		e.settle()
		e.exec(`UPDATE charging_sessions SET state = 'failed' WHERE id = $1`, r.id())
		e.exec(`UPDATE wallet_holds SET released_at = now() WHERE session_id = $1`, r.id())
		e.clk.Advance(time.Second)
	}
	other := e.customer(5000)
	s := e.site()
	require.Equal(t, http.StatusCreated, e.start(other, s.conn[1], e.connectorToken(s.conn[1]), "1234").status)

	r := e.request(http.MethodGet, sessionsPath+"?limit=2", c.token, nil, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	items, _ := r.body["data"].([]any)
	require.Len(t, items, 2)
	assert.Equal(t, ids[2].String(), items[0].(map[string]any)["id"])
	assert.Equal(t, ids[1].String(), items[1].(map[string]any)["id"])
	meta, _ := r.body["meta"].(map[string]any)
	assert.EqualValues(t, 3, meta["total"])
	assert.EqualValues(t, 2, meta["limit"])
	assert.EqualValues(t, 0, meta["offset"])

	r = e.request(http.MethodGet, sessionsPath+"?limit=2&offset=2", c.token, nil, nil)
	items, _ = r.body["data"].([]any)
	require.Len(t, items, 1)
	assert.Equal(t, ids[0].String(), items[0].(map[string]any)["id"])

	assert.Equal(t, http.StatusBadRequest, e.request(http.MethodGet, sessionsPath+"?limit=0", c.token, nil, nil).status)
}

// TestRBAC: customer routes only. Every staff role (super_admin included,
// which holds every permission) is 403; no token is 401.
func TestRBAC(t *testing.T) {
	e := newEnv(t)
	id := uuid.NewString()
	routes := []struct{ method, path string }{
		{http.MethodPost, sessionsPath},
		{http.MethodGet, sessionsPath},
		{http.MethodGet, sessionsPath + "/" + id},
		{http.MethodPost, sessionsPath + "/" + id + "/stop"},
	}
	hdr := map[string]string{"Idempotency-Key": "k"}
	for _, rt := range routes {
		r := e.request(rt.method, rt.path, "", hdr, nil)
		assert.Equal(t, http.StatusUnauthorized, r.status, "%s %s", rt.method, rt.path)
	}
	for _, role := range identity.AllRoles {
		if role == identity.RoleCustomer {
			continue
		}
		token := e.staff(role)
		for _, rt := range routes {
			r := e.request(rt.method, rt.path, token, hdr, nil)
			assert.Equal(t, http.StatusForbidden, r.status, "%s %s %s", role, rt.method, rt.path)
		}
	}
}

func TestStart_RateLimited(t *testing.T) {
	e := newEnv(t)
	c := e.customer(5000)
	for i := range 10 {
		r := e.request(http.MethodPost, sessionsPath, c.token, map[string]string{"Idempotency-Key": uuid.NewString()}, "{}")
		assert.NotEqual(t, http.StatusTooManyRequests, r.status, "request %d", i+1)
	}
	r := e.request(http.MethodPost, sessionsPath, c.token, map[string]string{"Idempotency-Key": uuid.NewString()}, "{}")
	assert.Equal(t, http.StatusTooManyRequests, r.status)
	assert.Equal(t, "rate_limited", r.code())

	// Another customer is not affected; reads are not limited.
	other := e.customer(5000)
	r = e.request(http.MethodPost, sessionsPath, other.token, map[string]string{"Idempotency-Key": uuid.NewString()}, "{}")
	assert.NotEqual(t, http.StatusTooManyRequests, r.status)
	assert.Equal(t, http.StatusOK, e.request(http.MethodGet, sessionsPath, c.token, nil, nil).status)
}

func TestSuspendedAfterSignIn_Refused(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	e.exec(`UPDATE users SET suspended = true, suspended_at = now() WHERE id = $1`, c.id)
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	assert.Equal(t, http.StatusForbidden, r.status)
	assert.Equal(t, "account_suspended", r.code())
	assert.True(t, strings.Contains(string(r.raw), "request_id"))

	// The service checks too (other callers than the HTTP route).
	_, err := e.svc.Authorize(e.ctx, sessions.AuthorizeInput{UserID: c.id, ConnectorID: s.conn[1],
		QRToken: e.connectorToken(s.conn[1]), PIN: "1234", IdempotencyKey: "k"})
	assert.ErrorIs(t, err, sessions.ErrAccountSuspended)
	assert.Zero(t, e.count(`SELECT count(*) FROM charging_sessions`))
}
