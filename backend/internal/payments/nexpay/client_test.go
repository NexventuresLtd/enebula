package nexpay_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/payments/nexpay"
	"github.com/enebula/charge/internal/payments/nexpay/nexpaytest"
)

// sleepRecorder replaces the client's wait: it records each delay and moves
// the fake clock past it (so the next attempt has a new timestamp), never
// really sleeping.
type sleepRecorder struct {
	mu     sync.Mutex
	clk    *clock.Fake
	delays []time.Duration
}

func (r *sleepRecorder) sleep(_ context.Context, d time.Duration) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.delays = append(r.delays, d)
	if r.clk != nil {
		r.clk.Advance(d + time.Second)
	}
	return nil
}

func (r *sleepRecorder) got() []time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]time.Duration(nil), r.delays...)
}

// harness is a fake NexPay and a client signing with the key registered there.
type harness struct {
	fake  *nexpaytest.Server
	cli   *nexpay.Client
	clk   *clock.Fake
	sleep *sleepRecorder
}

func newHarness(t *testing.T, opts ...nexpay.Option) harness {
	t.Helper()
	clk := clock.NewFake(time.Now().UTC().Truncate(time.Second))
	fake := nexpaytest.New(t, nexpaytest.WithClock(clk))
	rec := &sleepRecorder{clk: clk}
	all := append([]nexpay.Option{nexpay.WithSleep(rec.sleep), nexpay.WithRand(func() float64 { return 0.5 })}, opts...)
	cli, err := nexpay.NewClient(fake.ClientConfig(), nil, clk, all...)
	require.NoError(t, err)
	return harness{fake: fake, cli: cli, clk: clk, sleep: rec}
}

func payment(phone, ref string) nexpay.CreatePaymentInput {
	return nexpay.CreatePaymentInput{AmountRWF: 10000, Phone: phone, Reference: ref, IdempotencyKey: "idem-" + ref}
}

func posts(reqs []nexpaytest.Request) []nexpaytest.Request {
	var out []nexpaytest.Request
	for _, r := range reqs {
		if r.Method == http.MethodPost {
			out = append(out, r)
		}
	}
	return out
}

func asNexPayError(t *testing.T, err error) *nexpay.Error {
	t.Helper()
	require.Error(t, err)
	var ne *nexpay.Error
	require.True(t, errors.As(err, &ne), "want *nexpay.Error, got %T: %v", err, err)
	return ne
}

func TestCreatePayment_BodyBytesSentAreTheBytesSigned(t *testing.T) {
	h := newHarness(t)
	tx, err := h.cli.CreatePayment(context.Background(), nexpay.CreatePaymentInput{
		AmountRWF: 10000, Phone: "250780000001", Reference: "ORDER-10001", IdempotencyKey: vectorIdempotencyKey,
	})
	require.NoError(t, err)
	assert.Equal(t, "PENDING", tx.Status)
	assert.Equal(t, "ORDER-10001", tx.Reference)
	assert.Equal(t, int64(10000), tx.Amount)
	assert.NotEmpty(t, tx.ID)

	reqs := h.fake.Requests()
	require.Len(t, reqs, 1)
	r := reqs[0]
	// Exactly the published vector's body: compact, field order amount, phone, reference.
	assert.Equal(t, vectorBody, string(r.Body))
	assert.Equal(t, "/api/v1/payments", r.Target)
	assert.Equal(t, vectorIdempotencyKey, r.Header.Get("Idempotency-Key"))
	assert.Equal(t, h.fake.ClientKeyID(), r.Header.Get("X-NexPay-Key"))
	assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
	assert.Empty(t, r.Header.Get("Authorization"))

	// Independently: the signature covers exactly these bytes.
	msg := nexpay.SigningString("POST", r.Target, r.Header.Get("X-NexPay-Timestamp"), r.Header.Get("X-NexPay-Nonce"),
		r.Header.Get("Idempotency-Key"), r.Body)
	sig, err := base64.StdEncoding.DecodeString(r.Header.Get("X-NexPay-Signature"))
	require.NoError(t, err)
	assert.True(t, ed25519.Verify(h.fake.ClientPublicKey(), []byte(msg), sig))
}

func TestCreatePayment_FieldOrderNoHTMLEscapingAndTruncation(t *testing.T) {
	h := newHarness(t)
	desc := "Top-up <Enebula> & \"charge\" " + strings.Repeat("é", 200)
	_, err := h.cli.CreatePayment(context.Background(), nexpay.CreatePaymentInput{
		AmountRWF: 5000, Phone: "250780000001", Reference: "EBC-1", Description: desc,
		CallbackURL: "https://example.test/cb?a=1&b=2", IdempotencyKey: "k1",
	})
	require.NoError(t, err)
	body := string(h.fake.Requests()[0].Body)
	want160 := []rune(desc)[:160]
	var enc bytes.Buffer
	e := json.NewEncoder(&enc)
	e.SetEscapeHTML(false)
	require.NoError(t, e.Encode(string(want160)))
	wantDesc := bytes.TrimSpace(enc.Bytes())
	assert.Equal(t, `{"amount":5000,"phone":"250780000001","reference":"EBC-1","description":`+string(wantDesc)+
		`,"callback_url":"https://example.test/cb?a=1&b=2"}`, body)
	assert.Contains(t, body, "<Enebula> & ")
	assert.NotContains(t, body, `\u003c`)
	assert.NotContains(t, body, `\u003e`)
	assert.NotContains(t, body, `\u0026`)
}

func TestCreatePayment_Validation(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	cases := map[string]nexpay.CreatePaymentInput{
		"zero amount":     {AmountRWF: 0, Phone: "250780000001", Reference: "r", IdempotencyKey: "k"},
		"negative amount": {AmountRWF: -5, Phone: "250780000001", Reference: "r", IdempotencyKey: "k"},
		"no phone":        {AmountRWF: 5, Reference: "r", IdempotencyKey: "k"},
		"no reference":    {AmountRWF: 5, Phone: "250780000001", IdempotencyKey: "k"},
		"key too long":    {AmountRWF: 5, Phone: "250780000001", Reference: "r", IdempotencyKey: strings.Repeat("k", 256)},
		"key with LF":     {AmountRWF: 5, Phone: "250780000001", Reference: "r", IdempotencyKey: "a\nb"},
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := h.cli.CreatePayment(ctx, in)
			require.Error(t, err)
			assert.ErrorIs(t, err, nexpay.ErrValidation)
			var ve *nexpay.ValidationError
			assert.ErrorAs(t, err, &ve)
		})
	}
	assert.Empty(t, h.fake.Requests(), "validation happens before any network I/O")

	// 255 bytes is the limit, inclusive.
	in := payment("250780000001", "EBC-255")
	in.IdempotencyKey = strings.Repeat("k", 255)
	_, err := h.cli.CreatePayment(ctx, in)
	require.NoError(t, err)
}

func TestPostWithoutIdempotencyKeyRejected(t *testing.T) {
	h := newHarness(t)
	in := payment("250780000001", "EBC-1")
	in.IdempotencyKey = ""
	_, err := h.cli.CreatePayment(context.Background(), in)
	require.Error(t, err)
	assert.ErrorIs(t, err, nexpay.ErrValidation)
	assert.Empty(t, h.fake.Requests())
}

func TestGetPayment_SignsEscapedPathWithEmptyIdempotencyLine(t *testing.T) {
	h := newHarness(t)
	_, err := h.cli.GetPayment(context.Background(), "tx/with space?x")
	ne := asNexPayError(t, err)
	// The fake verified the signature (else 401): it is an honest 404.
	assert.Equal(t, http.StatusNotFound, ne.Status)
	assert.Equal(t, "not_found", ne.Code)

	reqs := h.fake.Requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, "/api/v1/payments/tx%2Fwith%20space%3Fx", reqs[0].Target)
	assert.Empty(t, reqs[0].Body)
	assert.Empty(t, reqs[0].Header.Get("Idempotency-Key"))

	_, err = h.cli.GetPayment(context.Background(), "")
	assert.ErrorIs(t, err, nexpay.ErrValidation)
}

func TestGetPayment_ReturnsCurrentTransaction(t *testing.T) {
	h := newHarness(t)
	created, err := h.cli.CreatePayment(context.Background(), payment("250780000002", "EBC-get"))
	require.NoError(t, err)
	_, err = h.fake.Settle(created.ID, "")
	require.NoError(t, err)
	got, err := h.cli.GetPayment(context.Background(), created.ID)
	require.NoError(t, err)
	assert.Equal(t, nexpay.Transaction{ID: created.ID, Reference: "EBC-get", Status: "FAILED", FailureCode: "payer_declined", Amount: 10000}, got)
}

func TestRetries_ResignedSameIdempotencyKey(t *testing.T) {
	h := newHarness(t)
	h.fake.FailNext(2, http.StatusServiceUnavailable)
	tx, err := h.cli.CreatePayment(context.Background(), payment("250780000001", "EBC-retry"))
	require.NoError(t, err)
	assert.Equal(t, "PENDING", tx.Status)

	ps := posts(h.fake.Requests())
	require.Len(t, ps, 3)
	keys, nonces, stamps, sigs, bodies := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, r := range ps {
		keys[r.Header.Get("Idempotency-Key")] = true
		nonces[r.Header.Get("X-NexPay-Nonce")] = true
		stamps[r.Header.Get("X-NexPay-Timestamp")] = true
		sigs[r.Header.Get("X-NexPay-Signature")] = true
		bodies[string(r.Body)] = true
	}
	assert.Len(t, keys, 1, "same Idempotency-Key on every attempt")
	assert.Len(t, bodies, 1, "same body bytes on every attempt")
	assert.Len(t, nonces, 3, "a fresh nonce per attempt")
	assert.Len(t, stamps, 3, "a fresh timestamp per attempt")
	assert.Len(t, sigs, 3, "re-signed per attempt")
	assert.Len(t, h.fake.Transactions(), 1)
}

func TestRetries_429And5xxRetriedThreeAttemptsThenAmbiguous(t *testing.T) {
	for _, status := range []int{429, 500, 502, 503, 504} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			h := newHarness(t)
			h.fake.FailNext(3, status)
			_, err := h.cli.CreatePayment(context.Background(), payment("250780000001", "EBC-x"))
			ne := asNexPayError(t, err)
			assert.Equal(t, status, ne.Status)
			assert.True(t, ne.Ambiguous())
			assert.Len(t, posts(h.fake.Requests()), 3, "3 attempts total")
			assert.Len(t, h.sleep.got(), 2, "a wait between attempts, none after the last")
		})
	}
}

func TestNo4xxRetry(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 409, 422} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			h := newHarness(t)
			h.fake.FailNext(1, status)
			_, err := h.cli.CreatePayment(context.Background(), payment("250780000001", "EBC-4xx"))
			ne := asNexPayError(t, err)
			assert.Equal(t, status, ne.Status)
			assert.False(t, ne.Ambiguous())
			assert.Len(t, posts(h.fake.Requests()), 1)
			assert.Empty(t, h.sleep.got())
		})
	}
}

func TestRetryDelay_BackoffPlusJitter(t *testing.T) {
	for _, tc := range []struct {
		rand float64
		want []time.Duration
	}{
		{0, []time.Duration{500 * time.Millisecond, time.Second}},
		{0.5, []time.Duration{750 * time.Millisecond, 1500 * time.Millisecond}},
		{0.999, []time.Duration{999500 * time.Microsecond, 1999 * time.Millisecond}},
	} {
		h := newHarness(t, nexpay.WithRand(func() float64 { return tc.rand }))
		h.fake.FailNext(3, http.StatusBadGateway)
		_, err := h.cli.CreatePayment(context.Background(), payment("250780000001", "EBC-d"))
		require.Error(t, err)
		assert.Equal(t, tc.want, h.sleep.got(), "rand=%v", tc.rand)
	}
}

// retryAfterServer answers 503 with the given Retry-After header every time.
func retryAfterServer(t *testing.T, retryAfter string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"code":"unavailable","message":"down","request_id":"req_9"}}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func plainConfig(t *testing.T, baseURL string) nexpay.Config {
	t.Helper()
	return nexpay.Config{BaseURL: baseURL, KeyID: "pk_test_plain", PrivateKey: pkcs8PEM(t, vectorKey(t))}
}

func TestRetryDelay_HonoursRetryAfterCappedAt4s(t *testing.T) {
	for _, tc := range []struct {
		header string
		want   time.Duration
	}{
		{"2", 2 * time.Second},
		{"10", 4 * time.Second},
		{"0", 0},
		{"1.5", 1500 * time.Millisecond},
		{"-3", 500 * time.Millisecond}, // invalid: backoff (rand 0)
		{"Wed, 21 Oct 2026 07:28:00 GMT", 500 * time.Millisecond},
		{"99999999999", 4 * time.Second}, // no Duration overflow
		{"1e30", 4 * time.Second},
	} {
		srv := retryAfterServer(t, tc.header)
		rec := &sleepRecorder{}
		cli, err := nexpay.NewClient(plainConfig(t, srv.URL), nil, clock.Real,
			nexpay.WithSleep(rec.sleep), nexpay.WithRand(func() float64 { return 0 }))
		require.NoError(t, err)
		_, err = cli.CreatePayment(context.Background(), payment("250780000001", "EBC-ra"))
		ne := asNexPayError(t, err)
		assert.Equal(t, "unavailable", ne.Code)
		assert.Equal(t, "req_9", ne.RequestID)
		got := rec.got()
		require.Len(t, got, 2, tc.header)
		assert.Equal(t, tc.want, got[0], "Retry-After %q", tc.header)
	}
}

func TestRetry_ContextCancelledDuringWaitReturnsPromptly(t *testing.T) {
	srv := retryAfterServer(t, "4")
	cli, err := nexpay.NewClient(plainConfig(t, srv.URL), nil, clock.Real) // real sleep
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	_, err = cli.CreatePayment(ctx, payment("250780000001", "EBC-c"))
	require.Error(t, err)
	assert.Less(t, time.Since(start), 2*time.Second, "the 4 s wait was abandoned")
	ne := asNexPayError(t, err)
	assert.True(t, ne.Ambiguous())
}

func TestNetworkError_IsAmbiguous(t *testing.T) {
	h := newHarness(t)
	h.fake.DropNext(3)
	_, err := h.cli.CreatePayment(context.Background(), payment("250780000001", "EBC-net"))
	ne := asNexPayError(t, err)
	assert.Equal(t, 0, ne.Status)
	assert.Equal(t, "network_error", ne.Code)
	assert.True(t, ne.Ambiguous())
	assert.Len(t, posts(h.fake.Requests()), 3)
	host := strings.TrimPrefix(h.fake.URL(), "http://")
	assert.NotContains(t, ne.Error(), host, "never the URL")
	assert.NotContains(t, ne.Message, "/api/v1")

	// Connection refused: also network_error, also ambiguous-by-status.
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	cli, err := nexpay.NewClient(plainConfig(t, url), nil, clock.Real,
		nexpay.WithSleep(func(context.Context, time.Duration) error { return nil }))
	require.NoError(t, err)
	_, err = cli.GetPayment(context.Background(), "x")
	ne = asNexPayError(t, err)
	assert.Equal(t, "network_error", ne.Code)
	assert.NotContains(t, ne.Error(), strings.TrimPrefix(url, "http://"))
}

// A POST whose connection is closed after NexPay read it must never be
// re-sent by net/http's own transport retry with the SAME nonce (NexPay would
// answer 401 replay, hiding that the payment may exist). Our retry re-signs.
func TestDroppedPost_NotSilentlyResentWithSameNonce(t *testing.T) {
	h := newHarness(t)
	// Warm a keep-alive connection so the POST runs on a reused one.
	_, err := h.cli.GetPayment(context.Background(), "warm")
	require.Error(t, err)
	h.fake.DropNext(1)
	_, err = h.cli.CreatePayment(context.Background(), payment("250780000001", "EBC-drop"))
	require.NoError(t, err)
	ps := posts(h.fake.Requests())
	require.Len(t, ps, 2)
	assert.NotEqual(t, ps[0].Header.Get("X-NexPay-Nonce"), ps[1].Header.Get("X-NexPay-Nonce"))
}

func TestError_ParsingAndAmbiguity(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-Id", "hdr_req")
		if strings.HasSuffix(r.URL.Path, "/plain") {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte("<html>nope</html>"))
			return
		}
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":"duplicate_reference","message":"A transaction with this reference already exists.","request_id":"req_1"}}`))
	}))
	t.Cleanup(srv.Close)
	cli, err := nexpay.NewClient(plainConfig(t, srv.URL), nil, clock.Real)
	require.NoError(t, err)

	_, err = cli.GetPayment(context.Background(), "x")
	ne := asNexPayError(t, err)
	assert.Equal(t, nexpay.Error{Status: 409, Code: "duplicate_reference", Message: "A transaction with this reference already exists.", RequestID: "req_1"}, *ne)
	assert.Equal(t, "NexPay 409 duplicate_reference: A transaction with this reference already exists.", ne.Error())

	_, err = cli.GetPayment(context.Background(), "plain")
	ne = asNexPayError(t, err)
	assert.Equal(t, "unknown_error", ne.Code)
	assert.Equal(t, "hdr_req", ne.RequestID)
	assert.NotContains(t, ne.Error(), "html")

	for status, want := range map[int]bool{0: true, 400: false, 401: false, 404: false, 409: false, 422: false, 429: true, 500: true, 503: true} {
		assert.Equal(t, want, nexpay.Error{Status: status}.Ambiguous(), "status %d", status)
	}
}

func TestInvalidResponse(t *testing.T) {
	for name, body := range map[string]string{
		"not json":          "OK",
		"array":             `[1,2]`,
		"fractional amount": `{"id":"t1","status":"PENDING","reference":"r","amount":100.5}`,
		"string amount":     `{"id":"t1","status":"PENDING","reference":"r","amount":"100"}`,
		"exponent amount":   `{"id":"t1","status":"PENDING","reference":"r","amount":1e3}`,
		"no id":             `{"status":"PENDING","reference":"r","amount":100}`,
		"numeric status":    `{"id":"t1","status":5,"reference":"r","amount":100}`,
		"truncated":         `{"id":"t1","status":"PENDING","pad":"` + strings.Repeat("a", 2<<20) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(body))
			}))
			t.Cleanup(srv.Close)
			cli, err := nexpay.NewClient(plainConfig(t, srv.URL), nil, clock.Real)
			require.NoError(t, err)
			_, err = cli.CreatePayment(context.Background(), payment("250780000001", "EBC-inv"))
			ne := asNexPayError(t, err)
			assert.Equal(t, 201, ne.Status)
			assert.Equal(t, "invalid_response", ne.Code)
			assert.True(t, ne.Ambiguous(), "a 2xx means NexPay accepted it")
		})
	}
}

func TestSuccess_StatusReturnedRawAndNullsTolerated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":"t1","status":"PROCESSING","reference":"r","amount":7000,"failure_code":null,"phone":"250780000001"}`))
	}))
	t.Cleanup(srv.Close)
	cli, err := nexpay.NewClient(plainConfig(t, srv.URL+"/"), nil, clock.Real)
	require.NoError(t, err)
	tx, err := cli.GetPayment(context.Background(), "t1")
	require.NoError(t, err)
	assert.Equal(t, nexpay.Transaction{ID: "t1", Reference: "r", Status: "PROCESSING", Amount: 7000}, tx)
}

func TestPrivateKeyNeverInErrorsOrLogs(t *testing.T) {
	var logs bytes.Buffer
	logger := zerolog.New(&logs)
	priv := vectorKey(t)
	pemText := pkcs8PEM(t, priv)
	pemBody := pemBodyOf(pemText)

	clk := clock.NewFake(time.Now().UTC().Truncate(time.Second))
	fake := nexpaytest.New(t, nexpaytest.WithClock(clk), nexpaytest.WithClientKey("pk_test_vector", priv.Public().(ed25519.PublicKey)))
	cfg := nexpay.Config{BaseURL: fake.URL(), KeyID: "pk_test_vector", PrivateKey: pemText}
	cli, err := nexpay.NewClient(cfg, nil, clk, nexpay.WithLogger(logger),
		nexpay.WithSleep(func(context.Context, time.Duration) error { return nil }))
	require.NoError(t, err)

	var texts []string
	collect := func(err error) {
		if err != nil {
			texts = append(texts, err.Error(), strings.TrimSpace(func() string { b, _ := json.Marshal(err); return string(b) }()))
		}
	}
	ctx := context.Background()
	_, err = cli.CreatePayment(ctx, payment("250780000001", "EBC-ok"))
	require.NoError(t, err)
	fake.FailNext(3, 503)
	_, err = cli.CreatePayment(ctx, payment("250780000001", "EBC-503"))
	collect(err)
	fake.FailNext(1, 401)
	_, err = cli.CreatePayment(ctx, payment("250780000001", "EBC-401"))
	collect(err)
	fake.DropNext(3)
	_, err = cli.GetPayment(ctx, "x")
	collect(err)

	// Config errors: bad PEM, a PEM-looking value with no BEGIN treated as a path.
	_, err = nexpay.NewClient(nexpay.Config{BaseURL: fake.URL(), KeyID: "k", PrivateKey: "-----BEGIN PRIVATE KEY-----\nnot-a-key-SECRETBITS\n-----END PRIVATE KEY-----"}, nil, clk)
	collect(err)
	_, err = nexpay.NewClient(nexpay.Config{BaseURL: fake.URL(), KeyID: "k", PrivateKey: pemBody}, nil, clk)
	collect(err)
	texts = append(texts, logs.String(), cli.String(), fmtV(cli))
	require.NotEmpty(t, logs.String(), "failures are logged (status/code/request id)")

	var sigs []string
	for _, r := range fake.Requests() {
		sigs = append(sigs, r.Header.Get("X-NexPay-Signature"))
	}
	require.NotEmpty(t, sigs)
	for _, text := range texts {
		assert.NotContains(t, text, pemBody)
		for _, line := range strings.Split(pemBody, "\n") {
			if len(line) > 8 {
				assert.NotContains(t, text, line)
			}
		}
		assert.NotContains(t, text, vectorSeed)
		assert.NotContains(t, text, "SECRETBITS")
		assert.NotContains(t, text, "250780000001", "no phone numbers")
		for _, s := range sigs {
			assert.NotContains(t, text, s)
		}
	}
}
