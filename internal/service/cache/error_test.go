package cache_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Roshick/manifest-maestro/internal/service/cache"
)

func TestInvalidHelmRepositoryURLError(t *testing.T) {
	t.Parallel()

	err := cache.NewInvalidHelmRepositoryURLError("not a url")
	require.Equal(t, "Helm repository URL 'not a url' is invalid", err.Error())
	require.NoError(t, errors.Unwrap(err))

	cause := errors.New("missing protocol scheme")
	withCause := cache.NewInvalidHelmRepositoryURLErrorWithCause("charts.example", cause)
	require.Equal(
		t,
		"Helm repository URL 'charts.example' is invalid: missing protocol scheme",
		withCause.Error(),
	)
	require.ErrorIs(t, withCause, cause)
}

func TestInvalidHelmIndexError_WrapsParseFailure(t *testing.T) {
	t.Parallel()

	cause := errors.New("yaml: line 3: could not find expected ':'")
	err := cache.NewInvalidHelmIndexError("https://charts.example.com", cause)

	require.Equal(
		t,
		"helm repository index of 'https://charts.example.com' is invalid: yaml: line 3: could not find expected ':'",
		err.Error(),
	)
	require.ErrorIs(t, err, cause)
}
