package payments

import (
	"context"
	"fmt"
	"time"

	"github.com/rs/zerolog"
)

// Reconciler is what the Worker runs (the Service).
type Reconciler interface {
	Reconcile(ctx context.Context) (int, error)
}

// Worker runs the reconciler at start and then every interval until its
// context ends.
type Worker struct {
	r         Reconciler
	every     time.Duration
	log       zerolog.Logger
	newTicker func(time.Duration) (<-chan time.Time, func())
}

// WorkerOption adjusts a Worker.
type WorkerOption func(*Worker)

// WithTicker replaces the ticker (tests drive the ticks by hand). It returns
// the tick channel and a stop function.
func WithTicker(fn func(time.Duration) (<-chan time.Time, func())) WorkerOption {
	return func(w *Worker) { w.newTicker = fn }
}

// NewWorker builds a worker running r every interval (config RECONCILE_INTERVAL).
func NewWorker(r Reconciler, every time.Duration, log zerolog.Logger, opts ...WorkerOption) *Worker {
	w := &Worker{r: r, every: every, log: log, newTicker: func(d time.Duration) (<-chan time.Time, func()) {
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

// once runs one reconcile. A panic inside it is recovered and logged
// without its value or stack (they may carry payment data); the loop goes on.
func (w *Worker) once(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			w.log.Error().Str("panic_type", fmt.Sprintf("%T", r)).Msg("payments reconcile panicked; continuing at the next tick")
		}
	}()
	n, err := w.r.Reconcile(ctx)
	if err != nil {
		w.log.Warn().Int("checked", n).Str("error_code", errCode(err)).Msg("payments reconcile finished with errors")
		return
	}
	if n > 0 {
		w.log.Info().Int("checked", n).Msg("payments reconciled")
	}
}
