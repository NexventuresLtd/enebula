package tariff

import (
	"errors"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/enebula/charge/internal/audit"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/server"
)

var (
	errNotFound      = httpx.NewError(http.StatusNotFound, "not_found", "We could not find that.")
	errConflict      = httpx.NewError(http.StatusConflict, "conflict", "This target already has a tariff; add a version to it instead.")
	errVersionClosed = httpx.NewError(http.StatusConflict, "version_closed", "This version is already closed; its end cannot change. Add a new version instead.")
	errOutOfRange    = httpx.NewError(http.StatusBadRequest, "validation_error", "A value is outside the allowed range.")
)

// Mount registers the tariff and agreement admin routes. Reading and writing
// both need tariffs:write: prices and partner terms are commercial data that
// only Enebula's own pricing staff see. identity.Mount must come first.
//
//	GET   /admin/tariffs?scope&target_id&limit&offset -> [tariff]
//	POST  /admin/tariffs {name, scope, target_id}    -> tariff (201)
//	GET   /admin/tariffs/:id                         -> tariff with versions
//	PATCH /admin/tariffs/:id {name?, enabled?}       -> tariff
//	POST  /admin/tariffs/:id/versions {sell_per_kwh, vat_bps, tax_inclusive?, max_session_minutes,
//	      max_session_wh, valid_from?, valid_to?}    -> version (201)
//	PATCH /admin/tariffs/:id/versions/:versionId {valid_to} -> version (closes an open version once)
//	GET   /admin/organizations/:id/agreements        -> [agreement]
//	POST  /admin/organizations/:id/agreements {model, revenue_share_bps, energy_buy_price_rwf_kwh,
//	      host_fee_per_session_rwf, vat_bps?, station_id?, valid_from?, valid_to?} -> agreement (201)
func Mount(svc *Service) server.Mount {
	return func(r fiber.Router, _ server.Deps) {
		w := identity.Require(identity.PermTariffsWrite)
		a := r.Group("/admin")
		a.Get("/tariffs", w, svc.handleList)
		a.Post("/tariffs", w, auditActor, svc.handleCreate)
		a.Get("/tariffs/:id", w, svc.handleGet)
		a.Patch("/tariffs/:id", w, auditActor, svc.handleUpdate)
		a.Post("/tariffs/:id/versions", w, auditActor, svc.handleAddVersion)
		a.Patch("/tariffs/:id/versions/:versionId", w, auditActor, svc.handleCloseVersion)
		a.Get("/organizations/:id/agreements", w, svc.handleListAgreements)
		a.Post("/organizations/:id/agreements", w, auditActor, svc.handleAddAgreement)
	}
}

// auditActor puts the authenticated caller into the request context so the
// service audits the write (audit.Record) in the transaction of the change.
func auditActor(c fiber.Ctx) error {
	if p, ok := identity.PrincipalFrom(c); ok {
		c.SetContext(audit.WithActor(c.Context(), p.UserID))
	}
	return c.Next()
}

// pathID parses a path id; a malformed one is simply not found.
func pathID(c fiber.Ctx, name string) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params(name))
	if err != nil {
		return uuid.Nil, errNotFound
	}
	return id, nil
}

func callerID(c fiber.Ctx) *uuid.UUID {
	p, ok := identity.PrincipalFrom(c)
	if !ok {
		return nil
	}
	return &p.UserID
}

// fail maps service errors to API errors; anything else is a 500.
func fail(err error) error {
	var ve *ValidationError
	switch {
	case errors.As(err, &ve):
		return httpx.NewError(http.StatusBadRequest, "validation_error", ve.Message)
	case errors.Is(err, ErrNotFound):
		return errNotFound
	case errors.Is(err, ErrConflict):
		return errConflict
	case errors.Is(err, ErrVersionClosed):
		return errVersionClosed
	}
	if _, ok := db.IsCheckViolation(err); ok {
		return errOutOfRange
	}
	return err
}

func (s *Service) handleList(c fiber.Ctx) error {
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	f := TariffFilter{Scope: Scope(c.Query("scope"))}
	if f.Scope != "" && !f.Scope.valid() {
		return fail(invalid("scope", "must be connector, station or organization"))
	}
	if v := c.Query("target_id"); v != "" {
		if f.TargetID, err = uuid.Parse(v); err != nil {
			return fail(invalid("target_id", "must be an id"))
		}
	}
	list, total, err := s.ListTariffs(c.Context(), f, page.Limit, page.Offset)
	if err != nil {
		return err
	}
	return httpx.OK(c, list, fiber.Map{"total": total, "limit": page.Limit, "offset": page.Offset})
}

func (s *Service) handleCreate(c fiber.Ctx) error {
	var body struct {
		Name     string    `json:"name"`
		Scope    Scope     `json:"scope"`
		TargetID uuid.UUID `json:"target_id"`
	}
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	t, err := s.CreateTariff(c.Context(), TariffInput(body))
	if err != nil {
		return fail(err)
	}
	return httpx.Respond(c, http.StatusCreated, t)
}

func (s *Service) handleGet(c fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	t, err := s.GetTariff(c.Context(), id)
	if err != nil {
		return fail(err)
	}
	return httpx.OK(c, t)
}

func (s *Service) handleUpdate(c fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	var body struct {
		Name    *string `json:"name"`
		Enabled *bool   `json:"enabled"`
	}
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	t, err := s.UpdateTariff(c.Context(), id, TariffPatch(body))
	if err != nil {
		return fail(err)
	}
	return httpx.OK(c, t)
}

func (s *Service) handleAddVersion(c fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	var body struct {
		SellPerKWh        *int64     `json:"sell_per_kwh"`
		VATBps            *int32     `json:"vat_bps"`
		TaxInclusive      *bool      `json:"tax_inclusive"`
		MaxSessionMinutes *int32     `json:"max_session_minutes"`
		MaxSessionWh      *int64     `json:"max_session_wh"`
		ValidFrom         *time.Time `json:"valid_from"`
		ValidTo           *time.Time `json:"valid_to"`
	}
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	switch {
	case body.SellPerKWh == nil:
		return fail(invalid("sell_per_kwh", "is required"))
	case body.VATBps == nil:
		return fail(invalid("vat_bps", "is required"))
	case body.MaxSessionMinutes == nil:
		return fail(invalid("max_session_minutes", "is required"))
	case body.MaxSessionWh == nil:
		return fail(invalid("max_session_wh", "is required"))
	}
	v, err := s.AddVersion(c.Context(), id, VersionInput{
		SellPerKWh: *body.SellPerKWh, VATBps: *body.VATBps, TaxInclusive: body.TaxInclusive,
		MaxSessionMinutes: *body.MaxSessionMinutes, MaxSessionWh: *body.MaxSessionWh,
		ValidFrom: body.ValidFrom, ValidTo: body.ValidTo, CreatedBy: callerID(c),
	})
	if err != nil {
		return fail(err)
	}
	return httpx.Respond(c, http.StatusCreated, v)
}

func (s *Service) handleCloseVersion(c fiber.Ctx) error {
	var body struct {
		ValidTo *time.Time `json:"valid_to"`
	}
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	if body.ValidTo == nil {
		return fail(invalid("valid_to", "is required (the only change a version allows is closing it)"))
	}
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	vid, err := pathID(c, "versionId")
	if err != nil {
		return err
	}
	v, err := s.CloseVersion(c.Context(), id, vid, *body.ValidTo)
	if err != nil {
		return fail(err)
	}
	return httpx.OK(c, v)
}

func (s *Service) handleListAgreements(c fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	list, err := s.ListAgreements(c.Context(), id)
	if err != nil {
		return fail(err)
	}
	return httpx.OK(c, list)
}

func (s *Service) handleAddAgreement(c fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	var body AgreementInput
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	body.CreatedBy = callerID(c)
	a, err := s.AddAgreement(c.Context(), id, body)
	if err != nil {
		return fail(err)
	}
	return httpx.Respond(c, http.StatusCreated, a)
}
