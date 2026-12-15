package payments_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/payments"
)

// changeLog records OnStatusChange calls with the status a separate
// connection reads at that moment: equal means the change had committed.
type changeLog struct {
	mu        sync.Mutex
	payments  []payments.Payment
	committed []payments.Status
}

func (l *changeLog) all() ([]payments.Payment, []payments.Status) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]payments.Payment(nil), l.payments...), append([]payments.Status(nil), l.committed...)
}

func withChangeLog(l *changeLog) envOpt {
	return func(o *payments.Options) {
		pool := o.Pool
		o.OnStatusChange = func(p payments.Payment) {
			var st payments.Status
			// Test only: a real listener must not do I/O here.
			_ = pool.QueryRow(context.Background(), `SELECT status FROM payments WHERE id = $1`, p.ID).Scan(&st)
			l.mu.Lock()
			defer l.mu.Unlock()
			l.payments = append(l.payments, p)
			l.committed = append(l.committed, st)
		}
	}
}

func TestOnStatusChange_OncePerChangeAfterCommit(t *testing.T) {
	log := &changeLog{}
	e := newEnv(t, withChangeLog(log))
	userID, _ := e.customer()
	p := e.start(userID, 5000, phoneOK)
	before, _ := log.all()

	h, body := e.fake.SignedWebhook("", e.settle(p.Reference, ""))
	_, err := e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, body)
	require.NoError(t, err)
	got, committed := log.all()
	require.Len(t, got, len(before)+1, "the webhook's change is announced once")
	last := got[len(got)-1]
	assert.Equal(t, p.ID, last.ID)
	assert.Equal(t, userID, last.UserID)
	assert.Equal(t, payments.StatusSuccessful, last.Status)
	assert.Equal(t, payments.StatusSuccessful, committed[len(committed)-1], "announced only after the commit")

	// A redelivered webhook and a repeated status change nothing: no event.
	_, err = e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, body)
	require.NoError(t, err)
	e.apply(p.Reference, payments.StatusSuccessful, 5000)
	e.apply(p.Reference, payments.StatusFailed, 0) // refused by the monotonic rules
	again, _ := log.all()
	assert.Len(t, again, len(got))
}

func TestOnStatusChange_ApplyAndExpiry(t *testing.T) {
	log := &changeLog{}
	e := newEnv(t, withChangeLog(log))
	userID, _ := e.customer()

	p := e.start(userID, 5000, phoneMTN)
	n0, _ := log.all()
	e.apply(p.Reference, payments.StatusFailed, 0)
	got, committed := log.all()
	require.Len(t, got, len(n0)+1)
	assert.Equal(t, payments.StatusFailed, got[len(got)-1].Status)
	assert.Equal(t, payments.StatusFailed, committed[len(committed)-1])

}

// TestOnStatusChange_Expiry: the reconciler expiring an unanswered payment
// announces it too.
func TestOnStatusChange_Expiry(t *testing.T) {
	log := &changeLog{}
	e := newEnv(t, withChangeLog(log))
	userID, _ := e.customer()
	e.fake.DropNext(3)
	q := e.start(userID, 5000, phoneMTN)
	e.clk.Advance(31 * time.Minute)
	e.fake.DropNext(3)
	_, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	got, committed := log.all()
	require.NotEmpty(t, got)
	last := got[len(got)-1]
	assert.Equal(t, q.ID, last.ID)
	assert.Equal(t, payments.StatusExpired, last.Status)
	assert.Equal(t, payments.StatusExpired, committed[len(committed)-1])
}

func TestOnStatusChange_PanickingListenerIsHarmless(t *testing.T) {
	e := newEnv(t, func(o *payments.Options) { o.OnStatusChange = func(payments.Payment) { panic("listener boom") } })
	userID, walletID := e.customer()
	p := e.start(userID, 5000, phoneMTN)
	got := e.apply(p.Reference, payments.StatusSuccessful, 5000)
	assert.Equal(t, payments.StatusSuccessful, got.Status)
	assert.EqualValues(t, 5000, e.balance(walletID), "the credit stands")
}

// TestResource_IsTheCustomerView: payment.updated carries what GET
// /payments/:id returns, never the provider reference or the full phone.
func TestResource_IsTheCustomerView(t *testing.T) {
	e := newEnv(t)
	userID, _ := e.customer()
	p := e.start(userID, 5000, phoneMTN)
	full, err := e.svc.Get(e.ctx, userID, p.ID, false)
	require.NoError(t, err)
	raw, err := json.Marshal(payments.Resource(full))
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	assert.ElementsMatch(t, []string{"id", "reference", "amount", "currency", "channel", "status", "phone_masked",
		"created_at", "updated_at"}, keys(m))
	assert.NotContains(t, string(raw), full.Phone)
	if full.ProviderRef != "" {
		assert.NotContains(t, string(raw), full.ProviderRef)
	}
}

func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
