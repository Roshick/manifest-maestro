package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseSynchronizationMethod(t *testing.T) {
	t.Parallel()

	method, err := parseSynchronizationMethod("REDIS")
	require.NoError(t, err)
	require.Equal(t, SynchronizationMethodRedis, method)

	method, err = parseSynchronizationMethod("MEMORY")
	require.NoError(t, err)
	require.Equal(t, SynchronizationMethodMemory, method)

	_, err = parseSynchronizationMethod("ETCD")
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid synchronization method")
}

func TestExtractCredentials(t *testing.T) {
	username, password := extractCredentials(nil)
	require.Empty(t, username)
	require.Empty(t, password)

	t.Setenv("TEST_GH_USER", "env-user")
	t.Setenv("TEST_GH_PASS", "env-pass")

	literal := "literal"
	literalPass := "literal-pass"

	// Environment variables are picked up.
	username, password = extractCredentials(&basicAuthRaw{
		UsernameEnvVar: new("TEST_GH_USER"),
		PasswordEnvVar: new("TEST_GH_PASS"),
	})
	require.Equal(t, "env-user", username)
	require.Equal(t, "env-pass", password)

	// A literal username wins over the environment variable.
	username, _ = extractCredentials(&basicAuthRaw{
		UsernameEnvVar: new("TEST_GH_USER"),
		Username:       &literal,
	})
	require.Equal(t, "literal", username)

	// For the password the precedence is the other way around: the literal
	// value is the fallback, the environment variable wins.
	_, password = extractCredentials(&basicAuthRaw{
		PasswordEnvVar: new("TEST_GH_PASS"),
		Password:       &literalPass,
	})
	require.Equal(t, "env-pass", password)

	// An env var that is not set contributes nothing.
	username, password = extractCredentials(&basicAuthRaw{
		UsernameEnvVar: new("TEST_GH_USER_MISSING"),
		PasswordEnvVar: new("TEST_GH_PASS_MISSING"),
	})
	require.Empty(t, username)
	require.Empty(t, password)
}

func TestParseHelmHostProviders_InvalidJSON(t *testing.T) {
	t.Parallel()

	_, err := parseHelmHostProviders("not json")
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid HELM_HOST_PROVIDERS")
}

func TestParseHelmHostProviders_MissingType(t *testing.T) {
	t.Parallel()

	raw := `{"charts.example.com":[{"schemes":["https"]}]}`
	_, err := parseHelmHostProviders(raw)
	require.Error(t, err)
	require.Contains(t, err.Error(), "missing type")
}

func TestParseHelmHostProviders_UnsupportedType(t *testing.T) {
	t.Parallel()

	raw := `{"charts.example.com":[{"type":"ftp","schemes":["ftp"]}]}`
	_, err := parseHelmHostProviders(raw)
	require.Error(t, err)
	require.Contains(t, err.Error(), "unsupported helm provider type 'ftp'")
}

func TestParseHelmHostProviders_BuildsConfiguredProviders(t *testing.T) {
	t.Parallel()

	raw := `{
		"charts.example.com": [
			{"type":"HTTP","schemes":["https"]},
			{"type":" oci "}
		]
	}`
	providers, err := parseHelmHostProviders(raw)
	require.NoError(t, err)
	require.Len(t, providers, 1)

	configured := providers["charts.example.com"]
	require.Len(t, configured, 2)

	// Type matching is case-insensitive and trimmed.
	require.Equal(t, []string{"https"}, configured[0].Schemes)
	require.Equal(t, []string{"oci"}, configured[1].Schemes)

	// The HTTP getter is built without any options and is the
	// redirect-safe variant.
	httpGetter, err := configured[0].New()
	require.NoError(t, err)
	require.NotNil(t, httpGetter)
	require.IsType(t, &redirectSafeHTTPGetter{}, httpGetter)
}

func TestBuildHTTPProviderFromRaw_DefaultSchemes(t *testing.T) {
	t.Parallel()

	provider := buildHTTPProviderFromRaw(helmHostProviderRaw{Type: "http"})
	require.Equal(t, []string{"http", "https"}, provider.Schemes)
}

func TestBuildOCIProviderFromRaw_DefaultsToOCIScheme(t *testing.T) {
	t.Parallel()

	provider := buildOCIProviderFromRaw(helmHostProviderRaw{})
	require.Equal(t, []string{"oci"}, provider.Schemes)

	ociGetter, err := provider.New()
	require.NoError(t, err)
	require.NotNil(t, ociGetter)
}

func TestBuildOCIProviderFromRaw_WithCredentialsBuildsAuthenticatedGetter(t *testing.T) {
	t.Parallel()

	provider := buildOCIProviderFromRaw(helmHostProviderRaw{
		Schemes: []string{"oci", "ocs"},
		BasicAuth: &basicAuthRaw{
			Username: new("registry-user"),
			Password: new("registry-pass"),
		},
	})
	require.Equal(t, []string{"oci", "ocs"}, provider.Schemes)

	ociGetter, err := provider.New()
	require.NoError(t, err)
	require.NotNil(t, ociGetter)
}
