package controller_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/Roshick/manifest-maestro/internal/web/controller"
)

func TestHealthController_ReportsOK(t *testing.T) {
	t.Parallel()

	r := chi.NewRouter()
	controller.NewHealthController().WireUp(t.Context(), r)

	for _, path := range []string{"/health/readiness", "/health/liveness"} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, path)

		body := map[string]string{}
		require.NoError(t, json.NewDecoder(rec.Body).Decode(&body), path)
		require.Equal(t, "OK", body["Status"], path)
	}
}

func TestMetricsController_ServesPrometheusEndpoint(t *testing.T) {
	t.Parallel()

	r := chi.NewRouter()
	controller.NewMetricsController().WireUp(t.Context(), r)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "go_")
}
