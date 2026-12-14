package admin

import (
	"time"

	"github.com/gofiber/fiber/v3"
)

// kigali is the reporting time zone. Rwanda has no daylight saving time, so
// the fixed UTC+2 fallback is exact when the tz database is missing.
var kigali = func() *time.Location {
	if l, err := time.LoadLocation("Africa/Kigali"); err == nil {
		return l
	}
	return time.FixedZone("CAT", 2*60*60)
}()

// dayStart is the start (as UTC) of the Kigali day holding t.
func dayStart(t time.Time) time.Time {
	k := t.In(kigali)
	return time.Date(k.Year(), k.Month(), k.Day(), 0, 0, 0, 0, kigali).UTC()
}

// monthStart is the start (as UTC) of the Kigali month holding t.
func monthStart(t time.Time) time.Time {
	k := t.In(kigali)
	return time.Date(k.Year(), k.Month(), 1, 0, 0, 0, 0, kigali).UTC()
}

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
