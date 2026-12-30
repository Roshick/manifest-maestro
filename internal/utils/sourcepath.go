package utils

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/Roshick/manifest-maestro/pkg/filesystem"
)

// SourcePathInvalidError marks a client-provided git source path that cannot
// be used: absolute paths or paths with '..' segments that would escape the
// requested subdirectory. It maps to HTTP 400 in the API error handling.
type SourcePathInvalidError struct {
	reason string
}

// NewSourcePathInvalidError creates a SourcePathInvalidError with the given
// reason, which describes the invalid input to the client.
func NewSourcePathInvalidError(reason string) *SourcePathInvalidError {
	return &SourcePathInvalidError{reason: reason}
}

func (e *SourcePathInvalidError) Error() string {
	return e.reason
}

// ValidateSourcePath checks that path stays inside the requested subdirectory
// of the checked-out git repository: absolute paths and '..' segments (same
// rule as targz's rejectUnsafeMember) are rejected.
func ValidateSourcePath(path string, fileSystem *filesystem.FileSystem) error {
	if fileSystem.IsAbs(path) {
		return NewSourcePathInvalidError("git source path cannot be absolute")
	}
	if slices.Contains(strings.Split(filepath.ToSlash(path), "/"), "..") {
		return NewSourcePathInvalidError(
			"git source path cannot contain '..' segments: path traversal is not allowed",
		)
	}
	return nil
}
