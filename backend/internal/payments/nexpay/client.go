// Package nexpay is the signed client for NexPay (pay-api.nexventures.net),
// NexVentures' payment gateway (MTN MoMo collections only).
//
// Every request carries X-NexPay-Key, X-NexPay-Timestamp, X-NexPay-Nonce and
// X-NexPay-Signature = base64(Ed25519(SigningString(...))). The JSON body is
// serialised once; those exact bytes are hashed, signed and sent. Retries (429,
// 5xx, network errors; 3 attempts) are re-signed with a fresh timestamp and
// nonce and the SAME Idempotency-Key and body. Other 4xx are never retried.
//
// Ambiguity (see Error.Ambiguous): an error that may hide a created payment is
// ambiguous: no answer, 429, 5xx, 409 request_in_progress, an unreadable 2xx,
// and ANY error returned after an earlier attempt of the same call was
// ambiguous (Error.PriorAttemptAmbiguous), because NexPay may have created the
// payment on that attempt. The one exception is NexPay's stored original
// answer to the key (header Idempotent-Replayed: true): it is definitive and
// returned as it is.
//
// Behaviour is ported from Ijwi's proven client (backend/app/services/payments/
// nexpay.py) and checked against NexPay's published test vector. The private
// key is never logged, returned or put in an error message.
package nexpay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rs/zerolog"

	"github.com/enebula/charge/internal/clock"
)

// API paths.
const (
	PaymentsPath   = "/api/v1/payments"
	WebhookKeyPath = "/api/v1/webhook-public-key"
)

const (
	maxAttempts         = 3
	retryBase           = 500 * time.Millisecond
	retryCap            = 4 * time.Second
	paymentTimeout      = 15 * time.Second
	webhookKeyTimeout   = 5 * time.Second
	maxResponseBytes    = 1 << 20
	maxDescriptionRunes = 160
	maxIdempotencyKey   = 255
)

// Config is NexPay's configuration (config.Config.NexPay has the same fields).
type Config struct{ BaseURL, KeyID, PrivateKey, WebhookKey string }

// CreatePaymentInput is a collection request. AmountRWF is whole francs (> 0).
// Description (optional) is cut to 160 characters; CallbackURL is optional.
type CreatePaymentInput struct {
	AmountRWF                                                  int64
	Phone, Reference, Description, CallbackURL, IdempotencyKey string
}

// Transaction is the part of NexPay's Transaction the platform reads. Status
// is NexPay's own, upper-case and unmapped (CREATED, PENDING, PROCESSING,
// SUCCESSFUL, FAILED, CANCELLED, EXPIRED, REVERSED, REFUNDED, ...): only
// SUCCESSFUL means paid.
type Transaction struct {
	ID, Reference, Status, FailureCode string
	Amount                             int64
}

// Client calls NexPay. It is safe for concurrent use.
type Client struct {
	baseURL string
	keyID   string
	priv    ed25519.PrivateKey
	http    *http.Client
	clk     clock.Clock
	sleep   func(ctx context.Context, d time.Duration) error
	rand    func() float64
	log     zerolog.Logger
	wh      *webhookKeys
}

// NewClient loads the private key (a file path or the PEM itself, PKCS#8
// Ed25519) and checks the configuration; any problem is ErrConfig. h nil uses
// a client with connect/TLS/header timeouts; redirects are never followed.
func NewClient(cfg Config, h *http.Client, clk clock.Clock, opts ...Option) (*Client, error) {
	keyID := strings.TrimSpace(cfg.KeyID)
	if keyID == "" {
		return nil, configError("NEXPAY_KEY_ID is not set")
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		return nil, configError("NEXPAY_BASE_URL is not set")
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" {
		return nil, configError("NEXPAY_BASE_URL is not a valid http(s) base URL")
	}
	priv, err := loadPrivateKey(cfg.PrivateKey)
	if err != nil {
		return nil, err
	}
	wh, err := newWebhookKeys(cfg.WebhookKey)
	if err != nil {
		return nil, err
	}
	if clk == nil {
		clk = clock.Real
	}
	c := &Client{
		baseURL: base, keyID: keyID, priv: priv, http: httpClient(h), clk: clk,
		sleep: sleepCtx, rand: rand.Float64, log: zerolog.Nop(), wh: wh,
	}
	for _, o := range opts {
		o(c)
	}
	return c, nil
}

func httpClient(h *http.Client) *http.Client {
	if h == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.DialContext = (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext
		tr.TLSHandshakeTimeout = 5 * time.Second
		tr.ResponseHeaderTimeout = paymentTimeout
		h = &http.Client{Transport: tr}
	}
	cp := *h
	// A redirect would be re-sent unsigned for its new target (or turned into a GET).
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &cp
}

// String and GoString keep an inline PEM out of any %v / %+v / %#v output.
func (c Config) String() string {
	pk := ""
	if c.PrivateKey != "" {
		pk = "[redacted]"
	}
	return "nexpay.Config{BaseURL: " + c.BaseURL + ", KeyID: " + c.KeyID + ", PrivateKey: " + pk +
		", WebhookKey: " + c.WebhookKey + "}"
}

// GoString implements fmt.GoStringer.
func (c Config) GoString() string { return c.String() }

// String and GoString keep the key out of any %v / %+v / %#v output.
func (c Client) String() string { return "nexpay.Client{key_id: " + c.keyID + "}" }

// GoString implements fmt.GoStringer.
func (c Client) GoString() string { return c.String() }

// KeyEnvironment is "live" for pk_live_ key ids and "sandbox" otherwise.
func (c *Client) KeyEnvironment() string {
	if strings.HasPrefix(c.keyID, "pk_live_") {
		return "live"
	}
	return "sandbox"
}

// CreatePayment is POST /api/v1/payments. A PENDING answer is not paid: the
// final status arrives by webhook or GetPayment. An *Error that is Ambiguous
// means the payment may exist: settle by webhook or reconciliation.
func (c *Client) CreatePayment(ctx context.Context, in CreatePaymentInput) (Transaction, error) {
	if in.AmountRWF <= 0 {
		return Transaction{}, invalid("amount", "must be a positive whole number of francs")
	}
	if strings.TrimSpace(in.Phone) == "" {
		return Transaction{}, invalid("phone", "is required")
	}
	if strings.TrimSpace(in.Reference) == "" {
		return Transaction{}, invalid("reference", "is required")
	}
	body, err := encodeCreateBody(in)
	if err != nil {
		return Transaction{}, err
	}
	status, raw, err := c.call(ctx, http.MethodPost, PaymentsPath, body, in.IdempotencyKey, paymentTimeout, maxAttempts)
	if err != nil {
		return Transaction{}, err
	}
	return parseTransaction(status, raw)
}

// GetPayment is GET /api/v1/payments/{id}: the current Transaction.
func (c *Client) GetPayment(ctx context.Context, id string) (Transaction, error) {
	if id == "" {
		return Transaction{}, invalid("id", "is required")
	}
	status, raw, err := c.call(ctx, http.MethodGet, PaymentsPath+"/"+url.PathEscape(id), nil, "", paymentTimeout, maxAttempts)
	if err != nil {
		return Transaction{}, err
	}
	return parseTransaction(status, raw)
}

// createBody's field order is the wire order: amount, phone, reference,
// description, callback_url.
type createBody struct {
	Amount      int64  `json:"amount"`
	Phone       string `json:"phone"`
	Reference   string `json:"reference"`
	Description string `json:"description,omitempty"`
	CallbackURL string `json:"callback_url,omitempty"`
}

// encodeCreateBody serialises the body once: compact, no HTML escaping, no
// trailing newline. These bytes are hashed, signed and sent on every attempt.
func encodeCreateBody(in CreatePaymentInput) ([]byte, error) {
	desc := in.Description
	if utf8.RuneCountInString(desc) > maxDescriptionRunes {
		desc = string([]rune(desc)[:maxDescriptionRunes])
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(createBody{
		Amount: in.AmountRWF, Phone: in.Phone, Reference: in.Reference, Description: desc, CallbackURL: in.CallbackURL,
	}); err != nil {
		return nil, invalid("body", "cannot be encoded")
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func validIdempotencyKey(method, key string) error {
	if method == http.MethodPost && key == "" {
		return invalid("idempotency_key", "every NexPay POST needs an Idempotency-Key")
	}
	if len(key) > maxIdempotencyKey {
		return invalid("idempotency_key", "is longer than 255 bytes")
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x20 || key[i] == 0x7f {
			return invalid("idempotency_key", "contains a control character")
		}
	}
	return nil
}

// call sends one signed request with up to attempts tries, retrying only
// network errors, 429 and 5xx. It returns the 2xx status and body, or *Error.
func (c *Client) call(ctx context.Context, method, path string, body []byte, idemKey string, timeout time.Duration, attempts int) (int, []byte, error) {
	if err := validIdempotencyKey(method, idemKey); err != nil {
		return 0, nil, err
	}
	rawURL := c.baseURL + path
	var last *Error
	var lastHeader http.Header
	ambiguousSoFar := false // an attempt of this call may have been acted on
	for attempt := range attempts {
		if attempt > 0 {
			if c.sleep(ctx, c.retryDelay(attempt-1, lastHeader)) != nil {
				break // the caller gave up while we waited
			}
		}
		prior := ambiguousSoFar
		status, hdr, resBody, err := c.attempt(ctx, method, rawURL, body, idemKey, timeout)
		if err != nil {
			last, lastHeader = networkError(err), nil
			last.PriorAttemptAmbiguous = prior
			ambiguousSoFar = true
			if ctx.Err() != nil {
				break
			}
			continue
		}
		if status >= 200 && status < 300 {
			return status, resBody, nil
		}
		last, lastHeader = parseError(status, hdr, resBody), hdr
		if hdr.Get("Idempotent-Replayed") == "true" {
			break // NexPay's stored original answer: definitive, returned as is
		}
		last.PriorAttemptAmbiguous = prior
		if last.Ambiguous() {
			ambiguousSoFar = true
		}
		if status != http.StatusTooManyRequests && status < 500 {
			break
		}
	}
	c.log.Warn().Str("method", method).Int("status", last.Status).Str("code", last.Code).
		Str("request_id", last.RequestID).Msg("nexpay call failed")
	return 0, nil, last
}

// attempt signs and sends one try with a fresh timestamp and nonce.
func (c *Client) attempt(ctx context.Context, method, rawURL string, body []byte, idemKey string, timeout time.Duration) (int, http.Header, []byte, error) {
	actx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var rdr io.Reader
	if len(body) > 0 {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(actx, method, rawURL, rdr)
	if err != nil {
		return 0, nil, nil, err
	}
	// net/http may silently re-send a request with a replayable body on a reused
	// connection, with the SAME nonce: NexPay would answer 401 replay and hide
	// that the first copy may have been accepted. Our own retry re-signs.
	req.GetBody = nil
	nonce, err := NewNonce()
	if err != nil {
		return 0, nil, nil, err
	}
	ts := strconv.FormatInt(c.clk.Now().Unix(), 10)
	target := req.URL.RequestURI() // exactly what goes on the request line
	req.Header.Set("X-NexPay-Key", c.keyID)
	req.Header.Set("X-NexPay-Timestamp", ts)
	req.Header.Set("X-NexPay-Nonce", nonce)
	req.Header.Set("X-NexPay-Signature", Sign(c.priv, SigningString(method, target, ts, nonce, idemKey, body)))
	req.Header.Set("Accept", "application/json")
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
	if err != nil {
		return 0, nil, nil, err
	}
	return res.StatusCode, res.Header, b, nil
}

// retryDelay after failed attempt n (0-based): Retry-After seconds capped at
// 4 s when given, else min(0.5 s * 2^n, 4 s) plus a jitter in [0, that].
func (c *Client) retryDelay(n int, h http.Header) time.Duration {
	if ra := strings.TrimSpace(h.Get("Retry-After")); ra != "" {
		if secs, err := strconv.ParseFloat(ra, 64); err == nil && secs >= 0 && !math.IsInf(secs, 0) && !math.IsNaN(secs) {
			// clamp before converting: a huge value would overflow Duration
			return time.Duration(min(secs, retryCap.Seconds()) * float64(time.Second))
		}
	}
	backoff := min(retryBase<<n, retryCap)
	j := c.rand()
	if j < 0 || j >= 1 || math.IsNaN(j) {
		j = 0
	}
	return backoff + time.Duration(j*float64(backoff))
}

var integerRe = regexp.MustCompile(`^-?[0-9]{1,18}$`)

// parseTransaction reads a Transaction object; anything else is invalid_response.
func parseTransaction(status int, body []byte) (Transaction, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil || m == nil {
		return Transaction{}, invalidResponse(status, "response is not a JSON object")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Transaction{}, invalidResponse(status, "response has trailing data")
	}
	var tx Transaction
	for key, dst := range map[string]*string{"id": &tx.ID, "status": &tx.Status, "reference": &tx.Reference, "failure_code": &tx.FailureCode} {
		switch v := m[key].(type) {
		case nil:
		case string:
			*dst = v
		default:
			return Transaction{}, invalidResponse(status, "transaction "+key+" is not a string")
		}
	}
	if tx.ID == "" {
		return Transaction{}, invalidResponse(status, "transaction has no id")
	}
	switch v := m["amount"].(type) {
	case nil:
	case json.Number:
		if !integerRe.MatchString(v.String()) {
			return Transaction{}, invalidResponse(status, "transaction amount is not a whole number")
		}
		n, err := strconv.ParseInt(v.String(), 10, 64)
		if err != nil {
			return Transaction{}, invalidResponse(status, "transaction amount is out of range")
		}
		tx.Amount = n
	default:
		return Transaction{}, invalidResponse(status, "transaction amount is not a number")
	}
	return tx, nil
}
