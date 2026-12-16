package payments

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/phone"
)

// StartTopupInput is a customer's top-up request. IdempotencyKey is the
// client's Idempotency-Key header (required, at most 128 characters).
type StartTopupInput struct {
	UserID         uuid.UUID
	AmountRWF      int64
	Channel        Channel
	Phone          string
	IdempotencyKey string
}

// Attempt outcomes (payment_attempts.outcome).
const (
	attemptSubmitting = "submitting"
	attemptAccepted   = "accepted"
	attemptRejected   = "rejected"
	attemptAmbiguous  = "ambiguous"
)

// networks a channel's phone must be on.
var channelNetwork = map[Channel]string{ChannelMTNMoMo: "mtn", ChannelAirtelMoney: "airtel"}

// newReference is EBC- and 10 characters of RFC 4648 base32 (50 random bits).
func newReference() (string, error) {
	b := make([]byte, 7)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("payments: generating a reference: %w", err)
	}
	return "EBC-" + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)[:10], nil
}

func checkClientKey(key string) error {
	if key == "" {
		return ErrIdempotencyKeyRequired
	}
	if len(key) > MaxIdempotencyKey {
		return ErrInvalidIdempotencyKey
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return ErrInvalidIdempotencyKey
		}
	}
	return nil
}

// StartTopup creates a pending top-up and asks the channel's provider to
// collect it. The same user, key and body return the existing payment with
// no new row and no provider call; the same key with another body is
// ErrIdempotencyConflict. The returned payment may already be failed (refused
// at submission) or still pending after an ambiguous provider error.
func (s *Service) StartTopup(ctx context.Context, in StartTopupInput) (Payment, error) {
	if err := checkClientKey(in.IdempotencyKey); err != nil {
		return Payment{}, err
	}
	minTopup, err := s.MinTopup(ctx)
	if err != nil {
		return Payment{}, fmt.Errorf("payments: reading the minimum top-up: %w", err)
	}
	if in.AmountRWF < minTopup {
		return Payment{}, ErrAmountTooLow
	}
	if !in.Channel.valid() {
		return Payment{}, ErrInvalidChannel
	}
	e164, err := phone.Normalize(in.Phone)
	if err != nil || phone.Network(e164) != channelNetwork[in.Channel] {
		return Payment{}, ErrInvalidPhone
	}
	prov := s.byChannel[in.Channel]
	if prov == nil {
		return Payment{}, ErrChannelUnavailable
	}
	key := "u:" + in.UserID.String() + ":" + in.IdempotencyKey

	if p, found, err := s.byKey(ctx, key, in, e164); err != nil || found {
		return p, err
	}
	p, created, err := s.insertPending(ctx, key, in, e164, prov.Name())
	if err != nil || !created {
		return p, err
	}
	// Committed; now (and only now, outside any transaction) call the provider.
	return s.submit(ctx, prov, p, 1)
}

// byKey finds an earlier payment under key and checks it is the same request.
func (s *Service) byKey(ctx context.Context, key string, in StartTopupInput, e164 string) (Payment, bool, error) {
	p, err := scanPayment(s.pool.QueryRow(ctx, `SELECT `+paymentColumns+` FROM payments WHERE idempotency_key = $1`, key))
	if errors.Is(err, ErrNotFound) {
		return Payment{}, false, nil
	}
	if err != nil {
		return Payment{}, false, err
	}
	if p.UserID != in.UserID || p.AmountRWF != in.AmountRWF || p.Channel != in.Channel || p.Phone != e164 {
		return Payment{}, true, ErrIdempotencyConflict
	}
	return p, true, nil
}

// insertPending commits the pending payment and its first attempt. created is
// false when a concurrent request with the same key won the insert: its
// payment is returned (or ErrIdempotencyConflict) and nothing is submitted.
func (s *Service) insertPending(ctx context.Context, key string, in StartTopupInput, e164, provider string) (Payment, bool, error) {
	for range 5 { // a reference collision (50 random bits) is retried
		ref, err := s.newRef()
		if err != nil {
			return Payment{}, false, err
		}
		var p Payment
		inserted := false
		err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
			now := s.clock.Now()
			var err error
			p, err = scanPayment(tx.QueryRow(ctx, `
				INSERT INTO payments (user_id, reference, provider, channel, amount, idempotency_key, phone,
				                      status, status_changed_at, created_at, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, 'pending', $8, $8, $8)
				ON CONFLICT (idempotency_key) DO NOTHING
				RETURNING `+paymentColumns,
				in.UserID, ref, provider, in.Channel, in.AmountRWF, key, e164, now))
			if errors.Is(err, ErrNotFound) {
				return nil // the key is taken: answered below, outside this transaction
			}
			if err != nil {
				return err
			}
			inserted = true
			return insertAttempt(ctx, tx, p, provider, 1, now)
		})
		if c, ok := db.IsUniqueViolation(err); ok && c == "payments_reference_key" {
			continue
		}
		if err != nil {
			return Payment{}, false, err
		}
		if inserted {
			return p, true, nil
		}
		p, found, err := s.byKey(ctx, key, in, e164)
		if err == nil && !found {
			err = errors.New("payments: idempotency key vanished")
		}
		return p, false, err
	}
	return Payment{}, false, errors.New("payments: could not allocate a unique reference")
}

// attemptKey names attempt n of a payment. The provider's Idempotency-Key is
// always the reference itself (the part before '#').
func attemptKey(reference string, n int) string { return fmt.Sprintf("%s#%d", reference, n) }

func insertAttempt(ctx context.Context, q db.Querier, p Payment, provider string, n int, now time.Time) error {
	_, err := q.Exec(ctx, `INSERT INTO payment_attempts (payment_id, provider, idempotency_key, requested_at, outcome)
		VALUES ($1, $2, $3, $4, $5)`, p.ID, provider, attemptKey(p.Reference, n), now, attemptSubmitting)
	if err != nil {
		return fmt.Errorf("payments: recording attempt: %w", err)
	}
	return nil
}

// submit calls the provider for attempt n (already committed) and records
// the outcome. No transaction is open during the call.
func (s *Service) submit(ctx context.Context, prov Provider, p Payment, n int) (Payment, error) {
	res, callErr := prov.Collect(ctx, CollectRequest{
		Reference: p.Reference, IdempotencyKey: p.Reference, AmountRWF: p.AmountRWF, Phone: p.Phone, Description: topupDescription,
		Attempt: n,
	})
	return s.recordSubmit(ctx, p, n, res, callErr, true)
}

// recordSubmit stores a Collect outcome. trustRefusal: a definitive error
// marks the payment failed (on first submission); the reconciler's
// re-submission passes false and trusts only an answer with a transaction.
func (s *Service) recordSubmit(ctx context.Context, p Payment, n int, res CollectResult, callErr error, trustRefusal bool) (Payment, error) {
	akey := attemptKey(p.Reference, n)
	now := s.clock.Now()
	if callErr != nil {
		code, httpStatus, ambiguous := classify(callErr)
		outcome := attemptRejected
		if ambiguous || !trustRefusal {
			outcome = attemptAmbiguous
		}
		if _, err := s.pool.Exec(ctx, `UPDATE payment_attempts SET responded_at = $2, http_status = nullif($3, 0),
			outcome = $4, failure_code = $5 WHERE idempotency_key = $1`, akey, now, httpStatus, outcome, code); err != nil {
			return p, fmt.Errorf("payments: recording attempt outcome: %w", err)
		}
		if outcome == attemptAmbiguous {
			s.log.Warn().Str("payment_id", p.ID.String()).Str("error_code", code).Int("http_status", httpStatus).
				Msg("top-up submission ambiguous; left pending for reconciliation")
			return s.byID(ctx, s.pool, p.ID)
		}
		s.log.Info().Str("payment_id", p.ID.String()).Str("error_code", code).Msg("top-up refused by the provider")
		return s.ApplyStatus(ctx, p.Reference, StatusFailed, ApplyEvidence{Source: SourceSubmit, Provider: p.Provider, FailureCode: code})
	}
	if res.ProviderRef == "" {
		return s.recordSubmit(ctx, p, n, CollectResult{}, &ProviderError{Code: "no_transaction_id", HTTPStatus: 200, Ambiguous: true}, trustRefusal)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE payment_attempts SET responded_at = $2, http_status = 200, outcome = $3,
		provider_status = $4, failure_code = nullif($5, '') WHERE idempotency_key = $1`,
		akey, now, attemptAccepted, string(res.Status), res.FailureCode); err != nil {
		return p, fmt.Errorf("payments: recording attempt outcome: %w", err)
	}
	// Recording the provider reference and any final status is one ApplyStatus.
	return s.ApplyStatus(ctx, p.Reference, res.Status, ApplyEvidence{
		Source: SourceSubmit, Provider: p.Provider, ProviderRef: res.ProviderRef, AmountRWF: res.AmountRWF, FailureCode: res.FailureCode,
	})
}

// normalizedStatus guards against a provider adapter returning garbage.
func normalizedStatus(st Status) Status {
	if st.valid() {
		return st
	}
	return StatusPending
}
