package contract_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/transport"
	gothttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v4/pkg/getter"

	aucache "github.com/Roshick/go-autumn-synchronization/cache"

	"github.com/Roshick/manifest-maestro/internal/config"
	"github.com/Roshick/manifest-maestro/internal/repository/git"
	"github.com/Roshick/manifest-maestro/internal/repository/helmremote"
	"github.com/Roshick/manifest-maestro/internal/service/cache"
	"github.com/Roshick/manifest-maestro/internal/service/helm"
	"github.com/Roshick/manifest-maestro/internal/service/kustomize"
	"github.com/Roshick/manifest-maestro/test/mock/cachemock"
	"github.com/Roshick/manifest-maestro/test/mock/gitmock"
	"github.com/Roshick/manifest-maestro/test/mock/helmremotemock"
)

// helmRepoURL is the repository URL used by the HTTP-repository tests. The
// mocks key their lookups on the parsed URL string, so tests must register
// their fixtures under exactly this string.
const helmRepoURL = "https://charts.example.com/stable"

// TestContract_HelmRepositoryNotFoundReturnsDocumented400 covers the
// repository-not-found error path end-to-end: the index mock misses (like a
// production 404 from the helm remote, which helmremote maps to
// RepositoryNotFoundError) and the controller must render the documented
// 400 - not the 500 an unmapped error type would produce.
func TestContract_HelmRepositoryNotFoundReturnsDocumented400(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	chartRemoteMock := helmremotemock.NewChartMock()
	indexRemoteMock := helmremotemock.NewIndexMock() // no index registered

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
		`{"reference":{"repositoryURL":"` + helmRepoURL + `","chartName":"mychart","chartVersion":"1.0.0"}}`,
	)
	resp := DoRequest(t, h, pathHelmGetChartMetadata, body)
	require.Equal(t, http.StatusBadRequest, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathHelmGetChartMetadata, resp))
	require.Contains(t, string(resp.Body), "Helm repository not found")
	// The error message is reflected to the client for this case.
	require.Contains(t, string(resp.Body), helmRepoURL)
}

// TestContract_HelmChartNotInIndexReturnsDocumented400 covers the
// chart-not-found error path end-to-end: the repository index exists but
// does not list the requested chart, so the cache produces a
// RepositoryChartNotFoundError, which the controller renders as a documented
// 400.
func TestContract_HelmChartNotInIndexReturnsDocumented400(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	chartRemoteMock := helmremotemock.NewChartMock()
	indexRemoteMock := helmremotemock.NewIndexMock()
	// A valid repository index (entries need chart metadata to pass
	// validation) that does not contain "mychart".
	indexRemoteMock.AddIndex(helmRepoURL, []byte(
		"apiVersion: v1\n"+
			"entries:\n"+
			"  otherchart:\n"+
			"    - name: otherchart\n"+
			"      version: 0.1.0\n"+
			"      urls:\n"+
			"        - otherchart-0.1.0.tgz\n",
	))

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
		`{"reference":{"repositoryURL":"` + helmRepoURL + `","chartName":"mychart","chartVersion":"1.0.0"}}`,
	)
	resp := DoRequest(t, h, pathHelmGetChartMetadata, body)
	require.Equal(t, http.StatusBadRequest, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathHelmGetChartMetadata, resp))
	require.Contains(t, string(resp.Body), "Helm repository chart not found")
	require.Contains(t, string(resp.Body), "mychart")
}

// TestContract_InvalidHelmRepositoryURLReturnsDocumented400 covers the URL
// validation path: a repository URL that is neither http(s) nor oci never
// reaches a remote and must be rejected with the documented 400.
func TestContract_InvalidHelmRepositoryURLReturnsDocumented400(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	// The URL is rejected inside the chart cache before any remote call, so
	// the mocks stay untouched - the wiring only needs to exist.
	chartRemoteMock := helmremotemock.NewChartMock()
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
	})

	resp := DoRequest(t, h, pathHelmGetChartMetadata,
		[]byte(`{"reference":{"repositoryURL":"ftp://charts.example.com/stable","chartName":"mychart"}}`))
	require.Equal(t, http.StatusBadRequest, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathHelmGetChartMetadata, resp))
	require.Contains(t, string(resp.Body), "Helm repository URL invalid")
}

// TestContract_InvalidGitRepositoryURLReturnsDocumented400 covers the git
// URL validation path with the REAL git resolver (github.com only): a
// non-GitHub repository URL must be rejected during resolution, before any
// network access, with the documented 400.
func TestContract_InvalidGitRepositoryURLReturnsDocumented400(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	gitClient, err := git.New(func(context.Context) (transport.AuthMethod, error) {
		// The URL is rejected before any network access, so the auth
		// provider is never consulted; the value is irrelevant.
		return &gothttp.BasicAuth{Username: "user", Password: "pass"}, nil
	})
	require.NoError(t, err)
	gitRepoCache := cache.NewGitRepositoryCache(
		gitClient, cachemock.New[string](), cachemock.New[[]byte](), cachemock.New[map[string][]byte](),
	)

	h := NewContractRouter(t, ContractRouterOptions{
		KustomizationProvider: kustomize.NewKustomizationProvider(gitRepoCache),
		KustomizationRenderer: kustomize.NewKustomizationRenderer(),
	})

	resp := DoRequest(t, h, pathKustomizeRender,
		[]byte(`{"reference":{"repositoryURL":"https://gitlab.com/example/repo.git","reference":"main"}}`))
	require.Equal(t, http.StatusBadRequest, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathKustomizeRender, resp))
	require.Contains(t, string(resp.Body), "Git repository URL invalid")
}

// TestContract_HelmRenderFailureReturnsDocumented400 covers the render
// failure path: a chart whose template fails to render produces a
// ChartRenderError, which must surface as the documented 400 - and because
// the error is not reflected, the internal template error must not leak into
// the response body.
func TestContract_HelmRenderFailureReturnsDocumented400(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	const brokenTemplate = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ zzbrokenzz }\n"
	tarball := createChartTarballWithTemplate(
		t, "mychart", "1.0.0", "greeting: hello\n", brokenTemplate,
	)
	chartBaseURL := "oci://example.com/charts"
	chartRemoteMock := helmremotemock.NewChartMock()
	chartRemoteMock.AddChart(chartBaseURL+"/mychart:1.0.0", tarball)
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

	body := []byte(
		`{"reference":{"repositoryURL":"` + chartBaseURL + `","chartName":"mychart","chartVersion":"1.0.0"},"parameters":{"releaseName":"contract"}}`,
	)
	resp := DoRequest(t, h, pathHelmRenderChart, body)
	require.Equal(t, http.StatusBadRequest, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathHelmRenderChart, resp))
	require.Contains(t, string(resp.Body), "Failed to render Helm chart")
	// ChartRenderError is not reflected: the internal error must not leak.
	require.NotContains(t, string(resp.Body), "zzbrokenzz")
}

// TestContract_KustomizeRenderFailureReturnsDocumented400 covers the
// kustomize render failure path: a reference pointing at a directory without
// a kustomization.yaml fails inside krusty and must surface as the documented
// 400 (previously misread as 422 in the spec review).
func TestContract_KustomizeRenderFailureReturnsDocumented400(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	h := NewContractRouter(t, ContractRouterOptions{
		KustomizationProvider: newKustomizeProviders(t),
		KustomizationRenderer: kustomize.NewKustomizationRenderer(),
	})

	// The fixture's "resources" subdirectory has no kustomization.yaml.
	body := []byte(
		`{"reference":{"repositoryURL":"https://github.com/example/repo.git","reference":"main","path":"resources"}}`,
	)
	resp := DoRequest(t, h, pathKustomizeRender, body)
	require.Equal(t, http.StatusBadRequest, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathKustomizeRender, resp))
	require.Contains(t, string(resp.Body), "Failed to render Kustomize kustomization")
}

// TestContract_WrongMethodReturns405 pins the router behavior for requests
// with an unsupported HTTP method on a registered path. The spec does not
// document 405, so response validation cannot be used; the pin asserts both
// the observed status and that the spec still leaves 405 undocumented (update
// this test when the spec changes).
func TestContract_WrongMethodReturns405(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)
	h := NewContractRouter(t, ContractRouterOptions{})

	for _, path := range []string{pathHelmGetChartMetadata, pathHelmRenderChart, pathKustomizeRender} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			route := findRoute(t, spec, path, http.MethodPost)
			_, documented := route.Operation.Responses.Map()["405"]
			require.False(
				t,
				documented,
				"spec now documents 405 on %s; replace this pin with response validation",
				path,
			)

			req := httptest.NewRequest(http.MethodGet, testBaseURL+path, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
		})
	}
}

// stubGetter returns a fixed buffer or error for every fetch, mirroring the
// stub in internal/repository/helmremote/helmremote_test.go.
type stubGetter struct {
	data []byte
	err  error
}

func (g *stubGetter) Get(_ string, _ ...getter.Option) (*bytes.Buffer, error) {
	if g.err != nil {
		return nil, g.err
	}
	return bytes.NewBuffer(g.data), nil
}

// TestContract_RedirectPolicyErrorReturnsDocumented400 drives the REAL
// helmremote through a stub getter that refuses a fetch by the redirect
// policy. The error is classified as neither a 404 nor an upstream failure,
// so it must pass through the cache untouched and be rendered as the
// documented 400 with its reason reflected.
func TestContract_RedirectPolicyErrorReturnsDocumented400(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	realRemote := helmremote.New(config.HelmHostProviders{
		"charts.example.com": {
			getter.Provider{
				Schemes: []string{"https"},
				New: func(_ ...getter.Option) (getter.Getter, error) {
					return &stubGetter{err: &config.RedirectPolicyError{
						Reason: "refused: redirect target crossed the redirect policy",
					}}, nil
				},
			},
		},
	})

	indexCache := cache.NewHelmIndexCache(realRemote, cachemock.New[cache.IndexLookup]())
	chartCache := cache.NewHelmChartCache(
		realRemote,
		indexCache,
		cachemock.New[[]byte](),
		aucache.NewNativeCache[map[string][]byte](),
	)

	h := NewContractRouter(t, ContractRouterOptions{
		HelmChartProvider: helm.NewChartProvider(chartCache, nil),
	})

	body := []byte(
		`{"reference":{"repositoryURL":"` + helmRepoURL + `","chartName":"mychart","chartVersion":"1.0.0"}}`,
	)
	resp := DoRequest(t, h, pathHelmGetChartMetadata, body)
	require.Equal(t, http.StatusBadRequest, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathHelmGetChartMetadata, resp))
	require.Contains(t, string(resp.Body), "Helm repository redirect refused")
	require.Contains(t, string(resp.Body), "redirect policy")
}

// TestContract_HelmChartReferenceInvalidReturnsDocumented400 covers the
// reference guard for a body matching neither oneOf branch. The generated
// oneOf decoder rejects it during body decoding ("Malformed body"), so the
// provider-level ChartReferenceInvalidError is only reachable programmatically
// (covered in chartprovider_test.go); through the API the client sees a
// documented 400 either way.
func TestContract_HelmChartReferenceInvalidReturnsDocumented400(t *testing.T) {
	t.Parallel()

	h := NewContractRouter(t, ContractRouterOptions{})

	resp := DoRequest(t, h, pathHelmGetChartMetadata, []byte(`{"reference":{}}`))
	require.Equal(t, http.StatusBadRequest, resp.Code)
	require.Contains(t, string(resp.Body), "Malformed body")
}

// TestContract_HelmMissingValueFileReturnsDocumented400 covers the value
// merge failure path: a render request referencing a value file that is not
// present in the chart fails inside MergeValues and must surface as the
// documented 400 via ChartRenderError (the internal path must not leak).
func TestContract_HelmMissingValueFileReturnsDocumented400(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	tarball := createChartTarball(t, "mychart", "1.0.0")
	chartBaseURL := "oci://example.com/charts"
	chartRemoteMock := helmremotemock.NewChartMock()
	chartRemoteMock.AddChart(chartBaseURL+"/mychart:1.0.0", tarball)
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

	body := []byte(
		`{"reference":{"repositoryURL":"` + chartBaseURL + `","chartName":"mychart","chartVersion":"1.0.0"},` +
			`"parameters":{"releaseName":"contract","valueFiles":["missing.yaml"]}}`,
	)
	resp := DoRequest(t, h, pathHelmRenderChart, body)
	require.Equal(t, http.StatusBadRequest, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathHelmRenderChart, resp))
	require.Contains(t, string(resp.Body), "Failed to render Helm chart")
	// ChartRenderError is not reflected: the internal file path must not leak.
	require.NotContains(t, string(resp.Body), "missing.yaml")
}

// TestContract_KustomizeManifestInjectionInvalidFileNameReturnsDocumented400
// covers the injection filename guard: empty, dot-only and separator-bearing
// file names are rejected inside the renderer and must surface as the
// documented 400.
func TestContract_KustomizeManifestInjectionInvalidFileNameReturnsDocumented400(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	h := NewContractRouter(t, ContractRouterOptions{
		KustomizationProvider: newKustomizeProviders(t),
		KustomizationRenderer: kustomize.NewKustomizationRenderer(),
	})

	const manifestJSON = `{"content":{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"injected"}}}`
	for _, fileName := range []string{"", ".", "..", "sub/injected.yaml"} {
		t.Run("fileName="+fileName, func(t *testing.T) {
			t.Parallel()
			body := []byte(
				`{"reference":{"repositoryURL":"https://github.com/example/repo.git","reference":"main"},` +
					`"parameters":{"manifestInjections":[` +
					`{"fileName":` + fmt.Sprintf("%q", fileName) + `,"manifests":[` + manifestJSON + `]}]}}`,
			)
			resp := DoRequest(t, h, pathKustomizeRender, body)
			require.Equal(t, http.StatusBadRequest, resp.Code)
			require.NoError(t, ValidateResponse(t, spec, pathKustomizeRender, resp))
			require.Contains(t, string(resp.Body), "Failed to render Kustomize kustomization")
		})
	}
}

// TestContract_GitRepositoryNotFoundReturnsDocumented400 covers the git
// repository-not-found mapping. The cache passes typed repository errors
// through untouched, so a git implementation reporting
// RepositoryNotFoundError (like the real client does for a 404 or auth
// failure from the host) must render as the documented 400.
func TestContract_GitRepositoryNotFoundReturnsDocumented400(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	gitMock := gitmock.NewMock().
		WithToHash(func(_ context.Context, _ string, _ string) (string, error) {
			return "abc123commithashthatisfortycharactersss", nil
		}).
		WithCloneCommit(func(_ context.Context, _ string, _ string) (*gogit.Repository, error) {
			return nil, git.NewRepositoryNotFoundError("https://github.com/example/repo.git")
		})
	gitRepoCache := cache.NewGitRepositoryCache(
		gitMock, cachemock.New[string](), cachemock.New[[]byte](), cachemock.New[map[string][]byte](),
	)

	h := NewContractRouter(t, ContractRouterOptions{
		KustomizationProvider: kustomize.NewKustomizationProvider(gitRepoCache),
		KustomizationRenderer: kustomize.NewKustomizationRenderer(),
	})

	resp := DoRequest(t, h, pathKustomizeRender,
		[]byte(`{"reference":{"repositoryURL":"https://github.com/example/repo.git","reference":"main"}}`))
	require.Equal(t, http.StatusBadRequest, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathKustomizeRender, resp))
	require.Contains(t, string(resp.Body), "Git repository not found")
	// The error message is reflected to the client for this case.
	require.Contains(t, string(resp.Body), "https://github.com/example/repo.git")
}

// TestContract_GitRepositoryReferenceNotFoundReturnsDocumented400 covers the
// git reference-not-found mapping: an unknown reference makes ToHash fail
// with RepositoryReferenceNotFoundError (before any clone), which must render
// as the documented 400.
func TestContract_GitRepositoryReferenceNotFoundReturnsDocumented400(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	gitMock := gitmock.NewMock().
		WithToHash(func(_ context.Context, repositoryURL string, gitReference string) (string, error) {
			return "", git.NewRepositoryReferenceNotFoundError(repositoryURL, gitReference)
		})
	gitRepoCache := cache.NewGitRepositoryCache(
		gitMock, cachemock.New[string](), cachemock.New[[]byte](), cachemock.New[map[string][]byte](),
	)

	h := NewContractRouter(t, ContractRouterOptions{
		KustomizationProvider: kustomize.NewKustomizationProvider(gitRepoCache),
		KustomizationRenderer: kustomize.NewKustomizationRenderer(),
	})

	resp := DoRequest(t, h, pathKustomizeRender,
		[]byte(`{"reference":{"repositoryURL":"https://github.com/example/repo.git","reference":"nope"}}`))
	require.Equal(t, http.StatusBadRequest, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathKustomizeRender, resp))
	require.Contains(t, string(resp.Body), "Git repository reference not found")
	require.Contains(t, string(resp.Body), "nope")
}

// TestContract_MissingHelmProviderReturnsDocumented400 covers the
// unconfigured-host path: a repository URL whose host has no configured
// provider makes helmremote fail with MissingProviderError, which must render
// as the documented 400.
func TestContract_MissingHelmProviderReturnsDocumented400(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	// No host providers configured at all: every host is unknown.
	realRemote := helmremote.New(config.HelmHostProviders{})
	indexCache := cache.NewHelmIndexCache(realRemote, cachemock.New[cache.IndexLookup]())
	chartCache := cache.NewHelmChartCache(
		realRemote,
		indexCache,
		cachemock.New[[]byte](),
		aucache.NewNativeCache[map[string][]byte](),
	)

	h := NewContractRouter(t, ContractRouterOptions{
		HelmChartProvider: helm.NewChartProvider(chartCache, nil),
	})

	resp := DoRequest(t, h, pathHelmGetChartMetadata,
		[]byte(`{"reference":{"repositoryURL":"https://unknown.example.com/stable","chartName":"mychart"}}`))
	require.Equal(t, http.StatusBadRequest, resp.Code)
	require.NoError(t, ValidateResponse(t, spec, pathHelmGetChartMetadata, resp))
	require.Contains(t, string(resp.Body), "Helm repository provider missing")
}

// TestContract_MalformedIndexContentReturns502 covers upstream repositories
// that serve unusable index content (empty or invalid YAML): the content came
// from the remote, not the client, so it surfaces as the documented 502.
func TestContract_MalformedIndexContentReturns502(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	for _, tc := range []struct {
		name string
		data string
	}{
		{"empty", ""},
		{"invalid yaml", "{{{"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			realRemote := helmremote.New(config.HelmHostProviders{
				"charts.example.com": {
					getter.Provider{
						Schemes: []string{"https"},
						New: func(_ ...getter.Option) (getter.Getter, error) {
							return &stubGetter{data: []byte(tc.data)}, nil
						},
					},
				},
			})

			indexCache := cache.NewHelmIndexCache(realRemote, cachemock.New[cache.IndexLookup]())
			chartCache := cache.NewHelmChartCache(
				realRemote,
				indexCache,
				cachemock.New[[]byte](),
				aucache.NewNativeCache[map[string][]byte](),
			)

			h := NewContractRouter(t, ContractRouterOptions{
				HelmChartProvider: helm.NewChartProvider(chartCache, nil),
			})

			body := []byte(
				`{"reference":{"repositoryURL":"` + helmRepoURL + `","chartName":"mychart","chartVersion":"1.0.0"}}`,
			)
			resp := DoRequest(t, h, pathHelmGetChartMetadata, body)
			require.Equal(t, http.StatusBadGateway, resp.Code)
			require.NoError(t, ValidateResponse(t, spec, pathHelmGetChartMetadata, resp))
			require.Contains(t, string(resp.Body), "Helm repository index invalid")
		})
	}
}

// TestContract_GitSourcePathTraversalReturnsDocumented400 covers git source
// path validation failures (absolute paths and '..' segments) for both the
// kustomize and the helm chart provider: the rejected input is client input,
// so it surfaces as the documented 400 with the validation message as detail.
func TestContract_GitSourcePathTraversalReturnsDocumented400(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	kustomizeRouter := NewContractRouter(t, ContractRouterOptions{
		KustomizationProvider: newKustomizeProviders(t),
		KustomizationRenderer: kustomize.NewKustomizationRenderer(),
	})

	// Path validation runs before the git repository cache is touched, so a
	// chart provider without a git cache still exercises this path.
	helmRouter := NewContractRouter(t, ContractRouterOptions{
		HelmChartProvider: helm.NewChartProvider(cache.NewHelmChartCache(
			helmremote.New(config.HelmHostProviders{}),
			cache.NewHelmIndexCache(helmremote.New(config.HelmHostProviders{}), cachemock.New[cache.IndexLookup]()),
			cachemock.New[[]byte](),
			aucache.NewNativeCache[map[string][]byte](),
		), nil),
	})

	for _, path := range []string{"../outside", "/etc"} {
		t.Run("kustomize/"+path, func(t *testing.T) {
			t.Parallel()
			body := []byte(
				`{"reference":{"repositoryURL":"https://github.com/example/repo.git","reference":"main","path":"` + path + `"}}`,
			)
			resp := DoRequest(t, kustomizeRouter, pathKustomizeRender, body)
			require.Equal(t, http.StatusBadRequest, resp.Code)
			require.NoError(t, ValidateResponse(t, spec, pathKustomizeRender, resp))
			require.Contains(t, string(resp.Body), "Git source path invalid")
		})
		t.Run("helm/"+path, func(t *testing.T) {
			t.Parallel()
			body := []byte(
				`{"reference":{"repositoryURL":"https://github.com/example/repo.git","reference":"main","path":"` + path + `"}}`,
			)
			resp := DoRequest(t, helmRouter, pathHelmGetChartMetadata, body)
			require.Equal(t, http.StatusBadRequest, resp.Code)
			require.NoError(t, ValidateResponse(t, spec, pathHelmGetChartMetadata, resp))
			require.Contains(t, string(resp.Body), "Git source path invalid")
		})
	}
}
