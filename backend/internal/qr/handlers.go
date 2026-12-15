package qr

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/ratelimit"
	"github.com/enebula/charge/internal/server"
	"github.com/enebula/charge/internal/stations"
)

// Public resolution is limited per client address: QR_RESOLVE_PER_MINUTE
// (Config.QRResolvePerMinute), defaultResolvePerIP when unset.
const (
	defaultResolvePerIP = 60
	resolveIPWindow     = time.Minute
)

var (
	// errNotFound is the one answer for unknown, malformed and revoked
	// tokens and for targets no longer public: the bodies are identical.
	errNotFound    = httpx.NewError(http.StatusNotFound, "not_found", "We could not find that.")
	errBadFormat   = httpx.NewError(http.StatusBadRequest, "invalid_format", "format must be png or json.")
	errNoPrincipal = errors.New("qr: route reached without an authenticated principal")
)

// Mount registers the QR routes. identity.Mount must come first.
//
//	GET  /qr/:token                    public, QR_RESOLVE_PER_MINUTE (60) per IP; what the token points at:
//	     {kind:"connector", connector:{card}, station:{card}} or {kind:"station", station:{card}}
//	POST /admin/stations/:id/qr        stations:write; issues a fresh token, revoking the old
//	POST /admin/connectors/:id/qr      one, audited (qr.issue); answers the sticker PNG, or
//	                                   {url, token} with ?format=json. Cache-Control: no-store.
//
// There is no GET for a token: only its hash is stored, so it exists only in
// the response that issues it. Targets outside the caller's stations.Scope
// are 404.
func Mount(svc *Service, st *stations.Service, rdb *redis.Client) server.Mount {
	return func(r fiber.Router, d server.Deps) {
		h := &handlers{svc: svc, st: st, publicBase: d.Cfg.PublicBaseURL, offlineAfter: d.Cfg.OfflineAfter}
		perIP := d.Cfg.QRResolvePerMinute
		if perIP < 1 {
			perIP = defaultResolvePerIP
		}
		r.Get("/qr/:token", ratelimit.Limit(rdb, "qr", perIP, resolveIPWindow, ratelimit.IP), h.resolve)

		w := identity.Require(identity.PermStationsWrite)
		r.Post("/admin/stations/:id/qr", w, h.issue(KindStation))
		r.Post("/admin/connectors/:id/qr", w, h.issue(KindConnector))
	}
}

type handlers struct {
	svc          *Service
	st           *stations.Service
	publicBase   string
	offlineAfter time.Duration
}

func (h *handlers) resolve(c fiber.Ctx) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	target, err := h.svc.Resolve(c.Context(), c.Params("token"))
	if errors.Is(err, ErrNotFound) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	switch target.Kind {
	case KindConnector:
		cn, st, err := h.st.PublicConnector(c.Context(), target.ID, h.offlineAfter)
		if err != nil {
			return notFound(err)
		}
		return httpx.OK(c, fiber.Map{"kind": KindConnector, "connector": cn, "station": st})
	default:
		st, err := h.st.PublicStation(c.Context(), target.ID, h.offlineAfter)
		if err != nil {
			return notFound(err)
		}
		return httpx.OK(c, fiber.Map{"kind": KindStation, "station": st})
	}
}

func notFound(err error) error {
	if errors.Is(err, stations.ErrNotFound) || errors.Is(err, ErrNotFound) {
		return errNotFound
	}
	return err
}

// visible checks that the target exists within the caller's scope.
func (h *handlers) visible(ctx context.Context, sc stations.Scope, kind Kind, id uuid.UUID) error {
	var err error
	if kind == KindStation {
		_, err = h.st.GetStation(ctx, sc, id)
	} else {
		_, err = h.st.GetConnector(ctx, sc, id)
	}
	return notFound(err)
}

func (h *handlers) issue(kind Kind) fiber.Handler {
	return func(c fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "no-store")
		p, ok := identity.PrincipalFrom(c)
		if !ok {
			return errNoPrincipal
		}
		id, err := uuid.Parse(c.Params("id"))
		if err != nil {
			return errNotFound
		}
		format := c.Query("format")
		if format != "" && format != "png" && format != "json" {
			return errBadFormat
		}
		if err := h.visible(c.Context(), stations.ScopeFor(p), kind, id); err != nil {
			return err
		}
		token, err := h.svc.RegenerateBy(c.Context(), kind, id, p.UserID)
		if err != nil {
			return notFound(err)
		}
		url := QRURL(h.publicBase, token)
		if format == "json" {
			return httpx.OK(c, fiber.Map{"url": url, "token": token})
		}
		img, err := Sticker(url)
		if err != nil {
			return err
		}
		c.Set(fiber.HeaderContentType, "image/png")
		return c.Status(http.StatusOK).Send(img)
	}
}
