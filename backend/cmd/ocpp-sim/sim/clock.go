package sim

import (
	"math/rand/v2"
	"time"
)

// Clock is the simulator's source of time and timers. Production uses the
// system clock; tests drive a fake one so no test sleeps.
type Clock interface {
	Now() time.Time
	// NewTimer returns a channel that receives once, d from now, and a function
	// that cancels the timer.
	NewTimer(d time.Duration) (<-chan time.Time, func())
	// NewTimerAt is NewTimer for an absolute point in time (immediately due if
	// it is not in the future).
	NewTimerAt(at time.Time) (<-chan time.Time, func())
	// NewTicker returns a channel that receives every d until it is stopped.
	NewTicker(d time.Duration) (<-chan time.Time, func())
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now().UTC() }

func (realClock) NewTimer(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTimer(d)
	return t.C, func() { t.Stop() }
}

func (c realClock) NewTimerAt(at time.Time) (<-chan time.Time, func()) {
	return c.NewTimer(max(time.Until(at), 0))
}

func (realClock) NewTicker(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTicker(d)
	return t.C, t.Stop
}

// backoff is the reconnect delay: base, doubling each attempt up to max, with
// "equal" jitter (a random point in the upper half), so a delay is never below
// half its nominal value (no hot loop) and never above max.
type backoff struct {
	base, max time.Duration
	rnd       func() float64
	attempt   int
}

func newBackoff(base, max time.Duration, rnd func() float64) *backoff {
	if rnd == nil {
		rnd = rand.Float64
	}
	return &backoff{base: base, max: max, rnd: rnd}
}

// nominal is the delay before jitter for the current attempt.
func (b *backoff) nominal() time.Duration {
	d := b.base
	for i := 0; i < b.attempt && d < b.max; i++ {
		d *= 2
	}
	return min(d, b.max)
}

// next returns the delay for the current attempt and advances to the next.
func (b *backoff) next() time.Duration {
	d := b.nominal()
	if b.attempt < 62 {
		b.attempt++
	}
	j := b.rnd()
	if j < 0 {
		j = 0
	}
	if j > 1 {
		j = 1
	}
	return time.Duration(float64(d) * (0.5 + 0.5*j))
}

// reset starts the sequence over (after a connection that stayed up).
func (b *backoff) reset() { b.attempt = 0 }
