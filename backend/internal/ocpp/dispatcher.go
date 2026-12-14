package ocpp

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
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
//     callback was already Dequeued before the guard was released, and the
//     next request's answer or timeout needs the guard (on the answer path
//     CompleteRequest writes A2 BEFORE A1's Dequeue, but both happen inside
//     the guard, so nothing about A2 can be handled in between); and finish
//     matches the request id, so a timer of an answered request does
//     nothing. A late answer to a timed-out request is discarded by the
//     library (its pending state is gone).
//   - CreateClient/DeleteClient: from ocppj.Server.onClientConnected/
//     onClientDisconnected on the gateway's connection/teardown goroutines;
//     no library lock held; they never write or call back. LOAD-BEARING:
//     teardown (DeleteClient, then the library's disconnect hook draining
//     every callback) runs on the connection's read-loop goroutine after the
//     loop has ended, so no answer can be between parse and Dequeue while
//     the drain runs.
//   - These invariants rest on ocpp-go v0.19.0 internals: the answer and
//     cancel handlers Dequeue synchronously (only the callback itself runs on
//     a new goroutine), TryQueue appends before calling SendRequest, and the
//     disconnect hook drains in FIFO order. Re-verify them on every upgrade.
//   - Start/Stop/Set*: setup and shutdown; they never call back.
//   - The ServerState has its own lock; it is only ever taken after d.mu,
//     and the library never holds it while calling the dispatcher.
//   - safeNext, expire and CompleteRequest recover a panic: logged, treated
//     as a failed connection. Every d.mu section runs through locked (a
//     deferred unlock), so recovery never finds d.mu held.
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

// locked runs fn holding d.mu. The unlock is deferred, so a panic inside fn
// (in the ServerState, say) never leaves d.mu held for recoverAs (R104).
func (d *dispatcher) locked(fn func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	fn()
}

func (d *dispatcher) SendRequest(id string, req ocppj.RequestBundle) error {
	var err error
	d.locked(func() {
		q := d.clients[id]
		switch {
		case d.network == nil:
			err = errors.New("ocpp: dispatcher has no network server")
		case !d.running || q == nil:
			err = fmt.Errorf("ocpp: cannot send request %s, no client %s", req.Call.UniqueId, id)
		default:
			q.queue = append(q.queue, req)
		}
	})
	if err != nil {
		return err
	}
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

// recoverAs turns a panic into a failed connection. Every d.mu section is
// run through locked, so d.mu is free here whatever panicked.
func (d *dispatcher) recoverAs(id string) {
	if r := recover(); r != nil {
		var log func(string)
		d.locked(func() { log = d.log })
		if log != nil {
			log(fmt.Sprintf("ocpp: panic in the command dispatcher (%T); closing the connection", r))
		}
		d.failClient(id)
	}
}

// failClient marks the client failed and has its connection closed; the
// library's disconnect hook then fails its callbacks in FIFO order.
func (d *dispatcher) failClient(id string) {
	var cb func(string)
	d.locked(func() {
		if q := d.clients[id]; q != nil {
			q.failed = true
			if q.timer != nil {
				q.timer.Stop()
				q.timer = nil
			}
		}
		cb = d.writeFailed
	})
	if cb != nil {
		cb(id)
	}
}

// next writes the client's next request if none is outstanding. It runs on
// the dispatcher's own goroutines, a timer or a read loop: never while a
// library lock is held by its caller.
func (d *dispatcher) next(id string) {
	var (
		q       *clientQueue
		b       ocppj.RequestBundle
		network ocppws.WsServer
		ok      bool
	)
	d.locked(func() {
		q = d.clients[id]
		if !d.running || q == nil || q.failed || q.inflight != nil || len(q.queue) == 0 {
			return
		}
		b = q.queue[0]
		q.queue = q.queue[1:]
		q.inflight = &b
		network, ok = d.network, true
		d.state.AddPendingRequest(id, b.Call.UniqueId, b.Call.Payload)
	})
	if !ok {
		return
	}
	if err := network.Write(id, b.Data); err != nil {
		// Never cancel here (R99): a cancel Dequeues the HEAD callback of
		// the client, which may still belong to an answered request whose
		// response handler has not run yet. A write failure means the
		// connection is closed or closing: the request stays outstanding
		// (it can never be answered: its pending state is dropped) and the
		// connection is closed; teardown fails every callback in order.
		d.locked(func() { d.state.DeletePendingRequest(id, b.Call.UniqueId) })
		d.failClient(id)
		return
	}
	d.locked(func() {
		if q2 := d.clients[id]; q2 == q && q.inflight != nil && q.inflight.Call.UniqueId == b.Call.UniqueId && d.timeout > 0 {
			reqID := b.Call.UniqueId
			q.timer = time.AfterFunc(d.timeout, func() { d.expire(id, reqID) })
		}
	})
}

// finish clears the outstanding request if it is reqID.
func (d *dispatcher) finish(id, reqID string) (done bool) {
	d.locked(func() {
		q := d.clients[id]
		if q == nil || q.failed || q.inflight == nil || q.inflight.Call.UniqueId != reqID {
			return
		}
		if q.timer != nil {
			q.timer.Stop()
			q.timer = nil
		}
		q.inflight = nil
		done = true
		d.state.DeletePendingRequest(id, reqID)
	})
	return done
}

func (d *dispatcher) cancel(id string, b ocppj.RequestBundle, err *ocpp.Error) {
	var cb ocppj.CanceledRequestHandler
	d.locked(func() { cb = d.onCancel })
	if cb != nil {
		cb(id, b.Call.UniqueId, b.Call.Payload, err)
	}
}

// testHookComplete, when set, runs at the start of CompleteRequest: after
// the library parsed the answer, before the dispatcher completes it (the
// window the guard protects). Tests only.
var testHookComplete atomic.Pointer[func(id, reqID string)]

// CompleteRequest: an answer arrived (called from the charger's read loop,
// before the library's response handler Dequeues the answered callback).
// It may write the next request, never cancel.
func (d *dispatcher) CompleteRequest(id, reqID string) {
	defer d.recoverAs(id)
	if hook := testHookComplete.Load(); hook != nil {
		(*hook)(id, reqID)
	}
	if d.finish(id, reqID) {
		d.next(id)
	}
}

// expire runs on the request's timer. Under the client's guard, so it never
// runs while the read loop is between parsing an answer and the library's
// Dequeue of its callback (see the calling contexts above).
func (d *dispatcher) expire(id, reqID string) {
	defer d.recoverAs(id)
	var guard func(string, func())
	d.locked(func() { guard = d.guard })
	if guard == nil {
		d.expireNow(id, reqID)
		return
	}
	guard(id, func() { d.expireNow(id, reqID) })
}

func (d *dispatcher) expireNow(id, reqID string) {
	var b ocppj.RequestBundle
	d.locked(func() {
		if q := d.clients[id]; q != nil && q.inflight != nil && q.inflight.Call.UniqueId == reqID {
			b = *q.inflight
		}
	})
	if b.Call == nil || !d.finish(id, reqID) {
		return
	}
	d.cancel(id, b, ocpp.NewError(ocppj.GenericError, "Request timed out", reqID))
	d.next(id)
}
