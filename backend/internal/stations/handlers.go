package stations

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/enebula/charge/internal/audit"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/server"
	"github.com/enebula/charge/internal/tariff"
)

var (
	errNotFound    = httpx.NewError(http.StatusNotFound, "not_found", "We could not find that.")
	errConflict    = httpx.NewError(http.StatusConflict, "conflict", "That already exists.")
	errOutOfRange  = httpx.NewError(http.StatusBadRequest, "validation_error", "A value is outside the allowed range.")
	errNoPrincipal = errors.New("stations: route reached without an authenticated principal")
)

// Mount registers the network admin routes. Reads need chargers:read and are
// narrowed to the caller's Scope (partner and station roles see their own
// organization only; another organization's id is 404). Organization writes
// need orgs:write; station, charger and connector writes stations:write.
// There are no DELETE routes: rows are disabled with PATCH {"enabled": false}.
// identity.Mount must come first.
//
//	GET   /admin/organizations                 GET /admin/organizations/:id
//	POST  /admin/organizations {name, kind, city?, agreement?}   PATCH /admin/organizations/:id
//	GET   /admin/stations?organization_id      GET /admin/stations/:id
//	POST  /admin/stations                      PATCH /admin/stations/:id
//	GET   /admin/chargers?station_id           GET /admin/chargers/:id
//	POST  /admin/chargers  -> {charger, ocpp_password} (the password is shown this once)
//	PATCH /admin/chargers/:id
//	POST  /admin/chargers/:id/credentials/rotate -> {charger_id, ocpp_password} (shown once)
//	GET   /admin/connectors?charger_id         GET /admin/connectors/:id
//	POST  /admin/connectors                    PATCH /admin/connectors/:id
//
// Lists take limit/offset and answer meta {total, limit, offset}.
func Mount(svc *Service) server.Mount {
	return func(r fiber.Router, _ server.Deps) {
		read := identity.Require(identity.PermChargersRead)
		orgW := identity.Require(identity.PermOrgsWrite)
		netW := identity.Require(identity.PermStationsWrite)
		a := r.Group("/admin")

		a.Get("/organizations", read, svc.handleListOrgs)
		a.Post("/organizations", orgW, auditActor, svc.handleCreateOrg)
		a.Get("/organizations/:id", read, svc.handleGetOrg)
		a.Patch("/organizations/:id", orgW, auditActor, svc.handleUpdateOrg)

		a.Get("/stations", read, svc.handleListStations)
		a.Post("/stations", netW, auditActor, svc.handleCreateStation)
		a.Get("/stations/:id", read, svc.handleGetStation)
		a.Patch("/stations/:id", netW, auditActor, svc.handleUpdateStation)

		a.Get("/chargers", read, svc.handleListChargers)
		a.Post("/chargers", netW, auditActor, svc.handleCreateCharger)
		a.Get("/chargers/:id", read, svc.handleGetCharger)
		a.Patch("/chargers/:id", netW, auditActor, svc.handleUpdateCharger)
		a.Post("/chargers/:id/credentials/rotate", netW, auditActor, svc.handleRotate)

		a.Get("/connectors", read, svc.handleListConnectors)
		a.Post("/connectors", netW, auditActor, svc.handleCreateConnector)
		a.Get("/connectors/:id", read, svc.handleGetConnector)
		a.Patch("/connectors/:id", netW, auditActor, svc.handleUpdateConnector)
	}
}

// auditActor puts the authenticated caller into the request context so the
// service audits the write (audit.Record) in the transaction of the change.
func auditActor(c fiber.Ctx) error {
	p, ok := identity.PrincipalFrom(c)
	if !ok {
		return errNoPrincipal
	}
	c.SetContext(audit.WithActor(c.Context(), p.UserID))
	return c.Next()
}

// scopeOf is the caller's scope (Require ran first).
func scopeOf(c fiber.Ctx) (Scope, *uuid.UUID, error) {
	p, ok := identity.PrincipalFrom(c)
	if !ok {
		return Scope{}, nil, errNoPrincipal
	}
	return ScopeFor(p), &p.UserID, nil
}

// pathID parses the :id path parameter; a malformed id is simply not found.
func pathID(c fiber.Ctx) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return uuid.Nil, errNotFound
	}
	return id, nil
}

// queryID parses an optional id filter.
func queryID(c fiber.Ctx, name string) (uuid.UUID, error) {
	v := c.Query(name)
	if v == "" {
		return uuid.Nil, nil
	}
	id, err := uuid.Parse(v)
	if err != nil {
		return uuid.Nil, fail(invalid(name, "must be an id"))
	}
	return id, nil
}

// fail maps service errors to API errors; anything else is a 500.
func fail(err error) error {
	var (
		ve  *ValidationError
		tve *tariff.ValidationError
	)
	switch {
	case errors.As(err, &ve):
		return httpx.NewError(http.StatusBadRequest, "validation_error", ve.Message)
	case errors.As(err, &tve):
		return httpx.NewError(http.StatusBadRequest, "validation_error", tve.Message)
	case errors.Is(err, ErrNotFound), errors.Is(err, tariff.ErrNotFound):
		return errNotFound
	case errors.Is(err, ErrConflict):
		return errConflict
	}
	if _, ok := db.IsCheckViolation(err); ok {
		return errOutOfRange
	}
	return err
}

func pageMeta(total int, p httpx.Page) fiber.Map {
	return fiber.Map{"total": total, "limit": p.Limit, "offset": p.Offset}
}

// --- organizations ----------------------------------------------------------

func (s *Service) handleListOrgs(c fiber.Ctx) error {
	sc, _, err := scopeOf(c)
	if err != nil {
		return err
	}
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	list, total, err := s.ListOrganizations(c.Context(), sc, page.Limit, page.Offset)
	if err != nil {
		return err
	}
	return httpx.OK(c, list, pageMeta(total, page))
}

func (s *Service) handleGetOrg(c fiber.Ctx) error {
	sc, _, err := scopeOf(c)
	if err != nil {
		return err
	}
	id, err := pathID(c)
	if err != nil {
		return err
	}
	o, err := s.GetOrganization(c.Context(), sc, id)
	if err != nil {
		return fail(err)
	}
	return httpx.OK(c, o)
}

func (s *Service) handleCreateOrg(c fiber.Ctx) error {
	_, user, err := scopeOf(c)
	if err != nil {
		return err
	}
	var body struct {
		Name      string                 `json:"name"`
		Kind      string                 `json:"kind"`
		City      string                 `json:"city"`
		Agreement *tariff.AgreementInput `json:"agreement"`
	}
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	o, err := s.CreateOrganization(c.Context(), OrganizationInput(body), user)
	if err != nil {
		return fail(err)
	}
	return httpx.Respond(c, http.StatusCreated, o)
}

func (s *Service) handleUpdateOrg(c fiber.Ctx) error {
	sc, _, err := scopeOf(c)
	if err != nil {
		return err
	}
	id, err := pathID(c)
	if err != nil {
		return err
	}
	var body struct {
		Name    *string `json:"name"`
		City    *string `json:"city"`
		Enabled *bool   `json:"enabled"`
	}
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	o, err := s.UpdateOrganization(c.Context(), sc, id, OrganizationPatch(body))
	if err != nil {
		return fail(err)
	}
	return httpx.OK(c, o)
}

// --- stations ---------------------------------------------------------------

func (s *Service) handleListStations(c fiber.Ctx) error {
	sc, _, err := scopeOf(c)
	if err != nil {
		return err
	}
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	org, err := queryID(c, "organization_id")
	if err != nil {
		return err
	}
	list, total, err := s.ListStations(c.Context(), sc, StationFilter{OrganizationID: org}, page.Limit, page.Offset)
	if err != nil {
		return err
	}
	return httpx.OK(c, list, pageMeta(total, page))
}

func (s *Service) handleGetStation(c fiber.Ctx) error {
	sc, _, err := scopeOf(c)
	if err != nil {
		return err
	}
	id, err := pathID(c)
	if err != nil {
		return err
	}
	st, err := s.GetStation(c.Context(), sc, id)
	if err != nil {
		return fail(err)
	}
	return httpx.OK(c, st)
}

// stationBody is the JSON of a station write. Coordinates are decoded as raw
// JSON first so that a missing value, null and a non-number all answer a
// validation error naming the field.
type stationBody struct {
	OrganizationID uuid.UUID       `json:"organization_id"`
	Name           *string         `json:"name"`
	Address        *string         `json:"address"`
	Description    *string         `json:"description"`
	Lat            json.RawMessage `json:"lat"`
	Lng            json.RawMessage `json:"lng"`
	OpeningHours   json.RawMessage `json:"opening_hours"`
	Amenities      *[]string       `json:"amenities"`
	Enabled        *bool           `json:"enabled"`
}

// coordinate decodes one coordinate: nil when absent (or null, if allowed).
func coordinate(field string, raw json.RawMessage) (*float64, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var v *float64
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, invalid(field, "must be a number")
	}
	if v == nil {
		return nil, invalid(field, "must be a number, not null")
	}
	return v, nil
}

func (b stationBody) coordinates() (lat, lng *float64, err error) {
	if lat, err = coordinate("lat", b.Lat); err != nil {
		return nil, nil, err
	}
	if lng, err = coordinate("lng", b.Lng); err != nil {
		return nil, nil, err
	}
	return lat, lng, nil
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func (s *Service) handleCreateStation(c fiber.Ctx) error {
	sc, _, err := scopeOf(c)
	if err != nil {
		return err
	}
	var body stationBody
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	lat, lng, err := body.coordinates()
	if err != nil {
		return fail(err)
	}
	in := StationInput{
		OrganizationID: body.OrganizationID, Name: deref(body.Name), Address: deref(body.Address),
		Description: deref(body.Description), Lat: lat, Lng: lng, OpeningHours: body.OpeningHours, Enabled: body.Enabled,
	}
	if body.Amenities != nil {
		in.Amenities = *body.Amenities
	}
	st, err := s.CreateStation(c.Context(), sc, in)
	if err != nil {
		return fail(err)
	}
	return httpx.Respond(c, http.StatusCreated, st)
}

func (s *Service) handleUpdateStation(c fiber.Ctx) error {
	sc, _, err := scopeOf(c)
	if err != nil {
		return err
	}
	id, err := pathID(c)
	if err != nil {
		return err
	}
	var body stationBody
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	lat, lng, err := body.coordinates()
	if err != nil {
		return fail(err)
	}
	if body.OrganizationID != uuid.Nil {
		return fail(invalid("organization_id", "cannot change; create a station in the other organization instead"))
	}
	st, err := s.UpdateStation(c.Context(), sc, id, StationPatch{
		Name: body.Name, Address: body.Address, Description: body.Description, Lat: lat, Lng: lng,
		OpeningHours: body.OpeningHours, Amenities: body.Amenities, Enabled: body.Enabled,
	})
	if err != nil {
		return fail(err)
	}
	return httpx.OK(c, st)
}
