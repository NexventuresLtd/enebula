package admin

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/phone"
	"github.com/enebula/charge/internal/receipts"
	"github.com/enebula/charge/internal/sessions"
	"github.com/enebula/charge/internal/stations"
)

// defaultCSVMaxRows caps one CSV export; a longer list says it is truncated.
const defaultCSVMaxRows = 10000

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
	ReceiptID       *uuid.UUID `json:"receipt_id"`
	ReceiptNumber   *string    `json:"receipt_number"`
	Simulated       bool       `json:"simulated"`
	StartedAt       *time.Time `json:"started_at"`
	StoppedAt       *time.Time `json:"stopped_at"`
	CreatedAt       time.Time  `json:"created_at"`
}

const sessionColumns = `cs.id, cs.state, cs.user_id, coalesce(u.phone, ''), s.id, s.name, ch.id, ch.identity,
	cn.id, cn.connector_no, cs.ocpp_tx_id, cs.energy_wh, cs.cost_rwf, cs.unbilled_rwf, cs.stop_reason, r.id, r.number,
	cs.simulated, cs.started_at, cs.stopped_at, cs.created_at`

const sessionFrom = ` FROM charging_sessions cs JOIN users u ON u.id = cs.user_id
	JOIN connectors cn ON cn.id = cs.connector_id JOIN chargers ch ON ch.id = cn.charger_id
	JOIN stations s ON s.id = ch.station_id LEFT JOIN receipts r ON r.session_id = cs.id `

func scanSession(r pgx.Row) (Session, error) {
	var x Session
	err := r.Scan(&x.ID, &x.State, &x.UserID, &x.CustomerPhone, &x.StationID, &x.StationName, &x.ChargerID,
		&x.ChargerIdentity, &x.ConnectorID, &x.ConnectorNo, &x.OCPPTxID, &x.EnergyWh, &x.CostRWF, &x.UnbilledRWF,
		&x.StopReason, &x.ReceiptID, &x.ReceiptNumber, &x.Simulated, &x.StartedAt, &x.StoppedAt, &x.CreatedAt)
	if x.CustomerPhone != "" {
		x.CustomerPhone = phone.Mask(x.CustomerPhone)
	}
	x.CreatedAt = x.CreatedAt.UTC()
	for _, t := range []*time.Time{x.StartedAt, x.StoppedAt} {
		if t != nil {
			*t = t.UTC()
		}
	}
	return x, err
}

// listSessions pages through the sessions visible in sc (newest first)
// whose state is state ("" any, "active" not final) and, when user is set,
// of that customer.
func listSessions(ctx context.Context, q db.Querier, sc stations.Scope, state string, user uuid.UUID, limit,
	offset int) ([]Session, int, error) {
	args := []any{}
	where := sc.Predicate("s.organization_id", &args)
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
	if err := q.QueryRow(ctx, `SELECT count(*)`+sessionFrom+`WHERE `+where, args...).Scan(&total); err != nil {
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

// SessionByID returns one session visible in sc; errNotFound for another
// organization's, exactly like an unknown one.
func (s *Service) SessionByID(ctx context.Context, sc stations.Scope, id uuid.UUID) (Session, error) {
	args := []any{id}
	where := "cs.id = $1 AND " + sc.Predicate("s.organization_id", &args)
	x, err := scanSession(s.pool.QueryRow(ctx, `SELECT `+sessionColumns+sessionFrom+`WHERE `+where, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, errNotFound
	}
	return x, err
}

func (s *Service) handleSession(c fiber.Ctx) error {
	sc, err := scopeOf(c)
	if err != nil {
		return err
	}
	id, err := pathID(c)
	if err != nil {
		return err
	}
	x, err := s.SessionByID(c.Context(), sc, id)
	if err != nil {
		return err
	}
	return httpx.OK(c, x)
}

// handleResolve resolves a reconciliation_pending session through the
// sessions service (settle from a final reading, capped by the kept hold, or
// release with nothing more charged), audited in the same transaction.
func (s *Service) handleResolve(c fiber.Ctx) error {
	p, err := principal(c)
	if err != nil {
		return err
	}
	id, err := pathID(c)
	if err != nil {
		return err
	}
	var body struct {
		Reason        string `json:"reason"`
		Action        string `json:"action"`
		FinalEnergyWh *int64 `json:"final_energy_wh"`
	}
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	reason, err := cleanReason(body.Reason)
	if err != nil {
		return err
	}
	sess, err := s.sessions.Resolve(c.Context(), sessions.ActorOf(p).WithNote(redact(reason)), id,
		sessions.ResolveInput{Action: body.Action, FinalEnergyWh: body.FinalEnergyWh})
	if err != nil {
		return sessionsFail(c, err)
	}
	x, err := s.SessionByID(c.Context(), stations.ScopeFor(p), sess.ID)
	if err != nil {
		return err
	}
	return httpx.OK(c, x)
}

func (s *Service) handleSessions(c fiber.Ctx) error {
	sc, err := scopeOf(c)
	if err != nil {
		return err
	}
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
		page.Limit = s.csvMaxRows
	}
	list, total, err := listSessions(c.Context(), s.pool, sc, state, uuid.Nil, page.Limit, page.Offset)
	if err != nil {
		return err
	}
	if !asCSV {
		return httpx.OK(c, list, pageMeta(total, page))
	}
	rows := make([][]any, len(list))
	for i, x := range list {
		rows[i] = []any{x.ID, x.State, x.CustomerPhone, x.StationName, x.ChargerIdentity, x.ConnectorNo, x.OCPPTxID,
			x.EnergyWh, x.CostRWF, x.UnbilledRWF, x.StopReason, x.ReceiptNumber, x.Simulated, x.StartedAt, x.StoppedAt, x.CreatedAt}
	}
	truncated := ""
	if end := page.Offset + len(list); end < total && len(list) > 0 {
		truncated = fmt.Sprintf("this file holds sessions %d to %d of %d; export again with offset=%d for the rest",
			page.Offset+1, end, total, end)
	}
	return s.sendCSV(c, "sessions", []string{"id", "state", "customer_phone", "station", "charger", "connector_no",
		"ocpp_tx_id", "energy_wh", "cost_rwf", "unbilled_rwf", "stop_reason", "receipt_number", "simulated", "started_at", "stopped_at",
		"created_at"}, rows, truncated)
}

// handleReceipt returns a receipt whose station the caller's scope sees;
// another organization's receipt is 404 like an unknown one.
func (s *Service) handleReceipt(c fiber.Ctx) error {
	sc, err := scopeOf(c)
	if err != nil {
		return err
	}
	id, err := pathID(c)
	if err != nil {
		return err
	}
	r, err := s.receipts.GetInScope(c.Context(), sc, id)
	if errors.Is(err, receipts.ErrNotFound) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	return httpx.OK(c, r)
}
