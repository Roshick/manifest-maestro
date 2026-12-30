//nolint:testpackage // unit-tests the unexported newGitHubAppAuthProvider constructor
package git

import (
	"context"
	"errors"
	"testing"
	"time"

	gotphttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/google/go-github/v94/github"
	"github.com/stretchr/testify/require"
)

// fakeTokenService hands out preconfigured installation tokens and records
// how often tokens were requested.
type fakeTokenService struct {
	err         error
	tokens      []*github.InstallationToken
	callCount   int
	installedID int64
}

func (f *fakeTokenService) CreateInstallationToken(
	_ context.Context,
	installationID int64,
	_ github.CreateInstallationTokenRequest,
) (*github.InstallationToken, *github.Response, error) {
	if f.err != nil {
		return nil, nil, f.err
	}
	f.installedID = installationID
	token := f.tokens[f.callCount]
	f.callCount++
	return token, nil, nil
}

func installationToken(token string, expiresAt time.Time) *github.InstallationToken {
	return &github.InstallationToken{
		Token:     &token,
		ExpiresAt: &github.Timestamp{Time: expiresAt},
	}
}

func TestGitHubAppAuthProvider_CachesTokenUntilRefreshMargin(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	tokens := &fakeTokenService{tokens: []*github.InstallationToken{
		installationToken("token-1", now.Add(time.Hour)),
		installationToken("token-2", now.Add(2*time.Hour)),
	}}
	provider := newGitHubAppAuthProvider(tokens, 42, func() time.Time { return now })

	auth, err := provider.GetAuth(context.Background())
	require.NoError(t, err)
	require.Equal(t, "token-1", auth.(*gotphttp.BasicAuth).Password)

	// A second call within the token's lifetime must reuse the cached token.
	auth, err = provider.GetAuth(context.Background())
	require.NoError(t, err)
	require.Equal(t, "token-1", auth.(*gotphttp.BasicAuth).Password)
	require.Equal(t, 1, tokens.callCount)
	require.Equal(t, int64(42), tokens.installedID)
}

func TestGitHubAppAuthProvider_RefreshesTokenWithinMargin(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	tokens := &fakeTokenService{tokens: []*github.InstallationToken{
		installationToken("token-1", now.Add(10*time.Second)), // inside the 30s margin
		installationToken("token-2", now.Add(time.Hour)),
	}}
	provider := newGitHubAppAuthProvider(tokens, 42, func() time.Time { return now })

	auth, err := provider.GetAuth(context.Background())
	require.NoError(t, err)
	require.Equal(t, "token-1", auth.(*gotphttp.BasicAuth).Password)

	auth, err = provider.GetAuth(context.Background())
	require.NoError(t, err)
	require.Equal(t, "token-2", auth.(*gotphttp.BasicAuth).Password)
	require.Equal(t, 2, tokens.callCount)
}

func TestGitHubAppAuthProvider_TokenFailurePropagates(t *testing.T) {
	t.Parallel()

	tokens := &fakeTokenService{err: errors.New("api down")}
	provider := newGitHubAppAuthProvider(tokens, 42, time.Now)

	_, err := provider.GetAuth(context.Background())
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed to create installation token")
}

func TestNewGitHubAppAuthProvider_WiresClientAppsService(t *testing.T) {
	t.Parallel()

	client, err := github.NewClient()
	require.NoError(t, err)
	p := NewGitHubAppAuthProvider(client, 123)

	require.Same(t, client.Apps, p.tokens)
	require.Equal(t, int64(123), p.appInstallationID)
	require.NotNil(t, p.now)
}
