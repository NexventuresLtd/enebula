package httpx_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/httpx"
)

func TestBindJSON_Strict(t *testing.T) {
	app := newApp(nil)
	app.Post("/", func(c fiber.Ctx) error {
		var body struct {
			Name  string `json:"name"`
			Count *int   `json:"count"`
		}
		if err := httpx.BindJSON(c, &body); err != nil {
			return err
		}
		return httpx.OK(c, body)
	})

	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"valid", `{"name": "x", "count": 2}`, true},
		{"valid with surrounding whitespace", " \n{\"name\": \"x\"}\n ", true},
		{"unknown field", `{"name": "x", "colour": "red"}`, false},
		{"trailing garbage", `{"name": "x"} garbage`, false},
		{"second object", `{"name": "x"}{"name": "y"}`, false},
		{"empty body", ``, false},
		{"whitespace only", `   `, false},
		{"not an object", `[1, 2]`, false},
		{"wrong type", `{"count": "two"}`, false},
		{"truncated", `{"name": "x"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
			resp, raw := do(t, app, req) // no Content-Type: it is not required
			if tc.ok {
				assert.Equal(t, http.StatusOK, resp.StatusCode, "%s", raw)
				return
			}
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "%s", raw)
			var env errEnvelope
			require.NoError(t, json.Unmarshal(raw, &env))
			assert.Equal(t, "invalid_body", env.Error.Code)
		})
	}
}
