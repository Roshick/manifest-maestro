//nolint:testpackage // calls the unexported parseIndex method
package cache

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v4/pkg/repo/v1"

	"github.com/Roshick/manifest-maestro/test/mock/cachemock"
	"github.com/Roshick/manifest-maestro/test/mock/helmremotemock"
)

func validIndexYAML() []byte {
	return []byte(`apiVersion: v1
entries:
  mychart:
    - name: mychart
      version: 0.1.0
      apiVersion: v2
      urls:
        - https://example.com/charts/mychart-0.1.0.tgz
    - name: mychart
      version: 0.2.0
      apiVersion: v2
      urls:
        - https://example.com/charts/mychart-0.2.0.tgz
  otherchart:
    - name: otherchart
      version: 1.0.0
      apiVersion: v2
      urls:
        - https://example.com/charts/otherchart-1.0.0.tgz
`)
}

func validIndexJSON() []byte {
	return []byte(`{
	"apiVersion": "v1",
	"entries": {
		"jsonchart": [
			{
				"name": "jsonchart",
				"version": "1.0.0",
				"apiVersion": "v2",
				"urls": ["https://example.com/charts/jsonchart-1.0.0.tgz"]
			}
		]
	}
}`)
}

func TestHelmIndexCache_RetrieveIndex_CacheMiss(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	indexMock := helmremotemock.NewIndexMock()
	indexMock.AddIndex("https://example.com", validIndexYAML())

	cacheMock := cachemock.New[IndexLookup]()
	indexCache := NewHelmIndexCache(indexMock, cacheMock)

	index, err := indexCache.RetrieveIndex(ctx, "https://example.com")
	require.NoError(t, err)
	require.NotNil(t, index)

	// Verify index was parsed correctly
	chartVersions, err := index.Get("mychart", "0.2.0")
	require.NoError(t, err)
	assert.Equal(t, "mychart", chartVersions.Name)
	assert.Equal(t, "0.2.0", chartVersions.Version)

	// Verify remote was called
	assert.Equal(t, int32(1), indexMock.GetIndexCallCount.Load())
}

func TestHelmIndexCache_RetrieveIndex_CacheHit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	indexMock := helmremotemock.NewIndexMock()
	indexMock.AddIndex("https://example.com", validIndexYAML())

	cacheMock := cachemock.New[IndexLookup]()
	indexCache := NewHelmIndexCache(indexMock, cacheMock)

	// First call: cache miss
	_, err := indexCache.RetrieveIndex(ctx, "https://example.com")
	require.NoError(t, err)

	// Second call: cache hit
	index, err := indexCache.RetrieveIndex(ctx, "https://example.com")
	require.NoError(t, err)
	require.NotNil(t, index)

	// Remote should only be called once
	assert.Equal(t, int32(1), indexMock.GetIndexCallCount.Load())

	// Index should still be correct from cache
	chartVersions, err := index.Get("mychart", "0.1.0")
	require.NoError(t, err)
	assert.Equal(t, "mychart", chartVersions.Name)
}

func TestHelmIndexCache_RetrieveIndex_CacheHitReusesParsedLookup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	indexMock := helmremotemock.NewIndexMock()
	indexMock.AddIndex("https://example.com", validIndexYAML())

	cacheMock := cachemock.New[IndexLookup]()
	indexCache := NewHelmIndexCache(indexMock, cacheMock)

	// First call
	index1, err := indexCache.RetrieveIndex(ctx, "https://example.com")
	require.NoError(t, err)

	// Second call (cache hit — the parsed projection is reused, not re-parsed)
	index2, err := indexCache.RetrieveIndex(ctx, "https://example.com")
	require.NoError(t, err)

	// Remote served exactly one index, no re-parse on hit
	assert.Equal(t, int32(1), indexMock.GetIndexCallCount.Load())

	// Both should return valid data
	cv1, err := index1.Get("mychart", "0.2.0")
	require.NoError(t, err)
	cv2, err := index2.Get("mychart", "0.2.0")
	require.NoError(t, err)

	assert.Equal(t, cv1, cv2)
}

func TestIndexLookup_Get_ExactVersion(t *testing.T) {
	t.Parallel()
	lookup := mustLookup(t, validIndexYAML())

	entry, err := lookup.Get("mychart", "0.1.0")
	require.NoError(t, err)
	assert.Equal(t, IndexEntry{
		Name:    "mychart",
		Version: "0.1.0",
		URLs:    []string{"https://example.com/charts/mychart-0.1.0.tgz"},
	}, *entry)
}

func TestIndexLookup_Get_EmptyVersionReturnsHighest(t *testing.T) {
	t.Parallel()
	lookup := mustLookup(t, validIndexYAML())

	entry, err := lookup.Get("mychart", "")
	require.NoError(t, err)
	assert.Equal(t, "0.2.0", entry.Version)
}

func TestIndexLookup_Get_Constraint(t *testing.T) {
	t.Parallel()
	lookup := mustLookup(t, validIndexYAML())

	entry, err := lookup.Get("mychart", "0.1.x")
	require.NoError(t, err)
	assert.Equal(t, "0.1.0", entry.Version)

	// no version satisfies the constraint
	_, err = lookup.Get("mychart", "^0.0.0")
	require.Error(t, err)

	entry, err = lookup.Get("mychart", "<1.0.0")
	require.NoError(t, err)
	assert.Equal(t, "0.2.0", entry.Version)
}

func TestIndexLookup_Get_Errors(t *testing.T) {
	t.Parallel()
	lookup := mustLookup(t, validIndexYAML())

	_, err := lookup.Get("nonexisting", "1.0.0")
	require.ErrorIs(t, err, repo.ErrNoChartName)

	_, err = lookup.Get("mychart", "9.9.9")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no chart version found for mychart-9.9.9")

	_, err = lookup.Get("mychart", "not a constraint [")
	require.Error(t, err)
}

func TestIndexLookup_Get_ReturnsCopiedEntry(t *testing.T) {
	t.Parallel()
	lookup := mustLookup(t, validIndexYAML())

	entry, err := lookup.Get("mychart", "0.1.0")
	require.NoError(t, err)
	entry.Version = "mutated"

	again, err := lookup.Get("mychart", "")
	require.NoError(t, err)
	assert.Equal(t, "0.2.0", again.Version)
}

func mustLookup(t *testing.T, indexYAML []byte) *IndexLookup {
	t.Helper()
	indexCache := &HelmIndexCache{}
	index, err := indexCache.parseIndex(indexYAML)
	require.NoError(t, err)
	return projectIndex(index)
}

func TestHelmIndexCache_ParseIndex_YAML(t *testing.T) {
	t.Parallel()
	indexCache := &HelmIndexCache{}

	index, err := indexCache.parseIndex(validIndexYAML())
	require.NoError(t, err)
	require.NotNil(t, index)

	assert.Equal(t, "v1", index.APIVersion)

	chartVersions, err := index.Get("mychart", "0.1.0")
	require.NoError(t, err)
	assert.Equal(t, "mychart", chartVersions.Name)
	assert.Len(t, chartVersions.URLs, 1)
}

func TestHelmIndexCache_ParseIndex_JSON(t *testing.T) {
	t.Parallel()
	indexCache := &HelmIndexCache{}

	index, err := indexCache.parseIndex(validIndexJSON())
	require.NoError(t, err)
	require.NotNil(t, index)

	chartVersions, err := index.Get("jsonchart", "1.0.0")
	require.NoError(t, err)
	assert.Equal(t, "jsonchart", chartVersions.Name)
}

func TestHelmIndexCache_ParseIndex_Empty(t *testing.T) {
	t.Parallel()
	indexCache := &HelmIndexCache{}

	_, err := indexCache.parseIndex([]byte{})
	assert.Error(t, err)
}

func TestHelmIndexCache_ParseIndex_MultipleCharts(t *testing.T) {
	t.Parallel()
	indexCache := &HelmIndexCache{}

	index, err := indexCache.parseIndex(validIndexYAML())
	require.NoError(t, err)

	// mychart has 2 versions
	myChartVersions := index.Entries["mychart"]
	assert.Len(t, myChartVersions, 2)

	// otherchart has 1 version
	otherChartVersions := index.Entries["otherchart"]
	assert.Len(t, otherChartVersions, 1)
}

func TestHelmIndexCache_ParseIndex_FiltersInvalidAndNilEntries(t *testing.T) {
	t.Parallel()
	indexCache := &HelmIndexCache{}

	indexYAML := []byte(`apiVersion: v1
entries:
  mixedchart:
    - null
    - name: mixedchart
      version: 1.0.0
      apiVersion: v2
      urls:
        - https://example.com/charts/mixedchart-1.0.0.tgz
    - version: 2.0.0
      apiVersion: v2
      urls:
        - https://example.com/charts/unnamed-2.0.0.tgz
  brokenchart:
    - null
`)

	index, err := indexCache.parseIndex(indexYAML)
	require.NoError(t, err)
	require.NotNil(t, index)

	// Only the valid version remains; nil and invalid (missing name) entries are removed
	mixedChartVersions := index.Entries["mixedchart"]
	require.Len(t, mixedChartVersions, 1)
	assert.Equal(t, "mixedchart", mixedChartVersions[0].Name)
	assert.Equal(t, "1.0.0", mixedChartVersions[0].Version)

	// A chart consisting solely of nil entries ends up empty
	assert.Empty(t, index.Entries["brokenchart"])
}

func TestHelmIndexCache_ParseIndex_DefaultsMissingAPIVersion(t *testing.T) {
	t.Parallel()
	indexCache := &HelmIndexCache{}

	indexYAML := []byte(`apiVersion: v1
entries:
  legacychart:
    - name: legacychart
      version: 1.0.0
      urls:
        - https://example.com/charts/legacychart-1.0.0.tgz
`)

	index, err := indexCache.parseIndex(indexYAML)
	require.NoError(t, err)

	legacyChartVersions := index.Entries["legacychart"]
	require.Len(t, legacyChartVersions, 1)
	assert.NotEmpty(t, legacyChartVersions[0].APIVersion)
}

func TestHelmIndexCache_ParseIndex_MissingAPIVersion(t *testing.T) {
	t.Parallel()
	indexCache := &HelmIndexCache{}

	_, err := indexCache.parseIndex([]byte(`entries: {}`))
	assert.Error(t, err)
}

func TestHelmIndexCache_RetrieveIndex_InvalidContentBecomesInvalidIndexError(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	for _, content := range []string{"{{{", "", "entries: [unterminated"} {
		indexMock := helmremotemock.NewIndexMock()
		indexMock.AddIndex("https://example.com", []byte(content))

		indexCache := NewHelmIndexCache(indexMock, cachemock.New[IndexLookup]())

		_, err := indexCache.RetrieveIndex(ctx, "https://example.com")
		var invalidIndexErr *InvalidHelmIndexError
		require.ErrorAs(t, err, &invalidIndexErr, "content %q", content)
		require.Contains(t, err.Error(), "https://example.com")
	}
}

func TestHelmIndexCache_RetrieveIndex_UnparseableRepositoryURL(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	indexCache := NewHelmIndexCache(helmremotemock.NewIndexMock(), cachemock.New[IndexLookup]())

	_, err := indexCache.RetrieveIndex(ctx, "https://exa mple.com/\x7f")
	var invalidURLErr *InvalidHelmRepositoryURLError
	require.ErrorAs(t, err, &invalidURLErr)
}
