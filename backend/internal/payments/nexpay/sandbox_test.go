package nexpay_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/payments/nexpay"
)

func newRecorderServer(t *testing.T, fn func(r *http.Request, body []byte)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		fn(r, b)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestSandboxNumbers plays NexPay's five sandbox numbers through the real
// client (signed requests) and the fake: create, settle, read back.
func TestSandboxNumbers(t *testing.T) {
	for _, tc := range []struct {
		phone, atCreate, final, failure string
	}{
		{"250780000001", "PENDING", "SUCCESSFUL", ""},
		{"250780000002", "PENDING", "FAILED", "payer_declined"},
		{"250780000003", "PENDING", "EXPIRED", "timeout"},
		{"250780000004", "PENDING", "FAILED", "insufficient_funds"},
		// NexPay's sandbox rejects …05 at submit: the POST already answers FAILED.
		{"250780000005", "FAILED", "FAILED", "payer_not_found"},
	} {
		t.Run(tc.phone, func(t *testing.T) {
			h := newHarness(t)
			ctx := context.Background()
			created, err := h.cli.CreatePayment(ctx, payment(tc.phone, "EBC-"+tc.phone))
			require.NoError(t, err)
			assert.Equal(t, tc.atCreate, created.Status)
			assert.Equal(t, int64(10000), created.Amount)

			if tc.atCreate == "PENDING" {
				// PENDING until settled.
				got, err := h.cli.GetPayment(ctx, created.ID)
				require.NoError(t, err)
				assert.Equal(t, "PENDING", got.Status)
				assert.Empty(t, got.FailureCode)
			}

			settled, err := h.fake.Settle(created.ID, "")
			require.NoError(t, err)
			want := nexpay.Transaction{ID: created.ID, Reference: "EBC-" + tc.phone, Status: tc.final, FailureCode: tc.failure, Amount: 10000}
			assert.Equal(t, want, settled)
			got, err := h.cli.GetPayment(ctx, created.ID)
			require.NoError(t, err)
			assert.Equal(t, want, got)

			// The webhook for the outcome verifies with the client.
			hdr, body := h.fake.SignedWebhook("", got)
			assert.True(t, h.cli.VerifyWebhook(ctx, hdr.Get("X-NexPay-Timestamp"), hdr.Get("X-NexPay-Signature"), body))
		})
	}
}

func TestSandbox_LateApprovalAfterExpiry(t *testing.T) {
	h := newHarness(t)
	created, err := h.cli.CreatePayment(context.Background(), payment("250780000003", "EBC-late"))
	require.NoError(t, err)
	tx, err := h.fake.Settle(created.ID, "")
	require.NoError(t, err)
	assert.Equal(t, "EXPIRED", tx.Status)
	tx, err = h.fake.Settle(created.ID, "SUCCESSFUL")
	require.NoError(t, err)
	assert.Equal(t, "SUCCESSFUL", tx.Status)
	assert.Empty(t, tx.FailureCode)

	_, err = h.fake.Settle("unknown", "")
	assert.Error(t, err)
}
