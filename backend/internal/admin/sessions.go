package admin

import (
	"context"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/phone"
)

// csvMaxRows caps one CSV export.
const csvMaxRows = 10000

// sessionStates are the charging_sessions states; "active" is every state
// that is not final.
var sessionStates = map[string]bool{
	"created": true, "payment_pending": true, "authorized": true, "start_requested": true, "starting": true,
	"charging": true, "stop_requested": true, "stopping": true, "completed": true, "failed": true,
	"interrupted": true, "reconciliation_pending": true, "active": true,
}

// Session is one charging session as staff see it: the customer's phone is
// masked.
type Session struct {
	ID              uuid.UUID  `json:"id"`
	State           string     `json:"state"`
	UserID          uuid.UUID  `json:"user_id"`
	CustomerPhone   string     `json:"customer_phone"`
	StationID       uuid.UUID  `json:"station_id"`
	StationName     string     `json:"station_name"`
	ChargerID       uuid.UUID  `json:"charger_id"`
	ChargerIdentity string     `json:"charger_identity"`
	ConnectorID     uuid.UUID  `json:"connector_id"`
	ConnectorNo     int        `json:"connector_no"`
	OCPPTxID        *int       `json:"ocpp_tx_id"`
	EnergyWh        int64      `json:"energy_wh"`
	CostRWF         int64      `json:"cost_rwf"`
	UnbilledRWF     int64      `json:"unbilled_rwf"`
	StopReason      *string    `json:"stop_reason"`
	Simulated       bool       `json:"simulated"`
	StartedAt       *time.Time `json:"started_at"`
	StoppedAt       *time.Time `json:"stopped_at"`
	CreatedAt       time.Time  `json:"created_at"`
}

const sessionColumns = `cs.id, cs.state, cs.user_id, coalesce(u.phone, ''), s.id, s.name, ch.id, ch.identity,
	cn.id, cn.connector_no, cs.ocpp_tx_id, cs.energy_wh, cs.cost_rwf, cs.unbilled_rwf, cs.stop_reason, cs.simulated,
	cs.started_at, cs.stopped_at, cs.created_at`

const sessionFrom = ` FROM charging_sessions cs JOIN users u ON u.id = cs.user_id
	JOIN connectors cn ON cn.id = cs.connector_id JOIN chargers ch ON ch.id = cn.charger_id
	JOIN stations s ON s.id = ch.station_id `

func scanSession(r pgx.Row) (Session, error) {
	var x Session
	err := r.Scan(&x.ID, &x.State, &x.UserID, &x.CustomerPhone, &x.StationID, &x.StationName, &x.ChargerID,
		&x.ChargerIdentity, &x.ConnectorID, &x.ConnectorNo, &x.OCPPTxID, &x.EnergyWh, &x.CostRWF, &x.UnbilledRWF,
		&x.StopReason, &x.Simulated, &x.StartedAt, &x.StoppedAt, &x.CreatedAt)
	if x.CustomerPhone != "" {
		x.CustomerPhone = phone.Mask(x.CustomerPhone)
	}
	x.CreatedAt = x.CreatedAt.UTC()
	return x, err
}

// listSessions pages through sessions (newest first) whose state is state
// ("" any, "active" not final) and, when user is set, of that customer.
func listSessions(ctx context.Context, q db.Querier, state string, user uuid.UUID, limit, offset int) ([]Session, int, error) {
	where := "TRUE"
	args := []any{}
	switch state {
	case "":
	case "active":
		where += " AND cs.state NOT IN " + finalStates
	default:
		args = append(args, state)
		where += fmt.Sprintf(" AND cs.state = $%d", len(args))
	}
	if user != uuid.Nil {
		args = append(args, user)
		where += fmt.Sprintf(" AND cs.user_id = $%d", len(args))
	}
	var total int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM charging_sessions cs WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := q.Query(ctx, `SELECT `+sessionColumns+sessionFrom+`WHERE `+where+
		fmt.Sprintf(` ORDER BY cs.created_at DESC, cs.id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Session, error) { return scanSession(r) })
	return out, total, err
}

func (s *Service) handleSessions(c fiber.Ctx) error {
	asCSV, err := wantCSV(c)
	if err != nil {
		return err
	}
	state := c.Query("state")
	if state != "" && !sessionStates[state] {
		return invalid("state is not a session state")
	}
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	if asCSV {
		// An export is not paged: up to csvMaxRows rows from offset.
		page.Limit = csvMaxRows
	}
	list, total, err := listSessions(c.Context(), s.pool, state, uuid.Nil, page.Limit, page.Offset)
	if err != nil {
		return err
	}
	if !asCSV {
		return httpx.OK(c, list, pageMeta(total, page))
	}
	rows := make([][]any, len(list))
	for i, x := range list {
		rows[i] = []any{x.ID, x.State, x.CustomerPhone, x.StationName, x.ChargerIdentity, x.ConnectorNo, x.OCPPTxID,
			x.EnergyWh, x.CostRWF, x.UnbilledRWF, x.StopReason, x.Simulated, x.StartedAt, x.StoppedAt, x.CreatedAt}
	}
	return s.sendCSV(c, "sessions", []string{"id", "state", "customer_phone", "station", "charger", "connector_no",
		"ocpp_tx_id", "energy_wh", "cost_rwf", "unbilled_rwf", "stop_reason", "simulated", "started_at", "stopped_at",
		"created_at"}, rows)
}
