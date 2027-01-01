//nolint:testpackage // asserts the unexported default timeout constants and the Server fields they populate
package web

import (
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDefaultTimeoutConstants(t *testing.T) {
	t.Parallel()

	require.Equal(t, 10*time.Second, defaultReadTimeout)
	require.Equal(t, 120*time.Second, defaultWriteTimeout)
	require.Equal(t, 120*time.Second, defaultIdleTimeout)
	require.Equal(t, 30*time.Second, defaultShutdownGracePeriod)

	server, err := NewServer(context.Background(), "127.0.0.1", 0, "test", 1)
	require.NoError(t, err)

	require.Equal(t, defaultReadTimeout, server.readTimeout)
	require.Equal(t, defaultWriteTimeout, server.writeTimeout)
	require.Equal(t, defaultIdleTimeout, server.idleTimeout)
	require.Equal(t, defaultShutdownGracePeriod, server.shutdownGracePeriod)
}

func TestServer_CompressesJSONResponses(t *testing.T) {
	t.Parallel()

	body := []byte(`{"manifests":["apiVersion: v1","kind: ConfigMap"]}`)

	// Each subtest gets its own server so the throttle ceiling of the shared
	// server (1 in-flight request) cannot be hit by parallel subtests.
	newServer := func(t *testing.T) *Server {
		t.Helper()
		server, err := NewServer(context.Background(), "127.0.0.1", 0, "test", 1)
		require.NoError(t, err)
		server.Router.Get("/payload", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
		})
		return server
	}

	t.Run("gzip when the client advertises Accept-Encoding", func(t *testing.T) {
		t.Parallel()

		request := httptest.NewRequest(http.MethodGet, "/payload", nil)
		request.Header.Set("Accept-Encoding", "gzip")
		recorder := httptest.NewRecorder()

		newServer(t).Router.ServeHTTP(recorder, request)

		require.Equal(t, http.StatusOK, recorder.Code)
		require.Equal(t, "gzip", recorder.Result().Header.Get("Content-Encoding"))

		reader, err := gzip.NewReader(recorder.Body)
		require.NoError(t, err)
		decompressed, err := io.ReadAll(reader)
		require.NoError(t, err)
		require.Equal(t, body, decompressed)
	})

	t.Run("uncompressed without Accept-Encoding", func(t *testing.T) {
		t.Parallel()

		recorder := httptest.NewRecorder()

		newServer(t).Router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/payload", nil))

		require.Equal(t, http.StatusOK, recorder.Code)
		require.Empty(t, recorder.Result().Header.Get("Content-Encoding"))
		require.Equal(t, body, recorder.Body.Bytes())
	})
}
