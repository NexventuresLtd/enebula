// Package api holds the API's OpenAPI contract, so the binary can serve it.
package api

import _ "embed"

// Spec is openapi.yaml, the OpenAPI 3.0 description of every HTTP route.
//
//go:embed openapi.yaml
var Spec []byte
