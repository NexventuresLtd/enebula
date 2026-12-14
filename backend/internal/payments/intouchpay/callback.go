package intouchpay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/enebula/charge/internal/payments"
)

// ParseWebhook reads an IntouchPay callback, as legacy's
// /api/payments/callback did:
//
//   - authentication: the registered callback URL carries ?key=<secret>; the
//     key is compared in constant time with INTOUCHPAY_CALLBACK_SECRET. A
//     wrong or missing key is ErrWebhookUnauthorized. An empty secret accepts
//     every delivery: development only (production refuses to boot with
//     IntouchPay configured and no secret, config.ProductionProblems);
//   - body: JSON, {"jsonpayload": {requesttransactionid, transactionid,
//     responsecode, ...}} or the same fields at the top level; our reference
//     must be in requesttransactionid, else ErrWebhookMalformed;
//   - outcome: decided only by the callback's own responsecode (ClassifyCode).
//     A pending or unknown code is acknowledged with no effect (Ignore). A
//     successful or failed one NeedsConfirmation: the callback is not signed,
//     so the payments service confirms the claimed outcome with a signed
//     Status read before applying it (a forged FAILED cannot end a payment).
//
// IntouchPay sends no event id: EventID is "intouchpay:<reference>:<status>",
// prefixed so it cannot collide with another provider's ids, so a redelivery
// of the same outcome is a duplicate. ProviderRef packs the callback's gateway
// transactionid (empty when absent); the service uses it only to poll a
// payment that has no stored provider reference, and records it then.
func (p *Provider) ParseWebhook(_ context.Context, _ http.Header, q url.Values, raw []byte) (payments.WebhookEvent, error) {
	if !p.keyOK(q.Get("key")) {
		return payments.WebhookEvent{}, payments.ErrWebhookUnauthorized
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var body map[string]any
	if err := dec.Decode(&body); err != nil || body == nil {
		return payments.WebhookEvent{}, fmt.Errorf("%w: not a JSON object", payments.ErrWebhookMalformed)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return payments.WebhookEvent{}, fmt.Errorf("%w: trailing data", payments.ErrWebhookMalformed)
	}
	payload := body
	if inner, ok := body["jsonpayload"]; ok {
		obj, ok := inner.(map[string]any)
		if !ok {
			return payments.WebhookEvent{}, fmt.Errorf("%w: jsonpayload is not an object", payments.ErrWebhookMalformed)
		}
		payload = obj
	}
	ref := str(payload["requesttransactionid"])
	if !validReference(ref) {
		return payments.WebhookEvent{}, fmt.Errorf("%w: requesttransactionid missing or invalid", payments.ErrWebhookMalformed)
	}
	code := str(payload["responsecode"])
	st := ClassifyCode(code)
	ev := payments.WebhookEvent{
		EventID: "intouchpay:" + ref + ":" + string(st), EventType: "callback", Reference: ref, Status: st,
	}
	if gw := str(payload["transactionid"]); gw != "" && len(gw) <= maxReferenceSize {
		ev.ProviderRef = PackReference(ref, gw)
	}
	switch st {
	case payments.StatusPending:
		// "PENDING in a completion callback is unexpected — leave the payment as-is."
		ev.Ignore = true
	case payments.StatusSuccessful:
		ev.NeedsConfirmation = true
	case payments.StatusFailed:
		ev.FailureCode = failureCode(code)
		ev.NeedsConfirmation = true
	}
	return ev, nil
}

// keyOK compares the delivered key with the secret in constant time (both
// hashed first, so the comparison does not reveal the secret's length).
func (p *Provider) keyOK(got string) bool {
	if p.secret == "" {
		return true
	}
	a, b := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(p.secret))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

// validReference: non-empty, at most 64 visible ASCII characters.
func validReference(s string) bool {
	if s == "" || len(s) > maxReferenceSize {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}
