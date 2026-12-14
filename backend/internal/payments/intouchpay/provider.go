// Package intouchpay is the payments.Provider for the IntouchPay HTTP
// gateway (Airtel Money in this platform), ported from legacy
// app/services/intouchpay.py and its tests.
//
// Flow: Collect is POST /requestpayment/ (form-encoded) with our payment
// reference as requesttransactionid; the payer approves on the phone; the
// gateway calls back (ParseWebhook, authenticated by a ?key= shared secret)
// or we poll POST /gettransactionstatus/ (JSON). Every request carries
// timestamp (UTC yyyymmddhhmmss) and password = hex(sha256(username +
// accountno + partnerpassword + timestamp)).
//
// IntouchPay has no idempotency key, so a requestpayment POST is sent once
// per call and never retried: a timeout or network error is ambiguous (the
// gateway may have created the payment). By default an ambiguous submission
// is never re-sent (Resubmittable false): it expires unconfirmed after 30
// minutes unless a confirmed callback settles it. With INTOUCHPAY_ALLOW_RESUBMIT
// the reconciler may re-send once: it first asks /gettransactionstatus/ about
// the request transaction id and re-sends only on 3100 (does not exist).
//
// The partner password, the computed hash, the callback secret and the
// payer's number are never logged, returned or put in an error.
package intouchpay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/payments"
	"github.com/enebula/charge/internal/phone"
)

// Gateway paths (relative to the base URL, e.g. https://www.intouchpay.co.rw/api).
const (
	RequestPaymentPath = "/requestpayment/"
	StatusPath         = "/gettransactionstatus/"
)

// DefaultTimeout bounds every gateway call (one attempt each).
const DefaultTimeout = 15 * time.Second

const maxResponseBytes = 1 << 20

// Provider calls IntouchPay. It is safe for concurrent use.
type Provider struct {
	username, accountNo, partnerPassword string
	baseURL, callbackURL, secret         string
	allowResubmit                        bool
	http                                 *http.Client
	clk                                  clock.Clock
	timeout                              time.Duration
	log                                  zerolog.Logger
}

// Option adjusts a Provider.
type Option func(*Provider)

// WithTimeout replaces DefaultTimeout (tests).
func WithTimeout(d time.Duration) Option { return func(p *Provider) { p.timeout = d } }

// WithLogger sets the logger (codes and payment references only).
func WithLogger(l zerolog.Logger) Option { return func(p *Provider) { p.log = l } }

// New checks cfg and builds the provider. The username, account number and
// partner password are required; the base URL must be http(s). When
// CallbackSecret is set it is put in the callback URL as ?key=. h nil uses a
// client with connect and TLS timeouts that never follows redirects. Errors
// name the variable to fix and never echo a value.
func New(cfg config.IntouchPay, h *http.Client, clk clock.Clock, opts ...Option) (*Provider, error) {
	if !cfg.Configured() {
		return nil, errors.New("intouchpay: credentials are not configured " +
			"(INTOUCHPAY_USERNAME, INTOUCHPAY_ACCOUNT_NO and INTOUCHPAY_PARTNER_PASSWORD are required)")
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" {
		return nil, errors.New("intouchpay: INTOUCHPAY_BASE_URL is not a valid http(s) base URL")
	}
	cb := strings.TrimSpace(cfg.CallbackURL)
	if cb != "" {
		cu, err := url.Parse(cb)
		if err != nil || (cu.Scheme != "http" && cu.Scheme != "https") || cu.Host == "" {
			return nil, errors.New("intouchpay: INTOUCHPAY_CALLBACK_URL is not a valid http(s) URL")
		}
		if cfg.CallbackSecret != "" {
			q := cu.Query()
			q.Set("key", cfg.CallbackSecret)
			cu.RawQuery = q.Encode()
		}
		cb = cu.String()
	}
	if clk == nil {
		clk = clock.Real
	}
	p := &Provider{
		username: cfg.Username, accountNo: cfg.AccountNo, partnerPassword: cfg.PartnerPassword,
		baseURL: base, callbackURL: cb, secret: cfg.CallbackSecret, allowResubmit: cfg.AllowResubmit,
		http: httpClient(h), clk: clk, timeout: DefaultTimeout, log: zerolog.Nop(),
	}
	for _, o := range opts {
		o(p)
	}
	return p, nil
}

func httpClient(h *http.Client) *http.Client {
	if h != nil {
		return h
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	tr.TLSHandshakeTimeout = 5 * time.Second
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// String and GoString keep credentials out of any %v / %+v / %#v output.
func (p Provider) String() string { return "intouchpay.Provider{base_url: " + p.baseURL + "}" }

// GoString implements fmt.GoStringer.
func (p Provider) GoString() string { return p.String() }

// MaxSubmissions implements payments.SubmissionLimiter: the first
// submission plus at most one re-send.
func (p *Provider) MaxSubmissions() int { return 2 }

// Resubmittable implements payments.Resubmitter: false unless
// INTOUCHPAY_ALLOW_RESUBMIT is set (IntouchPay has no idempotency key and the
// re-submission probe is unverified against the real gateway).
func (p *Provider) Resubmittable() bool { return p.allowResubmit }

// Name is "intouchpay".
func (p *Provider) Name() string { return payments.IntouchPayName }

func ambiguous(code string, status int, err error) error {
	return &payments.ProviderError{Code: code, HTTPStatus: status, Ambiguous: true, Err: err}
}

// Collect requests the payment. A re-submission first asks the gateway
// whether it already knows the reference (see the package comment).
func (p *Provider) Collect(ctx context.Context, r payments.CollectRequest) (payments.CollectResult, error) {
	if r.AmountRWF <= 0 {
		return payments.CollectResult{}, &payments.ProviderError{Code: "invalid_amount", Err: errors.New("intouchpay: amount must be positive")}
	}
	if r.Resubmission {
		// At most one re-send per payment (attempt 2), and only when allowed;
		// otherwise nothing is probed or sent and the payment stays pending.
		switch {
		case !p.allowResubmit:
			return payments.CollectResult{}, ambiguous("resubmit_disabled", 0, errors.New("intouchpay: re-submission is disabled"))
		case r.Attempt > 2:
			return payments.CollectResult{}, ambiguous("resubmit_limit", 0, errors.New("intouchpay: already re-submitted once"))
		}
		res, known, err := p.probe(ctx, r.Reference)
		if err != nil || known {
			return res, err
		}
	}
	ts := Timestamp(p.clk.Now())
	form := url.Values{
		"username":             {p.username},
		"timestamp":            {ts},
		"amount":               {strconv.FormatInt(r.AmountRWF, 10)},
		"password":             {Password(p.username, p.accountNo, p.partnerPassword, ts)},
		"mobilephone":          {phone.ForIntouchPay(r.Phone)},
		"requesttransactionid": {r.Reference},
		"accountno":            {p.accountNo},
		"callbackurl":          {p.callbackURL},
	}
	m, status, err := p.post(ctx, RequestPaymentPath, "application/x-www-form-urlencoded", []byte(form.Encode()))
	if err != nil {
		return payments.CollectResult{}, err
	}
	if ref := str(m["requesttransactionid"]); ref != "" && ref != r.Reference {
		return payments.CollectResult{}, ambiguous("reference_mismatch", status, errors.New("intouchpay answered for another reference"))
	}
	code := str(m["responsecode"])
	st := ClassifyCode(code)
	switch {
	case code == "2400":
		// "duplicate transaction id": a copy of this request exists.
		return payments.CollectResult{}, ambiguous(failureCode(code), status, errors.New("intouchpay: duplicate transaction id"))
	case st == payments.StatusFailed:
		return payments.CollectResult{}, &payments.ProviderError{Code: failureCode(code), HTTPStatus: status,
			Err: fmt.Errorf("intouchpay: requestpayment refused (%s): %s", code, MessageForCode(code, "declined"))}
	case st == payments.StatusPending && code != codePending:
		p.unknownCode(r.Reference, code)
	}
	return payments.CollectResult{ProviderRef: PackReference(r.Reference, str(m["transactionid"])), Status: st}, nil
}

// probe asks the gateway about reference before a re-submission. known is
// true when the gateway answered about the transaction itself (successful,
// pending or a payer/amount failure); 3100 (does not exist) is not known and
// nothing else. Any other answer, or none, is an ambiguous error: nothing may
// be re-sent.
func (p *Provider) probe(ctx context.Context, reference string) (payments.CollectResult, bool, error) {
	code, gw, err := p.status(ctx, reference, "")
	if err != nil {
		return payments.CollectResult{}, false, err
	}
	switch {
	case code == codeNotFound:
		return payments.CollectResult{}, false, nil
	case code == codePaid || code == codeDepositPaid || code == codePending:
		return payments.CollectResult{ProviderRef: PackReference(reference, gw), Status: ClassifyCode(code)}, true, nil
	case transactionFailures[code]:
		return payments.CollectResult{ProviderRef: PackReference(reference, gw), Status: payments.StatusFailed,
			FailureCode: failureCode(code)}, true, nil
	}
	return payments.CollectResult{}, false, ambiguous("status_unconfirmed", http.StatusOK,
		fmt.Errorf("intouchpay: status answer %q does not say whether the request exists", truncate(code)))
}

// Status re-reads a payment by its packed provider reference (or, without
// one, by our reference as the request transaction id). An answer about our
// request rather than the payment (bad credentials, a duplicate id) is an
// ambiguous error, never a failed payment.
func (p *Provider) Status(ctx context.Context, providerRef, reference string) (payments.StatusResult, error) {
	req, gw := UnpackReference(providerRef)
	if req == "" {
		req = reference
	}
	if req == "" {
		return payments.StatusResult{}, ambiguous("missing_reference", 0, errors.New("intouchpay: missing transaction reference"))
	}
	if reference != "" && req != reference {
		return payments.StatusResult{}, ambiguous("reference_mismatch", 0, errors.New("intouchpay: provider reference belongs to another payment"))
	}
	code, _, err := p.status(ctx, req, gw)
	if err != nil {
		return payments.StatusResult{}, err
	}
	st := ClassifyCode(code)
	switch {
	case code == codeNotFound && gw == "":
		// Asked by our reference alone, "does not exist" may only mean the
		// gateway cannot look up by request id (unverified): unknown, never
		// failed. With the gateway's own id (from our submission or our probe)
		// 3100 is definitive: that exact transaction does not exist.
		return payments.StatusResult{Status: payments.StatusPending}, nil
	case st == payments.StatusFailed && !transactionFailures[code] && code != codeNotFound:
		return payments.StatusResult{}, ambiguous(failureCode(code), http.StatusOK,
			fmt.Errorf("intouchpay: status request refused (%s)", code))
	case st == payments.StatusFailed:
		return payments.StatusResult{Status: st, FailureCode: failureCode(code)}, nil
	case st == payments.StatusPending && code != codePending:
		p.unknownCode(req, code)
	}
	return payments.StatusResult{Status: st}, nil
}

// status is one POST /gettransactionstatus/. gwOut is the gateway's
// transaction id when the answer carries one, else gw.
func (p *Provider) status(ctx context.Context, requestTxnID, gw string) (code, gwOut string, err error) {
	ts := Timestamp(p.clk.Now())
	body, err := json.Marshal(map[string]string{
		"username": p.username, "timestamp": ts, "password": Password(p.username, p.accountNo, p.partnerPassword, ts),
		"requesttransactionid": requestTxnID, "transactionid": gw,
	})
	if err != nil {
		return "", "", err
	}
	m, _, err := p.post(ctx, StatusPath, "application/json", body)
	if err != nil {
		return "", "", err
	}
	// The answer's fields are undocumented: when it names the transaction,
	// it must name the one we asked about, else it is not about our payment.
	if echoed := str(m["requesttransactionid"]); echoed != "" && echoed != requestTxnID {
		return "", "", ambiguous("reference_mismatch", http.StatusOK, errors.New("intouchpay: status answer names another request"))
	}
	if echoed := str(m["transactionid"]); echoed != "" && gw != "" && echoed != gw {
		return "", "", ambiguous("reference_mismatch", http.StatusOK, errors.New("intouchpay: status answer names another transaction"))
	}
	gwOut = gw
	if id := str(m["transactionid"]); id != "" {
		gwOut = id
	}
	return strings.TrimSpace(str(m["responsecode"])), gwOut, nil
}

// post sends one request (never retried) and decodes a 2xx JSON object. No
// answer, a non-2xx status or an unreadable body is an ambiguous error whose
// message carries no URL, body or credential.
func (p *Provider) post(ctx context.Context, path, contentType string, body []byte) (map[string]any, int, error) {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, 0, ambiguous("network_error", 0, fmt.Errorf("intouchpay: building request: %T", err))
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	resp, err := p.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) && ue.Err != nil {
			err = ue.Err
		}
		return nil, 0, ambiguous("network_error", 0, fmt.Errorf("intouchpay: no answer (%T)", err))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, resp.StatusCode, ambiguous("network_error", resp.StatusCode, fmt.Errorf("intouchpay: reading answer (%T)", err))
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, resp.StatusCode, ambiguous("http_error", resp.StatusCode, fmt.Errorf("intouchpay: HTTP %d", resp.StatusCode))
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil || m == nil {
		return nil, resp.StatusCode, ambiguous("invalid_response", resp.StatusCode, errors.New("intouchpay: answer is not a JSON object"))
	}
	return m, resp.StatusCode, nil
}

func (p *Provider) unknownCode(reference, code string) {
	p.log.Warn().Str("provider", payments.IntouchPayName).Str("reference", reference).Str("responsecode", truncate(code)).
		Msg("unknown IntouchPay response code read as pending")
}

// str reads a JSON string or number as a trimmed string.
func str(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return x.String()
	}
	return ""
}

func truncate(s string) string {
	if len(s) > 16 {
		return s[:16]
	}
	return s
}
