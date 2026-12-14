package ocpp

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/lorenzodonini/ocpp-go/ocpp"
	"github.com/lorenzodonini/ocpp-go/ocppj"
	ocppws "github.com/lorenzodonini/ocpp-go/ws"
)

// dispatcher is the gateway's ocppj.ServerDispatcher (R93). It replaces
// ocpp-go's DefaultServerDispatcher, whose single pump goroutine can block
// for good on its own capacity-1 channel (a command timeout or a failed write
// racing any charger's answer), after which no charger gets commands, answers
// block read loops and disconnects never finish.
//
// Same contract as the library's: per client a FIFO queue with at most one
// request outstanding (the next is written only after the previous one was
// answered, timed out or failed to write); the pending request is recorded in
// the ServerState (the library parses answers against it); a timeout or a
// failed write calls the OnRequestCanceled handler with a GenericError
// ("Request timed out") or InternalError; DeleteClient drops the queue and
// pending state without calling the handler (the library's disconnect hook
// fails those callbacks). Differences: no pump goroutine of its own; one
// mutex, never held while writing or calling back; per-request timers; Stop
// is immediate and cancels nothing (like the library's).
//
// Calling contexts (ocpp-go v0.19.0; RE-VERIFY ON EVERY ocpp-go UPGRADE):
//
//   - SendRequest: from ocppj.Server.SendRequest, from
//     ocpp1.6 centralSystem.SendRequestAsync, INSIDE callbackqueue.TryQueue,
//     which holds the CallbackQueue mutex shared by ALL clients. So it must
//     never write, cancel or call back into the library synchronously: the
//     cancel path (OnRequestCanceled -> handleCanceledRequest -> Dequeue)
//     would take that same non-reentrant mutex and freeze every charger (R98).
//     It only queues and starts a goroutine (next) to dispatch.
//   - CompleteRequest: from ocppj.Server.ocppMessageHandler on the
//     charger's read loop, before the library's response handler (which
//     Dequeues); no library lock held. It may write and cancel.
//   - expire: our timer goroutine; no lock held. It writes and cancels.
//   - next: our goroutines above only; writes via the ws server's Write
//     (never blocks for long) and cancels with d.mu released.
//   - CreateClient/DeleteClient: from ocppj.Server.onClientConnected/
//     onClientDisconnected on the gateway's connection/teardown goroutines;
//     no library lock held; they never write or call back.
//   - Start/Stop/Set*: setup and shutdown, from ocppj.Server.Start/Stop and
//     NewServer; they never call back.
//   - The ServerState has its own lock; it is only ever taken after d.mu,
//     and the library never holds it while calling the dispatcher.
type dispatcher struct {
	mu       sync.Mutex
	running  bool
	timeout  time.Duration
	network  ocppws.WsServer
	state    ocppj.ServerState
	onCancel ocppj.CanceledRequestHandler
	clients  map[string]*clientQueue
}

type clientQueue struct {
	queue    []ocppj.RequestBundle
	inflight *ocppj.RequestBundle
	timer    *time.Timer
}

var _ ocppj.ServerDispatcher = (*dispatcher)(nil)

func newDispatcher() *dispatcher {
	return &dispatcher{clients: map[string]*clientQueue{}, state: ocppj.NewServerState(&sync.RWMutex{})}
}

func (d *dispatcher) Start() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.running = true
	d.clients = map[string]*clientQueue{}
}

func (d *dispatcher) IsRunning() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.running
}

func (d *dispatcher) SetTimeout(t time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.timeout = t
}

func (d *dispatcher) SetNetworkServer(s ocppws.WsServer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.network = s
}

func (d *dispatcher) SetOnRequestCanceled(cb ocppj.CanceledRequestHandler) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.onCancel = cb
}

func (d *dispatcher) SetPendingRequestState(s ocppj.ServerState) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.state = s
}

// Stop drops every queue, timer and pending request.
func (d *dispatcher) Stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.running = false
	for _, q := range d.clients {
		if q.timer != nil {
			q.timer.Stop()
		}
	}
	d.clients = map[string]*clientQueue{}
	if d.state != nil {
		d.state.ClearAllPendingRequests()
	}
}

func (d *dispatcher) CreateClient(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.running && d.clients[id] == nil {
		d.clients[id] = &clientQueue{}
	}
}

// DeleteClient never blocks: it only forgets the client.
func (d *dispatcher) DeleteClient(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if q := d.clients[id]; q != nil && q.timer != nil {
		q.timer.Stop()
	}
	delete(d.clients, id)
	if d.state != nil {
		d.state.ClearClientPendingRequest(id)
	}
}

func (d *dispatcher) SendRequest(id string, req ocppj.RequestBundle) error {
	d.mu.Lock()
	if d.network == nil {
		d.mu.Unlock()
		return errors.New("ocpp: dispatcher has no network server")
	}
	q := d.clients[id]
	if !d.running || q == nil {
		d.mu.Unlock()
		return fmt.Errorf("ocpp: cannot send request %s, no client %s", req.Call.UniqueId, id)
	}
	q.queue = append(q.queue, req)
	d.mu.Unlock()
	// Never on this goroutine: the caller holds the library's CallbackQueue
	// mutex (see the calling contexts above).
	go d.next(id)
	return nil
}

// next writes the client's next request if none is outstanding. It runs on
// the dispatcher's own goroutines, a timer or a read loop: never while a
// library lock is held by its caller.
func (d *dispatcher) next(id string) {
	for {
		d.mu.Lock()
		q := d.clients[id]
		if !d.running || q == nil || q.inflight != nil || len(q.queue) == 0 {
			d.mu.Unlock()
			return
		}
		b := q.queue[0]
		q.queue = q.queue[1:]
		q.inflight = &b
		d.state.AddPendingRequest(id, b.Call.UniqueId, b.Call.Payload)
		network := d.network
		d.mu.Unlock()

		if err := network.Write(id, b.Data); err != nil {
			if d.finish(id, b.Call.UniqueId) {
				d.cancel(id, b, ocpp.NewError(ocppj.InternalError, err.Error(), b.Call.UniqueId))
			}
			continue
		}
		d.mu.Lock()
		if q2 := d.clients[id]; q2 == q && q.inflight != nil && q.inflight.Call.UniqueId == b.Call.UniqueId && d.timeout > 0 {
			reqID := b.Call.UniqueId
			q.timer = time.AfterFunc(d.timeout, func() { d.expire(id, reqID) })
		}
		d.mu.Unlock()
		return
	}
}

// finish clears the outstanding request if it is reqID.
func (d *dispatcher) finish(id, reqID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	q := d.clients[id]
	if q == nil || q.inflight == nil || q.inflight.Call.UniqueId != reqID {
		return false
	}
	if q.timer != nil {
		q.timer.Stop()
		q.timer = nil
	}
	q.inflight = nil
	d.state.DeletePendingRequest(id, reqID)
	return true
}

func (d *dispatcher) cancel(id string, b ocppj.RequestBundle, err *ocpp.Error) {
	d.mu.Lock()
	cb := d.onCancel
	d.mu.Unlock()
	if cb != nil {
		cb(id, b.Call.UniqueId, b.Call.Payload, err)
	}
}

// CompleteRequest: an answer arrived (called from the charger's read loop).
func (d *dispatcher) CompleteRequest(id, reqID string) {
	if d.finish(id, reqID) {
		d.next(id)
	}
}

func (d *dispatcher) expire(id, reqID string) {
	d.mu.Lock()
	q := d.clients[id]
	var b ocppj.RequestBundle
	if q != nil && q.inflight != nil && q.inflight.Call.UniqueId == reqID {
		b = *q.inflight
	}
	d.mu.Unlock()
	if b.Call == nil || !d.finish(id, reqID) {
		return
	}
	d.cancel(id, b, ocpp.NewError(ocppj.GenericError, "Request timed out", reqID))
	d.next(id)
}
