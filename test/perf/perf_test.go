//go:build perf

// Package perf replays recorded API requests against the V1 handler stack (caches, providers, renderers) with
// in-memory git and helm remotes, verifies the responses against golden files and reports time and memory usage.
//
// Scenarios live in test/perf/testdata/<name> (committed public fixtures) or test/resources/perf/<name>
// (git-ignored, for scenarios containing non-public data):
//
//	scenario.json      {"repositories": {"<url>": {"<ref>": "<commit>"}}, "indexes": {"<repo url>": "<file>"},
//	                   "charts": {"<chart url>": "<file or directory>"}}
//	repos/<commit>/    snapshot of the repository at that commit, e.g. via `git archive <commit> | tar -x`
//	charts/<entry>     chart archives or chart directories packed into archives when the scenario loads
//	indexes/<file>     repository indexes served by the helm remote
//	requests/<n>.json  request bodies; the name is "<anything>-<endpoint>" with "/" in the endpoint replaced by
//	                   "_", e.g. "1-helm_actions_render-chart.json"
//	golden/<n>.json    expected response bodies, written with PERF_UPDATE_GOLDEN=1
//
// TestPerfStampede additionally hammers a fresh (cold) handler with concurrent identical requests to exercise
// the remote-fetch deduplication and reports how many remote calls were needed.
//
// Usage: go test -tags perf ./test/perf/ -run 'TestPerf(Stampede)?' -v -count=1
// Benchmark warm requests without measurement-loop overhead or forced GC with:
//
//	go test -tags perf ./test/perf/ -run '^$' -bench '^BenchmarkPerf$' -benchmem [-cpuprofile cpu.pprof] [-memprofile mem.pprof]
//
// Optional env:
//
//	PERF_RUNS               warm runs per request, default 5
//	PERF_SCENARIOS          comma separated scenario names
//	PERF_REMOTE_LATENCY_MS  simulated latency for every mocked remote call (ToHash, CloneCommit, GetChart, GetIndex),
//	                        default 0. Real-world anchors: git ls-remote 30-300ms, git fetch 100ms-2s, chart download
//	                        50-500ms. Use e.g. PERF_REMOTE_LATENCY_MS=50 to see remote round-trips reflected in the
//	                        numbers instead of pure in-process render cost.
//	PERF_STAMPEDE           concurrent identical requests in TestPerfStampede, default 30
//	PERF_STAMPEDE_REQUEST   optional request file name prefix to stampede; by default all requests are tested
package perf_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	aucache "github.com/Roshick/go-autumn-synchronization/cache"
	"github.com/Roshick/go-autumn-web/auth"
	"github.com/go-chi/chi/v5"
	"github.com/go-git/go-git/v5"
	"github.com/stretchr/testify/require"

	"github.com/Roshick/manifest-maestro/internal/service/cache"
	"github.com/Roshick/manifest-maestro/internal/service/helm"
	"github.com/Roshick/manifest-maestro/internal/service/kustomize"
	"github.com/Roshick/manifest-maestro/internal/web/controller"
	"github.com/Roshick/manifest-maestro/pkg/filesystem"
	"github.com/Roshick/manifest-maestro/pkg/targz"
	"github.com/Roshick/manifest-maestro/test/mock/gitmock"
)

const (
	privateDataDir = "../resources/perf"
	publicDataDir  = "testdata"
)

type scenarioConfig struct {
	Repositories map[string]map[string]string `json:"repositories"`
	Indexes      map[string]string            `json:"indexes"`
	Charts       map[string]string            `json:"charts"`
}

type request struct {
	name string
	path string
	body []byte
}

type helmRemote struct {
	charts  map[string][]byte
	indexes map[string][]byte
	latency time.Duration

	GetChartCalls atomic.Int64
	GetIndexCalls atomic.Int64
}

func (h *helmRemote) GetChart(ctx context.Context, chartURL url.URL) ([]byte, error) {
	h.GetChartCalls.Add(1)
	if err := sleepContext(ctx, h.latency); err != nil {
		return nil, err
	}
	if data, ok := h.charts[chartURL.String()]; ok {
		return data, nil
	}
	return nil, fmt.Errorf("unknown chart %s", chartURL.String())
}

func (h *helmRemote) GetIndex(ctx context.Context, repositoryURL url.URL) ([]byte, error) {
	h.GetIndexCalls.Add(1)
	if err := sleepContext(ctx, h.latency); err != nil {
		return nil, err
	}
	if data, ok := h.indexes[repositoryURL.String()]; ok {
		return data, nil
	}
	return nil, fmt.Errorf("unknown index %s", repositoryURL.String())
}

// remoteLatency returns the simulated per-call latency for mocked remote operations.
func remoteLatency() time.Duration {
	if ms, err := strconv.Atoi(os.Getenv("PERF_REMOTE_LATENCY_MS")); err == nil && ms > 0 {
		return time.Duration(ms) * time.Millisecond
	}
	return 0
}

// sleepContext blocks for d, aborting early if the request context is cancelled.
func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type remoteStats struct {
	git  *gitmock.Mock
	helm *helmRemote
}

type remoteCallCounts struct {
	toHash   int32
	clone    int32
	getChart int64
	getIndex int64
}

func (s *remoteStats) calls() remoteCallCounts {
	return remoteCallCounts{
		toHash:   s.git.ToHashCallCount.Load(),
		clone:    s.git.CloneCommitCallCount.Load(),
		getChart: s.helm.GetChartCalls.Load(),
		getIndex: s.helm.GetIndexCalls.Load(),
	}
}

func (s *remoteStats) summary() string {
	calls := s.calls()
	return fmt.Sprintf("toHash=%d cloneCommit=%d getChart=%d getIndex=%d",
		calls.toHash, calls.clone, calls.getChart, calls.getIndex)
}

func loadScenario(t testing.TB, dir string) (http.Handler, []request, *remoteStats) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "scenario.json"))
	require.NoError(t, err)
	var cfg scenarioConfig
	require.NoError(t, json.Unmarshal(raw, &cfg))

	latency := remoteLatency()
	gitMock := gitmock.NewMock().
		WithToHash(func(ctx context.Context, repositoryURL string, ref string) (string, error) {
			if err := sleepContext(ctx, latency); err != nil {
				return "", err
			}
			if commit, ok := cfg.Repositories[repositoryURL][ref]; ok {
				return commit, nil
			}
			return "", fmt.Errorf("unknown reference %s %s", repositoryURL, ref)
		}).
		WithCloneCommit(func(ctx context.Context, _ string, commit string) (*git.Repository, error) {
			if err := sleepContext(ctx, latency); err != nil {
				return nil, err
			}
			return gitmock.CreateRepoFromDir(filepath.Join(dir, "repos", commit))
		})

	remote := &helmRemote{
		charts:  make(map[string][]byte),
		indexes: make(map[string][]byte),
		latency: latency,
	}
	for chartURL, file := range cfg.Charts {
		data, readErr := readChartData(dir, file)
		require.NoError(t, readErr)
		remote.charts[chartURL] = data
	}
	for repositoryURL, file := range cfg.Indexes {
		data, readErr := os.ReadFile(filepath.Join(dir, "indexes", file))
		require.NoError(t, readErr)
		remote.indexes[repositoryURL] = data
	}

	// same composition as internal/wiring with the default (in-memory) caches
	gitRepositoryCache := cache.NewGitRepositoryCache(
		gitMock,
		aucache.NewMemoryCache[string](),
		aucache.NewMemoryCache[[]byte](),
	)
	helmIndexCache := cache.NewHelmIndexCache(remote, aucache.NewMemoryCache[[]byte]())
	helmChartCache := cache.NewHelmChartCache(remote, helmIndexCache, aucache.NewMemoryCache[[]byte]())
	router := chi.NewRouter()
	controller.NewV1Controller(nil, []auth.AuthorizationFn{func(_ *http.Request) bool { return true }},
		helm.NewChartProvider(helmChartCache, gitRepositoryCache), helm.NewChartRenderer(nil),
		kustomize.NewKustomizationProvider(gitRepositoryCache), kustomize.NewKustomizationRenderer(),
	).WireUp(context.Background(), router)

	requests := loadRequests(t, dir)
	return router, requests, &remoteStats{git: gitMock, helm: remote}
}

func loadRequests(t testing.TB, dir string) []request {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "requests", "*.json"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	requests := make([]request, 0, len(files))
	for _, file := range files {
		body, readErr := os.ReadFile(file)
		require.NoError(t, readErr)
		name := strings.TrimSuffix(filepath.Base(file), ".json")
		_, endpoint, found := strings.Cut(name, "-")
		require.Truef(t, found, "request file name %q lacks an endpoint", name)
		requests = append(requests, request{
			name: name,
			path: "/rest/api/v1/" + strings.ReplaceAll(endpoint, "_", "/"),
			body: body,
		})
	}
	return requests
}

func readChartData(dir string, entry string) ([]byte, error) {
	chartPath := filepath.Join(dir, "charts", entry)
	info, err := os.Stat(chartPath)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return os.ReadFile(chartPath)
	}

	chartName := filepath.Base(chartPath)
	fileSystem := filesystem.New()
	chartRoot := fileSystem.Join(fileSystem.Root, chartName)
	var copyDirectory func(string, string) error
	copyDirectory = func(source, target string) error {
		entries, innerErr := os.ReadDir(source)
		if innerErr != nil {
			return innerErr
		}
		if innerErr = fileSystem.MkdirAll(target); innerErr != nil {
			return innerErr
		}
		for _, child := range entries {
			sourcePath := filepath.Join(source, child.Name())
			targetPath := fileSystem.Join(target, child.Name())
			if child.IsDir() {
				if innerErr = copyDirectory(sourcePath, targetPath); innerErr != nil {
					return innerErr
				}
				continue
			}
			data, readErr := os.ReadFile(sourcePath)
			if readErr != nil {
				return readErr
			}
			file, createErr := fileSystem.Create(targetPath)
			if createErr != nil {
				return createErr
			}
			if _, createErr = file.Write(data); createErr != nil {
				_ = file.Close()
				return createErr
			}
			if createErr = file.Close(); createErr != nil {
				return createErr
			}
		}
		return nil
	}
	if err = copyDirectory(chartPath, chartRoot); err != nil {
		return nil, err
	}

	var archive bytes.Buffer
	if err = targz.Compress(context.Background(), fileSystem, chartRoot, chartName, &archive); err != nil {
		return nil, err
	}
	return archive.Bytes(), nil
}

func serve(handler http.Handler, req request) (int, []byte) {
	httpReq := httptest.NewRequest(http.MethodPost, req.path, bytes.NewReader(req.body))
	httpReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httpReq)
	return rec.Code, rec.Body.Bytes()
}

type measurement struct {
	wall       time.Duration
	totalAlloc uint64
	mallocs    uint64
	peakHeap   uint64
}

// measure reports the resources used by fn. peakHeap is the sampled maximum of the live heap above the heap before
// fn started, i.e. an approximation of the additional memory needed.
func measure(fn func()) measurement {
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)

	var peak atomic.Uint64
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		var stats runtime.MemStats
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				runtime.ReadMemStats(&stats)
				if stats.HeapAlloc > peak.Load() {
					peak.Store(stats.HeapAlloc)
				}
			}
		}
	})

	start := time.Now()
	fn()
	wall := time.Since(start)
	close(done)
	wg.Wait()

	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	peakHeap := max(peak.Load(), after.HeapAlloc)
	return measurement{
		wall:       wall,
		totalAlloc: after.TotalAlloc - before.TotalAlloc,
		mallocs:    after.Mallocs - before.Mallocs,
		peakHeap:   peakHeap - min(peakHeap, before.HeapAlloc),
	}
}

func median(ms []measurement) measurement {
	pick := func(value func(m measurement) uint64) uint64 {
		values := make([]uint64, 0, len(ms))
		for _, m := range ms {
			values = append(values, value(m))
		}
		slices.Sort(values)
		return values[len(values)/2]
	}
	return measurement{
		wall:       time.Duration(pick(func(m measurement) uint64 { return uint64(m.wall) })),
		totalAlloc: pick(func(m measurement) uint64 { return m.totalAlloc }),
		mallocs:    pick(func(m measurement) uint64 { return m.mallocs }),
		peakHeap:   pick(func(m measurement) uint64 { return m.peakHeap }),
	}
}

func meanWall(ms []measurement) time.Duration {
	if len(ms) == 0 {
		return 0
	}
	var total time.Duration
	for _, m := range ms {
		total += m.wall
	}
	return total / time.Duration(len(ms))
}

func row(scenario string, name string, cold string, m measurement, mean time.Duration) string {
	mib := func(b uint64) string { return fmt.Sprintf("%.1f MiB", float64(b)/(1<<20)) }
	return fmt.Sprintf("| %s | %s | %s | %v | %v | %s | %d | %s |", scenario, name, cold,
		m.wall.Round(100*time.Microsecond), mean.Round(100*time.Microsecond),
		mib(m.totalAlloc), m.mallocs, mib(m.peakHeap))
}

func runs() int {
	if n, err := strconv.Atoi(os.Getenv("PERF_RUNS")); err == nil && n > 0 {
		return n
	}
	return 5
}

func scenarios(t testing.TB) []string {
	if raw := os.Getenv("PERF_SCENARIOS"); raw != "" {
		names := strings.Split(raw, ",")
		for _, name := range names {
			require.Truef(t, filepath.IsLocal(name), "invalid scenario name %q", name)
			_ = scenarioDir(t, name)
		}
		return names
	}
	var names []string
	seen := make(map[string]struct{})
	for _, dir := range []string{publicDataDir, privateDataDir} {
		entries, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			continue
		}
		require.NoError(t, err)
		for _, entry := range entries {
			if entry.IsDir() {
				if _, exists := seen[entry.Name()]; !exists {
					names = append(names, entry.Name())
					seen[entry.Name()] = struct{}{}
				}
			}
		}
	}
	if len(names) == 0 {
		t.Skipf("no scenarios in %s or %s", publicDataDir, privateDataDir)
	}
	slices.Sort(names)
	return names
}

func scenarioDir(t testing.TB, name string) string {
	t.Helper()
	for _, dir := range []string{publicDataDir, privateDataDir} {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err == nil {
			require.Truef(t, info.IsDir(), "scenario %q is not a directory", name)
			return path
		}
		if !os.IsNotExist(err) {
			require.NoError(t, err)
		}
	}
	t.Fatalf("scenario %q was not found in %s or %s", name, publicDataDir, privateDataDir)
	return ""
}

func checkGolden(t *testing.T, goldenFile string, name string, body []byte) {
	t.Helper()
	if os.Getenv("PERF_UPDATE_GOLDEN") != "" {
		require.NoError(t, os.MkdirAll(filepath.Dir(goldenFile), 0o755))
		require.NoError(t, os.WriteFile(goldenFile, body, 0o600))
		return
	}
	expected, err := os.ReadFile(goldenFile)
	require.NoError(t, err)
	if !bytes.Equal(expected, body) {
		require.JSONEqf(t, string(expected), string(body), "%s differs from golden file", name)
		t.Errorf("%s is equivalent to but not identical with golden file", name)
	}
}

// measureConcurrently sends all requests of a scenario at once, as a client rendering several apps would.
func measureConcurrently(t *testing.T, handler http.Handler, requests []request) measurement {
	t.Helper()
	var failed atomic.Bool
	m := measure(func() {
		var wg sync.WaitGroup
		for _, req := range requests {
			wg.Go(func() {
				if status, _ := serve(handler, req); status != http.StatusOK {
					failed.Store(true)
				}
			})
		}
		wg.Wait()
	})
	require.False(t, failed.Load(), "concurrent request failed")
	return m
}

func TestPerf(t *testing.T) {
	var report []string
	var allStats []string
	for _, scenario := range scenarios(t) {
		t.Run(scenario, func(t *testing.T) {
			dir := scenarioDir(t, scenario)
			handler, requests, stats := loadScenario(t, dir)

			// the first call of each request fills the caches (cold), all further calls hit them (warm)
			for _, req := range requests {
				var status int
				var body []byte
				cold := measure(func() { status, body = serve(handler, req) })
				require.Equalf(t, http.StatusOK, status, "%s: %s", req.name, body)

				checkGolden(t, filepath.Join(dir, "golden", req.name+".json"), req.name, body)

				warm := make([]measurement, 0, runs())
				for range runs() {
					warm = append(warm, measure(func() { status, body = serve(handler, req) }))
					require.Equal(t, http.StatusOK, status)
				}
				report = append(
					report,
					row(scenario, req.name, cold.wall.Round(time.Millisecond).String(),
						median(warm), meanWall(warm)),
				)
			}

			concurrent := make([]measurement, 0, runs())
			for range runs() {
				concurrent = append(concurrent, measureConcurrently(t, handler, requests))
			}
			report = append(report, row(scenario, "all concurrently", "",
				median(concurrent), meanWall(concurrent)))
			if len(stats.helm.indexes) > 0 {
				require.Positive(t, stats.helm.GetIndexCalls.Load(), "scenario indexes were not fetched")
				require.Positive(t, stats.helm.GetChartCalls.Load(), "scenario charts were not fetched")
			}
			allStats = append(allStats, fmt.Sprintf("%s: %s", scenario, stats.summary()))
		})
	}

	t.Logf("\n| scenario | request | cold | warm median | warm mean | alloc | mallocs | peak heap |\n"+
		"|---|---|---|---|---|---|---|---|\n%s\n\nremote calls after all runs (%d runs, simulated latency %v per call):\n%s",
		strings.Join(report, "\n"), runs(), remoteLatency(), strings.Join(allStats, "\n"))
}

// BenchmarkPerf reports warm request cost without the GC and heap-sampling overhead of TestPerf's report helper.
func BenchmarkPerf(b *testing.B) {
	for _, scenario := range scenarios(b) {
		scenario := scenario
		b.Run(scenario, func(b *testing.B) {
			dir := scenarioDir(b, scenario)
			requests := loadRequests(b, dir)
			for _, req := range requests {
				req := req
				b.Run(req.name, func(b *testing.B) {
					handler, _, _ := loadScenario(b, dir)
					status, body := serve(handler, req)
					if status != http.StatusOK {
						b.Fatalf("cold request failed with status %d: %s", status, body)
					}
					b.ReportAllocs()
					b.ResetTimer()
					for range b.N {
						status, _ = serve(handler, req)
						if status != http.StatusOK {
							b.Fatalf("warm request failed with status %d", status)
						}
					}
				})
			}
		})
	}
}

// TestPerfStampede hammers a freshly built (cold) handler with concurrent identical requests, as happens when a
// fleet of services renders the same manifests at once after a deploy. It reports how many remote calls the
// service needed: with fetch deduplication the answer is one per distinct resource regardless of concurrency,
// without it every request hits the remote.
func TestPerfStampede(t *testing.T) {
	size := 30
	if n, err := strconv.Atoi(os.Getenv("PERF_STAMPEDE")); err == nil && n > 0 {
		size = n
	}
	wanted := os.Getenv("PERF_STAMPEDE_REQUEST")

	var report []string
	matched := false
	for _, scenario := range scenarios(t) {
		t.Run(scenario, func(t *testing.T) {
			dir := scenarioDir(t, scenario)
			_, requests, _ := loadScenario(t, dir)
			for _, req := range requests {
				if wanted != "" && !strings.HasPrefix(req.name, wanted) {
					continue
				}
				matched = true
				req := req
				t.Run(req.name, func(t *testing.T) {
					handler, _, stats := loadScenario(t, dir)
					singleHandler, _, singleStats := loadScenario(t, dir)
					status, body := serve(singleHandler, req)
					require.Equalf(t, http.StatusOK, status, "single cold request failed: %s", body)
					expectedCalls := singleStats.calls()
					require.Greater(t, expectedCalls.total(), int64(0), "single cold request made no remote calls")

					var failed atomic.Bool
					start := time.Now()
					var wg sync.WaitGroup
					for range size {
						wg.Go(func() {
							if status, _ := serve(handler, req); status != http.StatusOK {
								failed.Store(true)
							}
						})
					}
					wg.Wait()
					elapsed := time.Since(start)
					require.False(t, failed.Load(), "stampede request failed")
					require.Equal(t, expectedCalls, stats.calls(),
						"a concurrent cold stampede should make no more remote calls than one cold request")

					report = append(report, fmt.Sprintf(
						"| %s | %s | %d concurrent | %v | %s |",
						scenario, req.name, size, elapsed.Round(100*time.Microsecond), stats.summary()))
				})
			}
		})
	}
	require.Truef(t, matched, "no request name starts with %q", wanted)

	t.Logf("\n| scenario | request | stampede | total wall | remote calls |\n"+
		"|---|---|---|---|---|\n%s\n(simulated latency %v per remote call)",
		strings.Join(report, "\n"), remoteLatency())
}

func (c remoteCallCounts) total() int64 {
	return int64(c.toHash) + int64(c.clone) + c.getChart + c.getIndex
}
