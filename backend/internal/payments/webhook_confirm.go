package payments

import (
	"context"
	"errors"
)

// confirmByPolling re-reads the payment a NeedsConfirmation event names from
// the provider (an authenticated read we initiate) before the event's status
// is applied. It runs outside any transaction and holds no lock.
//
// confirmed is true only when the provider itself reports the status the
// event claims (successful, or failed); ev then carries the provider-read
// amount and failure code. Any other answer (pending, another status, an
// error) is not confirmed: the event is acknowledged with no effect and not
// claimed, so a redelivery polls again and the reconciler settles the payment
// from its own read. A forged FAILED therefore cannot end a pending payment,
// nor a forged success credit one.
//
// Passed on without a poll (the transaction then applies nothing harmful):
// an unknown reference (recorded unknown_reference), a payment of another
// provider (recorded provider_ref_mismatch with an alert), and a payment that
// is already successful or already in the claimed status (a no-change event).
func (s *Service) confirmByPolling(ctx context.Context, prov Provider, ev *WebhookEvent) (bool, error) {
	p, err := scanPayment(s.pool.QueryRow(ctx, `SELECT `+paymentColumns+` FROM payments WHERE reference = $1`, ev.Reference))
	if errors.Is(err, ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	// An unsigned delivery never chooses what is polled nor what is stored:
	// the read uses the stored provider reference, or (none stored) our
	// reference alone. Accepted consequence (R73/R78): if the gateway cannot
	// answer a read keyed on our reference alone, a genuine late success of a
	// payment without a stored reference is not credited automatically; it
	// expires after UnansweredExpiry with a payment_unconfirmed staff alert.
	ev.ProviderRef = ""
	if p.Provider != prov.Name() || p.Status == StatusSuccessful || p.Status == ev.Status {
		return true, nil
	}
	res, err := prov.Status(ctx, p.ProviderRef, p.Reference)
	if err != nil {
		s.touch(ctx, p.ID)
		s.log.Warn().Str("payment_id", p.ID.String()).Str("error_code", errCode(err)).
			Msg("webhook status claim could not be confirmed with the provider; left for reconciliation")
		return false, nil
	}
	if got := normalizedStatus(res.Status); got != ev.Status {
		s.log.Warn().Str("payment_id", p.ID.String()).Str("claimed", string(ev.Status)).Str("provider_status", string(got)).
			Msg("webhook status claim not confirmed by the provider; not applied")
		return false, nil
	}
	ev.AmountRWF, ev.FailureCode = res.AmountRWF, res.FailureCode
	return true, nil
}
