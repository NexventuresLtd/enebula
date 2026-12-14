package ocpp

import (
	"context"
	"hash/fnv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCommandInTeardownWindow (R98): a command that lands after the
// connection is marked done but before the library forgets the client gets
// ErrOffline at once, and nothing else is blocked.
func TestCommandInTeardownWindow(t *testing.T) {
	h := newHarness(t).start()
	a, b := h.rawCharger(true), h.rawCharger(true)
	got := make(chan error, 1)
	h.g.testHookTeardown.Store(ptr(func(c *conn) {
		if c.chargerID == a.f.id {
			got <- h.g.Reset(context.Background(), a.f.id, false)
		}
	}))
	// The registry still has a as current inside the window.
	a.close()
	select {
	case err := <-got:
		assert.ErrorIs(t, err, ErrOffline)
	case <-time.After(5 * time.Second):
		t.Fatal("the command in the teardown window hung")
	}
	h.waitDisconnected(a.f.id)
	begin := time.Now()
	require.NoError(t, h.g.Reset(context.Background(), b.f.id, false), "another charger is not blocked")
	assert.Less(t, time.Since(begin), time.Second)
}

// TestCommandWhenOutQueueFull (R98): a full out queue fails the command with
// ErrOffline (the connection is closed) without freezing other chargers.
func TestCommandWhenOutQueueFull(t *testing.T) {
	h := newHarness(t).start()
	a, b := h.rawCharger(true), h.rawCharger(true)
	release := make(chan struct{})
	h.g.testHookBeforeWrite.Store(ptr(func(c *conn) {
		if c.chargerID == a.f.id {
			<-release
		}
	}))
	defer close(release)
	c := h.g.reg.current(a.f.id)
	require.NotNil(t, c)
	// The write pump holds one frame (blocked in the hook); fill the queue.
	c.out <- []byte(`[2,"x0","Heartbeat",{}]`)
	require.Eventually(t, func() bool { return len(c.out) == 0 }, 2*time.Second, time.Millisecond)
	for i := 0; i < outQueueLen; i++ {
		c.out <- []byte(`[2,"x","Heartbeat",{}]`)
	}
	begin := time.Now()
	err := h.g.RemoteStop(context.Background(), a.f.id, 1)
	assert.ErrorIs(t, err, ErrOffline)
	assert.Less(t, time.Since(begin), time.Second)
	require.NoError(t, h.g.Reset(context.Background(), b.f.id, false), "another charger is not blocked")
}

// oldStripe is the 64-way stripe the gateway used before R98.
func oldStripe(id uuid.UUID) uint32 {
	f := fnv.New32a()
	_, _ = f.Write(id[:])
	return f.Sum32() % 64
}

// TestSlowSinkDoesNotDelayOtherChargers (R98): connection events of one
// charger are delivered in order without blocking any other charger, even
// one that shared a lock stripe with it before.
func TestSlowSinkDoesNotDelayOtherChargers(t *testing.T) {
	h := newHarness(t).start()
	var slow, twin fixture
	seen := map[uint32]fixture{}
	for i := 0; i < 200 && twin.id == uuid.Nil; i++ {
		f := h.charger(chargerOpt{simulated: true})
		if prev, ok := seen[oldStripe(f.id)]; ok {
			slow, twin = prev, f
		}
		seen[oldStripe(f.id)] = f
	}
	require.NotEqual(t, uuid.Nil, twin.id, "no stripe collision found")
	others := []fixture{twin, h.charger(chargerOpt{simulated: true}), h.charger(chargerOpt{simulated: true})}
	h.sink.slowFor(slow.id, 2*time.Second)

	go func() { _, _ = h.dial(slow.identity, slow.identity, slow.password) }()
	time.Sleep(100 * time.Millisecond) // the slow OnConnected is running
	for _, f := range others {
		begin := time.Now()
		h.connect(f)
		assert.Less(t, time.Since(begin), time.Second, "%s waited for another charger's sink", f.identity)
	}
	h.waitConnected(slow.id)
	require.Eventually(t, func() bool { return h.g.chargerLocksLen() == 0 }, 5*time.Second, 10*time.Millisecond,
		"per-charger lock objects are removed when idle")
}
