package retention

import (
	"context"
	"fmt"
	"time"

	"github.com/rs/zerolog"
)

// Purger is what the Worker runs (the Service).
type Purger interface {
	Purge(ctx context.Context) Result
}

// Worker runs a pass at start and then every interval until its context ends.
type Worker struct {
	p         Purger
	every     time.Duration
	log       zerolog.Logger
	newTicker func(time.Duration) (<-chan time.Time, func())
}

// WorkerOption adjusts a Worker.
type WorkerOption func(*Worker)

// WithTicker replaces the ticker (tests drive the ticks by hand).
func WithTicker(fn func(time.Duration) (<-chan time.Time, func())) WorkerOption {
	return func(w *Worker) { w.newTicker = fn }
}

// NewWorker builds a worker running p every interval (config RETENTION_INTERVAL).
func NewWorker(p Purger, every time.Duration, log zerolog.Logger, opts ...WorkerOption) *Worker {
	w := &Worker{p: p, every: every, log: log, newTicker: func(d time.Duration) (<-chan time.Time, func()) {
		t := time.NewTicker(d)
		return t.C, t.Stop
	}}
	for _, o := range opts {
		o(w)
	}
	return w
}

// Run blocks until ctx is done.
func (w *Worker) Run(ctx context.Context) {
	ticks, stop := w.newTicker(w.every)
	defer stop()
	for {
		w.once(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
	}
}

func (w *Worker) once(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			w.log.Error().Str("panic_type", fmt.Sprintf("%T", r)).Msg("retention pass panicked; continuing at the next tick")
		}
	}()
	w.p.Purge(ctx)
}
