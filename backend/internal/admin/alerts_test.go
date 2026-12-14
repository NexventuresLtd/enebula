package admin_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/alerts"
	"github.com/enebula/charge/internal/identity"
)

func TestAlerts_ListAndResolve(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, alerts.Raise(e.ctx, e.pool, "amount_mismatch", "payment:1", "requested 5000, reported 4000"))
	require.NoError(t, alerts.Raise(e.ctx, e.pool, "unresolved_session", "session:2", "stuck"))
	actor, tok := e.staff(identity.RoleOperationsManager, nil)

	r := e.do(http.MethodGet, "/api/v1/admin/alerts?resolved=false", tok, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	require.Len(t, r.list(), 2)
	assert.EqualValues(t, 2, r.meta()["total"])
	first := r.list()[0].(map[string]any)
	id := first["id"].(string)
	assert.NotEmpty(t, first["code"])
	assert.NotEmpty(t, first["subject_id"])

	r = e.do(http.MethodPost, "/api/v1/admin/alerts/"+id+"/resolve", tok, map[string]any{"note": "Checked with NexPay"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.NotNil(t, r.data()["resolved_at"])
	assert.Equal(t, actor.String(), r.data()["resolved_by"])
	rows := e.auditRows("alert.resolve")
	require.Len(t, rows, 1)
	assert.Equal(t, "alert:"+id, rows[0]["target"])
	assert.Equal(t, "Checked with NexPay", rows[0]["detail"].(map[string]any)["note"])

	r = e.do(http.MethodPost, "/api/v1/admin/alerts/"+id+"/resolve", tok, nil)
	assert.Equal(t, http.StatusConflict, r.status, "%s", r.raw)
	assert.Equal(t, "already_resolved", r.code())
	r = e.do(http.MethodPost, "/api/v1/admin/alerts/"+uuid.NewString()+"/resolve", tok, nil)
	assert.Equal(t, http.StatusNotFound, r.status)

	r = e.do(http.MethodGet, "/api/v1/admin/alerts", tok, nil)
	assert.Len(t, r.list(), 1, "unresolved by default")
	r = e.do(http.MethodGet, "/api/v1/admin/alerts?resolved=true", tok, nil)
	assert.Len(t, r.list(), 1)
	r = e.do(http.MethodGet, "/api/v1/admin/alerts?resolved=maybe", tok, nil)
	assert.Equal(t, http.StatusBadRequest, r.status)

	// support_agent reads alerts but does not resolve them.
	sup := e.token(identity.RoleSupportAgent, nil)
	assert.Equal(t, http.StatusOK, e.do(http.MethodGet, "/api/v1/admin/alerts", sup, nil).status)
	assert.Equal(t, http.StatusForbidden, e.do(http.MethodPost, "/api/v1/admin/alerts/"+id+"/resolve", sup, nil).status)
}

func TestAuditLogs_FiltersAndPagination(t *testing.T) {
	e := newEnv(t)
	u, _, _ := e.customer()
	actor, tok := e.staff(identity.RoleSuperAdmin, nil)
	for i := range 3 {
		r := e.do(http.MethodPost, adjustPath(u), tok, map[string]any{"amount": 100, "reason": fmt.Sprintf("credit %d", i)},
			header("Idempotency-Key", fmt.Sprintf("k-%d", i)))
		require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	}
	r := e.do(http.MethodPost, "/api/v1/admin/customers/"+u.String()+"/suspend", tok, map[string]any{"reason": "fraud check"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	other, otherTok := e.staff(identity.RoleEnebulaAdmin, nil)
	r = e.do(http.MethodPost, "/api/v1/admin/customers/"+u.String()+"/unsuspend", otherTok, map[string]any{"reason": "all clear"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)

	ops := e.token(identity.RoleOperationsManager, nil)
	r = e.do(http.MethodGet, "/api/v1/admin/audit-logs", ops, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.EqualValues(t, 5, r.meta()["total"])
	assert.Equal(t, "customer.unsuspend", r.list()[0].(map[string]any)["action"], "newest first")

	r = e.do(http.MethodGet, "/api/v1/admin/audit-logs?action=wallet.adjust&limit=2&offset=1", ops, nil)
	assert.EqualValues(t, 3, r.meta()["total"])
	assert.Len(t, r.list(), 2)
	r = e.do(http.MethodGet, "/api/v1/admin/audit-logs?actor_id="+other.String(), ops, nil)
	require.Len(t, r.list(), 1)
	assert.Equal(t, other.String(), r.list()[0].(map[string]any)["actor_id"])
	r = e.do(http.MethodGet, "/api/v1/admin/audit-logs?target=user:"+u.String()+"&actor_id="+actor.String(), ops, nil)
	assert.EqualValues(t, 4, r.meta()["total"])
	// audit_logs.created_at is the database's time, so the range is checked with far dates.
	r = e.do(http.MethodGet, "/api/v1/admin/audit-logs?from=2000-01-01&to=2099-12-31", ops, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.EqualValues(t, 5, r.meta()["total"])
	r = e.do(http.MethodGet, "/api/v1/admin/audit-logs?from=2099-01-01", ops, nil)
	assert.Empty(t, r.list())
	r = e.do(http.MethodGet, "/api/v1/admin/audit-logs?to=2000-01-01T00:00:00Z", ops, nil)
	assert.Empty(t, r.list())
	for _, bad := range []string{"actor_id=nope", "from=13/12/2026", "to=x"} {
		r = e.do(http.MethodGet, "/api/v1/admin/audit-logs?"+bad, ops, nil)
		assert.Equal(t, http.StatusBadRequest, r.status, bad)
	}
	r = e.do(http.MethodGet, "/api/v1/admin/audit-logs", e.token(identity.RoleSupportAgent, nil), nil)
	assert.Equal(t, http.StatusForbidden, r.status)
}
