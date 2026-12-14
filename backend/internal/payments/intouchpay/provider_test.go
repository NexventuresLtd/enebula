package intouchpay_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/payments"
	"github.com/enebula/charge/internal/payments/intouchpay"
	"github.com/enebula/charge/internal/payments/intouchpay/intouchpaytest"
	"github.com/enebula/charge/internal/phone"
)

// specTime is the timestamp of the IntouchPay spec's example (20161231115242).
var specTime = time.Date(2016, 12, 31, 11, 52, 42, 0, time.UTC)

func newProvider(t *testing.T, gw *intouchpaytest.Server, opts ...intouchpay.Option) *intouchpay.Provider {
	t.Helper()
	p, err := intouchpay.New(gw.Config(), nil, clock.NewFake(specTime), opts...)
	require.NoError(t, err)
	return p
}

func collect(t *testing.T, p *intouchpay.Provider, ref string, amount int64, ph string) (payments.CollectResult, error) {
	t.Helper()
	return p.Collect(context.Background(), payments.CollectRequest{Reference: ref, IdempotencyKey: ref, AmountRWF: amount, Phone: ph})
}

func ambiguous(t *testing.T, err error) *payments.ProviderError {
	t.Helper()
	var pe *payments.ProviderError
	require.ErrorAs(t, err, &pe)
	assert.True(t, pe.Ambiguous, "error %v must be ambiguous", err)
	return pe
}

// --- pure helpers -----------------------------------------------------------

func TestIntouchPay_ClassifyCode(t *testing.T) {
	assert.Equal(t, payments.StatusSuccessful, intouchpay.ClassifyCode("01"))
	assert.Equal(t, payments.StatusSuccessful, intouchpay.ClassifyCode("2001"))
	assert.Equal(t, payments.StatusPending, intouchpay.ClassifyCode("1000"))
	assert.Equal(t, payments.StatusFailed, intouchpay.ClassifyCode("1005"))
	// Deliberate change: legacy read "" (and any unknown code) as FAILED. An
	// unknown answer is now pending: it is never successful by accident and
	// never a refusal that could hide a paid top-up; the reconciler expires it.
	assert.Equal(t, payments.StatusPending, intouchpay.ClassifyCode(""))
	assert.Equal(t, payments.StatusPending, intouchpay.ClassifyCode("9999"))
	for _, code := range []string{"1002", "1100", "1200", "2200", "2300", "2400", "0005", "0008", "3100"} {
		assert.Equal(t, payments.StatusFailed, intouchpay.ClassifyCode(code), code)
	}
	assert.Equal(t, payments.StatusSuccessful, intouchpay.ClassifyCode(" 01 "), "whitespace is trimmed")
}

func TestIntouchPay_MessageForCode(t *testing.T) {
	assert.Contains(t, intouchpay.MessageForCode("1005", ""), "Insufficient")
	assert.Equal(t, "fallback", intouchpay.MessageForCode("9999", "fallback"))
}

func TestIntouchPay_ReferencePackUnpack(t *testing.T) {
	ref := intouchpay.PackReference("ENB-123", "6004994884")
	req, gw := intouchpay.UnpackReference(ref)
	assert.Equal(t, "ENB-123", req)
	assert.Equal(t, "6004994884", gw)
	// Robust to a missing gateway id.
	req, gw = intouchpay.UnpackReference("ENB-123")
	assert.Equal(t, "ENB-123", req)
	assert.Empty(t, gw)
}

func TestIntouchPay_PasswordMatchesSpec(t *testing.T) {
	ts := "20161231115242"
	sum := sha256.Sum256([]byte("bob" + "250160000011" + "secretpw" + ts))
	assert.Equal(t, hex.EncodeToString(sum[:]), intouchpay.Password("bob", "250160000011", "secretpw", ts))

	// and the provider sends exactly that, with the injected clock's timestamp
	gw := intouchpaytest.New(t)
	p := newProvider(t, gw)
	_, err := collect(t, p, "EBC-PW", 5000, "+250728123456")
	require.NoError(t, err)
	sent := gw.Requests()[0].Form
	assert.Equal(t, ts, sent.Get("timestamp"))
	assert.Equal(t, hex.EncodeToString(sum[:]), sent.Get("password"))
}

func TestIntouchPay_TimestampFormat(t *testing.T) {
	ts := intouchpay.Timestamp(time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("CAT", 2*3600)))
	assert.Len(t, ts, 14)
	assert.Regexp(t, `^\d{14}$`, ts) // yyyymmddhhmmss
	assert.Equal(t, "20260102010405", ts, "UTC, as legacy sent it")
}

func TestIntouchPay_PhoneNormalized(t *testing.T) {
	assert.Equal(t, "250788123456", phone.ForIntouchPay("+250788123456"))
	assert.Equal(t, "250788123456", phone.ForIntouchPay(" 250788123456 "))
}

// --- request_collection -----------------------------------------------------

func TestIntouchPay_RequestCollectionPending(t *testing.T) {
	gw := intouchpaytest.New(t)
	p := newProvider(t, gw)
	res, err := collect(t, p, "EBC-1", 10000, "+250728123456")
	require.NoError(t, err)
	assert.Equal(t, payments.StatusPending, res.Status)
	assert.Equal(t, "EBC-1|"+gw.TransactionID("EBC-1"), res.ProviderRef)

	reqs := gw.Requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, "/requestpayment/", reqs[0].Path)
	assert.Equal(t, "application/x-www-form-urlencoded", reqs[0].ContentType, "form-encoded, as documented")
	sent := reqs[0].Form
	assert.Equal(t, "bob", sent.Get("username"))
	assert.Equal(t, "250728123456", sent.Get("mobilephone"))
	assert.Equal(t, "EBC-1", sent.Get("requesttransactionid"), "our reference is the request transaction id")
	assert.Equal(t, "10000", sent.Get("amount"), "whole RWF")
	assert.Equal(t, "250160000011", sent.Get("accountno"))
	assert.Contains(t, sent.Get("callbackurl"), "/api/v1/webhooks/intouchpay")
	assert.Len(t, sent.Get("password"), 64, "sha256 hexdigest")
	assert.NotContains(t, sent.Encode(), "secretpw", "the partner password itself is never sent")
}

func TestIntouchPay_RequestCollectionInstantSuccess(t *testing.T) {
	gw := intouchpaytest.New(t)
	gw.NextCollect("01")
	p := newProvider(t, gw)
	res, err := collect(t, p, "EBC-2", 5000, "+250728000000")
	require.NoError(t, err)
	assert.Equal(t, payments.StatusSuccessful, res.Status)
	assert.Equal(t, "EBC-2|"+gw.TransactionID("EBC-2"), res.ProviderRef)
}

func TestIntouchPay_RequestCollectionDeclined(t *testing.T) {
	gw := intouchpaytest.New(t)
	gw.NextCollect("1005")
	p := newProvider(t, gw)
	_, err := collect(t, p, "EBC-3", 5000, "+250728000000")
	var pe *payments.ProviderError
	require.ErrorAs(t, err, &pe)
	assert.False(t, pe.Ambiguous, "a declined request created nothing: definitive")
	assert.Equal(t, "insufficient_funds", pe.Code)
	assert.Contains(t, pe.Error(), "Insufficient")
}

func TestIntouchPay_RequestCollectionNetworkError(t *testing.T) {
	// Deliberate change: legacy reported FAILED. The gateway may have created
	// the payment before the connection dropped, so it is ambiguous: the
	// payment stays pending and is settled by callback or reconciliation.
	gw := intouchpaytest.New(t)
	gw.DropNext(1)
	p := newProvider(t, gw)
	_, err := collect(t, p, "EBC-4", 5000, "+250728000000")
	pe := ambiguous(t, err)
	assert.Equal(t, "network_error", pe.Code)
	assert.NotContains(t, err.Error(), gw.URL(), "no URL in the error")
}

func TestIntouchPay_RequestCollectionNoCredentials(t *testing.T) {
	gw := intouchpaytest.New(t)
	for name, tc := range map[string]struct {
		mut  func(*config.IntouchPay)
		want string
	}{
		"username":     {func(c *config.IntouchPay) { c.Username = "" }, "credential"},
		"account":      {func(c *config.IntouchPay) { c.AccountNo = "" }, "credential"},
		"password":     {func(c *config.IntouchPay) { c.PartnerPassword = "" }, "credential"},
		"base url":     {func(c *config.IntouchPay) { c.BaseURL = "ftp://secretpw@x" }, "INTOUCHPAY_BASE_URL"},
		"callback url": {func(c *config.IntouchPay) { c.CallbackURL = "::secretpw" }, "INTOUCHPAY_CALLBACK_URL"},
	} {
		cfg := gw.Config()
		tc.mut(&cfg)
		_, err := intouchpay.New(cfg, nil, clock.Real)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), tc.want, "%s: the error says what is missing", name)
		assert.NotContains(t, err.Error(), "secretpw")
	}
	assert.Empty(t, gw.Requests())
}

// --- check_status -----------------------------------------------------------

func TestIntouchPay_CheckStatusSuccessful(t *testing.T) {
	gw := intouchpaytest.New(t)
	gw.Settle("EBC-1", "01")
	p := newProvider(t, gw)
	res, err := p.Status(context.Background(), intouchpay.PackReference("EBC-1", gw.TransactionID("EBC-1")), "EBC-1")
	require.NoError(t, err)
	assert.Equal(t, payments.StatusSuccessful, res.Status)
	// Status check is sent as JSON with both ids.
	reqs := gw.Requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, "/gettransactionstatus/", reqs[0].Path)
	assert.Equal(t, "application/json", reqs[0].ContentType)
	assert.Equal(t, "EBC-1", reqs[0].JSON["requesttransactionid"])
	assert.Equal(t, gw.TransactionID("EBC-1"), reqs[0].JSON["transactionid"])
	assert.Len(t, reqs[0].JSON["password"], 64)
}

func TestIntouchPay_CheckStatusPending(t *testing.T) {
	gw := intouchpaytest.New(t)
	gw.Settle("EBC-1", "1000")
	p := newProvider(t, gw)
	res, err := p.Status(context.Background(), intouchpay.PackReference("EBC-1", gw.TransactionID("EBC-1")), "EBC-1")
	require.NoError(t, err)
	assert.Equal(t, payments.StatusPending, res.Status)
}

func TestIntouchPay_CheckStatusNetworkErrorStaysPending(t *testing.T) {
	// A failed status check must NOT mark a possibly-paid top-up as failed:
	// it is an ambiguous error, and the service leaves the payment pending.
	gw := intouchpaytest.New(t)
	gw.DropNext(1)
	p := newProvider(t, gw)
	_, err := p.Status(context.Background(), "EBC-1|1425", "EBC-1")
	ambiguous(t, err)
	gw.StatusHTTP(http.StatusBadGateway)
	_, err = p.Status(context.Background(), "EBC-1|1425", "EBC-1")
	ambiguous(t, err)
}

// --- beyond legacy ------------------------------------------------------------

func TestIntouchPay_RequestPaymentIsNeverRetried(t *testing.T) {
	for name, setup := range map[string]func(*intouchpaytest.Server){
		"network error":            func(g *intouchpaytest.Server) { g.DropNext(1) },
		"dropped after processing": func(g *intouchpaytest.Server) { g.DropAfterProcessing(1) },
	} {
		gw := intouchpaytest.New(t)
		setup(gw)
		p := newProvider(t, gw)
		_, err := collect(t, p, "EBC-NR", 5000, "+250728000000")
		ambiguous(t, err)
		assert.LessOrEqual(t, gw.Count("/requestpayment/"), 1, name)
	}

	// 5xx and a hanging gateway: one attempt, ambiguous
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		time.Sleep(300 * time.Millisecond)
	}))
	t.Cleanup(srv.Close)
	cfg := intouchpaytest.New(t).Config()
	cfg.BaseURL = srv.URL
	p, err := intouchpay.New(cfg, nil, clock.Real, intouchpay.WithTimeout(100*time.Millisecond))
	require.NoError(t, err)
	_, err = collect(t, p, "EBC-5XX", 5000, "+250728000000")
	pe := ambiguous(t, err)
	assert.Equal(t, http.StatusServiceUnavailable, pe.HTTPStatus)
	_, err = collect(t, p, "EBC-HANG", 5000, "+250728000000")
	ambiguous(t, err)
	assert.EqualValues(t, 2, calls.Load(), "one request per call, never retried")
}

func TestIntouchPay_DefaultTimeoutIs15s(t *testing.T) {
	assert.Equal(t, 15*time.Second, intouchpay.DefaultTimeout)
}

func TestIntouchPay_MalformedResponses(t *testing.T) {
	gw := intouchpaytest.New(t)
	gw.RawReply("/requestpayment/", "<html>oops</html>")
	gw.RawReply("/gettransactionstatus/", `{"responsecode":`)
	p := newProvider(t, gw)
	_, err := collect(t, p, "EBC-M", 5000, "+250728000000")
	pe := ambiguous(t, err)
	assert.Equal(t, "invalid_response", pe.Code)
	_, err = p.Status(context.Background(), "EBC-M|1", "EBC-M")
	ambiguous(t, err)

	gw2 := intouchpaytest.New(t)
	gw2.RawReply("/requestpayment/", `{"responsecode":"7777","transactionid":55}`)
	p2 := newProvider(t, gw2)
	res, err := collect(t, p2, "EBC-U", 5000, "+250728000000")
	require.NoError(t, err)
	assert.Equal(t, payments.StatusPending, res.Status, "an unknown code is pending, never successful")
	assert.Equal(t, "EBC-U|55", res.ProviderRef)
}

func TestIntouchPay_RejectsNonPositiveAmount(t *testing.T) {
	gw := intouchpaytest.New(t)
	p := newProvider(t, gw)
	_, err := collect(t, p, "EBC-0", 0, "+250728000000")
	var pe *payments.ProviderError
	require.ErrorAs(t, err, &pe)
	assert.False(t, pe.Ambiguous)
	assert.Empty(t, gw.Requests())
}

func TestIntouchPay_StatusWithoutGatewayIDUsesReference(t *testing.T) {
	gw := intouchpaytest.New(t)
	gw.Settle("EBC-R", "01")
	p := newProvider(t, gw)
	res, err := p.Status(context.Background(), "", "EBC-R")
	require.NoError(t, err)
	assert.Equal(t, payments.StatusSuccessful, res.Status)
	assert.Equal(t, "EBC-R", gw.Requests()[0].JSON["requesttransactionid"])

	_, err = p.Status(context.Background(), "EBC-OTHER|1", "EBC-R")
	ambiguous(t, err) // the provider reference belongs to another payment
}

// Re-submission: IntouchPay has no idempotency key, so before re-sending a
// requestpayment for a reference that may already exist the gateway is asked
// about that request transaction id.
func TestIntouchPay_ResubmissionAsksTheGatewayFirst(t *testing.T) {
	resubmit := func(p *intouchpay.Provider, ref string) (payments.CollectResult, error) {
		return p.Collect(context.Background(), payments.CollectRequest{Reference: ref, IdempotencyKey: ref, AmountRWF: 5000,
			Phone: "+250728000000", Resubmission: true, Attempt: 2})
	}
	newProvider := func(t *testing.T, gw *intouchpaytest.Server) *intouchpay.Provider {
		cfg := gw.Config()
		cfg.AllowResubmit = true
		p, err := intouchpay.New(cfg, nil, clock.NewFake(specTime))
		require.NoError(t, err)
		return p
	}
	t.Run("known to the gateway: its status, no new request", func(t *testing.T) {
		gw := intouchpaytest.New(t)
		gw.DropAfterProcessing(1)
		p := newProvider(t, gw)
		_, err := collect(t, p, "EBC-K", 5000, "+250728000000")
		ambiguous(t, err)
		res, err := resubmit(p, "EBC-K")
		require.NoError(t, err)
		assert.Equal(t, payments.StatusPending, res.Status)
		assert.Equal(t, "EBC-K|", res.ProviderRef)
		assert.Equal(t, 1, gw.Count("/requestpayment/"), "never sent twice")
		gw.Settle("EBC-K", "01")
		res, err = resubmit(p, "EBC-K")
		require.NoError(t, err)
		assert.Equal(t, payments.StatusSuccessful, res.Status)
		assert.Equal(t, 1, gw.Count("/requestpayment/"))
	})
	t.Run("unknown to the gateway (3100): sent", func(t *testing.T) {
		gw := intouchpaytest.New(t)
		gw.DropNext(1)
		p := newProvider(t, gw)
		_, err := collect(t, p, "EBC-N", 5000, "+250728000000")
		ambiguous(t, err)
		res, err := resubmit(p, "EBC-N")
		require.NoError(t, err)
		assert.Equal(t, payments.StatusPending, res.Status)
		assert.Equal(t, 1, gw.Count("/requestpayment/"))
		assert.Equal(t, 1, gw.Count("/gettransactionstatus/"))
	})
	t.Run("the gateway cannot be asked: ambiguous, nothing sent", func(t *testing.T) {
		gw := intouchpaytest.New(t)
		p := newProvider(t, gw)
		gw.DropNext(1)
		_, err := resubmit(p, "EBC-E")
		ambiguous(t, err)
		gw.StatusHTTP(http.StatusInternalServerError)
		_, err = resubmit(p, "EBC-E")
		ambiguous(t, err)
		assert.Zero(t, gw.Count("/requestpayment/"))
	})
	t.Run("an answer that is not about the transaction: ambiguous, nothing sent", func(t *testing.T) {
		gw := intouchpaytest.New(t)
		gw.RawReply("/gettransactionstatus/", `{"success":false,"responsecode":"0005"}`)
		p := newProvider(t, gw)
		_, err := resubmit(p, "EBC-A")
		ambiguous(t, err)
		assert.Zero(t, gw.Count("/requestpayment/"))
	})
	t.Run("a failed transaction: failed, not re-sent", func(t *testing.T) {
		gw := intouchpaytest.New(t)
		gw.Settle("EBC-F", "1005")
		p := newProvider(t, gw)
		res, err := resubmit(p, "EBC-F")
		require.NoError(t, err)
		assert.Equal(t, payments.StatusFailed, res.Status)
		assert.Equal(t, "insufficient_funds", res.FailureCode)
		assert.Zero(t, gw.Count("/requestpayment/"))
	})
}

func TestIntouchPay_CallbackURLCarriesTheKey(t *testing.T) {
	gw := intouchpaytest.New(t)
	cfg := gw.Config()
	cfg.CallbackSecret = "cb-secret-1"
	p, err := intouchpay.New(cfg, nil, clock.NewFake(specTime))
	require.NoError(t, err)
	_, err = collect(t, p, "EBC-CB", 5000, "+250728000000")
	require.NoError(t, err)
	assert.Equal(t, "https://enebula.example/api/v1/webhooks/intouchpay?key=cb-secret-1",
		gw.Requests()[0].Form.Get("callbackurl"))
}

func TestIntouchPay_NoSecretInStringsOrErrors(t *testing.T) {
	gw := intouchpaytest.New(t)
	cfg := gw.Config()
	cfg.CallbackSecret = "cb-secret-XYZ"
	p, err := intouchpay.New(cfg, nil, clock.NewFake(specTime))
	require.NoError(t, err)
	hash := intouchpay.Password(cfg.Username, cfg.AccountNo, cfg.PartnerPassword, "20161231115242")
	var outs []string
	for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
		outs = append(outs, fmt.Sprintf(f, p), fmt.Sprintf(f, *p))
	}
	gw.DropNext(1)
	_, err = collect(t, p, "EBC-S1", 5000, "+250728000000")
	outs = append(outs, err.Error())
	gw.NextCollect("0005")
	_, err = collect(t, p, "EBC-S2", 5000, "+250728000000")
	outs = append(outs, err.Error(), fmt.Sprintf("%+v", errors.Unwrap(err)))
	for _, o := range outs {
		for _, secret := range []string{"secretpw", "cb-secret-XYZ", hash, "250728000000"} {
			assert.NotContains(t, o, secret)
		}
	}
}

// R73: IntouchPay is not idempotent and its probe is unverified, so by
// default it is never re-sent; with AllowResubmit, one re-send at most.
func TestIntouchPay_ResubmitPolicy(t *testing.T) {
	gw := intouchpaytest.New(t)
	def := newProvider(t, gw)
	assert.False(t, def.Resubmittable(), "default: never re-sent")
	var _ payments.Resubmitter = def
	_, err := def.Collect(context.Background(), payments.CollectRequest{Reference: "EBC-D", AmountRWF: 5000,
		Phone: "+250728000000", Resubmission: true, Attempt: 2})
	ambiguous(t, err)
	assert.Empty(t, gw.Requests(), "no probe, no request")

	cfg := gw.Config()
	cfg.AllowResubmit = true
	allow, err := intouchpay.New(cfg, nil, clock.NewFake(specTime))
	require.NoError(t, err)
	assert.True(t, allow.Resubmittable())
	_, err = allow.Collect(context.Background(), payments.CollectRequest{Reference: "EBC-L", AmountRWF: 5000,
		Phone: "+250728000000", Resubmission: true, Attempt: 3})
	pe := ambiguous(t, err)
	assert.Equal(t, "resubmit_limit", pe.Code)
	assert.Empty(t, gw.Requests(), "past the one allowed re-send: no probe, no request")
}

// R78 (b): a read with an empty gateway id treats 3100 and unknown codes as
// unknown (pending), never failed; only explicit payer/amount failures fail.
func TestIntouchPay_StatusByReferenceAloneNeverInfersFailure(t *testing.T) {
	gw := intouchpaytest.New(t)
	p := newProvider(t, gw)
	ctx := context.Background()
	res, err := p.Status(ctx, "", "EBC-NONE") // 3100: the gateway does not know it
	require.NoError(t, err)
	assert.Equal(t, payments.StatusPending, res.Status)
	res, err = p.Status(ctx, "EBC-NONE|", "EBC-NONE")
	require.NoError(t, err)
	assert.Equal(t, payments.StatusPending, res.Status, "a stored ref without a gateway id is the same")

	gw.Settle("EBC-F", "1005")
	res, err = p.Status(ctx, "", "EBC-F")
	require.NoError(t, err)
	assert.Equal(t, payments.StatusFailed, res.Status)
	assert.Equal(t, "insufficient_funds", res.FailureCode)

	gw.RawReply("/gettransactionstatus/", `{"responsecode":"7777"}`)
	res, err = p.Status(ctx, "", "EBC-F")
	require.NoError(t, err)
	assert.Equal(t, payments.StatusPending, res.Status)

	// with a stored gateway id, 3100 stays definitive
	gw2 := intouchpaytest.New(t)
	p2 := newProvider(t, gw2)
	res, err = p2.Status(ctx, "EBC-X|123", "EBC-X")
	require.NoError(t, err)
	assert.Equal(t, payments.StatusFailed, res.Status)
}

// R78 (c): ids echoed in a status answer must be ours, else it is ambiguous.
func TestIntouchPay_StatusEchoMismatchIsAmbiguous(t *testing.T) {
	ctx := context.Background()
	gw := intouchpaytest.New(t)
	gw.Settle("EBC-E", "01")
	id := gw.TransactionID("EBC-E")
	p := newProvider(t, gw)

	gw.EchoInStatus("EBC-OTHER", "")
	_, err := p.Status(ctx, "", "EBC-E")
	ambiguous(t, err)

	gw.EchoInStatus("EBC-E", "42")
	_, err = p.Status(ctx, "EBC-E|"+id, "EBC-E")
	ambiguous(t, err)

	gw.EchoInStatus("EBC-E", id)
	res, err := p.Status(ctx, "EBC-E|"+id, "EBC-E")
	require.NoError(t, err)
	assert.Equal(t, payments.StatusSuccessful, res.Status, "matching echoes are fine")
}
