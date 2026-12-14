package ocpp

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lorenzodonini/ocpp-go/ocpp"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/core"
	"github.com/lorenzodonini/ocpp-go/ocppj"
	ocppws "github.com/lorenzodonini/ocpp-go/ws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDispatcher_FIFOAndOneOutstanding: requests to one charger go out one
// at a time, in order.
func TestDispatcher_FIFOAndOneOutstanding(t *testing.T) {
	d := newDispatcher()
	net := &recordingNet{}
	d.SetNetworkServer(net)
	d.SetTimeout(time.Second)
	d.Start()
	defer d.Stop()
	d.CreateClient("c")
	for i := range 3 {
		require.NoError(t, d.SendRequest("c", bundle(t, i)))
	}
	waitIDs := func(want ...string) {
		t.Helper()
		require.Eventually(t, func() bool { return len(net.ids()) == len(want) }, time.Second, time.Millisecond)
		time.Sleep(20 * time.Millisecond) // nothing more goes out
		assert.Equal(t, want, net.ids())
	}
	waitIDs("m0")                // one outstanding request
	d.CompleteRequest("c", "m1") // not the outstanding one: ignored
	waitIDs("m0")
	d.CompleteRequest("c", "m0")
	waitIDs("m0", "m1")
	d.CompleteRequest("c", "m1")
	waitIDs("m0", "m1", "m2")
	d.DeleteClient("c")
	require.Error(t, d.SendRequest("c", bundle(t, 9)), "no client after DeleteClient")
}

func TestDispatcher_TimeoutCancelsAndMovesOn(t *testing.T) {
	d := newDispatcher()
	net := &recordingNet{}
	d.SetNetworkServer(net)
	d.SetTimeout(30 * time.Millisecond)
	canceled := make(chan string, 4)
	d.SetOnRequestCanceled(func(_ string, id string, _ ocpp.Request, err *ocpp.Error) {
		canceled <- id + ":" + string(err.Code) + ":" + err.Description
	})
	d.Start()
	d.CreateClient("c")
	require.NoError(t, d.SendRequest("c", bundle(t, 0)))
	require.NoError(t, d.SendRequest("c", bundle(t, 1)))
	assert.Equal(t, "m0:GenericError:Request timed out", <-canceled)
	require.Eventually(t, func() bool { return len(net.ids()) == 2 }, time.Second, 5*time.Millisecond)
	assert.Equal(t, "m1:GenericError:Request timed out", <-canceled)

	// A failed write never cancels (R99): the connection is failed and
	// nothing more is written to it.
	failed := make(chan string, 2)
	d.SetConnectionHooks(func(id string) { failed <- id }, nil)
	net.fail.Store(true)
	require.NoError(t, d.SendRequest("c", bundle(t, 2)))
	assert.Equal(t, "c", <-failed)
	net.fail.Store(false)
	require.NoError(t, d.SendRequest("c", bundle(t, 3)))
	time.Sleep(50 * time.Millisecond)
	assert.Len(t, net.ids(), 2, "nothing more is written to a failed client")
	select {
	case got := <-canceled:
		t.Fatalf("a failed write cancelled %s", got)
	default:
	}
	d.DeleteClient("c")
	d.Stop()
	assert.False(t, d.IsRunning())
	require.Error(t, d.SendRequest("c", bundle(t, 4)))
}

// recordingNet is a ws.WsServer whose Write records message ids.
type recordingNet struct {
	ocppws.WsServer
	mu   sync.Mutex
	sent []string
	fail atomic.Bool
}

func (n *recordingNet) Write(_ string, data []byte) error {
	if n.fail.Load() {
		return errNotWritable
	}
	f := parseFrame(data)
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sent = append(n.sent, f.id)
	return nil
}

func (n *recordingNet) ids() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.sent...)
}

func bundle(t *testing.T, i int) ocppj.RequestBundle {
	t.Helper()
	call := &ocppj.Call{MessageTypeId: ocppj.CALL, UniqueId: fmt.Sprintf("m%d", i), Action: "Reset",
		Payload: core.NewResetRequest(core.ResetTypeSoft)}
	data, err := call.MarshalJSON()
	require.NoError(t, err)
	return ocppj.RequestBundle{Call: call, Data: data}
}
