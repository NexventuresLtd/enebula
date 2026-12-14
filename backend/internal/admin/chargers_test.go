package admin_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/admin"
	"github.com/enebula/charge/internal/identity"
)

func controlPath(id uuid.UUID, op string) string {
	return "/api/v1/admin/chargers/" + id.String() + "/" + op
}

func TestRemoteStop_NeedsPermissionReasonAndWritesAudit(t *testing.T) {
	e := newEnv(t)
	s := e.site("Stop Hotel")
	e.online(s.charger, time.Second, "Charging")
	u, _, _ := e.customer()
	sess := e.session(sessionRow{user: u, connector: s.connectors[1].ID, state: "charging", txID: ptr(4242),
		startedAt: ptr(now.Add(-time.Hour))})
	path := controlPath(s.charger.ID, "remote-stop")

	// Without chargers:control: 403, nothing sent.
	for _, role := range []identity.Role{identity.RoleSupportAgent, identity.RolePartnerAdmin, identity.RoleCustomer} {
		r := e.do(http.MethodPost, path, e.token(role, &s.org.ID), map[string]any{"reason": "customer asked"})
		assert.Equal(t, http.StatusForbidden, r.status, role)
	}
	actor, tok := e.staff(identity.RoleOperationsManager, nil)
	// The reason is required: 3 to 200 characters.
	for _, body := range []any{map[string]any{}, map[string]any{"reason": "  "}, map[string]any{"reason": "ok"},
		map[string]any{"reason": string(make([]byte, 201))}, `{"reason": "valid reason", "extra": 1}`} {
		r := e.do(http.MethodPost, path, tok, body)
		assert.Equal(t, http.StatusBadRequest, r.status, "%v: %s", body, r.raw)
	}
	assert.Empty(t, e.ctl.recorded(), "nothing reaches the charger without a valid request")

	r := e.do(http.MethodPost, path, tok, map[string]any{"reason": "Customer called: cable stuck"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, []call{{Op: "stop", ChargerID: s.charger.ID, TxID: 4242}}, e.ctl.recorded())
	assert.Equal(t, sess.String(), r.data()["session_id"])

	rows := e.auditRows("charger.remote_stop")
	require.Len(t, rows, 1)
	assert.Equal(t, actor.String(), rows[0]["actor_id"])
	assert.Equal(t, "operations_manager", rows[0]["actor_role"])
	assert.Equal(t, "charger:"+s.charger.ID.String(), rows[0]["target"])
	d := rows[0]["detail"].(map[string]any)
	assert.Equal(t, "Customer called: cable stuck", d["reason"])
	assert.Equal(t, "accepted", d["outcome"])
	assert.EqualValues(t, 4242, d["ocpp_tx_id"])
	assert.Equal(t, sess.String(), d["session_id"])
}

func TestRemoteStop_NoActiveSession(t *testing.T) {
	e := newEnv(t)
	s := e.site("Idle Hotel")
	tok := e.admin()
	r := e.do(http.MethodPost, controlPath(s.charger.ID, "remote-stop"), tok, map[string]any{"reason": "check stop"})
	assert.Equal(t, http.StatusConflict, r.status, "%s", r.raw)
	assert.Equal(t, "no_active_session", r.code())

	// An authorized session not yet started on the charger has no OCPP transaction.
	u, _, _ := e.customer()
	e.session(sessionRow{user: u, connector: s.connectors[0].ID, state: "authorized"})
	r = e.do(http.MethodPost, controlPath(s.charger.ID, "remote-stop"), tok, map[string]any{"reason": "check stop"})
	assert.Equal(t, http.StatusConflict, r.status)
	assert.Equal(t, "no_transaction", r.code())

	// Two active sessions need the connector number.
	u2, _, _ := e.customer()
	e.session(sessionRow{user: u2, connector: s.connectors[1].ID, state: "charging", txID: ptr(77)})
	r = e.do(http.MethodPost, controlPath(s.charger.ID, "remote-stop"), tok, map[string]any{"reason": "check stop"})
	assert.Equal(t, http.StatusConflict, r.status)
	assert.Equal(t, "connector_required", r.code())
	r = e.do(http.MethodPost, controlPath(s.charger.ID, "remote-stop"), tok, map[string]any{"reason": "check stop", "connector_no": 2})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, 77, e.ctl.recorded()[0].TxID)
	assert.Empty(t, e.auditRows("charger.remote_stop")[0]["detail"].(map[string]any)["phone"])
}

func TestChargerControl_ErrorMapping(t *testing.T) {
	e := newEnv(t)
	s := e.site("Error Hotel")
	tok := e.admin()
	for _, tc := range []struct {
		err    error
		status int
		code   string
		out    string
	}{
		{admin.ErrControllerRejected, http.StatusConflict, "charger_rejected", "rejected"},
		{fmt.Errorf("wrapped: %w", admin.ErrControllerTimeout), http.StatusGatewayTimeout, "charger_timeout", "timeout"},
		{admin.ErrControllerOffline, http.StatusConflict, "charger_offline", "offline"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			e.ctl.setErr(tc.err)
			for _, op := range []struct {
				path   string
				body   map[string]any
				action string
			}{
				{"reset", map[string]any{"reason": "frozen screen", "hard": true}, "charger.reset"},
				{"change-availability", map[string]any{"reason": "maintenance", "connector_no": 1, "available": false},
					"charger.change_availability"},
			} {
				before := len(e.auditRows(op.action))
				r := e.do(http.MethodPost, controlPath(s.charger.ID, op.path), tok, op.body)
				assert.Equal(t, tc.status, r.status, "%s: %s", op.path, r.raw)
				assert.Equal(t, tc.code, r.code(), op.path)
				rows := e.auditRows(op.action)
				require.Len(t, rows, before+1, "a failed command is audited too")
				assert.Equal(t, tc.out, rows[len(rows)-1]["detail"].(map[string]any)["outcome"])
			}
		})
	}
	// An unexpected controller error is a 500 that reveals nothing.
	e.ctl.setErr(fmt.Errorf("socket exploded at 10.0.0.7"))
	r := e.do(http.MethodPost, controlPath(s.charger.ID, "reset"), tok, map[string]any{"reason": "frozen screen"})
	assert.Equal(t, http.StatusInternalServerError, r.status)
	assert.NotContains(t, string(r.raw), "10.0.0.7")

	e.ctl.setErr(nil)
	r = e.do(http.MethodPost, controlPath(s.charger.ID, "reset"), tok, map[string]any{"reason": "frozen screen", "hard": true})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	r = e.do(http.MethodPost, controlPath(s.charger.ID, "change-availability"), tok,
		map[string]any{"reason": "back in service", "connector_no": 0, "available": true})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	calls := e.ctl.recorded()
	assert.Equal(t, call{Op: "reset", ChargerID: s.charger.ID, Hard: true}, calls[len(calls)-2])
	assert.Equal(t, call{Op: "availability", ChargerID: s.charger.ID, ConnectorNo: 0, Available: true}, calls[len(calls)-1])

	// Validation: availability needs "available"; connector numbers must exist.
	before := len(e.ctl.recorded())
	r = e.do(http.MethodPost, controlPath(s.charger.ID, "change-availability"), tok, map[string]any{"reason": "maintenance"})
	assert.Equal(t, http.StatusBadRequest, r.status)
	r = e.do(http.MethodPost, controlPath(s.charger.ID, "change-availability"), tok,
		map[string]any{"reason": "maintenance", "connector_no": 9, "available": false})
	assert.Equal(t, http.StatusBadRequest, r.status)
	assert.Len(t, e.ctl.recorded(), before)
}

func TestChargerControl_TenantScoped(t *testing.T) {
	e := newEnv(t)
	mine := e.site("Mine Hotel")
	theirs := e.site("Their Hotel")
	tok := e.token(identity.RoleStationManager, &mine.org.ID)
	r := e.do(http.MethodPost, controlPath(theirs.charger.ID, "reset"), tok, map[string]any{"reason": "not mine"})
	assert.Equal(t, http.StatusNotFound, r.status, "another organization's charger does not exist for me")
	assert.Empty(t, e.ctl.recorded())
	r = e.do(http.MethodPost, controlPath(mine.charger.ID, "reset"), tok, map[string]any{"reason": "mine to reset"})
	assert.Equal(t, http.StatusOK, r.status, "%s", r.raw)
}

func TestChargerControl_NoControllerIs503(t *testing.T) {
	e := newEnv(t, withoutController())
	s := e.site("Unwired Hotel")
	r := e.do(http.MethodPost, controlPath(s.charger.ID, "reset"), e.admin(), map[string]any{"reason": "frozen screen"})
	assert.Equal(t, http.StatusServiceUnavailable, r.status)
	assert.Equal(t, "controller_unavailable", r.code())
	assert.Empty(t, e.auditRows("charger.reset"), "nothing was sent, nothing is audited")
}

func TestRemoteStart_NotImplementedYet(t *testing.T) {
	e := newEnv(t)
	s := e.site("Start Hotel")
	r := e.do(http.MethodPost, controlPath(s.charger.ID, "remote-start"), e.admin(),
		map[string]any{"reason": "start for a guest", "connector_no": 1})
	assert.Equal(t, http.StatusNotImplemented, r.status, "%s", r.raw)
	assert.Equal(t, "not_implemented_yet", r.code())
	assert.Empty(t, e.ctl.recorded())
}

func TestFleet_HealthAndScope(t *testing.T) {
	e := newEnv(t)
	a := e.site("Fleet A")
	b := e.site("Fleet B")
	e.online(a.charger, 10*time.Second, "Available")
	e.exec(`UPDATE chargers SET vendor = 'Enebula', model = 'EB-7', firmware_version = '1.2.3' WHERE id = $1`, a.charger.ID)
	e.exec(`INSERT INTO maintenance_records (charger_id, connector_id, title) VALUES ($1, $2, 'broken latch')`,
		a.charger.ID, a.connectors[1].ID)
	u, _, _ := e.customer()
	e.session(sessionRow{user: u, connector: a.connectors[0].ID, state: "charging", txID: ptr(9)})

	r := e.do(http.MethodGet, "/api/v1/admin/fleet", e.admin(), nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	require.Len(t, r.list(), 2)
	byID := map[string]map[string]any{}
	for _, it := range r.list() {
		m := it.(map[string]any)
		byID[m["id"].(string)] = m
	}
	fa := byID[a.charger.ID.String()]
	assert.Equal(t, true, fa["online"])
	assert.Equal(t, "Fleet A Station", fa["station_name"])
	assert.Equal(t, "1.2.3", fa["firmware_version"])
	assert.Equal(t, "Enebula", fa["vendor"])
	assert.Equal(t, true, fa["is_simulated"])
	assert.EqualValues(t, 1, fa["active_sessions"])
	cns := fa["connectors"].([]any)
	require.Len(t, cns, 2)
	assert.Equal(t, "available", cns[0].(map[string]any)["effective_status"])
	assert.Equal(t, "unavailable", cns[1].(map[string]any)["effective_status"], "open maintenance")
	fb := byID[b.charger.ID.String()]
	assert.Equal(t, false, fb["online"])
	assert.Equal(t, "offline", fb["connectors"].([]any)[0].(map[string]any)["effective_status"])

	// Partners see their own fleet only; another's charger is 404.
	tok := e.token(identity.RolePartnerStaff, &b.org.ID)
	r = e.do(http.MethodGet, "/api/v1/admin/fleet", tok, nil)
	require.Equal(t, http.StatusOK, r.status)
	require.Len(t, r.list(), 1)
	assert.Equal(t, b.charger.ID.String(), r.list()[0].(map[string]any)["id"])
	r = e.do(http.MethodGet, "/api/v1/admin/fleet/"+a.charger.ID.String(), tok, nil)
	assert.Equal(t, http.StatusNotFound, r.status)
	r = e.do(http.MethodGet, "/api/v1/admin/fleet/"+b.charger.ID.String(), tok, nil)
	assert.Equal(t, http.StatusOK, r.status)
	assert.Equal(t, b.charger.ID.String(), r.data()["id"])
}

func TestSessions_ListFilterAndStaffOnly(t *testing.T) {
	e := newEnv(t)
	s := e.site("Sessions Hotel")
	u, _, _ := e.customer()
	active := e.session(sessionRow{user: u, connector: s.connectors[0].ID, state: "charging", txID: ptr(1),
		createdAtAt: now.Add(-time.Minute)})
	done := e.session(sessionRow{user: u, connector: s.connectors[1].ID, state: "completed", costRWF: 99,
		stoppedAt: ptr(now), createdAtAt: now.Add(-2 * time.Hour)})
	tok := e.admin()

	r := e.do(http.MethodGet, "/api/v1/admin/sessions", tok, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	require.Len(t, r.list(), 2)
	first := r.list()[0].(map[string]any)
	assert.Equal(t, active.String(), first["id"], "newest first")
	assert.Equal(t, "Sessions Hotel Station", first["station_name"])
	assert.Contains(t, first["customer_phone"], "*", "masked")
	assert.EqualValues(t, 2, r.meta()["total"])

	r = e.do(http.MethodGet, "/api/v1/admin/sessions?state=active", tok, nil)
	require.Len(t, r.list(), 1)
	assert.Equal(t, active.String(), r.list()[0].(map[string]any)["id"])
	r = e.do(http.MethodGet, "/api/v1/admin/sessions?state=completed&limit=1", tok, nil)
	require.Len(t, r.list(), 1)
	assert.Equal(t, done.String(), r.list()[0].(map[string]any)["id"])
	r = e.do(http.MethodGet, "/api/v1/admin/sessions?state=bogus", tok, nil)
	assert.Equal(t, http.StatusBadRequest, r.status)

	r = e.do(http.MethodGet, "/api/v1/admin/sessions", e.token(identity.RolePartnerAdmin, &s.org.ID), nil)
	assert.Equal(t, http.StatusForbidden, r.status)
}
