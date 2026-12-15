package admin

import (
	"context"
	"fmt"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/httpx"
)

// Reconciliation reason codes.
const (
	// A successful payment with no wallet deposit (key payment:<id>:credit).
	ReasonPaymentWithoutCredit = "payment_without_credit"
	// A deposit for a payment that is not successful (nor later refunded).
	ReasonCreditWithoutSuccess = "credit_without_successful_payment"
	// payments.credited_amount differs from the deposit actually made.
	ReasonCreditedAmountMismatch = "credited_amount_mismatch"
	// A refunded or reversed payment whose credit was not reversed (also
	// raised as an alert when the customer had already spent it).
	ReasonRefundNotReversed = "refund_not_reversed"
	// A wallet whose ledger entries do not sum to its balance, or whose last
	// entry's balance_after is not the balance.
	ReasonLedgerBalanceMismatch = "ledger_balance_mismatch"
)

// defaultReconcileCap bounds each check; a check that finds more says so.
const defaultReconcileCap = 1000

// Discrepancy is one difference for finance to look at.
type Discrepancy struct {
	Reason      string     `json:"reason"`
	PaymentID   *uuid.UUID `json:"payment_id"`
	Reference   *string    `json:"reference"`
	WalletID    *uuid.UUID `json:"wallet_id"`
	ExpectedRWF int64      `json:"expected_rwf"`
	ActualRWF   int64      `json:"actual_rwf"`
}

// reconcileChecks are the queries: each returns reason, payment id,
// reference, wallet id, expected and actual amounts.
var reconcileChecks = []string{
	`SELECT '` + ReasonPaymentWithoutCredit + `', p.id, p.reference, w.id, coalesce(p.credited_amount, p.amount), 0::bigint
	 FROM payments p LEFT JOIN wallets w ON w.user_id = p.user_id
	 WHERE p.status = 'successful' AND NOT EXISTS (
	   SELECT 1 FROM wallet_ledger_entries e WHERE e.idempotency_key = 'payment:' || p.id::text || ':credit')
	 ORDER BY p.status_changed_at, p.id LIMIT $1`,

	`SELECT '` + ReasonCreditWithoutSuccess + `', p.id, p.reference, e.wallet_id, 0::bigint, e.amount
	 FROM wallet_ledger_entries e JOIN payments p ON e.idempotency_key = 'payment:' || p.id::text || ':credit'
	 WHERE p.status NOT IN ('successful', 'refunded', 'reversed')
	 ORDER BY e.id LIMIT $1`,

	`SELECT '` + ReasonCreditedAmountMismatch + `', p.id, p.reference, e.wallet_id, coalesce(p.credited_amount, 0), e.amount
	 FROM wallet_ledger_entries e JOIN payments p ON e.idempotency_key = 'payment:' || p.id::text || ':credit'
	 WHERE p.status IN ('successful', 'refunded', 'reversed') AND p.credited_amount IS DISTINCT FROM e.amount
	 ORDER BY e.id LIMIT $1`,

	`SELECT '` + ReasonRefundNotReversed + `', p.id, p.reference, e.wallet_id, -e.amount, 0::bigint
	 FROM wallet_ledger_entries e JOIN payments p ON e.idempotency_key = 'payment:' || p.id::text || ':credit'
	 WHERE p.status IN ('refunded', 'reversed') AND NOT EXISTS (
	   SELECT 1 FROM wallet_ledger_entries r WHERE r.reverses_entry_id = e.id)
	 ORDER BY e.id LIMIT $1`,

	`SELECT '` + ReasonLedgerBalanceMismatch + `', NULL::uuid, NULL::text, w.id, w.balance, l.total
	 FROM wallets w
	 CROSS JOIN LATERAL (SELECT coalesce(sum(e.amount), 0)::bigint AS total FROM wallet_ledger_entries e
	                     WHERE e.wallet_id = w.id) l
	 LEFT JOIN LATERAL (SELECT e.balance_after FROM wallet_ledger_entries e WHERE e.wallet_id = w.id
	                    ORDER BY e.id DESC LIMIT 1) last ON TRUE
	 WHERE l.total <> w.balance OR coalesce(last.balance_after, 0) <> w.balance
	 ORDER BY w.id LIMIT $1`,
}

// Reconcile runs every check and returns the differences, grouped by reason,
// at most reconcileCap of each; truncated reports that a check found more.
func (s *Service) Reconcile(ctx context.Context) (_ []Discrepancy, truncated bool, _ error) {
	out := []Discrepancy{}
	for _, q := range reconcileChecks {
		rows, err := s.pool.Query(ctx, q, s.reconcileCap+1)
		if err != nil {
			return nil, false, fmt.Errorf("admin: reconciliation: %w", err)
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Discrepancy, error) {
			var d Discrepancy
			err := r.Scan(&d.Reason, &d.PaymentID, &d.Reference, &d.WalletID, &d.ExpectedRWF, &d.ActualRWF)
			return d, err
		})
		if err != nil {
			return nil, false, fmt.Errorf("admin: reconciliation: %w", err)
		}
		if len(list) > s.reconcileCap {
			list, truncated = list[:s.reconcileCap], true
		}
		out = append(out, list...)
	}
	return out, truncated, nil
}

func (s *Service) handleReconciliation(c fiber.Ctx) error {
	asCSV, err := wantCSV(c)
	if err != nil {
		return err
	}
	list, truncated, err := s.Reconcile(c.Context())
	if err != nil {
		return err
	}
	if asCSV {
		rows := make([][]any, len(list))
		for i, d := range list {
			rows[i] = []any{d.Reason, d.PaymentID, d.Reference, d.WalletID, d.ExpectedRWF, d.ActualRWF}
		}
		note := ""
		if truncated {
			note = fmt.Sprintf("only the first %d differences of each reason are listed; there are more", s.reconcileCap)
		}
		return s.sendCSV(c, "reconciliation",
			[]string{"reason", "payment_id", "reference", "wallet_id", "expected_rwf", "actual_rwf"}, rows, note)
	}
	return httpx.OK(c, list, fiber.Map{"total": len(list), "checked_at": s.clock.Now().UTC(), "truncated": truncated,
		"limit_per_reason": s.reconcileCap})
}
