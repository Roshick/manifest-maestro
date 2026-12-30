package remote_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/Roshick/manifest-maestro/internal/repository/remote"
)

func TestIsUpstreamFailure(t *testing.T) {
	t.Parallel()

	t.Run("classifies deadline exceeded", func(t *testing.T) {
		t.Parallel()
		require.True(t, remote.IsUpstreamFailure(
			fmt.Errorf("fetch: %w", context.DeadlineExceeded),
		))
	})

	t.Run("classifies net errors", func(t *testing.T) {
		t.Parallel()
		netErr := &net.OpError{Op: "dial", Err: errors.New("connection refused")}
		require.True(t, remote.IsUpstreamFailure(netErr))
		require.True(t, remote.IsUpstreamFailure(&net.DNSError{Err: "no such host", Name: "example.com"}))
	})

	t.Run("does not classify application errors", func(t *testing.T) {
		t.Parallel()
		require.False(t, remote.IsUpstreamFailure(errors.New("chart not found")))
		require.False(t, remote.IsUpstreamFailure(errors.New("404 Not Found")))
	})
}

func TestUnavailableErrorMessage(t *testing.T) {
	t.Parallel()
	reason := errors.New("read tcp: i/o timeout")
	err := remote.NewUnavailableError("oci://example.com/charts", reason)
	require.Equal(t,
		"upstream oci://example.com/charts failed to respond: read tcp: i/o timeout",
		err.Error(),
	)
	require.ErrorIs(t, err, reason, "the underlying transport failure must stay reachable via Unwrap")
}

func TestRecordSpanError_MarksFailedSpan(t *testing.T) {
	t.Parallel()

	recorder := tracetest.NewSpanRecorder()
	tracerProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	_, span := tracerProvider.Tracer("test").Start(context.Background(), "test-op")

	err := errors.New("dial tcp: connection refused")
	remote.RecordSpanError(span, &err)
	span.End()

	spans := recorder.Ended()
	require.Len(t, spans, 1)
	require.Len(t, spans[0].Events(), 1, "the error must be recorded as a span event")
	require.Equal(t, codes.Error, spans[0].Status().Code)
	require.Equal(t, "dial tcp: connection refused", spans[0].Status().Description)
}

func TestRecordSpanError_NilErrorLeavesSpanUnset(t *testing.T) {
	t.Parallel()

	recorder := tracetest.NewSpanRecorder()
	tracerProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	_, span := tracerProvider.Tracer("test").Start(context.Background(), "test-op")

	var err error
	remote.RecordSpanError(span, &err)
	span.End()

	spans := recorder.Ended()
	require.Len(t, spans, 1)
	require.Empty(t, spans[0].Events())
	require.Equal(t, codes.Unset, spans[0].Status().Code)
}
