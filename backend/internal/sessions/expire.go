package sessions

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog"
)

// expireBatch bounds one ExpireStalledStarts pass.
const expireBatch = 500

// ExpireStalledStarts fails every session that was authorized more than
// StartTimeout ago (injected clock) and is still authorized,
// start_requested or starting: no StartTransaction came in time. Each is
// moved to failed (stop_reason start_timeout) with its id_tag expired and
// its hold released, in its own transaction guarded by the state it was
// read in, so a StartTransaction committing at the same moment wins or
// loses cleanly. authorized is included so a session whose RemoteStart was
// never sent (a crash between the two) cannot keep its hold. StartTimeout <
// AuthLifetime, so the id_tag is valid for the whole window. It returns how
// many sessions it failed.
func (s *Service) ExpireStalledStarts(ctx context.Context) (int, error) {
	cutoff := s.clock.Now().Add(-s.cfg.StartTimeout)
	rows, err := s.pool.Query(ctx, `SELECT id, state FROM charging_sessions
		WHERE state IN ('authorized', 'start_requested', 'starting') AND created_at < $1
		ORDER BY created_at LIMIT $2`, cutoff, expireBatch)
	if err != nil {
		return 0, fmt.Errorf("sessions: finding stalled starts: %w", err)
	}
	type stalled struct {
		id    uuid.UUID
		state State
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (stalled, error) {
		var x stalled
		err := r.Scan(&x.id, &x.state)
		return x, err
	})
	if err != nil {
		return 0, fmt.Errorf("sessions: finding stalled starts: %w", err)
	}
	n := 0
	for _, x := range list {
		moved, err := s.fail(ctx, x.id, x.state, failStartTimeout)
		if err != nil {
			return n, err
		}
		if moved {
			n++
		}
	}
	return n, nil
}

// Worker runs ExpireStalledStarts on a fixed cadence. Task 15's watchdog
// takes it over.
type Worker struct {
	svc   *Service
	every time.Duration
	log   zerolog.Logger
}

// NewWorker builds a worker; logger may be nil.
func NewWorker(svc *Service, every time.Duration, logger *zerolog.Logger) *Worker {
	w := &Worker{svc: svc, every: every, log: zerolog.Nop()}
	if logger != nil {
		w.log = *logger
	}
	return w
}

// Tick runs one pass.
func (w *Worker) Tick(ctx context.Context) (int, error) { return w.svc.ExpireStalledStarts(ctx) }

// Run ticks until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	t := time.NewTicker(w.every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n, err := w.Tick(ctx); err != nil {
				if ctx.Err() == nil {
					w.log.Error().Err(err).Msg("sessions: expiring stalled starts")
				}
			} else if n > 0 {
				w.log.Info().Int("failed", n).Msg("sessions: failed sessions that never started")
			}
		}
	}
}
