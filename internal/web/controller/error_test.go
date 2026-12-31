//nolint:testpackage // calls the unexported handleErrorWrapped function
package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Roshick/manifest-maestro/internal/config"
	"github.com/Roshick/manifest-maestro/internal/repository/git"
	"github.com/Roshick/manifest-maestro/internal/repository/helmremote"
	"github.com/Roshick/manifest-maestro/internal/repository/remote"
	"github.com/Roshick/manifest-maestro/internal/service/cache"
	"github.com/Roshick/manifest-maestro/internal/service/helm"
	"github.com/Roshick/manifest-maestro/internal/service/kustomize"
	"github.com/Roshick/manifest-maestro/internal/utils"
)

func renderErrorResponse(t *testing.T, err error) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	renderErr := handleErrorWrapped(t.Context(), rec, httptest.NewRequest(http.MethodGet, "/", nil), err)
	require.NoError(t, renderErr)
	resp := rec.Result()
	body := map[string]any{}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	return resp.StatusCode, body
}

func TestHandleErrorWrapped_ReflectedError(t *testing.T) {
	t.Parallel()
	err := &config.RedirectPolicyError{Reason: "refusing redirect from a to b"}
	status, body := renderErrorResponse(t, err)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "Helm repository redirect refused", body["title"])
	require.Equal(t, "refusing redirect from a to b", body["detail"])
}

func TestHandleErrorWrapped_NonReflectedError(t *testing.T) {
	t.Parallel()
	err := helm.NewChartBuildError(errors.New("resolved path /etc/secret is unreadable"))
	status, body := renderErrorResponse(t, err)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "Failed to build Helm chart", body["title"])
	require.NotContains(t, body, "detail", "internal details must not be reflected to the client")
}

func TestHandleErrorWrapped_UpstreamFailure(t *testing.T) {
	t.Parallel()
	err := remote.NewUnavailableError(
		"https://github.com/org/repo.git",
		errors.New("dial tcp: lookup github.com: no such host"),
	)
	status, body := renderErrorResponse(t, err)
	require.Equal(t, http.StatusBadGateway, status)
	require.Equal(t, "Upstream failed to respond", body["title"])
	require.NotContains(t, body, "detail", "internal upstream details must not be reflected to the client")
}

func TestHandleErrorWrapped_GitAuthenticationFailure(t *testing.T) {
	t.Parallel()
	err := git.NewAuthenticationError(
		"https://github.com/org/private.git",
		errors.New("authentication required"),
	)
	status, body := renderErrorResponse(t, err)
	require.Equal(t, http.StatusBadGateway, status,
		"refused credentials are an operator problem, like other upstream failures")
	require.Equal(t, "Git authentication failed", body["title"])
	require.NotContains(t, body, "detail")
}

func TestHandleErrorWrapped_SourcePathInvalid(t *testing.T) {
	t.Parallel()
	err := utils.NewSourcePathInvalidError(
		"git source path cannot contain '..' segments: path traversal is not allowed",
	)
	status, body := renderErrorResponse(t, err)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "Git source path invalid", body["title"])
	require.Equal(t, err.Error(), body["detail"], "the validation message describes client input and may be reflected")
}

func TestHandleErrorWrapped_InvalidHelmIndex(t *testing.T) {
	t.Parallel()
	err := cache.NewInvalidHelmIndexError(
		"https://charts.example.com/stable",
		errors.New("yaml: line 1: could not find expected ':'"),
	)
	status, body := renderErrorResponse(t, err)
	require.Equal(t, http.StatusBadGateway, status)
	require.Equal(t, "Helm repository index invalid", body["title"])
	require.NotContains(t, body, "detail", "upstream content failures must not reflect internal details")
}

func TestHandleErrorWrapped_UnknownError(t *testing.T) {
	t.Parallel()
	status, body := renderErrorResponse(t, errors.New("something went wrong"))
	require.Equal(t, http.StatusInternalServerError, status)
	require.Equal(t, "Internal server error", body["title"])
	require.NotContains(t, body, "detail", "unhandled errors must not reflect their detail")
}

// representativeErrorFor builds one instance of every error type that the
// errorCases table maps, so the mapping can be asserted end to end. It fails
// the test when a new table entry has no representative: adding an error case
// must always come with a rendering test.
func representativeErrorFor(t *testing.T, ec errorCase) error {
	t.Helper()

	switch ec.newTarget().(type) {
	case **config.RedirectPolicyError:
		return &config.RedirectPolicyError{Reason: "refusing redirect from a to b"}
	case **helmremote.RepositoryNotFoundError:
		return helmremote.NewRepositoryNotFoundError("https://charts.example.com/missing")
	case **helmremote.RepositoryChartNotFoundError:
		return helmremote.NewRepositoryChartNotFoundError("https://charts.example.com", "mychart", "1.0.0")
	case **helmremote.MissingProviderError:
		return helmremote.NewMissingProviderError(&url.URL{Host: "charts.example.com", Scheme: "https"})
	case **cache.InvalidHelmRepositoryURLError:
		return cache.NewInvalidHelmRepositoryURLError("not a url")
	case **git.RepositoryURLInvalidError:
		return git.NewRepositoryURLInvalidError(errors.New("malformed url"))
	case **git.RepositoryNotFoundError:
		return git.NewRepositoryNotFoundError("https://github.com/org/missing.git")
	case **git.RepositoryReferenceNotFoundError:
		return git.NewRepositoryReferenceNotFoundError("https://github.com/org/repo.git", "nope")
	case **git.AuthenticationError:
		return git.NewAuthenticationError("https://github.com/org/repo.git", errors.New("403"))
	case **git.ReferenceNotACommitHashError:
		return git.NewReferenceNotACommitHashError("main")
	case **utils.SourcePathInvalidError:
		return utils.NewSourcePathInvalidError("path escapes the repository root")
	case **helm.ChartReferenceInvalidError:
		return helm.NewChartReferenceInvalidError()
	case **cache.InvalidHelmIndexError:
		return cache.NewInvalidHelmIndexError("https://charts.example.com", errors.New("bad yaml"))
	case **remote.UnavailableError:
		return remote.NewUnavailableError("https://charts.example.com", errors.New("dial tcp: refused"))
	case **helm.ChartBuildError:
		return helm.NewChartBuildError(errors.New("resolved path /etc/secret is unreadable"))
	case **helm.ChartRenderError:
		return helm.NewChartRenderError(errors.New("template error"))
	case **kustomize.KustomizationRenderError:
		return kustomize.NewKustomizationRenderError(errors.New("build error"))
	default:
		require.FailNow(t, "no representative error for error case", "%T", ec.newTarget())
		return nil
	}
}

func TestErrorCases_EveryEntryRendersAsMapped(t *testing.T) {
	t.Parallel()

	// Guard against the table being edited without the representatives being
	// updated: the counts must match.
	require.NotEmpty(t, errorCases)

	for _, ec := range errorCases {
		err := representativeErrorFor(t, ec)
		require.Error(t, err)

		status, body := renderErrorResponse(t, err)
		require.Equal(t, ec.statusCode, status, "%T", err)
		require.Equal(t, ec.title, body["title"], "%T", err)
		if ec.reflected {
			require.Equal(t, err.Error(), body["detail"], "%T", err)
		} else {
			require.NotContains(t, body, "detail", "%T", err)
		}
	}
}

func TestHandleErrorWrapped_WrappedMappedErrorStillMatches(t *testing.T) {
	t.Parallel()

	err := fmt.Errorf("fetching chart: %w", helm.NewChartRenderError(errors.New("template error")))
	status, body := renderErrorResponse(t, err)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "Failed to render Helm chart", body["title"])
	require.NotContains(t, body, "detail")
}
