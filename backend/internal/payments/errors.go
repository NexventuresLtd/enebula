package payments

import "errors"

// Errors a caller can cause. The handlers map them to API errors.
var (
	ErrAmountTooLow           = errors.New("payments: amount is below the minimum top-up")
	ErrInvalidPhone           = errors.New("payments: phone number cannot be used for this channel")
	ErrInvalidChannel         = errors.New("payments: unknown channel")
	ErrChannelUnavailable     = errors.New("payments: no provider collects this channel")
	ErrIdempotencyKeyRequired = errors.New("payments: an Idempotency-Key is required")
	ErrInvalidIdempotencyKey  = errors.New("payments: the Idempotency-Key is too long or has control characters")
	ErrIdempotencyConflict    = errors.New("payments: Idempotency-Key already used for a different top-up")
	ErrNotFound               = errors.New("payments: not found")
	ErrWebhookUnauthorized    = errors.New("payments: webhook authentication failed")
	ErrWebhookMalformed       = errors.New("payments: webhook body is malformed")
)

// errProviderRefMismatch: an event for our reference carries another
// provider transaction id than the one we recorded; it is never applied.
var errProviderRefMismatch = errors.New("payments: provider reference does not match the payment")

// ProviderError is a provider-neutral failure of a provider call. Ambiguous
// means the provider may have acted on the request anyway (no answer, 5xx,
// still in progress...): the payment must stay pending and be settled by
// webhook or reconciliation, never treated as refused. A non-ambiguous error
// is a definitive refusal: nothing was created.
type ProviderError struct {
	Code       string // provider error code, e.g. invalid_phone; safe to store
	HTTPStatus int    // 0 when no answer arrived
	Ambiguous  bool
	Err        error
}

func (e *ProviderError) Error() string {
	if e.Err != nil {
		return "payments: provider error " + e.Code + ": " + e.Err.Error()
	}
	return "payments: provider error " + e.Code
}

func (e *ProviderError) Unwrap() error { return e.Err }

// classify reads a provider error: anything that is not a definitive
// ProviderError (or an error exposing Ambiguous() false) is ambiguous, the
// safe reading for money.
func classify(err error) (code string, httpStatus int, ambiguous bool) {
	var pe *ProviderError
	if errors.As(err, &pe) {
		return pe.Code, pe.HTTPStatus, pe.Ambiguous
	}
	var amb interface{ Ambiguous() bool }
	if errors.As(err, &amb) {
		return "provider_error", 0, amb.Ambiguous()
	}
	return "provider_error", 0, true
}
