package helm_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v4/pkg/chart/loader/archive"

	aucache "github.com/Roshick/go-autumn-synchronization/cache"

	openapi "github.com/Roshick/manifest-maestro-api"
	"github.com/Roshick/manifest-maestro/internal/service/cache"
	"github.com/Roshick/manifest-maestro/internal/service/helm"
	"github.com/Roshick/manifest-maestro/pkg/filesystem"
	"github.com/Roshick/manifest-maestro/pkg/targz"
	"github.com/Roshick/manifest-maestro/test/mock/cachemock"
	"github.com/Roshick/manifest-maestro/test/mock/gitmock"
	"github.com/Roshick/manifest-maestro/test/mock/helmremotemock"
)

func setupChartProvider(t *testing.T) (*helm.ChartProvider, *helmremotemock.ChartMock, *gitmock.Mock) {
	t.Helper()

	gitMock := gitmock.NewMock().
		WithToHash(func(_ context.Context, _ string, _ string) (string, error) {
			return "abc123commithashthatisfortycharactersss", nil
		}).
		WithCloneCommit(func(_ context.Context, _ string, _ string) (*git.Repository, error) {
			return gitmock.CreateRepoFromDir("../../../test/resources/mocks/git-repositories/test")
		})

	gitCacheMock := cachemock.New[[]byte]()
	gitRefCacheMock := cachemock.New[string]()
	gitRepoCache := cache.NewGitRepositoryCache(
		gitMock, gitRefCacheMock, gitCacheMock, cachemock.New[map[string][]byte](),
	)

	chartRemoteMock := helmremotemock.NewChartMock()
	indexRemoteMock := helmremotemock.NewIndexMock()
	indexCacheMock := cachemock.New[cache.IndexLookup]()
	chartCacheMock := cachemock.New[[]byte]()

	indexCache := cache.NewHelmIndexCache(indexRemoteMock, indexCacheMock)
	helmChartCache := cache.NewHelmChartCache(
		chartRemoteMock,
		indexCache,
		chartCacheMock,
		aucache.NewNativeCache[map[string][]byte](),
	)

	provider := helm.NewChartProvider(helmChartCache, gitRepoCache)
	return provider, chartRemoteMock, gitMock
}

func TestChartProvider_GetHelmChart_InvalidReference(t *testing.T) {
	t.Parallel()
	provider, _, _ := setupChartProvider(t)

	_, err := provider.GetHelmChart(context.Background(), openapi.HelmChartReference{})
	require.Error(t, err)
	require.ErrorAs(t, err, new(*helm.ChartReferenceInvalidError))
}

func TestChartProvider_GetHelmChart_GitReference_NoDependencies(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	tmpDir := t.TempDir()
	writeChartToDir(t, tmpDir, "testchart", "0.1.0", nil)

	gitMock := gitmock.NewMock().
		WithToHash(func(_ context.Context, _ string, _ string) (string, error) {
			return "abc123commithashthatisfortycharactersss", nil
		}).
		WithCloneCommit(func(_ context.Context, _ string, _ string) (*git.Repository, error) {
			return gitmock.CreateRepoFromDir(tmpDir)
		})

	gitCacheMock := cachemock.New[[]byte]()
	gitRefCacheMock := cachemock.New[string]()
	gitRepoCache := cache.NewGitRepositoryCache(
		gitMock, gitRefCacheMock, gitCacheMock, cachemock.New[map[string][]byte](),
	)

	chartRemoteMock := helmremotemock.NewChartMock()
	indexRemoteMock := helmremotemock.NewIndexMock()
	indexCacheMock := cachemock.New[cache.IndexLookup]()
	chartCacheMock := cachemock.New[[]byte]()
	indexCache := cache.NewHelmIndexCache(indexRemoteMock, indexCacheMock)
	helmChartCache := cache.NewHelmChartCache(
		chartRemoteMock,
		indexCache,
		chartCacheMock,
		aucache.NewNativeCache[map[string][]byte](),
	)

	provider := helm.NewChartProvider(helmChartCache, gitRepoCache)

	chart, err := provider.GetHelmChart(ctx, openapi.HelmChartReference{
		GitRepositoryPathReference: &openapi.GitRepositoryPathReference{
			RepositoryURL: "https://example.com/repo.git",
			Reference:     "refs/heads/main",
		},
	})
	require.NoError(t, err)
	require.NotNil(t, chart)

	metadata := chart.Metadata()
	assert.Equal(t, "testchart", metadata.Name)
	assert.Equal(t, "0.1.0", metadata.Version)
}

func TestChartProvider_GetHelmChart_HelmRepoReference_NoDependencies(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	tarball := createChartTarball(t, "mychart", "1.0.0", nil)

	chartRemoteMock := helmremotemock.NewChartMock()
	chartRemoteMock.AddChart("oci://example.com/charts/mychart:1.0.0", tarball)

	indexRemoteMock := helmremotemock.NewIndexMock()
	indexCacheMock := cachemock.New[cache.IndexLookup]()
	chartCacheMock := cachemock.New[[]byte]()
	gitCacheMock := cachemock.New[[]byte]()
	gitRefCacheMock := cachemock.New[string]()
	gitMock := gitmock.NewMock()

	indexCache := cache.NewHelmIndexCache(indexRemoteMock, indexCacheMock)
	helmChartCache := cache.NewHelmChartCache(
		chartRemoteMock,
		indexCache,
		chartCacheMock,
		aucache.NewNativeCache[map[string][]byte](),
	)
	gitRepoCache := cache.NewGitRepositoryCache(
		gitMock, gitRefCacheMock, gitCacheMock, cachemock.New[map[string][]byte](),
	)

	provider := helm.NewChartProvider(helmChartCache, gitRepoCache)

	chart, err := provider.GetHelmChart(ctx, openapi.HelmChartReference{
		HelmChartRepositoryChartReference: &openapi.HelmChartRepositoryChartReference{
			RepositoryURL: "oci://example.com/charts",
			ChartName:     "mychart",
			ChartVersion:  new("1.0.0"),
		},
	})
	require.NoError(t, err)
	require.NotNil(t, chart)

	metadata := chart.Metadata()
	assert.Equal(t, "mychart", metadata.Name)
	assert.Equal(t, "1.0.0", metadata.Version)
}

func TestChartProvider_GetHelmChart_WithDependencies(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	depTarball := createChartTarball(t, "dep-chart", "2.0.0", nil)
	mainTarball := createChartTarball(t, "main-chart", "1.0.0", []chartDep{
		{Name: "dep-chart", Version: "2.0.0", Repository: "oci://example.com/deps"},
	})

	chartRemoteMock := helmremotemock.NewChartMock()
	chartRemoteMock.AddChart("oci://example.com/charts/main-chart:1.0.0", mainTarball)
	chartRemoteMock.AddChart("oci://example.com/deps/dep-chart:2.0.0", depTarball)

	indexRemoteMock := helmremotemock.NewIndexMock()
	indexCacheMock := cachemock.New[cache.IndexLookup]()
	chartCacheMock := cachemock.New[[]byte]()
	gitCacheMock := cachemock.New[[]byte]()
	gitRefCacheMock := cachemock.New[string]()
	gitMock := gitmock.NewMock()

	indexCache := cache.NewHelmIndexCache(indexRemoteMock, indexCacheMock)
	helmChartCache := cache.NewHelmChartCache(
		chartRemoteMock,
		indexCache,
		chartCacheMock,
		aucache.NewNativeCache[map[string][]byte](),
	)
	gitRepoCache := cache.NewGitRepositoryCache(
		gitMock, gitRefCacheMock, gitCacheMock, cachemock.New[map[string][]byte](),
	)

	provider := helm.NewChartProvider(helmChartCache, gitRepoCache)

	chart, err := provider.GetHelmChart(ctx, openapi.HelmChartReference{
		HelmChartRepositoryChartReference: &openapi.HelmChartRepositoryChartReference{
			RepositoryURL: "oci://example.com/charts",
			ChartName:     "main-chart",
			ChartVersion:  new("1.0.0"),
		},
	})
	require.NoError(t, err)
	require.NotNil(t, chart)

	metadata := chart.Metadata()
	assert.Equal(t, "main-chart", metadata.Name)
	assert.Len(t, metadata.Dependencies, 1)
	assert.Equal(t, "dep-chart", metadata.Dependencies[0].Name)
	assert.Equal(t, "2.0.0", metadata.Dependencies[0].Version)
}

func TestChartProvider_GetHelmChart_MultipleDependencies(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	dep1Tarball := createChartTarball(t, "dep1", "1.0.0", nil)
	dep2Tarball := createChartTarball(t, "dep2", "2.0.0", nil)
	dep3Tarball := createChartTarball(t, "dep3", "3.0.0", nil)

	mainTarball := createChartTarball(t, "main", "1.0.0", []chartDep{
		{Name: "dep1", Version: "1.0.0", Repository: "oci://example.com/deps"},
		{Name: "dep2", Version: "2.0.0", Repository: "oci://example.com/deps"},
		{Name: "dep3", Version: "3.0.0", Repository: "oci://example.com/deps"},
	})

	chartRemoteMock := helmremotemock.NewChartMock()
	chartRemoteMock.AddChart("oci://example.com/charts/main:1.0.0", mainTarball)
	chartRemoteMock.AddChart("oci://example.com/deps/dep1:1.0.0", dep1Tarball)
	chartRemoteMock.AddChart("oci://example.com/deps/dep2:2.0.0", dep2Tarball)
	chartRemoteMock.AddChart("oci://example.com/deps/dep3:3.0.0", dep3Tarball)

	indexRemoteMock := helmremotemock.NewIndexMock()
	indexCacheMock := cachemock.New[cache.IndexLookup]()
	chartCacheMock := cachemock.New[[]byte]()
	gitCacheMock := cachemock.New[[]byte]()
	gitRefCacheMock := cachemock.New[string]()
	gitMock := gitmock.NewMock()

	indexCache := cache.NewHelmIndexCache(indexRemoteMock, indexCacheMock)
	helmChartCache := cache.NewHelmChartCache(
		chartRemoteMock,
		indexCache,
		chartCacheMock,
		aucache.NewNativeCache[map[string][]byte](),
	)
	gitRepoCache := cache.NewGitRepositoryCache(
		gitMock, gitRefCacheMock, gitCacheMock, cachemock.New[map[string][]byte](),
	)

	provider := helm.NewChartProvider(helmChartCache, gitRepoCache)

	chart, err := provider.GetHelmChart(ctx, openapi.HelmChartReference{
		HelmChartRepositoryChartReference: &openapi.HelmChartRepositoryChartReference{
			RepositoryURL: "oci://example.com/charts",
			ChartName:     "main",
			ChartVersion:  new("1.0.0"),
		},
	})
	require.NoError(t, err)
	require.NotNil(t, chart)

	metadata := chart.Metadata()
	assert.Equal(t, "main", metadata.Name)
	assert.Len(t, metadata.Dependencies, 3)

	depNames := make([]string, 0, 3)
	for _, d := range metadata.Dependencies {
		depNames = append(depNames, d.Name)
	}
	assert.Contains(t, depNames, "dep1")
	assert.Contains(t, depNames, "dep2")
	assert.Contains(t, depNames, "dep3")
}

// TestChartProvider_GetHelmChart_DependencyExceedsDecompressionBudget verifies
// that the remote-dependency path still enforces helm's decompression-bomb
// protection now that the tarball is decompressed via the shared-budget
// primitives instead of targz.CheckLimits + loader.LoadArchive.
//
//nolint:paralleltest // the test mutates the process-global archive.MaxDecompressedChartSize, which would race with parallel sibling tests
func TestChartProvider_GetHelmChart_DependencyExceedsDecompressionBudget(t *testing.T) {
	ctx := context.Background()

	// Shrink helm's cumulative decompression budget so an ordinary-sized
	// dependency tarball trips it. The budget is read when the loader runs,
	// so this affects the code path under test.
	originalLimit := archive.MaxDecompressedChartSize
	//nolint:reassign // the test must temporarily lower helm's documented tunable budget to exercise the decompression guard
	archive.MaxDecompressedChartSize = 16
	//nolint:reassign // restore of the tunable above; same temporary override
	t.Cleanup(func() { archive.MaxDecompressedChartSize = originalLimit })

	depTarball := createChartTarball(t, "dep-chart", "2.0.0", nil)
	mainTarball := createChartTarball(t, "main-chart", "1.0.0", []chartDep{
		{Name: "dep-chart", Version: "2.0.0", Repository: "oci://example.com/deps"},
	})

	chartRemoteMock := helmremotemock.NewChartMock()
	chartRemoteMock.AddChart("oci://example.com/charts/main-chart:1.0.0", mainTarball)
	chartRemoteMock.AddChart("oci://example.com/deps/dep-chart:2.0.0", depTarball)

	indexCache := cache.NewHelmIndexCache(helmremotemock.NewIndexMock(), cachemock.New[cache.IndexLookup]())
	helmChartCache := cache.NewHelmChartCache(
		chartRemoteMock,
		indexCache,
		cachemock.New[[]byte](),
		aucache.NewNativeCache[map[string][]byte](),
	)
	gitRepoCache := cache.NewGitRepositoryCache(
		gitmock.NewMock(), cachemock.New[string](), cachemock.New[[]byte](), cachemock.New[map[string][]byte](),
	)

	provider := helm.NewChartProvider(helmChartCache, gitRepoCache)

	_, err := provider.GetHelmChart(ctx, openapi.HelmChartReference{
		HelmChartRepositoryChartReference: &openapi.HelmChartRepositoryChartReference{
			RepositoryURL: "oci://example.com/charts",
			ChartName:     "main-chart",
			ChartVersion:  new("1.0.0"),
		},
	})

	// The build error is wrapped in a ChartBuildError, so match on the
	// message instead of comparing errors exactly.
	require.Error(t, err)
	assert.ErrorContains(t, err, "chart exceeds maximum decompressed size")
}

// TestChartProvider_GetHelmChart_RepeatedCalls_DoNotShareParsedState guards
// the clean-state-per-render requirement: a cached tarball may be reused,
// but every request must get a freshly parsed chart whose values are not
// shared with any earlier request.
func TestChartProvider_GetHelmChart_RepeatedCalls_DoNotShareParsedState(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	depTarball := createChartTarball(t, "dep-chart", "2.0.0", nil)
	mainTarball := createChartTarball(t, "main-chart", "1.0.0", []chartDep{
		{Name: "dep-chart", Version: "2.0.0", Repository: "oci://example.com/deps"},
	})

	chartRemoteMock := helmremotemock.NewChartMock()
	chartRemoteMock.AddChart("oci://example.com/charts/main-chart:1.0.0", mainTarball)
	chartRemoteMock.AddChart("oci://example.com/deps/dep-chart:2.0.0", depTarball)

	indexCache := cache.NewHelmIndexCache(helmremotemock.NewIndexMock(), cachemock.New[cache.IndexLookup]())
	helmChartCache := cache.NewHelmChartCache(
		chartRemoteMock,
		indexCache,
		cachemock.New[[]byte](),
		aucache.NewNativeCache[map[string][]byte](),
	)
	gitRepoCache := cache.NewGitRepositoryCache(
		gitmock.NewMock(), cachemock.New[string](), cachemock.New[[]byte](), cachemock.New[map[string][]byte](),
	)

	provider := helm.NewChartProvider(helmChartCache, gitRepoCache)

	reference := openapi.HelmChartReference{
		HelmChartRepositoryChartReference: &openapi.HelmChartRepositoryChartReference{
			RepositoryURL: "oci://example.com/charts",
			ChartName:     "main-chart",
			ChartVersion:  new("1.0.0"),
		},
	}

	first, err := provider.GetHelmChart(ctx, reference)
	require.NoError(t, err)
	second, err := provider.GetHelmChart(ctx, reference)
	require.NoError(t, err)

	require.NotSame(t, first, second)
	assert.Equal(t, first.Metadata(), second.Metadata())

	// Mutating the first request's chart values (the engine may do exactly
	// this during rendering) must not leak into the second request.
	firstValues := first.DefaultValues()
	require.NotNil(t, firstValues, "chart parsed from a tarball with values.yaml must have values")
	firstValues["mutated-by-first-request"] = true
	_, leaked := second.DefaultValues()["mutated-by-first-request"]
	assert.False(t, leaked, "values from a previous request leaked into a fresh chart")
}

// --- helpers ---

type chartDep struct {
	Name       string
	Version    string
	Repository string
}

func createChartTarball(t *testing.T, name, version string, deps []chartDep) []byte {
	t.Helper()

	memFS := filesystem.New()
	chartDir := memFS.Join(memFS.Root, name)
	require.NoError(t, memFS.MkdirAll(chartDir))

	var chartYAML strings.Builder
	chartYAML.WriteString("apiVersion: v2\nname: " + name + "\nversion: " + version + "\n")
	if len(deps) > 0 {
		chartYAML.WriteString("dependencies:\n")
		for _, d := range deps {
			chartYAML.WriteString(
				"  - name: " + d.Name + "\n    version: " + d.Version + "\n    repository: " + d.Repository + "\n",
			)
		}
	}

	writeMemFile(t, memFS, memFS.Join(chartDir, "Chart.yaml"), chartYAML.String())
	// A values.yaml makes the parsed chart carry a live values map, which is
	// what the state-isolation regression test below mutates.
	writeMemFile(t, memFS, memFS.Join(chartDir, "values.yaml"), "greeting: hello\n")

	templatesDir := memFS.Join(chartDir, "templates")
	require.NoError(t, memFS.MkdirAll(templatesDir))
	writeMemFile(t, memFS, memFS.Join(templatesDir, "configmap.yaml"),
		"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: "+name+"\n")

	var buf bytes.Buffer
	require.NoError(t, targz.Compress(context.Background(), memFS, memFS.Root, "", &buf))
	return buf.Bytes()
}

func writeChartToDir(t *testing.T, dir, name, version string, deps []chartDep) {
	t.Helper()

	var chartYAML strings.Builder
	chartYAML.WriteString("apiVersion: v2\nname: " + name + "\nversion: " + version + "\n")
	if len(deps) > 0 {
		chartYAML.WriteString("dependencies:\n")
		for _, d := range deps {
			chartYAML.WriteString(
				"  - name: " + d.Name + "\n    version: " + d.Version + "\n    repository: " + d.Repository + "\n",
			)
		}
	}

	require.NoError(t, os.WriteFile(filepath.Join(dir, "Chart.yaml"), []byte(chartYAML.String()), 0644))

	templatesDir := filepath.Join(dir, "templates")
	require.NoError(t, os.MkdirAll(templatesDir, 0755))
	require.NoError(t, os.WriteFile(
		filepath.Join(templatesDir, "configmap.yaml"),
		[]byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: "+name+"\n"),
		0644,
	))
}

func writeMemFile(t *testing.T, memFS *filesystem.FileSystem, path, content string) {
	t.Helper()
	f, err := memFS.Create(path)
	require.NoError(t, err)
	_, err = f.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, f.Close())
}
