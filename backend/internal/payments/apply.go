package payments

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/alerts"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/wallet"
)

// Sources of a status (ApplyEvidence.Source).
const (
	SourceWebhook   = "webhook"
	SourcePoll      = "poll"
	SourceReconcile = "reconcile"
	SourceSubmit    = "submit"
)

// ApplyEvidence is what backs a status: where it came from and what the
// provider reported. Provider and ProviderRef, when set, must match the
// payment (an event naming another transaction is never applied).
type ApplyEvidence struct {
	Source      string
	Provider    string
	ProviderRef string
	AmountRWF   int64 // provider-reported amount; 0 = not reported
	FailureCode string
}

// mayMove is the monotonic status rule. pending may move anywhere (but not
// back to pending); successful only to refunded or reversed; failed,
// cancelled and expired only to successful, and only inside the late-approval
// window; refunded and reversed never move.
func mayMove(from, to Status, inLateWindow bool) bool {
	switch {
	case from == to || to == StatusPending:
		return false
	case from == StatusPending:
		return true
	case from == StatusSuccessful:
		return to == StatusRefunded || to == StatusReversed
	case from.unsuccessful():
		return to == StatusSuccessful && inLateWindow
	}
	return false
}

// ApplyStatus moves the payment with reference to next if the monotonic rules
// allow it, in one transaction. On the one transition into successful it
// credits the wallet (key payment:<id>:credit) and then unlocks the PIN; on
// successful -> refunded/reversed it reverses that credit (key
// payment:<id>:reversal). A status that does not change anything is a no-op
// returning the current row. Unknown reference: ErrNotFound.
func (s *Service) ApplyStatus(ctx context.Context, reference string, next Status, ev ApplyEvidence) (Payment, error) {
	var (
		out     Payment
		changed bool
	)
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		out, changed, err = s.applyTx(ctx, tx, reference, next, ev)
		return err
	})
	if err == nil && changed {
		s.statusChanged(out)
	}
	if errors.Is(err, errProviderRefMismatch) {
		// Never applied; staff look at it. The row is returned unchanged.
		if aerr := s.refMismatch(ctx, s.pool, out, ev); aerr != nil {
			return Payment{}, aerr
		}
		return out, nil
	}
	return out, err
}

// refMismatch raises the provider_ref_mismatch alert for p.
func (s *Service) refMismatch(ctx context.Context, q db.Querier, p Payment, ev ApplyEvidence) error {
	s.log.Warn().Str("payment_id", p.ID.String()).Str("source", ev.Source).Msg("provider event for another transaction ignored")
	return alerts.Raise(ctx, q, "provider_ref_mismatch", "payment:"+p.ID.String(),
		fmt.Sprintf("payment %s (%s): a %s event named another provider transaction than the recorded one; not applied",
			p.ID, p.Reference, ev.Source))
}

// applyTx is ApplyStatus inside tx. changed reports whether the status moved.
// errProviderRefMismatch leaves everything untouched (the caller decides).
func (s *Service) applyTx(ctx context.Context, tx pgx.Tx, reference string, next Status, ev ApplyEvidence) (Payment, bool, error) {
	next = normalizedStatus(next)
	// Lock order: this payment row first; the wallet (Deposit/Reverse) and the
	// profile (UnlockPIN) are locked after it, never before.
	p, err := scanPayment(tx.QueryRow(ctx, `SELECT `+paymentColumns+` FROM payments WHERE reference = $1 FOR UPDATE`, reference))
	if err != nil {
		return Payment{}, false, err
	}
	if ev.Provider != "" && ev.Provider != p.Provider {
		return p, false, fmt.Errorf("%w: provider", errProviderRefMismatch)
	}
	if ev.ProviderRef != "" && p.ProviderRef != "" && ev.ProviderRef != p.ProviderRef {
		return p, false, errProviderRefMismatch
	}
	now := s.clock.Now()
	if ev.ProviderRef != "" && p.ProviderRef == "" {
		if _, err := tx.Exec(ctx, `UPDATE payments SET provider_ref = $2 WHERE id = $1`, p.ID, ev.ProviderRef); err != nil {
			return Payment{}, false, fmt.Errorf("payments: recording provider reference: %w", err)
		}
		p.ProviderRef = ev.ProviderRef
	}
	if ev.Source == SourcePoll || ev.Source == SourceReconcile {
		if _, err := tx.Exec(ctx, `UPDATE payments SET last_checked_at = $2 WHERE id = $1`, p.ID, now); err != nil {
			return Payment{}, false, fmt.Errorf("payments: recording check: %w", err)
		}
	}

	inWindow := !now.After(p.CreatedAt.Add(LateApprovalWindow))
	if !mayMove(p.Status, next, inWindow) {
		if next == StatusSuccessful && p.Status.unsuccessful() && !inWindow {
			// The customer paid, but too late for us to credit automatically.
			if err := alerts.Raise(ctx, tx, "late_approval_outside_window", "payment:"+p.ID.String(),
				fmt.Sprintf("payment %s (%s) reported successful after the 24 h late-approval window; it was %s and was not credited",
					p.ID, p.Reference, p.Status)); err != nil {
				return Payment{}, false, err
			}
		}
		out, err := s.byID(ctx, tx, p.ID)
		return out, false, err
	}

	failure := ""
	if next != StatusSuccessful && next != StatusRefunded && next != StatusReversed {
		failure = ev.FailureCode
	}
	if _, err := tx.Exec(ctx, `UPDATE payments SET status = $2, failure_code = nullif($3, ''), status_changed_at = $4
		WHERE id = $1`, p.ID, string(next), failure, now); err != nil {
		return Payment{}, false, fmt.Errorf("payments: updating status: %w", err)
	}
	switch {
	case next == StatusSuccessful:
		if err := s.credit(ctx, tx, p, ev.AmountRWF); err != nil {
			return Payment{}, false, err
		}
	case p.Status == StatusSuccessful: // -> refunded / reversed
		if err := s.reverseCredit(ctx, tx, p); err != nil {
			return Payment{}, false, err
		}
	}
	out, err := s.byID(ctx, tx, p.ID)
	if err != nil {
		return Payment{}, false, err
	}
	if s.afterApply != nil {
		if err := s.afterApply(ctx, tx, out); err != nil {
			return Payment{}, false, err
		}
	}
	s.log.Info().Str("payment_id", p.ID.String()).Str("from", string(p.Status)).Str("to", string(next)).
		Str("source", ev.Source).Msg("payment status changed")
	return out, true, nil
}

// statusChanged tells OnStatusChange about p, after its change committed. A
// panicking listener is recovered: it must never disturb the payment flow.
func (s *Service) statusChanged(p Payment) {
	if s.onChange == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			s.log.Error().Str("payment_id", p.ID.String()).Msg("payment change listener panicked; recovered")
		}
	}()
	s.onChange(p)
}

func creditKey(p Payment) string   { return "payment:" + p.ID.String() + ":credit" }
func reversalKey(p Payment) string { return "payment:" + p.ID.String() + ":reversal" }

// credit deposits min(reported, requested) (requested when nothing was
// reported), unlocks the PIN and verifies the phone if it paid, in tx. A reported amount that differs
// from the request raises amount_mismatch.
func (s *Service) credit(ctx context.Context, tx pgx.Tx, p Payment, reported int64) error {
	amount := p.AmountRWF
	if reported > 0 {
		amount = min(reported, p.AmountRWF)
		if reported != p.AmountRWF {
			if err := alerts.Raise(ctx, tx, "amount_mismatch", "payment:"+p.ID.String(),
				fmt.Sprintf("payment %s (%s): requested %d RWF, provider reported %d RWF; credited %d RWF",
					p.ID, p.Reference, p.AmountRWF, reported, amount)); err != nil {
				return err
			}
		}
	}
	walletID, err := wallet.WalletFor(ctx, tx, p.UserID)
	if err != nil {
		return err
	}
	if _, err := s.wallet.Deposit(ctx, tx, walletID, amount, creditKey(p),
		wallet.Ref{PaymentID: &p.ID, Note: "Top-up " + p.Reference}); err != nil {
		return fmt.Errorf("payments: crediting wallet: %w", err)
	}
	// After the deposit (R46): the unlock commits only with the credit.
	if err := s.wallet.UnlockPIN(ctx, tx, p.UserID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE payments SET credited_amount = $2 WHERE id = $1`, p.ID, amount); err != nil {
		return fmt.Errorf("payments: recording credited amount: %w", err)
	}
	// Last in the lock order (payment, wallet, profile, user): the payer
	// approved this debit on p.Phone, so if that is the account's own number
	// it is now proven (R107(3)).
	if err := s.verifier.MarkVerified(ctx, tx, p.UserID, p.Phone); err != nil {
		return fmt.Errorf("payments: verifying phone: %w", err)
	}
	return nil
}

// reverseCredit undoes the top-up's credit after a refund or reversal. If the
// customer already spent it, the wallet is left as it is (never negative) and
// staff are alerted.
func (s *Service) reverseCredit(ctx context.Context, tx pgx.Tx, p Payment) error {
	var entryID int64
	err := tx.QueryRow(ctx, `SELECT id FROM wallet_ledger_entries WHERE idempotency_key = $1`, creditKey(p)).Scan(&entryID)
	if errors.Is(err, pgx.ErrNoRows) {
		return alerts.Raise(ctx, tx, "payment_refund_without_credit", "payment:"+p.ID.String(),
			fmt.Sprintf("payment %s (%s) was refunded but no credit was found to reverse", p.ID, p.Reference))
	}
	if err != nil {
		return fmt.Errorf("payments: finding credit: %w", err)
	}
	// A savepoint: whatever Reverse does is undone if it refuses.
	sp, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	_, rerr := s.wallet.Reverse(ctx, sp, entryID, reversalKey(p))
	switch {
	case rerr == nil:
		return sp.Commit(ctx)
	case errors.Is(rerr, wallet.ErrInsufficientFunds):
		if err := sp.Rollback(ctx); err != nil {
			return err
		}
		return alerts.Raise(ctx, tx, "payment_refunded_after_spend", "payment:"+p.ID.String(),
			fmt.Sprintf("payment %s (%s) was refunded by the provider after %s RWF was credited and spent; the wallet was not debited",
				p.ID, p.Reference, strconv.FormatInt(p.CreditedRWF, 10)))
	case errors.Is(rerr, wallet.ErrAlreadyReversed):
		return sp.Rollback(ctx)
	}
	_ = sp.Rollback(ctx)
	return fmt.Errorf("payments: reversing credit: %w", rerr)
}
