package nexpaytest_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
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

// rawClient signs requests by hand so the tests can break them on purpose.
type rawClient struct {
	t     *testing.T
	fake  *nexpaytest.Server
	clk   *clock.Fake
	priv  ed25519.PrivateKey
	keyID string
}

func newRaw(t *testing.T, opts ...nexpaytest.Option) rawClient {
	t.Helper()
	clk := clock.NewFake(time.Now().UTC().Truncate(time.Second))
	fake := nexpaytest.New(t, append([]nexpaytest.Option{nexpaytest.WithClock(clk)}, opts...)...)
	block, _ := pem.Decode([]byte(fake.ClientPrivateKeyPEM()))
	require.NotNil(t, block)
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	require.NoError(t, err)
	return rawClient{t: t, fake: fake, clk: clk, priv: key.(ed25519.PrivateKey), keyID: fake.ClientKeyID()}
}

type signed struct {
	method, target, ts, nonce, idem, keyID string
	body                                   []byte
	sigBody                                []byte // signed instead of body when set
}

func (c rawClient) do(s signed) (int, map[string]any, http.Header) {
	c.t.Helper()
	if s.ts == "" {
		s.ts = strconv.FormatInt(c.clk.Now().Unix(), 10)
	}
	if s.nonce == "" {
		n, err := nexpay.NewNonce()
		require.NoError(c.t, err)
		s.nonce = n
	}
	if s.keyID == "" {
		s.keyID = c.keyID
	}
	sb := s.body
	if s.sigBody != nil {
		sb = s.sigBody
	}
	sig := nexpay.Sign(c.priv, nexpay.SigningString(s.method, s.target, s.ts, s.nonce, s.idem, sb))
	req, err := http.NewRequest(s.method, c.fake.URL()+s.target, bytes.NewReader(s.body))
	require.NoError(c.t, err)
	req.Header.Set("X-NexPay-Key", s.keyID)
	req.Header.Set("X-NexPay-Timestamp", s.ts)
	req.Header.Set("X-NexPay-Nonce", s.nonce)
	req.Header.Set("X-NexPay-Signature", sig)
	if s.idem != "" {
		req.Header.Set("Idempotency-Key", s.idem)
	}
	res, err := http.DefaultClient.Do(req)
	require.NoError(c.t, err)
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(res.Body)
	require.NoError(c.t, err)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return res.StatusCode, out, res.Header
}

func errCode(m map[string]any) string {
	e, _ := m["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

const payBody = `{"amount":10000,"phone":"250780000001","reference":"EBC-A"}`

func TestFake_VerifiesSignatures(t *testing.T) {
	c := newRaw(t)
	post := signed{method: "POST", target: "/api/v1/payments", idem: "k1", body: []byte(payBody)}

	bad := post
	bad.keyID = "pk_test_nobody"
	st, body, _ := c.do(bad)
	assert.Equal(t, 401, st)
	assert.Equal(t, "unknown_key", errCode(body))

	stale := post
	stale.ts = strconv.FormatInt(c.clk.Now().Add(-301*time.Second).Unix(), 10)
	st, body, _ = c.do(stale)
	assert.Equal(t, 401, st)
	assert.Equal(t, "stale_timestamp", errCode(body))
	future := post
	future.ts = strconv.FormatInt(c.clk.Now().Add(301*time.Second).Unix(), 10)
	st, body, _ = c.do(future)
	assert.Equal(t, "stale_timestamp", errCode(body))

	tampered := post
	tampered.sigBody = []byte(`{"amount":1,"phone":"250780000001","reference":"EBC-A"}`)
	st, body, _ = c.do(tampered)
	assert.Equal(t, 401, st)
	assert.Equal(t, "bad_signature", errCode(body))

	// A different target than the one signed fails too (signs path+query exactly).
	wrongTarget := signed{method: "GET", target: "/api/v1/payments/x?expand=fees"}
	ts := strconv.FormatInt(c.clk.Now().Unix(), 10)
	nonce, _ := nexpay.NewNonce()
	sig := nexpay.Sign(c.priv, nexpay.SigningString("GET", "/api/v1/payments/x", ts, nonce, "", nil))
	req, _ := http.NewRequest("GET", c.fake.URL()+wrongTarget.target, nil)
	req.Header.Set("X-NexPay-Key", c.keyID)
	req.Header.Set("X-NexPay-Timestamp", ts)
	req.Header.Set("X-NexPay-Nonce", nonce)
	req.Header.Set("X-NexPay-Signature", sig)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = res.Body.Close()
	assert.Equal(t, 401, res.StatusCode)

	badNonce := post
	badNonce.nonce = "short"
	st, body, _ = c.do(badNonce)
	assert.Equal(t, "bad_signature", errCode(body))

	st, _, _ = c.do(post)
	assert.Equal(t, 201, st)
	assert.Len(t, c.fake.Transactions(), 1)
}

func TestFake_RejectsReplayedNonce(t *testing.T) {
	c := newRaw(t)
	nonce, err := nexpay.NewNonce()
	require.NoError(t, err)
	get := signed{method: "GET", target: "/api/v1/payments/none", nonce: nonce}
	st, _, _ := c.do(get)
	assert.Equal(t, 404, st)
	st, body, _ := c.do(get)
	assert.Equal(t, 401, st)
	assert.Equal(t, "replay", errCode(body))

	// NexPay forgets a nonce after 10 minutes (the timestamp must still be fresh).
	c.clk.Advance(10*time.Minute + time.Second)
	get.ts = ""
	st, _, _ = c.do(get)
	assert.Equal(t, 404, st)
}

func TestFake_IdempotencySemantics(t *testing.T) {
	c := newRaw(t)
	first := signed{method: "POST", target: "/api/v1/payments", idem: "k1", body: []byte(payBody)}
	st, tx1, hdr := c.do(first)
	require.Equal(t, 201, st)
	assert.Empty(t, hdr.Get("Idempotent-Replayed"))

	// Same key, same body: the same transaction (stored answer replayed).
	st, tx2, hdr := c.do(first)
	assert.Equal(t, 201, st)
	assert.Equal(t, tx1["id"], tx2["id"])
	assert.Equal(t, "true", hdr.Get("Idempotent-Replayed"))
	assert.Len(t, c.fake.Transactions(), 1)

	// Same key, another body: 409 idempotency_conflict.
	other := first
	other.body = []byte(`{"amount":20000,"phone":"250780000001","reference":"EBC-A"}`)
	st, body, _ := c.do(other)
	assert.Equal(t, 409, st)
	assert.Equal(t, "idempotency_conflict", errCode(body))

	// New key, same reference: 409 duplicate_reference (and that answer is kept for the key).
	dup := first
	dup.idem = "k2"
	st, body, _ = c.do(dup)
	assert.Equal(t, 409, st)
	assert.Equal(t, "duplicate_reference", errCode(body))
	st, body, hdr = c.do(dup)
	assert.Equal(t, 409, st)
	assert.Equal(t, "duplicate_reference", errCode(body))
	assert.Equal(t, "true", hdr.Get("Idempotent-Replayed"))

	// POST without a key.
	none := first
	none.idem = ""
	st, body, _ = c.do(none)
	assert.Equal(t, 400, st)
	assert.Equal(t, "idempotency_key_required", errCode(body))
	assert.Len(t, c.fake.Transactions(), 1)
}

func TestFake_ValidatesPaymentBody(t *testing.T) {
	c := newRaw(t)
	for name, tc := range map[string]struct {
		body string
		st   int
		code string
	}{
		"zero amount":       {`{"amount":0,"phone":"250780000001","reference":"r"}`, 422, "invalid_amount"},
		"fractional amount": {`{"amount":1.5,"phone":"250780000001","reference":"r"}`, 422, "invalid_amount"},
		"no phone":          {`{"amount":10,"reference":"r"}`, 400, "invalid_phone"},
		"no reference":      {`{"amount":10,"phone":"250780000001"}`, 400, "invalid_request"},
		"not json":          {`nope`, 400, "invalid_request"},
	} {
		st, body, _ := c.do(signed{method: "POST", target: "/api/v1/payments", idem: "k-" + name, body: []byte(tc.body)})
		assert.Equal(t, tc.st, st, name)
		assert.Equal(t, tc.code, errCode(body), name)
	}
	assert.Empty(t, c.fake.Transactions())
}

func TestFake_WebhookPublicKeyIsUnauthenticated(t *testing.T) {
	c := newRaw(t)
	res, err := http.Get(c.fake.URL() + "/api/v1/webhook-public-key")
	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	var out map[string]string
	require.NoError(t, json.NewDecoder(res.Body).Decode(&out))
	assert.Equal(t, "Ed25519", out["algorithm"])
	assert.Equal(t, c.fake.WebhookPublicKeyBase64(), out["public_key"])
	old := out["public_key"]
	assert.NotEqual(t, old, c.fake.RotateWebhookKey())
}

func TestFake_AutoSettleAndOnSettle(t *testing.T) {
	var mu sync.Mutex
	var settled []nexpay.Transaction
	done := make(chan struct{}, 4)
	c := newRaw(t, nexpaytest.WithAutoSettle(20*time.Millisecond), nexpaytest.WithOnSettle(func(tx nexpay.Transaction) {
		mu.Lock()
		settled = append(settled, tx)
		mu.Unlock()
		done <- struct{}{}
	}))
	st, created, _ := c.do(signed{method: "POST", target: "/api/v1/payments", idem: "a1", body: []byte(payBody)})
	require.Equal(t, 201, st)
	assert.Equal(t, "PENDING", created["status"])
	st, _, _ = c.do(signed{method: "POST", target: "/api/v1/payments", idem: "a5",
		body: []byte(`{"amount":10000,"phone":"250780000005","reference":"EBC-5"}`)})
	require.Equal(t, 201, st)

	for range 2 {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("not settled")
		}
	}
	mu.Lock()
	defer mu.Unlock()
	byRef := map[string]nexpay.Transaction{}
	for _, tx := range settled {
		byRef[tx.Reference] = tx
	}
	assert.Equal(t, "SUCCESSFUL", byRef["EBC-A"].Status)
	assert.Equal(t, "FAILED", byRef["EBC-5"].Status)
	assert.Equal(t, "payer_not_found", byRef["EBC-5"].FailureCode)
}

func TestFake_CloseStopsPendingSettlements(t *testing.T) {
	called := make(chan struct{}, 1)
	fake, err := nexpaytest.NewStandalone(nexpaytest.WithAutoSettle(50*time.Millisecond),
		nexpaytest.WithOnSettle(func(nexpay.Transaction) { called <- struct{}{} }))
	require.NoError(t, err)
	cli, err := nexpay.NewClient(fake.ClientConfig(), nil, clock.Real)
	require.NoError(t, err)
	_, err = cli.CreatePayment(context.Background(), nexpay.CreatePaymentInput{AmountRWF: 5, Phone: "250780000001", Reference: "r", IdempotencyKey: "k"})
	require.NoError(t, err)
	fake.Close()
	fake.Close() // idempotent
	select {
	case <-called:
		t.Fatal("settled after Close")
	case <-time.After(150 * time.Millisecond):
	}
}

func TestFake_FailAndDropCounters(t *testing.T) {
	c := newRaw(t)
	c.fake.FailNext(2, 503)
	for range 2 {
		st, body, _ := c.do(signed{method: "GET", target: "/api/v1/payments/x"})
		assert.Equal(t, 503, st)
		assert.NotEmpty(t, errCode(body))
	}
	st, _, _ := c.do(signed{method: "GET", target: "/api/v1/payments/x"})
	assert.Equal(t, 404, st)
	assert.Len(t, c.fake.Requests(), 3)
}

func TestFake_InProgressIdempotencyKey(t *testing.T) {
	c := newRaw(t)
	c.fake.HoldInProgress("k-ip")
	post := signed{method: "POST", target: "/api/v1/payments", idem: "k-ip", body: []byte(payBody)}

	// The held request is processed but its answer is lost (connection closed).
	ts := strconv.FormatInt(c.clk.Now().Unix(), 10)
	nonce, _ := nexpay.NewNonce()
	req, err := http.NewRequest("POST", c.fake.URL()+post.target, bytes.NewReader(post.body))
	require.NoError(t, err)
	req.Header.Set("X-NexPay-Key", c.keyID)
	req.Header.Set("X-NexPay-Timestamp", ts)
	req.Header.Set("X-NexPay-Nonce", nonce)
	req.Header.Set("Idempotency-Key", "k-ip")
	req.Header.Set("X-NexPay-Signature", nexpay.Sign(c.priv, nexpay.SigningString("POST", post.target, ts, nonce, "k-ip", post.body)))
	req.GetBody = nil
	res, err := http.DefaultClient.Do(req)
	if err == nil {
		_ = res.Body.Close()
		t.Fatalf("held request answered %d", res.StatusCode)
	}
	require.Len(t, c.fake.Transactions(), 1, "NexPay created it")

	st, body, hdr := c.do(post)
	assert.Equal(t, 409, st)
	assert.Equal(t, "request_in_progress", errCode(body))
	assert.Empty(t, hdr.Get("Idempotent-Replayed"))

	c.fake.ReleaseInProgress("k-ip")
	st, tx, hdr := c.do(post)
	assert.Equal(t, 201, st)
	assert.Equal(t, c.fake.Transactions()[0].ID, tx["id"])
	assert.Equal(t, "true", hdr.Get("Idempotent-Replayed"))
	assert.Len(t, c.fake.Transactions(), 1)
}
