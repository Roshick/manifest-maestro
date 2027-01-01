package contract_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	aucache "github.com/Roshick/go-autumn-synchronization/cache"

	"github.com/Roshick/manifest-maestro/internal/service/cache"
	"github.com/Roshick/manifest-maestro/internal/service/helm"
	"github.com/Roshick/manifest-maestro/internal/service/kustomize"
	"github.com/Roshick/manifest-maestro/test/mock/cachemock"
	"github.com/Roshick/manifest-maestro/test/mock/helmremotemock"
)

// twoVersionIndex is a valid Helm repository index listing mychart in two
// versions with RELATIVE chart URLs, exercising both the "newest version"
// resolution and the relative-URL (url.JoinPath) branch of the chart cache.
// twoVersionIndex is a valid Helm repository index listing mychart in two
// versions with RELATIVE chart URLs, exercising both the "newest version"
// resolution and the relative-URL (url.JoinPath) branch of the chart cache.
// Note: chart metadata (name, version) is required in every entry - the index
// cache drops entries that fail Metadata.Validate().
const twoVersionIndex = "" +
	"apiVersion: v1\n" +
	"entries:\n" +
	"  mychart:\n" +
	"    - name: mychart\n" +
	"      version: 1.0.0\n" +
	"      urls:\n" +
	"        - mychart-1.0.0.tgz\n" +
	"    - name: mychart\n" +
	"      version: 1.1.0\n" +
	"      urls:\n" +
	"        - mychart-1.1.0.tgz\n"

// TestContract_HelmChartVersionOmittedResolvesNewestViaIndex pins the
// documented semantics "chartVersion defaults to the newest version in the
// repository index" end-to-end, together with the relative chart URL branch:
// the index lists relative URLs, the cache resolves them against the
// repository URL, and the fetch picks the 1.1.0 tarball.
func TestContract_HelmChartVersionOmittedResolvesNewestViaIndex(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	chartRemoteMock := helmremotemock.NewChartMock()
	// The cache resolves the relative URL "mychart-1.1.0.tgz" against the
	// repository URL to exactly this absolute URL.
	chartRemoteMock.AddChart(
		helmRepoURL+"/mychart-1.1.0.tgz",
		createChartTarball(t, "mychart", "1.1.0"),
	)
	indexRemoteMock := helmremotemock.NewIndexMock()
	indexRemoteMock.AddIndex(helmRepoURL, []byte(twoVersionIndex))

	indexCache := cache.NewHelmIndexCache(indexRemoteMock, cachemock.New[cache.IndexLookup]())
	chartCache := cache.NewHelmChartCache(
		chartRemoteMock,
		indexCache,
		cachemock.New[[]byte](),
		aucache.NewNativeCache[map[string][]byte](),
	)

	h := NewContractRouter(t, ContractRouterOptions{
		HelmChartProvider: helm.NewChartProvider(chartCache, nil),
		HelmChartRenderer: helm.NewChartRenderer(nil),
	})

	// chartVersion deliberately omitted from the reference. The render
	// response carries the resolved chart metadata.
	body := []byte(
		`{"reference":{"repositoryURL":"` + helmRepoURL + `","chartName":"mychart"},"parameters":{"releaseName":"contract"}}`,
	)
	resp := DoRequest(t, h, pathHelmRenderChart, body)
	require.Equal(t, http.StatusOK, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathHelmRenderChart, resp))
	require.Contains(t, string(resp.Body), `"version":"1.1.0"`)
	require.NotContains(t, string(resp.Body), "1.0.0")
}

// TestContract_HelmValuesVersusStringValuesMergeSemantics pins two documented
// merge behaviors end-to-end: `values` are applied with typed --set semantics
// (so a numeric-looking string becomes a number), `stringValues` with
// --set-string semantics, and stringValues win over values for the same key
// (the documented merge order ends with stringValues).
func TestContract_HelmValuesVersusStringValuesMergeSemantics(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	const portTemplate = "" +
		"apiVersion: v1\n" +
		"kind: ConfigMap\n" +
		"metadata:\n" +
		"  name: {{ .Release.Name }}\n" +
		"data:\n" +
		"  port: {{ .Values.port }}\n"
	tarball := createChartTarballWithTemplate(
		t, "portchart", "1.0.0", "port: 3000\n", portTemplate,
	)
	chartBaseURL := "oci://example.com/charts"
	chartRemoteMock := helmremotemock.NewChartMock()
	chartRemoteMock.AddChart(chartBaseURL+"/portchart:1.0.0", tarball)
	indexRemoteMock := helmremotemock.NewIndexMock()

	indexCache := cache.NewHelmIndexCache(indexRemoteMock, cachemock.New[cache.IndexLookup]())
	chartCache := cache.NewHelmChartCache(
		chartRemoteMock,
		indexCache,
		cachemock.New[[]byte](),
		aucache.NewNativeCache[map[string][]byte](),
	)

	h := NewContractRouter(t, ContractRouterOptions{
		HelmChartProvider: helm.NewChartProvider(chartCache, nil),
		HelmChartRenderer: helm.NewChartRenderer(nil),
	})

	requireMergedPort := func(t *testing.T, parameters string, want any) {
		t.Helper()
		body := []byte(
			`{"reference":{"repositoryURL":"` + chartBaseURL + `","chartName":"portchart","chartVersion":"1.0.0"},"parameters":` +
				parameters + `}`,
		)
		resp := DoRequest(t, h, pathHelmRenderChart, body)
		require.Equal(t, http.StatusOK, resp.Code)
		require.NoError(t, ValidateResponse(t, spec, pathHelmRenderChart, resp))

		var decoded map[string]any
		require.NoError(t, json.Unmarshal(resp.Body, &decoded))
		metadata, ok := decoded["metadata"].(map[string]any)
		require.True(t, ok, "response must carry render metadata")
		mergedValues, ok := metadata["mergedValues"].(map[string]any)
		require.True(t, ok, "metadata must carry mergedValues")
		require.Equal(t, want, mergedValues["port"])
	}

	t.Run("chart default stays typed", func(t *testing.T) {
		t.Parallel()
		requireMergedPort(t, `{}`, float64(3000))
	})

	t.Run("values apply typed --set semantics", func(t *testing.T) {
		t.Parallel()
		requireMergedPort(t, `{"values":{"port":"8080"}}`, float64(8080))
	})

	t.Run("stringValues win over values and stay strings", func(t *testing.T) {
		t.Parallel()
		requireMergedPort(
			t, `{"values":{"port":"8080"},"stringValues":{"port":"9090"}}`, "9090",
		)
	})
}

// TestContract_KustomizeManifestInjectionsEndToEnd drives a kustomize render
// whose request carries manifestInjections: the renderer must materialize the
// injected file inside the kustomization directory so the kustomization's
// resources list can reference it, and the injected ConfigMap must appear in
// the rendered output next to the repository's Deployment.
func TestContract_KustomizeManifestInjectionsEndToEnd(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	h := NewContractRouter(t, ContractRouterOptions{
		KustomizationProvider: newKustomizeProvidersFromDir(t, "testdata/kustomize-injections"),
		KustomizationRenderer: kustomize.NewKustomizationRenderer(),
	})

	body := []byte(
		`{"reference":{"repositoryURL":"https://github.com/example/repo.git","reference":"main"},` +
			`"parameters":{"manifestInjections":[{"fileName":"injected.yaml","manifests":[{"content":` +
			`{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"injected-config"},` +
			`"data":{"source":"injection"}}}]}]}}`,
	)
	resp := DoRequest(t, h, pathKustomizeRender, body)
	require.Equal(t, http.StatusOK, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathKustomizeRender, resp))
	require.Contains(t, string(resp.Body), `"ConfigMap"`)
	require.Contains(t, string(resp.Body), `"Deployment"`)
	require.Contains(t, string(resp.Body), "injected-config")
}
