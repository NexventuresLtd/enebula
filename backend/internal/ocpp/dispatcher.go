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
// answered or timed out); the pending request is recorded in the
// ServerState (the library parses answers against it); a timeout calls the
// OnRequestCanceled handler with GenericError "Request timed out";
// DeleteClient drops the queue and pending state without calling the handler
// (the library's disconnect hook fails those callbacks, in order).
// Differences: no pump goroutine of its own; one mutex, never held while
// writing or calling back; per-request timers; Stop is immediate and cancels
// nothing (like the library's); and a failed write never cancels (R99, below).
//
// Calling contexts (ocpp-go v0.19.0; RE-VERIFY ON EVERY ocpp-go UPGRADE):
//
//   - SendRequest: from ocppj.Server.SendRequest, from ocpp1.6
//     centralSystem.SendRequestAsync, INSIDE callbackqueue.TryQueue, which
//     holds the CallbackQueue mutex shared by ALL clients. It must never
//     write, cancel or call back on that goroutine (a cancel's Dequeue would
//     take the same non-reentrant mutex: R98). It only queues and starts a
//     goroutine (safeNext).
//   - CompleteRequest: from ocppj.Server.ocppMessageHandler on the charger's
//     read loop, BEFORE the library's response handler Dequeues the answered
//     request's callback. It may write the next request; it never cancels.
//   - next: on safeNext goroutines, CompleteRequest (read loop) and expire
//     (timer), never with d.mu held while writing. A write failure NEVER
//     cancels (R99): ocpp1.6 cancels by Dequeuing the client's HEAD callback,
//     and between CompleteRequest(A1) and the library's Dequeue of A1 the
//     head is still A1's callback, so a cancel there would hand A1's
//     callback the error and A1's answer to the next command (a mismatched
//     type panics inside the library and ends the process). A failed write
//     means the connection is closed or closing: the client is marked
//     failed (nothing more is written), its connection is closed
//     (writeFailed), and teardown's DeleteClient plus the library's
//     disconnect hook fail ALL its callbacks in FIFO order.
//   - expire: the request's timer goroutine. The only cancel left. It runs
//     under the client's guard (the gateway's per-connection response lock,
//     held by the read loop while it hands an answer to the library: parse,
//     CompleteRequest, Dequeue), so it never interleaves with an answer.
//     Why the head callback is then the timed-out request's: callbacks are
//     appended in TryQueue in the same order SendRequest queues requests
//     (TryQueue holds its mutex across both); a request leaves only as the
//     queue head (one outstanding at a time); every earlier request's
//     callback was already Dequeued (answer, timeout, all under the guard)
//     before the next was written; and finish matches the request id, so a
//     timer of an answered request does nothing. A late answer to a timed-out
//     request is discarded by the library (its pending state is gone).
//   - CreateClient/DeleteClient: from ocppj.Server.onClientConnected/
//     onClientDisconnected on the gateway's connection/teardown goroutines
//     (teardown runs after the read loop ended: no answer is in flight); no
//     library lock held; they never write or call back.
//   - Start/Stop/Set*: setup and shutdown; they never call back.
//   - The ServerState has its own lock; it is only ever taken after d.mu,
//     and the library never holds it while calling the dispatcher.
//   - safeNext and expire recover a panic: logged, treated as a failed
//     connection.
type dispatcher struct {
	mu       sync.Mutex
	running  bool
	timeout  time.Duration
	network  ocppws.WsServer
	state    ocppj.ServerState
	onCancel ocppj.CanceledRequestHandler
	clients  map[string]*clientQueue

	writeFailed func(id string)
	guard       func(id string, fn func())
	log         func(msg string)
}

type clientQueue struct {
	queue    []ocppj.RequestBundle
	inflight *ocppj.RequestBundle
	timer    *time.Timer
	// failed: a write failed. The connection is closing; nothing more is
	// written, and the outstanding request stays until the disconnect hook
	// fails every callback of the client, in order.
	failed bool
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

// SetConnectionHooks wires the gateway: writeFailed closes the client's
// connection (R99); guard runs fn while the client's read loop is not
// handing an answer to the library.
func (d *dispatcher) SetConnectionHooks(writeFailed func(id string), guard func(id string, fn func())) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.writeFailed, d.guard = writeFailed, guard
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
	go d.safeNext(id)
	return nil
}

// safeNext is next on its own goroutine: a panic is logged and treated as a
// failed connection (R99).
func (d *dispatcher) safeNext(id string) {
	defer d.recoverAs(id)
	d.next(id)
}

func (d *dispatcher) recoverAs(id string) {
	if r := recover(); r != nil {
		d.mu.Lock()
		log := d.log
		d.mu.Unlock()
		if log != nil {
			log(fmt.Sprintf("ocpp: panic in the command dispatcher (%T); closing the connection", r))
		}
		d.failClient(id)
	}
}

// failClient marks the client failed and has its connection closed; the
// library's disconnect hook then fails its callbacks in FIFO order.
func (d *dispatcher) failClient(id string) {
	d.mu.Lock()
	if q := d.clients[id]; q != nil {
		q.failed = true
		if q.timer != nil {
			q.timer.Stop()
			q.timer = nil
		}
	}
	cb := d.writeFailed
	d.mu.Unlock()
	if cb != nil {
		cb(id)
	}
}

// next writes the client's next request if none is outstanding. It runs on
// the dispatcher's own goroutines, a timer or a read loop: never while a
// library lock is held by its caller.
func (d *dispatcher) next(id string) {
	for {
		d.mu.Lock()
		q := d.clients[id]
		if !d.running || q == nil || q.failed || q.inflight != nil || len(q.queue) == 0 {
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
			// Never cancel here (R99): a cancel Dequeues the HEAD callback of
			// the client, which may still belong to an answered request whose
			// response handler has not run yet. A write failure means the
			// connection is closed or closing: the request stays outstanding
			// (it can never be answered: its pending state is dropped) and the
			// connection is closed; teardown fails every callback in order.
			d.mu.Lock()
			d.state.DeletePendingRequest(id, b.Call.UniqueId)
			d.mu.Unlock()
			d.failClient(id)
			return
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
	if q == nil || q.failed || q.inflight == nil || q.inflight.Call.UniqueId != reqID {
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

// CompleteRequest: an answer arrived (called from the charger's read loop,
// before the library's response handler Dequeues the answered callback).
// It may write the next request, never cancel.
func (d *dispatcher) CompleteRequest(id, reqID string) {
	if d.finish(id, reqID) {
		d.next(id)
	}
}

// expire runs on the request's timer. Under the client's guard, so it never
// runs while the read loop is between parsing an answer and the library's
// Dequeue of its callback (see the calling contexts above).
func (d *dispatcher) expire(id, reqID string) {
	defer d.recoverAs(id)
	d.mu.Lock()
	guard := d.guard
	d.mu.Unlock()
	if guard == nil {
		d.expireNow(id, reqID)
		return
	}
	guard(id, func() { d.expireNow(id, reqID) })
}

func (d *dispatcher) expireNow(id, reqID string) {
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
