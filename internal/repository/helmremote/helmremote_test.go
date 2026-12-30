package helmremote_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"helm.sh/helm/v4/pkg/getter"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote/errcode"

	"github.com/Roshick/manifest-maestro/internal/config"
	"github.com/Roshick/manifest-maestro/internal/repository/helmremote"
	"github.com/Roshick/manifest-maestro/internal/repository/remote"
)

// stubGetter returns a fixed buffer or error for every fetch.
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

func newRemote(getterImpl getter.Getter) *helmremote.HelmRemote {
	providers := config.HelmHostProviders{
		"charts.example.com": {
			getter.Provider{
				Schemes: []string{"https"},
				New:     func(_ ...getter.Option) (getter.Getter, error) { return getterImpl, nil },
			},
		},
	}
	return helmremote.New(providers)
}

func repositoryURL(t *testing.T) *url.URL {
	t.Helper()
	u, err := url.Parse("https://charts.example.com/stable")
	require.NoError(t, err)
	return u
}

func TestGetIndex_UpstreamFailures(t *testing.T) {
	t.Parallel()

	t.Run("server error becomes RemoteUnavailable", func(t *testing.T) {
		t.Parallel()
		r := newRemote(&stubGetter{err: &config.RemoteStatusError{
			StatusCode: http.StatusServiceUnavailable,
			Status:     "503 Service Unavailable",
			URL:        "https://charts.example.com/stable/index.yaml",
		}})
		_, err := r.GetIndex(context.Background(), repositoryURL(t))
		require.ErrorAs(t, err, new(*remote.UnavailableError))
	})

	t.Run("net errors become RemoteUnavailable", func(t *testing.T) {
		t.Parallel()
		netErr := &net.OpError{Op: "dial", Err: errors.New("connection refused")}
		r := newRemote(&stubGetter{err: fmt.Errorf("failed to fetch: %w", netErr)})
		_, err := r.GetIndex(context.Background(), repositoryURL(t))
		require.ErrorAs(t, err, new(*remote.UnavailableError))
	})

	t.Run("unclassified errors pass through", func(t *testing.T) {
		t.Parallel()
		r := newRemote(&stubGetter{err: errors.New("something odd")})
		_, err := r.GetIndex(context.Background(), repositoryURL(t))
		require.EqualError(t, err, "something odd")
	})

	t.Run("404 stays a repository-not-found error", func(t *testing.T) {
		t.Parallel()
		r := newRemote(&stubGetter{err: &config.RemoteStatusError{
			StatusCode: http.StatusNotFound,
			Status:     "404 Not Found",
			URL:        "https://charts.example.com/stable/index.yaml",
		}})
		_, err := r.GetIndex(context.Background(), repositoryURL(t))
		require.ErrorAs(t, err, new(*helmremote.RepositoryNotFoundError))
	})

	t.Run("successful fetch returns the index", func(t *testing.T) {
		t.Parallel()
		r := newRemote(&stubGetter{data: []byte("index-data")})
		data, err := r.GetIndex(context.Background(), repositoryURL(t))
		require.NoError(t, err)
		require.Equal(t, "index-data", string(data))
	})
}

func newOCIRemote(getterImpl getter.Getter) *helmremote.HelmRemote {
	providers := config.HelmHostProviders{
		"charts.example.com": {
			getter.Provider{
				Schemes: []string{"oci"},
				New:     func(_ ...getter.Option) (getter.Getter, error) { return getterImpl, nil },
			},
		},
	}
	return helmremote.New(providers)
}

func ociChartURL(t *testing.T) *url.URL {
	t.Helper()
	u, err := url.Parse("oci://charts.example.com/charts/mychart")
	require.NoError(t, err)
	return u
}

func TestGetChart_ErrorClassification(t *testing.T) {
	t.Parallel()

	t.Run("transport errors inside a CopyError become RemoteUnavailable", func(t *testing.T) {
		t.Parallel()
		// oras wraps transport failures (timeouts, connection resets, ...) in
		// *oras.CopyError; they must not be misclassified as chart-not-found.
		r := newOCIRemote(&stubGetter{err: &oras.CopyError{
			Op:     "fetch",
			Origin: oras.CopyErrorOriginSource,
			Err:    context.DeadlineExceeded,
		}})
		_, err := r.GetChart(context.Background(), ociChartURL(t))
		require.ErrorAs(t, err, new(*remote.UnavailableError))
	})

	t.Run("registry 5xx becomes RemoteUnavailable", func(t *testing.T) {
		t.Parallel()
		r := newOCIRemote(&stubGetter{err: &errcode.ErrorResponse{
			StatusCode: http.StatusServiceUnavailable,
		}})
		_, err := r.GetChart(context.Background(), ociChartURL(t))
		require.ErrorAs(t, err, new(*remote.UnavailableError))
	})

	t.Run("registry auth refusals become RemoteUnavailable", func(t *testing.T) {
		t.Parallel()
		for _, statusCode := range []int{http.StatusUnauthorized, http.StatusForbidden} {
			r := newOCIRemote(&stubGetter{err: &errcode.ErrorResponse{
				StatusCode: statusCode,
				Errors: errcode.Errors{
					{Code: errcode.ErrorCodeUnauthorized, Message: "authentication required"},
				},
			}})
			_, err := r.GetChart(context.Background(), ociChartURL(t))
			require.ErrorAs(t, err, new(*remote.UnavailableError), "status %d", statusCode)
		}
	})

	t.Run("registry 404 becomes chart-not-found", func(t *testing.T) {
		t.Parallel()
		r := newOCIRemote(&stubGetter{err: &errcode.ErrorResponse{
			StatusCode: http.StatusNotFound,
			Errors: errcode.Errors{
				{Code: errcode.ErrorCodeManifestUnknown, Message: "manifest unknown"},
			},
		}})
		_, err := r.GetChart(context.Background(), ociChartURL(t))
		require.ErrorAs(t, err, new(*helmremote.RepositoryChartNotFoundError))
	})

	t.Run("invalid references become chart-not-found", func(t *testing.T) {
		t.Parallel()
		r := newOCIRemote(&stubGetter{err: fmt.Errorf("parse: %w", errdef.ErrInvalidReference)})
		_, err := r.GetChart(context.Background(), ociChartURL(t))
		require.ErrorAs(t, err, new(*helmremote.RepositoryChartNotFoundError))
	})

	t.Run("unclassified errors pass through", func(t *testing.T) {
		t.Parallel()
		r := newOCIRemote(&stubGetter{err: errors.New("something odd")})
		_, err := r.GetChart(context.Background(), ociChartURL(t))
		require.EqualError(t, err, "something odd")
	})
}

// ctxStubGetter records whether the caller context reached the getter and
// fails fast when it is already cancelled, standing in for the
// context-aware HTTP getter.
type ctxStubGetter struct {
	data []byte

	receivedCtx context.Context
}

func (g *ctxStubGetter) Get(_ string, _ ...getter.Option) (*bytes.Buffer, error) {
	return bytes.NewBuffer(g.data), nil
}

func (g *ctxStubGetter) GetWithContext(ctx context.Context, _ string, _ ...getter.Option) (*bytes.Buffer, error) {
	g.receivedCtx = ctx
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return g.Get("")
}

func TestGetChart_PassesCallerContextToContextAwareGetter(t *testing.T) {
	t.Parallel()
	stub := &ctxStubGetter{data: []byte("chart-data")}

	type ctxKey struct{}
	ctx := context.WithValue(t.Context(), ctxKey{}, "request-42")

	r := newOCIRemote(stub)
	data, err := r.GetChart(ctx, ociChartURL(t))
	require.NoError(t, err)
	require.Equal(t, "chart-data", string(data))
	// The value check is the real assertion: the span wrapping around the
	// caller context makes identity comparison unreliable.
	require.Equal(t, "request-42", stub.receivedCtx.Value(ctxKey{}), "the caller context must reach the getter")
}

func TestGetChart_CancelledContextAbortsContextAwareGetter(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	r := newOCIRemote(&ctxStubGetter{data: []byte("chart-data")})
	_, err := r.GetChart(ctx, ociChartURL(t))
	require.ErrorIs(t, err, context.Canceled)
}

func TestGetIndex_PlainGetterStillWorks(t *testing.T) {
	t.Parallel()
	// Getters without a context-aware variant (e.g. helm's OCI getter) fall
	// back to Get, so plain getters keep working.
	r := newRemote(&stubGetter{data: []byte("index-data")})
	data, err := r.GetIndex(context.Background(), repositoryURL(t))
	require.NoError(t, err)
	require.Equal(t, "index-data", string(data))
}

//nolint:paralleltest // swaps the global tracer provider, which other tests may read concurrently
func TestGetIndex_RecordsSpan(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	previousProvider := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(previousProvider) })

	r := newRemote(&stubGetter{data: []byte("index-data")})
	_, err := r.GetIndex(context.Background(), repositoryURL(t))
	require.NoError(t, err)

	spans := recorder.Ended()
	require.Len(t, spans, 1)
	span := spans[0]
	require.Equal(t, "helmremote.get-index", span.Name())
	// Successful spans keep the default (Unset) status; only RecordSpanError
	// marks failures with an error status.
	require.Equal(t, codes.Unset, span.Status().Code)
	require.Contains(t, span.Attributes(), attribute.String("helm.repository_url", "https://charts.example.com/stable"))
}
