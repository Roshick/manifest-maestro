package git

import "fmt"

type RepositoryNotFoundError struct {
	repositoryURL string
}

func NewRepositoryNotFoundError(repositoryURL string) *RepositoryNotFoundError {
	return &RepositoryNotFoundError{
		repositoryURL: repositoryURL,
	}
}

func (e *RepositoryNotFoundError) Error() string {
	return fmt.Sprintf("git repository '%s' does not exist", e.repositoryURL)
}

type RepositoryReferenceNotFoundError struct {
	repositoryURL string
	gitReference  string
}

func NewRepositoryReferenceNotFoundError(
	repositoryURL string,
	gitReference string,
) *RepositoryReferenceNotFoundError {
	return &RepositoryReferenceNotFoundError{
		repositoryURL: repositoryURL,
		gitReference:  gitReference,
	}
}

func (e *RepositoryReferenceNotFoundError) Error() string {
	return fmt.Sprintf("reference '%s' does not exist in git repository '%s'", e.gitReference, e.repositoryURL)
}

// ReferenceNotACommitHashError indicates that a clone was requested with a
// human-readable git reference (e.g. a branch name) where a full commit hash
// is required. It signals invalid caller input and maps to HTTP 400.
type ReferenceNotACommitHashError struct {
	gitReference string
}

func NewReferenceNotACommitHashError(gitReference string) *ReferenceNotACommitHashError {
	return &ReferenceNotACommitHashError{
		gitReference: gitReference,
	}
}

func (e *ReferenceNotACommitHashError) Error() string {
	return fmt.Sprintf("reference '%s' is not a commit hash", e.gitReference)
}

// RepositoryURLInvalidError indicates a repository url that is malformed or does not point to a permitted host.
type RepositoryURLInvalidError struct {
	inner error
}

func NewRepositoryURLInvalidError(inner error) *RepositoryURLInvalidError {
	return &RepositoryURLInvalidError{
		inner: inner,
	}
}

func (e *RepositoryURLInvalidError) Error() string {
	return e.inner.Error()
}

func (e *RepositoryURLInvalidError) Unwrap() error {
	return e.inner
}
