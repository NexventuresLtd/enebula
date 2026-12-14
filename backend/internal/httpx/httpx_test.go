package httpx_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/httpx"
)

// errEnvelope is the documented error body.
type errEnvelope struct {
	Error struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		RequestID string `json:"request_id"`
	} `json:"error"`
}

// newApp returns an app with the request-id middleware and the envelope error handler.
func newApp(logs *bytes.Buffer) *fiber.App {
	l := zerolog.New(io.Discard)
	if logs != nil {
		l = zerolog.New(logs)
	}
	app := fiber.New(fiber.Config{ErrorHandler: httpx.ErrorHandler(l)})
	app.Use(httpx.RequestID())
	return app
}

func do(t *testing.T, app *fiber.App, req *http.Request) (*http.Response, []byte) {
	t.Helper()
	resp, err := app.Test(req)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	return resp, body
}

func TestErrorEnvelope(t *testing.T) {
	app := newApp(nil)
	app.Get("/boom", func(c fiber.Ctx) error {
		return httpx.Fail(c, http.StatusBadRequest, "bad_thing", "That did not work.")
	})

	resp, body := do(t, app, httptest.NewRequest(http.MethodGet, "/boom", nil))

	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("Content-Type"), "application/json")
	rid := resp.Header.Get("X-Request-ID")
	require.NotEmpty(t, rid, "request id header must be set")

	var got struct {
		Error struct {
			Code      string `json:"code"`
			Message   string `json:"message"`
			RequestID string `json:"request_id"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(body, &got))
	assert.Equal(t, "bad_thing", got.Error.Code)
	assert.Equal(t, "That did not work.", got.Error.Message)
	assert.Equal(t, rid, got.Error.RequestID)

	// Exactly one top-level key, exactly three error keys.
	var raw map[string]map[string]any
	require.NoError(t, json.Unmarshal(body, &raw))
	require.Len(t, raw, 1)
	assert.Len(t, raw["error"], 3)
}

func TestRequestID_ReusesSafeIncomingValueAndReplacesUnsafeOnes(t *testing.T) {
	app := newApp(nil)
	app.Get("/", func(c fiber.Ctx) error { return httpx.OK(c, httpx.RequestIDOf(c)) })

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Request-ID", "client-abc_123.x")
	resp, body := do(t, app, req)
	assert.Equal(t, "client-abc_123.x", resp.Header.Get("X-Request-ID"))
	assert.JSONEq(t, `{"data":"client-abc_123.x"}`, string(body))

	for _, bad := range []string{strings.Repeat("a", 65), "has space", "semi;colon", "<script>"} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("X-Request-ID", bad)
		resp, _ := do(t, app, req)
		got := resp.Header.Get("X-Request-ID")
		assert.NotEqual(t, bad, got)
		assert.Len(t, got, 36, "replaced by a generated uuid")
	}

	// Two requests without a header get different ids.
	r1, _ := do(t, app, httptest.NewRequest(http.MethodGet, "/", nil))
	r2, _ := do(t, app, httptest.NewRequest(http.MethodGet, "/", nil))
	assert.NotEqual(t, r1.Header.Get("X-Request-ID"), r2.Header.Get("X-Request-ID"))
}

func TestOK_Envelope(t *testing.T) {
	app := newApp(nil)
	app.Get("/one", func(c fiber.Ctx) error { return httpx.OK(c, fiber.Map{"id": 7}) })
	app.Get("/list", func(c fiber.Ctx) error {
		return httpx.OK(c, []int{1, 2}, fiber.Map{"limit": 20, "offset": 0, "total": 2})
	})
	app.Get("/nil-meta", func(c fiber.Ctx) error { return httpx.OK(c, "x", nil) })
	app.Get("/created", func(c fiber.Ctx) error { return httpx.Respond(c, http.StatusCreated, fiber.Map{"id": 9}) })

	resp, body := do(t, app, httptest.NewRequest(http.MethodGet, "/one", nil))
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.JSONEq(t, `{"data":{"id":7}}`, string(body), "meta is omitted when absent")

	_, body = do(t, app, httptest.NewRequest(http.MethodGet, "/list", nil))
	assert.JSONEq(t, `{"data":[1,2],"meta":{"limit":20,"offset":0,"total":2}}`, string(body))

	_, body = do(t, app, httptest.NewRequest(http.MethodGet, "/nil-meta", nil))
	assert.JSONEq(t, `{"data":"x"}`, string(body), "a nil meta is treated as absent")

	resp, body = do(t, app, httptest.NewRequest(http.MethodGet, "/created", nil))
	assert.Equal(t, http.StatusCreated, resp.StatusCode)
	assert.JSONEq(t, `{"data":{"id":9}}`, string(body))
}

func TestErrorHandler_MapsErrorsToEnvelope(t *testing.T) {
	var logs bytes.Buffer
	app := newApp(&logs)
	app.Get("/teapot", func(c fiber.Ctx) error { return fiber.NewError(http.StatusTeapot, "short and stout") })
	app.Get("/wallet", func(c fiber.Ctx) error {
		return errors.New("pq: duplicate key value violates unique constraint wallet_pkey (password=hunter2)")
	})

	// Unknown route: fiber's own 404.
	resp, body := do(t, app, httptest.NewRequest(http.MethodGet, "/nope", nil))
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	var env errEnvelope
	require.NoError(t, json.Unmarshal(body, &env))
	assert.Equal(t, "not_found", env.Error.Code)
	assert.Equal(t, resp.Header.Get("X-Request-ID"), env.Error.RequestID)

	// 4xx fiber error keeps its status and message.
	resp, body = do(t, app, httptest.NewRequest(http.MethodGet, "/teapot", nil))
	assert.Equal(t, http.StatusTeapot, resp.StatusCode)
	require.NoError(t, json.Unmarshal(body, &env))
	assert.Equal(t, "short and stout", env.Error.Message)

	// Unknown errors become a generic 500 and never leak their text to the client.
	resp, body = do(t, app, httptest.NewRequest(http.MethodGet, "/wallet", nil))
	assert.Equal(t, http.StatusInternalServerError, resp.StatusCode)
	require.NoError(t, json.Unmarshal(body, &env))
	assert.Equal(t, "internal_error", env.Error.Code)
	assert.NotContains(t, string(body), "hunter2")
	assert.NotContains(t, string(body), "pq:")
	assert.Contains(t, logs.String(), "request failed", "the cause is logged server-side")
}

func pageOf(t *testing.T, query string) (httpx.Page, error) {
	t.Helper()
	app := fiber.New()
	var (
		p   httpx.Page
		err error
	)
	app.Get("/", func(c fiber.Ctx) error {
		p, err = httpx.ParsePage(c)
		return c.SendStatus(http.StatusOK)
	})
	target := "/"
	if query != "" {
		target += "?" + query
	}
	resp, rerr := app.Test(httptest.NewRequest(http.MethodGet, target, nil))
	require.NoError(t, rerr)
	require.NoError(t, resp.Body.Close())
	return p, err
}

func TestParsePage_BoundsAndDefaults(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		p, err := pageOf(t, "")
		require.NoError(t, err)
		assert.Equal(t, httpx.Page{Limit: 20, Offset: 0}, p)
	})
	t.Run("explicit values", func(t *testing.T) {
		p, err := pageOf(t, "limit=50&offset=40")
		require.NoError(t, err)
		assert.Equal(t, httpx.Page{Limit: 50, Offset: 40}, p)
	})
	t.Run("limit bounds", func(t *testing.T) {
		p, err := pageOf(t, "limit=1")
		require.NoError(t, err)
		assert.Equal(t, 1, p.Limit)

		p, err = pageOf(t, "limit=100")
		require.NoError(t, err)
		assert.Equal(t, 100, p.Limit)

		p, err = pageOf(t, "limit=101")
		require.NoError(t, err)
		assert.Equal(t, 100, p.Limit, "over the maximum is clamped")

		p, err = pageOf(t, "limit=999999999")
		require.NoError(t, err)
		assert.Equal(t, 100, p.Limit)
	})
	t.Run("empty values fall back to defaults", func(t *testing.T) {
		p, err := pageOf(t, "limit=&offset=")
		require.NoError(t, err)
		assert.Equal(t, httpx.Page{Limit: 20, Offset: 0}, p)
	})
	t.Run("invalid input is an error", func(t *testing.T) {
		for _, q := range []string{
			"limit=0", "limit=-1", "limit=abc", "limit=1.5", "limit=99999999999999999999",
			"offset=-1", "offset=abc", "offset=1.5", "offset=99999999999999999999",
		} {
			_, err := pageOf(t, q)
			require.Error(t, err, q)
		}
	})
}

// A handler that simply returns ParsePage's error must still answer 400 with
// the error envelope, never a 500.
func TestParsePage_ErrorAnswers400Envelope(t *testing.T) {
	app := newApp(nil)
	app.Get("/list", func(c fiber.Ctx) error {
		p, err := httpx.ParsePage(c)
		if err != nil {
			return err
		}
		return httpx.OK(c, p)
	})

	for _, tc := range []struct{ query, message string }{
		{"limit=0", "limit must be a whole number from 1 to 100"},
		{"limit=abc", "limit must be a whole number from 1 to 100"},
		{"offset=-1", "offset must be a whole number, 0 or more"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			resp, body := do(t, app, httptest.NewRequest(http.MethodGet, "/list?"+tc.query, nil))
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

			var env errEnvelope
			require.NoError(t, json.Unmarshal(body, &env))
			assert.Equal(t, "invalid_pagination", env.Error.Code)
			assert.Equal(t, tc.message, env.Error.Message)
			assert.NotEmpty(t, env.Error.RequestID)
			assert.Equal(t, resp.Header.Get("X-Request-ID"), env.Error.RequestID)
		})
	}

	t.Run("limit above the maximum is clamped, not rejected", func(t *testing.T) {
		resp, body := do(t, app, httptest.NewRequest(http.MethodGet, "/list?limit=1000", nil))
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.JSONEq(t, `{"data":{"Limit":100,"Offset":0}}`, string(body))
	})
}

func TestParsePage_ErrorIsNotLoggedAsServerError(t *testing.T) {
	var logs bytes.Buffer
	app := newApp(&logs)
	app.Get("/list", func(c fiber.Ctx) error {
		_, err := httpx.ParsePage(c)
		return err
	})
	resp, _ := do(t, app, httptest.NewRequest(http.MethodGet, "/list?limit=0", nil))
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Empty(t, logs.String(), "a client mistake is not a server error")
}
