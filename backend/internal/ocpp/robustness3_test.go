package ocpp

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/lorenzodonini/ocpp-go/ocpp"
	"github.com/lorenzodonini/ocpp-go/ocppj"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// gatedCharger is a raw charger that reports each CSMS call it receives and
// answers it (Accepted) only when the test releases it.
type gatedCharger struct {
	f        fixture
	ws       *websocket.Conn
	received chan string // message ids of CSMS calls, in order
	release  chan struct{}
	stop     chan struct{}
}

func (h *harness) gatedCharger() *gatedCharger {
	f := h.charger(chargerOpt{simulated: true})
	gc := &gatedCharger{f: f, ws: h.rawConnect(f), received: make(chan string, 256),
		release: make(chan struct{}), stop: make(chan struct{})}
	h.t.Cleanup(func() { close(gc.stop) })
	go func() {
		for {
			_, data, err := gc.ws.ReadMessage()
			if err != nil {
				return
			}
			var arr []json.RawMessage
			if json.Unmarshal(data, &arr) != nil || len(arr) < 3 || string(arr[0]) != "2" {
				continue
			}
			var id string
			_ = json.Unmarshal(arr[1], &id)
			gc.received <- id
			select {
			case <-gc.release:
			case <-gc.stop:
				return
			}
			_ = gc.ws.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf(`[3,%q,{"status":"Accepted"}]`, id)))
		}
	}()
	return gc
}

func (gc *gatedCharger) answer(t *testing.T) {
	t.Helper()
	select {
	case gc.release <- struct{}{}:
	case <-time.After(3 * time.Second):
		t.Fatal("the charger was not waiting to answer")
	}
}

func queuedLen(d *dispatcher, key string) int {
	n := 0
	d.locked(func() {
		if q := d.clients[key]; q != nil {
			n = len(q.queue)
		}
	})
	return n
}

func clientFailed(d *dispatcher, key string) bool {
	failed := false
	d.locked(func() {
		if q := d.clients[key]; q != nil {
			failed = q.failed
		}
	})
	return failed
}

// TestGatewayGuardKeepsTimeoutsOutOfAnswers (R104): through the real read
// loop and guard, a command timeout fired in the exact window between the
// library's parse of an answer and CompleteRequest must wait for the answer
// to be handled (else it takes the answered command's callback and the next
// command of another type gets the wrong answer: a crash). 200 rounds,
// alternating Reset and RemoteStartTransaction with the other queued behind.
func TestGatewayGuardKeepsTimeoutsOutOfAnswers(t *testing.T) {
	// 400 answers in well under 8 s: above the inbound flood limit, which
	// would drop answers (set before the gateway starts; restored after).
	saved := floodLimits
	floodLimits.rate, floodLimits.burst = 1e6, 1e6
	t.Cleanup(func() { floodLimits = saved })
	h := newHarness(t).start()
	gc := h.gatedCharger()
	d := h.g.v.(*v16).d
	key := h.g.reg.current(gc.f.id).key

	var (
		mu       sync.Mutex
		expiries []chan struct{}
		broken   atomic.Int32
	)
	testHookComplete.Store(ptr(func(id, reqID string) {
		if id != key {
			return
		}
		waiting, done := make(chan struct{}), make(chan struct{})
		var once sync.Once
		h.g.testHookGuardWait.Store(ptr(func() { once.Do(func() { close(waiting) }) }))
		mu.Lock()
		expiries = append(expiries, done)
		mu.Unlock()
		go func() { d.expire(id, reqID); close(done) }() // the timeout fires now
		select {
		case <-waiting: // it waits for this answer to be handled: correct
		case <-done:
			broken.Add(1) // it ran inside the window
		case <-time.After(3 * time.Second):
			broken.Add(1)
		}
	}))
	t.Cleanup(func() { testHookComplete.Store(nil) })

	reset := func() error { return h.g.Reset(context.Background(), gc.f.id, false) }
	start := func() error { return h.g.RemoteStart(context.Background(), gc.f.id, 1, tagA) }
	for i := range 200 {
		first, second := reset, start
		if i%2 == 1 {
			first, second = start, reset
		}
		r1, r2 := make(chan error, 1), make(chan error, 1)
		go func() { r1 <- first() }()
		waitFor(t, gc.received, "command 1 written")
		go func() { r2 <- second() }()
		require.Eventually(t, func() bool { return queuedLen(d, key) == 1 }, 3*time.Second, time.Millisecond,
			"command 2 queued behind command 1")
		gc.answer(t)
		waitFor(t, gc.received, "command 2 written")
		gc.answer(t)
		require.NoError(t, waitFor(t, r1, "command 1"), "round %d", i)
		require.NoError(t, waitFor(t, r2, "command 2"), "round %d", i)
		mu.Lock()
		pending := expiries
		expiries = nil
		mu.Unlock()
		for _, done := range pending { // no stale timeout carries into the next round
			waitFor(t, done, "the forced timeout to finish")
		}
		require.Zero(t, broken.Load(), "round %d: a timeout ran inside an answer", i)
	}
}

// TestQueueFullWhileAnswering (R104): command 1 is answered while command 2's
// write overflows the out queue. Command 1 gets its own answer, command 2
// ErrOffline, nothing panics.
func TestQueueFullWhileAnswering(t *testing.T) {
	h := newHarness(t).start()
	gc := h.gatedCharger()
	d := h.g.v.(*v16).d
	c := h.g.reg.current(gc.f.id)
	require.NotNil(t, c)

	r1, r2 := make(chan error, 1), make(chan error, 1)
	go func() { r1 <- h.g.Reset(context.Background(), gc.f.id, false) }()
	waitFor(t, gc.received, "command 1 written")
	go func() { r2 <- h.g.RemoteStart(context.Background(), gc.f.id, 1, tagA) }()
	require.Eventually(t, func() bool { return queuedLen(d, c.key) == 1 }, 3*time.Second, time.Millisecond)

	// Hold the write pump on one frame and fill the out queue.
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	h.g.testHookBeforeWrite.Store(ptr(func(x *conn) {
		if x == c {
			<-release
		}
	}))
	c.out <- []byte(`[2,"x0","Heartbeat",{}]`)
	require.Eventually(t, func() bool { return len(c.out) == 0 }, 3*time.Second, time.Millisecond)
	for range outQueueLen {
		c.out <- []byte(`[2,"x","Heartbeat",{}]`)
	}

	gc.answer(t) // command 1 answered; command 2's write overflows
	require.NoError(t, waitFor(t, r1, "command 1"), "command 1 gets its own answer")
	require.Eventually(t, func() bool { return clientFailed(d, c.key) }, 3*time.Second, time.Millisecond)
	unblock()
	assert.ErrorIs(t, waitFor(t, r2, "command 2"), ErrOffline)
	h.waitDisconnected(gc.f.id)
}

// panickyState panics when a request of one client is recorded, while the
// dispatcher holds d.mu.
type panickyState struct {
	ocppj.ServerState
	client string
}

func (p panickyState) AddPendingRequest(client, id string, req ocpp.Request) {
	if client == p.client {
		panic("state failed (test)")
	}
	p.ServerState.AddPendingRequest(client, id, req)
}

// TestDispatcher_PanicUnderLockFailsOnlyThatClient (R104): a panic raised
// while d.mu is held is recovered without leaving d.mu locked: that client
// is failed (its connection closed) and the others keep working.
func TestDispatcher_PanicUnderLockFailsOnlyThatClient(t *testing.T) {
	d := newDispatcher()
	net := &recordingNet{}
	d.SetNetworkServer(net)
	d.SetTimeout(time.Second)
	d.SetPendingRequestState(panickyState{ServerState: ocppj.NewServerState(&sync.RWMutex{}), client: "boom"})
	failed := make(chan string, 4)
	d.SetConnectionHooks(func(id string) { failed <- id }, nil)
	d.Start()
	t.Cleanup(func() { // bounded: a broken dispatcher may hold d.mu for good
		stopped := make(chan struct{})
		go func() { d.Stop(); close(stopped) }()
		select {
		case <-stopped:
		case <-time.After(3 * time.Second):
			t.Error("Stop hung: d.mu is still held")
		}
	})
	d.CreateClient("boom")
	d.CreateClient("c")

	require.NoError(t, d.SendRequest("boom", bundle(t, 0)))
	assert.Equal(t, "boom", waitFor(t, failed, "the panicking client failed"))
	sent := make(chan error, 1)
	go func() { sent <- d.SendRequest("c", bundle(t, 1)) }()
	require.NoError(t, waitFor(t, sent, "SendRequest for another client (d.mu free)"))
	require.Eventually(t, func() bool { return len(net.ids()) == 1 }, 3*time.Second, time.Millisecond,
		"the other client is served")
}
