package sim

import "time"

// wattMsPerWh is how many W*ms make one Wh (3600 s * 1000 ms).
const wattMsPerWh = 3_600_000

// meter is one connector's energy register: whole Wh, plus the exact W*ms
// remainder below one Wh, so many short deliveries add up to exactly what one
// long delivery would (no float, no drift). The register never goes down.
//
// It is owned by one goroutine (the engine).
type meter struct {
	powerW     int64
	wh         int64 // register at the start of the current delivery (or now, when idle)
	rem        int64 // W*ms below one Wh, 0 <= rem < wattMsPerWh
	delivering bool
	since      time.Time
	high       int64 // highest reading handed out
}

// total is the register at t as whole Wh and the remainder, without changing
// the meter.
func (m *meter) total(t time.Time) (wh, rem int64) {
	if !m.delivering {
		return m.wh, m.rem
	}
	ms := t.Sub(m.since).Milliseconds()
	if ms < 0 {
		ms = 0
	}
	sum := m.rem + m.powerW*ms
	return m.wh + sum/wattMsPerWh, sum % wattMsPerWh
}

// read is the Energy.Active.Import.Register value at t in Wh: power x elapsed
// time, floored to a whole Wh. It never decreases between calls.
func (m *meter) read(t time.Time) int64 {
	wh, _ := m.total(t)
	if wh < m.high {
		wh = m.high
	}
	m.high = wh
	return wh
}

// peek is what read would return, without recording it: the value to persist
// (it is never below anything already reported).
func (m *meter) peek(t time.Time) int64 {
	wh, _ := m.total(t)
	return max(wh, m.high)
}

// start begins delivering power at t.
func (m *meter) start(t time.Time) {
	if !m.delivering {
		m.delivering, m.since = true, t
	}
}

// stop folds what was delivered up to t into the register and stops delivering.
func (m *meter) stop(t time.Time) {
	if !m.delivering {
		return
	}
	m.wh, m.rem = m.total(t)
	m.delivering = false
	if m.wh > m.high {
		m.high = m.wh
	}
}
