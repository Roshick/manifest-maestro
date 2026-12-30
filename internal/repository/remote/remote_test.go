package remote_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"

	"github.com/stretchr/testify/require"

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
