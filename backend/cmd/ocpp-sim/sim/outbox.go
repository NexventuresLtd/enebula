package sim

import (
	"context"
	"sync"

	"github.com/lorenzodonini/ocpp-go/ocpp"
)

// msgKind separates messages by retry policy and by what they belong to.
type msgKind int

const (
	kindStatus msgKind = iota // StatusNotification: sent once, dropped if the CSMS errors
	kindStart                 // StartTransaction
	kindMeter                 // MeterValues
	kindStop                  // StopTransaction
)

// transactional reports whether the message belongs to a transaction. OCPP 1.6
// says a charge point retries these when the CSMS answers with an error.
func (k msgKind) transactional() bool { return k != kindStatus }

// message is one outgoing request waiting to be delivered. Its content
// (timestamps, readings) is fixed when it is queued, so a message sent after a
// reconnection still carries the time it happened.
type message struct {
	seq       uint64
	kind      msgKind
	action    string
	connector int
	// local numbers the simulated transaction the message belongs to (0: none).
	// The CSMS's transaction id is only known once StartTransaction was
	// confirmed; build is called with it at send time.
	local int
	build func(txID int, known bool) ocpp.Request
	// queued is true when the message was produced while the charger was offline.
	queued   bool
	attempts int
}

// maxQueued bounds the outbox during a very long outage: beyond it the oldest
// MeterValues are discarded (the register in StopTransaction is what counts).
const maxQueued = 5000

// outbox is the ordered queue of messages not yet confirmed by the CSMS. A
// message leaves it only when its confirmation arrived, so after a connection
// loss the next connection starts with the first unconfirmed message: this is
// the OCPP offline behaviour (nothing lost, nothing reordered, original
// timestamps).
type outbox struct {
	mu    sync.Mutex
	q     []*message
	seq   uint64
	txIDs map[int]int // local transaction -> CSMS transaction id
	// wake and empty are 1-buffered signals: something was queued / the queue
	// became empty.
	wake  chan struct{}
	empty chan struct{}
	// shed counts MeterValues discarded because the queue was full.
	shed int
}

func newOutbox() *outbox {
	return &outbox{txIDs: map[int]int{}, wake: make(chan struct{}, 1), empty: make(chan struct{}, 1)}
}

func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// push appends m and returns the number of MeterValues discarded to make room.
func (o *outbox) push(m *message) (shed int) {
	o.mu.Lock()
	o.seq++
	m.seq = o.seq
	o.q = append(o.q, m)
	for len(o.q) > maxQueued {
		i := o.oldestMeter()
		if i < 0 {
			break
		}
		o.q = append(o.q[:i], o.q[i+1:]...)
		o.shed++
		shed++
	}
	o.mu.Unlock()
	signal(o.wake)
	return shed
}

func (o *outbox) oldestMeter() int {
	for i, m := range o.q {
		if m.kind == kindMeter {
			return i
		}
	}
	return -1
}

// head returns the first message without removing it.
func (o *outbox) head() *message {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.q) == 0 {
		return nil
	}
	return o.q[0]
}

// pop removes the message with sequence seq (the head, normally).
func (o *outbox) pop(seq uint64) {
	o.mu.Lock()
	for i, m := range o.q {
		if m.seq == seq {
			o.q = append(o.q[:i], o.q[i+1:]...)
			break
		}
	}
	empty := len(o.q) == 0
	o.mu.Unlock()
	if empty {
		signal(o.empty)
	}
}

func (o *outbox) len() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.q)
}

// setTx records the CSMS transaction id of local transaction n.
func (o *outbox) setTx(local, id int) {
	o.mu.Lock()
	o.txIDs[local] = id
	o.mu.Unlock()
}

func (o *outbox) tx(local int) (int, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	id, ok := o.txIDs[local]
	return id, ok
}

// dropTx removes every queued message of local transaction n (its
// StartTransaction was given up on, so the CSMS never knew it).
func (o *outbox) dropTx(local int) {
	o.mu.Lock()
	kept := o.q[:0]
	for _, m := range o.q {
		if m.local != local {
			kept = append(kept, m)
		}
	}
	o.q = kept
	empty := len(o.q) == 0
	o.mu.Unlock()
	if empty {
		signal(o.empty)
	}
}

// next blocks until there is a message at the head, or ctx or lost ends.
func (o *outbox) next(ctx context.Context, lost <-chan struct{}) (*message, bool) {
	for {
		if m := o.head(); m != nil {
			return m, true
		}
		select {
		case <-o.wake:
		case <-lost:
			return nil, false
		case <-ctx.Done():
			return nil, false
		}
	}
}
