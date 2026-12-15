package sim

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// t0 is where the fake clock starts.
var t0 = time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)

// fakeClock is a manually driven Clock: nothing fires until Advance moves it.
// A test waits for the simulator to arm the timer it expects (waitTimerAt),
// advances, and waits for the resulting message, so no test sleeps for the
// simulator's own time.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
	// armed lists the duration of every timer ever created (backoff assertions).
	armed []time.Duration
}

type fakeTimer struct {
	at     time.Time
	period time.Duration // > 0: a ticker
	ch     chan time.Time
	done   bool
}

func newFakeClock(start time.Time) *fakeClock { return &fakeClock{now: start} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) add(d, period time.Duration) (<-chan time.Time, func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.addAt(c.now.Add(d), period)
}

func (c *fakeClock) addAt(at time.Time, period time.Duration) (<-chan time.Time, func()) {
	c.armed = append(c.armed, at.Sub(c.now))
	t := &fakeTimer{at: at, period: period, ch: make(chan time.Time, 1)}
	if !at.After(c.now) && period == 0 {
		t.ch <- c.now
		t.done = true
		return t.ch, func() {}
	}
	c.timers = append(c.timers, t)
	return t.ch, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		t.done = true
	}
}

func (c *fakeClock) NewTimer(d time.Duration) (<-chan time.Time, func()) { return c.add(d, 0) }
func (c *fakeClock) NewTimerAt(at time.Time) (<-chan time.Time, func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.addAt(at, 0)
}
func (c *fakeClock) NewTicker(d time.Duration) (<-chan time.Time, func()) { return c.add(d, d) }

// Advance moves the clock forward and fires what came due (a ticker at most
// once per call, like a real ticker that was not read).
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	live := c.timers[:0]
	for _, t := range c.timers {
		if t.done {
			continue
		}
		if !t.at.After(c.now) {
			select {
			case t.ch <- c.now:
			default:
			}
			if t.period > 0 {
				for !t.at.After(c.now) {
					t.at = t.at.Add(t.period)
				}
			} else {
				t.done = true
				continue
			}
		}
		live = append(live, t)
	}
	c.timers = live
}

// hasTimerAt reports whether a live timer or ticker will fire next at at.
func (c *fakeClock) hasTimerAt(at time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range c.timers {
		if !t.done && t.at.Equal(at) {
			return true
		}
	}
	return false
}

// waitTimerAt waits until the simulator armed a timer for at.
func (c *fakeClock) waitTimerAt(t *testing.T, at time.Time) {
	t.Helper()
	require.Eventually(t, func() bool { return c.hasTimerAt(at) }, 5*time.Second, time.Millisecond,
		"no timer was armed for %s (now %s); pending: %s", at.Format("15:04:05.000"), c.Now().Format("15:04:05.000"), c.pending())
}

// armedDurations returns a copy of every timer duration requested so far.
func (c *fakeClock) armedDurations() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Duration(nil), c.armed...)
}

// pending describes the live timers (for failure messages).
func (c *fakeClock) pending() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, t := range c.timers {
		if !t.done {
			out = append(out, t.at.Format("15:04:05.000"))
		}
	}
	return strings.Join(out, " ")
}
