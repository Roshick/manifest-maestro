package helmremote_test

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Roshick/manifest-maestro/internal/repository/helmremote"
)

func TestRepositoryNotFoundError_Error(t *testing.T) {
	t.Parallel()

	require.Equal(t,
		"helm repository 'https://charts.example.com/stable' does not exist",
		helmremote.NewRepositoryNotFoundError("https://charts.example.com/stable").Error(),
	)
	require.Equal(t,
		"helm repository 'https://charts.example.com/stable' does not exist",
		helmremote.NewRepositoryNotFoundError2(&url.URL{
			Scheme: "https",
			Host:   "charts.example.com",
			Path:   "/stable",
		}).Error(),
	)
}

func TestRepositoryChartNotFoundError_Error(t *testing.T) {
	t.Parallel()

	require.Equal(t,
		"helm chart 'repo/chart:1.0.0' does not exist",
		helmremote.NewRepositoryChartNotFoundError("repo", "chart", "1.0.0").Error(),
	)
	require.Equal(t,
		"helm chart 'https://charts.example.com/stable/chart-1.0.0.tgz' does not exist",
		helmremote.NewRepositoryChartNotFoundError2(&url.URL{
			Scheme: "https",
			Host:   "charts.example.com",
			Path:   "/stable/chart-1.0.0.tgz",
		}).Error(),
	)
}

func TestMissingProviderError_Error(t *testing.T) {
	t.Parallel()

	err := helmremote.NewMissingProviderError(&url.URL{Scheme: "oci", Host: "ghcr.io"})
	require.Equal(t, "missing provider for 'ghcr.io' with scheme 'oci'", err.Error())
}

func TestHelmRemote_WriteIsNoOp(t *testing.T) {
	t.Parallel()

	written, err := (&helmremote.HelmRemote{}).Write([]byte("payload"))
	require.NoError(t, err)
	require.Zero(t, written)
}
