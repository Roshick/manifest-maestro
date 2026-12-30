package clock_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Roshick/manifest-maestro/internal/repository/clock"
)

func TestClock_NowReturnsWallClockTime(t *testing.T) {
	t.Parallel()

	before := time.Now()
	c := clock.New()
	require.NotNil(t, c)
	now := c.Now()
	after := time.Now()

	require.False(t, now.Before(before), "Now must not be earlier than the time before the call")
	require.False(t, now.After(after), "Now must not be later than the time after the call")
}
