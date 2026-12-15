package realtime

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
)

// DefaultRelayPending bounds the distinct keys waiting in a Relay.
const DefaultRelayPending = 10000

// jobTimeout bounds one relay job (its database reads).
const jobTimeout = 5 * time.Second

// Relay runs jobs that build an event from the database and publish it, off
// the producer's goroutine. Notify never blocks and never does I/O, so it is
// safe inside a gateway callback (R97). Jobs are coalesced by key: while a
// key waits, a newer job replaces the older one (the job reads the current
// state anyway). One worker runs them in arrival order, so two events of
// one key are never published out of order. When maxPending keys wait, new
// keys are dropped and counted: clients then catch up by refetching (they
// do on every reconnect, and poll while the page is open).
type Relay struct {
	log        zerolog.Logger
	maxPending int

	mu      sync.Mutex
	pending map[string]func(context.Context) error
	order   []string
	closed  bool
	wake    chan struct{}

	dropped atomic.Int64

	afterJob func(key string, err error) // tests only
}

// NewRelay builds a relay; maxPending <= 0 means DefaultRelayPending.
func NewRelay(log zerolog.Logger, maxPending int) *Relay {
	if maxPending <= 0 {
		maxPending = DefaultRelayPending
	}
	return &Relay{log: log.With().Str("component", "realtime_relay").Logger(), maxPending: maxPending,
		pending: map[string]func(context.Context) error{}, wake: make(chan struct{}, 1)}
}

// Notify queues job under key (replacing a waiting job of the same key).
func (r *Relay) Notify(key string, job func(context.Context) error) {
	r.mu.Lock()
	switch _, waiting := r.pending[key]; {
	case r.closed:
	case waiting:
		r.pending[key] = job
	case len(r.pending) >= r.maxPending:
		r.dropped.Add(1)
	default:
		r.pending[key] = job
		r.order = append(r.order, key)
	}
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Dropped counts jobs refused because the relay was full.
func (r *Relay) Dropped() int64 { return r.dropped.Load() }

// Run works until ctx ends; jobs still waiting then are dropped.
func (r *Relay) Run(ctx context.Context) {
	defer func() {
		r.mu.Lock()
		r.closed = true
		r.pending, r.order = map[string]func(context.Context) error{}, nil
		r.mu.Unlock()
	}()
	for {
		key, job, ok := r.next()
		if !ok {
			select {
			case <-ctx.Done():
				return
			case <-r.wake:
				continue
			}
		}
		if ctx.Err() != nil {
			return
		}
		err := r.run(ctx, key, job)
		if err != nil {
			r.log.Warn().Err(err).Msg("realtime: an event could not be built; clients refetch on their own")
		}
		if r.afterJob != nil {
			r.afterJob(key, err)
		}
	}
}

func (r *Relay) next() (string, func(context.Context) error, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.order) == 0 {
		return "", nil, false
	}
	key := r.order[0]
	r.order = r.order[1:]
	job := r.pending[key]
	delete(r.pending, key)
	return key, job, true
}

// run runs one job with a timeout; a panic is recovered (the relay goes on).
func (r *Relay) run(ctx context.Context, key string, job func(context.Context) error) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("realtime: job %s panicked (%T)", jobKind(key), rec)
		}
	}()
	jctx, cancel := context.WithTimeout(ctx, jobTimeout)
	defer cancel()
	return job(jctx)
}

// jobKind is the key's prefix (no ids in logs that do not need them).
func jobKind(key string) string {
	for i := range len(key) {
		if key[i] == ':' {
			return key[:i]
		}
	}
	return key
}
