package admin_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/alerts"
	"github.com/enebula/charge/internal/identity"
)

func TestDashboard_Counts(t *testing.T) {
	e := newEnv(t)
	a := e.site("Alpha Hotel")
	b := e.site("Beta Hotel")
	e.online(a.charger, 30*time.Second, "Available") // online, 2 available connectors
	e.online(b.charger, 5*time.Minute, "Available")  // connected but silent too long: offline
	// One of Alpha's connectors is disabled: not available.
	e.exec(`UPDATE connectors SET enabled = false WHERE id = $1`, a.connectors[1].ID)

	u1, w1, _ := e.customer()
	_, _, _ = e.customer()

	kigaliMidnight := time.Date(2026, 12, 13, 22, 0, 0, 0, time.UTC) // 14 Dec 00:00 in Kigali
	// Completed today (Kigali): counts.
	s1 := e.session(sessionRow{user: u1, connector: a.connectors[0].ID, state: "completed", energyWh: 1234, costRWF: 432,
		startedAt: ptr(kigaliMidnight), stoppedAt: ptr(kigaliMidnight.Add(time.Minute))})
	// Completed one second before the Kigali midnight: yesterday; counts for the month only.
	e.session(sessionRow{user: u1, connector: a.connectors[0].ID, state: "completed", energyWh: 9999, costRWF: 1000,
		startedAt: ptr(kigaliMidnight.Add(-time.Hour)), stoppedAt: ptr(kigaliMidnight.Add(-time.Second))})
	// Completed in November: neither today nor this month.
	nov := time.Date(2026, 11, 29, 23, 0, 0, 0, time.UTC) // 30 Nov 01:00 Kigali
	e.session(sessionRow{user: u1, connector: a.connectors[0].ID, state: "completed", energyWh: 5, costRWF: 7,
		startedAt: ptr(nov), stoppedAt: ptr(nov.Add(time.Minute))})
	// 1 Dec 00:30 Kigali = 30 Nov 22:30 UTC: this month (Kigali), last month in UTC.
	dec1 := time.Date(2026, 11, 30, 22, 30, 0, 0, time.UTC)
	e.session(sessionRow{user: u1, connector: a.connectors[0].ID, state: "completed", energyWh: 1, costRWF: 50,
		startedAt: ptr(dec1.Add(-time.Minute)), stoppedAt: ptr(dec1)})
	// A failed session today: not revenue.
	e.session(sessionRow{user: u1, connector: b.connectors[0].ID, state: "failed", costRWF: 0,
		stoppedAt: ptr(now.Add(-time.Minute))})
	// Active: charging and stop_requested.
	e.session(sessionRow{user: u1, connector: a.connectors[0].ID, state: "charging", txID: ptr(101), energyWh: 400,
		costRWF: 140, startedAt: ptr(now.Add(-10 * time.Minute))})
	_ = s1

	// Payments: one failed today, one failed yesterday, one successful.
	e.payment(u1, 5000, "failed", now.Add(-time.Hour))
	e.payment(u1, 5000, "failed", kigaliMidnight.Add(-time.Minute))
	p := e.payment(u1, 5000, "successful", now.Add(-2*time.Hour))
	e.credit(p, w1, 5000)

	require.NoError(t, alerts.Raise(e.ctx, e.pool, "amount_mismatch", "payment:x", "first"))
	require.NoError(t, alerts.Raise(e.ctx, e.pool, "lost_contact", "charger:y", "second"))
	e.exec(`UPDATE notifications SET resolved_at = now() WHERE code = 'lost_contact'`)

	r := e.do(http.MethodGet, "/api/v1/admin/dashboard", e.admin(), nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	d := r.data()
	assert.EqualValues(t, 2, d["stations"])
	ch := d["chargers"].(map[string]any)
	assert.EqualValues(t, 2, ch["total"])
	assert.EqualValues(t, 1, ch["online"])
	assert.EqualValues(t, 1, ch["offline"])
	cn := d["connectors"].(map[string]any)
	assert.EqualValues(t, 4, cn["total"])
	assert.EqualValues(t, 1, cn["available"], "only Alpha's enabled connector on a live charger")
	assert.EqualValues(t, 1, d["active_sessions"])
	assert.EqualValues(t, 1234, d["energy_today_wh"])
	assert.EqualValues(t, 432, d["revenue_today_rwf"])
	assert.EqualValues(t, 432+1000+50, d["revenue_month_rwf"])
	assert.EqualValues(t, 2, d["customers"])
	assert.EqualValues(t, 1, d["failed_payments_today"])
	al := d["alerts"].(map[string]any)
	assert.EqualValues(t, 1, al["open"])
	latest := al["latest"].([]any)
	require.Len(t, latest, 1)
	assert.Equal(t, "amount_mismatch", latest[0].(map[string]any)["code"])
	assert.Equal(t, "Africa/Kigali", d["timezone"])
	assert.Equal(t, kigaliMidnight.Format(time.RFC3339), d["day_start"])

	// Partner and station roles hold chargers:read but the dashboard is staff only.
	for _, role := range []identity.Role{identity.RolePartnerAdmin, identity.RolePartnerStaff, identity.RoleStationManager} {
		r := e.do(http.MethodGet, "/api/v1/admin/dashboard", e.token(role, &a.org.ID), nil)
		assert.Equal(t, http.StatusForbidden, r.status, role)
	}
	r = e.do(http.MethodGet, "/api/v1/admin/dashboard", e.token(identity.RoleSupportAgent, nil), nil)
	assert.Equal(t, http.StatusOK, r.status)
}
