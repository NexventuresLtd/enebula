package payments

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// ReconcileLockKey is the Postgres advisory lock that keeps two instances
// from reconciling at the same time.
const ReconcileLockKey int64 = 0x0E0E_B01A_9A7E // arbitrary, stable

// Reconcile settles payments whose webhook may have been missed:
//
//   - pending payments older than ReconcileMinAge: with a provider reference
//     the provider is re-read; without one (an ambiguous submission, or a
//     crash before the call) the same request is re-submitted with the same
//     reference and idempotency key, marked Resubmission (a provider without
//     idempotent replay, IntouchPay, asks the gateway before re-sending), and
//     only an answer carrying a transaction is trusted. Still unresolved UnansweredExpiry after
//     creation, the payment is expired locally (no credit);
//   - failed, cancelled and expired payments created within
//     LateApprovalWindow that have a provider reference, re-read at most every
//     FailedRecheckEvery (a late approval credits them).
//
// At most ReconcileBatch rows per run, oldest first. A row's failure is
// logged and does not stop the run: the count and the first error are
// returned. If another instance holds the advisory lock, it returns 0, nil.
// No transaction or row lock is held during provider calls.
func (s *Service) Reconcile(ctx context.Context) (int, error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return 0, fmt.Errorf("payments: reconcile: %w", err)
	}
	defer conn.Release()
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, ReconcileLockKey).Scan(&got); err != nil {
		return 0, fmt.Errorf("payments: reconcile lock: %w", err)
	}
	if !got {
		return 0, nil
	}
	defer func() {
		// A fresh context: the lock must be released even if ctx was cancelled.
		if _, err := conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, ReconcileLockKey); err != nil {
			conn.Conn().Close(context.WithoutCancel(ctx)) // closing the session releases the lock
		}
	}()

	now := s.clock.Now()
	rows, err := s.pool.Query(ctx, `SELECT `+paymentColumns+` FROM payments
		WHERE (status = 'pending' AND created_at < $1)
		   OR (status IN ('failed', 'cancelled', 'expired') AND provider_ref IS NOT NULL AND created_at >= $2
		       AND (last_checked_at IS NULL OR last_checked_at < $3))
		ORDER BY created_at, id LIMIT $4`,
		now.Add(-ReconcileMinAge), now.Add(-LateApprovalWindow), now.Add(-FailedRecheckEvery), s.batch)
	if err != nil {
		return 0, fmt.Errorf("payments: reconcile: selecting: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Payment, error) { return scanPayment(r) })
	if err != nil {
		return 0, fmt.Errorf("payments: reconcile: selecting: %w", err)
	}
	var first error
	for _, p := range list {
		if ctx.Err() != nil {
			break
		}
		if err := s.reconcileOne(ctx, p); err != nil {
			s.log.Warn().Str("payment_id", p.ID.String()).Str("error_code", errCode(err)).Msg("reconciling a payment failed")
			if first == nil {
				first = fmt.Errorf("payments: reconcile %s: %w", p.ID, err)
			}
		}
	}
	return len(list), first
}

// reconcileOne settles one payment; see Reconcile.
func (s *Service) reconcileOne(ctx context.Context, p Payment) error {
	prov := s.byName[p.Provider]
	if prov == nil {
		return fmt.Errorf("no provider %q registered", p.Provider)
	}
	if p.ProviderRef == "" {
		if p.Status != StatusPending {
			return nil
		}
		n, err := s.nextAttempt(ctx, p)
		if err != nil {
			return err
		}
		res, callErr := prov.Collect(ctx, CollectRequest{
			Reference: p.Reference, IdempotencyKey: p.Reference, AmountRWF: p.AmountRWF, Phone: p.Phone, Description: topupDescription,
			Resubmission: true,
		})
		if _, err := s.recordSubmit(ctx, p, n, res, callErr, false); err != nil {
			return err
		}
		s.touch(ctx, p.ID)
		if callErr != nil {
			return s.expireIfUnanswered(ctx, p)
		}
		return nil
	}
	if err := s.readProvider(ctx, prov, p, SourceReconcile); err != nil {
		if xerr := s.expireIfUnanswered(ctx, p); xerr != nil {
			return errors.Join(err, xerr)
		}
		return err
	}
	return s.expireIfUnanswered(ctx, p)
}

// nextAttempt commits a new attempt row before a re-submission.
func (s *Service) nextAttempt(ctx context.Context, p Payment) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) + 1 FROM payment_attempts WHERE payment_id = $1`, p.ID).Scan(&n); err != nil {
		return 0, fmt.Errorf("payments: counting attempts: %w", err)
	}
	return n, insertAttempt(ctx, s.pool, p, p.Provider, n, s.clock.Now())
}

// expireIfUnanswered expires p if it is still pending UnansweredExpiry after
// creation. ApplyStatus re-checks the status under the row lock, so a
// webhook that settled it meanwhile wins.
func (s *Service) expireIfUnanswered(ctx context.Context, p Payment) error {
	if p.Status != StatusPending || s.clock.Now().Sub(p.CreatedAt) < UnansweredExpiry {
		return nil
	}
	cur, err := s.byID(ctx, s.pool, p.ID)
	if err != nil || cur.Status != StatusPending {
		return err
	}
	_, err = s.ApplyStatus(ctx, p.Reference, StatusExpired, ApplyEvidence{Source: SourceReconcile, FailureCode: "unconfirmed"})
	return err
}
