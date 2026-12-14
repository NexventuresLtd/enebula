package nexpay_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/payments/nexpay"
	"github.com/enebula/charge/internal/payments/nexpay/nexpaytest"
)

func webhookKeyFetches(fake *nexpaytest.Server) int {
	n := 0
	for _, r := range fake.Requests() {
		if r.Method == http.MethodGet && r.Target == "/api/v1/webhook-public-key" {
			n++
		}
	}
	return n
}

func TestWebhookVector_ThroughClient(t *testing.T) {
	ts, err := strconv.ParseInt(vectorTimestamp, 10, 64)
	require.NoError(t, err)
	clk := clock.NewFake(time.Unix(ts, 0).UTC())
	cli, err := nexpay.NewClient(nexpay.Config{
		BaseURL: "http://127.0.0.1:1", KeyID: "pk_test_x", PrivateKey: pkcs8PEM(t, vectorKey(t)), WebhookKey: vectorPublic,
	}, nil, clk)
	require.NoError(t, err)
	ctx := context.Background()
	assert.True(t, cli.VerifyWebhook(ctx, vectorTimestamp, vectorWebhookSignature, []byte(vectorWebhookBody)))
	assert.False(t, cli.VerifyWebhook(ctx, vectorTimestamp, vectorWebhookSignature, []byte(vectorWebhookBody+" ")))
	assert.False(t, cli.VerifyWebhook(ctx, vectorTimestamp, "not base64!", []byte(vectorWebhookBody)))
}

func TestVerifyWebhook_StaleTimestamp(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC))
	fake := nexpaytest.New(t, nexpaytest.WithClock(clk))
	cfg := fake.ClientConfig()
	cfg.WebhookKey = fake.WebhookPublicKeyBase64()
	cli, err := nexpay.NewClient(cfg, nil, clk)
	require.NoError(t, err)
	ctx := context.Background()
	body := []byte(`{"id":"e1","type":"ping"}`)
	at := func(d time.Duration) string { return strconv.FormatInt(clk.Now().Add(d).Unix(), 10) }

	for d, want := range map[time.Duration]bool{
		0: true, -300 * time.Second: true, 300 * time.Second: true,
		-301 * time.Second: false, 301 * time.Second: false, -24 * time.Hour: false, 24 * time.Hour: false,
	} {
		ts := at(d)
		assert.Equal(t, want, cli.VerifyWebhook(ctx, ts, fake.SignWebhookBody(ts, body), body), "offset %s", d)
	}
	ts := at(0)
	sig := fake.SignWebhookBody(ts, body)
	for name, args := range map[string][2]string{
		"missing timestamp":     {"", sig},
		"non-numeric timestamp": {"soon", sig},
		"signed timestamp":      {"+" + ts, sig},
		"missing signature":     {ts, ""},
		"malformed signature":   {ts, "%%%not-base64%%%"},
		"short signature":       {ts, "AAAA"},
	} {
		assert.False(t, cli.VerifyWebhook(ctx, args[0], args[1], body), name)
	}
	assert.False(t, cli.VerifyWebhook(ctx, ts, sig, append(body, ' ')), "tampered body")
	assert.Zero(t, webhookKeyFetches(fake), "configured key: never fetched")
}

func TestVerifyWebhook_ConfiguredKeyIsAuthoritative(t *testing.T) {
	clk := clock.NewFake(time.Now().UTC())
	fake := nexpaytest.New(t, nexpaytest.WithClock(clk))
	cfg := fake.ClientConfig()
	cfg.WebhookKey = fake.WebhookPublicKeyBase64()
	cli, err := nexpay.NewClient(cfg, nil, clk)
	require.NoError(t, err)

	fake.RotateWebhookKey() // NexPay now signs with a key we were not configured with
	h, body := fake.SignedWebhook("", nexpay.Transaction{ID: "t1", Reference: "r", Status: "SUCCESSFUL", Amount: 5})
	for range 3 {
		assert.False(t, cli.VerifyWebhook(context.Background(), h.Get("X-NexPay-Timestamp"), h.Get("X-NexPay-Signature"), body))
		clk.Advance(2 * time.Minute)
	}
	assert.Zero(t, webhookKeyFetches(fake), "a configured key is never replaced by a fetched one")
}

func TestVerifyWebhook_FetchedKeyIsCached(t *testing.T) {
	clk := clock.NewFake(time.Now().UTC())
	fake := nexpaytest.New(t, nexpaytest.WithClock(clk))
	cli, err := nexpay.NewClient(fake.ClientConfig(), nil, clk)
	require.NoError(t, err)
	for i := range 3 {
		h, body := fake.SignedWebhook("payment.succeeded", nexpay.Transaction{ID: "t" + strconv.Itoa(i), Reference: "r", Status: "SUCCESSFUL", Amount: 5})
		assert.True(t, cli.VerifyWebhook(context.Background(), h.Get("X-NexPay-Timestamp"), h.Get("X-NexPay-Signature"), body))
	}
	assert.Equal(t, 1, webhookKeyFetches(fake))
	// The key fetch is a signed GET like every other call (the fake verified it).
	for _, r := range fake.Requests() {
		assert.NotEmpty(t, r.Header.Get("X-NexPay-Signature"))
	}
}

func TestVerifyWebhook_RefetchesKeyOnce(t *testing.T) {
	clk := clock.NewFake(time.Now().UTC())
	fake := nexpaytest.New(t, nexpaytest.WithClock(clk))
	cli, err := nexpay.NewClient(fake.ClientConfig(), nil, clk)
	require.NoError(t, err)
	ctx := context.Background()
	verify := func(h http.Header, body []byte) bool {
		return cli.VerifyWebhook(ctx, h.Get("X-NexPay-Timestamp"), h.Get("X-NexPay-Signature"), body)
	}
	tx := nexpay.Transaction{ID: "t1", Reference: "r", Status: "SUCCESSFUL", Amount: 5}

	h, body := fake.SignedWebhook("", tx)
	require.True(t, verify(h, body))
	require.Equal(t, 1, webhookKeyFetches(fake))

	// NexPay rotates its key: within the minute after the last fetch, no refetch.
	fake.RotateWebhookKey()
	clk.Advance(30 * time.Second)
	h, body = fake.SignedWebhook("", tx)
	assert.False(t, verify(h, body))
	assert.Equal(t, 1, webhookKeyFetches(fake), "at most one fetch per minute")

	// A minute on: one refetch, and the rotated key verifies.
	clk.Advance(31 * time.Second)
	h, body = fake.SignedWebhook("", tx)
	assert.True(t, verify(h, body))
	assert.Equal(t, 2, webhookKeyFetches(fake))
	assert.True(t, verify(h, body), "the new key is cached")
	assert.Equal(t, 2, webhookKeyFetches(fake))

	// Forged deliveries cannot make us hammer NexPay: a burst costs at most one fetch per minute.
	clk.Advance(61 * time.Second)
	for range 20 {
		assert.False(t, verify(h, append(body, ' ')))
	}
	assert.Equal(t, 3, webhookKeyFetches(fake), "one refetch for the whole burst")
}

func TestVerifyWebhook_ConcurrentSafe(t *testing.T) {
	clk := clock.NewFake(time.Now().UTC())
	fake := nexpaytest.New(t, nexpaytest.WithClock(clk))
	cli, err := nexpay.NewClient(fake.ClientConfig(), nil, clk)
	require.NoError(t, err)
	h, body := fake.SignedWebhook("", nexpay.Transaction{ID: "t1", Reference: "r", Status: "SUCCESSFUL", Amount: 5})
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			assert.True(t, cli.VerifyWebhook(context.Background(), h.Get("X-NexPay-Timestamp"), h.Get("X-NexPay-Signature"), body))
		})
	}
	wg.Wait()
	assert.Equal(t, 1, webhookKeyFetches(fake))
}

func TestSignedWebhook_EnvelopeVerifiesEndToEnd(t *testing.T) {
	h := newHarness(t)
	created, err := h.cli.CreatePayment(context.Background(), payment("250780000004", "EBC-wh"))
	require.NoError(t, err)
	settled, err := h.fake.Settle(created.ID, "")
	require.NoError(t, err)

	hdr, body := h.fake.SignedWebhook("", settled)
	assert.True(t, h.cli.VerifyWebhook(context.Background(), hdr.Get("X-NexPay-Timestamp"), hdr.Get("X-NexPay-Signature"), body))

	var env struct {
		ID   string `json:"id"`
		Type string `json:"type"`
		Data struct {
			ID          string  `json:"id"`
			Reference   string  `json:"reference"`
			Status      string  `json:"status"`
			Amount      int64   `json:"amount"`
			FailureCode *string `json:"failure_code"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(body, &env))
	assert.Equal(t, hdr.Get("X-NexPay-Event-Id"), env.ID)
	assert.NotEmpty(t, env.ID)
	assert.Equal(t, "payment.failed", env.Type)
	assert.Equal(t, "payment.failed", hdr.Get("X-NexPay-Event-Type"))
	assert.Equal(t, created.ID, env.Data.ID)
	assert.Equal(t, "EBC-wh", env.Data.Reference)
	assert.Equal(t, "FAILED", env.Data.Status)
	assert.Equal(t, int64(10000), env.Data.Amount)
	require.NotNil(t, env.Data.FailureCode)
	assert.Equal(t, "insufficient_funds", *env.Data.FailureCode)

	// Event types by status; explicit type wins.
	for status, want := range map[string]string{"SUCCESSFUL": "payment.succeeded", "EXPIRED": "payment.expired", "REFUNDED": "payment.refunded"} {
		hdr, body = h.fake.SignedWebhook("", nexpay.Transaction{ID: "t", Reference: "r", Status: status, Amount: 1})
		require.NoError(t, json.Unmarshal(body, &env))
		assert.Equal(t, want, env.Type)
		assert.Nil(t, env.Data.FailureCode, "null when empty")
	}
	hdr, _ = h.fake.SignedWebhook("ping", nexpay.Transaction{ID: "t", Status: "SUCCESSFUL"})
	assert.Equal(t, "ping", hdr.Get("X-NexPay-Event-Type"))
}

func TestDeliver_PostsSignedWebhook(t *testing.T) {
	h := newHarness(t)
	var got struct {
		hdr  http.Header
		body []byte
	}
	recv := newRecorderServer(t, func(r *http.Request, b []byte) { got.hdr, got.body = r.Header.Clone(), b })
	hdr, body := h.fake.SignedWebhook("", nexpay.Transaction{ID: "t1", Reference: "r", Status: "SUCCESSFUL", Amount: 5})
	res, err := h.fake.Deliver(context.Background(), recv.URL+"/api/v1/webhooks/nexpay", hdr, body)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())
	assert.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, body, got.body)
	assert.True(t, h.cli.VerifyWebhook(context.Background(), got.hdr.Get("X-NexPay-Timestamp"), got.hdr.Get("X-NexPay-Signature"), got.body))
	assert.Equal(t, hdr.Get("X-NexPay-Event-Id"), got.hdr.Get("X-NexPay-Event-Id"))
}
