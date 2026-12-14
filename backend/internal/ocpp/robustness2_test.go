package ocpp

import (
	"context"
	"hash/fnv"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCommandInTeardownWindow (R98, R99): a command that lands after the
// connection is marked done but before the library forgets the client fails
// with ErrOffline once teardown goes on (its write fails: nothing is
// cancelled, the disconnect fails it), and nothing else is blocked.
func TestCommandInTeardownWindow(t *testing.T) {
	h := newHarness(t).start()
	a, b := h.rawCharger(true), h.rawCharger(true)
	d := h.g.v.(*v16).d
	got := make(chan error, 1)
	var inWindow atomic.Bool
	h.g.testHookTeardown.Store(ptr(func(c *conn) {
		if c.chargerID != a.f.id { // the registry still has a as current here
			return
		}
		go func() { got <- h.g.Reset(context.Background(), a.f.id, false) }()
		// Stay in the window until the command reached the dispatcher and its
		// write failed there (the client is marked failed): no sleeping.
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if clientFailed(d, c.key) {
				inWindow.Store(true)
				return
			}
			runtime.Gosched()
		}
	}))
	a.close()
	select {
	case err := <-got:
		assert.ErrorIs(t, err, ErrOffline)
	case <-time.After(5 * time.Second):
		t.Fatal("the command in the teardown window hung")
	}
	require.True(t, inWindow.Load(), "the command must land inside the teardown window")
	h.waitDisconnected(a.f.id)
	var reason string
	require.NoError(t, h.pool.QueryRow(h.ctx, `SELECT close_reason FROM charger_connections WHERE charger_id = $1`,
		a.f.id).Scan(&reason))
	assert.Equal(t, "closed_by_charger", reason, "a failed write after the peer closed keeps the real reason")
	begin := time.Now()
	require.NoError(t, h.g.Reset(context.Background(), b.f.id, false), "another charger is not blocked")
	assert.Less(t, time.Since(begin), time.Second)
}

// TestCommandWhenOutQueueFull (R98, R99): a full out queue closes the
// connection; the command fails with ErrOffline when it is torn down, the
// sink hears OnDisconnected once, and other chargers are not blocked.
func TestCommandWhenOutQueueFull(t *testing.T) {
	h := newHarness(t).start()
	a, b := h.rawCharger(true), h.rawCharger(true)
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	h.g.testHookBeforeWrite.Store(ptr(func(c *conn) {
		if c.chargerID == a.f.id {
			<-release
		}
	}))
	c := h.g.reg.current(a.f.id)
	require.NotNil(t, c)
	// The write pump holds one frame (blocked in the hook); fill the queue.
	c.out <- []byte(`[2,"x0","Heartbeat",{}]`)
	require.Eventually(t, func() bool { return len(c.out) == 0 }, 2*time.Second, time.Millisecond)
	for i := 0; i < outQueueLen; i++ {
		c.out <- []byte(`[2,"x","Heartbeat",{}]`)
	}
	got := make(chan error, 1)
	go func() { got <- h.g.RemoteStop(context.Background(), a.f.id, 1) }()
	require.Eventually(t, func() bool {
		select {
		case <-c.closing:
			return true
		default:
			return false
		}
	}, 2*time.Second, time.Millisecond, "the failed write closes the connection")

	begin := time.Now()
	require.NoError(t, h.g.Reset(context.Background(), b.f.id, false), "another charger is not blocked")
	assert.Less(t, time.Since(begin), time.Second)

	unblock() // the write pump may go on: the connection closes and is torn down
	select {
	case err := <-got:
		assert.ErrorIs(t, err, ErrOffline)
	case <-time.After(3 * time.Second):
		t.Fatal("the command never ended")
	}
	h.waitDisconnected(a.f.id)
	require.Eventually(t, func() bool {
		n := 0
		for _, call := range h.sink.of("disconnected") {
			if call.chargerID == a.f.id {
				n++
			}
		}
		return n == 1
	}, 3*time.Second, 10*time.Millisecond, "OnDisconnected once")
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

	entered := make(chan struct{})
	var once sync.Once
	h.sink.mu.Lock()
	h.sink.onEnter = func(kind string, id uuid.UUID) {
		if kind == "connected" && id == slow.id {
			once.Do(func() { close(entered) })
		}
	}
	h.sink.mu.Unlock()
	go func() { _, _ = h.dial(slow.identity, slow.identity, slow.password) }()
	waitFor(t, entered, "the slow OnConnected") // it is running now
	for _, f := range others {
		begin := time.Now()
		h.connect(f)
		assert.Less(t, time.Since(begin), time.Second, "%s waited for another charger's sink", f.identity)
	}
	h.waitConnected(slow.id)
	require.Eventually(t, func() bool { return h.g.chargerLocksLen() == 0 }, 5*time.Second, 10*time.Millisecond,
		"per-charger lock objects are removed when idle")
}
