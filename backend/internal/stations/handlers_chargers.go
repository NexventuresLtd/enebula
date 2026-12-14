package stations

import (
	"net/http"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/enebula/charge/internal/httpx"
)

// noStore keeps a response that carries a password out of every cache.
func noStore(c fiber.Ctx) {
	c.Set(fiber.HeaderCacheControl, "no-store")
	c.Set(fiber.HeaderPragma, "no-cache")
}

func (s *Service) handleListChargers(c fiber.Ctx) error {
	sc, _, err := scopeOf(c)
	if err != nil {
		return err
	}
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	station, err := queryID(c, "station_id")
	if err != nil {
		return err
	}
	list, total, err := s.ListChargers(c.Context(), sc, ChargerFilter{StationID: station}, page.Limit, page.Offset)
	if err != nil {
		return err
	}
	return httpx.OK(c, list, pageMeta(total, page))
}

func (s *Service) handleGetCharger(c fiber.Ctx) error {
	sc, _, err := scopeOf(c)
	if err != nil {
		return err
	}
	id, err := pathID(c)
	if err != nil {
		return err
	}
	ch, err := s.GetCharger(c.Context(), sc, id)
	if err != nil {
		return fail(err)
	}
	return httpx.OK(c, ch)
}

func (s *Service) handleCreateCharger(c fiber.Ctx) error {
	sc, _, err := scopeOf(c)
	if err != nil {
		return err
	}
	var body struct {
		StationID   uuid.UUID        `json:"station_id"`
		Identity    string           `json:"identity"`
		Name        string           `json:"name"`
		Protocol    string           `json:"protocol"`
		IsSimulated bool             `json:"is_simulated"`
		RatedKW     float64          `json:"rated_kw"`
		Enabled     *bool            `json:"enabled"`
		Connectors  []ConnectorInput `json:"connectors"`
	}
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	ch, password, err := s.CreateCharger(c.Context(), sc, ChargerInput(body))
	if err != nil {
		return fail(err)
	}
	noStore(c)
	return httpx.Respond(c, http.StatusCreated, fiber.Map{"charger": ch, "ocpp_password": password})
}

func (s *Service) handleUpdateCharger(c fiber.Ctx) error {
	sc, _, err := scopeOf(c)
	if err != nil {
		return err
	}
	id, err := pathID(c)
	if err != nil {
		return err
	}
	var body struct {
		Identity    *string  `json:"identity"`
		StationID   *string  `json:"station_id"`
		Name        *string  `json:"name"`
		Protocol    *string  `json:"protocol"`
		IsSimulated *bool    `json:"is_simulated"`
		RatedKW     *float64 `json:"rated_kw"`
		Enabled     *bool    `json:"enabled"`
	}
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	if body.Identity != nil {
		return fail(invalid("identity", "cannot change: it is the OCPP id configured on the charger"))
	}
	if body.StationID != nil {
		return fail(invalid("station_id", "cannot change; register the charger at the new station instead"))
	}
	ch, err := s.UpdateCharger(c.Context(), sc, id, ChargerPatch{
		Name: body.Name, Protocol: body.Protocol, IsSimulated: body.IsSimulated, RatedKW: body.RatedKW, Enabled: body.Enabled,
	})
	if err != nil {
		return fail(err)
	}
	return httpx.OK(c, ch)
}

func (s *Service) handleRotate(c fiber.Ctx) error {
	sc, _, err := scopeOf(c)
	if err != nil {
		return err
	}
	id, err := pathID(c)
	if err != nil {
		return err
	}
	password, err := s.RotateCredentials(c.Context(), sc, id)
	if err != nil {
		return fail(err)
	}
	noStore(c)
	return httpx.OK(c, fiber.Map{"charger_id": id, "ocpp_password": password})
}

func (s *Service) handleListConnectors(c fiber.Ctx) error {
	sc, _, err := scopeOf(c)
	if err != nil {
		return err
	}
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	charger, err := queryID(c, "charger_id")
	if err != nil {
		return err
	}
	list, total, err := s.ListConnectors(c.Context(), sc, ConnectorFilter{ChargerID: charger}, page.Limit, page.Offset)
	if err != nil {
		return err
	}
	return httpx.OK(c, list, pageMeta(total, page))
}

func (s *Service) handleGetConnector(c fiber.Ctx) error {
	sc, _, err := scopeOf(c)
	if err != nil {
		return err
	}
	id, err := pathID(c)
	if err != nil {
		return err
	}
	cn, err := s.GetConnector(c.Context(), sc, id)
	if err != nil {
		return fail(err)
	}
	return httpx.OK(c, cn)
}

func (s *Service) handleCreateConnector(c fiber.Ctx) error {
	sc, _, err := scopeOf(c)
	if err != nil {
		return err
	}
	var body struct {
		ChargerID uuid.UUID `json:"charger_id"`
		ConnectorInput
	}
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	cn, err := s.AddConnector(c.Context(), sc, body.ChargerID, body.ConnectorInput)
	if err != nil {
		return fail(err)
	}
	return httpx.Respond(c, http.StatusCreated, cn)
}

func (s *Service) handleUpdateConnector(c fiber.Ctx) error {
	sc, _, err := scopeOf(c)
	if err != nil {
		return err
	}
	id, err := pathID(c)
	if err != nil {
		return err
	}
	var body struct {
		Type       *ConnectorType `json:"type"`
		MaxPowerKW *float64       `json:"max_power_kw"`
		Enabled    *bool          `json:"enabled"`
	}
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	cn, err := s.UpdateConnector(c.Context(), sc, id, ConnectorPatch(body))
	if err != nil {
		return fail(err)
	}
	return httpx.OK(c, cn)
}
