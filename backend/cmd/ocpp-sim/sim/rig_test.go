package sim

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

// syncBuf is a log sink safe for concurrent writers.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// testConfig is a simulator configuration for tests: a fake clock, no jitter
// reduction, and 36 kW so that 100 ms of charging is exactly 1 Wh.
func testConfig(url string, clk Clock, log *syncBuf) SimConfig {
	cfg := DefaultConfig()
	cfg.URL, cfg.ID, cfg.Password = url, testID, testPassword
	cfg.Version = "test"
	cfg.Clock = clk
	cfg.Rand = func() float64 { return 1 }
	cfg.PowerW = 36_000
	cfg.MeterInterval = 100 * time.Millisecond
	cfg.PlugInDelay = 3 * time.Second
	cfg.UnplugDelay = 2 * time.Second
	cfg.ResetPause = time.Second
	cfg.DropAfter = 15 * time.Second
	cfg.Log = zerolog.New(log).Level(zerolog.DebugLevel)
	return cfg
}

// rig is a simulator connected to the fake central system on a fake clock.
type rig struct {
	t      *testing.T
	csms   *csms
	clk    *fakeClock
	logs   *syncBuf
	cfg    SimConfig
	sim    *Sim
	cancel context.CancelFunc
	done   chan error
	closed bool
}

func newRig(t *testing.T, mutate ...func(*SimConfig)) *rig {
	t.Helper()
	return newRigWith(t, newCSMS(t), mutate...)
}

func newRigWith(t *testing.T, cs *csms, mutate ...func(*SimConfig)) *rig {
	t.Helper()
	r := &rig{t: t, csms: cs, clk: newFakeClock(t0), logs: &syncBuf{}}
	r.cfg = testConfig(r.csms.url(), r.clk, r.logs)
	for _, m := range mutate {
		m(&r.cfg)
	}
	return r
}

// start runs the simulator and waits until it booted and announced its
// connectors.
func (r *rig) start() *rig {
	r.t.Helper()
	r.run()
	select {
	case <-r.sim.Booted():
	case err := <-r.done:
		r.closed = true
		r.t.Fatalf("the simulator stopped before booting: %v", err)
	case <-time.After(5 * time.Second):
		r.t.Fatal("the simulator did not boot")
	}
	r.csms.waitStatuses(1 + r.cfg.Connectors)
	return r
}

// run starts the simulator without waiting for it.
func (r *rig) run() {
	r.sim = New(r.cfg)
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel, r.done = cancel, make(chan error, 1)
	go func() { r.done <- r.sim.Run(ctx) }()
	r.t.Cleanup(func() { _ = r.stop() })
}

// stop ends the simulator and returns what Run returned.
func (r *rig) stop() error {
	if r.closed {
		return nil
	}
	r.closed = true
	r.cancel()
	select {
	case err := <-r.done:
		return err
	case <-time.After(10 * time.Second):
		r.t.Error("Run did not return after the context ended")
		return nil
	}
}

// waitStatus waits until the simulator reported the status at least n times.
func (r *rig) waitStatus(s string, n int) {
	r.t.Helper()
	r.csms.wait(fmt.Sprintf("status %s x%d", s, n), func() bool {
		cnt := 0
		for _, f := range r.csms.frames {
			if f.action == "StatusNotification" {
				st := fmt.Sprintf("%d:%s", f.num("connectorId"), f.str("status"))
				if code := f.str("errorCode"); code != "NoError" {
					st += ":" + code
				}
				if st == s {
					cnt++
				}
			}
		}
		return cnt >= n
	})
}

// advanceTo moves the clock to at, once the simulator armed a timer for it.
func (r *rig) advanceTo(at time.Time) {
	r.t.Helper()
	r.clk.waitTimerAt(r.t, at)
	r.clk.Advance(at.Sub(r.clk.Now()))
}

// startSession remote-starts connector n, plugs the car in, and returns once
// the simulator reports Charging; the CSMS's transaction id is returned.
func (r *rig) startSession(n int) int {
	r.t.Helper()
	require.Equal(r.t, "Accepted", r.csms.status("RemoteStartTransaction", map[string]any{"connectorId": n, "idTag": testTag}))
	starts := len(r.csms.of("StartTransaction"))
	charging := fmt.Sprintf("%d:Charging", n)
	before := r.countStatus(charging)
	r.advanceTo(r.clk.Now().Add(r.cfg.PlugInDelay))
	r.csms.waitN("StartTransaction", starts+1)
	r.waitStatus(charging, before+1)
	return r.csms.lastTx()
}

func (r *rig) countStatus(s string) int {
	cnt := 0
	for _, st := range r.csms.statuses() {
		if st == s {
			cnt++
		}
	}
	return cnt
}

// tick advances one meter interval and waits for the MeterValues it produces.
func (r *rig) tick() frame {
	r.t.Helper()
	have := len(r.csms.of("MeterValues"))
	r.advanceTo(r.clk.Now().Add(r.cfg.MeterInterval))
	return r.csms.waitN("MeterValues", have+1)[have]
}

// energy is the Energy.Active.Import.Register of a MeterValues frame.
func energy(t *testing.T, f frame) int64 {
	t.Helper()
	v, unit := f.sample("Energy.Active.Import.Register")
	require.Equal(t, "Wh", unit)
	var n int64
	_, err := fmt.Sscanf(v, "%d", &n)
	require.NoError(t, err, "energy value %q", v)
	return n
}

// logLines parses the JSON log.
func (r *rig) logLines() []map[string]any {
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(r.logs.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err == nil {
			out = append(out, m)
		}
	}
	return out
}

// waitDelivered waits until the CSMS confirmed everything the simulator has
// sent so far (its outbox is empty), so a following drop replays only what
// was produced after it.
func (r *rig) waitDelivered() {
	r.t.Helper()
	require.Eventually(r.t, func() bool { return r.sim.out.len() == 0 }, 5*time.Second, time.Millisecond)
}
