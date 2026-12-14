package httpx

import (
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

// RequestIDHeader carries the request id on requests and responses.
const RequestIDHeader = "X-Request-ID"

type ctxKey struct{}

// RequestID is middleware that gives every request an id, echoes it in the
// X-Request-ID response header and stores it for Fail and the request logger.
// A client-supplied id is reused only if it is short and made of letters,
// digits, dot, dash or underscore; anything else is replaced by a new UUID.
func RequestID() fiber.Handler {
	return func(c fiber.Ctx) error {
		id := c.Get(RequestIDHeader)
		if !validRequestID(id) {
			id = uuid.NewString()
		}
		c.Locals(ctxKey{}, id)
		c.Set(RequestIDHeader, id)
		return c.Next()
	}
}

// RequestIDOf returns the id set by RequestID, or "" if the middleware did not run.
func RequestIDOf(c fiber.Ctx) string {
	id, _ := c.Locals(ctxKey{}).(string)
	return id
}

func validRequestID(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		switch {
		case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9',
			b == '-', b == '_', b == '.':
		default:
			return false
		}
	}
	return true
}
