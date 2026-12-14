package stations

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"

	"github.com/enebula/charge/internal/geo"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/ratelimit"
	"github.com/enebula/charge/internal/server"
)

// Public discovery limits.
const (
	DefaultRadiusKm = 25.0
	MaxRadiusKm     = 200.0
	maxQueryLen     = 100

	publicPerIP     = 120 // requests per IP per window
	publicIPWindow  = time.Minute
	maxMinKWAllowed = maxRatedKW
)

// MountPublic registers the unauthenticated discovery routes, rate limited
// per IP (rdb nil: not limited, development only):
//
//	GET /stations?lat&lng&radius_km&connector_type&min_kw&max_price&available_now&q&limit&offset
//	GET /stations/:id
//
// Statuses use d.Cfg.OfflineAfter: a charger silent for longer is offline.
func MountPublic(svc *Service, repo geo.Repo, rdb *redis.Client) server.Mount {
	return func(r fiber.Router, d server.Deps) {
		h := &publicHandlers{svc: svc, repo: repo, offlineAfter: d.Cfg.OfflineAfter}
		limit := ratelimit.Limit(rdb, "stations_public", publicPerIP, publicIPWindow, ratelimit.IP)
		r.Get("/stations", limit, h.list)
		r.Get("/stations/:id", limit, h.get)
	}
}

type publicHandlers struct {
	svc          *Service
	repo         geo.Repo
	offlineAfter time.Duration
}

func badQuery(code, message string) error {
	return httpx.NewError(http.StatusBadRequest, code, message)
}

var (
	errLocation = badQuery("invalid_location",
		"lat and lng must be given together: lat from -90 to 90 and lng from -180 to 180.")
	errRadius = badQuery("invalid_radius", "radius_km must be a number more than 0 and at most 200.")
)

// finiteParam parses a float query value, refusing NaN and Inf.
func finiteParam(v string) (float64, bool) {
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// parseDiscovery reads and validates the search parameters.
func parseDiscovery(c fiber.Ctx) (DiscoveryQuery, error) {
	args := c.Request().URI().QueryArgs()
	q := DiscoveryQuery{RadiusKm: DefaultRadiusKm}

	hasLat, hasLng := args.Has("lat"), args.Has("lng")
	if hasLat != hasLng {
		return q, errLocation
	}
	if hasLat {
		lat, ok1 := finiteParam(c.Query("lat"))
		lng, ok2 := finiteParam(c.Query("lng"))
		if !ok1 || !ok2 || lat < -90 || lat > 90 || lng < -180 || lng > 180 {
			return q, errLocation
		}
		q.Lat, q.Lng = &lat, &lng
	}
	if args.Has("radius_km") {
		r, ok := finiteParam(c.Query("radius_km"))
		if !ok || r <= 0 || r > MaxRadiusKm {
			return q, errRadius
		}
		q.RadiusKm = r
	}
	if args.Has("connector_type") {
		t := ConnectorType(strings.ToUpper(strings.TrimSpace(c.Query("connector_type"))))
		if !t.valid() {
			return q, badQuery("invalid_filter", "connector_type must be GBT_AC, GBT_DC, CCS2, TYPE2 or CHADEMO.")
		}
		q.ConnectorType = t
	}
	if args.Has("min_kw") {
		v, ok := finiteParam(c.Query("min_kw"))
		if !ok || v < 0 || v > maxMinKWAllowed {
			return q, badQuery("invalid_filter", "min_kw must be a number from 0 to 99999.99.")
		}
		q.MinKW = &v
	}
	if args.Has("max_price") {
		v, err := strconv.ParseInt(strings.TrimSpace(c.Query("max_price")), 10, 64)
		if err != nil || v < 0 {
			return q, badQuery("invalid_filter", "max_price must be a whole number of RWF, 0 or more.")
		}
		q.MaxPrice = &v
	}
	if args.Has("available_now") {
		v, err := strconv.ParseBool(c.Query("available_now"))
		if err != nil {
			return q, badQuery("invalid_filter", "available_now must be true or false.")
		}
		q.AvailableNow = v
	}
	q.Q = strings.TrimSpace(c.Query("q"))
	if utf8.RuneCountInString(q.Q) > maxQueryLen {
		return q, badQuery("invalid_filter", "q must be at most 100 characters.")
	}
	page, err := httpx.ParsePage(c)
	if err != nil {
		return q, err
	}
	q.Limit, q.Offset = page.Limit, page.Offset
	return q, nil
}

func (h *publicHandlers) list(c fiber.Ctx) error {
	q, err := parseDiscovery(c)
	if err != nil {
		return err
	}
	cards, total, err := h.svc.Discover(c.Context(), h.repo, q, h.offlineAfter)
	if err != nil {
		return err
	}
	return httpx.OK(c, cards, fiber.Map{"total": total, "limit": q.Limit, "offset": q.Offset})
}

func (h *publicHandlers) get(c fiber.Ctx) error {
	id, err := pathID(c)
	if err != nil {
		return err
	}
	card, err := h.svc.PublicStation(c.Context(), id, h.offlineAfter)
	if err != nil {
		return fail(err)
	}
	return httpx.OK(c, card)
}
