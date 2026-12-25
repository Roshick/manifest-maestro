// Package contract contains contract tests that mechanically verify the
// manifest-maestro server conforms to the OpenAPI specification embedded in
// the generated client module (manifest-maestro-api).
//
// These tests are ADDITIVE to the acceptance tests in
// internal/web/controller: acceptance tests verify behavior (status codes,
// method handling, edge cases) with hand-written assertions, while these tests
// verify conformance to the spec so that the generated client never sees an
// undocumented response shape or status code.
//
// Known drift between spec and server is pinned in explicit test assertions
// (see error_responses_test.go) so it stays visible until resolved.
package contract_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Roshick/go-autumn-web/resiliency"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	openapi "github.com/Roshick/manifest-maestro-api"
	"github.com/Roshick/manifest-maestro/internal/service/helm"
	"github.com/Roshick/manifest-maestro/internal/service/kustomize"
	"github.com/Roshick/manifest-maestro/internal/web/controller"
)

const (
	testBaseURL = "http://contract.test"
)

// LoadSpec loads the OpenAPI specification embedded in the generated client
// module - the exact same document the generated clients are built from.
func LoadSpec(t *testing.T) *openapi3.T {
	t.Helper()
	f, err := openapi.APIFs.Open("api/openapi.yaml")
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	spec, err := openapi3.NewLoader().LoadFromIoReader(f)
	require.NoError(t, err)
	require.NotNil(t, spec)
	return spec
}

// findRoute builds the routers.Route for the given spec path and HTTP method.
// kin-openapi ships no chi adapter, but since none of the documented routes
// use path parameters a hand-built route is equivalent for filtering.
//
//nolint:unparam // the method parameter stays for future non-POST operations
func findRoute(t *testing.T, spec *openapi3.T, path, method string) *routers.Route {
	t.Helper()
	pathItem := spec.Paths.Find(path)
	require.NotNil(t, pathItem, "spec has no path %q", path)
	operation := pathItem.GetOperation(method)
	require.NotNil(t, operation, "spec path %q has no %s operation", path, method)
	return &routers.Route{
		Spec:      spec,
		Path:      path,
		PathItem:  pathItem,
		Method:    method,
		Operation: operation,
	}
}

// ContractRouterOptions bundles the dependencies the V1Controller needs.
// Providers may be left nil to exercise the 500 panic-recovery path.
type ContractRouterOptions struct {
	Clock                 controller.Clock
	HelmChartProvider     *helm.ChartProvider
	HelmChartRenderer     *helm.ChartRenderer
	KustomizationProvider *kustomize.KustomizationProvider
	KustomizationRenderer *kustomize.KustomizationRenderer
}

// NewContractRouter wires the real V1Controller and additionally mounts the
// panic-recovery middleware from the production server stack (installed at
// internal/web/server.go), so 500 responses travel the same rendering path
// as in production.
func NewContractRouter(t *testing.T, opts ContractRouterOptions) chi.Router {
	t.Helper()
	r := chi.NewRouter()
	r.Use(resiliency.NewPanicRecoveryMiddleware(&resiliency.PanicRecoveryMiddlewareOptions{
		ErrorResponse: &controller.APIError{
			StatusCode: http.StatusInternalServerError,
			Title:      "Internal server error",
		},
	}))
	controller.NewV1Controller(
		opts.Clock,
		opts.HelmChartProvider,
		opts.HelmChartRenderer,
		opts.KustomizationProvider,
		opts.KustomizationRenderer,
	).WireUp(t.Context(), r)
	return r
}

// RecordedResponse captures everything a response validator needs.
type RecordedResponse struct {
	Code   int
	Header http.Header
	Body   []byte
}

// DoRequest posts a JSON body to the handler and records the response.
func DoRequest(t *testing.T, h http.Handler, path string, body []byte) RecordedResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, testBaseURL+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return RecordedResponse{Code: rec.Code, Header: rec.Header(), Body: rec.Body.Bytes()}
}

// ValidateResponse schema-validates a recorded response against the
// documented responses of the given operation. IncludeResponseStatus is on,
// so status codes the spec does not document fail validation - that is the
// point of the contract test.
func ValidateResponse(t *testing.T, spec *openapi3.T, path string, resp RecordedResponse) error {
	t.Helper()
	route := findRoute(t, spec, path, http.MethodPost)
	req := httptest.NewRequest(http.MethodPost, testBaseURL+path, nil)
	return openapi3filter.ValidateResponse(t.Context(), &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{
			Request:    req,
			PathParams: map[string]string{},
			Route:      route,
		},
		Status: resp.Code,
		Header: resp.Header,
		Body:   io.NopCloser(bytes.NewReader(resp.Body)),
		Options: &openapi3filter.Options{
			IncludeResponseStatus: true,
			MultiError:            true,
		},
	})
}

// ValidateRequestBody checks that a JSON request body conforms to the
// requestBody schema the spec documents for the given operation. It is used
// to prove the request shapes exercised by these tests are spec-conformant
// (and that invalid ones are caught by the spec, even though the server
// itself only does a plain JSON decode).
func ValidateRequestBody(t *testing.T, spec *openapi3.T, path string, body []byte) error {
	t.Helper()
	route := findRoute(t, spec, path, http.MethodPost)
	req := httptest.NewRequest(http.MethodPost, testBaseURL+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return openapi3filter.ValidateRequest(t.Context(), &openapi3filter.RequestValidationInput{
		Request:    req,
		PathParams: map[string]string{},
		Route:      route,
		Options: &openapi3filter.Options{
			MultiError: true,
			// The contract tests exercise request/response CONFORMANCE, not
			// server-side concerns like throttling (which are covered by the
			// acceptance tests and the drift pins above). This allows future
			// spec versions that declare securitySchemes to keep validating.
			AuthenticationFunc: func(_ context.Context, _ *openapi3filter.AuthenticationInput) error {
				return nil
			},
		},
	})
}

// ValidateErrorBody validates a response body against the spec's Error
// schema. It is used for responses whose status code is undocumented
// (pinned known drift), where full response validation cannot be used.
func ValidateErrorBody(t *testing.T, spec *openapi3.T, body []byte) {
	t.Helper()
	schemaRef, ok := spec.Components.Schemas["Error"]
	require.True(t, ok, "spec must define an Error schema")
	require.NotNil(t, schemaRef.Value)
	var value any
	require.NoError(t, json.Unmarshal(body, &value))
	require.NoError(t, schemaRef.Value.VisitJSON(value, openapi3.EnableJSONSchema2020()))
}
