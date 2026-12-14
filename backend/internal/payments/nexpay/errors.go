package nexpay

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// ErrConfig marks a client that cannot be built: the key id, the private key,
// the base URL or the webhook key is missing or unreadable. Its messages never
// carry the key text, the key file's contents or the configured path (a
// mis-set NEXPAY_PRIVATE_KEY can hold key material that is then read as a path).
var ErrConfig = errors.New("nexpay: configuration error")

func configError(msg string) error { return fmt.Errorf("%w: %s", ErrConfig, msg) }

// ErrValidation marks a request refused locally, before any network I/O.
var ErrValidation = errors.New("nexpay: invalid request")

// ValidationError is a request refused locally; errors.Is(err, ErrValidation).
type ValidationError struct{ Field, Message string }

func (e *ValidationError) Error() string { return "nexpay: invalid " + e.Field + ": " + e.Message }

// Is makes errors.Is(err, ErrValidation) true.
func (e *ValidationError) Is(target error) bool { return target == ErrValidation }

func invalid(field, msg string) error { return &ValidationError{Field: field, Message: msg} }

// Error is a NexPay answer other than success, {"error":{"code","message","request_id"}}.
// Status is 0 when no answer arrived (network error or timeout): the request
// may have been accepted anyway.
type Error struct {
	Status    int
	Code      string
	Message   string
	RequestID string
	// PriorAttemptAmbiguous: an earlier attempt of the same call was ambiguous,
	// so this later (definitive-looking) answer does not rule the payment out.
	PriorAttemptAmbiguous bool
}

// Error never includes request headers or bodies.
func (e Error) Error() string { return fmt.Sprintf("NexPay %d %s: %s", e.Status, e.Code, e.Message) }

// Ambiguous reports whether NexPay may have acted on the request anyway, so
// the caller must settle by webhook or by reading the payment back and never
// treat it as a refusal. True for:
//   - no answer (status 0: network error or timeout), 429 and any 5xx;
//   - 409 request_in_progress (NexPay is still processing the same key);
//   - invalid_response on a 2xx (NexPay accepted it; we could not read the answer);
//   - any error after an earlier ambiguous attempt of the same call
//     (PriorAttemptAmbiguous): a later 401/403/409/422 does not rule out that
//     the first copy created the payment. Only NexPay's stored original answer
//     (Idempotent-Replayed: true) is definitive.
func (e Error) Ambiguous() bool {
	switch {
	case e.Status == 0, e.Status == 429, e.Status >= 500, e.PriorAttemptAmbiguous:
		return true
	case e.Code == codeInProgress:
		return true
	case e.Code == codeInvalidResponse && e.Status >= 200 && e.Status < 300:
		return true
	}
	return false
}

const (
	codeInProgress      = "request_in_progress"
	codeInvalidResponse = "invalid_response"
)

// parseError reads NexPay's error envelope; anything else is unknown_error
// with the X-Request-Id header. The raw body is never put in the message.
func parseError(status int, h http.Header, body []byte) *Error {
	e := &Error{Status: status, Code: "unknown_error", Message: http.StatusText(status), RequestID: h.Get("X-Request-Id")}
	if e.Message == "" {
		e.Message = "error"
	}
	var env struct {
		Error *struct {
			Code      any `json:"code"`
			Message   any `json:"message"`
			RequestID any `json:"request_id"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &env) != nil || env.Error == nil {
		return e
	}
	if s, ok := env.Error.Code.(string); ok && s != "" {
		e.Code = s
	}
	if s, ok := env.Error.Message.(string); ok && s != "" {
		e.Message = s
	}
	if s, ok := env.Error.RequestID.(string); ok && s != "" {
		e.RequestID = s
	}
	return e
}

// networkError is status 0 with only the Go error type as message: never the
// URL (url.Error carries it), never key material.
func networkError(err error) *Error {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		err = ue.Err
	}
	return &Error{Status: 0, Code: "network_error", Message: fmt.Sprintf("%T", err)}
}

func invalidResponse(status int, msg string) *Error {
	return &Error{Status: status, Code: codeInvalidResponse, Message: msg}
}
