//nolint:testpackage // exercises the unexported newRedirectSafeHTTPGetter constructor, maxResponseSize field and defaultMaxResponseSize constant
package config

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v4/pkg/getter"
)

func TestRedirectSafeHTTPGetter_Get(t *testing.T) {
	t.Parallel()
	t.Run("fetches content directly and sends configured credentials", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			username, password, ok := r.BasicAuth()
			assert.True(t, ok)
			assert.Equal(t, "user", username)
			assert.Equal(t, "secret", password)
			_, _ = fmt.Fprint(w, "chart-bytes")
		}))
		t.Cleanup(srv.Close)

		g := newRedirectSafeHTTPGetter("user", "secret")
		buf, err := g.Get(srv.URL + "/index.yaml")
		require.NoError(t, err)
		require.Equal(t, "chart-bytes", buf.String())
	})

	t.Run("follows same-host redirects", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/start" {
				http.Redirect(w, r, "/final", http.StatusFound)
				return
			}
			_, _ = fmt.Fprint(w, "final-bytes")
		}))
		t.Cleanup(srv.Close)

		g := newRedirectSafeHTTPGetter("", "")
		buf, err := g.Get(srv.URL + "/start")
		require.NoError(t, err)
		require.Equal(t, "final-bytes", buf.String())
	})

	t.Run("refuses cross-host redirects", func(t *testing.T) {
		t.Parallel()
		var evasiveRequests atomic.Int32
		evasive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			evasiveRequests.Add(1)
			_, _ = fmt.Fprint(w, "internal-secret")
		}))
		t.Cleanup(evasive.Close)

		// the allow-listed host tries to bounce the request to the evasive host
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, evasive.URL+"/metadata", http.StatusFound)
		}))
		t.Cleanup(srv.Close)

		g := newRedirectSafeHTTPGetter("", "")
		_, err := g.Get(srv.URL + "/index.yaml")
		require.ErrorContains(t, err, "redirects to other hosts are not allowed")
		require.Zero(t, evasiveRequests.Load())
	})

	t.Run("keeps the error contract helmremote string-matches on", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		}))
		t.Cleanup(srv.Close)

		g := newRedirectSafeHTTPGetter("", "")
		_, err := g.Get(srv.URL + "/missing.yaml")
		require.Error(t, err)
		// helmremote classifies getter errors, so the message shape must not change.
		require.True(t, strings.HasPrefix(err.Error(), "failed to fetch "+srv.URL+"/missing.yaml :"))
		require.True(t, strings.HasSuffix(err.Error(), "404 Not Found"))
	})

	t.Run("carries the status code as a typed error", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		t.Cleanup(srv.Close)

		g := newRedirectSafeHTTPGetter("", "")
		_, err := g.Get(srv.URL + "/index.yaml")
		var statusErr *RemoteStatusError
		require.ErrorAs(t, err, &statusErr)
		require.Equal(t, http.StatusServiceUnavailable, statusErr.StatusCode)
		require.Equal(t, srv.URL+"/index.yaml", statusErr.URL)
	})

	t.Run("gives up after too many redirects", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/loop", http.StatusFound)
		}))
		t.Cleanup(srv.Close)

		g := newRedirectSafeHTTPGetter("", "")
		_, err := g.Get(srv.URL + "/start")
		require.ErrorContains(t, err, "too many redirects")
	})

	t.Run("rejects response bodies larger than the configured limit", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(strings.Repeat("x", 4096)))
		}))
		t.Cleanup(srv.Close)

		g := newRedirectSafeHTTPGetter("", "")
		g.maxResponseSize = 1024

		_, err := g.Get(srv.URL + "/big.yaml")
		require.ErrorContains(t, err, "response body too large")

		// The default limit is much smaller than helm's 1 GiB getter default
		// (decompression-bomb protection).
		require.Equal(t, defaultMaxResponseSize, newRedirectSafeHTTPGetter("", "").maxResponseSize)
		require.Less(t, defaultMaxResponseSize, int64(getter.DefaultMaxHTTPResponseSize))
	})
}

func TestRedirectSafeHTTPGetter_GetWithContext_AbortsOnCancellation(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-release // hold the response until the test is done with it
		_, _ = w.Write([]byte("chart-bytes"))
	}))
	// LIFO: unblock the handler first, then close the server.
	defer close(release)
	defer srv.Close()

	g := newRedirectSafeHTTPGetter("", "")

	ctx, cancel := context.WithCancel(context.Background())
	fetchDone := make(chan error, 1)
	go func() {
		_, err := g.GetWithContext(ctx, srv.URL)
		fetchDone <- err
	}()

	cancel()
	select {
	case err := <-fetchDone:
		require.ErrorIs(t, err, context.Canceled, "a cancelled context must abort the in-flight fetch")
	case <-time.After(5 * time.Second):
		t.Fatal("GetWithContext did not return after context cancellation")
	}
}
