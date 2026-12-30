package utils_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Roshick/manifest-maestro/internal/utils"
	"github.com/Roshick/manifest-maestro/pkg/filesystem"
)

func TestValidateSourcePath(t *testing.T) {
	t.Parallel()
	fileSystem := filesystem.New()

	t.Run("accepts paths inside the repository", func(t *testing.T) {
		t.Parallel()
		for _, path := range []string{"charts/mychart", "mychart", ".", "./nested/./chart"} {
			t.Run(path, func(t *testing.T) {
				t.Parallel()
				require.NoError(t, utils.ValidateSourcePath(path, fileSystem))
			})
		}
	})

	t.Run("rejects invalid paths with a typed error", func(t *testing.T) {
		t.Parallel()
		for _, path := range []string{"/etc", "..", "../outside", "charts/../../etc", "/"} {
			t.Run(path, func(t *testing.T) {
				t.Parallel()
				err := utils.ValidateSourcePath(path, fileSystem)
				var invalidErr *utils.SourcePathInvalidError
				require.ErrorAs(t, err, &invalidErr)
				require.NotEmpty(t, err.Error())
			})
		}
	})

	t.Run("error message describes the problem", func(t *testing.T) {
		t.Parallel()
		require.EqualError(t,
			utils.ValidateSourcePath("../outside", fileSystem),
			"git source path cannot contain '..' segments: path traversal is not allowed",
		)
		require.EqualError(t,
			utils.ValidateSourcePath("/etc", fileSystem),
			"git source path cannot be absolute",
		)
	})
}
