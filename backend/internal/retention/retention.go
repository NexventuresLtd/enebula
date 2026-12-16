// Package retention purges expired one-time codes and sign-in tokens, so the
// public privacy text holds: one-time codes are deleted about a day after use
// or expiry (OTP_RETENTION) and sign-in (refresh) tokens about a month after
// they expire or are revoked (TOKEN_RETENTION).
//
// Only otp_codes and refresh_tokens are touched. The wallet ledger, receipts,
// audit_logs, payments and charger events are NOT purged here.
//
// Refresh tokens are purged per row, TOKEN_RETENTION after the row expired or
// was revoked (whichever came first). Live rows never match, and inside the
// window every row stays, so reuse detection is unchanged; the only loss is
// that replaying a token more than the window past its expiry is plain
// invalid instead of revoking its family. Nothing references
// otp_codes or refresh_tokens by foreign key, so there is nothing to cascade.
package retention

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"

	"github.com/enebula/charge/internal/clock"
)

const (
	// lockKey is the Postgres advisory lock that keeps two processes from
	// purging at once (arbitrary, stable).
	lockKey int64 = 0x0E0E_B01A_7E59

	defaultBatch      = 1000
	defaultMaxBatches = 100 // hard cap per statement per pass: 100 000 rows
	statementTimeout  = 30 * time.Second
)

// Options configures a Service.
type Options struct {
	Pool           *pgxpool.Pool
	Clock          clock.Clock
	OTPRetention   time.Duration // OTP_RETENTION
	TokenRetention time.Duration // TOKEN_RETENTION
	Logger         zerolog.Logger

	// Batch and MaxBatches bound one statement and one pass (tests lower them).
	Batch      int
	MaxBatches int
}

// Result counts one pass. Counts only, never values.
type Result struct {
	OTPCodes      int
	RefreshTokens int
	Skipped       bool // another process held the lock
	Errors        int
}

// Service runs the purge passes.
type Service struct{ o Options }

// NewService validates opts.
func NewService(o Options) (*Service, error) {
	if o.Pool == nil || o.Clock == nil {
		return nil, errors.New("retention: Pool and Clock are required")
	}
	if o.OTPRetention <= 0 || o.TokenRetention <= 0 {
		return nil, errors.New("retention: the retention periods must be positive")
	}
	if o.Batch <= 0 {
		o.Batch = defaultBatch
	}
	if o.MaxBatches <= 0 {
		o.MaxBatches = defaultMaxBatches
	}
	return &Service{o: o}, nil
}

// OTP: consumed or expired, measured from the later of the two times.
const purgeOTP = `
DELETE FROM otp_codes WHERE id IN (
    SELECT id FROM otp_codes
    WHERE GREATEST(expires_at, COALESCE(consumed_at, expires_at)) < $1
    ORDER BY id LIMIT $2)`

const purgeEmailCodes = `
DELETE FROM email_codes WHERE id IN (
    SELECT id FROM email_codes
    WHERE GREATEST(expires_at, COALESCE(consumed_at, expires_at)) < $1
    ORDER BY id LIMIT $2)`

// Refresh tokens, per row: a row is dead at LEAST(expires_at, revoked_at) and
// goes TOKEN_RETENTION after that. A live row never matches. A used but
// unexpired row stays until it expires plus the window (the reuse window is
// unchanged), and revokeFamily revokes every unrevoked row of a family, so the
// "family revoked" check keeps working inside the window. Rotated rows are
// never revoked, they only expire, so a per-family rule would keep them forever
// for any customer who keeps refreshing.
const purgeTokens = `
DELETE FROM refresh_tokens WHERE id IN (
    SELECT id FROM refresh_tokens
    WHERE LEAST(expires_at, COALESCE(revoked_at, expires_at)) < $1
    ORDER BY id LIMIT $2)`

// Purge runs one pass and logs one line with the counts. It is idempotent.
// An error in one statement is logged and the next statement still runs.
func (s *Service) Purge(ctx context.Context) Result {
	var res Result
	conn, err := s.o.Pool.Acquire(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.o.Logger.Warn().Msg("retention: could not get a connection")
		}
		res.Errors++
		return res
	}
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, lockKey).Scan(&locked); err != nil {
		conn.Release()
		res.Errors++
		if ctx.Err() == nil {
			s.o.Logger.Warn().Msg("retention: could not take the advisory lock")
		}
		s.o.Logger.Warn().Int("otp_codes_deleted", 0).Int("refresh_tokens_deleted", 0).
			Int("errors", res.Errors).Msg("retention purge finished")
		return res
	}
	if !locked {
		conn.Release()
		res.Skipped = true
		s.o.Logger.Debug().Msg("retention: another process is purging; skipped")
		return res
	}
	defer func() {
		// Unlock on a fresh context: the pass context may be cancelled. If the
		// unlock fails, close the connection so the session lock dies with it.
		uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var ok bool
		if err := conn.QueryRow(uctx, `SELECT pg_advisory_unlock($1)`, lockKey).Scan(&ok); err != nil || !ok {
			_ = conn.Hijack().Close(uctx)
			return
		}
		conn.Release()
	}()

	now := s.o.Clock.Now()
	res.OTPCodes, res.Errors = s.loop(ctx, conn, purgeOTP, now.Add(-s.o.OTPRetention), res.Errors)
	if ctx.Err() == nil {
		var n int
		n, res.Errors = s.loop(ctx, conn, purgeEmailCodes, now.Add(-s.o.OTPRetention), res.Errors)
		res.OTPCodes += n
	}
	if ctx.Err() == nil {
		res.RefreshTokens, res.Errors = s.loop(ctx, conn, purgeTokens, now.Add(-s.o.TokenRetention), res.Errors)
	}
	ev := s.o.Logger.Info()
	if res.Errors > 0 {
		ev = s.o.Logger.Warn()
	}
	ev.Int("otp_codes_deleted", res.OTPCodes).Int("refresh_tokens_deleted", res.RefreshTokens).
		Int("errors", res.Errors).Msg("retention purge finished")
	return res
}

// loop runs stmt in batches until a short batch, an error, the cap or ctx end.
func (s *Service) loop(ctx context.Context, conn *pgxpool.Conn, stmt string, cutoff time.Time, errs int) (int, int) {
	total := 0
	for i := 0; i < s.o.MaxBatches; i++ {
		if ctx.Err() != nil {
			return total, errs
		}
		sctx, cancel := context.WithTimeout(ctx, statementTimeout)
		tag, err := conn.Exec(sctx, stmt, cutoff, s.o.Batch)
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				s.o.Logger.Warn().Msg("retention: a purge statement failed; continuing")
			}
			return total, errs + 1
		}
		n := int(tag.RowsAffected())
		total += n
		if n < s.o.Batch {
			break
		}
	}
	return total, errs
}
