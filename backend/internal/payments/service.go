// Package payments tops up customers' prepaid wallets through mobile-money
// providers (NexPay for MTN MoMo, IntouchPay for Airtel Money, the simulator
// in development).
//
// Money rules:
//
//   - A pending payment row and its attempt are committed BEFORE the provider
//     is called, and no transaction or row lock is held during any provider
//     call. A crash between the two leaves a pending row the reconciler
//     re-submits with the same idempotency key.
//   - Every status change goes through ApplyStatus: one transaction that locks
//     the payment row (SELECT … FOR UPDATE), applies the monotonic rules
//     (mayMove) and, on the one transition into successful, credits the wallet
//     with key payment:<id>:credit and unlocks the PIN in the same transaction.
//     The credit is exactly once under any concurrency: the row lock
//     serialises appliers, successful is entered once, and the ledger key is
//     unique besides.
//   - Lock order: the payment row first, then the wallet row (inside
//     wallet.Deposit / wallet.Reverse), then the customer profile
//     (wallet.UnlockPIN). Nothing locks a wallet and then a payment.
//   - An ambiguous provider error is never a refusal: the payment stays
//     pending until a webhook, a status read or the reconciler settles it.
//   - The amount credited is min(reported, requested): never more than was
//     asked for, never more than the provider says was paid.
//   - The same transaction marks the customer's phone verified when the
//     payment was collected from the account's own number (PhoneVerifier):
//     the payer approved the debit on that handset.
//
// The customer's phone (personal data) is stored for re-submission and shown
// masked; it is never logged, put in an alert or sent back unmasked.
package payments

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/wallet"
)

// Timings. They are protocol facts of the payment flow, documented in the
// plan; the reconciler's cadence is configuration (config.ReconcileInterval).
const (
	// LateApprovalWindow: a failed, cancelled or expired payment may still
	// become successful (and credit) this long after it was created.
	LateApprovalWindow = 24 * time.Hour
	// UnansweredExpiry: a pending payment with no final provider answer and no
	// webhook this long after creation is expired locally (no credit; a late
	// approval can still credit it within LateApprovalWindow).
	UnansweredExpiry = 30 * time.Minute
	// ReconcileMinAge: pending payments younger than this are left to their webhook.
	ReconcileMinAge = 60 * time.Second
	// FailedRecheckEvery: an unsuccessful payment is re-read at most this often.
	FailedRecheckEvery = 30 * time.Minute
	// PollEvery: GET /payments/:id re-reads the provider at most this often.
	PollEvery = 20 * time.Second
	// DefaultReconcileBatch bounds one reconciler run.
	DefaultReconcileBatch = 200
	// MaxIdempotencyKey is the longest client Idempotency-Key accepted.
	MaxIdempotencyKey = 128
)

// Options are NewService's collaborators.
type Options struct {
	Pool   *pgxpool.Pool
	Wallet *wallet.Service
	Redis  *redis.Client // optional: the GET poll throttle (else last_checked_at)
	Clock  clock.Clock   // defaults to clock.Real
	Logger *zerolog.Logger

	// MinTopupRWF is the smallest top-up (config MIN_TOPUP_RWF).
	MinTopupRWF int64
	// Providers routes each channel to its provider. A channel without one is
	// ErrChannelUnavailable. Webhooks are looked up by Provider.Name().
	Providers map[Channel]Provider

	// PhoneVerifier marks the account's phone verified on a successful
	// top-up; defaults to identity.PhoneVerifier with Clock.
	PhoneVerifier PhoneVerifier

	ReconcileBatch int                    // default DefaultReconcileBatch
	NewReference   func() (string, error) // tests only; default newReference

	// OnStatusChange is given the payment after every committed status
	// change (Task 16: the realtime payment.updated event on user:<id>).
	// It must not block or do I/O. nil means nobody listens.
	OnStatusChange func(p Payment)
}

// PhoneVerifier is called inside the transaction that credits a successful
// top-up, with the number the payment was collected from (E.164). It marks
// the account's phone verified when that is the account's own number, and is
// a no-op otherwise or when already verified.
type PhoneVerifier interface {
	MarkVerified(ctx context.Context, tx pgx.Tx, userID uuid.UUID, phoneE164 string) error
}

// Service is the payments module.
type Service struct {
	pool      *pgxpool.Pool
	wallet    *wallet.Service
	rdb       *redis.Client
	clock     clock.Clock
	log       zerolog.Logger
	minTopup  int64
	byChannel map[Channel]Provider
	byName    map[string]Provider
	batch     int
	newRef    func() (string, error)
	onChange  func(p Payment)
	verifier  PhoneVerifier

	// afterApply runs at the end of every applied change, inside its
	// transaction (tests inject failures to check atomicity).
	afterApply func(context.Context, pgx.Tx, Payment) error
}

// NewService checks its options and builds the service.
func NewService(o Options) (*Service, error) {
	switch {
	case o.Pool == nil:
		return nil, errors.New("payments: a database pool is required")
	case o.Wallet == nil:
		return nil, errors.New("payments: the wallet service is required")
	case o.MinTopupRWF < 1:
		return nil, errors.New("payments: MinTopupRWF must be at least 1")
	}
	s := &Service{
		pool: o.Pool, wallet: o.Wallet, rdb: o.Redis, clock: o.Clock, minTopup: o.MinTopupRWF,
		byChannel: map[Channel]Provider{}, byName: map[string]Provider{}, batch: o.ReconcileBatch, newRef: o.NewReference,
		onChange: o.OnStatusChange,
	}
	if s.clock == nil {
		s.clock = clock.Real
	}
	if o.Logger != nil {
		s.log = *o.Logger
	} else {
		s.log = zerolog.Nop()
	}
	if s.batch <= 0 {
		s.batch = DefaultReconcileBatch
	}
	if s.newRef == nil {
		s.newRef = newReference
	}
	s.verifier = o.PhoneVerifier
	if s.verifier == nil {
		s.verifier = identity.PhoneVerifier{Clock: s.clock}
	}
	for ch, p := range o.Providers {
		if !ch.valid() || p == nil {
			return nil, fmt.Errorf("payments: invalid provider registration for channel %q", ch)
		}
		if other, ok := s.byName[p.Name()]; ok && other != p {
			return nil, fmt.Errorf("payments: two providers named %q", p.Name())
		}
		s.byChannel[ch], s.byName[p.Name()] = p, p
	}
	return s, nil
}

// HasProvider reports whether any channel can be collected.
func (s *Service) HasProvider() bool { return len(s.byChannel) > 0 }

// ProviderFor names the provider collecting ch ("" when none does).
func (s *Service) ProviderFor(ch Channel) string {
	if p := s.byChannel[ch]; p != nil {
		return p.Name()
	}
	return ""
}

// pollEvery is prov's GET re-read interval (PollIntervaler, else PollEvery).
func pollEvery(prov Provider) time.Duration {
	if pi, ok := prov.(PollIntervaler); ok && pi.PollInterval() > 0 {
		return pi.PollInterval()
	}
	return PollEvery
}

const paymentColumns = `id, user_id, reference, provider, coalesce(provider_ref, ''), amount, coalesce(credited_amount, 0),
	channel, status, coalesce(failure_code, ''), coalesce(phone, ''), created_at, updated_at, last_checked_at`

func scanPayment(row pgx.Row) (Payment, error) {
	var p Payment
	err := row.Scan(&p.ID, &p.UserID, &p.Reference, &p.Provider, &p.ProviderRef, &p.AmountRWF, &p.CreditedRWF,
		&p.Channel, &p.Status, &p.FailureCode, &p.Phone, &p.CreatedAt, &p.UpdatedAt, &p.LastCheckedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Payment{}, ErrNotFound
	}
	if err != nil {
		return Payment{}, fmt.Errorf("payments: reading payment: %w", err)
	}
	return p, nil
}

func (s *Service) byID(ctx context.Context, q db.Querier, id uuid.UUID) (Payment, error) {
	return scanPayment(q.QueryRow(ctx, `SELECT `+paymentColumns+` FROM payments WHERE id = $1`, id))
}

// Get returns userID's payment id (ErrNotFound for anyone else's). With
// refresh, a pending payment is re-read from its provider at most once per
// PollEvery, or the provider's PollInterval (Redis SET NX, else last_checked_at) and the answer applied like
// the reconciler's.
func (s *Service) Get(ctx context.Context, userID, id uuid.UUID, refresh bool) (Payment, error) {
	p, err := scanPayment(s.pool.QueryRow(ctx, `SELECT `+paymentColumns+` FROM payments WHERE id = $1 AND user_id = $2`, id, userID))
	if err != nil {
		return Payment{}, err
	}
	if !refresh || p.Status != StatusPending || p.ProviderRef == "" {
		return p, nil
	}
	prov := s.byName[p.Provider]
	if prov == nil || !s.mayPoll(ctx, p, pollEvery(prov)) {
		return p, nil
	}
	if err := s.readProvider(ctx, prov, p, SourcePoll); err != nil {
		s.log.Warn().Str("payment_id", p.ID.String()).Str("error_code", errCode(err)).Msg("payment status read failed")
		return p, nil
	}
	return s.byID(ctx, s.pool, p.ID)
}

// mayPoll claims the poll slot for p: Redis SET NX EX, or without Redis the
// recorded last check. A Redis failure falls back to the recorded check.
func (s *Service) mayPoll(ctx context.Context, p Payment, every time.Duration) bool {
	if s.rdb != nil {
		ok, err := s.rdb.SetNX(ctx, "ebc:pay:poll:"+p.ID.String(), "1", every).Result()
		if err == nil {
			return ok
		}
		s.log.Warn().Msg("payment poll throttle could not reach Redis; using the recorded last check")
	}
	return p.LastCheckedAt == nil || s.clock.Now().Sub(*p.LastCheckedAt) >= every
}

// readProvider re-reads p from prov and applies the answer. A provider error
// is returned (nothing applied); last_checked_at is recorded either way.
func (s *Service) readProvider(ctx context.Context, prov Provider, p Payment, source string) error {
	res, err := prov.Status(ctx, p.ProviderRef, p.Reference)
	if err != nil {
		s.touch(ctx, p.ID)
		return err
	}
	_, err = s.ApplyStatus(ctx, p.Reference, res.Status, ApplyEvidence{
		Source: source, Provider: p.Provider, ProviderRef: p.ProviderRef, AmountRWF: res.AmountRWF, FailureCode: res.FailureCode,
	})
	return err
}

// touch records a provider read that produced nothing to apply.
func (s *Service) touch(ctx context.Context, id uuid.UUID) {
	if _, err := s.pool.Exec(ctx, `UPDATE payments SET last_checked_at = $2 WHERE id = $1`, id, s.clock.Now()); err != nil {
		s.log.Warn().Str("payment_id", id.String()).Msg("recording a payment check failed")
	}
}

// errCode is a log-safe summary of an error: a provider code, or its type.
func errCode(err error) string {
	var pe *ProviderError
	if errors.As(err, &pe) {
		return pe.Code
	}
	return fmt.Sprintf("%T", err)
}
