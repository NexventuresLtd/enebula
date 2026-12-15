package admin

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/enebula/charge/internal/httpx"
)

// FinanceFlows are the movements of one period, for the real network or for
// the simulated one. Money in and out of wallets is read from the ledger by
// the date each entry was written, and sessions by the moment they were
// settled (state_changed_at: completed is final), so neither a later refund
// nor a StopTransaction delivered late with an old timestamp can change a
// period that has ended.
//
//   - payment volume: top-ups credited to a wallet;
//   - refunds: credits taken back out of the wallet after the provider
//     refunded or reversed the top-up (R67);
//   - refunds not reversed: refunded by the provider in the period, but the
//     customer had spent it, so no wallet moved (reconciliation
//     refund_not_reversed). By the date of the refund, which is final;
//   - recognized revenue: what settled sessions charged (cost_rwf -
//     unbilled_rwf, their receipts); the shortfall is shown apart;
//   - billed unfinished: charges already taken for sessions not settled yet at
//     the end (opening: at the start) of the period.
type FinanceFlows struct {
	PaymentVolumeRWF           int64 `json:"payment_volume_rwf"`
	SuccessfulPayments         int64 `json:"successful_payments"`
	RefundsRWF                 int64 `json:"refunds_rwf"`
	RefundedPayments           int64 `json:"refunded_payments"`
	RefundsNotReversedRWF      int64 `json:"refunds_not_reversed_rwf"`
	RecognizedRevenueRWF       int64 `json:"recognized_revenue_rwf"`
	CompletedSessions          int64 `json:"completed_sessions"`
	EnergyWh                   int64 `json:"energy_wh"`
	UnbilledRWF                int64 `json:"unbilled_rwf"`
	BilledUnfinishedRWF        int64 `json:"billed_unfinished_rwf"`
	OpeningBilledUnfinishedRWF int64 `json:"opening_billed_unfinished_rwf"`
}

// SimulatedFlows are the flows of simulated chargers and of the payment
// simulator. NetWalletRWF is what they added to the wallet balances.
type SimulatedFlows struct {
	FinanceFlows
	NetWalletRWF int64 `json:"net_wallet_rwf"`
}

// FinanceSummary keeps payment volume, revenue, refunds and liabilities
// apart: 5000 paid in and 432 charged is 5000 of volume, 432 of revenue and
// 4568 owed to the customer. The embedded flows are the real network's;
// simulated ones are only in Simulated. The figures add up exactly:
//
//	closing liability = opening liability + volume - refunds - revenue
//	  - (billed unfinished - opening billed unfinished)
//	  + adjustment credits - adjustment debits + other movements
//	  + simulated net
//
// WalletLiabilitiesRWF is the wallets' balance now, whatever the period; it
// is the closing liability of a summary without an end. Wallets mix real and
// simulated money, so the liabilities include the simulated net.
type FinanceSummary struct {
	From *time.Time `json:"from"`
	To   *time.Time `json:"to"`
	FinanceFlows
	AdjustmentCreditsRWF int64          `json:"adjustment_credits_rwf"`
	AdjustmentDebitsRWF  int64          `json:"adjustment_debits_rwf"`
	OtherMovementsRWF    int64          `json:"other_movements_rwf"` // any other ledger entry; normally 0
	OpeningLiabilityRWF  int64          `json:"opening_liability_rwf"`
	ClosingLiabilityRWF  int64          `json:"closing_liability_rwf"`
	WalletLiabilitiesRWF int64          `json:"wallet_liabilities_rwf"`
	Wallets              int64          `json:"wallets"`
	Simulated            SimulatedFlows `json:"simulated"`
}

// simulatorProvider is payments.provider of the development simulator
// (payments/simulator.Name).
const simulatorProvider = "simulator"

// financeSQL returns two rows, real (sim false) then simulated. One statement,
// so one snapshot: the figures agree with each other while money moves. $1
// and $2 bound the period (null: open); $3 is the simulator's provider name.
//
// ent is every ledger entry up to the end of the period, with what it is, and
// for a charge when its session was settled.
const financeSQL = `
	WITH ent AS MATERIALIZED (
		SELECT e.amount, ($1::timestamptz IS NULL OR e.created_at >= $1) AS inside,
		       CASE WHEN e.type = 'deposit' AND p.id IS NOT NULL THEN 'topup'
		            WHEN e.type = 'reversal' AND d.type = 'deposit' AND p.id IS NOT NULL THEN 'refund'
		            WHEN e.type = 'charge' AND cs.id IS NOT NULL THEN 'charge'
		            WHEN e.type = 'adjustment' THEN 'adjustment'
		            ELSE 'other' END AS kind,
		       CASE WHEN e.type IN ('deposit', 'reversal') AND p.id IS NOT NULL THEN p.provider = $3
		            WHEN e.type = 'charge' AND cs.id IS NOT NULL THEN cs.simulated
		            ELSE false END AS sim,
		       CASE WHEN cs.state = 'completed' THEN cs.state_changed_at END AS settled_at
		FROM wallet_ledger_entries e
		LEFT JOIN wallet_ledger_entries d ON d.id = e.reverses_entry_id
		LEFT JOIN payments p ON p.id = e.payment_id
		LEFT JOIN charging_sessions cs ON cs.id = e.session_id
		WHERE $2::timestamptz IS NULL OR e.created_at < $2
	), settled AS MATERIALIZED (
		SELECT simulated AS sim, cost_rwf - unbilled_rwf AS revenue, energy_wh, unbilled_rwf FROM charging_sessions
		WHERE state = 'completed' AND ($1::timestamptz IS NULL OR state_changed_at >= $1)
		  AND ($2::timestamptz IS NULL OR state_changed_at < $2)
	), kept AS MATERIALIZED (
		SELECT p.provider = $3 AS sim, e.amount FROM payments p
		JOIN wallet_ledger_entries e ON e.idempotency_key = 'payment:' || p.id::text || ':credit'
		WHERE p.status IN ('refunded', 'reversed')
		  AND NOT EXISTS (SELECT 1 FROM wallet_ledger_entries r WHERE r.reverses_entry_id = e.id)
		  AND ($1::timestamptz IS NULL OR p.status_changed_at >= $1)
		  AND ($2::timestamptz IS NULL OR p.status_changed_at < $2)
	)
	SELECT l.topup, l.topups, l.refund, l.refunds,
	       (SELECT coalesce(sum(k.amount), 0)::bigint FROM kept k WHERE k.sim = x.sim),
	       t.revenue, t.n, t.energy, t.unbilled, l.unfinished, l.opening_unfinished,
	       l.credits, l.debits, l.other, l.opening, l.closing,
	       (SELECT coalesce(sum(balance), 0)::bigint FROM wallets), (SELECT count(*) FROM wallets)
	FROM (VALUES (false), (true)) x (sim)
	CROSS JOIN LATERAL (
		SELECT coalesce(sum(amount) FILTER (WHERE kind = 'topup' AND inside), 0)::bigint AS topup,
		       count(*) FILTER (WHERE kind = 'topup' AND inside) AS topups,
		       coalesce(-sum(amount) FILTER (WHERE kind = 'refund' AND inside), 0)::bigint AS refund,
		       count(*) FILTER (WHERE kind = 'refund' AND inside) AS refunds,
		       coalesce(-sum(amount) FILTER (WHERE kind = 'charge'
		           AND (settled_at IS NULL OR settled_at >= $2)), 0)::bigint AS unfinished,
		       coalesce(-sum(amount) FILTER (WHERE kind = 'charge' AND NOT inside
		           AND (settled_at IS NULL OR settled_at >= $1)), 0)::bigint AS opening_unfinished,
		       coalesce(sum(amount) FILTER (WHERE kind = 'adjustment' AND inside AND amount > 0), 0)::bigint AS credits,
		       coalesce(-sum(amount) FILTER (WHERE kind = 'adjustment' AND inside AND amount < 0), 0)::bigint AS debits,
		       coalesce(sum(amount) FILTER (WHERE kind = 'other' AND inside), 0)::bigint AS other,
		       coalesce(sum(amount) FILTER (WHERE NOT inside), 0)::bigint AS opening,
		       coalesce(sum(amount), 0)::bigint AS closing
		FROM ent WHERE ent.sim = x.sim) l
	CROSS JOIN LATERAL (
		SELECT coalesce(sum(revenue), 0)::bigint AS revenue, count(*) AS n, coalesce(sum(energy_wh), 0)::bigint AS energy,
		       coalesce(sum(unbilled_rwf), 0)::bigint AS unbilled
		FROM settled WHERE settled.sim = x.sim) t
	ORDER BY x.sim`

// FinanceSummary computes the summary for the period (nil bounds are open).
func (s *Service) FinanceSummary(ctx context.Context, p period) (FinanceSummary, error) {
	out := FinanceSummary{From: p.from, To: p.to}
	fail := func(err error) (FinanceSummary, error) {
		return FinanceSummary{}, fmt.Errorf("admin: finance summary: %w", err)
	}
	rows, err := s.pool.Query(ctx, financeSQL, p.from, p.to, simulatorProvider)
	if err != nil {
		return fail(err)
	}
	defer rows.Close()
	for _, f := range []*FinanceFlows{&out.FinanceFlows, &out.Simulated.FinanceFlows} {
		if !rows.Next() {
			if err := rows.Err(); err != nil {
				return fail(err)
			}
			return fail(errors.New("missing row"))
		}
		var credits, debits, other, opening, closing int64
		if err := rows.Scan(&f.PaymentVolumeRWF, &f.SuccessfulPayments, &f.RefundsRWF, &f.RefundedPayments,
			&f.RefundsNotReversedRWF, &f.RecognizedRevenueRWF, &f.CompletedSessions, &f.EnergyWh, &f.UnbilledRWF,
			&f.BilledUnfinishedRWF, &f.OpeningBilledUnfinishedRWF, &credits, &debits, &other, &opening, &closing,
			&out.WalletLiabilitiesRWF, &out.Wallets); err != nil {
			return fail(err)
		}
		out.AdjustmentCreditsRWF += credits
		out.AdjustmentDebitsRWF += debits
		out.OtherMovementsRWF += other
		out.OpeningLiabilityRWF += opening
		out.ClosingLiabilityRWF += closing
		if f == &out.Simulated.FinanceFlows {
			out.Simulated.NetWalletRWF = closing - opening
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fail(err)
	}
	return out, nil
}

// csvRows names the flows as in the JSON, after prefix.
func (f FinanceFlows) csvRows(prefix string) [][]any {
	return [][]any{
		{prefix + "payment_volume_rwf", f.PaymentVolumeRWF},
		{prefix + "successful_payments", f.SuccessfulPayments},
		{prefix + "refunds_rwf", f.RefundsRWF},
		{prefix + "refunded_payments", f.RefundedPayments},
		{prefix + "refunds_not_reversed_rwf", f.RefundsNotReversedRWF},
		{prefix + "recognized_revenue_rwf", f.RecognizedRevenueRWF},
		{prefix + "completed_sessions", f.CompletedSessions},
		{prefix + "energy_wh", f.EnergyWh},
		{prefix + "unbilled_rwf", f.UnbilledRWF},
		{prefix + "billed_unfinished_rwf", f.BilledUnfinishedRWF},
		{prefix + "opening_billed_unfinished_rwf", f.OpeningBilledUnfinishedRWF},
	}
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
	rows := append([][]any{{"from", sum.From}, {"to", sum.To}}, sum.csvRows("")...)
	rows = append(rows, [][]any{
		{"adjustment_credits_rwf", sum.AdjustmentCreditsRWF},
		{"adjustment_debits_rwf", sum.AdjustmentDebitsRWF},
		{"other_movements_rwf", sum.OtherMovementsRWF},
		{"opening_liability_rwf", sum.OpeningLiabilityRWF},
		{"closing_liability_rwf", sum.ClosingLiabilityRWF},
		{"wallet_liabilities_rwf", sum.WalletLiabilitiesRWF},
		{"wallets", sum.Wallets},
	}...)
	rows = append(rows, sum.Simulated.csvRows("simulated_")...)
	rows = append(rows, []any{"simulated_net_wallet_rwf", sum.Simulated.NetWalletRWF})
	return s.sendCSV(c, "finance-summary", []string{"metric", "value"}, rows, "")
}
