package admin

import (
	"context"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/enebula/charge/internal/httpx"
)

// FinanceSummary keeps four different figures apart:
//
//   - payment volume: money customers paid in (successful top-ups, as credited);
//   - recognized revenue: what completed charging sessions actually charged
//     (cost_rwf - unbilled_rwf: their receipts and the ledger), by stop time;
//     the unbilled shortfall is shown apart;
//   - wallet liabilities: what Enebula owes customers (the sum of wallet
//     balances), a point-in-time figure that the period does not narrow;
//   - refunds: top-ups the provider refunded or reversed (R67). Their wallet
//     credit is reversed; when the customer had already spent it the wallet
//     is not driven negative and the part not taken back is the refund
//     shortfall, left for staff (reconciliation refund_not_reversed).
//
// A top-up is not revenue: 5000 paid in and 432 charged is 5000 of volume,
// 432 of revenue and 4568 of liability.
type FinanceSummary struct {
	From                 *time.Time `json:"from"`
	To                   *time.Time `json:"to"`
	PaymentVolumeRWF     int64      `json:"payment_volume_rwf"`
	SuccessfulPayments   int64      `json:"successful_payments"`
	RecognizedRevenueRWF int64      `json:"recognized_revenue_rwf"`
	CompletedSessions    int64      `json:"completed_sessions"`
	EnergyWh             int64      `json:"energy_wh"`
	UnbilledRWF          int64      `json:"unbilled_rwf"`
	WalletLiabilitiesRWF int64      `json:"wallet_liabilities_rwf"`
	Wallets              int64      `json:"wallets"`
	RefundsRWF           int64      `json:"refunds_rwf"`
	RefundedPayments     int64      `json:"refunded_payments"`
	RefundShortfallRWF   int64      `json:"refund_shortfall_rwf"`
}

// FinanceSummary computes the summary for the period (payments by status
// change time, sessions by stop time; nil bounds are open).
func (s *Service) FinanceSummary(ctx context.Context, p period) (FinanceSummary, error) {
	out := FinanceSummary{From: p.from, To: p.to}
	err := s.pool.QueryRow(ctx, `
		SELECT
		  (SELECT coalesce(sum(coalesce(credited_amount, amount)), 0)::bigint FROM payments
		     WHERE status = 'successful' AND ($1::timestamptz IS NULL OR status_changed_at >= $1)
		       AND ($2::timestamptz IS NULL OR status_changed_at < $2)),
		  (SELECT count(*) FROM payments
		     WHERE status = 'successful' AND ($1::timestamptz IS NULL OR status_changed_at >= $1)
		       AND ($2::timestamptz IS NULL OR status_changed_at < $2)),
		  (SELECT coalesce(sum(cost_rwf - unbilled_rwf), 0)::bigint FROM charging_sessions
		     WHERE state = 'completed' AND ($1::timestamptz IS NULL OR stopped_at >= $1)
		       AND ($2::timestamptz IS NULL OR stopped_at < $2)),
		  (SELECT count(*) FROM charging_sessions
		     WHERE state = 'completed' AND ($1::timestamptz IS NULL OR stopped_at >= $1)
		       AND ($2::timestamptz IS NULL OR stopped_at < $2)),
		  (SELECT coalesce(sum(energy_wh), 0)::bigint FROM charging_sessions
		     WHERE state = 'completed' AND ($1::timestamptz IS NULL OR stopped_at >= $1)
		       AND ($2::timestamptz IS NULL OR stopped_at < $2)),
		  (SELECT coalesce(sum(unbilled_rwf), 0)::bigint FROM charging_sessions
		     WHERE state = 'completed' AND ($1::timestamptz IS NULL OR stopped_at >= $1)
		       AND ($2::timestamptz IS NULL OR stopped_at < $2)),
		  (SELECT coalesce(sum(balance), 0)::bigint FROM wallets),
		  (SELECT count(*) FROM wallets),
		  (SELECT coalesce(sum(coalesce(credited_amount, amount)), 0)::bigint FROM payments
		     WHERE status IN ('refunded', 'reversed') AND ($1::timestamptz IS NULL OR status_changed_at >= $1)
		       AND ($2::timestamptz IS NULL OR status_changed_at < $2)),
		  (SELECT count(*) FROM payments
		     WHERE status IN ('refunded', 'reversed') AND ($1::timestamptz IS NULL OR status_changed_at >= $1)
		       AND ($2::timestamptz IS NULL OR status_changed_at < $2)),
		  (SELECT coalesce(sum(e.amount), 0)::bigint FROM payments p
		     JOIN wallet_ledger_entries e ON e.idempotency_key = 'payment:' || p.id::text || ':credit'
		     WHERE p.status IN ('refunded', 'reversed')
		       AND NOT EXISTS (SELECT 1 FROM wallet_ledger_entries r WHERE r.reverses_entry_id = e.id)
		       AND ($1::timestamptz IS NULL OR p.status_changed_at >= $1)
		       AND ($2::timestamptz IS NULL OR p.status_changed_at < $2))`,
		p.from, p.to,
	).Scan(&out.PaymentVolumeRWF, &out.SuccessfulPayments, &out.RecognizedRevenueRWF, &out.CompletedSessions,
		&out.EnergyWh, &out.UnbilledRWF, &out.WalletLiabilitiesRWF, &out.Wallets, &out.RefundsRWF, &out.RefundedPayments,
		&out.RefundShortfallRWF)
	if err != nil {
		return FinanceSummary{}, fmt.Errorf("admin: finance summary: %w", err)
	}
	return out, nil
}

func (s *Service) handleFinanceSummary(c fiber.Ctx) error {
	asCSV, err := wantCSV(c)
	if err != nil {
		return err
	}
	p, err := parsePeriod(c)
	if err != nil {
		return err
	}
	sum, err := s.FinanceSummary(c.Context(), p)
	if err != nil {
		return err
	}
	if !asCSV {
		return httpx.OK(c, sum)
	}
	return s.sendCSV(c, "finance-summary", []string{"metric", "value"}, [][]any{
		{"from", sum.From},
		{"to", sum.To},
		{"payment_volume_rwf", sum.PaymentVolumeRWF},
		{"successful_payments", sum.SuccessfulPayments},
		{"recognized_revenue_rwf", sum.RecognizedRevenueRWF},
		{"completed_sessions", sum.CompletedSessions},
		{"energy_wh", sum.EnergyWh},
		{"unbilled_rwf", sum.UnbilledRWF},
		{"wallet_liabilities_rwf", sum.WalletLiabilitiesRWF},
		{"wallets", sum.Wallets},
		{"refunds_rwf", sum.RefundsRWF},
		{"refunded_payments", sum.RefundedPayments},
		{"refund_shortfall_rwf", sum.RefundShortfallRWF},
	})
}
