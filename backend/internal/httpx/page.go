package httpx

import (
	"errors"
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
// negative offset or a value that is not a whole number returns an error;
// handlers answer it with Fail(c, 400, "invalid_pagination", err.Error()).
func ParsePage(c fiber.Ctx) (Page, error) {
	p := Page{Limit: DefaultLimit}

	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return Page{}, errors.New("limit must be a whole number from 1 to 100")
		}
		p.Limit = min(n, MaxLimit)
	}
	if v := c.Query("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return Page{}, errors.New("offset must be a whole number, 0 or more")
		}
		p.Offset = n
	}
	return p, nil
}
