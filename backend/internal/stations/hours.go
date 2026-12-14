package stations

import (
	"bytes"
	"encoding/json"
	"regexp"
)

// Weekdays, in order, as opening-hours keys.
var weekdays = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

// DayHours is one day: Closed, or open from Open to Close ("HH:MM", Close may
// be "24:00"; Open is before Close, so a night that runs past midnight is
// written as two days).
type DayHours struct {
	Open, Close string
	Closed      bool
}

// OpeningHours is when a station is open: Always (the "24h" shortcut) or a
// set of days. A day that is not listed is closed.
//
// JSON: {"24h": true} or {"mon": {"open": "08:00", "close": "22:00"}, "sun": "closed", ...}
type OpeningHours struct {
	Always bool
	Days   map[string]DayHours
}

// MarshalJSON writes the documented shape.
func (h OpeningHours) MarshalJSON() ([]byte, error) {
	if h.Always {
		return []byte(`{"24h":true}`), nil
	}
	m := make(map[string]any, len(h.Days))
	for day, d := range h.Days {
		if d.Closed {
			m[day] = "closed"
		} else {
			m[day] = map[string]string{"open": d.Open, "close": d.Close}
		}
	}
	return json.Marshal(m)
}

var hhmm = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

func validDay(day string) bool {
	for _, d := range weekdays {
		if d == day {
			return true
		}
	}
	return false
}

// ParseOpeningHours validates raw opening-hours JSON. Empty input or JSON
// null is nil (not given).
func ParseOpeningHours(raw json.RawMessage) (*OpeningHours, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	bad := func(format string, args ...any) error { return invalid("opening_hours", format, args...) }
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, bad(`must be an object such as {"24h": true} or {"mon": {"open": "08:00", "close": "22:00"}}`)
	}
	if len(m) == 0 {
		return nil, bad(`must list at least one day, or be {"24h": true}`)
	}
	if v, ok := m["24h"]; ok {
		if string(bytes.TrimSpace(v)) != "true" || len(m) != 1 {
			return nil, bad(`"24h" must be true and the only key`)
		}
		return &OpeningHours{Always: true}, nil
	}
	h := &OpeningHours{Days: map[string]DayHours{}}
	for day, v := range m {
		if !validDay(day) {
			return nil, bad("has an unknown day %q (use mon, tue, wed, thu, fri, sat, sun or 24h)", day)
		}
		var s string
		if json.Unmarshal(v, &s) == nil {
			if s != "closed" {
				return nil, bad(`%s must be "closed" or {"open": "HH:MM", "close": "HH:MM"}`, day)
			}
			h.Days[day] = DayHours{Closed: true}
			continue
		}
		var span map[string]string
		if json.Unmarshal(v, &span) != nil || len(span) != 2 || span["open"] == "" || span["close"] == "" {
			return nil, bad(`%s must be "closed" or {"open": "HH:MM", "close": "HH:MM"}`, day)
		}
		open, cl := span["open"], span["close"]
		if !hhmm.MatchString(open) || (!hhmm.MatchString(cl) && cl != "24:00") {
			return nil, bad("%s times must be HH:MM (00:00 to 23:59; close may be 24:00)", day)
		}
		if open >= cl { // same-length HH:MM strings compare in time order
			return nil, bad("%s must open before it closes", day)
		}
		h.Days[day] = DayHours{Open: open, Close: cl}
	}
	return h, nil
}

// encodeHours is the stored text form ("" when not given).
func encodeHours(h *OpeningHours) (string, error) {
	if h == nil {
		return "", nil
	}
	b, err := json.Marshal(h)
	return string(b), err
}

// decodeHours reads the stored text form. Text that is not valid opening
// hours (written outside the service) reads as not given.
func decodeHours(s string) *OpeningHours {
	h, err := ParseOpeningHours(json.RawMessage(s))
	if err != nil {
		return nil
	}
	return h
}
