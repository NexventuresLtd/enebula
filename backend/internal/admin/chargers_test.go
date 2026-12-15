package admin_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/admin"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/ocpp"
	"github.com/enebula/charge/internal/sessions"
)

func controlPath(id uuid.UUID, op string) string {
	return "/api/v1/admin/chargers/" + id.String() + "/" + op
}

// A remote stop goes through the sessions service with the staff actor:
// the session moves to stop_requested, RemoteStop is sent from the sessions
// service's goroutine and the audit row (with the reason) is written with
// the state change.
func TestRemoteStop_NeedsPermissionReasonAndWritesAudit(t *testing.T) {
	e := newEnv(t)
	s := e.site("Stop Hotel")
	u, w, _ := e.customer()
	e.topUp(u, w, 5000)
	sess, txID := e.charging(s, u)
	path := controlPath(s.charger.ID, "remote-stop")

	// Without chargers:control: 403, nothing sent.
	for _, role := range []identity.Role{identity.RoleSupportAgent, identity.RolePartnerAdmin, identity.RoleCustomer} {
		r := e.do(http.MethodPost, path, e.token(role, &s.org.ID), map[string]any{"reason": "customer asked"})
		assert.Equal(t, http.StatusForbidden, r.status, role)
	}
	actor, tok := e.staff(identity.RoleOperationsManager, nil)
	// The reason is required: 3 to 200 characters.
	for _, body := range []any{map[string]any{}, map[string]any{"reason": "  "}, map[string]any{"reason": "ok"},
		map[string]any{"reason": strings.Repeat("x", 201)}} {
		r := e.do(http.MethodPost, path, tok, body)
		assert.Equal(t, http.StatusUnprocessableEntity, r.status, "%v: %s", body, r.raw)
		assert.Equal(t, "reason_required", r.code())
	}
	r := e.do(http.MethodPost, path, tok, `{"reason": "valid reason", "extra": 1}`)
	assert.Equal(t, http.StatusBadRequest, r.status, "unknown fields are refused")
	e.ss.Wait()
	assert.Empty(t, e.cmd.stopCalls(), "nothing reaches the charger without a valid request")
	assert.Equal(t, "charging", e.state(sess))

	r = e.do(http.MethodPost, path, tok, map[string]any{"reason": "Customer called: cable stuck"})
	require.Equal(t, http.StatusAccepted, r.status, "%s", r.raw)
	assert.Equal(t, sess.String(), r.data()["session_id"])
	assert.Equal(t, "stop_requested", r.data()["state"])
	e.ss.Wait()
	assert.Equal(t, []int{txID}, e.cmd.stopCalls())
	assert.Equal(t, "stopping", e.state(sess), "accepted: completed only on StopTransaction")

	rows := e.auditRows("session.stop")
	require.Len(t, rows, 1)
	assert.Equal(t, actor.String(), rows[0]["actor_id"])
	assert.Equal(t, "operations_manager", rows[0]["actor_role"])
	assert.Equal(t, "session:"+sess.String(), rows[0]["target"])
	d := rows[0]["detail"].(map[string]any)
	assert.Equal(t, "Customer called: cable stuck", d["note"])
	assert.Equal(t, "admin", d["reason"])
	assert.Equal(t, "staff", d["via"])

	// The settlement still follows the charger's StopTransaction.
	e.stopTx(s, txID, 1000+1234)
	assert.Equal(t, "completed", e.state(sess))
	assert.EqualValues(t, 5000-432, e.balance(w).Total)
}

func TestRemoteStop_NoActiveSession(t *testing.T) {
	e := newEnv(t)
	s := e.site("Idle Hotel")
	tok := e.admin()
	r := e.do(http.MethodPost, controlPath(s.charger.ID, "remote-stop"), tok, map[string]any{"reason": "check stop"})
	assert.Equal(t, http.StatusConflict, r.status, "%s", r.raw)
	assert.Equal(t, "no_active_session", r.code())

	// An authorized session that has not started is not stoppable.
	u, w, _ := e.customer()
	e.topUp(u, w, 5000)
	e.online(s.charger, time.Second, "Available")
	require.NoError(t, e.ws.SetPIN(e.ctx, u, "1234"))
	_, err := e.ss.Authorize(e.ctx, sessions.AuthorizeInput{UserID: u, ConnectorID: s.connectors[0].ID, PIN: "1234",
		IdempotencyKey: uuid.NewString()})
	require.NoError(t, err)
	r = e.do(http.MethodPost, controlPath(s.charger.ID, "remote-stop"), tok, map[string]any{"reason": "check stop"})
	assert.Equal(t, http.StatusConflict, r.status)
	assert.Equal(t, "no_active_session", r.code())
	e.ss.Wait()
	assert.Empty(t, e.cmd.stopCalls())
}

// A remote start sends the start of a customer's authorized session (its
// hold, tariff and id_tag are the customer's), audited with the move to
// start_requested; there is no start without such a session.
func TestRemoteStart_StartsAuthorizedSessionAudited(t *testing.T) {
	e := newEnv(t)
	s := e.site("Start Hotel")
	other := e.site("Other Start Hotel")
	u, w, _ := e.customer()
	e.topUp(u, w, 5000)
	e.online(s.charger, time.Second, "Available")
	require.NoError(t, e.ws.SetPIN(e.ctx, u, "1234"))
	sess, err := e.ss.Authorize(e.ctx, sessions.AuthorizeInput{UserID: u, ConnectorID: s.connectors[0].ID, PIN: "1234",
		IdempotencyKey: uuid.NewString()})
	require.NoError(t, err)
	actor, tok := e.staff(identity.RoleOperationsManager, nil)

	r := e.do(http.MethodPost, controlPath(s.charger.ID, "remote-start"), tok, map[string]any{"reason": "app crashed"})
	assert.Equal(t, http.StatusUnprocessableEntity, r.status, "%s", r.raw)
	assert.Equal(t, "session_required", r.code())
	// The session must be on this charger.
	r = e.do(http.MethodPost, controlPath(other.charger.ID, "remote-start"), tok,
		map[string]any{"reason": "app crashed", "session_id": sess.ID})
	assert.Equal(t, http.StatusNotFound, r.status, "%s", r.raw)
	// A station manager of another organization cannot see it either.
	r = e.do(http.MethodPost, controlPath(s.charger.ID, "remote-start"),
		e.token(identity.RoleStationManager, &other.org.ID), map[string]any{"reason": "app crashed", "session_id": sess.ID})
	assert.Equal(t, http.StatusNotFound, r.status, "%s", r.raw)
	e.ss.Wait()
	assert.Empty(t, e.cmd.startCalls())

	r = e.do(http.MethodPost, controlPath(s.charger.ID, "remote-start"), tok,
		map[string]any{"reason": "app crashed", "session_id": sess.ID})
	require.Equal(t, http.StatusAccepted, r.status, "%s", r.raw)
	e.ss.Wait()
	assert.Equal(t, []uuid.UUID{s.charger.ID}, e.cmd.startCalls())
	assert.Equal(t, "starting", e.state(sess.ID))
	rows := e.auditRows("session.remote_start")
	require.Len(t, rows, 1)
	assert.Equal(t, actor.String(), rows[0]["actor_id"])
	assert.Equal(t, "app crashed", rows[0]["detail"].(map[string]any)["reason"])
	assert.NotContains(t, fmt.Sprint(rows[0]["detail"]), "id_tag")

	// Started already: not startable again.
	r = e.do(http.MethodPost, controlPath(s.charger.ID, "remote-start"), tok,
		map[string]any{"reason": "again please", "session_id": sess.ID})
	assert.Equal(t, http.StatusConflict, r.status)
	assert.Equal(t, "not_startable", r.code())
	e.ss.Wait()
	assert.Len(t, e.cmd.startCalls(), 1)
}

func TestChargerControl_ErrorMapping(t *testing.T) {
	e := newEnv(t)
	s := e.site("Error Hotel")
	tok := e.admin()
	for _, tc := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"rejected", fmt.Errorf("%w: Reset", ocpp.ErrRejected), http.StatusConflict, "charger_rejected"},
		{"timeout", fmt.Errorf("%w: Reset", ocpp.ErrTimeout), http.StatusAccepted, ""},
		{"offline", fmt.Errorf("%w: Reset", ocpp.ErrOffline), http.StatusConflict, "charger_offline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
				if tc.name == "timeout" {
					assert.Equal(t, "outcome_unknown", r.data()["status"], "R90: the outcome is unknown")
				}
				rows := e.auditRows(op.action)
				require.Len(t, rows, before+1, "the command is audited before it is sent, whatever the answer")
				assert.Equal(t, s.charger.Identity, rows[len(rows)-1]["detail"].(map[string]any)["charger_identity"])
			}
		})
	}
	// An unexpected gateway error is a 502 that reveals nothing.
	e.ctl.setErr(errors.New("socket exploded at 10.0.0.7"))
	r := e.do(http.MethodPost, controlPath(s.charger.ID, "reset"), tok, map[string]any{"reason": "frozen screen"})
	assert.Equal(t, http.StatusBadGateway, r.status)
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
	assert.Equal(t, http.StatusUnprocessableEntity, r.status)
	r = e.do(http.MethodPost, controlPath(s.charger.ID, "change-availability"), tok,
		map[string]any{"reason": "maintenance", "connector_no": 9, "available": false})
	assert.Equal(t, http.StatusUnprocessableEntity, r.status)
	assert.Len(t, e.ctl.recorded(), before)
}

// A command whose audit row cannot be written is never sent.
func TestChargerControl_AuditFailureSendsNothing(t *testing.T) {
	e := newEnv(t)
	s := e.site("Audit Fail Hotel")
	admin.FailAfterAudit(e.svc, func(string) error { return errors.New("audit store down") })
	r := e.do(http.MethodPost, controlPath(s.charger.ID, "reset"), e.admin(), map[string]any{"reason": "frozen screen"})
	assert.Equal(t, http.StatusInternalServerError, r.status, "%s", r.raw)
	assert.Empty(t, e.ctl.recorded())
	assert.Empty(t, e.auditRows("charger.reset"))
}

func TestChargerControl_TenantScoped(t *testing.T) {
	e := newEnv(t)
	mine := e.site("Mine Hotel")
	theirs := e.site("Their Hotel")
	tok := e.token(identity.RoleStationManager, &mine.org.ID)
	for op, body := range map[string]map[string]any{
		"reset":               {"reason": "not mine"},
		"change-availability": {"reason": "not mine", "available": true},
		"remote-stop":         {"reason": "not mine"},
		"remote-start":        {"reason": "not mine", "session_id": uuid.NewString()},
	} {
		r := e.do(http.MethodPost, controlPath(theirs.charger.ID, op), tok, body)
		assert.Equal(t, http.StatusNotFound, r.status, "%s: another organization's charger does not exist for me", op)
	}
	assert.Empty(t, e.ctl.recorded())
	r := e.do(http.MethodPost, controlPath(mine.charger.ID, "reset"), tok, map[string]any{"reason": "mine to reset"})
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

func TestFleet_HealthAndScope(t *testing.T) {
	e := newEnv(t)
	a := e.site("Fleet A")
	b := e.site("Fleet B")
	e.simulate(a)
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

func TestSessions_ListFilterAndScope(t *testing.T) {
	e := newEnv(t)
	s := e.site("Sessions Hotel")
	other := e.site("Other Sessions Hotel")
	u, _, _ := e.customer()
	active := e.session(sessionRow{user: u, connector: s.connectors[0].ID, state: "charging", txID: ptr(1),
		createdAtAt: now.Add(-time.Minute)})
	done := e.session(sessionRow{user: u, connector: s.connectors[1].ID, state: "completed", costRWF: 99,
		stoppedAt: ptr(now), createdAtAt: now.Add(-2 * time.Hour)})
	foreign := e.session(sessionRow{user: u, connector: other.connectors[0].ID, state: "completed",
		stoppedAt: ptr(now), createdAtAt: now.Add(-3 * time.Hour)})
	tok := e.admin()

	r := e.do(http.MethodGet, "/api/v1/admin/sessions", tok, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	require.Len(t, r.list(), 3)
	first := r.list()[0].(map[string]any)
	assert.Equal(t, active.String(), first["id"], "newest first")
	assert.Equal(t, "Sessions Hotel Station", first["station_name"])
	assert.Contains(t, first["customer_phone"], "*", "masked")
	assert.EqualValues(t, 3, r.meta()["total"])

	r = e.do(http.MethodGet, "/api/v1/admin/sessions?state=active", tok, nil)
	require.Len(t, r.list(), 1)
	assert.Equal(t, active.String(), r.list()[0].(map[string]any)["id"])
	r = e.do(http.MethodGet, "/api/v1/admin/sessions?state=completed&limit=1", tok, nil)
	require.Len(t, r.list(), 1)
	assert.Equal(t, done.String(), r.list()[0].(map[string]any)["id"])
	r = e.do(http.MethodGet, "/api/v1/admin/sessions?state=bogus", tok, nil)
	assert.Equal(t, http.StatusBadRequest, r.status)

	// An organization's staff see their organization's sessions only.
	ptok := e.token(identity.RolePartnerAdmin, &s.org.ID)
	r = e.do(http.MethodGet, "/api/v1/admin/sessions", ptok, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.EqualValues(t, 2, r.meta()["total"])
	for _, it := range r.list() {
		assert.NotEqual(t, foreign.String(), it.(map[string]any)["id"])
	}
	r = e.do(http.MethodGet, "/api/v1/admin/sessions/"+foreign.String(), ptok, nil)
	assert.Equal(t, http.StatusNotFound, r.status)
	r = e.do(http.MethodGet, "/api/v1/admin/sessions/"+done.String(), ptok, nil)
	assert.Equal(t, http.StatusOK, r.status)
}

// A second staff member stopping a session already asked to stop sends no
// second command, but their reason is kept too.
func TestRemoteStop_RepeatedStopAuditsSecondReason(t *testing.T) {
	e := newEnv(t)
	s := e.site("Twice Hotel")
	u, w, _ := e.customer()
	e.topUp(u, w, 5000)
	id, _ := e.charging(s, u)
	// Asked by the customer, with no answer from the charger yet.
	e.exec(`UPDATE charging_sessions SET state = 'stop_requested', stop_reason = 'guest_request' WHERE id = $1`, id)
	second, tok := e.staff(identity.RoleOperationsManager, nil)
	for _, reason := range []string{"Smoke reported", "Still smoking"} {
		r := e.do(http.MethodPost, controlPath(s.charger.ID, "remote-stop"), tok, map[string]any{"reason": reason})
		require.Equal(t, http.StatusAccepted, r.status, "%s", r.raw)
	}
	e.ss.Wait()
	assert.Empty(t, e.cmd.stopCalls())
	rows := e.auditRows("session.stop")
	require.Len(t, rows, 2)
	assert.Equal(t, second.String(), rows[0]["actor_id"])
	assert.Equal(t, "Smoke reported", rows[0]["detail"].(map[string]any)["note"])
	assert.Equal(t, "Still smoking", rows[1]["detail"].(map[string]any)["note"])
	assert.Equal(t, true, rows[1]["detail"].(map[string]any)["repeated"])
}

// A customer suspended after authorizing is not started from the console.
func TestRemoteStart_SuspendedCustomerRefused(t *testing.T) {
	e := newEnv(t)
	s := e.site("Suspended Start Hotel")
	u, w, _ := e.customer()
	e.topUp(u, w, 5000)
	e.online(s.charger, time.Second, "Available")
	require.NoError(t, e.ws.SetPIN(e.ctx, u, "1234"))
	sess, err := e.ss.Authorize(e.ctx, sessions.AuthorizeInput{UserID: u, ConnectorID: s.connectors[0].ID, PIN: "1234",
		IdempotencyKey: uuid.NewString()})
	require.NoError(t, err)
	tok := e.admin()
	r := e.do(http.MethodPost, "/api/v1/admin/customers/"+u.String()+"/suspend", tok, map[string]any{"reason": "Fraud"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)

	r = e.do(http.MethodPost, controlPath(s.charger.ID, "remote-start"), tok,
		map[string]any{"reason": "app crashed", "session_id": sess.ID})
	assert.Equal(t, http.StatusConflict, r.status, "%s", r.raw)
	assert.Equal(t, "customer_suspended", r.code(), "not account_suspended, which is about the caller")
	e.ss.Wait()
	assert.Empty(t, e.cmd.startCalls())
	assert.Equal(t, "authorized", e.state(sess.ID))
	assert.Empty(t, e.auditRows("session.remote_start"))
}
