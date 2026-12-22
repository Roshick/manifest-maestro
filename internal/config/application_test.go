package config_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"testing"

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
func TestObtainValuesFromEnv_RequiresGitHubAppConfig(t *testing.T) {
	t.Setenv("AUTH_BASIC_USERNAME", "user")
	t.Setenv("AUTH_BASIC_PASSWORD", "secret")

	//nolint:paralleltest // t.Setenv forbids t.Parallel, so these env-mutating subtests must stay sequential.
	t.Run("missing GitHub config", func(t *testing.T) {
		cfg := config.NewApplicationConfig()
		err := cfg.ObtainValuesFromEnv()
		require.Error(t, err)
		require.Contains(t, err.Error(), "GITHUB_APP_ID")
	})

	t.Run("complete GitHub config", func(t *testing.T) {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		require.NoError(t, err)
		t.Setenv("GITHUB_APP_ID", "123")
		t.Setenv("GITHUB_APP_INSTALLATION_ID", "456")
		t.Setenv("GITHUB_APP_PRIVATE_KEY", encodePrivateKeyPEM(key))

		cfg := config.NewApplicationConfig()
		require.NoError(t, cfg.ObtainValuesFromEnv())
	})
}
