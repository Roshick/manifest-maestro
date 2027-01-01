package cache_test

import (
	"context"
	"fmt"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	aucache "github.com/Roshick/go-autumn-synchronization/cache"
	"github.com/stretchr/testify/require"

	openapi "github.com/Roshick/manifest-maestro-api"

	"github.com/Roshick/manifest-maestro/internal/service/cache"
)

const helmStampedeRequestCount = 20

type blockingHelmRemote struct {
	indexData []byte
	chartData []byte
	started   chan struct{}
	release   chan struct{}
	// passThrough lets a warm-up phase complete loads without blocking, so a
	// cache can be populated before the coalescing assertion phase starts.
	passThrough atomic.Bool

	indexCalls atomic.Int32
	chartCalls atomic.Int32
}

func newBlockingHelmRemote(indexData, chartData []byte) *blockingHelmRemote {
	return &blockingHelmRemote{
		indexData: indexData,
		chartData: chartData,
		started:   make(chan struct{}, 1),
		release:   make(chan struct{}),
	}
}

func (r *blockingHelmRemote) GetIndex(ctx context.Context, _ *url.URL) ([]byte, error) {
	r.indexCalls.Add(1)
	if err := r.wait(ctx); err != nil {
		return nil, err
	}
	return r.indexData, nil
}

func (r *blockingHelmRemote) GetChart(ctx context.Context, _ *url.URL) ([]byte, error) {
	r.chartCalls.Add(1)
	if err := r.wait(ctx); err != nil {
		return nil, err
	}
	return r.chartData, nil
}

func (r *blockingHelmRemote) wait(ctx context.Context) error {
	if r.passThrough.Load() {
		return nil
	}
	select {
	case r.started <- struct{}{}:
	default:
	}
	select {
	case <-r.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type getOrSetProbe[T any] struct {
	aucache.Cache[T]

	calls chan struct{}
}

func newGetOrSetProbe[T any](inner aucache.Cache[T], expectedCalls int) *getOrSetProbe[T] {
	return &getOrSetProbe[T]{
		Cache: inner,
		calls: make(chan struct{}, expectedCalls),
	}
}

func (c *getOrSetProbe[T]) GetOrSet(
	ctx context.Context,
	key string,
	loader func(context.Context) (T, error),
	retention time.Duration,
) (*T, error) {
	c.calls <- struct{}{}
	return c.Cache.GetOrSet(ctx, key, loader, retention)
}

func assertConcurrentHelmLoadsCoalesce(
	t *testing.T,
	remote *blockingHelmRemote,
	cacheCalls <-chan struct{},
	retrieve func(context.Context) error,
) {
	t.Helper()

	ctx := context.Background()
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, helmStampedeRequestCount)
	for range helmStampedeRequestCount {
		wg.Go(func() {
			<-start
			errs <- retrieve(ctx)
		})
	}
	close(start)

	select {
	case <-remote.started:
	case <-time.After(5 * time.Second):
		close(remote.release)
		t.Fatal("remote loader was not started")
	}

	deadline := time.After(5 * time.Second)
	for range helmStampedeRequestCount {
		select {
		case <-cacheCalls:
		case <-deadline:
			close(remote.release)
			t.Fatal("not all requests reached the cache loader")
		}
	}
	close(remote.release)

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("concurrent cache requests did not complete")
	}
	for range helmStampedeRequestCount {
		require.NoError(t, <-errs)
	}
}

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

func TestHelmIndexCache_CoalescesConcurrentMisses(t *testing.T) {
	t.Parallel()
	remote := newBlockingHelmRemote(validIndexYAML(), nil)
	indexCache := newGetOrSetProbe(aucache.NewNativeCache[cache.IndexLookup](), helmStampedeRequestCount)
	helmIndexCache := cache.NewHelmIndexCache(remote, indexCache)

	assertConcurrentHelmLoadsCoalesce(t, remote, indexCache.calls, func(ctx context.Context) error {
		index, err := helmIndexCache.RetrieveIndex(ctx, "https://example.com")
		if err == nil && index == nil {
			return fmt.Errorf("retrieved nil index")
		}
		return err
	})
	require.EqualValues(t, 1, remote.indexCalls.Load())
}

func TestHelmChartCache_CoalescesConcurrentMisses(t *testing.T) {
	t.Parallel()
	for _, testCase := range []struct {
		name            string
		repositoryURL   string
		chartVersion    *string
		indexData       []byte
		expectedIdxCall int64
	}{
		{
			name:          "OCI",
			repositoryURL: "oci://example.com/charts",
			chartVersion:  new("1.0.0"),
		},
		{
			name:            "HTTP",
			repositoryURL:   "https://example.com/charts",
			chartVersion:    new("1.0.0"),
			expectedIdxCall: 1,
			indexData: []byte(`apiVersion: v1
entries:
  mychart:
    - name: mychart
      version: 1.0.0
      apiVersion: v2
      digest: sha256abc123
      urls:
        - https://example.com/charts/mychart-1.0.0.tgz
`),
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			remote := newBlockingHelmRemote(testCase.indexData, []byte("chart-data"))
			indexCache := aucache.NewNativeCache[cache.IndexLookup]()
			index := cache.NewHelmIndexCache(remote, indexCache)
			if testCase.indexData != nil {
				// Warm the index cache without blocking, so the stampede phase
				// only has to coalesce the chart loads.
				remote.passThrough.Store(true)
				_, warmUpErr := index.RetrieveIndex(context.Background(), testCase.repositoryURL)
				require.NoError(t, warmUpErr)
				remote.passThrough.Store(false)
			}
			chartCache := newGetOrSetProbe(aucache.NewMemoryCache[[]byte](), helmStampedeRequestCount)
			helmChartCache := cache.NewHelmChartCache(
				remote,
				index,
				chartCache,
				aucache.NewNativeCache[map[string][]byte](),
			)
			chartReference := openapi.HelmChartRepositoryChartReference{
				RepositoryURL: testCase.repositoryURL,
				ChartName:     "mychart",
				ChartVersion:  testCase.chartVersion,
			}

			assertConcurrentHelmLoadsCoalesce(t, remote, chartCache.calls, func(ctx context.Context) error {
				chart, err := helmChartCache.RetrieveChart(ctx, chartReference)
				if err == nil && string(chart) != "chart-data" {
					return fmt.Errorf("got chart bytes %q, want %q", chart, "chart-data")
				}
				return err
			})
			require.EqualValues(t, 1, remote.chartCalls.Load())
			require.EqualValues(t, testCase.expectedIdxCall, remote.indexCalls.Load())
		})
	}
}
