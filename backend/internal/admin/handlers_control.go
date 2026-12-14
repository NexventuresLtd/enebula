package admin

import (
	"context"
	"errors"
	"net/http"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/stations"
)

// command is one validated control request: the caller, the charger (within
// the caller's scope) and the reason.
type command struct {
	actor   identity.Principal
	charger stations.Charger
	reason  string
}

// prepare authenticates, binds body (which must have a Reason field read by
// reasonOf), checks the reason and loads the charger in scope.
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
	return command{actor: p, charger: ch, reason: reason}, nil
}

// outcome names a controller result for the audit row.
func outcome(err error) string {
	switch {
	case err == nil:
		return "accepted"
	case errors.Is(err, ErrControllerRejected):
		return "rejected"
	case errors.Is(err, ErrControllerTimeout):
		return "timeout"
	case errors.Is(err, ErrControllerOffline):
		return "offline"
	}
	return "error"
}

// controllerUnavailable answers 503 when no controller is wired.
func controllerUnavailable(c fiber.Ctx) error {
	return httpx.Fail(c, http.StatusServiceUnavailable, "controller_unavailable",
		"Charger control is not available on this server yet.")
}

// send runs one command on the controller and audits the attempt, whatever
// its outcome, with the actor and the reason. The command itself happens on
// the charger, outside the database, so the audit row is written right after
// it in its own transaction; an audit failure is a 500 and is logged.
// written reports that send already answered (503, 504): the handler returns.
func (s *Service) send(c fiber.Ctx, cmd command, action string, detail map[string]any,
	run func(ctx context.Context) error) (written bool, err error) {
	if s.ctl == nil {
		return true, controllerUnavailable(c)
	}
	cerr := run(c.Context())
	detail["reason"] = redact(cmd.reason)
	detail["outcome"] = outcome(cerr)
	detail["charger_identity"] = cmd.charger.Identity
	if err := db.WithTx(c.Context(), s.pool, func(tx pgx.Tx) error {
		return s.audit(c.Context(), tx, cmd.actor.UserID, action, "charger:"+cmd.charger.ID.String(), detail)
	}); err != nil {
		s.log.Error().Err(err).Str("action", action).Str("charger_id", cmd.charger.ID.String()).
			Str("outcome", outcome(cerr)).Msg("admin: charger command sent but its audit row failed")
		return false, err
	}
	switch {
	case cerr == nil:
		return false, nil
	case errors.Is(cerr, ErrControllerRejected):
		return false, conflict("charger_rejected", "The charger rejected the command.")
	case errors.Is(cerr, ErrControllerTimeout):
		return true, httpx.Fail(c, http.StatusGatewayTimeout, "charger_timeout", "The charger did not answer in time.")
	case errors.Is(cerr, ErrControllerOffline):
		return false, conflict("charger_offline", "The charger is not connected.")
	}
	return false, cerr
}

// handleRemoteStart is registered with its permission so the route, its
// access rule and its audit hook exist, but it answers 501: starting a
// session needs an authorization (an idTag bound to a customer, a tariff
// snapshot and a wallet hold) that only the sessions service can create.
func (s *Service) handleRemoteStart(c fiber.Ctx) error {
	var body struct {
		Reason      string `json:"reason"`
		ConnectorNo int    `json:"connector_no"`
	}
	if _, err := s.prepare(c, &body, func() string { return body.Reason }); err != nil {
		return err
	}
	return httpx.Fail(c, http.StatusNotImplemented, "not_implemented_yet",
		"Remote start from the console needs the charging sessions service, which is not available yet.")
}

func (s *Service) handleRemoteStop(c fiber.Ctx) error {
	var body struct {
		Reason      string `json:"reason"`
		ConnectorNo int    `json:"connector_no"`
	}
	cmd, err := s.prepare(c, &body, func() string { return body.Reason })
	if err != nil {
		return err
	}
	if body.ConnectorNo < 0 {
		return invalid("connector_no must be a connector number")
	}
	if s.ctl == nil {
		return controllerUnavailable(c)
	}
	list, err := activeSessions(c.Context(), s.pool, cmd.charger.ID, body.ConnectorNo)
	if err != nil {
		return err
	}
	switch {
	case len(list) == 0:
		return conflict("no_active_session", "There is no active session on this charger.")
	case len(list) > 1:
		return conflict("connector_required", "Several sessions are active on this charger; give connector_no.")
	case list[0].txID == nil:
		return conflict("no_transaction", "The session has not started on the charger yet, so there is nothing to stop.")
	}
	sess := list[0]
	detail := map[string]any{"session_id": sess.id.String(), "ocpp_tx_id": *sess.txID, "connector_no": sess.connectorNo}
	if written, err := s.send(c, cmd, "charger.remote_stop", detail, func(ctx context.Context) error {
		return s.ctl.RemoteStop(ctx, cmd.charger.ID, *sess.txID)
	}); written || err != nil {
		return err
	}
	return httpx.OK(c, fiber.Map{"charger_id": cmd.charger.ID, "session_id": sess.id, "status": "accepted"})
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
	if written, err := s.send(c, cmd, "charger.reset", map[string]any{"hard": body.Hard}, func(ctx context.Context) error {
		return s.ctl.Reset(ctx, cmd.charger.ID, body.Hard)
	}); written || err != nil {
		return err
	}
	return httpx.OK(c, fiber.Map{"charger_id": cmd.charger.ID, "status": "accepted"})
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
		return invalid("available is required (true or false)")
	}
	if body.ConnectorNo != 0 && !hasConnector(cmd.charger, body.ConnectorNo) {
		return invalid("connector_no must be 0 (the whole charger) or one of the charger's connectors")
	}
	detail := map[string]any{"connector_no": body.ConnectorNo, "available": *body.Available}
	if written, err := s.send(c, cmd, "charger.change_availability", detail, func(ctx context.Context) error {
		return s.ctl.ChangeAvailability(ctx, cmd.charger.ID, body.ConnectorNo, *body.Available)
	}); written || err != nil {
		return err
	}
	return httpx.OK(c, fiber.Map{"charger_id": cmd.charger.ID, "status": "accepted"})
}

func hasConnector(ch stations.Charger, no int) bool {
	for _, cn := range ch.Connectors {
		if cn.ConnectorNo == no {
			return true
		}
	}
	return false
}
