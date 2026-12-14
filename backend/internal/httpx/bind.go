package httpx

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gofiber/fiber/v3"
)

// errInvalidBody is the one answer for a body BindJSON refuses.
var errInvalidBody = NewError(http.StatusBadRequest, "invalid_body",
	"The request body must be one JSON object with only the documented fields.")

// BindJSON decodes the request body into v strictly: exactly one JSON value
// (surrounding whitespace allowed), no unknown fields, no trailing data, not
// empty. The Content-Type header is not required. Any refusal is a 400
// invalid_body *APIError, so a handler can simply return it.
func BindJSON(c fiber.Ctx, v any) error {
	body := c.Body()
	if len(bytes.TrimSpace(body)) == 0 {
		return errInvalidBody
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errInvalidBody
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errInvalidBody // trailing data
	}
	return nil
}
