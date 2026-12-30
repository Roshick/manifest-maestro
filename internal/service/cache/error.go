package cache

import (
	"fmt"
)

// InvalidHelmRepositoryURLError marks a helm repository URL provided by the
// client that cannot be parsed or used to address a chart. It maps to HTTP
// 400 in the API error handling.
type InvalidHelmRepositoryURLError struct {
	repositoryURL string
	cause         error
}

// NewInvalidHelmRepositoryURLError creates an InvalidHelmRepositoryURLError
// for the given repository URL.
func NewInvalidHelmRepositoryURLError(repositoryURL string) *InvalidHelmRepositoryURLError {
	return &InvalidHelmRepositoryURLError{repositoryURL: repositoryURL}
}

// NewInvalidHelmRepositoryURLErrorWithCause wraps an underlying parsing or
// construction failure in an InvalidHelmRepositoryURLError, keeping it
// reachable via [errors.Unwrap] for server-side logging.
func NewInvalidHelmRepositoryURLErrorWithCause(
	repositoryURL string,
	cause error,
) *InvalidHelmRepositoryURLError {
	return &InvalidHelmRepositoryURLError{repositoryURL: repositoryURL, cause: cause}
}

func (e *InvalidHelmRepositoryURLError) Error() string {
	if e.cause != nil {
		return fmt.Sprintf("Helm repository URL '%s' is invalid: %s", e.repositoryURL, e.cause)
	}
	return fmt.Sprintf("Helm repository URL '%s' is invalid", e.repositoryURL)
}

// Unwrap returns the underlying cause, if any.
func (e *InvalidHelmRepositoryURLError) Unwrap() error {
	return e.cause
}

// InvalidHelmIndexError marks a helm repository index that the remote served
// but that cannot be parsed (invalid YAML, missing apiVersion, ...). The
// request itself was fine and the remote produced unusable content, so this
// maps to HTTP 502 in the API error handling.
type InvalidHelmIndexError struct {
	repositoryURL string
	err           error
}

// NewInvalidHelmIndexError wraps the parse failure of the index served by
// repositoryURL in an InvalidHelmIndexError.
func NewInvalidHelmIndexError(repositoryURL string, err error) *InvalidHelmIndexError {
	return &InvalidHelmIndexError{repositoryURL: repositoryURL, err: err}
}

func (e *InvalidHelmIndexError) Error() string {
	return fmt.Sprintf("helm repository index of '%s' is invalid: %s", e.repositoryURL, e.err)
}

// Unwrap returns the underlying parse failure.
func (e *InvalidHelmIndexError) Unwrap() error {
	return e.err
}
