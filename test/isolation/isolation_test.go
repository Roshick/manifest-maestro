// Package isolation_test drives the full V1 handler stack (caches, providers,
// renderers) with concurrent requests carrying distinct per-request data and
// asserts that no response ever contains data belonging to another request.
//
// This guards the invariant the caching strategy relies on: cached structures
// (tarball bytes, expanded repository files, parsed index lookups) are shared
// between requests, but nothing derived from one request may leak into
// another. The tests run against the same cache composition as production
// wiring (native per-instance caches), including the cold-miss stampede and
// the warm cache-hit path.
package isolation_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	aucache "github.com/Roshick/go-autumn-synchronization/cache"
	"github.com/go-chi/chi/v5"
	"github.com/go-git/go-git/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	openapi "github.com/Roshick/manifest-maestro-api"
	"github.com/Roshick/manifest-maestro/internal/service/cache"
	"github.com/Roshick/manifest-maestro/internal/service/helm"
	"github.com/Roshick/manifest-maestro/internal/service/kustomize"
	"github.com/Roshick/manifest-maestro/internal/web/controller"
	"github.com/Roshick/manifest-maestro/pkg/filesystem"
	"github.com/Roshick/manifest-maestro/pkg/targz"
	"github.com/Roshick/manifest-maestro/test/mock/gitmock"
	"github.com/Roshick/manifest-maestro/test/mock/helmremotemock"
)

const (
	requestCount    = 24
	repositoryURL   = "https://git.example.test/team/iso.git"
	chartIndexURL   = "https://charts.example.test/iso"
	chartTarballURL = "https://charts.example.test/iso/isochart-1.0.0.tgz"
)

// stack bundles the handler under test with the remote mocks so tests can
// assert on remote interaction counts.
type stack struct {
	handler   http.Handler
	git       *gitmock.Mock
	chartMock *helmremotemock.ChartMock
	indexMock *helmremotemock.IndexMock
}

// buildStack wires the production cache composition over in-memory mocks:
// one git repository serving a kustomization overlay, one helm repository
// serving a chart whose template renders .Values.message.
func buildStack(t *testing.T) *stack {
	t.Helper()

	repoDir := t.TempDir()
	overlayDir := filepath.Join(repoDir, "overlay")
	require.NoError(t, os.MkdirAll(overlayDir, 0o755))
	writeFile(t, filepath.Join(overlayDir, "kustomization.yaml"), `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - configmap.yaml
  - injection.yaml
`)
	writeFile(t, filepath.Join(overlayDir, "configmap.yaml"), `apiVersion: v1
kind: ConfigMap
metadata:
  name: base-cm
data:
  role: base
`)

	gitMock := gitmock.NewMock().
		WithToHash(func(_ context.Context, _ string, _ string) (string, error) {
			return "abc123commithashthatisfortycharactersss", nil
		}).
		WithCloneCommit(func(_ context.Context, _ string, _ string) (*git.Repository, error) {
			return gitmock.CreateRepoFromDir(repoDir)
		})

	chartMock := helmremotemock.NewChartMock()
	chartMock.AddChart(chartTarballURL, buildChartArchive(t))

	indexMock := helmremotemock.NewIndexMock()
	indexMock.AddIndex(chartIndexURL, []byte(fmt.Sprintf(`apiVersion: v1
entries:
  isochart:
    - name: isochart
      version: 1.0.0
      apiVersion: v2
      urls:
        - %s
`, chartTarballURL)))

	// same composition as internal/wiring with the default (in-memory) caches
	gitRepositoryCache := cache.NewGitRepositoryCache(
		gitMock,
		aucache.NewMemoryCache[string](),
		aucache.NewMemoryCache[[]byte](),
		aucache.NewNativeCache[map[string][]byte](),
	)
	helmIndexCache := cache.NewHelmIndexCache(indexMock, aucache.NewNativeCache[cache.IndexLookup]())
	helmChartCache := cache.NewHelmChartCache(
		chartMock,
		helmIndexCache,
		aucache.NewMemoryCache[[]byte](),
		aucache.NewNativeCache[map[string][]byte](),
	)

	router := chi.NewRouter()
	controller.NewV1Controller(nil,
		helm.NewChartProvider(helmChartCache, gitRepositoryCache), helm.NewChartRenderer(nil),
		kustomize.NewKustomizationProvider(gitRepositoryCache), kustomize.NewKustomizationRenderer(),
	).WireUp(context.Background(), router)

	return &stack{
		handler:   router,
		git:       gitMock,
		chartMock: chartMock,
		indexMock: indexMock,
	}
}

// buildChartArchive packs a minimal chart whose only template renders
// .Values.message, the per-request value the helm isolation tests vary.
func buildChartArchive(t *testing.T) []byte {
	t.Helper()

	fileSystem := filesystem.New()
	chartDir := fileSystem.Join(fileSystem.Root, "isochart")
	require.NoError(t, fileSystem.MkdirAll(fileSystem.Join(chartDir, "templates")))

	writeFSFile(t, fileSystem, fileSystem.Join(chartDir, "Chart.yaml"), `apiVersion: v2
name: isochart
version: 1.0.0
`)
	writeFSFile(t, fileSystem, fileSystem.Join(chartDir, "templates", "cm.yaml"), `apiVersion: v1
kind: ConfigMap
metadata:
  name: iso-cm
data:
  message: {{ .Values.message | quote }}
`)

	var archive bytes.Buffer
	require.NoError(t, targz.Compress(context.Background(), fileSystem, chartDir, "isochart", &archive))
	return archive.Bytes()
}

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func writeFSFile(t *testing.T, fileSystem *filesystem.FileSystem, path string, content string) {
	t.Helper()
	file, err := fileSystem.Create(path)
	require.NoError(t, err)
	_, err = file.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, file.Close())
}

func post(t *testing.T, handler http.Handler, path string, body any) (int, []byte) {
	t.Helper()
	encoded, err := json.Marshal(body)
	require.NoError(t, err)
	httpReq := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(encoded))
	httpReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httpReq)
	return rec.Code, rec.Body.Bytes()
}

func kustomizeBody(index int) map[string]any {
	return map[string]any{
		"reference": map[string]any{
			"repositoryURL": repositoryURL,
			"reference":     "main",
			"path":          "overlay",
		},
		"parameters": map[string]any{
			"manifestInjections": []any{
				map[string]any{
					// Every request materializes its own filesystem, so the
					// fixed file name is per-request; the manifest content
					// carries the unique token.
					"fileName": "injection.yaml",
					"manifests": []any{
						map[string]any{
							"content": map[string]any{
								"apiVersion": "v1",
								"kind":       "ConfigMap",
								"metadata":   map[string]any{"name": fmt.Sprintf("injected-%03d", index)},
								"data":       map[string]any{"owner": fmt.Sprintf("request-%03d", index)},
							},
						},
					},
				},
			},
		},
	}
}

func helmBody(index int) map[string]any {
	return map[string]any{
		"reference": map[string]any{
			"repositoryURL": chartIndexURL,
			"chartName":     "isochart",
			"chartVersion":  "1.0.0",
		},
		"parameters": map[string]any{
			"releaseName": fmt.Sprintf("rel-%03d", index),
			"values": map[string]string{
				"message": fmt.Sprintf("msg-%03d", index),
			},
		},
	}
}

// assertNoLeak checks that body contains exactly one unique token and none of
// the other tokens generated for the concurrent batch.
func assertNoLeak(t *testing.T, body string, index int, tokenFormat string) {
	t.Helper()
	own := fmt.Sprintf(tokenFormat, index)
	assert.Contains(t, body, own, "response must contain its own data")
	for other := range requestCount {
		if other == index {
			continue
		}
		foreign := fmt.Sprintf(tokenFormat, other)
		assert.NotContains(t, body, foreign, "response leaked data of another request (%s)", foreign)
	}
}

// runConcurrent fires requestCount requests through the handler at once and
// returns one body per request index.
func runConcurrent(
	t *testing.T,
	handler http.Handler,
	path string,
	bodyFor func(index int) map[string]any,
) []string {
	t.Helper()

	bodies := make([]string, requestCount)
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, requestCount)
	for index := range requestCount {
		wg.Go(func() {
			<-start
			code, body := post(t, handler, path, bodyFor(index))
			if code != http.StatusOK {
				errs <- fmt.Errorf("request %d: status %d: %s", index, code, body)
				return
			}
			bodies[index] = string(body)
		})
	}
	close(start)

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	<-done
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	return bodies
}

func TestKustomizeRendersStayIsolatedUnderConcurrency(t *testing.T) {
	t.Parallel()

	stack := buildStack(t)
	const path = "/rest/api/v1/kustomize/actions/render-kustomization"

	// Cold batch: every request races the same repository cache miss.
	bodies := runConcurrent(t, stack.handler, path, kustomizeBody)
	for index, body := range bodies {
		assertNoLeak(t, body, index, "injected-%03d")
		assert.Contains(t, body, "base-cm", "every response must contain the repository's own content")
	}
	assert.Equal(t, int32(1), stack.git.CloneCommitCallCount.Load(), "concurrent misses must coalesce into one clone")

	// Warm batch: the files cache now serves every request, which is exactly
	// where an aliased filesystem or cached buffer would leak.
	bodies = runConcurrent(t, stack.handler, path, kustomizeBody)
	for index, body := range bodies {
		assertNoLeak(t, body, index, "injected-%03d")
		assert.Contains(t, body, "base-cm")
	}
	assert.Equal(t, int32(1), stack.git.CloneCommitCallCount.Load(), "the warm batch must not clone again")
}

func TestHelmRendersStayIsolatedUnderConcurrency(t *testing.T) {
	t.Parallel()

	stack := buildStack(t)
	const path = "/rest/api/v1/helm/actions/render-chart"

	// Cold batch: chart download and index parse race each other.
	bodies := runConcurrent(t, stack.handler, path, helmBody)
	for index, body := range bodies {
		assertNoLeak(t, body, index, "msg-%03d")
	}
	assert.Equal(t, int32(1), stack.indexMock.GetIndexCallCount.Load(), "concurrent index misses must coalesce")
	assert.Equal(t, int32(1), stack.chartMock.GetChartCallCount.Load(), "concurrent chart misses must coalesce")

	// Warm batch: parsed index lookup and cached chart bytes serve every
	// request; values must still never mix.
	bodies = runConcurrent(t, stack.handler, path, helmBody)
	for index, body := range bodies {
		assertNoLeak(t, body, index, "msg-%03d")
	}
	assert.Equal(t, int32(1), stack.indexMock.GetIndexCallCount.Load())
	assert.Equal(t, int32(1), stack.chartMock.GetChartCallCount.Load())
}

func TestMixedWorkloadStaysIsolated(t *testing.T) {
	t.Parallel()

	stack := buildStack(t)
	const kustomizePath = "/rest/api/v1/kustomize/actions/render-kustomization"
	const helmPath = "/rest/api/v1/helm/actions/render-chart"

	// One pool hammers both endpoints with distinct tokens per request, so a
	// leak between the git files cache and the helm caches would surface here.
	bodies := make([]string, requestCount)
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, requestCount)
	for index := range requestCount {
		wg.Go(func() {
			<-start
			var code int
			var body []byte
			if index%2 == 0 {
				code, body = post(t, stack.handler, kustomizePath, kustomizeBody(index))
			} else {
				code, body = post(t, stack.handler, helmPath, helmBody(index))
			}
			if code != http.StatusOK {
				errs <- fmt.Errorf("request %d: status %d: %s", index, code, body)
				return
			}
			bodies[index] = string(body)
		})
	}
	close(start)

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	<-done
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	for index, body := range bodies {
		if index%2 == 0 {
			assertNoLeak(t, body, index, "injected-%03d")
			for other := 1; other < requestCount; other += 2 {
				assert.NotContains(t, body, fmt.Sprintf("msg-%03d", other))
			}
		} else {
			assertNoLeak(t, body, index, "msg-%03d")
			for other := 0; other < requestCount; other += 2 {
				assert.NotContains(t, body, fmt.Sprintf("injected-%03d", other))
			}
		}
	}
	assert.Equal(t, int32(1), stack.git.CloneCommitCallCount.Load())
	assert.Equal(t, int32(1), stack.chartMock.GetChartCallCount.Load())
}

// TestResponsesAreValidManifestDocuments guards that the isolation assertions
// above run against real rendered content, not error bodies.
func TestResponsesAreValidManifestDocuments(t *testing.T) {
	t.Parallel()

	stack := buildStack(t)

	code, body := post(t, stack.handler, "/rest/api/v1/kustomize/actions/render-kustomization", kustomizeBody(0))
	require.Equal(t, http.StatusOK, code)
	var kustomizeResponse struct {
		Manifests []openapi.Manifest `json:"manifests"`
	}
	require.NoError(t, json.Unmarshal(body, &kustomizeResponse))
	require.NotEmpty(t, kustomizeResponse.Manifests)
	assert.Contains(t, string(body), "base-cm")

	code, body = post(t, stack.handler, "/rest/api/v1/helm/actions/render-chart", helmBody(0))
	require.Equal(t, http.StatusOK, code)
	var helmResponse struct {
		Manifests []openapi.Manifest `json:"manifests"`
	}
	require.NoError(t, json.Unmarshal(body, &helmResponse))
	require.NotEmpty(t, helmResponse.Manifests)
	assert.Contains(t, string(body), "msg-000")
}
