package contract_test

import (
	"bytes"
	"context"
	"net/http"
	"testing"

	"github.com/go-git/go-git/v5"
	"github.com/stretchr/testify/require"

	"github.com/Roshick/manifest-maestro/internal/service/cache"
	"github.com/Roshick/manifest-maestro/internal/service/helm"
	"github.com/Roshick/manifest-maestro/internal/service/kustomize"
	"github.com/Roshick/manifest-maestro/pkg/filesystem"
	"github.com/Roshick/manifest-maestro/pkg/targz"
	"github.com/Roshick/manifest-maestro/test/mock/cachemock"
	"github.com/Roshick/manifest-maestro/test/mock/gitmock"
	"github.com/Roshick/manifest-maestro/test/mock/helmremotemock"
)

const (
	kustomizeFixtureRepoHash = "0123456789abcdef0123456789abcdef01234567"
	// kustomizeFixtureRelPath is relative to the repository root; this test
	// file lives in test/contract, hence the two levels up.
	kustomizeFixtureRelPath = "../../test/resources/perf/bench/repos/" + kustomizeFixtureRepoHash + "/overlays/prod"
)

// newHelmProviders wires the real helm provider stack against the test mocks,
// mirroring the wiring used in internal/service/helm/chartprovider_test.go.
func newHelmProviders(t *testing.T) (*helm.ChartProvider, *helm.ChartRenderer, string) {
	t.Helper()

	tarball := createChartTarball(t, "mychart", "1.0.0")
	chartBaseURL := "oci://example.com/charts"
	chartURL := chartBaseURL + "/mychart:1.0.0"

	chartRemoteMock := helmremotemock.NewChartMock()
	chartRemoteMock.AddChart(chartURL, tarball)
	indexRemoteMock := helmremotemock.NewIndexMock()

	indexCache := cache.NewHelmIndexCache(indexRemoteMock, cachemock.New[[]byte]())
	helmChartCache := cache.NewHelmChartCache(chartRemoteMock, indexCache, cachemock.New[[]byte]())

	gitMock := gitmock.NewMock()
	gitRepoCache := cache.NewGitRepositoryCache(gitMock, cachemock.New[string](), cachemock.New[[]byte]())

	return helm.NewChartProvider(helmChartCache, gitRepoCache),
		helm.NewChartRenderer(nil),
		chartBaseURL
}

// newKustomizeProviders wires the real kustomize provider stack against a
// git mock serving the kustomize fixture repository.
func newKustomizeProviders(t *testing.T) *kustomize.KustomizationProvider {
	t.Helper()

	gitMock := gitmock.NewMock().
		WithToHash(func(_ context.Context, _ string, _ string) (string, error) {
			return "abc123commithashthatisfortycharactersss", nil
		}).
		WithCloneCommit(func(_ context.Context, _ string, _ string) (*git.Repository, error) {
			return gitmock.CreateRepoFromDir(kustomizeFixtureRelPath)
		})
	gitRepoCache := cache.NewGitRepositoryCache(
		gitMock, cachemock.New[string](), cachemock.New[[]byte](),
	)
	return kustomize.NewKustomizationProvider(gitRepoCache)
}

// TestContract_HelmGetChartMetadata200 drives a real chart through the real
// controller and schema-validates the 200 response body.
func TestContract_HelmGetChartMetadata200(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	provider, _, chartBaseURL := newHelmProviders(t)
	h := NewContractRouter(t, ContractRouterOptions{
		HelmChartProvider: provider,
	})

	body := []byte(
		`{"reference":{"repositoryURL":"` + chartBaseURL + `","chartName":"mychart","chartVersion":"1.0.0"}}`,
	)
	resp := DoRequest(t, h, pathHelmGetChartMetadata, body)
	require.Equal(t, http.StatusOK, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathHelmGetChartMetadata, resp))
	require.Contains(t, string(resp.Body), `"greeting"`)
}

// TestContract_HelmRenderChart200 drives a real chart render through the real
// controller and schema-validates the 200 response body, including the
// rendered manifests and the full HelmRenderMetadata.
func TestContract_HelmRenderChart200(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	provider, renderer, chartBaseURL := newHelmProviders(t)
	h := NewContractRouter(t, ContractRouterOptions{
		HelmChartProvider: provider,
		HelmChartRenderer: renderer,
	})

	body := []byte(
		`{"reference":{"repositoryURL":"` + chartBaseURL + `","chartName":"mychart","chartVersion":"1.0.0"},"parameters":{"releaseName":"contract","namespace":"default"}}`,
	)
	resp := DoRequest(t, h, pathHelmRenderChart, body)
	require.Equal(t, http.StatusOK, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathHelmRenderChart, resp))
	require.Contains(t, string(resp.Body), `"ConfigMap"`)
	require.Contains(t, string(resp.Body), `"chartMetadata"`)
}

// TestContract_KustomizeRender200 drives a real kustomize render through the
// real controller and schema-validates the 200 response body.
func TestContract_KustomizeRender200(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	provider := newKustomizeProviders(t)
	h := NewContractRouter(t, ContractRouterOptions{
		KustomizationProvider: provider,
		KustomizationRenderer: kustomize.NewKustomizationRenderer(),
	})

	// The fixture repo root already IS the kustomization directory, so no
	// sub-path is passed in the reference.
	body := []byte(`{"reference":{"repositoryURL":"https://github.com/example/repo.git","reference":"main"}}`)
	resp := DoRequest(t, h, pathKustomizeRender, body)
	require.Equal(t, http.StatusOK, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathKustomizeRender, resp))
	require.Contains(t, string(resp.Body), `"manifests"`)
}

// createChartTarball builds a minimal chart tarball in memory (same pattern
// as internal/service/helm/chartprovider_test.go): Chart.yaml + values.yaml
// + one template, compressed as .tgz.
func createChartTarball(t *testing.T, name, version string) []byte {
	t.Helper()

	memFS := filesystem.New()
	chartDir := memFS.Join(memFS.Root, name)
	require.NoError(t, memFS.MkdirAll(chartDir))

	chartYAML := "apiVersion: v2\nname: " + name + "\nversion: " + version + "\n"
	writeMemFile(t, memFS, memFS.Join(chartDir, "Chart.yaml"), chartYAML)
	writeMemFile(t, memFS, memFS.Join(chartDir, "values.yaml"), "greeting: hello\n")

	templatesDir := memFS.Join(chartDir, "templates")
	require.NoError(t, memFS.MkdirAll(templatesDir))
	writeMemFile(t, memFS, memFS.Join(templatesDir, "configmap.yaml"),
		"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}\n")

	var buf bytes.Buffer
	require.NoError(t, targz.Compress(context.Background(), memFS, memFS.Root, "", &buf))
	return buf.Bytes()
}

func writeMemFile(t *testing.T, memFS *filesystem.FileSystem, path, content string) {
	t.Helper()
	f, err := memFS.Create(path)
	require.NoError(t, err)
	_, err = f.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, f.Close())
}
