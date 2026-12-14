package ocpp

import (
	"crypto/tls"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ocpp16 "github.com/lorenzodonini/ocpp-go/ocpp1.6"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/core"
	"github.com/lorenzodonini/ocpp-go/ocppj"
	ocppws "github.com/lorenzodonini/ocpp-go/ws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeChannel is a ws.Channel with only an id.
type fakeChannel string

func (c fakeChannel) ID() string                             { return string(c) }
func (fakeChannel) RemoteAddr() net.Addr                     { return nil }
func (fakeChannel) TLSConnectionState() *tls.ConnectionState { return nil }

// failingWS is a ws.WsServer whose Write fails for the ids in fail and
// records what it writes for the others. disconnect plays the gateway's
// teardown (the library forgets the client and fails its callbacks).
type failingWS struct {
	ocppws.WsServer
	fail    map[string]bool
	mu      sync.Mutex
	written map[string][]string // client -> message ids
	onMsg   func(ocppws.Channel, []byte) error
	newC    func(ocppws.Channel)
	disc    func(ocppws.Channel)
	stop    chan struct{}
	// answer, when set, is called (on its own goroutine) after each write.
	answer func(id, msgID string)
}

func (w *failingWS) setFail(id string, fail bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.fail[id] = fail
}

func (w *failingWS) disconnect(id string) {
	w.mu.Lock()
	h := w.disc
	w.mu.Unlock()
	h(fakeChannel(id))
}

func (w *failingWS) AddSupportedSubprotocol(string)                         {}
func (w *failingWS) SetCheckClientHandler(func(string, *http.Request) bool) {}
func (w *failingWS) SetNewClientHandler(h func(ocppws.Channel))             { w.newC = h }
func (w *failingWS) SetDisconnectedClientHandler(h func(ocppws.Channel)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.disc = h
}
func (w *failingWS) SetMessageHandler(h func(ocppws.Channel, []byte) error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.onMsg = h
}
func (w *failingWS) Start(int, string) { <-w.stop }
func (w *failingWS) Stop()             { close(w.stop) }
func (w *failingWS) Write(id string, data []byte) error {
	w.mu.Lock()
	if w.fail[id] {
		w.mu.Unlock()
		return errNotWritable
	}
	msgID := parseFrame(data).id
	w.written[id] = append(w.written[id], msgID)
	answer := w.answer
	w.mu.Unlock()
	if answer != nil {
		go answer(id, msgID)
	}
	return nil
}

func (w *failingWS) lastID(id string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	ids := w.written[id]
	if len(ids) == 0 {
		return ""
	}
	return ids[len(ids)-1]
}

// TestDispatcher_FailedWriteThroughCentralSystem (R98, R99): a command whose
// write fails must not deadlock ocpp-go's CallbackQueue (TryQueue holds its
// mutex while calling SendRequest); it fails when the connection is torn
// down, and an unrelated charger keeps sending and receiving answers.
func TestDispatcher_FailedWriteThroughCentralSystem(t *testing.T) {
	e := newCSEnv(t, time.Second, "c", "other")
	e.ws.setFail("c", true)
	failed := make(chan error, 1)
	sent := make(chan error, 1)
	go func() {
		sent <- e.cs.Reset("c", func(_ *core.ResetConfirmation, err error) { failed <- err }, core.ResetTypeSoft)
	}()
	require.NoError(t, waitFor(t, sent, "DEADLOCK: Reset for the failing client"))
	err := waitFor(t, failed, "the failed command")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "disconnected")

	answered := make(chan string, 1)
	go func() {
		sent <- e.cs.Reset("other", func(r *core.ResetConfirmation, err error) {
			if err != nil {
				answered <- err.Error()
				return
			}
			answered <- string(r.Status)
		}, core.ResetTypeSoft)
	}()
	require.NoError(t, waitFor(t, sent, "Reset for an unrelated client"))
	e.deliver("other", `[3,"`+e.written("other", 1)+`",{"status":"Accepted"}]`)
	assert.Equal(t, "Accepted", waitFor(t, answered, "the unrelated client's answer"))
}

// csEnv is ocpp-go's central system on our dispatcher and a failingWS, with
// the gateway's connection hooks played by the test: a write failure
// disconnects the client (as teardown would), and answers are delivered
// under the per-client guard (as the read loop does).
type csEnv struct {
	t     *testing.T
	ws    *failingWS
	d     *dispatcher
	cs    ocpp16.CentralSystem
	guard sync.Mutex
}

func newCSEnv(t *testing.T, timeout time.Duration, clients ...string) *csEnv {
	t.Helper()
	e := &csEnv{t: t, ws: &failingWS{fail: map[string]bool{}, written: map[string][]string{}, stop: make(chan struct{})}}
	e.d = newDispatcher()
	e.d.SetTimeout(timeout)
	e.d.SetConnectionHooks(func(id string) {
		// As in production, where teardown runs on the read-loop goroutine:
		// never while an answer is being handed to the library.
		go func() {
			e.guard.Lock()
			defer e.guard.Unlock()
			e.ws.disconnect(id)
		}()
	}, func(_ string, fn func()) {
		e.guard.Lock()
		defer e.guard.Unlock()
		fn()
	})
	sv := ocppj.NewServer(e.ws, e.d, ocppj.NewServerState(&sync.RWMutex{}), core.Profile)
	e.cs = ocpp16.NewCentralSystem(sv, e.ws)
	e.cs.SetChargePointDisconnectedHandler(func(ocpp16.ChargePointConnection) {})
	go e.cs.Start(0, "")
	t.Cleanup(e.cs.Stop)
	require.Eventually(t, func() bool { e.ws.mu.Lock(); defer e.ws.mu.Unlock(); return e.ws.onMsg != nil && e.ws.disc != nil },
		time.Second, time.Millisecond)
	for _, c := range clients {
		e.ws.newC(fakeChannel(c))
	}
	return e
}

// deliver hands a charger's frame to the library as the read loop does.
func (e *csEnv) deliver(client, frame string) {
	e.ws.mu.Lock()
	onMsg := e.ws.onMsg
	e.ws.mu.Unlock()
	e.guard.Lock()
	defer e.guard.Unlock()
	_ = onMsg(fakeChannel(client), []byte(frame))
}

// waitFor returns the next value of ch within 3 s.
func waitFor[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatalf("%s: nothing within 3 s", what)
		var zero T
		return zero
	}
}

func (e *csEnv) written(client string, n int) string {
	e.t.Helper()
	var id string
	require.Eventually(e.t, func() bool {
		e.ws.mu.Lock()
		defer e.ws.mu.Unlock()
		if len(e.ws.written[client]) < n {
			return false
		}
		id = e.ws.written[client][n-1]
		return true
	}, 3*time.Second, time.Millisecond)
	return id
}

type result struct {
	status string
	err    error
}

// TestDispatcher_WriteFailureNeverStealsACallback (R99): command 1 is
// answered while command 2 (another type) fails to be written. Command 1
// gets its own answer, command 2 the offline error, nothing panics, and an
// unrelated client keeps flowing.
func TestDispatcher_WriteFailureNeverStealsACallback(t *testing.T) {
	for _, second := range []string{"RemoteStartTransaction", "Reset"} {
		t.Run(second, func(t *testing.T) {
			e := newCSEnv(t, 5*time.Second, "c", "other")
			first, next := make(chan result, 1), make(chan result, 1)
			require.NoError(t, e.cs.Reset("c", func(r *core.ResetConfirmation, err error) {
				if err != nil {
					first <- result{err: err}
					return
				}
				first <- result{status: string(r.Status)}
			}, core.ResetTypeSoft))
			id1 := e.written("c", 1)
			if second == "Reset" {
				require.NoError(t, e.cs.Reset("c", func(r *core.ResetConfirmation, err error) {
					next <- result{err: err}
				}, core.ResetTypeHard))
			} else {
				require.NoError(t, e.cs.RemoteStartTransaction("c", func(r *core.RemoteStartTransactionConfirmation, err error) {
					next <- result{err: err}
				}, tagA))
			}
			e.ws.setFail("c", true) // the next write fails: the connection is gone
			e.deliver("c", `[3,"`+id1+`",{"status":"Accepted"}]`)

			r1 := waitFor(t, first, "command 1")
			require.NoError(t, r1.err)
			assert.Equal(t, "Accepted", r1.status, "command 1 gets its own answer")
			r2 := waitFor(t, next, "command 2")
			require.Error(t, r2.err, "command 2 was never written: it fails")
			assert.Contains(t, r2.err.Error(), "disconnected")

			other := make(chan result, 1)
			require.NoError(t, e.cs.Reset("other", func(r *core.ResetConfirmation, err error) {
				if err != nil {
					other <- result{err: err}
					return
				}
				other <- result{status: string(r.Status)}
			}, core.ResetTypeSoft))
			e.deliver("other", `[3,"`+e.written("other", 1)+`",{"status":"Accepted"}]`)
			assert.Equal(t, "Accepted", waitFor(t, other, "unrelated client").status)
		})
	}
}

// TestDispatcher_TimeoutRacingAnswersNeverMismatch (R99(2)): answers racing
// the timeout of the same request, with a request of another type queued
// behind it. A mismatched callback would panic inside the library (an
// unchecked type assertion) and end the test binary.
func TestDispatcher_TimeoutRacingAnswersNeverMismatch(t *testing.T) {
	e := newCSEnv(t, time.Millisecond, "c")
	e.ws.mu.Lock()
	var n atomic.Int64
	e.ws.answer = func(id, msgID string) {
		// Answers land just before, at or just after the 1 ms timeout.
		time.Sleep(time.Duration(n.Add(1)%5) * 250 * time.Microsecond)
		e.deliver(id, `[3,"`+msgID+`",{"status":"Accepted"}]`)
	}
	e.ws.mu.Unlock()
	var wg sync.WaitGroup
	for range 1500 {
		wg.Add(2)
		require.NoError(t, e.cs.Reset("c", func(*core.ResetConfirmation, error) { wg.Done() }, core.ResetTypeSoft))
		require.NoError(t, e.cs.RemoteStartTransaction("c", func(*core.RemoteStartTransactionConfirmation, error) { wg.Done() }, tagA))
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("callbacks missing")
	}
}
