package filesystem_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Roshick/manifest-maestro/pkg/filesystem"
)

// TestWriteFileCopiesContent pins the safety invariant of the chart files
// cache: WriteFile must copy the given bytes into the file system, so
// mutating the source slice afterwards cannot change what the cache stored.
// The cache stores chart contents in a shared, immutable projection and
// materializes them per render; if kyaml ever stopped copying, cached
// responses could mutate through the source slice. A renovate bump of
// sigs.k8s.io/kustomize/kyaml that breaks this must fail here.
func TestWriteFileCopiesContent(t *testing.T) {
	t.Parallel()

	fs := filesystem.New()
	path := fs.Join(fs.Root, "chart", "templates", "configmap.yaml")

	original := []byte("apiVersion: v1\nkind: ConfigMap\n")
	require.NoError(t, fs.WriteFile(path, original))

	// Mutate the source slice; the stored file must not change.
	for i := range original {
		original[i] = 'x'
	}

	stored, err := fs.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "apiVersion: v1\nkind: ConfigMap\n", string(stored))
}

// TestFileSystemInstancesAreIndependent pins that two FileSystem values do
// not share storage, so caching a materialized file system and rendering
// from it cannot leak into another render.
func TestFileSystemInstancesAreIndependent(t *testing.T) {
	t.Parallel()

	first := filesystem.New()
	second := filesystem.New()
	path := first.Join(first.Root, "shared.yaml")

	require.NoError(t, first.WriteFile(path, []byte("kind: First")))
	_, err := second.ReadFile(path)
	require.Error(t, err, "the second file system must not see the first one's files")
}
