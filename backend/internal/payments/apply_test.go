package payments_test

import (
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/payments"
	"github.com/enebula/charge/internal/wallet"
)

func TestApplyStatus_CreditsOnce_UnderRace(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	p := e.start(userID, 5000, phoneMTN)
	const n = 100
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			src := []string{payments.SourceWebhook, payments.SourcePoll, payments.SourceReconcile}[i%3]
			_, err := e.svc.ApplyStatus(e.ctx, p.Reference, payments.StatusSuccessful,
				payments.ApplyEvidence{Source: src, AmountRWF: 5000})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	assert.Equal(t, 1, e.deposits(p.ID), "exactly one deposit")
	assert.EqualValues(t, 5000, e.balance(walletID))
	require.NoError(t, e.wallet.Verify(e.ctx, walletID))
}

func TestApplyStatus_SuccessfulNeverBecomesFailed(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	p := e.start(userID, 5000, phoneMTN)
	e.apply(p.Reference, payments.StatusSuccessful, 5000)
	for _, st := range []payments.Status{payments.StatusFailed, payments.StatusExpired, payments.StatusCancelled, payments.StatusPending} {
		got := e.apply(p.Reference, st, 5000)
		assert.Equal(t, payments.StatusSuccessful, got.Status, "a late %s never undoes a success", st)
	}
	assert.EqualValues(t, 5000, e.balance(walletID), "never debited by a stray event")
	assert.Equal(t, 1, e.deposits(p.ID))
}

func TestApplyStatus_LateSuccessAfterExpiredCredits(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	p := e.start(userID, 5000, phoneMTN)
	got := e.apply(p.Reference, payments.StatusExpired, 0)
	assert.Equal(t, payments.StatusExpired, got.Status)
	assert.Zero(t, e.balance(walletID))
	e.clk.Advance(2 * time.Hour)
	got = e.apply(p.Reference, payments.StatusSuccessful, 5000)
	assert.Equal(t, payments.StatusSuccessful, got.Status)
	assert.EqualValues(t, 5000, e.balance(walletID))
	assert.Equal(t, 1, e.deposits(p.ID))
	assert.Empty(t, got.FailureCode, "a success clears the earlier failure code")
}

func TestApplyStatus_LateApprovalWindow(t *testing.T) {
	for _, tc := range []struct {
		name   string
		after  time.Duration
		credit bool
	}{
		{"just inside", 24*time.Hour - time.Second, true},
		{"exactly 24h", 24 * time.Hour, true},
		{"just outside", 24*time.Hour + time.Second, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			userID, walletID := e.customer()
			p := e.start(userID, 5000, phoneMTN)
			e.apply(p.Reference, payments.StatusFailed, 0)
			e.clk.Advance(tc.after)
			got := e.apply(p.Reference, payments.StatusSuccessful, 5000)
			if tc.credit {
				assert.Equal(t, payments.StatusSuccessful, got.Status)
				assert.EqualValues(t, 5000, e.balance(walletID))
				assert.Zero(t, e.alerts("late_approval_outside_window"))
			} else {
				assert.Equal(t, payments.StatusFailed, got.Status)
				assert.Zero(t, e.balance(walletID))
				assert.Equal(t, 1, e.alerts("late_approval_outside_window"), "staff must settle it by hand")
			}
		})
	}
}

func TestApplyStatus_AmountRules(t *testing.T) {
	for _, tc := range []struct {
		name             string
		reported, credit int64
		alert            bool
	}{
		{"exact", 5000, 5000, false},
		{"under-paid credits what was paid", 4000, 4000, true},
		{"over-reported never credits more than requested", 6000, 5000, true},
		{"missing amount uses the requested amount", 0, 5000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			userID, walletID := e.customer()
			p := e.start(userID, 5000, phoneMTN)
			got := e.apply(p.Reference, payments.StatusSuccessful, tc.reported)
			assert.Equal(t, tc.credit, e.balance(walletID))
			assert.Equal(t, tc.credit, got.CreditedRWF)
			if tc.alert {
				assert.Equal(t, 1, e.alerts("amount_mismatch"))
				var msg string
				require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT message FROM notifications WHERE code = 'amount_mismatch'`).Scan(&msg))
				assert.Contains(t, msg, p.ID.String())
				assert.NotContains(t, msg, "788123456", "never the phone")
			} else {
				assert.Zero(t, e.alerts("amount_mismatch"))
			}
		})
	}
}

func TestApplyStatus_RefundReversesCredit(t *testing.T) {
	for _, st := range []payments.Status{payments.StatusRefunded, payments.StatusReversed} {
		t.Run(string(st), func(t *testing.T) {
			e := newEnv(t)
			userID, walletID := e.customer()
			p := e.start(userID, 5000, phoneMTN)
			e.apply(p.Reference, payments.StatusSuccessful, 5000)
			got := e.apply(p.Reference, st, 5000)
			assert.Equal(t, st, got.Status)
			assert.Zero(t, e.balance(walletID))
			assert.Equal(t, 1, e.count(`SELECT count(*) FROM wallet_ledger_entries WHERE payment_id = $1 AND type = 'reversal'`, p.ID))
			e.apply(p.Reference, st, 5000)
			e.apply(p.Reference, payments.StatusSuccessful, 5000)
			assert.Equal(t, 1, e.count(`SELECT count(*) FROM wallet_ledger_entries WHERE payment_id = $1 AND type = 'reversal'`, p.ID))
			assert.Equal(t, 1, e.deposits(p.ID), "a refunded payment is never credited again")
			require.NoError(t, e.wallet.Verify(e.ctx, walletID))
		})
	}
}

func TestApplyStatus_RefundAfterSpendAlertsAndNeverGoesNegative(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	p := e.start(userID, 5000, phoneMTN)
	e.apply(p.Reference, payments.StatusSuccessful, 5000)
	require.NoError(t, e.tx(func(tx pgx.Tx) error {
		_, err := e.wallet.Deduct(e.ctx, tx, walletID, 3000, "spend:"+uuid.NewString(), wallet.Ref{})
		return err
	}))
	got := e.apply(p.Reference, payments.StatusRefunded, 5000)
	assert.Equal(t, payments.StatusRefunded, got.Status, "the status still follows the provider")
	assert.EqualValues(t, 2000, e.balance(walletID), "never negative")
	assert.Equal(t, 1, e.alerts("payment_refunded_after_spend"))
	require.NoError(t, e.wallet.Verify(e.ctx, walletID))
}

func TestTopupUnlocksPIN(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	e.lockPIN(userID)
	p := e.start(userID, 5000, phoneMTN)
	e.apply(p.Reference, payments.StatusFailed, 0)
	st, err := e.wallet.PINStatus(e.ctx, userID)
	require.NoError(t, err)
	assert.True(t, st.Locked, "a failed top-up does not unlock")
	e.apply(p.Reference, payments.StatusSuccessful, 5000)
	st, err = e.wallet.PINStatus(e.ctx, userID)
	require.NoError(t, err)
	assert.False(t, st.Locked, "a successful top-up unlocks the PIN")
	assert.EqualValues(t, 5000, e.balance(walletID))
	left, err := e.wallet.VerifyPIN(e.ctx, userID, "1234")
	require.NoError(t, err)
	assert.Equal(t, wallet.MaxPINAttempts, left)
}

func TestTopupPINUnlockOnlyWithTheCredit(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	e.lockPIN(userID)
	p := e.start(userID, 5000, phoneMTN)
	// Without a wallet the deposit fails: the unlock (after it) must not happen.
	_, err := e.pool.Exec(e.ctx, `DELETE FROM wallets WHERE id = $1`, walletID)
	require.NoError(t, err)
	_, err = e.svc.ApplyStatus(e.ctx, p.Reference, payments.StatusSuccessful, payments.ApplyEvidence{Source: payments.SourceWebhook, AmountRWF: 5000})
	require.Error(t, err)
	st, err := e.wallet.PINStatus(e.ctx, userID)
	require.NoError(t, err)
	assert.True(t, st.Locked, "no credit, no unlock")
	status, _, _ := e.row(p.ID)
	assert.Equal(t, "pending", status, "the status change rolled back with the credit")
}

func TestApplyStatus_UnknownReference(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.ApplyStatus(e.ctx, "EBC-ZZZZZZZZZZ", payments.StatusSuccessful, payments.ApplyEvidence{Source: payments.SourceWebhook})
	require.ErrorIs(t, err, payments.ErrNotFound)
}
