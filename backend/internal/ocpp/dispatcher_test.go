package ocpp

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/config"
)

// rawCharger is a raw WebSocket charger that answers every CALL from the
// CSMS with Accepted (answer=true) or never answers (answer=false).
type rawCharger struct {
	f      fixture
	ws     *websocket.Conn
	answer bool
	wmu    sync.Mutex
	done   chan struct{}
}

func (h *harness) rawCharger(answer bool) *rawCharger {
	f := h.charger(chargerOpt{simulated: true})
	rc := &rawCharger{f: f, ws: h.rawConnect(f), answer: answer, done: make(chan struct{})}
	go rc.loop()
	return rc
}

func (rc *rawCharger) loop() {
	defer close(rc.done)
	for {
		_, data, err := rc.ws.ReadMessage()
		if err != nil {
			return
		}
		var arr []json.RawMessage
		if json.Unmarshal(data, &arr) != nil || len(arr) < 3 || string(arr[0]) != "2" || !rc.answer {
			continue
		}
		rc.wmu.Lock()
		_ = rc.ws.WriteMessage(websocket.TextMessage, []byte(`[3,`+string(arr[1])+`,{"status":"Accepted"}]`))
		rc.wmu.Unlock()
	}
}

func (rc *rawCharger) close() {
	rc.wmu.Lock()
	_ = rc.ws.Close()
	rc.wmu.Unlock()
	<-rc.done
}

// TestDispatcher_NoStallUnderTimeoutsAndRacingAnswers (R93): many chargers,
// command timeouts on silent ones, answers racing on others, connections
// closing mid-command. ocpp-go's DefaultServerDispatcher stalls for every
// charger here (its pump blocks on its own capacity-1 channel); the gateway's
// dispatcher must keep serving every charger, tear connections down and stop.
func TestDispatcher_NoStallUnderTimeoutsAndRacingAnswers(t *testing.T) {
	h := newHarness(t, func(c *config.Config) { c.OCPPCommandTimeout = 40 * time.Millisecond })
	h.start()
	var answering, silent, closing []*rawCharger
	for range 6 {
		answering = append(answering, h.rawCharger(true))
		silent = append(silent, h.rawCharger(false))
	}
	for range 4 {
		closing = append(closing, h.rawCharger(true))
	}
	all := append(append(append([]*rawCharger{}, answering...), silent...), closing...)

	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	var sent atomic.Int64
	for i := range 24 {
		wg.Go(func() {
			for n := 0; ctx.Err() == nil; n++ {
				rc := all[(i+n)%len(all)]
				begin := time.Now()
				err := h.g.RemoteStop(context.Background(), rc.f.id, n)
				sent.Add(1)
				if time.Since(begin) > time.Second {
					t.Errorf("a command took %v (limit 40 ms)", time.Since(begin))
					return
				}
				if err != nil && !errors.Is(err, ErrTimeout) && !errors.Is(err, ErrOffline) {
					t.Errorf("unexpected error %v", err)
					return
				}
			}
		})
	}
	time.Sleep(500 * time.Millisecond)
	for _, rc := range closing {
		rc.close() // close mid-stream: dispatches to closing connections fail
	}
	wg.Wait()
	t.Logf("%d commands sent", sent.Load())

	// Every answering charger is still served.
	for _, rc := range answering {
		require.Eventually(t, func() bool { return h.g.RemoteStop(context.Background(), rc.f.id, 1) == nil },
			3*time.Second, 10*time.Millisecond, "charger %s no longer served", rc.f.identity)
	}
	// Teardown is never blocked by the dispatcher.
	for _, rc := range append(answering, silent...) {
		rc.close()
	}
	for _, rc := range all {
		h.waitDisconnected(rc.f.id)
	}
	done := make(chan struct{})
	go func() { h.stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Stop did not return")
	}
	requireNoServerGoroutines(t)
}

// TestDispatcher_ClosingChargerNeverBlocksOthers: a command to a charger
// that is closing returns promptly, and another charger's command is not
// delayed by it.
func TestDispatcher_ClosingChargerNeverBlocksOthers(t *testing.T) {
	h := newHarness(t).start()
	slow := h.rawCharger(false)
	fast := h.rawCharger(true)
	errc := make(chan error, 1)
	go func() { errc <- h.g.Reset(context.Background(), slow.f.id, false) }()
	time.Sleep(50 * time.Millisecond)
	begin := time.Now()
	require.NoError(t, h.g.Reset(context.Background(), fast.f.id, false))
	assert.Less(t, time.Since(begin), 500*time.Millisecond)
	slow.close()
	select {
	case err := <-errc:
		assert.ErrorIs(t, err, ErrOffline)
		assert.Less(t, time.Since(begin), time.Second, "failed at once when the connection closed")
	case <-time.After(3 * time.Second):
		t.Fatal("the command to the closing charger hung")
	}
}
