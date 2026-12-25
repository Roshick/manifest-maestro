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
	"github.com/Roshick/manifest-maestro/internal/repository/remote"
	"github.com/Roshick/manifest-maestro/internal/service/helm"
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

func TestHandleErrorWrapped_UnknownError(t *testing.T) {
	t.Parallel()
	status, body := renderErrorResponse(t, errors.New("something went wrong"))
	require.Equal(t, http.StatusInternalServerError, status)
	require.Equal(t, "Internal server error", body["title"])
	require.NotContains(t, body, "detail", "unhandled errors must not reflect their detail")
}
