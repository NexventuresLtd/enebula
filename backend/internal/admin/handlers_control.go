package admin

import (
	"context"
	"errors"
	"net/http"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/ocpp"
	"github.com/enebula/charge/internal/sessions"
	"github.com/enebula/charge/internal/stations"
)

// command is one validated control request: the caller, the charger (within
// the caller's scope) and the reason.
type command struct {
	actor   identity.Principal
	charger stations.Charger
	reason  string
}

// prepare authenticates, binds body, checks the reason (reasonOf reads it
// from body; 422 reason_required) and loads the :id charger within the
// caller's scope (404 for another organization's, like an unknown one).
func (s *Service) prepare(c fiber.Ctx, body any, reasonOf func() string) (command, error) {
	p, err := principal(c)
	if err != nil {
		return command{}, err
	}
	if _, err := pathID(c); err != nil {
		return command{}, err
	}
	if err := httpx.BindJSON(c, body); err != nil {
		return command{}, err
	}
	reason, err := cleanReason(reasonOf())
	if err != nil {
		return command{}, err
	}
	ch, err := s.scopedCharger(c)
	if err != nil {
		return command{}, err
	}
	return command{actor: p, charger: ch, reason: redact(reason)}, nil
}

// failWith answers the error envelope with figures the console shows beside
// the usual fields.
func failWith(c fiber.Ctx, status int, code, message string, fields fiber.Map) error {
	body := fiber.Map{"code": code, "message": message, "request_id": httpx.RequestIDOf(c)}
	for k, v := range fields {
		body[k] = v
	}
	return c.Status(status).JSON(fiber.Map{"error": body})
}

// sessionsFail renders a sessions refusal with its own status and code;
// anything else goes to the error handler.
func sessionsFail(c fiber.Ctx, err error) error {
	var e *sessions.Error
	if errors.As(err, &e) {
		if e.ChargerEnergyWh != nil {
			return failWith(c, e.Status, e.Code, e.Message, fiber.Map{"charger_energy_wh": *e.ChargerEnergyWh})
		}
		return httpx.Fail(c, e.Status, e.Code, e.Message)
	}
	return err
}

// handleRemoteStart starts an authorized session on this charger through
// the sessions service (sessions.StaffStart): the customer's authorization
// (tariff snapshot, wallet hold, one-use id_tag) is the one they made; the
// console only sends the start that never went out. There is no start
// without a customer's authorized session.
func (s *Service) handleRemoteStart(c fiber.Ctx) error {
	var body struct {
		Reason    string `json:"reason"`
		SessionID string `json:"session_id"`
	}
	cmd, err := s.prepare(c, &body, func() string { return body.Reason })
	if err != nil {
		return err
	}
	sessionID, err := uuid.Parse(body.SessionID)
	if err != nil {
		return httpx.NewError(http.StatusUnprocessableEntity, "session_required",
			"Give session_id: the authorized session to start on this charger.")
	}
	sess, err := s.sessions.StaffStart(c.Context(), sessions.ActorOf(cmd.actor).WithNote(cmd.reason), cmd.charger.ID,
		sessionID)
	if err != nil {
		return sessionsFail(c, err)
	}
	return httpx.Respond(c, http.StatusAccepted, fiber.Map{"charger_id": cmd.charger.ID, "session_id": sess.ID,
		"state": sess.State})
}

// handleRemoteStop stops the charger's charging session (session_id, or the
// one on connector_no, or the only one) through sessions.Stop with the
// staff actor: the session goes to stop_requested, RemoteStop is sent from
// the sessions service's goroutine, and the session completes (settlement,
// receipt) only on the charger's StopTransaction. The audit row
// (session.stop, via staff, with the reason) is written in the same
// transaction as the state change.
func (s *Service) handleRemoteStop(c fiber.Ctx) error {
	var body struct {
		Reason      string `json:"reason"`
		SessionID   string `json:"session_id"`
		ConnectorNo int    `json:"connector_no"`
	}
	cmd, err := s.prepare(c, &body, func() string { return body.Reason })
	if err != nil {
		return err
	}
	if body.ConnectorNo < 0 {
		return httpx.NewError(http.StatusUnprocessableEntity, "validation_error", "connector_no must be a connector number")
	}
	var sessionID uuid.UUID
	if body.SessionID != "" {
		if sessionID, err = uuid.Parse(body.SessionID); err != nil {
			return httpx.NewError(http.StatusUnprocessableEntity, "validation_error", "session_id must be an id")
		}
	}
	list, err := stoppableSessions(c.Context(), s.pool, cmd.charger.ID, body.ConnectorNo, sessionID)
	if err != nil {
		return err
	}
	switch {
	case len(list) == 0:
		return conflict("no_active_session", "There is no charging session to stop on this charger.")
	case len(list) > 1:
		return conflict("session_required", "Several sessions are charging on this charger; give session_id or connector_no.")
	}
	sess, err := s.sessions.Stop(c.Context(), sessions.ActorOf(cmd.actor).WithNote(cmd.reason), list[0], sessions.StopAdmin)
	if err != nil {
		return sessionsFail(c, err)
	}
	return httpx.Respond(c, http.StatusAccepted, fiber.Map{"charger_id": cmd.charger.ID, "session_id": sess.ID,
		"state": sess.State})
}

// stoppableSessions lists the charger's sessions that can be stopped
// (charging or stop_requested), optionally on one connector or one session.
func stoppableSessions(ctx context.Context, q db.Querier, chargerID uuid.UUID, connectorNo int,
	sessionID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := q.Query(ctx, `
		SELECT cs.id FROM charging_sessions cs JOIN connectors cn ON cn.id = cs.connector_id
		WHERE cn.charger_id = $1 AND cs.state IN ('charging', 'stop_requested')
		  AND ($2 = 0 OR cn.connector_no = $2) AND ($3::uuid IS NULL OR cs.id = $3)
		ORDER BY cs.created_at`, chargerID, connectorNo, nullUUID(sessionID))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

func nullUUID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

// commandOutcome names a gateway result for the response and the log.
func commandOutcome(err error) string {
	switch {
	case err == nil:
		return "accepted"
	case errors.Is(err, ocpp.ErrRejected):
		return "rejected"
	case errors.Is(err, ocpp.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return "outcome_unknown"
	case errors.Is(err, ocpp.ErrOffline):
		return "offline"
	}
	return "error"
}

// send audits a direct charger command and then sends it. The audit row
// (with the actor, the reason and the request) commits before the command
// goes out: a command is never sent without its audit row, and a failing
// audit sends nothing. The charger's answer is recorded by the gateway in
// charger_events and returned:
//
//   - accepted: 200;
//   - rejected: 409 charger_rejected; offline: 409 charger_offline;
//   - no answer in time: 202 outcome_unknown (R90: the charger may still
//     carry it out; look at its next status);
//   - anything else: 502 command_failed.
func (s *Service) send(c fiber.Ctx, cmd command, action string, detail map[string]any,
	run func(ctx context.Context) error) error {
	if s.cmd == nil {
		return httpx.Fail(c, http.StatusServiceUnavailable, "controller_unavailable",
			"Charger control is not available on this server.")
	}
	detail["reason"] = cmd.reason
	detail["charger_identity"] = cmd.charger.Identity
	if err := db.WithTx(c.Context(), s.pool, func(tx pgx.Tx) error {
		return s.audit(c.Context(), tx, cmd.actor.UserID, action, "charger:"+cmd.charger.ID.String(), detail)
	}); err != nil {
		return err
	}
	cerr := run(c.Context())
	out := commandOutcome(cerr)
	s.log.Info().Str("action", action).Str("charger_id", cmd.charger.ID.String()).Str("outcome", out).
		Msg("admin: charger command")
	res := fiber.Map{"charger_id": cmd.charger.ID, "status": out}
	switch out {
	case "accepted":
		return httpx.OK(c, res)
	case "rejected":
		return conflict("charger_rejected", "The charger rejected the command.")
	case "offline":
		return conflict("charger_offline", "The charger is not connected.")
	case "outcome_unknown":
		return httpx.Respond(c, http.StatusAccepted, res)
	}
	s.log.Error().Err(cerr).Str("action", action).Str("charger_id", cmd.charger.ID.String()).
		Msg("admin: charger command could not be sent")
	return httpx.Fail(c, http.StatusBadGateway, "command_failed", "The command could not be sent to the charger.")
}

func (s *Service) handleReset(c fiber.Ctx) error {
	var body struct {
		Reason string `json:"reason"`
		Hard   bool   `json:"hard"`
	}
	cmd, err := s.prepare(c, &body, func() string { return body.Reason })
	if err != nil {
		return err
	}
	return s.send(c, cmd, "charger.reset", map[string]any{"hard": body.Hard}, func(ctx context.Context) error {
		return s.cmd.Reset(ctx, cmd.charger.ID, body.Hard)
	})
}

func (s *Service) handleChangeAvailability(c fiber.Ctx) error {
	var body struct {
		Reason      string `json:"reason"`
		ConnectorNo int    `json:"connector_no"`
		Available   *bool  `json:"available"`
	}
	cmd, err := s.prepare(c, &body, func() string { return body.Reason })
	if err != nil {
		return err
	}
	if body.Available == nil {
		return httpx.NewError(http.StatusUnprocessableEntity, "validation_error", "available is required (true or false)")
	}
	if body.ConnectorNo != 0 && !hasConnector(cmd.charger, body.ConnectorNo) {
		return httpx.NewError(http.StatusUnprocessableEntity, "validation_error",
			"connector_no must be 0 (the whole charger) or one of the charger's connectors")
	}
	detail := map[string]any{"connector_no": body.ConnectorNo, "available": *body.Available}
	return s.send(c, cmd, "charger.change_availability", detail, func(ctx context.Context) error {
		return s.cmd.ChangeAvailability(ctx, cmd.charger.ID, body.ConnectorNo, *body.Available)
	})
}

func hasConnector(ch stations.Charger, no int) bool {
	for _, cn := range ch.Connectors {
		if cn.ConnectorNo == no {
			return true
		}
	}
	return false
}
