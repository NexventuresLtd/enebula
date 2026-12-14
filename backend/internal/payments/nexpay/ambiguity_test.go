package nexpay_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/payments/nexpay"
	"github.com/enebula/charge/internal/payments/nexpay/nexpaytest"
)

// releasingHarness is a fake and a client whose wait between attempts releases
// the in-progress Idempotency-Key, so the next attempt gets NexPay's stored answer.
func releasingHarness(t *testing.T, key string) (*nexpaytest.Server, *nexpay.Client) {
	t.Helper()
	clk := clock.NewFake(time.Now().UTC().Truncate(time.Second))
	fake := nexpaytest.New(t, nexpaytest.WithClock(clk))
	cli, err := nexpay.NewClient(fake.ClientConfig(), nil, clk, nexpay.WithSleep(func(context.Context, time.Duration) error {
		fake.ReleaseInProgress(key)
		clk.Advance(2 * time.Second)
		return nil
	}))
	require.NoError(t, err)
	return fake, cli
}

// Attempt 1 is processed by NexPay but its answer is lost; attempt 2 (same
// key) finds it still processing: 409 request_in_progress must stay ambiguous.
func TestAmbiguity_LostAnswerThenRequestInProgress(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	in := payment("250780000001", "EBC-ip")
	h.fake.HoldInProgress(in.IdempotencyKey)

	_, err := h.cli.CreatePayment(ctx, in)
	ne := asNexPayError(t, err)
	assert.Equal(t, http.StatusConflict, ne.Status)
	assert.Equal(t, "request_in_progress", ne.Code)
	assert.True(t, ne.Ambiguous(), "the payment exists at NexPay")
	assert.Len(t, h.fake.Transactions(), 1)
	assert.Len(t, posts(h.fake.Requests()), 2, "409 in progress is not retried")

	// A new call whose FIRST answer is request_in_progress: ambiguous by itself.
	_, err = h.cli.CreatePayment(ctx, in)
	ne = asNexPayError(t, err)
	assert.Equal(t, "request_in_progress", ne.Code)
	assert.False(t, ne.PriorAttemptAmbiguous)
	assert.True(t, ne.Ambiguous())

	// Once NexPay finished, the same key answers the original transaction.
	h.fake.ReleaseInProgress(in.IdempotencyKey)
	tx, err := h.cli.CreatePayment(ctx, in)
	require.NoError(t, err)
	assert.Equal(t, h.fake.Transactions()[0].ID, tx.ID)
}

// A definitive-looking 4xx after an ambiguous attempt is still ambiguous: the
// first copy may have created the payment.
func TestAmbiguity_DefinitiveStatusAfterAmbiguousAttemptStaysAmbiguous(t *testing.T) {
	for name, setup := range map[string]func(f *nexpaytest.Server){
		"network then 401": func(f *nexpaytest.Server) { f.DropNext(1); f.FailNext(1, 401) },
		"network then 403": func(f *nexpaytest.Server) { f.DropNext(1); f.FailNext(1, 403) },
		"503 then 422":     func(f *nexpaytest.Server) { f.FailNext(1, 503); f.FailNext(1, 422) },
		"429 then 409":     func(f *nexpaytest.Server) { f.FailNext(1, 429); f.FailNext(1, 409) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			setup(h.fake)
			_, err := h.cli.CreatePayment(context.Background(), payment("250780000001", "EBC-amb"))
			ne := asNexPayError(t, err)
			assert.Less(t, ne.Status, 500)
			assert.NotEqual(t, 429, ne.Status)
			assert.True(t, ne.PriorAttemptAmbiguous)
			assert.True(t, ne.Ambiguous())
			assert.Len(t, posts(h.fake.Requests()), 2)
		})
	}
}

func TestAmbiguity_StoredReplayAfterLostAnswerIsDefinitive(t *testing.T) {
	ctx := context.Background()

	t.Run("original 201 PENDING", func(t *testing.T) {
		in := payment("250780000001", "EBC-r1")
		fake, cli := releasingHarness(t, in.IdempotencyKey)
		fake.HoldInProgress(in.IdempotencyKey)
		tx, err := cli.CreatePayment(ctx, in)
		require.NoError(t, err)
		require.Len(t, fake.Transactions(), 1)
		assert.Equal(t, fake.Transactions()[0].ID, tx.ID)
		assert.Equal(t, "PENDING", tx.Status)
	})

	t.Run("original 201 FAILED", func(t *testing.T) {
		in := payment("250780000005", "EBC-r5")
		fake, cli := releasingHarness(t, in.IdempotencyKey)
		fake.HoldInProgress(in.IdempotencyKey)
		tx, err := cli.CreatePayment(ctx, in)
		require.NoError(t, err)
		assert.Equal(t, "FAILED", tx.Status)
		assert.Equal(t, "payer_not_found", tx.FailureCode)
	})

	t.Run("original 409 duplicate_reference", func(t *testing.T) {
		first := payment("250780000001", "EBC-dup")
		second := first
		second.IdempotencyKey = "idem-other"
		fake, cli := releasingHarness(t, second.IdempotencyKey)
		_, err := cli.CreatePayment(ctx, first)
		require.NoError(t, err)

		fake.HoldInProgress(second.IdempotencyKey)
		_, err = cli.CreatePayment(ctx, second)
		ne := asNexPayError(t, err)
		assert.Equal(t, "duplicate_reference", ne.Code)
		assert.False(t, ne.PriorAttemptAmbiguous, "NexPay's stored answer is definitive")
		assert.False(t, ne.Ambiguous())
	})
}

func TestAmbiguity_FirstAttemptRefusalIsDefinitive(t *testing.T) {
	for _, status := range []int{400, 422} {
		h := newHarness(t)
		h.fake.FailNext(1, status)
		_, err := h.cli.CreatePayment(context.Background(), payment("250780000001", "EBC-def"))
		ne := asNexPayError(t, err)
		assert.False(t, ne.PriorAttemptAmbiguous)
		assert.False(t, ne.Ambiguous(), "status %d", status)
	}
}

func TestError_AmbiguousRules(t *testing.T) {
	for _, tc := range []struct {
		e    nexpay.Error
		want bool
	}{
		{nexpay.Error{Status: 409, Code: "request_in_progress"}, true},
		{nexpay.Error{Status: 409, Code: "duplicate_reference"}, false},
		{nexpay.Error{Status: 201, Code: "invalid_response"}, true},
		{nexpay.Error{Status: 200, Code: "invalid_response"}, true},
		{nexpay.Error{Status: 404, Code: "invalid_response"}, false},
		{nexpay.Error{Status: 401, Code: "bad_signature", PriorAttemptAmbiguous: true}, true},
	} {
		assert.Equal(t, tc.want, tc.e.Ambiguous(), fmt.Sprintf("%+v", tc.e))
	}
}

func TestConfig_FormattingHidesPrivateKey(t *testing.T) {
	pemText := pkcs8PEM(t, vectorKey(t))
	cfg := nexpay.Config{BaseURL: "http://x", KeyID: "pk_test_abc", PrivateKey: pemText, WebhookKey: vectorPublic}
	out := fmtV(cfg) + fmtV(&cfg) + fmt.Sprintf("%v", []nexpay.Config{cfg})
	body := pemBodyOf(pemText)
	assert.NotContains(t, out, body)
	for _, line := range strings.Split(body, "\n") {
		assert.NotContains(t, out, line)
	}
	assert.NotContains(t, out, "PRIVATE KEY")
	assert.Contains(t, out, "pk_test_abc")
}
