package payments_test

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/payments"
)

func TestStartTopup_BelowMinimum(t *testing.T) {
	e := newEnv(t)
	userID, _ := e.customer()
	_, err := e.svc.StartTopup(e.ctx, payments.StartTopupInput{
		UserID: userID, AmountRWF: 4999, Channel: payments.ChannelMTNMoMo, Phone: phoneMTN, IdempotencyKey: "k1"})
	require.ErrorIs(t, err, payments.ErrAmountTooLow)
	assert.Zero(t, e.count(`SELECT count(*) FROM payments`))
	assert.Empty(t, e.fake.Requests(), "nothing reaches the provider")

	p := e.start(userID, 5000, phoneMTN)
	assert.Equal(t, payments.StatusPending, p.Status, "the minimum itself is allowed")

	// The minimum is configuration, not a constant.
	e2 := newEnv(t, withMinTopup(100))
	u2, _ := e2.customer()
	p2 := e2.start(u2, 100, phoneMTN)
	assert.EqualValues(t, 100, p2.AmountRWF)
}

// recordingProvider checks, during Collect, what another connection can see.
type recordingProvider struct {
	collect func(ctx context.Context, r payments.CollectRequest) (payments.CollectResult, error)
	calls   int
	mu      sync.Mutex
}

func (p *recordingProvider) Name() string { return "nexpay" }
func (p *recordingProvider) Collect(ctx context.Context, r payments.CollectRequest) (payments.CollectResult, error) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	return p.collect(ctx, r)
}
func (p *recordingProvider) Status(context.Context, string, string) (payments.StatusResult, error) {
	return payments.StatusResult{Status: payments.StatusPending}, nil
}

func TestStartTopup_PendingRowCommittedBeforeProviderCall(t *testing.T) {
	rp := &recordingProvider{}
	e := newEnv(t, func(o *payments.Options) { o.Providers[payments.ChannelMTNMoMo] = rp })
	userID, _ := e.customer()
	var seenStatus, seenAttempt string
	rp.collect = func(_ context.Context, r payments.CollectRequest) (payments.CollectResult, error) {
		// A separate pool connection only sees committed rows.
		require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT p.status, a.outcome FROM payments p
			JOIN payment_attempts a ON a.payment_id = p.id WHERE p.reference = $1`, r.Reference).Scan(&seenStatus, &seenAttempt))
		assert.Equal(t, r.Reference, r.IdempotencyKey, "the reference is the provider idempotency key")
		assert.Equal(t, "+250788123456", r.Phone)
		assert.NotContains(t, r.Description, "788", "no personal data in the description")
		return payments.CollectResult{ProviderRef: "prov-1", Status: payments.StatusPending}, nil
	}
	p := e.start(userID, 5000, phoneMTN)
	assert.Equal(t, "pending", seenStatus, "the pending row was committed before the call")
	assert.Equal(t, "submitting", seenAttempt)
	assert.Equal(t, "prov-1", p.ProviderRef)
	var outcome string
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT outcome FROM payment_attempts WHERE payment_id = $1`, p.ID).Scan(&outcome))
	assert.Equal(t, "accepted", outcome)
}

var referenceRe = regexp.MustCompile(`^EBC-[A-Z2-7]{10}$`)

func TestStartTopup_SendsNexPayRequest(t *testing.T) {
	e := newEnv(t)
	userID, _ := e.customer()
	p, err := e.svc.StartTopup(e.ctx, payments.StartTopupInput{
		UserID: userID, AmountRWF: 5000, Channel: payments.ChannelMTNMoMo, Phone: "+250 788 123 456", IdempotencyKey: "abc"})
	require.NoError(t, err)
	assert.Regexp(t, referenceRe, p.Reference)
	assert.Equal(t, "+250788123456", p.Phone, "normalised once to E.164")
	assert.Equal(t, payments.StatusPending, p.Status)
	assert.NotEmpty(t, p.ProviderRef)

	reqs := e.fake.Requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, p.Reference, reqs[0].Header.Get("Idempotency-Key"))
	var body map[string]any
	require.NoError(t, json.Unmarshal(reqs[0].Body, &body))
	assert.Equal(t, "250788123456", body["phone"], "NexPay's format")
	assert.Equal(t, p.Reference, body["reference"])
	assert.EqualValues(t, 5000, body["amount"])
	assert.NotContains(t, body, "callback_url", "the webhook URL lives in the NexPay console")
	assert.NotContains(t, body["description"], "788")
}

func TestPendingNeverCreditsWallet(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	p := e.start(userID, 5000, phoneMTN)
	assert.Equal(t, payments.StatusPending, p.Status)
	e.apply(p.Reference, payments.StatusPending, 5000)
	h, body := e.fake.SignedWebhook("payment.processing", e.fakeTx(p.Reference)) // still PENDING
	_, err := e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, body)
	require.NoError(t, err)
	assert.Zero(t, e.balance(walletID))
	assert.Zero(t, e.deposits(p.ID))
}

func TestStartTopup_IdempotencyKey(t *testing.T) {
	e := newEnv(t)
	userID, _ := e.customer()
	in := payments.StartTopupInput{UserID: userID, AmountRWF: 5000, Channel: payments.ChannelMTNMoMo, Phone: phoneMTN, IdempotencyKey: "tap-1"}
	p1, err := e.svc.StartTopup(e.ctx, in)
	require.NoError(t, err)
	p2, err := e.svc.StartTopup(e.ctx, in)
	require.NoError(t, err)
	assert.Equal(t, p1.ID, p2.ID, "same key and body: the same payment")
	assert.Equal(t, 1, e.posts(), "and no second provider call")
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM payments`))

	in2 := in
	in2.Phone = "+250788123456" // another spelling of the same number is the same body
	p3, err := e.svc.StartTopup(e.ctx, in2)
	require.NoError(t, err)
	assert.Equal(t, p1.ID, p3.ID)

	for name, mut := range map[string]func(*payments.StartTopupInput){
		"amount":  func(i *payments.StartTopupInput) { i.AmountRWF = 6000 },
		"phone":   func(i *payments.StartTopupInput) { i.Phone = "0788999888" },
		"channel": func(i *payments.StartTopupInput) { i.Channel = payments.ChannelAirtelMoney; i.Phone = "0728123456" },
	} {
		other := in
		mut(&other)
		_, err := e.svc.StartTopup(e.ctx, other)
		if name == "channel" {
			// airtel is refused before the key is looked at (no provider)
			require.Error(t, err)
			continue
		}
		require.ErrorIs(t, err, payments.ErrIdempotencyConflict, name)
	}

	// The key is scoped to the user: another customer's same key is a new payment.
	other, _ := e.customer()
	in.UserID = other
	p4, err := e.svc.StartTopup(e.ctx, in)
	require.NoError(t, err)
	assert.NotEqual(t, p1.ID, p4.ID)

	in.IdempotencyKey = ""
	_, err = e.svc.StartTopup(e.ctx, in)
	require.ErrorIs(t, err, payments.ErrIdempotencyKeyRequired)
	in.IdempotencyKey = strings.Repeat("k", 129)
	_, err = e.svc.StartTopup(e.ctx, in)
	require.ErrorIs(t, err, payments.ErrInvalidIdempotencyKey)
	in.IdempotencyKey = "bad\nkey"
	_, err = e.svc.StartTopup(e.ctx, in)
	require.ErrorIs(t, err, payments.ErrInvalidIdempotencyKey)
}

func TestStartTopup_ConcurrentSameKeyOneRow(t *testing.T) {
	e := newEnv(t)
	userID, _ := e.customer()
	in := payments.StartTopupInput{UserID: userID, AmountRWF: 5000, Channel: payments.ChannelMTNMoMo, Phone: phoneMTN, IdempotencyKey: "double-tap"}
	const n = 10
	ids := make([]uuid.UUID, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := e.svc.StartTopup(e.ctx, in)
			ids[i], errs[i] = p.ID, err
		}()
	}
	wg.Wait()
	for i := range n {
		require.NoError(t, errs[i])
		assert.Equal(t, ids[0], ids[i])
	}
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM payments`))
	assert.Equal(t, 1, e.posts(), "one provider call")
}

func TestStartTopup_RejectedAtSubmissionIsFailed(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	p := e.start(userID, 5000, phoneRejected)
	assert.Equal(t, payments.StatusFailed, p.Status)
	assert.Equal(t, "payer_not_found", p.FailureCode)
	assert.Zero(t, e.balance(walletID))
}

func TestStartTopup_AmbiguousStaysPending(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	e.fake.DropNext(3) // every attempt loses its answer
	p := e.start(userID, 5000, phoneMTN)
	st, fc, ref := e.row(p.ID)
	assert.Equal(t, "pending", st, "an ambiguous error is never a refusal")
	assert.Empty(t, fc)
	assert.Nil(t, ref)
	var outcome string
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT outcome FROM payment_attempts WHERE payment_id = $1`, p.ID).Scan(&outcome))
	assert.Equal(t, "ambiguous", outcome)

	// The reconciler re-submits with the same reference and key.
	e.clk.Advance(61e9)
	checked, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, checked)
	_, _, ref = e.row(p.ID)
	require.NotNil(t, ref, "the replayed answer gives the provider reference")
	e.settle(p.Reference, "")
	e.clk.Advance(61e9)
	_, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	st, _, _ = e.row(p.ID)
	assert.Equal(t, "successful", st)
	assert.EqualValues(t, 5000, e.balance(walletID))
	assert.Len(t, e.fake.Transactions(), 1, "never a second collection")
}

func TestStartTopup_HeldInProgressResolvedByReconcile(t *testing.T) {
	ref := "EBC-ABCDEFGH23"
	e := newEnv(t, withReference(ref))
	userID, walletID := e.customer()
	e.fake.HoldInProgress(ref) // NexPay creates it but the answer is lost; retries get 409 in progress
	p := e.start(userID, 5000, phoneOK)
	assert.Equal(t, payments.StatusPending, p.Status)
	assert.Empty(t, p.ProviderRef)
	require.Len(t, e.fake.Transactions(), 1, "NexPay did create it")

	e.clk.Advance(61e9)
	_, err := e.svc.Reconcile(e.ctx) // still in progress: stays pending
	require.NoError(t, err)
	st, _, _ := e.row(p.ID)
	assert.Equal(t, "pending", st)

	e.fake.ReleaseInProgress(ref)
	e.settle(ref, "")
	e.clk.Advance(61e9)
	_, err = e.svc.Reconcile(e.ctx) // the replayed 201 gives the id, then the status is read
	require.NoError(t, err)
	_, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	st, _, _ = e.row(p.ID)
	assert.Equal(t, "successful", st)
	assert.EqualValues(t, 5000, e.balance(walletID))
	assert.Len(t, e.fake.Transactions(), 1)
}

func TestStartTopup_DefinitiveRefusalIsFailed(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	e.fake.FailNext(1, 422)
	p := e.start(userID, 5000, phoneMTN)
	assert.Equal(t, payments.StatusFailed, p.Status)
	assert.Equal(t, "fault", p.FailureCode)
	assert.Zero(t, e.balance(walletID))
	var outcome string
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT outcome FROM payment_attempts WHERE payment_id = $1`, p.ID).Scan(&outcome))
	assert.Equal(t, "rejected", outcome)
}

func TestMTNChannelRejectsAirtelAndForeignNumbers(t *testing.T) {
	e := newEnv(t)
	userID, _ := e.customer()
	for _, ph := range []string{"0728123456", "+250738123456", "+254712345678", "+14155550123", "garbage", ""} {
		_, err := e.svc.StartTopup(e.ctx, payments.StartTopupInput{
			UserID: userID, AmountRWF: 5000, Channel: payments.ChannelMTNMoMo, Phone: ph, IdempotencyKey: uuid.NewString()})
		require.ErrorIs(t, err, payments.ErrInvalidPhone, ph)
	}
	for _, ph := range []string{"0788123456", "788123456", "250788123456", "+250 788 123 456", "0798123456"} {
		_, err := e.svc.StartTopup(e.ctx, payments.StartTopupInput{
			UserID: userID, AmountRWF: 5000, Channel: payments.ChannelMTNMoMo, Phone: ph, IdempotencyKey: uuid.NewString()})
		require.NoError(t, err, ph)
	}
	assert.Equal(t, 5, e.posts())
}

func TestAirtelWithoutIntouchPayIs422ChannelUnavailable(t *testing.T) {
	e := newEnv(t)
	userID, _ := e.customer()
	_, err := e.svc.StartTopup(e.ctx, payments.StartTopupInput{
		UserID: userID, AmountRWF: 5000, Channel: payments.ChannelAirtelMoney, Phone: "0728123456", IdempotencyKey: "a"})
	require.ErrorIs(t, err, payments.ErrChannelUnavailable)
	_, err = e.svc.StartTopup(e.ctx, payments.StartTopupInput{
		UserID: userID, AmountRWF: 5000, Channel: "bitcoin", Phone: phoneMTN, IdempotencyKey: "b"})
	require.ErrorIs(t, err, payments.ErrInvalidChannel)
	assert.Zero(t, e.count(`SELECT count(*) FROM payments`))
}

func TestStartTopup_ProviderErrorsAreClassified(t *testing.T) {
	rp := &recordingProvider{collect: func(context.Context, payments.CollectRequest) (payments.CollectResult, error) {
		return payments.CollectResult{}, errors.New("something odd")
	}}
	e := newEnv(t, withProvider(payments.ChannelMTNMoMo, rp))
	userID, _ := e.customer()
	p := e.start(userID, 5000, phoneMTN)
	assert.Equal(t, payments.StatusPending, p.Status, "an unclassified error may hide a created payment: ambiguous")
}
