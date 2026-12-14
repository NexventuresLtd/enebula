package payments

import (
	"context"
	"errors"
)

// confirmByPolling re-reads the payment a NeedsConfirmation event claims is
// successful from the provider (an authenticated read we initiate) before
// anything is credited. It runs outside any transaction and holds no lock.
//
// confirmed is true only when the provider itself says successful; ev then
// carries the provider-read amount. Any other answer (pending, a final
// non-success, an error) is not confirmed: the event is acknowledged with no
// effect and the reconciler settles the payment from its own read. An unknown
// reference, or a payment of another provider, is passed on unconfirmed-but-
// harmless: the transaction below records unknown_reference or the mismatch
// and applies nothing.
func (s *Service) confirmByPolling(ctx context.Context, prov Provider, ev *WebhookEvent) (bool, error) {
	p, err := scanPayment(s.pool.QueryRow(ctx, `SELECT `+paymentColumns+` FROM payments WHERE reference = $1`, ev.Reference))
	if errors.Is(err, ErrNotFound) {
		return true, nil // nothing to credit; recorded as unknown_reference
	}
	if err != nil {
		return false, err
	}
	if p.Provider != prov.Name() {
		return true, nil // recorded as a provider mismatch, never applied
	}
	if p.Status == StatusSuccessful {
		return true, nil // already credited: claimed as a no-change event
	}
	res, err := prov.Status(ctx, p.ProviderRef, p.Reference)
	if err != nil {
		s.touch(ctx, p.ID)
		s.log.Warn().Str("payment_id", p.ID.String()).Str("error_code", errCode(err)).
			Msg("webhook success claim could not be confirmed with the provider; left for reconciliation")
		return false, nil
	}
	if normalizedStatus(res.Status) != StatusSuccessful {
		s.log.Warn().Str("payment_id", p.ID.String()).Str("provider_status", string(normalizedStatus(res.Status))).
			Msg("webhook claimed success but the provider does not confirm it; not applied")
		return false, nil
	}
	ev.AmountRWF = res.AmountRWF
	return true, nil
}
