package admin

import (
	"context"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/stations"
)

// Dashboard is the command center's first screen, for the whole network.
// Revenue is recognized revenue: what completed sessions actually charged
// (cost_rwf - unbilled_rwf, the amount their receipts and the ledger show),
// never payment volume. Today and this month are Africa/Kigali periods
// (UTC+2) on the injected clock; energy and revenue count sessions by the
// time they were settled, as finance does. The revenue fields are null for a
// caller without finance:read. The organization view is the partner dashboard
// (Task 19).
type Dashboard struct {
	AsOf                time.Time       `json:"as_of"`
	Timezone            string          `json:"timezone"`
	DayStart            time.Time       `json:"day_start"`
	MonthStart          time.Time       `json:"month_start"`
	Stations            int64           `json:"stations"`
	Chargers            ChargerCounts   `json:"chargers"`
	Connectors          ConnectorCounts `json:"connectors"`
	ActiveSessions      int64           `json:"active_sessions"`
	EnergyTodayWh       int64           `json:"energy_today_wh"`
	RevenueTodayRWF     *int64          `json:"revenue_today_rwf"`
	RevenueMonthRWF     *int64          `json:"revenue_month_rwf"`
	Customers           int64           `json:"customers"`
	FailedPaymentsToday int64           `json:"failed_payments_today"`
	Simulated           SimulatedToday  `json:"simulated"`
	Alerts              DashboardAlerts `json:"alerts"`
	// Daily is the last DailyDays Kigali days, oldest first, today last.
	Daily []DayTotals `json:"daily"`
}

// DailyDays is how many days the dashboard's trend covers.
const DailyDays = 14

// DayTotals is what sessions settled on one Kigali day add up to, simulated
// ones apart. Revenue is null without finance:read.
type DayTotals struct {
	Date       string  `json:"date"` // YYYY-MM-DD
	Sessions   int64   `json:"sessions"`
	EnergyWh   int64   `json:"energy_wh"`
	RevenueRWF *int64  `json:"revenue_rwf"`
	Simulated  DayPart `json:"simulated"`
}

// DayPart is the simulated part of a day.
type DayPart struct {
	Sessions   int64  `json:"sessions"`
	EnergyWh   int64  `json:"energy_wh"`
	RevenueRWF *int64 `json:"revenue_rwf"`
}

// SimulatedToday is what simulated chargers and the payment simulator did,
// left out of every other figure.
type SimulatedToday struct {
	ActiveSessions      int64  `json:"active_sessions"`
	EnergyTodayWh       int64  `json:"energy_today_wh"`
	RevenueTodayRWF     *int64 `json:"revenue_today_rwf"`
	RevenueMonthRWF     *int64 `json:"revenue_month_rwf"`
	FailedPaymentsToday int64  `json:"failed_payments_today"`
}

// ChargerCounts: online is connected and heard from within OfflineAfter.
type ChargerCounts struct {
	Total   int64 `json:"total"`
	Online  int64 `json:"online"`
	Offline int64 `json:"offline"`
}

// ConnectorCounts: available is stations.EffectiveStatus == available.
type ConnectorCounts struct {
	Total     int64 `json:"total"`
	Available int64 `json:"available"`
}

// DashboardAlerts are the open alerts: their count and the latest five.
type DashboardAlerts struct {
	Open   int     `json:"open"`
	Latest []Alert `json:"latest"`
}

// finalStates is the SQL list of the states a session ends in.
const finalStates = `('completed', 'failed')`

// Dashboard computes the dashboard at the clock's now. Day and month are
// Kigali periods; energy and revenue count completed sessions by the time they
// were settled. Without withRevenue the revenue fields stay nil.
func (s *Service) Dashboard(ctx context.Context, withRevenue bool) (Dashboard, error) {
	now := s.clock.Now().UTC()
	day, month := dayStart(now), monthStart(now)
	d := Dashboard{AsOf: now, Timezone: kigali.String(), DayStart: day, MonthStart: month}
	var today, thisMonth, simToday, simMonth int64
	err := s.pool.QueryRow(ctx, `
		WITH settled AS MATERIALIZED (
			SELECT simulated, energy_wh, cost_rwf - unbilled_rwf AS revenue, state_changed_at >= $2 AS today
			FROM charging_sessions WHERE state = 'completed' AND state_changed_at >= $4 AND state_changed_at < $3
		)
		SELECT
		  (SELECT count(*) FROM stations),
		  (SELECT count(*) FROM chargers),
		  (SELECT count(*) FROM chargers WHERE connected AND last_seen_at >= $1),
		  (SELECT count(*) FROM users WHERE role = 'customer'),
		  a.n, a.sim, t.energy, t.revenue, t.month, t.sim_energy, t.sim_revenue, t.sim_month, f.n, f.sim
		FROM (SELECT count(*) FILTER (WHERE NOT simulated) AS n, count(*) FILTER (WHERE simulated) AS sim
		      FROM charging_sessions WHERE state NOT IN `+finalStates+`) a,
		     (SELECT coalesce(sum(energy_wh) FILTER (WHERE today AND NOT simulated), 0)::bigint AS energy,
		             coalesce(sum(revenue) FILTER (WHERE today AND NOT simulated), 0)::bigint AS revenue,
		             coalesce(sum(revenue) FILTER (WHERE NOT simulated), 0)::bigint AS month,
		             coalesce(sum(energy_wh) FILTER (WHERE today AND simulated), 0)::bigint AS sim_energy,
		             coalesce(sum(revenue) FILTER (WHERE today AND simulated), 0)::bigint AS sim_revenue,
		             coalesce(sum(revenue) FILTER (WHERE simulated), 0)::bigint AS sim_month FROM settled) t,
		     (SELECT count(*) FILTER (WHERE provider <> $5) AS n, count(*) FILTER (WHERE provider = $5) AS sim
		      FROM payments WHERE status = 'failed' AND status_changed_at >= $2 AND status_changed_at < $3) f`,
		now.Add(-s.offlineAfter), day, day.AddDate(0, 0, 1), month, simulatorProvider,
	).Scan(&d.Stations, &d.Chargers.Total, &d.Chargers.Online, &d.Customers, &d.ActiveSessions, &d.Simulated.ActiveSessions,
		&d.EnergyTodayWh, &today, &thisMonth, &d.Simulated.EnergyTodayWh, &simToday, &simMonth,
		&d.FailedPaymentsToday, &d.Simulated.FailedPaymentsToday)
	if err != nil {
		return Dashboard{}, fmt.Errorf("admin: dashboard: %w", err)
	}
	if withRevenue {
		d.RevenueTodayRWF, d.RevenueMonthRWF = &today, &thisMonth
		d.Simulated.RevenueTodayRWF, d.Simulated.RevenueMonthRWF = &simToday, &simMonth
	}
	d.Chargers.Offline = d.Chargers.Total - d.Chargers.Online

	states, err := connectorStates(ctx, s.pool, nil)
	if err != nil {
		return Dashboard{}, err
	}
	for _, cs := range states {
		d.Connectors.Total++
		if s.effective(cs, now) == stations.StatusAvailable {
			d.Connectors.Available++
		}
	}

	if d.Daily, err = s.daily(ctx, day, withRevenue); err != nil {
		return Dashboard{}, err
	}

	latest, open, err := listAlerts(ctx, s.pool, stations.ScopeAll(), false, 5, 0)
	if err != nil {
		return Dashboard{}, fmt.Errorf("admin: dashboard alerts: %w", err)
	}
	d.Alerts = DashboardAlerts{Open: open, Latest: latest}
	return d, nil
}

// daily adds up the sessions settled on each of the DailyDays Kigali days that
// end with the day starting at today; a day without sessions is all zero.
// Kigali has no daylight saving, so every day is 24 hours.
func (s *Service) daily(ctx context.Context, today time.Time, withRevenue bool) ([]DayTotals, error) {
	first := today.AddDate(0, 0, 1-DailyDays)
	out := make([]DayTotals, DailyDays)
	for i := range out {
		out[i].Date = first.AddDate(0, 0, i).In(kigali).Format(time.DateOnly)
		if withRevenue {
			out[i].RevenueRWF, out[i].Simulated.RevenueRWF = new(int64), new(int64)
		}
	}
	rows, err := s.pool.Query(ctx, `
		SELECT floor(extract(epoch FROM state_changed_at - $1::timestamptz) / 86400)::int AS day, simulated,
		       count(*), coalesce(sum(energy_wh), 0)::bigint, coalesce(sum(cost_rwf - unbilled_rwf), 0)::bigint
		FROM charging_sessions WHERE state = 'completed' AND state_changed_at >= $1 AND state_changed_at < $2
		GROUP BY 1, 2`, first, today.AddDate(0, 0, 1))
	if err != nil {
		return nil, fmt.Errorf("admin: daily totals: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			i                int
			simulated        bool
			n, energy, money int64
		)
		if err := rows.Scan(&i, &simulated, &n, &energy, &money); err != nil {
			return nil, fmt.Errorf("admin: daily totals: %w", err)
		}
		if i < 0 || i >= DailyDays {
			continue
		}
		d := &out[i]
		if simulated {
			d.Simulated.Sessions, d.Simulated.EnergyWh = n, energy
			if withRevenue {
				*d.Simulated.RevenueRWF = money
			}
			continue
		}
		d.Sessions, d.EnergyWh = n, energy
		if withRevenue {
			*d.RevenueRWF = money
		}
	}
	return out, rows.Err()
}

func (s *Service) handleDashboard(c fiber.Ctx) error {
	p, err := principal(c)
	if err != nil {
		return err
	}
	d, err := s.Dashboard(c.Context(), identity.Can(p.Role, identity.PermFinanceRead))
	if err != nil {
		return err
	}
	return httpx.OK(c, d)
}
