package git

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/google/go-github/v94/github"
)

// installationTokenService is the slice of the GitHub API the auth provider
// uses, so tests can substitute a fake token service.
type installationTokenService interface {
	CreateInstallationToken(
		ctx context.Context,
		installationID int64,
		req github.CreateInstallationTokenRequest,
	) (*github.InstallationToken, *github.Response, error)
}

//nolint:revive // "GitHub" is a brand name; the revive stutter suggestion (HubAppAuthProvider) would be less clear
type GitHubAppAuthProvider struct {
	tokens            installationTokenService
	appInstallationID int64
	now               func() time.Time

	mu    sync.Mutex
	token *github.InstallationToken
}

// NewGitHubAppAuthProvider wires the provider to the GitHub Apps API of the
// given client.
func NewGitHubAppAuthProvider(
	client *github.Client,
	appInstallationID int64,
) *GitHubAppAuthProvider {
	return newGitHubAppAuthProvider(client.Apps, appInstallationID, time.Now)
}

func newGitHubAppAuthProvider(
	tokens installationTokenService,
	appInstallationID int64,
	now func() time.Time,
) *GitHubAppAuthProvider {
	return &GitHubAppAuthProvider{
		tokens:            tokens,
		appInstallationID: appInstallationID,
		now:               now,
	}
}

// tokenRefreshMargin is the window before expiry within which the cached
// GitHub App installation token is proactively refreshed.
const tokenRefreshMargin = 30 * time.Second

func (p *GitHubAppAuthProvider) GetAuth(ctx context.Context) (transport.AuthMethod, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	refreshCutoff := p.now().Add(tokenRefreshMargin)
	if p.token == nil || p.token.GetExpiresAt().Before(refreshCutoff) {
		req := github.CreateInstallationTokenRequest{}
		token, _, err := p.tokens.CreateInstallationToken(ctx, p.appInstallationID, req)
		if err != nil {
			return nil, fmt.Errorf("failed to create installation token: %w", err)
		}
		p.token = token
	}

	return &http.BasicAuth{
		Username: "x-access-token",
		Password: p.token.GetToken(),
	}, nil
}
