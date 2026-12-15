package server

import (
	"github.com/gofiber/fiber/v3"

	"github.com/enebula/charge/api"
)

const openAPIPath = APIPrefix + "/openapi.yaml"

// openAPI answers the API's contract. It is public, like the health report:
// it describes the routes and holds no data.
func openAPI(c fiber.Ctx) error {
	c.Set(fiber.HeaderContentType, "application/yaml")
	return c.Send(api.Spec)
}
