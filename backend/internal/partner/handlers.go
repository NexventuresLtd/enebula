package partner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/phone"
	"github.com/enebula/charge/internal/reporting"
	"github.com/enebula/charge/internal/server"
	"github.com/enebula/charge/internal/stations"
	"github.com/enebula/charge/internal/tariff"
)

// Options are NewService's collaborators.
type Options struct {
	Pool         *pgxpool.Pool
	Clock        clock.Clock // defaults to clock.Real
	Stations     *stations.Service
	OfflineAfter time.Duration // a charger silent for longer is offline (cfg.OfflineAfter)
}

// Service implements the partner API.
type Service struct {
	pool         *pgxpool.Pool
	clock        clock.Clock
	stations     *stations.Service
	offlineAfter time.Duration
}

// NewService checks its options and builds the service.
func NewService(o Options) (*Service, error) {
	if o.Pool == nil || o.Stations == nil {
		return nil, errors.New("partner: a database pool and the stations service are required")
	}
	if o.OfflineAfter <= 0 {
		return nil, errors.New("partner: OfflineAfter must be positive")
	}
	if o.Clock == nil {
		o.Clock = clock.Real
	}
	return &Service{pool: o.Pool, clock: o.Clock, stations: o.Stations, offlineAfter: o.OfflineAfter}, nil
}

// Mount registers the partner routes, all partner:read and scoped to the
// caller's organization. identity.Mount must come first.
//
//	GET /partner/summary
//	GET /partner/chargers?limit&offset
//	GET /partner/sessions?limit&offset
func Mount(s *Service) server.Mount {
	return func(r fiber.Router, _ server.Deps) {
		read := identity.Require(identity.PermPartnerRead)
		g := r.Group("/partner")
		g.Get("/summary", read, s.handleSummary)
		g.Get("/chargers", read, s.handleChargers)
		g.Get("/sessions", read, s.handleSessions)
	}
}

// Amounts is what Enebula owes the hotel (Billing).
type Amounts struct {
	UtilityRWF      int64 `json:"utility_rwf"`
	HostFeeRWF      int64 `json:"host_fee_rwf"`
	RevenueShareRWF int64 `json:"revenue_share_rwf"`
	TotalRWF        int64 `json:"total_rwf"`
}

// amountsOf bills a session on its own snapshotted terms. The share is of
// what the customer paid, so unbilled (cost that was never collected) is out.
func amountsOf(energyWh, costRWF, unbilledRWF int64, t tariff.Snapshot) Amounts {
	var a Amounts
	a.UtilityRWF, a.HostFeeRWF, a.RevenueShareRWF, a.TotalRWF = Billing(SessionBilling{
		EnergyWh: energyWh, CostRWF: max(costRWF-unbilledRWF, 0), BuyPerKWh: t.BuyPerKWh,
		HostFeePerSession: t.HostFeePerSession, VATBps: t.UtilityVAT(), RevenueShareBps: t.RevenueShareBps,
	})
	return a
}

// Totals sums completed sessions.
type Totals struct {
	Sessions int64 `json:"sessions"`
	EnergyWh int64 `json:"energy_wh"`
	Amounts
}

func (t *Totals) add(energyWh int64, a Amounts) {
	t.Sessions++
	t.EnergyWh = add(t.EnergyWh, energyWh)
	t.UtilityRWF = add(t.UtilityRWF, a.UtilityRWF)
	t.HostFeeRWF = add(t.HostFeeRWF, a.HostFeeRWF)
	t.RevenueShareRWF = add(t.RevenueShareRWF, a.RevenueShareRWF)
	t.TotalRWF = add(t.TotalRWF, a.TotalRWF)
}

// Period is the totals of the sessions that stopped since From. They include
// simulated sessions; Simulated is that part of them, which is test data and
// not money owed.
type Period struct {
	From time.Time `json:"from"`
	Totals
	Simulated Totals `json:"simulated"`
}

// Summary is the hotel's billing for the running Kigali day, week (from
// Monday), month and year.
type Summary struct {
	AsOf     time.Time `json:"as_of"`
	Timezone string    `json:"timezone"`
	Today    Period    `json:"today"`
	Week     Period    `json:"week"`
	Month    Period    `json:"month"`
	Year     Period    `json:"year"`
}

const sessionFrom = ` FROM charging_sessions cs JOIN users u ON u.id = cs.user_id
	JOIN connectors cn ON cn.id = cs.connector_id JOIN chargers ch ON ch.id = cn.charger_id
	JOIN stations s ON s.id = ch.station_id `

// Summary bills every completed session visible in sc since the earliest
// period start, row by row, so the totals are the sums of the rounded rows.
func (s *Service) Summary(ctx context.Context, sc stations.Scope) (Summary, error) {
	now := s.clock.Now().UTC()
	out := Summary{AsOf: now, Timezone: reporting.Kigali.String(),
		Today: Period{From: reporting.DayStart(now)}, Week: Period{From: reporting.WeekStart(now)},
		Month: Period{From: reporting.MonthStart(now)}, Year: Period{From: reporting.YearStart(now)}}
	first := out.Year.From
	if out.Week.From.Before(first) { // the first days of January
		first = out.Week.From
	}
	args := []any{first}
	rows, err := s.pool.Query(ctx, `SELECT cs.stopped_at, cs.simulated, cs.energy_wh, cs.cost_rwf, cs.unbilled_rwf,
		cs.tariff_snapshot`+sessionFrom+`WHERE cs.state = 'completed' AND cs.stopped_at >= $1 AND `+
		sc.Predicate("s.organization_id", &args), args...)
	if err != nil {
		return Summary{}, fmt.Errorf("partner: summary: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			stopped                time.Time
			simulated              bool
			energy, cost, unbilled int64
			terms                  tariff.Snapshot
		)
		if err := rows.Scan(&stopped, &simulated, &energy, &cost, &unbilled, &terms); err != nil {
			return Summary{}, fmt.Errorf("partner: summary: %w", err)
		}
		a := amountsOf(energy, cost, unbilled, terms)
		for _, p := range []*Period{&out.Today, &out.Week, &out.Month, &out.Year} {
			if stopped.Before(p.From) {
				continue
			}
			p.add(energy, a)
			if simulated {
				p.Simulated.add(energy, a)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return Summary{}, fmt.Errorf("partner: summary: %w", err)
	}
	return out, nil
}

// Session is one charging session as the hotel sees it. Billing is nil unless
// the session is completed.
type Session struct {
	ID              uuid.UUID  `json:"id"`
	State           string     `json:"state"`
	StationName     string     `json:"station_name"`
	ChargerIdentity string     `json:"charger_identity"`
	ChargerName     string     `json:"charger_name"`
	ConnectorNo     int        `json:"connector_no"`
	CustomerPhone   string     `json:"customer_phone"`
	EnergyWh        int64      `json:"energy_wh"`
	Billing         *Amounts   `json:"billing"`
	Simulated       bool       `json:"simulated"`
	StopReason      *string    `json:"stop_reason"`
	StartedAt       *time.Time `json:"started_at"`
	StoppedAt       *time.Time `json:"stopped_at"`
	CreatedAt       time.Time  `json:"created_at"`
}

// Sessions pages through the sessions visible in sc, newest first.
func (s *Service) Sessions(ctx context.Context, sc stations.Scope, limit, offset int) ([]Session, int, error) {
	args := []any{}
	where := `WHERE ` + sc.Predicate("s.organization_id", &args)
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*)`+sessionFrom+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("partner: sessions: %w", err)
	}
	args = append(args, limit, offset)
	rows, err := s.pool.Query(ctx, `SELECT cs.id, cs.state, s.name, ch.identity, ch.name, cn.connector_no,
		coalesce(u.phone, ''), cs.energy_wh, cs.cost_rwf, cs.unbilled_rwf, cs.tariff_snapshot, cs.simulated,
		cs.stop_reason, cs.started_at, cs.stopped_at, cs.created_at`+sessionFrom+where+
		fmt.Sprintf(` ORDER BY cs.created_at DESC, cs.id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, fmt.Errorf("partner: sessions: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Session, error) {
		var (
			x              Session
			cost, unbilled int64
			terms          tariff.Snapshot
		)
		if err := r.Scan(&x.ID, &x.State, &x.StationName, &x.ChargerIdentity, &x.ChargerName, &x.ConnectorNo,
			&x.CustomerPhone, &x.EnergyWh, &cost, &unbilled, &terms, &x.Simulated, &x.StopReason, &x.StartedAt,
			&x.StoppedAt, &x.CreatedAt); err != nil {
			return Session{}, err
		}
		x.CustomerPhone = maskPhone(x.CustomerPhone)
		x.StartedAt, x.StoppedAt, x.CreatedAt = utc(x.StartedAt), utc(x.StoppedAt), x.CreatedAt.UTC()
		if x.State == "completed" {
			a := amountsOf(x.EnergyWh, cost, unbilled, terms)
			x.Billing = &a
		}
		return x, nil
	})
	if err != nil {
		return nil, 0, fmt.Errorf("partner: sessions: %w", err)
	}
	return out, total, nil
}

// Charger is one of the hotel's chargers with the live state of its connectors.
type Charger struct {
	ID          uuid.UUID   `json:"id"`
	Identity    string      `json:"identity"`
	Name        string      `json:"name"`
	StationID   uuid.UUID   `json:"station_id"`
	StationName string      `json:"station_name"`
	RatedKW     float64     `json:"rated_kw"`
	Simulated   bool        `json:"simulated"`
	Online      bool        `json:"online"`
	LastSeenAt  *time.Time  `json:"last_seen_at"`
	Connectors  []Connector `json:"connectors"`
}

// Connector is one plug: what customers are told about it, and its unfinished
// session, if any.
type Connector struct {
	ID            uuid.UUID                `json:"id"`
	ConnectorNo   int                      `json:"connector_no"`
	Type          stations.ConnectorType   `json:"type"`
	Status        stations.ConnectorStatus `json:"status"`
	ActiveSession *ActiveSession           `json:"active_session"`
}

// ActiveSession is the unfinished session on a connector.
type ActiveSession struct {
	ID            uuid.UUID  `json:"id"`
	State         string     `json:"state"`
	CustomerPhone string     `json:"customer_phone"`
	EnergyWh      int64      `json:"energy_wh"`
	StartedAt     *time.Time `json:"started_at"`
}

// Chargers pages through the chargers visible in sc, by identity.
func (s *Service) Chargers(ctx context.Context, sc stations.Scope, limit, offset int) ([]Charger, int, error) {
	list, total, err := s.stations.ListChargers(ctx, sc, stations.ChargerFilter{}, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	now := s.clock.Now()
	out := make([]Charger, len(list))
	ids := make([]uuid.UUID, len(list))
	index := make(map[uuid.UUID]int, len(list))
	for i, c := range list {
		link := stations.ChargerState{Connected: c.Connected}
		if c.LastSeenAt != nil {
			link.LastSeen = *c.LastSeenAt
		}
		out[i] = Charger{ID: c.ID, Identity: c.Identity, Name: c.Name, StationID: c.StationID, RatedKW: c.RatedKW,
			Simulated: c.IsSimulated, LastSeenAt: utc(c.LastSeenAt), Connectors: []Connector{},
			// The link alone: an enabled connector is offline only when its charger is.
			Online: stations.EffectiveStatus(stations.ConnectorState{Enabled: true}, link, now, s.offlineAfter) !=
				stations.StatusOffline}
		ids[i], index[c.ID] = c.ID, i
	}

	args := []any{ids}
	rows, err := s.pool.Query(ctx, `SELECT ch.id, s.name, ch.connected, ch.last_seen_at, cn.id, cn.connector_no, cn.type,
			coalesce(cn.ocpp_status, ''), cn.enabled AND ch.enabled AND s.enabled,
			EXISTS (SELECT 1 FROM maintenance_records m WHERE m.closed_at IS NULL AND m.charger_id = ch.id
			        AND (m.connector_id IS NULL OR m.connector_id = cn.id)),
			cs.id, cs.state, coalesce(u.phone, ''), coalesce(cs.energy_wh, 0), cs.started_at
		FROM chargers ch JOIN stations s ON s.id = ch.station_id LEFT JOIN connectors cn ON cn.charger_id = ch.id
		LEFT JOIN charging_sessions cs ON cs.connector_id = cn.id AND cs.state NOT IN ('completed', 'failed')
		LEFT JOIN users u ON u.id = cs.user_id
		WHERE ch.id = ANY($1) AND `+sc.Predicate("s.organization_id", &args)+` ORDER BY cn.connector_no`, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("partner: chargers: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			chargerID              uuid.UUID
			station, ocpp          string
			link                   stations.ChargerState
			lastSeen               *time.Time
			connectorID, sessionID *uuid.UUID
			no                     *int
			typ                    *stations.ConnectorType
			enabled                *bool
			maintenance            bool
			state                  *string
			active                 ActiveSession
		)
		if err := rows.Scan(&chargerID, &station, &link.Connected, &lastSeen, &connectorID, &no, &typ, &ocpp, &enabled,
			&maintenance, &sessionID, &state, &active.CustomerPhone, &active.EnergyWh, &active.StartedAt); err != nil {
			return nil, 0, fmt.Errorf("partner: chargers: %w", err)
		}
		c := &out[index[chargerID]]
		c.StationName = station
		if connectorID == nil { // a charger with no connectors
			continue
		}
		if lastSeen != nil {
			link.LastSeen = *lastSeen
		}
		cn := Connector{ID: *connectorID, ConnectorNo: *no, Type: *typ, Status: stations.EffectiveStatus(
			stations.ConnectorState{OCPPStatus: ocpp, Enabled: *enabled, MaintenanceOpen: maintenance}, link, now,
			s.offlineAfter)}
		if sessionID != nil {
			active.ID, active.State = *sessionID, *state
			active.CustomerPhone, active.StartedAt = maskPhone(active.CustomerPhone), utc(active.StartedAt)
			cn.ActiveSession = &active
		}
		c.Connectors = append(c.Connectors, cn)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("partner: chargers: %w", err)
	}
	return out, total, nil
}

// maskPhone is what a hotel sees of a customer's number:
// "+250788456123" -> "+250 78* *** 123". Any other shape gets phone.Mask.
func maskPhone(e164 string) string {
	switch {
	case e164 == "":
		return ""
	case len(e164) == 13 && strings.HasPrefix(e164, "+250"):
		return "+250 " + e164[4:6] + "* *** " + e164[10:]
	}
	return phone.Mask(e164)
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

var errNoPrincipal = errors.New("partner: route without identity.Require")

func scopeOf(c fiber.Ctx) (stations.Scope, error) {
	p, ok := identity.PrincipalFrom(c)
	if !ok {
		return stations.Scope{}, errNoPrincipal
	}
	return stations.ScopeFor(p), nil
}

func (s *Service) handleSummary(c fiber.Ctx) error {
	sc, err := scopeOf(c)
	if err != nil {
		return err
	}
	out, err := s.Summary(c.Context(), sc)
	if err != nil {
		return err
	}
	return httpx.OK(c, out)
}

func (s *Service) handleChargers(c fiber.Ctx) error { return paged(c, s.Chargers) }
func (s *Service) handleSessions(c fiber.Ctx) error { return paged(c, s.Sessions) }

// paged serves one scoped, paginated list.
func paged[T any](c fiber.Ctx, list func(context.Context, stations.Scope, int, int) ([]T, int, error)) error {
	sc, err := scopeOf(c)
	if err != nil {
		return err
	}
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	out, total, err := list(c.Context(), sc, page.Limit, page.Offset)
	if err != nil {
		return err
	}
	return httpx.OK(c, out, fiber.Map{"total": total, "limit": page.Limit, "offset": page.Offset})
}
