package admin

import (
	"context"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/stations"
)

// Dashboard is the command center's first screen, for the whole network.
// Revenue is recognized revenue: what completed sessions actually charged
// (cost_rwf - unbilled_rwf, the amount their receipts and the ledger show),
// never payment volume. Today and this month are Africa/Kigali periods
// (UTC+2) on the injected clock; energy and revenue count sessions by the
// time they stopped. The organization view is the partner dashboard (Task 19).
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
	RevenueTodayRWF     int64           `json:"revenue_today_rwf"`
	RevenueMonthRWF     int64           `json:"revenue_month_rwf"`
	Customers           int64           `json:"customers"`
	FailedPaymentsToday int64           `json:"failed_payments_today"`
	Alerts              DashboardAlerts `json:"alerts"`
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
// Kigali periods; energy and revenue count completed sessions by stop time.
func (s *Service) Dashboard(ctx context.Context) (Dashboard, error) {
	now := s.clock.Now().UTC()
	day, month := dayStart(now), monthStart(now)
	d := Dashboard{AsOf: now, Timezone: kigali.String(), DayStart: day, MonthStart: month}
	err := s.pool.QueryRow(ctx, `
		SELECT
		  (SELECT count(*) FROM stations),
		  (SELECT count(*) FROM chargers),
		  (SELECT count(*) FROM chargers WHERE connected AND last_seen_at >= $1),
		  (SELECT count(*) FROM charging_sessions WHERE state NOT IN `+finalStates+`),
		  (SELECT coalesce(sum(energy_wh), 0)::bigint FROM charging_sessions
		     WHERE state = 'completed' AND stopped_at >= $2 AND stopped_at < $3),
		  (SELECT coalesce(sum(cost_rwf - unbilled_rwf), 0)::bigint FROM charging_sessions
		     WHERE state = 'completed' AND stopped_at >= $2 AND stopped_at < $3),
		  (SELECT coalesce(sum(cost_rwf - unbilled_rwf), 0)::bigint FROM charging_sessions
		     WHERE state = 'completed' AND stopped_at >= $4 AND stopped_at < $3),
		  (SELECT count(*) FROM users WHERE role = 'customer'),
		  (SELECT count(*) FROM payments WHERE status = 'failed' AND status_changed_at >= $2 AND status_changed_at < $3)`,
		now.Add(-s.offlineAfter), day, day.AddDate(0, 0, 1), month,
	).Scan(&d.Stations, &d.Chargers.Total, &d.Chargers.Online, &d.ActiveSessions, &d.EnergyTodayWh,
		&d.RevenueTodayRWF, &d.RevenueMonthRWF, &d.Customers, &d.FailedPaymentsToday)
	if err != nil {
		return Dashboard{}, fmt.Errorf("admin: dashboard: %w", err)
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

	latest, open, err := listAlerts(ctx, s.pool, stations.ScopeAll(), false, 5, 0)
	if err != nil {
		return Dashboard{}, fmt.Errorf("admin: dashboard alerts: %w", err)
	}
	d.Alerts = DashboardAlerts{Open: open, Latest: latest}
	return d, nil
}

func (s *Service) handleDashboard(c fiber.Ctx) error {
	d, err := s.Dashboard(c.Context())
	if err != nil {
		return err
	}
	return httpx.OK(c, d)
}
