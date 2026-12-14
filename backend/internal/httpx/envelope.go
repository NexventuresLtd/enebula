// Package httpx holds the HTTP conventions every endpoint shares: the JSON
// envelope, the request id, pagination parsing and the error handler.
//
// Success:  {"data": ..., "meta": ...}            (meta omitted when absent)
// Failure:  {"error": {"code", "message", "request_id"}}
package httpx

import (
	"github.com/gofiber/fiber/v3"
)

type successBody struct {
	Data any `json:"data"`
	Meta any `json:"meta,omitempty"`
}

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

// OK answers 200 with the success envelope. Only the first meta value is used;
// a nil meta is treated as absent.
func OK(c fiber.Ctx, data any, meta ...any) error {
	return Respond(c, fiber.StatusOK, data, meta...)
}

// Respond answers with the success envelope and an explicit status (201 for a
// created resource, 503 for the degraded health report).
func Respond(c fiber.Ctx, status int, data any, meta ...any) error {
	body := successBody{Data: data}
	if len(meta) > 0 {
		body.Meta = meta[0]
	}
	return c.Status(status).JSON(body)
}

// Fail answers with the error envelope. code is a stable machine-readable
// snake_case string; message is safe to show to the user and must not contain
// internal detail, secrets or personal data.
func Fail(c fiber.Ctx, status int, code, message string) error {
	return c.Status(status).JSON(errorBody{Error: errorDetail{
		Code:      code,
		Message:   message,
		RequestID: RequestIDOf(c),
	}})
}
