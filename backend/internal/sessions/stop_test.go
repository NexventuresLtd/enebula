package sessions_test

import (
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/ocpp"
	"github.com/enebula/charge/internal/sessions"
)

func TestCustomerCannotStopOthersSession(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	owner := e.customer(5000)
	id := e.charging(s, owner, 51)
	intruder := e.customer(5000)

	r := e.stop(intruder.token, id)
	assert.Equal(t, http.StatusNotFound, r.status, "%s", r.raw)
	assert.Equal(t, "session_not_found", r.code())
	g := e.get(intruder.token, id)
	assert.Equal(t, http.StatusNotFound, g.status)
	assert.Equal(t, "session_not_found", g.code())
	// Same answer as a session that does not exist.
	assert.Equal(t, http.StatusNotFound, e.stop(intruder.token, uuid.New()).status)
	assert.Equal(t, http.StatusNotFound, e.get(intruder.token, uuid.New()).status)
	assert.Equal(t, http.StatusBadRequest, e.request(http.MethodGet, sessionsPath+"/not-a-uuid", intruder.token, nil, nil).status)

	e.settle()
	assert.Empty(t, e.cmd.stopCalls())
	assert.Equal(t, sessions.StateCharging, e.state(id))
}

func TestStop_AcceptedGoesStopping_DoubleTapIdempotent(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 52)

	r := e.stop(c.token, id)
	require.Equal(t, http.StatusAccepted, r.status, "%s", r.raw)
	assert.Equal(t, id, r.id())
	e.settle()
	assert.Equal(t, sessions.StateStopping, e.state(id))
	assert.Equal(t, "guest_request", e.stopReason(id))
	require.Len(t, e.cmd.stopCalls(), 1)
	assert.Equal(t, stopCall{s.chargerID, 52}, e.cmd.stopCalls()[0])

	// A second tap is answered 409 not_stoppable once the session is
	// stopping (the command was accepted) and sends nothing.
	r = e.stop(c.token, id)
	assert.Equal(t, http.StatusConflict, r.status)
	assert.Equal(t, "not_stoppable", r.code())
	e.settle()
	assert.Len(t, e.cmd.stopCalls(), 1)
}

func TestStop_ConcurrentDoubleTap_OneRemoteStop(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 53)
	e.cmd.gate = make(chan struct{})
	var wg sync.WaitGroup
	statuses := make([]int, 6)
	for i := range statuses {
		wg.Go(func() { statuses[i] = e.stop(c.token, id).status })
	}
	wg.Wait()
	for _, st := range statuses {
		assert.Equal(t, http.StatusAccepted, st, "taps while the stop is pending are all accepted")
	}
	close(e.cmd.gate)
	e.settle()
	assert.Len(t, e.cmd.stopCalls(), 1)
	assert.Equal(t, sessions.StateStopping, e.state(id))
}

func TestStop_RejectedBackToCharging(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 54)
	e.cmd.setStopErr(fmt.Errorf("%w: answered Rejected", ocpp.ErrRejected))
	r := e.stop(c.token, id)
	require.Equal(t, http.StatusAccepted, r.status, "%s", r.raw)
	e.settle()
	assert.Equal(t, sessions.StateCharging, e.state(id))
	assert.Empty(t, e.stopReason(id))
	assert.False(t, e.holdReleased(id))

	// The customer can try again.
	e.cmd.setStopErr(nil)
	require.Equal(t, http.StatusAccepted, e.stop(c.token, id).status)
	e.settle()
	assert.Equal(t, sessions.StateStopping, e.state(id))
}

// TestStop_TimeoutOrOfflineStaysStopRequested: while an unanswered
// RemoteStop is being retried the session stays stop_requested (stoppable,
// hold kept) and a second tap sends nothing more; Task 15's retries then
// interrupt it (recovery_test.go).
func TestStop_TimeoutOrOfflineStaysStopRequested(t *testing.T) {
	for _, stopErr := range []error{ocpp.ErrTimeout, ocpp.ErrOffline} {
		t.Run(stopErr.Error(), func(t *testing.T) {
			e := newEnv(t)
			s := e.site()
			c := e.customer(5000)
			id := e.charging(s, c, 55)
			e.cmd.setStopErr(fmt.Errorf("%w: RemoteStopTransaction", stopErr))
			entered, release := e.waits.hold()
			require.Equal(t, http.StatusAccepted, e.stop(c.token, id).status)
			<-entered
			assert.Equal(t, sessions.StateStopRequested, e.state(id))
			g := e.get(c.token, id).data()
			assert.Equal(t, "stop_requested", g["state"])
			assert.Equal(t, true, g["stoppable"])
			assert.False(t, e.holdReleased(id))

			// Tapping again while stop_requested is accepted and sends nothing more.
			require.Equal(t, http.StatusAccepted, e.stop(c.token, id).status)
			assert.Len(t, e.cmd.stopCalls(), 1)
			release()
			e.settle()
			assert.Len(t, e.cmd.stopCalls(), sessions.StopTries)
			assert.Equal(t, sessions.StateInterrupted, e.state(id))
		})
	}
}

func TestStop_NotStoppable(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	e.cmd.gate = make(chan struct{})
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	id := r.id()
	r = e.stop(c.token, id)
	assert.Equal(t, http.StatusConflict, r.status, "start_requested is not stoppable")
	assert.Equal(t, "not_stoppable", r.code())
	close(e.cmd.gate)
	e.settle()

	e.cmd.setStartErr(ocpp.ErrRejected)
	c = e.customer(5000)
	r = e.start(c, s.conn[2], e.connectorToken(s.conn[2]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	e.settle()
	require.Equal(t, sessions.StateFailed, e.state(r.id()))
	assert.Equal(t, "not_stoppable", e.stop(c.token, r.id()).code())
	assert.Empty(t, e.cmd.stopCalls())
}

// TestStop_StaffAndSystemActors: Stop serves the admin API (chargers:control,
// scoped to the staff member's organization) and Task 15's auto-stop (the
// system); both leave an audit row.
func TestStop_StaffAndSystemActors(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	id := e.charging(s, e.customer(5000), 56)

	var staffID uuid.UUID
	require.NoError(t, e.pool.QueryRow(e.ctx, `INSERT INTO users (email, role) VALUES ('ops@example.test', 'operations_manager')
		RETURNING id`).Scan(&staffID))
	support := identity.Principal{UserID: uuid.New(), Role: identity.RoleSupportAgent}
	_, err := e.svc.Stop(e.ctx, sessions.ActorOf(support), id, sessions.StopAdmin)
	assert.ErrorIs(t, err, sessions.ErrForbidden, "support agents hold no chargers:control")

	otherOrg := e.site().orgID
	manager := identity.Principal{UserID: uuid.New(), Role: identity.RoleStationManager, OrgID: &otherOrg}
	_, err = e.svc.Stop(e.ctx, sessions.ActorOf(manager), id, sessions.StopAdmin)
	assert.ErrorIs(t, err, sessions.ErrSessionNotFound, "another organization's session")

	ops := identity.Principal{UserID: staffID, Role: identity.RoleOperationsManager}
	got, err := e.svc.Stop(e.ctx, sessions.ActorOf(ops), id, sessions.StopAdmin)
	require.NoError(t, err)
	assert.Contains(t, []sessions.State{sessions.StateStopRequested, sessions.StateStopping}, got.State)
	e.settle()
	assert.Equal(t, "admin", e.stopReason(id))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM audit_logs WHERE action = 'session.stop' AND actor_id = $1
		AND target = $2`, staffID, "session:"+id.String()))

	id2 := e.charging(e.site(), e.customer(5000), 57)
	_, err = e.svc.Stop(e.ctx, sessions.System, id2, sessions.StopLowBalance)
	require.NoError(t, err)
	e.settle()
	assert.Equal(t, "low_balance", e.stopReason(id2))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM audit_logs WHERE action = 'session.stop' AND actor_id IS NULL
		AND target = $1`, "session:"+id2.String()))

	_, err = e.svc.Stop(e.ctx, sessions.System, id2, sessions.StopReason("whatever"))
	assert.ErrorIs(t, err, sessions.ErrInvalidStopReason)
	assert.Zero(t, e.count(`SELECT count(*) FROM audit_logs WHERE action = 'session.stop' AND detail->>'via' = 'customer'`),
		"a customer's own stop is not an audited privileged action")
}
