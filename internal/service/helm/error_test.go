package helm_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Roshick/manifest-maestro/internal/service/helm"
)

func TestChartBuildError_Unwrap(t *testing.T) {
	t.Parallel()
	cause := errors.New("underlying build failure")
	err := helm.NewChartBuildError(cause)

	require.ErrorContains(t, err, "failed to build Helm chart")
	assert.Contains(t, err.Error(), cause.Error())
	require.ErrorIs(t, err, cause)
	assert.Equal(t, cause, errors.Unwrap(err))
}

func TestChartRenderError_Unwrap(t *testing.T) {
	t.Parallel()
	cause := errors.New("underlying render failure")
	err := helm.NewChartRenderError(cause)

	require.ErrorContains(t, err, "failed to render Helm chart")
	assert.Contains(t, err.Error(), cause.Error())
	require.ErrorIs(t, err, cause)
	assert.Equal(t, cause, errors.Unwrap(err))
}

func TestChartReferenceInvalidError(t *testing.T) {
	t.Parallel()
	err := helm.NewChartReferenceInvalidError()
	assert.NotEmpty(t, err.Error())
}
