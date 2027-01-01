package config_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Roshick/manifest-maestro/internal/config"
)

func encodePrivateKeyPEM(key *rsa.PrivateKey) string {
	return string(pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	}))
}

// The application must refuse to start without GitHub credentials.
//
//nolint:paralleltest // t.Setenv forbids t.Parallel, so these env-mutating subtests must stay sequential.
func TestObtainValuesFromEnv_RequiresGitHubAppConfig(t *testing.T) {
	t.Setenv("AUTH_BASIC_USERNAME", "user")
	t.Setenv("AUTH_BASIC_PASSWORD", "secret")

	t.Run("missing GitHub config", func(t *testing.T) {
		cfg := config.NewApplicationConfig()
		err := cfg.ObtainValuesFromEnv()
		require.Error(t, err)
		require.Contains(t, err.Error(), "GITHUB_APP_ID")
	})

	t.Run("complete GitHub config", func(t *testing.T) {
		setValidGitHubConfig(t)

		cfg := config.NewApplicationConfig()
		require.NoError(t, cfg.ObtainValuesFromEnv())
	})
}

func TestObtainValuesFromEnv_TracesExporterValidation(t *testing.T) {
	t.Run("invalid value is rejected", func(t *testing.T) {
		setValidGitHubConfig(t)
		t.Setenv("OTEL_TRACES_EXPORTER", "kafka")

		cfg := config.NewApplicationConfig()
		err := cfg.ObtainValuesFromEnv()
		require.Error(t, err)
		require.Contains(t, err.Error(), "OTEL_TRACES_EXPORTER")
	})

	t.Run("none is accepted", func(t *testing.T) {
		setValidGitHubConfig(t)
		t.Setenv("OTEL_TRACES_EXPORTER", "none")

		cfg := config.NewApplicationConfig()
		require.NoError(t, cfg.ObtainValuesFromEnv())
	})
}

//
//nolint:paralleltest // subtests use t.Setenv, which forbids t.Parallel
func TestObtainValuesFromEnv_EnableProfiler(t *testing.T) {
	setValidGitHubConfig(t)

	t.Run("disabled by default", func(t *testing.T) {
		cfg := config.NewApplicationConfig()
		require.NoError(t, cfg.ObtainValuesFromEnv())
		require.False(t, cfg.EnableProfiler)
	})

	t.Run("enabled via env", func(t *testing.T) {
		t.Setenv("ENABLE_PROFILER", "true")

		cfg := config.NewApplicationConfig()
		require.NoError(t, cfg.ObtainValuesFromEnv())
		require.True(t, cfg.EnableProfiler)
	})
}

//
//nolint:paralleltest // subtests use t.Setenv, which forbids t.Parallel
func TestObtainValuesFromEnv_GitReferenceCacheTTL(t *testing.T) {
	setValidGitHubConfig(t)

	t.Run("defaults to 30s", func(t *testing.T) {
		cfg := config.NewApplicationConfig()
		require.NoError(t, cfg.ObtainValuesFromEnv())
		require.Equal(t, 30*time.Second, cfg.GitReferenceCacheTTL)
	})

	t.Run("parsed from env", func(t *testing.T) {
		t.Setenv("GIT_REFERENCE_CACHE_TTL", "2m")

		cfg := config.NewApplicationConfig()
		require.NoError(t, cfg.ObtainValuesFromEnv())
		require.Equal(t, 2*time.Minute, cfg.GitReferenceCacheTTL)
	})

	t.Run("non-positive value is rejected", func(t *testing.T) {
		t.Setenv("GIT_REFERENCE_CACHE_TTL", "0s")

		cfg := config.NewApplicationConfig()
		err := cfg.ObtainValuesFromEnv()
		require.Error(t, err)
		require.Contains(t, err.Error(), "GIT_REFERENCE_CACHE_TTL")
	})
}

func setValidGitHubConfig(t *testing.T) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	t.Setenv("GITHUB_APP_ID", "123")
	t.Setenv("GITHUB_APP_INSTALLATION_ID", "456")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", encodePrivateKeyPEM(key))
}
