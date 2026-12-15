package admin

import (
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/enebula/charge/internal/reporting"
)

// The reporting calendar (Africa/Kigali), shared with the partner API.
var (
	kigali     = reporting.Kigali
	dayStart   = reporting.DayStart
	monthStart = reporting.MonthStart
)

// period is an optional half-open UTC range [from, to).
type period struct{ from, to *time.Time }

// parsePeriod reads ?from and ?to: an RFC 3339 instant, or a YYYY-MM-DD
// Kigali date (from: that day's start; to: inclusive, so the next day's
// start). Anything else is a 400.
func parsePeriod(c fiber.Ctx) (period, error) {
	var p period
	for _, f := range []struct {
		name string
		dst  **time.Time
		end  bool
	}{{"from", &p.from, false}, {"to", &p.to, true}} {
		v := c.Query(f.name)
		if v == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			t = t.UTC()
			*f.dst = &t
			continue
		}
		d, err := time.ParseInLocation("2006-01-02", v, kigali)
		if err != nil {
			return period{}, invalid(f.name + " must be a date (YYYY-MM-DD) or an RFC 3339 time")
		}
		if f.end {
			d = d.AddDate(0, 0, 1)
		}
		d = d.UTC()
		*f.dst = &d
	}
	if p.from != nil && p.to != nil && !p.to.After(*p.from) {
		return period{}, invalid("to must be after from")
	}
	return p, nil
}
