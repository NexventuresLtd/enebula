package ocpp

import (
	"crypto/tls"
	"net"
	"net/http"
	"sync"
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
// records what it writes for the others.
type failingWS struct {
	ocppws.WsServer
	fail    map[string]bool
	mu      sync.Mutex
	written map[string][]string // client -> message ids
	onMsg   func(ocppws.Channel, []byte) error
	newC    func(ocppws.Channel)
	stop    chan struct{}
}

func (w *failingWS) AddSupportedSubprotocol(string)                         {}
func (w *failingWS) SetCheckClientHandler(func(string, *http.Request) bool) {}
func (w *failingWS) SetNewClientHandler(h func(ocppws.Channel))             { w.newC = h }
func (w *failingWS) SetDisconnectedClientHandler(func(ocppws.Channel))      {}
func (w *failingWS) SetMessageHandler(h func(ocppws.Channel, []byte) error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.onMsg = h
}
func (w *failingWS) Start(int, string) { <-w.stop }
func (w *failingWS) Stop()             { close(w.stop) }
func (w *failingWS) Write(id string, data []byte) error {
	if w.fail[id] {
		return errNotWritable
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.written[id] = append(w.written[id], parseFrame(data).id)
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

// TestDispatcher_FailedWriteThroughCentralSystem (R98): a command whose
// write fails must not deadlock ocpp-go's CallbackQueue (TryQueue holds its
// mutex while calling SendRequest); an unrelated charger keeps sending and
// receiving answers.
func TestDispatcher_FailedWriteThroughCentralSystem(t *testing.T) {
	ws := &failingWS{fail: map[string]bool{"c": true}, written: map[string][]string{}, stop: make(chan struct{})}
	d := newDispatcher()
	d.SetTimeout(time.Second)
	sv := ocppj.NewServer(ws, d, ocppj.NewServerState(&sync.RWMutex{}), core.Profile)
	cs := ocpp16.NewCentralSystem(sv, ws)
	cs.SetChargePointDisconnectedHandler(func(ocpp16.ChargePointConnection) {})
	go cs.Start(0, "")
	defer cs.Stop()
	require.Eventually(t, func() bool { ws.mu.Lock(); defer ws.mu.Unlock(); return ws.onMsg != nil },
		time.Second, time.Millisecond)
	ws.newC(fakeChannel("c"))
	ws.newC(fakeChannel("other"))

	within := func(what string, f func()) {
		t.Helper()
		done := make(chan struct{})
		go func() { defer close(done); f() }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatalf("DEADLOCK: %s never returned", what)
		}
	}

	failed := make(chan error, 1)
	within("Reset for the failing client", func() {
		err := cs.Reset("c", func(_ *core.ResetConfirmation, err error) { failed <- err }, core.ResetTypeSoft)
		if err != nil {
			failed <- err
		}
	})
	select {
	case err := <-failed:
		require.Error(t, err)
		assert.True(t, isNotWritable(err) || err.Error() != "", "%v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("the failed command was never reported")
	}

	// The unrelated client: its command goes out and its answer is delivered.
	answered := make(chan string, 1)
	var sendErr error
	within("Reset for an unrelated client", func() {
		sendErr = cs.Reset("other", func(r *core.ResetConfirmation, err error) {
			if err != nil {
				answered <- err.Error()
				return
			}
			answered <- string(r.Status)
		}, core.ResetTypeSoft)
	})
	require.NoError(t, sendErr)
	var msgID string
	require.Eventually(t, func() bool { msgID = ws.lastID("other"); return msgID != "" }, 3*time.Second, time.Millisecond)
	ws.mu.Lock()
	onMsg := ws.onMsg
	ws.mu.Unlock()
	within("an answer from the unrelated client", func() {
		_ = onMsg(fakeChannel("other"), []byte(`[3,"`+msgID+`",{"status":"Accepted"}]`))
	})
	select {
	case s := <-answered:
		assert.Equal(t, "Accepted", s)
	case <-time.After(3 * time.Second):
		t.Fatal("the unrelated client's answer was never delivered")
	}
}
