//nolint:testpackage // asserts against the unexported InvalidHelmRepositoryURLError error type
package cache

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	aucache "github.com/Roshick/go-autumn-synchronization/cache"

	openapi "github.com/Roshick/manifest-maestro-api"
	"github.com/Roshick/manifest-maestro/pkg/filesystem"
	"github.com/Roshick/manifest-maestro/pkg/targz"
	"github.com/Roshick/manifest-maestro/test/mock/cachemock"
	"github.com/Roshick/manifest-maestro/test/mock/helmremotemock"
)

func TestHelmChartCache_RetrieveChart_InvalidScheme(t *testing.T) {
	t.Parallel()
	chartMock := helmremotemock.NewChartMock()
	indexMock := helmremotemock.NewIndexMock()
	indexCacheMock := cachemock.New[IndexLookup]()
	chartCacheMock := cachemock.New[[]byte]()

	indexCache := NewHelmIndexCache(indexMock, indexCacheMock)
	chartCache := NewHelmChartCache(chartMock, indexCache, chartCacheMock, aucache.NewNativeCache[map[string][]byte]())

	_, err := chartCache.RetrieveChart(context.Background(), openapi.HelmChartRepositoryChartReference{
		RepositoryURL: "ftp://example.com/charts",
		ChartName:     "mychart",
		ChartVersion:  new("1.0.0"),
	})
	require.Error(t, err)
	require.ErrorAs(t, err, new(*InvalidHelmRepositoryURLError))
}

func TestHelmChartCache_RetrieveChart_OCI_CacheMiss(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	chartMock := helmremotemock.NewChartMock()
	chartMock.AddChart("oci://example.com/charts/mychart:1.0.0", []byte("chart-data"))

	indexMock := helmremotemock.NewIndexMock()
	indexCacheMock := cachemock.New[IndexLookup]()
	chartCacheMock := cachemock.New[[]byte]()

	indexCache := NewHelmIndexCache(indexMock, indexCacheMock)
	chartCache := NewHelmChartCache(chartMock, indexCache, chartCacheMock, aucache.NewNativeCache[map[string][]byte]())

	chartBytes, err := chartCache.RetrieveChart(ctx, openapi.HelmChartRepositoryChartReference{
		RepositoryURL: "oci://example.com/charts",
		ChartName:     "mychart",
		ChartVersion:  new("1.0.0"),
	})
	require.NoError(t, err)
	assert.Equal(t, []byte("chart-data"), chartBytes)
	assert.Equal(t, int32(1), chartMock.GetChartCallCount.Load())
}

func TestHelmChartCache_RetrieveChart_OCI_CacheHit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	chartMock := helmremotemock.NewChartMock()
	chartMock.AddChart("oci://example.com/charts/mychart:1.0.0", []byte("chart-data"))

	indexMock := helmremotemock.NewIndexMock()
	indexCacheMock := cachemock.New[IndexLookup]()
	chartCacheMock := cachemock.New[[]byte]()

	indexCache := NewHelmIndexCache(indexMock, indexCacheMock)
	chartCache := NewHelmChartCache(chartMock, indexCache, chartCacheMock, aucache.NewNativeCache[map[string][]byte]())

	ref := openapi.HelmChartRepositoryChartReference{
		RepositoryURL: "oci://example.com/charts",
		ChartName:     "mychart",
		ChartVersion:  new("1.0.0"),
	}

	// First call: cache miss
	_, err := chartCache.RetrieveChart(ctx, ref)
	require.NoError(t, err)

	// Second call: cache hit
	chartBytes, err := chartCache.RetrieveChart(ctx, ref)
	require.NoError(t, err)
	assert.Equal(t, []byte("chart-data"), chartBytes)

	// Remote should only be called once
	assert.Equal(t, int32(1), chartMock.GetChartCallCount.Load())
}

func TestHelmChartCache_RetrieveChartToFileSystem(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Create a valid tgz from a minimal chart
	tarball := createTestChartTarball(t)

	chartMock := helmremotemock.NewChartMock()
	chartMock.AddChart("oci://example.com/charts/mychart:1.0.0", tarball)

	indexMock := helmremotemock.NewIndexMock()
	indexCacheMock := cachemock.New[IndexLookup]()
	chartCacheMock := cachemock.New[[]byte]()

	indexCache := NewHelmIndexCache(indexMock, indexCacheMock)
	chartCache := NewHelmChartCache(chartMock, indexCache, chartCacheMock, aucache.NewNativeCache[map[string][]byte]())

	destFS := filesystem.New()
	err := chartCache.RetrieveChartToFileSystem(ctx, openapi.HelmChartRepositoryChartReference{
		RepositoryURL: "oci://example.com/charts",
		ChartName:     "mychart",
		ChartVersion:  new("1.0.0"),
	}, destFS)
	require.NoError(t, err)

	// Verify extracted content
	assert.True(t, destFS.Exists(destFS.Join(destFS.Root, "mychart", "Chart.yaml")))
}

func TestHelmChartCache_RetrieveChartToFileSystem_ServesFilesFromCache(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	tarball := createTestChartTarball(t)

	chartMock := helmremotemock.NewChartMock()
	chartMock.AddChart("oci://example.com/charts/mychart:1.0.0", tarball)

	indexMock := helmremotemock.NewIndexMock()
	indexCache := NewHelmIndexCache(indexMock, cachemock.New[IndexLookup]())
	chartCache := NewHelmChartCache(
		chartMock,
		indexCache,
		cachemock.New[[]byte](),
		aucache.NewNativeCache[map[string][]byte](),
	)

	ref := openapi.HelmChartRepositoryChartReference{
		RepositoryURL: "oci://example.com/charts",
		ChartName:     "mychart",
		ChartVersion:  new("1.0.0"),
	}

	firstFS := filesystem.New()
	require.NoError(t, chartCache.RetrieveChartToFileSystem(ctx, ref, firstFS))
	require.True(t, firstFS.Exists(firstFS.Join(firstFS.Root, "mychart", "Chart.yaml")))

	// Mutate the first filesystem: the cached files must not notice.
	require.NoError(t, firstFS.WriteFile(firstFS.Join(firstFS.Root, "mychart", "Chart.yaml"), []byte("mutated")))

	secondFS := filesystem.New()
	require.NoError(t, chartCache.RetrieveChartToFileSystem(ctx, ref, secondFS))

	// The second retrieval was served from the files cache: the remote was
	// not fetched again, and the modification of the first request did not
	// reach the cache.
	assert.Equal(t, int32(1), chartMock.GetChartCallCount.Load())
	content, err := secondFS.ReadFile(secondFS.Join(secondFS.Root, "mychart", "Chart.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(content), "name: mychart")
}

func TestHelmChartCache_RetrieveChartToFileSystem_HTTP_ServesFilesFromCache(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	tarball := createTestChartTarball(t)

	indexMock := helmremotemock.NewIndexMock()
	indexMock.AddIndex("https://example.com/charts", []byte(`apiVersion: v1
entries:
  mychart:
    - name: mychart
      version: 1.0.0
      apiVersion: v2
      digest: sha256abc123
      urls:
        - https://example.com/charts/mychart-1.0.0.tgz
`))

	chartMock := helmremotemock.NewChartMock()
	chartMock.AddChart("https://example.com/charts/mychart-1.0.0.tgz", tarball)

	indexCache := NewHelmIndexCache(indexMock, cachemock.New[IndexLookup]())
	chartCache := NewHelmChartCache(
		chartMock,
		indexCache,
		cachemock.New[[]byte](),
		aucache.NewNativeCache[map[string][]byte](),
	)

	ref := openapi.HelmChartRepositoryChartReference{
		RepositoryURL: "https://example.com/charts",
		ChartName:     "mychart",
		ChartVersion:  new("1.0.0"),
	}

	for range 2 {
		destFS := filesystem.New()
		require.NoError(t, chartCache.RetrieveChartToFileSystem(ctx, ref, destFS))
		assert.True(t, destFS.Exists(destFS.Join(destFS.Root, "mychart", "Chart.yaml")))
	}

	assert.Equal(t, int32(1), chartMock.GetChartCallCount.Load())
}

func TestHelmChartCache_RetrieveChart_HTTP_MalformedChartURLBecomesInvalidIndexError(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	indexMock := helmremotemock.NewIndexMock()
	// The index advertises a chart URL that cannot be parsed (a space in the
	// host name): invalid content served by the upstream repository.
	indexMock.AddIndex("https://example.com/charts", []byte(`apiVersion: v1
entries:
  mychart:
    - name: mychart
      version: 1.0.0
      apiVersion: v2
      digest: sha256abc123
      urls:
        - http://exa mple.com/mychart-1.0.0.tgz
`))

	chartMock := helmremotemock.NewChartMock()
	indexCache := NewHelmIndexCache(indexMock, cachemock.New[IndexLookup]())
	chartCache := NewHelmChartCache(
		chartMock,
		indexCache,
		cachemock.New[[]byte](),
		aucache.NewNativeCache[map[string][]byte](),
	)

	_, err := chartCache.RetrieveChart(ctx, openapi.HelmChartRepositoryChartReference{
		RepositoryURL: "https://example.com/charts",
		ChartName:     "mychart",
		ChartVersion:  new("1.0.0"),
	})
	require.ErrorAs(t, err, new(*InvalidHelmIndexError))
	assert.Contains(t, err.Error(), "https://example.com/charts")
	assert.Equal(t, int32(0), chartMock.GetChartCallCount.Load())
}

func TestHelmChartCache_RetrieveChart_HTTP_CacheMiss(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	indexMock := helmremotemock.NewIndexMock()
	indexMock.AddIndex("https://example.com/charts", []byte(`apiVersion: v1
entries:
  mychart:
    - name: mychart
      version: 1.0.0
      apiVersion: v2
      digest: sha256abc123
      urls:
        - https://example.com/charts/mychart-1.0.0.tgz
`))

	chartMock := helmremotemock.NewChartMock()
	chartMock.AddChart("https://example.com/charts/mychart-1.0.0.tgz", []byte("http-chart-data"))

	indexCacheMock := cachemock.New[IndexLookup]()
	chartCacheMock := cachemock.New[[]byte]()

	indexCache := NewHelmIndexCache(indexMock, indexCacheMock)
	chartCache := NewHelmChartCache(chartMock, indexCache, chartCacheMock, aucache.NewNativeCache[map[string][]byte]())

	chartBytes, err := chartCache.RetrieveChart(ctx, openapi.HelmChartRepositoryChartReference{
		RepositoryURL: "https://example.com/charts",
		ChartName:     "mychart",
		ChartVersion:  new("1.0.0"),
	})
	require.NoError(t, err)
	assert.Equal(t, []byte("http-chart-data"), chartBytes)
}

// createTestChartTarball creates a minimal valid chart tarball.
func createTestChartTarball(t *testing.T) []byte {
	t.Helper()

	fs := filesystem.New()
	chartDir := fs.Join(fs.Root, "mychart")
	require.NoError(t, fs.MkdirAll(chartDir))

	chartYAML := `apiVersion: v2
name: mychart
version: 1.0.0
`
	f, err := fs.Create(fs.Join(chartDir, "Chart.yaml"))
	require.NoError(t, err)
	_, err = f.Write([]byte(chartYAML))
	require.NoError(t, err)
	require.NoError(t, f.Close())

	var buf bytes.Buffer
	require.NoError(t, targz.Compress(context.Background(), fs, fs.Root, "", &buf))
	return buf.Bytes()
}
