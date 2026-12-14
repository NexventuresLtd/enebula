package nexpaytest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/enebula/charge/internal/payments/nexpay"
)

// EventType is NexPay's webhook event type for a transaction status.
func EventType(status string) string {
	switch status {
	case "SUCCESSFUL":
		return "payment.succeeded"
	case "FAILED", "CANCELLED":
		return "payment.failed"
	case "EXPIRED":
		return "payment.expired"
	case "REFUNDED", "REVERSED":
		return "payment.refunded"
	}
	return "payment." + strings.ToLower(status)
}

type webhookData struct {
	ID          string  `json:"id"`
	Type        string  `json:"type"`
	Reference   string  `json:"reference"`
	Status      string  `json:"status"`
	Amount      int64   `json:"amount"`
	FailureCode *string `json:"failure_code"`
}

type envelope struct {
	ID          string      `json:"id"`
	Type        string      `json:"type"`
	CreatedAt   string      `json:"created_at"`
	Environment string      `json:"environment"`
	Data        webhookData `json:"data"`
}

// SignedWebhook builds a delivery as NexPay sends it: the envelope
// {"id","type","created_at","environment","data":{"id","type","reference",
// "status","amount","failure_code"}} and the headers X-NexPay-Event-Id,
// X-NexPay-Event-Type, X-NexPay-Timestamp (the fake's clock) and
// X-NexPay-Signature = base64(Ed25519(timestamp + "." + body)). eventType ""
// derives the type from tx.Status. Event ids are UUIDs, as NexPay's are.
func (s *Server) SignedWebhook(eventType string, tx nexpay.Transaction) (http.Header, []byte) {
	if eventType == "" {
		eventType = EventType(tx.Status)
	}
	var fc *string
	if tx.FailureCode != "" {
		code := tx.FailureCode
		fc = &code
	}
	now := s.opts.clk.Now().UTC()
	env := envelope{
		ID: uuid.NewString(), Type: eventType, CreatedAt: now.Format(time.RFC3339Nano), Environment: "sandbox",
		Data: webhookData{ID: tx.ID, Type: "collection", Reference: tx.Reference, Status: tx.Status, Amount: tx.Amount, FailureCode: fc},
	}
	body, err := json.Marshal(env)
	if err != nil {
		panic(err)
	}
	ts := strconv.FormatInt(now.Unix(), 10)
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("User-Agent", "NexPay-Webhooks/1.0")
	h.Set("X-NexPay-Event-Id", env.ID)
	h.Set("X-NexPay-Event-Type", eventType)
	h.Set("X-NexPay-Timestamp", ts)
	h.Set("X-NexPay-Signature", s.SignWebhookBody(ts, body))
	return h, body
}

// SignWebhookBody signs timestamp + "." + body with the fake's webhook key (for
// tests that craft stale, future or tampered deliveries).
func (s *Server) SignWebhookBody(timestamp string, body []byte) string {
	s.mu.Lock()
	key := s.webhook
	s.mu.Unlock()
	msg := append([]byte(timestamp+"."), body...)
	return base64.StdEncoding.EncodeToString(ed25519.Sign(key, msg))
}

var deliverClient = &http.Client{Timeout: 10 * time.Second}

// Deliver POSTs a webhook to url with the given headers and body. The caller
// closes the response body.
func (s *Server) Deliver(ctx context.Context, url string, h http.Header, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, vs := range h {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	return deliverClient.Do(req)
}
