package httpx

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog"
)

// APIError is an error a handler (or a helper such as ParsePage) can simply
// return and have ErrorHandler render as the error envelope with its own status
// and machine-readable code. Message must be safe to show to the user.
type APIError struct {
	Status  int
	Code    string
	Message string
}

// NewError builds an APIError.
func NewError(status int, code, message string) *APIError {
	return &APIError{Status: status, Code: code, Message: message}
}

func (e *APIError) Error() string { return e.Message }

// ErrorHandler is the fiber error handler that turns every returned error into
// the error envelope. An APIError with a 4xx status and framework errors (404,
// 405, 413, ...) keep their status and message; anything else, and every 5xx,
// becomes a generic internal_error so internal detail never reaches the client.
// The cause of a 5xx is logged with the request id.
func ErrorHandler(l zerolog.Logger) fiber.ErrorHandler {
	return func(c fiber.Ctx, err error) error {
		var ae *APIError
		if errors.As(err, &ae) && ae.Status >= http.StatusBadRequest && ae.Status < http.StatusInternalServerError {
			return Fail(c, ae.Status, ae.Code, ae.Message)
		}
		var fe *fiber.Error
		if errors.As(err, &fe) && fe.Code < http.StatusInternalServerError {
			return Fail(c, fe.Code, codeFor(fe.Code), fe.Message)
		}
		l.Error().Err(err).Str("request_id", RequestIDOf(c)).Msg("request failed")
		return FailInternal(c)
	}
}

// FailInternal answers 500 internal_error with a message that reveals nothing
// about the cause. Use it after logging the real error.
func FailInternal(c fiber.Ctx) error {
	return Fail(c, http.StatusInternalServerError, "internal_error", "Something went wrong on our side. Please try again.")
}

func codeFor(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "bad_request"
	case http.StatusUnauthorized:
		return "unauthorized"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusTooManyRequests:
		return "rate_limited"
	}
	if t := http.StatusText(status); t != "" {
		return strings.ToLower(strings.ReplaceAll(t, " ", "_"))
	}
	return "bad_request"
}
