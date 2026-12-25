//nolint:testpackage // unit-tests the unexported isCommitHash method
package git

import (
	"context"
	"fmt"
	"net"
	"testing"

	"github.com/go-git/go-git/v5/plumbing/transport"
	gothttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/stretchr/testify/require"

	"github.com/Roshick/manifest-maestro/internal/repository/remote"
)

func TestURLResolution_RejectsNonGitHubURLsBeforeAuthentication(t *testing.T) {
	t.Parallel()
	authCalled := false
	g, err := New(func(_ context.Context) (transport.AuthMethod, error) {
		authCalled = true
		return nil, nil //nolint:nilnil // never reached
	})
	require.NoError(t, err)

	for _, repositoryURL := range []string{
		"https://attacker.example/org/repo.git",
		"https://github.com@attacker.example/org/repo.git",
		"ssh://git@attacker.example/org/repo.git",
		"file:///etc",
	} {
		_, err = g.RemoteReferences(context.Background(), repositoryURL)
		require.ErrorAs(t, err, new(*RepositoryURLInvalidError), repositoryURL)
		_, err = g.CloneCommit(context.Background(), repositoryURL, "0123456789012345678901234567890123456789")
		require.ErrorAs(t, err, new(*RepositoryURLInvalidError), repositoryURL)
	}
	require.False(t, authCalled)
}

func TestIsCommitHash_RequiresExactHash(t *testing.T) {
	t.Parallel()
	g, err := New(nil)
	require.NoError(t, err)

	require.True(t, g.isCommitHash("0123456789abcdef0123456789abcdef01234567"))
	require.False(t, g.isCommitHash("refs/heads/0123456789abcdef0123456789abcdef01234567"))
	require.False(t, g.isCommitHash("0123456789abcdef0123456789abcdef01234567:refs/heads/x"))
}

func TestCloneCommit_RejectsNonHashReference(t *testing.T) {
	t.Parallel()
	g, err := New(nil, WithURLResolver(func(repositoryURL string) (string, error) { return repositoryURL, nil }))
	require.NoError(t, err)

	_, err = g.CloneCommit(context.Background(), "file:///does-not-exist", "refs/heads/main")
	require.ErrorContains(t, err, "is not a commit hash")
	require.ErrorAs(t, err, new(*ReferenceNotACommitHashError))
}

func TestRemoteReferences_ClassifiesTransportFailuresAsUpstreamUnavailable(t *testing.T) {
	t.Parallel()
	// Reserve a port and close it again so that connecting to it is refused.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := listener.Addr().(*net.TCPAddr).Port
	require.NoError(t, listener.Close())

	g, err := New(
		func(_ context.Context) (transport.AuthMethod, error) {
			return &gothttp.BasicAuth{Username: "user", Password: "pass"}, nil
		},
		WithURLResolver(func(_ string) (string, error) {
			return fmt.Sprintf("http://127.0.0.1:%d/org/repo.git", port), nil
		}),
	)
	require.NoError(t, err)

	_, err = g.RemoteReferences(context.Background(), "https://github.com/org/repo.git")
	require.ErrorAs(t, err, new(*remote.UnavailableError))
}
