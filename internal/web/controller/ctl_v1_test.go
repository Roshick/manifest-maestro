//nolint:testpackage // references the unexported maxRequestBodySize constant
package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"
)

func newTestRouter(t *testing.T) chi.Router {
	t.Helper()
	r := chi.NewRouter()
	NewV1Controller(nil, nil, nil, nil, nil).WireUp(t.Context(), r)
	return r
}

func doRequest(r http.Handler, path string, body []byte) int {
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec.Code
}

func TestV1Controller_RejectsMalformedBodies(t *testing.T) {
	t.Parallel()
	r := newTestRouter(t)

	// Every documented v1 endpoint rejects malformed JSON with a 400.
	for _, path := range []string{
		"/rest/api/v1/helm/actions/get-chart-metadata",
		"/rest/api/v1/helm/actions/render-chart",
		"/rest/api/v1/kustomize/actions/render-kustomization",
	} {
		require.Equal(t, http.StatusBadRequest, doRequest(r, path, []byte("{")), path)
	}
}

func TestV1Controller_RejectsNonPostMethods(t *testing.T) {
	t.Parallel()
	r := newTestRouter(t)

	// All v1 endpoints are POST-only; other methods must not reach handlers.
	for _, path := range []string{
		"/rest/api/v1/helm/actions/get-chart-metadata",
		"/rest/api/v1/helm/actions/render-chart",
		"/rest/api/v1/kustomize/actions/render-kustomization",
	} {
		for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete, http.MethodPatch} {
			req := httptest.NewRequest(method, path, nil)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			require.Equal(t, http.StatusMethodNotAllowed, rec.Code, "%s %s", method, path)
		}
	}
}

func TestV1Controller_RejectsOversizedBodies(t *testing.T) {
	t.Parallel()
	r := newTestRouter(t)
	body := []byte(`{"reference":{},"parameters":{"valuesFlat":["` + strings.Repeat("a", maxRequestBodySize) + `"]}}`)

	// Oversized bodies must be 413, not a generic 400 decode error.
	require.Equal(
		t,
		http.StatusRequestEntityTooLarge,
		doRequest(r, "/rest/api/v1/helm/actions/render-chart", body),
	)
}

func TestV1Controller_ListChartVersionsIsNotRouted(t *testing.T) {
	t.Parallel()
	r := newTestRouter(t)
	body := []byte(`{"reference":{}}`)

	// The unimplemented stub endpoints were removed from the API.
	require.Equal(
		t,
		http.StatusNotFound,
		doRequest(r, "/rest/api/v1/helm/actions/list-chart-versions", body),
	)
	require.Equal(t, http.StatusNotFound, doRequest(r, "/rest/api/v1/helm/actions/list-charts", body))
}

func TestProfilerController_ServesProfiles(t *testing.T) {
	t.Parallel()
	r := chi.NewRouter()
	NewProfilerController().WireUp(t.Context(), r)

	req := httptest.NewRequest(http.MethodGet, "/debug/pprof/", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
}
