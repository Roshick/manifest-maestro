//nolint:testpackage // calls the unexported handleErrorWrapped function
package controller

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Roshick/manifest-maestro/internal/config"
	"github.com/Roshick/manifest-maestro/internal/repository/git"
	"github.com/Roshick/manifest-maestro/internal/repository/remote"
	"github.com/Roshick/manifest-maestro/internal/service/cache"
	"github.com/Roshick/manifest-maestro/internal/service/helm"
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
