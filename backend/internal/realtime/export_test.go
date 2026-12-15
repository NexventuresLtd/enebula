package realtime

import (
	"time"

	"github.com/google/uuid"
)

// SetTickerFactory replaces the per-connection ping and re-check tickers.
func SetTickerFactory(h *Hub, f func(d time.Duration) (<-chan time.Time, func())) { h.newTicker = f }

// SetBeforeWrite runs fn in a connection's writer before each frame.
func SetBeforeWrite(h *Hub, fn func(userID uuid.UUID)) { h.beforeWrite.Store(&fn) }

// SetAfterServe runs fn when a connection has fully ended (its slot returned).
func SetAfterServe(h *Hub, fn func(userID uuid.UUID)) { h.afterServe.Store(&fn) }

// SetAfterJob runs fn after each relay job.
func SetAfterJob(r *Relay, fn func(key string, err error)) { r.afterJob = fn }
