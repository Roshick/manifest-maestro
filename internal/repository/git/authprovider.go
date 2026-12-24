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

//nolint:revive // "GitHub" is a brand name; the revive stutter suggestion (HubAppAuthProvider) would be less clear
type GitHubAppAuthProvider struct {
	client            *github.Client
	appInstallationID int64

	mu    sync.Mutex
	token *github.InstallationToken
}

func NewGitHubAppAuthProvider(
	client *github.Client,
	appInstallationID int64,
) *GitHubAppAuthProvider {
	return &GitHubAppAuthProvider{
		client:            client,
		appInstallationID: appInstallationID,
	}
}

// tokenRefreshMargin is the window before expiry within which the cached
// GitHub App installation token is proactively refreshed.
const tokenRefreshMargin = 30 * time.Second

func (p *GitHubAppAuthProvider) GetAuth(ctx context.Context) (transport.AuthMethod, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	refreshCutoff := time.Now().Add(tokenRefreshMargin)
	if p.token == nil || p.token.GetExpiresAt().Before(refreshCutoff) {
		req := github.CreateInstallationTokenRequest{}
		token, _, err := p.client.Apps.CreateInstallationToken(ctx, p.appInstallationID, req)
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
