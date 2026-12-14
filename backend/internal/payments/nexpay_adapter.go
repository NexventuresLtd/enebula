package payments

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/rs/zerolog"

	"github.com/enebula/charge/internal/payments/nexpay"
	"github.com/enebula/charge/internal/phone"
)

// Provider names (payments.provider, webhook paths).
const (
	NexPayName     = "nexpay"
	IntouchPayName = "intouchpay"
)

// topupDescription is what the payer sees on the MoMo prompt: no personal data.
const topupDescription = "Enebula wallet top-up"

// NexPayProvider adapts the signed NexPay client (MTN MoMo collections) to
// Provider and WebhookProvider.
type NexPayProvider struct {
	c   *nexpay.Client
	log zerolog.Logger
}

// NewNexPayProvider wraps c.
func NewNexPayProvider(c *nexpay.Client, log zerolog.Logger) *NexPayProvider {
	return &NexPayProvider{c: c, log: log}
}

// Name is "nexpay".
func (p *NexPayProvider) Name() string { return NexPayName }

// mapStatus maps NexPay's upper-case status. Anything unknown (or written
// differently) is pending: never successful by accident.
func (p *NexPayProvider) mapStatus(raw string) Status {
	switch raw {
	case "SUCCESSFUL":
		return StatusSuccessful
	case "FAILED":
		return StatusFailed
	case "CANCELLED":
		return StatusCancelled
	case "EXPIRED":
		return StatusExpired
	case "REFUNDED":
		return StatusRefunded
	case "REVERSED":
		return StatusReversed
	case "PENDING", "CREATED", "PROCESSING":
		return StatusPending
	}
	s := raw
	if len(s) > 32 {
		s = s[:32]
	}
	p.log.Warn().Str("provider", NexPayName).Str("nexpay_status", s).Msg("unknown NexPay status read as pending")
	return StatusPending
}

// providerError turns a nexpay error into a ProviderError. A local
// validation refusal never reached NexPay: definitive. Anything unexpected is
// ambiguous.
func providerError(err error) error {
	var ne *nexpay.Error
	if errors.As(err, &ne) {
		return &ProviderError{Code: ne.Code, HTTPStatus: ne.Status, Ambiguous: ne.Ambiguous(), Err: err}
	}
	if errors.Is(err, nexpay.ErrValidation) || errors.Is(err, nexpay.ErrConfig) {
		return &ProviderError{Code: "invalid_request", Ambiguous: false, Err: err}
	}
	return &ProviderError{Code: "provider_error", Ambiguous: true, Err: err}
}

// Collect is POST /api/v1/payments with the reference as Idempotency-Key and
// no callback_url (the webhook URL is registered in the NexPay console).
func (p *NexPayProvider) Collect(ctx context.Context, r CollectRequest) (CollectResult, error) {
	tx, err := p.c.CreatePayment(ctx, nexpay.CreatePaymentInput{
		AmountRWF: r.AmountRWF, Phone: phone.ForNexPay(r.Phone), Reference: r.Reference,
		Description: r.Description, IdempotencyKey: r.IdempotencyKey,
	})
	if err != nil {
		return CollectResult{}, providerError(err)
	}
	if tx.Reference != "" && tx.Reference != r.Reference {
		// Not our payment's answer: we cannot tell what happened to ours.
		return CollectResult{}, &ProviderError{Code: "reference_mismatch", HTTPStatus: 200, Ambiguous: true,
			Err: errors.New("nexpay answered with another reference")}
	}
	return CollectResult{ProviderRef: tx.ID, Status: p.mapStatus(tx.Status), AmountRWF: tx.Amount, FailureCode: tx.FailureCode}, nil
}

// Status is GET /api/v1/payments/{id}; the answer must be for reference.
func (p *NexPayProvider) Status(ctx context.Context, providerRef, reference string) (StatusResult, error) {
	tx, err := p.c.GetPayment(ctx, providerRef)
	if err != nil {
		return StatusResult{}, providerError(err)
	}
	if reference != "" && tx.Reference != "" && tx.Reference != reference {
		return StatusResult{}, &ProviderError{Code: "reference_mismatch", HTTPStatus: 200, Ambiguous: true,
			Err: errors.New("nexpay transaction belongs to another reference")}
	}
	return StatusResult{Status: p.mapStatus(tx.Status), AmountRWF: tx.Amount, FailureCode: tx.FailureCode}, nil
}

// nexpayEvents are the event types about a collection's status.
var nexpayEvents = map[string]bool{
	"payment.succeeded": true, "payment.failed": true, "payment.expired": true, "payment.refunded": true,
}

// ParseWebhook verifies the delivery (timestamp within 300 s, Ed25519 over
// timestamp "." raw body) and only then parses it. The X-NexPay-Event-Id
// header must equal the envelope id; event ids are opaque strings.
func (p *NexPayProvider) ParseWebhook(ctx context.Context, h http.Header, _ url.Values, raw []byte) (WebhookEvent, error) {
	if !p.c.VerifyWebhook(ctx, h.Get("X-NexPay-Timestamp"), h.Get("X-NexPay-Signature"), raw) {
		return WebhookEvent{}, ErrWebhookUnauthorized
	}
	var env struct {
		ID   *string          `json:"id"`
		Type string           `json:"type"`
		Data *json.RawMessage `json:"data"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&env); err != nil {
		return WebhookEvent{}, fmt.Errorf("%w: not a JSON envelope", ErrWebhookMalformed)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return WebhookEvent{}, fmt.Errorf("%w: trailing data", ErrWebhookMalformed)
	}
	hdr := h.Get("X-NexPay-Event-Id")
	if env.ID == nil || *env.ID == "" || len(*env.ID) > 200 || hdr != *env.ID {
		return WebhookEvent{}, fmt.Errorf("%w: event id missing or not matching X-NexPay-Event-Id", ErrWebhookMalformed)
	}
	ev := WebhookEvent{EventID: *env.ID, EventType: env.Type}
	if !nexpayEvents[env.Type] {
		ev.Ignore = true // ping or an event we do not act on
		return ev, nil
	}
	if env.Data == nil {
		return WebhookEvent{}, fmt.Errorf("%w: no data", ErrWebhookMalformed)
	}
	var d struct {
		ID          string      `json:"id"`
		Type        *string     `json:"type"`
		Reference   string      `json:"reference"`
		Status      string      `json:"status"`
		Amount      json.Number `json:"amount"`
		FailureCode *string     `json:"failure_code"`
	}
	dd := json.NewDecoder(bytes.NewReader(*env.Data))
	dd.UseNumber()
	if err := dd.Decode(&d); err != nil {
		return WebhookEvent{}, fmt.Errorf("%w: data is not a transaction", ErrWebhookMalformed)
	}
	if d.Type != nil && *d.Type != "collection" {
		ev.Ignore = true // a payout or other transaction type
		return ev, nil
	}
	if d.Reference == "" || d.ID == "" {
		return WebhookEvent{}, fmt.Errorf("%w: transaction id or reference missing", ErrWebhookMalformed)
	}
	if d.Amount != "" {
		n, err := strconv.ParseInt(string(d.Amount), 10, 64)
		if err != nil || n < 0 {
			return WebhookEvent{}, fmt.Errorf("%w: amount is not a whole number", ErrWebhookMalformed)
		}
		ev.AmountRWF = n
	}
	ev.Reference, ev.ProviderRef, ev.Status = d.Reference, d.ID, p.mapStatus(strings.TrimSpace(d.Status))
	if d.FailureCode != nil {
		ev.FailureCode = *d.FailureCode
	}
	return ev, nil
}
