package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/api"
)

// undocumentedRoute is the one route OpenAPI cannot describe: the WebSocket
// upgrade (docs/realtime.md).
const undocumentedRoute = "GET /api/v1/ws"

// loadSpec parses and validates the contract the binary serves.
func loadSpec(t *testing.T) *openapi3.T {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromData(api.Spec)
	require.NoError(t, err)
	require.NoError(t, doc.Validate(context.Background()))
	return doc
}

// operationsOf maps "GET /api/v1/stations/{id}" to its operation.
func operationsOf(doc *openapi3.T) map[string]*openapi3.Operation {
	out := map[string]*openapi3.Operation{}
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			out[method+" "+path] = op
		}
	}
	return out
}

func TestSpecIsValidOpenAPI3(t *testing.T) {
	doc := loadSpec(t)
	assert.True(t, strings.HasPrefix(doc.OpenAPI, "3.0."), doc.OpenAPI)
}

// The contract and the router agree both ways: every route is documented and
// nothing is documented that does not exist.
func TestEveryRegisteredRouteIsDocumented(t *testing.T) {
	ops := operationsOf(loadSpec(t))
	app := newTestAPI(t).app

	registered := map[string]bool{}
	for _, key := range routesOf(app) {
		registered[routeParam.ReplaceAllStringFunc(key, func(p string) string { return "{" + p[1:] + "}" })] = true
	}
	require.True(t, registered[undocumentedRoute], "the exempt route still exists")
	delete(registered, undocumentedRoute)

	for key := range registered {
		assert.NotNil(t, ops[key], "%s is missing from api/openapi.yaml", key)
	}
	for key := range ops {
		assert.True(t, registered[key], "api/openapi.yaml documents %s, which is not a route", key)
	}

	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/openapi.yaml", nil))
	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, "application/yaml", res.Header.Get("Content-Type"))
	assert.Equal(t, string(api.Spec), string(body))
}

// Every operation says who may call it (the bearer token exactly on the routes
// that are not public), what it answers and how it fails.
func TestEveryOperationIsComplete(t *testing.T) {
	doc := loadSpec(t)
	public := map[string]bool{}
	for key := range publicRoutes {
		public[routeParam.ReplaceAllStringFunc(key, func(p string) string { return "{" + p[1:] + "}" })] = true
	}
	for key, op := range operationsOf(doc) {
		security := op.Security
		if security == nil {
			security = &doc.Security
		}
		bearer := len(*security) > 0
		for _, alternative := range *security {
			if _, ok := alternative["bearerAuth"]; !ok {
				bearer = false
			}
		}
		assert.Equal(t, !public[key], bearer, "%s: bearer token required", key)

		success, failure := false, false
		for status, ref := range op.Responses.Map() {
			code, err := strconv.Atoi(status)
			require.NoError(t, err, "%s: response %s", key, status)
			if code < 300 {
				assert.NotEmpty(t, ref.Value.Content, "%s: %s has no content", key, status)
				for mime, media := range ref.Value.Content {
					if !assert.NotNil(t, media.Schema, "%s: %s %s has no schema", key, status, mime) {
						continue
					}
					// JSON says its fields; anything else is a file (PDF, PNG, CSV, YAML).
					success = success || mime != "application/json" || len(media.Schema.Value.Properties) > 0
				}
				continue
			}
			if key == "GET /api/v1/health" && code == http.StatusServiceUnavailable {
				continue // the degraded report, in the success envelope
			}
			failure = true
			media := ref.Value.Content.Get("application/json")
			if assert.NotNil(t, media, "%s: %s has no JSON body", key, status) {
				assertErrorEnvelope(t, media.Schema, key+": "+status)
			}
		}
		assert.True(t, success, "%s has no success response with a schema", key)
		assert.True(t, failure, "%s has no error response", key)
		assertPaged(t, op, key)
	}
}

// assertErrorEnvelope: {"error": {"code", "message", "request_id"}}, all
// required, whatever else the error carries.
func assertErrorEnvelope(t *testing.T, s *openapi3.SchemaRef, where string) {
	t.Helper()
	if !assert.NotNil(t, s, where) || !assert.Contains(t, s.Value.Required, "error", where) {
		return
	}
	detail := s.Value.Properties["error"]
	if !assert.NotNil(t, detail, where) {
		return
	}
	parts := append(openapi3.SchemaRefs{detail}, detail.Value.AllOf...)
	for _, field := range []string{"code", "message", "request_id"} {
		found := false
		for _, p := range parts {
			for _, required := range p.Value.Required {
				found = found || (required == field && p.Value.Properties[field] != nil)
			}
		}
		assert.True(t, found, "%s: the error has no %s", where, field)
	}
}

// assertPaged: an operation takes limit and offset together, exactly when its
// 200 answers the shared page meta.
func assertPaged(t *testing.T, op *openapi3.Operation, key string) {
	t.Helper()
	limit := op.Parameters.GetByInAndName("query", "limit") != nil
	assert.Equal(t, limit, op.Parameters.GetByInAndName("query", "offset") != nil, "%s: limit and offset", key)
	paged := false
	if ok := op.Responses.Status(http.StatusOK); ok != nil {
		if media := ok.Value.Content.Get("application/json"); media != nil {
			meta := media.Schema.Value.Properties["meta"]
			paged = meta != nil && meta.Ref == "#/components/schemas/PageMeta"
		}
	}
	assert.Equal(t, limit, paged, "%s: limit and offset go with the page meta", key)
}
