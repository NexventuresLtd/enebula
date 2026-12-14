package payments

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/gofiber/fiber/v3"

	"github.com/enebula/charge/internal/httpx"
)

// MaxWebhookBody is the largest webhook body accepted (413 above).
const MaxWebhookBody = 64 << 10

var (
	errWebhookUnauthorized = httpx.NewError(http.StatusUnauthorized, "unauthorized", "The delivery could not be verified.")
	errWebhookMalformed    = httpx.NewError(http.StatusBadRequest, "bad_request", "The delivery is malformed.")
	errWebhookTooLarge     = httpx.NewError(http.StatusRequestEntityTooLarge, "payload_too_large", "The delivery is too large.")
	errNoProvider          = httpx.NewError(http.StatusNotFound, "not_found", "Unknown payment provider.")
	errWebhookInternal     = errors.New("payments: webhook processing failed")
)

// webhookHandler receives provider's deliveries. The raw wire body (at most
// MaxWebhookBody, never Content-Encoded) is verified before anything is
// parsed. Memory is bounded by the server-wide BodyLimit (1 MiB, ruling R74):
// fasthttp reads the whole body, up to that limit, before any handler runs.
// The 64 KiB checks here refuse larger bodies (declared or received) before
// they are parsed or verified; they do not save memory. A 200 acknowledges ({"received":true}, plus
// "duplicate":true for a redelivery); a 401 never says why; a 500 makes the
// provider retry. Only the opaque event id, the payment id and the status
// are logged: never the body, the signature or a phone number.
func (s *Service) webhookHandler(provider string) fiber.Handler {
	return func(c fiber.Ctx) error {
		// A declared length over 64 KiB is refused before any parsing or
		// verification (the body was already buffered, within the 1 MiB
		// server limit). Only the raw wire bytes are used: an encoded body is
		// refused, never decoded (c.Body() would inflate it).
		if c.Request().Header.ContentLength() > MaxWebhookBody {
			return errWebhookTooLarge
		}
		if len(c.Request().Header.Peek(fiber.HeaderContentEncoding)) > 0 {
			s.log.Warn().Str("provider", provider).Msg("webhook refused: encoded body")
			return errWebhookMalformed
		}
		raw := c.BodyRaw()
		if len(raw) > MaxWebhookBody {
			return errWebhookTooLarge
		}
		h := http.Header{}
		for k, vs := range c.GetReqHeaders() {
			for _, v := range vs {
				h.Add(k, v)
			}
		}
		body := append([]byte(nil), raw...) // fiber reuses its buffers
		// The query is passed on for providers that authenticate with it
		// (IntouchPay's ?key=); it is never logged.
		q, _ := url.ParseQuery(string(c.Request().URI().QueryString()))
		res, err := s.handleWebhook(c.Context(), provider, h, q, body)
		switch {
		case errors.Is(err, ErrNotFound):
			return errNoProvider
		case errors.Is(err, ErrWebhookUnauthorized):
			s.log.Warn().Str("provider", provider).Msg("webhook refused: verification failed")
			return errWebhookUnauthorized
		case errors.Is(err, ErrWebhookMalformed):
			s.log.Warn().Str("provider", provider).Msg("webhook refused: malformed")
			return errWebhookMalformed
		case err != nil:
			s.log.Error().Str("provider", provider).Str("event_id", res.EventID).Str("error_code", errCode(err)).
				Msg("webhook processing failed; the provider will retry")
			return errWebhookInternal
		}
		ev := s.log.Info().Str("provider", provider).Str("event_id", res.EventID).Str("outcome", res.Outcome).
			Bool("duplicate", res.Duplicate)
		if res.PaymentID != [16]byte{} {
			ev = ev.Str("payment_id", res.PaymentID.String()).Str("status", string(res.Status))
		}
		ev.Msg("webhook received")
		if provider == IntouchPayName {
			// The answer IntouchPay expects, so it stops retrying.
			return c.Status(http.StatusOK).JSON(fiber.Map{"message": "success", "success": true, "request_id": res.Reference})
		}
		out := fiber.Map{"received": true}
		if res.Duplicate {
			out["duplicate"] = true
		}
		return c.Status(http.StatusOK).JSON(out)
	}
}
