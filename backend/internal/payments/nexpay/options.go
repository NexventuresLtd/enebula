package nexpay

import (
	"context"
	"time"

	"github.com/rs/zerolog"
)

// Option adjusts a Client (tests inject the wait and the jitter source).
type Option func(*Client)

// WithSleep replaces the wait between attempts. It must return early with an
// error when ctx is done.
func WithSleep(sleep func(ctx context.Context, d time.Duration) error) Option {
	return func(c *Client) {
		if sleep != nil {
			c.sleep = sleep
		}
	}
}

// WithRand replaces the jitter source; it must return a value in [0, 1).
func WithRand(rnd func() float64) Option {
	return func(c *Client) {
		if rnd != nil {
			c.rand = rnd
		}
	}
}

// WithLogger logs failed calls (method, status, code, request id only; never
// headers, bodies, phone numbers, signatures or keys). The default logs nothing.
func WithLogger(l zerolog.Logger) Option { return func(c *Client) { c.log = l } }

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
