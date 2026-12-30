//nolint:testpackage // unit-tests the unexported isCommitHash method
package git

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	gitpkg "github.com/go-git/go-git/v5"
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

func TestClassifyRemoteError_AuthRefusalsBecomeAuthenticationError(t *testing.T) {
	t.Parallel()
	for _, sentinel := range []error{transport.ErrAuthenticationRequired, transport.ErrAuthorizationFailed} {
		err := classifyRemoteError(fmt.Errorf("fetch: %w", sentinel), "https://github.com/org/repo.git")
		var authErr *AuthenticationError
		require.ErrorAs(t, err, &authErr)
		require.ErrorIs(t, err, sentinel, "the transport error must stay reachable for diagnosis")
	}
}

func TestClassifyRemoteError_OtherSentinelsUnchanged(t *testing.T) {
	t.Parallel()
	err := classifyRemoteError(transport.ErrRepositoryNotFound, "https://github.com/org/repo.git")
	require.ErrorAs(t, err, new(*RepositoryNotFoundError))

	err = classifyRemoteError(transport.ErrEmptyRemoteRepository, "https://github.com/org/repo.git")
	require.ErrorAs(t, err, new(*RepositoryNotFoundError))

	odd := errors.New("something odd")
	require.ErrorIs(t, classifyRemoteError(odd, "https://github.com/org/repo.git"), odd,
		"unclassified errors pass through untouched")
}

func TestIsCommitHashNotFound(t *testing.T) {
	t.Parallel()
	require.True(t, isCommitHashNotFound(errors.New(
		"server does not allow request for unadvertised object 0123456789012345678901234567890123456789")))
	require.True(t, isCommitHashNotFound(errors.New("remote error: no such remote ref 0123456789")))
	// go-git's own no-match error, as produced when a refspec matches nothing.
	var noMatch error = gitpkg.NoMatchingRefSpecError{}
	require.True(t, isCommitHashNotFound(noMatch), "go-git no-match errors classify as hash-not-found")
	require.False(t, isCommitHashNotFound(errors.New("connection refused")))
}

func TestCloneCommit_ExactSHA1UnsupportedBecomesUnavailable(t *testing.T) {
	t.Parallel()
	// The local git transport does not advertise hash-fetch capabilities, so
	// go-git fails with ErrExactSHA1NotSupported before any object lookup.
	// The repository needs at least one commit, otherwise the empty-repo
	// sentinel wins the classification.
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(cmd.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
		)
		require.NoError(t, cmd.Run())
	}
	run("init", "-q", "-b", "main", ".")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("x"), 0o600))
	run("add", ".")
	run("commit", "-q", "-m", "init")

	g, err := New(
		func(_ context.Context) (transport.AuthMethod, error) { return &gothttp.BasicAuth{}, nil },
		WithURLResolver(func(string) (string, error) { return "file://" + dir, nil }),
	)
	require.NoError(t, err)

	_, err = g.CloneCommit(context.Background(), "whatever", "0123456789012345678901234567890123456789")
	var unavailableErr *remote.UnavailableError
	require.ErrorAs(t, err, &unavailableErr)
}

func TestToHash_ReturnsCommitHashReferencesUnchanged(t *testing.T) {
	t.Parallel()

	g, err := New(func(_ context.Context) (transport.AuthMethod, error) {
		return nil, nil //nolint:nilnil // never reached: ToHash short-circuits before authentication
	})
	require.NoError(t, err)

	hash, err := g.ToHash(
		t.Context(),
		"https://github.com/org/repo.git",
		"0123456789012345678901234567890123456789",
	)
	require.NoError(t, err)
	require.Equal(t, "0123456789012345678901234567890123456789", hash)
}
