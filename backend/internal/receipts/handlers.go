package receipts

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/server"
)

var (
	errNotFound  = httpx.NewError(http.StatusNotFound, "receipt_not_found", "That receipt does not exist.")
	errNoSession = errors.New("receipts: route reached without an authenticated principal")
)

// Mount registers the customer receipt routes (identity.Mount must come
// first). Each acts for the signed-in customer only: a receipt that is not
// theirs is a 404, never a 403.
//
//	GET /receipts?limit&offset   -> [receipt], meta {total,limit,offset}; newest first
//	GET /receipts/:id            -> receipt
//	GET /receipts/:id/pdf        -> application/pdf attachment
func Mount(svc *Service) server.Mount {
	return func(r fiber.Router, _ server.Deps) {
		read := identity.Require(identity.PermSessionsReadOwn)
		customer := identity.RequireCustomer()
		r.Get("/receipts", read, customer, svc.handleList)
		r.Get("/receipts/:id", read, customer, svc.handleGet)
		r.Get("/receipts/:id/pdf", read, customer, svc.handlePDF)
	}
}

func (s *Service) handleList(c fiber.Ctx) error {
	p, ok := identity.PrincipalFrom(c)
	if !ok {
		return errNoSession
	}
	pg, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	list, total, err := s.List(c.Context(), p.UserID, pg.Limit, pg.Offset)
	if err != nil {
		return err
	}
	return httpx.OK(c, list, fiber.Map{"total": total, "limit": pg.Limit, "offset": pg.Offset})
}

// own loads the receipt named by :id for the caller; an unreadable id and
// someone else's receipt are both 404.
func (s *Service) own(c fiber.Ctx) (Receipt, error) {
	p, ok := identity.PrincipalFrom(c)
	if !ok {
		return Receipt{}, errNoSession
	}
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return Receipt{}, errNotFound
	}
	r, err := s.Get(c.Context(), p.UserID, id)
	if errors.Is(err, ErrNotFound) {
		return Receipt{}, errNotFound
	}
	return r, err
}

func (s *Service) handleGet(c fiber.Ctx) error {
	r, err := s.own(c)
	if err != nil {
		return err
	}
	return httpx.OK(c, r)
}

func (s *Service) handlePDF(c fiber.Ctx) error {
	r, err := s.own(c)
	if err != nil {
		return err
	}
	c.Set(fiber.HeaderContentType, "application/pdf")
	c.Set(fiber.HeaderContentDisposition, `attachment; filename="`+fileName(r.Number)+`"`)
	c.Set(fiber.HeaderCacheControl, "private, no-store")
	c.Set("X-Content-Type-Options", "nosniff")
	return c.Send(RenderPDF(r))
}

// fileName is receipt-<number>.pdf with anything but letters, digits, '-'
// and '_' replaced, so the header can never be broken.
func fileName(number string) string {
	var b strings.Builder
	for _, r := range number {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return "receipt-" + b.String() + ".pdf"
}
