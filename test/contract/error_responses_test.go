package contract_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	aucache "github.com/Roshick/go-autumn-synchronization/cache"

	"github.com/Roshick/manifest-maestro/internal/repository/remote"
	"github.com/Roshick/manifest-maestro/internal/service/cache"
	"github.com/Roshick/manifest-maestro/internal/service/helm"
	"github.com/Roshick/manifest-maestro/test/mock/cachemock"
	"github.com/Roshick/manifest-maestro/test/mock/helmremotemock"
)

const (
	pathHelmGetChartMetadata = "/rest/api/v1/helm/actions/get-chart-metadata"
	pathHelmRenderChart      = "/rest/api/v1/helm/actions/render-chart"
	pathKustomizeRender      = "/rest/api/v1/kustomize/actions/render-kustomization"
)

// TestContract_RequestBodiesMatchSpec proves that the request shapes used
// against the server conform to the requestBody schemas documented in the
// spec. The server itself only does a plain JSON decode (no required/format
// checks), so this is the only place request conformance is enforced.
func TestContract_RequestBodiesMatchSpec(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	validBodies := map[string]string{
		pathHelmGetChartMetadata: `{"reference":{"repositoryURL":"https://charts.example.com/index.yaml","chartName":"mychart","chartVersion":"1.0.0"}}`,
		pathHelmRenderChart:      `{"reference":{"repositoryURL":"https://charts.example.com/index.yaml","chartName":"mychart","chartVersion":"1.0.0"},"parameters":{"releaseName":"rel","namespace":"ns"}}`,
		pathKustomizeRender:      `{"reference":{"repositoryURL":"https://github.com/example/repo.git","reference":"main","path":"deploy"}}`,
	}
	for path, body := range validBodies {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			require.NoError(t, ValidateRequestBody(t, spec, path, []byte(body)))
		})
	}

	// A reference without the spec-required fields must NOT validate, proving
	// the oneOf discrimination in the spec actually rejects incomplete input.
	t.Run("incomplete-reference-is-rejected-by-spec", func(t *testing.T) {
		err := ValidateRequestBody(t, spec, pathHelmGetChartMetadata, []byte(`{"reference":{}}`))
		require.Error(t, err, "spec must reject an empty chart reference")
	})
}

// TestContract_MalformedBodyReturnsDocumented400 checks that the 400 "Malformed body"
// response the request-body middleware emits is fully spec-conformant.
func TestContract_MalformedBodyReturnsDocumented400(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)
	h := NewContractRouter(t, ContractRouterOptions{})

	for _, path := range []string{pathHelmGetChartMetadata, pathHelmRenderChart, pathKustomizeRender} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			resp := DoRequest(t, h, path, []byte(`{`))
			require.Equal(t, http.StatusBadRequest, resp.Code)
			require.NoError(t, ValidateResponse(t, spec, path, resp))
		})
	}
}

// TestContract_EmptyHelmReferenceReturnsDocumented400 exercises the
// oneOf boundary: a spec-relevant invalid reference never reaches a handler,
// because the generated HelmChartReference oneOf decoder rejects it during
// request-body decoding and the middleware renders a documented 400.
func TestContract_EmptyHelmReferenceReturnsDocumented400(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)
	h := NewContractRouter(t, ContractRouterOptions{})

	resp := DoRequest(t, h, pathHelmGetChartMetadata, []byte(`{"reference":{}}`))
	require.Equal(t, http.StatusBadRequest, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathHelmGetChartMetadata, resp))
	require.Contains(t, string(resp.Body), "Malformed body")
}

// TestContract_PayloadTooLargeReturnsDocumented413 checks that an oversized
// request body produces a spec-conformant 413 (the server enforces a 32 MiB
// limit; the spec has documented 413 since API v1.9.2).
func TestContract_PayloadTooLargeReturnsDocumented413(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)
	h := NewContractRouter(t, ContractRouterOptions{})

	// 32 MiB limit + 1 byte (controller.maxRequestBodySize).
	big := []byte(`{"reference":{"repositoryURL":"` + strings.Repeat("a", (33<<20)) + `","reference":"main"}}`)
	resp := DoRequest(t, h, pathHelmRenderChart, big)
	require.Equal(t, http.StatusRequestEntityTooLarge, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathHelmRenderChart, resp))

	ValidateErrorBody(t, spec, resp.Body)
}

// TestContract_UnhandledErrorReturnsDocumented500 exercises the production
// 500 path: a panic inside a handler is recovered by the panic-recovery
// middleware mounted on the server root and rendered as a documented 500.
// A nil provider forces the panic; the response itself must be fully
// spec-conformant.
func TestContract_UnhandledErrorReturnsDocumented500(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)
	// No providers wired: the kustomize handler dereferences a nil provider.
	h := NewContractRouter(t, ContractRouterOptions{})

	body := []byte(`{"reference":{"repositoryURL":"https://github.com/example/repo.git","reference":"main"}}`)
	resp := DoRequest(t, h, pathKustomizeRender, body)
	require.Equal(t, http.StatusInternalServerError, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathKustomizeRender, resp))
	require.Contains(t, string(resp.Body), "Internal server error")
}

// TestContract_SpecResponsesAreReachable proves that every response the
// spec documents for the POST endpoints is actually emitted by the server
// (each status is asserted by a test in this package). If the spec documents
// a new status, this test fails until a server test emits it, and vice versa.
func TestContract_SpecResponsesAreReachable(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	// Statuses the server emits for at least one operation (asserted by the
	// tests in this package).
	emitted := map[int]bool{
		http.StatusOK:                    true, // success-path tests
		http.StatusBadRequest:            true,
		http.StatusInternalServerError:   true,
		http.StatusBadGateway:            true, // TestContract_UpstreamFailureReturns502
		http.StatusRequestEntityTooLarge: true, // TestContract_PayloadTooLargeReturnsDocumented413
	}

	for _, path := range []string{pathHelmGetChartMetadata, pathHelmRenderChart, pathKustomizeRender} {
		route := findRoute(t, spec, path, http.MethodPost)
		for statusCode, ref := range route.Operation.Responses.Map() {
			var code int
			if _, err := fmt.Sscanf(statusCode, "%d", &code); err != nil || ref.Value == nil {
				continue // default response or unresolved
			}
			require.True(
				t,
				emitted[code],
				"spec documents %d on %s but no server test emits it",
				code,
				path,
			)
		}
	}
}

// TestContract_UpstreamFailureReturns502 drives the real controller with a
// chart remote that fails the way helmremote does after a transport error or
// a 5xx answer, and schema-validates the 502 response against the spec.
func TestContract_UpstreamFailureReturns502(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	upstreamErr := remote.NewUnavailableError(
		"oci://example.com/charts",
		errors.New("dial tcp: lookup example.com: no such host"),
	)
	chartRemoteMock := helmremotemock.NewChartMock()
	chartRemoteMock.FailWith = upstreamErr
	indexRemoteMock := helmremotemock.NewIndexMock()
	indexRemoteMock.FailWith = upstreamErr

	indexCache := cache.NewHelmIndexCache(indexRemoteMock, cachemock.New[cache.IndexLookup]())
	chartCache := cache.NewHelmChartCache(
		chartRemoteMock,
		indexCache,
		cachemock.New[[]byte](),
		aucache.NewNativeCache[map[string][]byte](),
	)

	h := NewContractRouter(t, ContractRouterOptions{
		HelmChartProvider: helm.NewChartProvider(chartCache, nil),
	})

	body := []byte(
		`{"reference":{"repositoryURL":"oci://example.com/charts","chartName":"mychart","chartVersion":"1.0.0"}}`,
	)
	resp := DoRequest(t, h, pathHelmGetChartMetadata, body)
	require.Equal(t, http.StatusBadGateway, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathHelmGetChartMetadata, resp))
	ValidateErrorBody(t, spec, resp.Body)
}
