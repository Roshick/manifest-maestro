//nolint:testpackage // asserts the unexported default timeout constants and the Server fields they populate
package web

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestServerUsesDefaultTimeoutConstants(t *testing.T) {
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
