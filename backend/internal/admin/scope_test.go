package admin_test

import (
	"errors"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/admin"
	"github.com/enebula/charge/internal/alerts"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/sessions"
	"github.com/enebula/charge/internal/stations"
)

// TestCrossOrg_Matrix: the staff of organization A can never read or change
// organization B's station, charger, session, customer, receipt or audit
// rows (R54). Every attempt answers like an unknown id (404), or 403 when the
// role lacks the permission altogether; nothing of B's changes.
func TestCrossOrg_Matrix(t *testing.T) {
	e := newEnv(t)
	a := e.site("Matrix A Hotel")
	b := e.site("Matrix B Hotel")
	ub, wb, _ := e.customer()
	e.topUp(ub, wb, 5000)
	sessB := e.completed(b, ub, 1234)
	var receiptB uuid.UUID
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT id FROM receipts WHERE session_id = $1`, sessB).Scan(&receiptB))
	require.NoError(t, alerts.Raise(e.ctx, e.pool, "lost_contact", "session:"+sessB.String(), "b"))
	var alertB string
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT id::text FROM notifications WHERE code = 'lost_contact'`).Scan(&alertB))

	// A's staff: every organization role.
	for _, role := range []identity.Role{identity.RoleStationManager, identity.RolePartnerAdmin, identity.RolePartnerStaff} {
		tok := e.token(role, &a.org.ID)
		reads := map[string]string{
			"station":         "/api/v1/admin/stations/" + b.station.ID.String(),
			"charger":         "/api/v1/admin/chargers/" + b.charger.ID.String(),
			"fleet charger":   "/api/v1/admin/fleet/" + b.charger.ID.String(),
			"connector":       "/api/v1/admin/connectors/" + b.connectors[0].ID.String(),
			"organization":    "/api/v1/admin/organizations/" + b.org.ID.String(),
			"session":         "/api/v1/admin/sessions/" + sessB.String(),
			"receipt":         "/api/v1/admin/receipts/" + receiptB.String(),
			"customer":        "/api/v1/admin/customers/" + ub.String(),
			"members":         "/api/v1/admin/organizations/" + b.org.ID.String() + "/members",
			"audit of target": "/api/v1/admin/audit-logs?target=session:" + sessB.String(),
		}
		for what, path := range reads {
			r := e.do(http.MethodGet, path, tok, nil)
			assert.Contains(t, []int{http.StatusNotFound, http.StatusForbidden}, r.status, "%s reads B's %s: %s", role, what, r.raw)
		}
		// Lists never carry B's rows.
		for _, path := range []string{"/api/v1/admin/sessions", "/api/v1/admin/fleet", "/api/v1/admin/stations",
			"/api/v1/admin/chargers", "/api/v1/admin/alerts", "/api/v1/admin/sessions?format=csv"} {
			r := e.do(http.MethodGet, path, tok, nil)
			require.Equal(t, http.StatusOK, r.status, "%s %s: %s", role, path, r.raw)
			for _, id := range []uuid.UUID{b.station.ID, b.charger.ID, sessB} {
				assert.NotContains(t, string(r.raw), id.String(), "%s %s leaks B", role, path)
			}
		}
		// Writes on B's things.
		writes := map[string]struct {
			method, path string
			body         map[string]any
		}{
			"station":        {http.MethodPatch, "/api/v1/admin/stations/" + b.station.ID.String(), map[string]any{"name": "Mine now"}},
			"charger":        {http.MethodPatch, "/api/v1/admin/chargers/" + b.charger.ID.String(), map[string]any{"enabled": false}},
			"reset":          {http.MethodPost, controlPath(b.charger.ID, "reset"), map[string]any{"reason": "not mine"}},
			"availability":   {http.MethodPost, controlPath(b.charger.ID, "change-availability"), map[string]any{"reason": "not mine", "available": false}},
			"remote stop":    {http.MethodPost, controlPath(b.charger.ID, "remote-stop"), map[string]any{"reason": "not mine"}},
			"alert":          {http.MethodPost, "/api/v1/admin/alerts/" + alertB + "/acknowledge", map[string]any{"reason": "not mine"}},
			"resolve":        {http.MethodPost, "/api/v1/admin/sessions/" + sessB.String() + "/resolve", map[string]any{"reason": "not mine", "action": "release"}},
			"customer":       {http.MethodPost, "/api/v1/admin/customers/" + ub.String() + "/suspend", map[string]any{"reason": "not mine"}},
			"member":         {http.MethodPost, "/api/v1/admin/organizations/" + b.org.ID.String() + "/members", map[string]any{"reason": "not mine", "email": "x@b.example", "full_name": "X", "role": "partner_staff"}},
			"rotate charger": {http.MethodPost, "/api/v1/admin/chargers/" + b.charger.ID.String() + "/credentials/rotate", nil},
		}
		for what, w := range writes {
			r := e.do(w.method, w.path, tok, w.body, header("Idempotency-Key", uuid.NewString()))
			assert.Contains(t, []int{http.StatusNotFound, http.StatusForbidden}, r.status, "%s changes B's %s: %s", role, what, r.raw)
		}
	}
	assert.Empty(t, e.ctl.recorded(), "no command reached B's charger")
	var name string
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT name FROM stations WHERE id = $1`, b.station.ID).Scan(&name))
	assert.Equal(t, "Matrix B Hotel Station", name)
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM notifications WHERE resolved_at IS NULL`))
	assert.Zero(t, e.count(`SELECT count(*) FROM users WHERE suspended`))
	assert.Zero(t, e.count(`SELECT count(*) FROM audit_logs WHERE actor_id IS NOT NULL AND actor_role <> 'customer'`),
		"no staff action was done")

	// The services refuse the same at their own level, whatever the route.
	scA := stations.ScopeOrg(a.org.ID)
	_, err := e.svc.SessionByID(e.ctx, scA, sessB)
	assert.Error(t, err)
	_, err = e.svc.Customer(e.ctx, scA, ub)
	assert.Error(t, err)
	_, err = e.st.UpdateStation(e.ctx, scA, b.station.ID, stations.StationPatch{Name: ptr("Mine now")})
	assert.ErrorIs(t, err, stations.ErrNotFound)
	_, err = e.ss.Stop(e.ctx, sessions.ActorOf(identity.Principal{UserID: uuid.New(), Role: identity.RoleStationManager,
		OrgID: &a.org.ID}), sessB, sessions.StopAdmin)
	assert.ErrorIs(t, err, sessions.ErrSessionNotFound)
}

// The audit trail is scoped by its target: an organization sees the rows
// about its organization, stations, chargers, connectors and sessions only;
// network rows (users, payments, alerts) are Enebula staff's.
func TestAuditLogs_Scoped(t *testing.T) {
	e := newEnv(t)
	a := e.site("Audit A Hotel")
	b := e.site("Audit B Hotel")
	u, _, _ := e.customer()
	sa := e.session(sessionRow{user: u, connector: a.connectors[0].ID, state: "completed", stoppedAt: ptr(now)})
	sb := e.session(sessionRow{user: u, connector: b.connectors[0].ID, state: "completed", stoppedAt: ptr(now)})
	tok := e.admin()
	for _, target := range []string{
		"organization:" + a.org.ID.String(), "station:" + a.station.ID.String(), "charger:" + a.charger.ID.String(),
		"connector:" + a.connectors[0].ID.String(), "session:" + sa.String(),
		"organization:" + b.org.ID.String(), "station:" + b.station.ID.String(), "charger:" + b.charger.ID.String(),
		"connector:" + b.connectors[0].ID.String(), "session:" + sb.String(),
		"user:" + u.String(), "payment:x", "alert:y", "station:not-an-id",
	} {
		e.exec(`INSERT INTO audit_logs (action, target) VALUES ('test.row', $1)`, target)
	}
	targets := func(sc stations.Scope) []string {
		t.Helper()
		list, total, err := e.svc.AuditLogs(e.ctx, sc, admin.AuditFilter{Action: "test.row"}, 100, 0)
		require.NoError(t, err)
		require.Len(t, list, total)
		out := []string{}
		for _, l := range list {
			out = append(out, l.Target)
		}
		sort.Strings(out)
		return out
	}
	gotA := targets(stations.ScopeOrg(a.org.ID))
	assert.Len(t, gotA, 5)
	for _, tg := range gotA {
		assert.False(t, strings.Contains(tg, b.org.ID.String()) || strings.Contains(tg, b.station.ID.String()) ||
			strings.Contains(tg, sb.String()) || strings.HasPrefix(tg, "user:") || strings.HasPrefix(tg, "payment:"), tg)
	}
	assert.Len(t, targets(stations.ScopeAll()), 14)
	assert.Empty(t, targets(stations.Scope{}), "the zero scope sees nothing")

	// Through the API, for Enebula staff, filtered by target.
	r := e.do(http.MethodGet, "/api/v1/admin/audit-logs?action=test.row&target=session:"+sb.String(), tok, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.EqualValues(t, 1, r.meta()["total"])
}

// Every state-changing admin route (the POST/PATCH routes of this package)
// needs a reason: without one it answers 422 reason_required and changes
// nothing, even for an id that does not exist.
func TestEveryStateChangingRouteNeedsReason(t *testing.T) {
	e := newEnv(t)
	tok := e.admin()
	n := 0
	for _, rt := range e.app.GetRoutes(true) {
		if rt.Method != http.MethodPost && rt.Method != http.MethodPatch {
			continue
		}
		k := rt.Method + " " + rt.Path
		if !strings.HasPrefix(rt.Path, "/api/v1/admin") || !adminPackageRoute(k) {
			continue
		}
		n++
		path := strings.ReplaceAll(rt.Path, ":id", uuid.NewString())
		for _, body := range []map[string]any{{}, {"reason": " "}} {
			r := e.do(rt.Method, path, tok, body, header("Idempotency-Key", uuid.NewString()))
			assert.Equal(t, http.StatusUnprocessableEntity, r.status, "%s %v: %s", k, body, r.raw)
			assert.Equal(t, "reason_required", r.code(), k)
		}
	}
	assert.Equal(t, 16, n, "every state-changing admin route is covered")
	assert.Zero(t, e.count(`SELECT count(*) FROM audit_logs WHERE action NOT LIKE 'auth.%'`))
}

// adminPackageRoute reports whether a route is served by package admin (the
// network CRUD of stations and tariffs is audited but takes no reason).
func adminPackageRoute(k string) bool {
	for _, suffix := range []string{"/remote-start", "/remote-stop", "/reset", "/change-availability", "/resolve",
		"/acknowledge", "/wallet/adjust", "/suspend", "/unsuspend", "/pin/reset", "/password/reset", "/members", "/role"} {
		if strings.HasSuffix(k, suffix) {
			return true
		}
	}
	return false
}

// The audit row of every admin mutation is written in the transaction of the
// change: when it fails, the change is rolled back.
func TestAdminMutations_RollBackWithTheirAudit(t *testing.T) {
	e := newEnv(t)
	s := e.site("Rollback Hotel")
	u, _, _ := e.customer()
	target, _ := e.staff(identity.RoleOperationsManager, nil)
	sa := e.session(sessionRow{user: u, connector: s.connectors[0].ID, state: "interrupted"})
	require.NoError(t, alerts.Raise(e.ctx, e.pool, "lost_contact", "session:"+sa.String(), "x"))
	var alertID string
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT id::text FROM notifications`).Scan(&alertID))
	tok := e.admin()
	admin.FailAfterAudit(e.svc, func(action string) error { return errors.New("injected after " + action) })

	r := e.do(http.MethodPost, "/api/v1/admin/organizations/"+s.org.ID.String()+"/members", tok,
		map[string]any{"email": "m@rollback.example", "full_name": "M", "role": "partner_admin", "reason": "rolled back"})
	assert.Equal(t, http.StatusInternalServerError, r.status)
	assert.Zero(t, e.count(`SELECT count(*) FROM users WHERE email = 'm@rollback.example'`))

	r = e.do(http.MethodPatch, rolePath(target), tok, map[string]any{"role": "support_agent", "reason": "rolled back"})
	assert.Equal(t, http.StatusInternalServerError, r.status)
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM users WHERE id = $1 AND role = 'operations_manager'`, target))

	r = e.do(http.MethodPost, "/api/v1/admin/alerts/"+alertID+"/acknowledge", tok, map[string]any{"reason": "rolled back"})
	assert.Equal(t, http.StatusInternalServerError, r.status)
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM notifications WHERE resolved_at IS NULL AND dedupe_key IS NOT NULL`))

	assert.Zero(t, e.count(`SELECT count(*) FROM audit_logs WHERE action NOT LIKE 'auth.%'`))
}

// Staff resolve a reconciliation_pending session through the sessions
// service: wallet:adjust, a reason, the session's organization scope.
func TestResolve_HTTP(t *testing.T) {
	e := newEnv(t)
	s := e.site("Resolve Hotel")
	u, w, _ := e.customer()
	e.topUp(u, w, 5000)
	id, _ := e.pending(s, u, 2000)
	path := "/api/v1/admin/sessions/" + id.String() + "/resolve"

	r := e.do(http.MethodPost, path, e.token(identity.RoleOperationsManager, nil),
		map[string]any{"reason": "meter read on site", "action": "release"})
	assert.Equal(t, http.StatusForbidden, r.status, "wallet:adjust is needed")
	actor, tok := e.staff(identity.RoleEnebulaAdmin, nil)
	r = e.do(http.MethodPost, path, tok, map[string]any{"action": "release"})
	assert.Equal(t, http.StatusUnprocessableEntity, r.status)
	r = e.do(http.MethodPost, path, tok, map[string]any{"reason": "meter read on site", "action": "settle"})
	assert.Equal(t, http.StatusUnprocessableEntity, r.status, "%s", r.raw)
	assert.Equal(t, "final_energy_required", r.code())
	r = e.do(http.MethodPost, path, tok, map[string]any{"reason": "meter read on site", "action": "settle",
		"final_energy_wh": 999})
	assert.Equal(t, http.StatusUnprocessableEntity, r.status)
	assert.Equal(t, "final_energy_below_recorded", r.code())
	assert.Equal(t, "reconciliation_pending", e.state(id))

	r = e.do(http.MethodPost, path, tok, map[string]any{"reason": "Meter read on site: 1234 Wh", "action": "settle",
		"final_energy_wh": 1234})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, "completed", r.data()["state"])
	assert.EqualValues(t, 432, r.data()["cost_rwf"])
	assert.NotEmpty(t, r.data()["receipt_number"])
	assert.EqualValues(t, 4568, e.balance(w).Total)
	rows := e.auditRows("session.resolve")
	require.Len(t, rows, 1)
	assert.Equal(t, actor.String(), rows[0]["actor_id"])
	assert.Equal(t, "Meter read on site: 1234 Wh", rows[0]["detail"].(map[string]any)["reason"])

	r = e.do(http.MethodPost, path, tok, map[string]any{"reason": "again", "action": "release"})
	assert.Equal(t, http.StatusConflict, r.status)
	assert.Equal(t, "not_reconciliation_pending", r.code())
}
