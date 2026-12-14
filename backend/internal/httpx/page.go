package httpx

import (
	"net/http"
	"strconv"

	"github.com/gofiber/fiber/v3"
)

// Pagination limits shared by every list endpoint.
const (
	DefaultLimit = 20
	MaxLimit     = 100
)

// Page is the validated limit/offset of a list request.
type Page struct{ Limit, Offset int }

// ParsePage reads the limit and offset query parameters. A missing or empty
// limit is 20 and a limit above 100 is clamped to 100. A limit below 1, a
// negative offset or a value that is not a whole number returns an *APIError
// (400, code "invalid_pagination"), so a handler can simply return it and
// ErrorHandler answers with the 400 envelope.
func ParsePage(c fiber.Ctx) (Page, error) {
	p := Page{Limit: DefaultLimit}

	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return Page{}, errInvalidPage("limit must be a whole number from 1 to 100")
		}
		p.Limit = min(n, MaxLimit)
	}
	if v := c.Query("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return Page{}, errInvalidPage("offset must be a whole number, 0 or more")
		}
		p.Offset = n
	}
	return p, nil
}

func errInvalidPage(message string) error {
	return NewError(http.StatusBadRequest, "invalid_pagination", message)
}
