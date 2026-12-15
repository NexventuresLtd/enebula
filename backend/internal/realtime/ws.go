package realtime

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	fws "github.com/gofiber/contrib/v3/websocket"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"

	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/ratelimit"
	"github.com/enebula/charge/internal/server"
)

// Ticket requests per user and minute (a reconnecting client asks for one
// per attempt; its backoff keeps it far below this).
const (
	ticketsPerWindow = 30
	ticketWindow     = time.Minute
)

// Fiber locals carrying the upgrade's slot and principal to the socket.
const (
	localsSlot      = "realtime.slot"
	localsPrincipal = "realtime.principal"
)

var (
	errUnavailable = httpx.NewError(http.StatusServiceUnavailable, "realtime_unavailable",
		"Live updates are unavailable right now.")
	errBadTicket = httpx.NewError(http.StatusUnauthorized, "invalid_ticket",
		"This live-update ticket is not valid. Ask for a new one.")
	errOrigin = httpx.NewError(http.StatusForbidden, "forbidden_origin",
		"Live updates are not available to this site.")
	errTooManyConns = httpx.NewError(http.StatusTooManyRequests, "too_many_connections",
		"Too many live connections are open for this account. Close one and try again.")
	errBusy = httpx.NewError(http.StatusServiceUnavailable, "realtime_busy",
		"Live updates are busy right now. Please try again shortly.")
	errUpgrade = httpx.NewError(http.StatusUpgradeRequired, "upgrade_required",
		"This endpoint speaks WebSocket only.")
	errNoPrincipal = errors.New("realtime: ticket route reached without an authenticated principal")
)

// MountOptions are Mount's collaborators.
type MountOptions struct {
	Hub *Hub
	// Tickets is nil without Redis: both routes then answer 503
	// realtime_unavailable (clients fall back to polling).
	Tickets *Tickets
	// Origins are the browser origins allowed to open the socket: exact
	// scheme://host[:port] values (config CORS_ORIGINS and PUBLIC_BASE_URL's
	// origin). A request with another Origin is refused before its ticket
	// is used; one with no Origin (not a browser) is allowed: it still needs
	// a ticket.
	Origins []string
	// Limiter counts ticket requests (nil: not limited).
	Limiter *redis.Client
}

// Mount registers the realtime routes (identity.Mount must come first):
//
//	POST /ws/ticket            bearer, any role -> {ticket} (single use, 30 s)
//	GET  /ws?ticket=<ticket>   WebSocket upgrade
//
// The ticket travels in the URL because browsers cannot set headers on a
// WebSocket; it is single use, short lived and never logged (the request
// log records the route pattern only).
func Mount(o MountOptions) server.Mount {
	return func(r fiber.Router, _ server.Deps) {
		if o.Hub == nil || o.Tickets == nil {
			r.Post("/ws/ticket", func(c fiber.Ctx) error { return unavailable(c) })
			r.Get("/ws", func(c fiber.Ctx) error { return unavailable(c) })
			return
		}
		allowed := map[string]bool{}
		for _, origin := range o.Origins {
			if n := normalOrigin(origin); n != "" {
				allowed[n] = true
			}
		}
		limit := ratelimit.Limit(o.Limiter, "ws_ticket", ticketsPerWindow, ticketWindow, func(c fiber.Ctx) string {
			p, _ := identity.PrincipalFrom(c)
			return p.UserID.String()
		})
		r.Post("/ws/ticket", identity.RequireAuthenticated(), limit, func(c fiber.Ctx) error {
			p, ok := identity.PrincipalFrom(c)
			if !ok {
				return errNoPrincipal
			}
			t, err := o.Tickets.Issue(c.Context(), p)
			if err != nil {
				return err
			}
			return httpx.OK(c, fiber.Map{"ticket": t})
		})
		upgrade := fws.New(func(conn *fws.Conn) {
			s, _ := conn.Locals(localsSlot).(*slot)
			p, _ := conn.Locals(localsPrincipal).(identity.Principal)
			if s == nil {
				_ = conn.Close()
				return
			}
			o.Hub.serve(conn.Conn, p, s)
		}, fws.Config{
			// The origin was checked before the ticket was used (below).
			HandshakeTimeout: 10 * time.Second,
			RecoverHandler: func(conn *fws.Conn) {
				if r := recover(); r != nil {
					o.Hub.log.Error().Msg("realtime: panic while serving a socket; recovered")
					_ = conn.Close()
				}
			},
		})
		r.Get("/ws", func(c fiber.Ctx) error {
			if !fws.IsWebSocketUpgrade(c) {
				return errUpgrade
			}
			if origin := c.Get(fiber.HeaderOrigin); origin != "" && !allowed[normalOrigin(origin)] {
				return errOrigin
			}
			ctx, cancel := context.WithTimeout(c.Context(), accessTimeout)
			defer cancel()
			issued, err := o.Tickets.Consume(ctx, c.Query("ticket"))
			if errors.Is(err, ErrInvalidTicket) {
				return errBadTicket
			}
			if err != nil {
				return err
			}
			p, err := o.Hub.o.Access.Principal(ctx, issued.UserID)
			if err != nil {
				return err // 401 unauthorized / 403 account_suspended
			}
			if p.Role != issued.Role || p.TokenVersion != issued.TokenVersion {
				return errBadTicket
			}
			s, err := o.Hub.reserve(issued.UserID)
			switch {
			case errors.Is(err, errTooManyForUser):
				return errTooManyConns
			case err != nil:
				return busy(c)
			}
			c.Locals(localsSlot, s)
			c.Locals(localsPrincipal, p)
			if err := upgrade(c); err != nil {
				s.release()
				return err
			}
			return nil
		})
	}
}

// unavailable and busy render their 503 here: the error handler turns every
// 5xx error into internal_error.
func unavailable(c fiber.Ctx) error {
	return httpx.Fail(c, errUnavailable.Status, errUnavailable.Code, errUnavailable.Message)
}

func busy(c fiber.Ctx) error {
	c.Set(fiber.HeaderRetryAfter, "5")
	return httpx.Fail(c, errBusy.Status, errBusy.Code, errBusy.Message)
}

// normalOrigin is scheme://host[:port], lower-cased, of an origin or URL
// ("" when it has none).
func normalOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}
