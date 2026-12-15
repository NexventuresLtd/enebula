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

	// The 14-day trend: Kigali days, today last, empty days zero.
	daily := d["daily"].([]any)
	require.Len(t, daily, 14)
	day := func(i int) map[string]any { return daily[i].(map[string]any) }
	assert.Equal(t, "2026-12-01", day(0)["date"])
	assert.EqualValues(t, 50, day(0)["revenue_rwf"], "00:30 in Kigali on 1 December is that day's")
	assert.Equal(t, "2026-12-13", day(12)["date"])
	assert.EqualValues(t, 9999, day(12)["energy_wh"], "one second before midnight is yesterday")
	assert.Equal(t, "2026-12-14", day(13)["date"])
	assert.EqualValues(t, 1234, day(13)["energy_wh"])
	assert.EqualValues(t, 432, day(13)["revenue_rwf"])
	assert.EqualValues(t, 1, day(13)["sessions"])
	assert.EqualValues(t, 0, day(5)["sessions"])
	assert.EqualValues(t, 0, day(13)["simulated"].(map[string]any)["sessions"])

	// Partner and station roles hold chargers:read but the dashboard is staff only.
	for _, role := range []identity.Role{identity.RolePartnerAdmin, identity.RolePartnerStaff, identity.RoleStationManager} {
		r := e.do(http.MethodGet, "/api/v1/admin/dashboard", e.token(role, &a.org.ID), nil)
		assert.Equal(t, http.StatusForbidden, r.status, role)
	}
}

// support_agent sees the dashboard but not the money: without finance:read
// every revenue field is null, never 0.
func TestDashboard_RevenueNullWithoutFinanceRead(t *testing.T) {
	e := newEnv(t)
	s := e.site("Revenue Hotel")
	u, w, _ := e.customer()
	e.topUp(u, w, 5000)
	e.completed(s, u, 1234)
	for role, sees := range map[identity.Role]bool{identity.RoleSupportAgent: false, identity.RoleOperationsManager: true} {
		r := e.do(http.MethodGet, "/api/v1/admin/dashboard", e.token(role, nil), nil)
		require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
		d := r.data()
		assert.EqualValues(t, 1234, d["energy_today_wh"], role)
		for _, m := range []map[string]any{d, d["simulated"].(map[string]any)} {
			for _, k := range []string{"revenue_today_rwf", "revenue_month_rwf"} {
				v, present := m[k]
				assert.True(t, present, "%s %s", role, k)
				assert.Equal(t, sees, v != nil, "%s %s = %v", role, k, v)
			}
		}
	}
}

// Simulated sessions and simulator payments are only in "simulated".
func TestDashboard_SimulatedApart(t *testing.T) {
	e := newEnv(t)
	real, sim := e.site("Real Hotel"), e.site("Sim Hotel")
	e.simulate(sim)
	u, w, _ := e.customer()
	e.topUp(u, w, 5000)
	e.completed(real, u, 1234) // 432
	e.completed(sim, u, 1000)  // 350
	u2, w2, _ := e.customer()
	e.topUp(u2, w2, 5000)
	e.charging(sim, u2)
	e.exec(`UPDATE payments SET provider = 'simulator' WHERE id = $1`, e.payment(u, 100, "failed", now))

	r := e.do(http.MethodGet, "/api/v1/admin/dashboard", e.admin(), nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	d := r.data()
	assert.EqualValues(t, 0, d["active_sessions"])
	assert.EqualValues(t, 1234, d["energy_today_wh"])
	assert.EqualValues(t, 432, d["revenue_today_rwf"])
	assert.EqualValues(t, 432, d["revenue_month_rwf"])
	assert.EqualValues(t, 0, d["failed_payments_today"])
	assert.Equal(t, map[string]any{"active_sessions": 1.0, "energy_today_wh": 1000.0, "revenue_today_rwf": 350.0,
		"revenue_month_rwf": 350.0, "failed_payments_today": 1.0}, d["simulated"])
}

// Day and month are Kigali periods (UTC+2) computed on the injected clock: at
// 22:30 UTC it is already the next day (and, on the last day of a month, the
// next month) in Kigali.
func TestDashboard_KigaliBoundariesAt2230UTC(t *testing.T) {
	e := newEnv(t)
	s := e.site("Boundary Hotel")
	u, _, _ := e.customer()
	at := time.Date(2026, 11, 30, 22, 30, 0, 0, time.UTC) // 1 Dec 00:30 in Kigali
	e.clk.Set(at)
	kigaliMidnight := time.Date(2026, 11, 30, 22, 0, 0, 0, time.UTC)
	stopped := func(t time.Time, cost int64) {
		e.session(sessionRow{user: u, connector: s.connectors[0].ID, state: "completed", energyWh: cost, costRWF: cost,
			startedAt: ptr(t.Add(-time.Minute)), stoppedAt: ptr(t), createdAtAt: t.Add(-time.Hour)})
	}
	stopped(kigaliMidnight, 10)                                  // 1 Dec 00:00 Kigali: today and this month
	stopped(at.Add(-time.Minute), 20)                            // 1 Dec 00:29 Kigali: today
	stopped(kigaliMidnight.Add(-time.Second), 400)               // 30 Nov 23:59:59 Kigali: last month
	stopped(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC), 800) // 30 Nov in both zones: neither

	r := e.do(http.MethodGet, "/api/v1/admin/dashboard", e.admin(), nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	d := r.data()
	assert.Equal(t, kigaliMidnight.Format(time.RFC3339), d["day_start"])
	assert.Equal(t, kigaliMidnight.Format(time.RFC3339), d["month_start"], "1 Dec 00:00 Kigali")
	assert.EqualValues(t, 30, d["revenue_today_rwf"])
	assert.EqualValues(t, 30, d["revenue_month_rwf"])
	assert.EqualValues(t, 30, d["energy_today_wh"])

	// Mid-month at 22:30 UTC: the day has turned, the month has not.
	at = time.Date(2026, 12, 14, 22, 30, 0, 0, time.UTC) // 15 Dec 00:30 Kigali
	e.clk.Set(at)
	r = e.do(http.MethodGet, "/api/v1/admin/dashboard", e.admin(), nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	d = r.data()
	assert.Equal(t, time.Date(2026, 12, 14, 22, 0, 0, 0, time.UTC).Format(time.RFC3339), d["day_start"])
	assert.EqualValues(t, 0, d["revenue_today_rwf"])
	assert.EqualValues(t, 30, d["revenue_month_rwf"], "December so far")
}
