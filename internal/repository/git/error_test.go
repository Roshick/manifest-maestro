package git_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Roshick/manifest-maestro/internal/repository/git"
)

func TestErrorMessages(t *testing.T) {
	t.Parallel()

	require.Equal(
		t,
		"git repository 'https://github.com/org/missing.git' does not exist",
		git.NewRepositoryNotFoundError("https://github.com/org/missing.git").Error(),
	)

	require.Equal(
		t,
		"reference 'nope' does not exist in git repository 'https://github.com/org/repo.git'",
		git.NewRepositoryReferenceNotFoundError("https://github.com/org/repo.git", "nope").Error(),
	)

	require.Equal(
		t,
		"reference 'main' is not a commit hash",
		git.NewReferenceNotACommitHashError("main").Error(),
	)
}

func TestAuthenticationError_WrapsInnerError(t *testing.T) {
	t.Parallel()

	inner := errors.New("403 resource not accessible by integration")
	err := git.NewAuthenticationError("https://github.com/org/repo.git", inner)

	require.Contains(t, err.Error(), "git host refused the configured credentials")
	require.Contains(t, err.Error(), "403 resource not accessible by integration")
	require.ErrorIs(t, err, inner)
}

func TestRepositoryURLInvalidError_DelegatesToInnerError(t *testing.T) {
	t.Parallel()

	inner := errors.New("malformed url")
	err := git.NewRepositoryURLInvalidError(inner)

	require.Equal(t, "malformed url", err.Error())
	require.ErrorIs(t, err, inner)
}
