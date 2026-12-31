package targz_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/memfs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Roshick/manifest-maestro/pkg/filesystem"
	"github.com/Roshick/manifest-maestro/pkg/targz"
)

func TestCompressAndExtract_Roundtrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Create source filesystem with files
	srcFS := filesystem.New()
	require.NoError(t, srcFS.MkdirAll(srcFS.Join(srcFS.Root, "subdir")))

	writeFile(t, srcFS, srcFS.Join(srcFS.Root, "file1.txt"), "hello world")
	writeFile(t, srcFS, srcFS.Join(srcFS.Root, "subdir", "file2.txt"), "nested content")
	writeFile(t, srcFS, srcFS.Join(srcFS.Root, "subdir", "file3.yaml"), "key: value")

	// Compress
	var buf bytes.Buffer
	err := targz.Compress(ctx, srcFS, srcFS.Root, "", &buf)
	require.NoError(t, err)
	assert.NotEmpty(t, buf.Bytes())

	// Extract
	dstFS := filesystem.New()
	err = targz.Extract(ctx, dstFS, &buf, dstFS.Root)
	require.NoError(t, err)

	// Verify all files exist
	assertFileContent(t, dstFS, dstFS.Join(dstFS.Root, "file1.txt"), "hello world")
	assertFileContent(t, dstFS, dstFS.Join(dstFS.Root, "subdir", "file2.txt"), "nested content")
	assertFileContent(t, dstFS, dstFS.Join(dstFS.Root, "subdir", "file3.yaml"), "key: value")
}

func TestCompressAndExtract_WithSubPath(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	srcFS := filesystem.New()
	writeFile(t, srcFS, srcFS.Join(srcFS.Root, "data.txt"), "test data")

	// Compress with a target sub-path
	var buf bytes.Buffer
	err := targz.Compress(ctx, srcFS, srcFS.Root, "mychart", &buf)
	require.NoError(t, err)

	// Extract
	dstFS := filesystem.New()
	err = targz.Extract(ctx, dstFS, &buf, dstFS.Root)
	require.NoError(t, err)

	// File should be under the sub-path
	assert.True(t, dstFS.Exists(dstFS.Join(dstFS.Root, "mychart", "data.txt")))
}

func TestCompress_NonExistentSource(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	srcFS := filesystem.New()

	var buf bytes.Buffer
	err := targz.Compress(ctx, srcFS, srcFS.Join(srcFS.Root, "nonexistent"), "", &buf)
	assert.Error(t, err)
}

func TestExtract_EmptyArchive(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dstFS := filesystem.New()

	err := targz.Extract(ctx, dstFS, bytes.NewReader([]byte{}), dstFS.Root)
	assert.Error(t, err)
}

func TestCompressAndExtract_LargerPayload(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	srcFS := filesystem.New()

	// Create multiple files to simulate a real chart
	files := map[string]string{
		"Chart.yaml":                     "apiVersion: v2\nname: test\nversion: 1.0.0",
		"values.yaml":                    "replicaCount: 1\nimage:\n  tag: latest",
		"templates/deployment.yaml":      "kind: Deployment\napiVersion: apps/v1",
		"templates/service.yaml":         "kind: Service\napiVersion: v1",
		"templates/_helpers.tpl":         "{{- define \"test.name\" -}}test{{- end -}}",
		"templates/tests/test-conn.yaml": "kind: Pod\napiVersion: v1",
	}

	for path, content := range files {
		fullPath := srcFS.Join(srcFS.Root, path)
		dir := srcFS.Dir(fullPath)
		require.NoError(t, srcFS.MkdirAll(dir))
		writeFile(t, srcFS, fullPath, content)
	}

	// Compress
	var buf bytes.Buffer
	err := targz.Compress(ctx, srcFS, srcFS.Root, "", &buf)
	require.NoError(t, err)
	compressedSize := buf.Len()
	t.Logf("Compressed %d files into %d bytes", len(files), compressedSize)

	// Extract
	dstFS := filesystem.New()
	err = targz.Extract(ctx, dstFS, &buf, dstFS.Root)
	require.NoError(t, err)

	// Verify all files
	for path, expectedContent := range files {
		assertFileContent(t, dstFS, dstFS.Join(dstFS.Root, path), expectedContent)
	}
}

func writeFile(t *testing.T, fs *filesystem.FileSystem, path string, content string) {
	t.Helper()
	f, err := fs.Create(path)
	require.NoError(t, err)
	_, err = f.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, f.Close())
}

func assertFileContent(t *testing.T, fs *filesystem.FileSystem, path string, expected string) {
	t.Helper()
	assert.True(t, fs.Exists(path), "file should exist: %s", path)
	data, err := fs.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, expected, string(data))
}

func TestCompressFromBilly_Roundtrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Create a billy memfs with some files
	billyFS := memfs.New()
	require.NoError(t, billyFS.MkdirAll("subdir", os.ModePerm))

	writeBillyFile(t, billyFS, "file1.txt", "hello billy")
	writeBillyFile(t, billyFS, "subdir/file2.txt", "nested billy content")

	// Compress from billy
	var buf bytes.Buffer
	err := targz.CompressFromBilly(ctx, billyFS, &buf)
	require.NoError(t, err)
	assert.NotEmpty(t, buf.Bytes())

	// Extract into in-memory filesystem
	dstFS := filesystem.New()
	err = targz.Extract(ctx, dstFS, &buf, dstFS.Root)
	require.NoError(t, err)

	// Verify files
	assertFileContent(t, dstFS, dstFS.Join(dstFS.Root, "file1.txt"), "hello billy")
	assertFileContent(t, dstFS, dstFS.Join(dstFS.Root, "subdir", "file2.txt"), "nested billy content")
}

func writeBillyFile(t *testing.T, billyFS billy.Filesystem, path string, content string) {
	t.Helper()
	f, err := billyFS.Create(path)
	require.NoError(t, err)
	_, err = f.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, f.Close())
}

func createArchive(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	for name, content := range entries {
		require.NoError(t, tw.WriteHeader(&tar.Header{
			Name:     name,
			Typeflag: tar.TypeReg,
			Mode:     0o644,
			Size:     int64(len(content)),
		}))
		_, err := tw.Write([]byte(content))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gzw.Close())
	return buf.Bytes()
}

func TestExtract_RejectsPathTraversal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dstFS := filesystem.New()

	archive := createArchive(t, map[string]string{
		"../evil.txt": "malicious content",
	})

	targetPath := dstFS.Join(dstFS.Root, "target")
	err := targz.Extract(ctx, dstFS, bytes.NewReader(archive), targetPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "path traversal is not allowed")

	// The file must not have been created outside the target directory
	assert.False(t, dstFS.Exists(dstFS.Join(dstFS.Root, "evil.txt")))
}

func TestExtract_RejectsNestedPathTraversal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dstFS := filesystem.New()

	archive := createArchive(t, map[string]string{
		"subdir/../../evil.txt": "malicious content",
	})

	targetPath := dstFS.Join(dstFS.Root, "target")
	err := targz.Extract(ctx, dstFS, bytes.NewReader(archive), targetPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "path traversal is not allowed")
}

func TestExtract_AllowsInternalRelativeSegments(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dstFS := filesystem.New()

	// "subdir/../file.txt" resolves to "file.txt" which stays inside the target
	archive := createArchive(t, map[string]string{
		"subdir/../file.txt": "safe content",
	})

	targetPath := dstFS.Join(dstFS.Root, "target")
	err := targz.Extract(ctx, dstFS, bytes.NewReader(archive), targetPath)
	require.NoError(t, err)
	assertFileContent(t, dstFS, dstFS.Join(targetPath, "file.txt"), "safe content")
}

func TestExtract_RejectsUnsupportedFileType(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dstFS := filesystem.New()

	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	require.NoError(t, tw.WriteHeader(&tar.Header{
		Name:     "link",
		Typeflag: tar.TypeSymlink,
		Linkname: "/etc/passwd",
		Mode:     0o777,
	}))
	require.NoError(t, tw.Close())
	require.NoError(t, gzw.Close())

	err := targz.Extract(ctx, dstFS, bytes.NewReader(buf.Bytes()), dstFS.Root)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported type")
}

func TestExtract_RejectsPathTraversalMembers(t *testing.T) {
	t.Parallel()
	for _, memberName := range []string{
		"../pwned.txt",
		"chart/../../pwned.txt",
		"/absolute/pwned.txt",
	} {
		t.Run(memberName, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			dstFS := filesystem.New()

			var buf bytes.Buffer
			gzw := gzip.NewWriter(&buf)
			tw := tar.NewWriter(gzw)
			require.NoError(t, tw.WriteHeader(&tar.Header{
				Name:     memberName,
				Typeflag: tar.TypeReg,
				Size:     4,
				Mode:     0o644,
			}))
			_, err := tw.Write([]byte("evil"))
			require.NoError(t, err)
			require.NoError(t, tw.Close())
			require.NoError(t, gzw.Close())

			err = targz.Extract(ctx, dstFS, bytes.NewReader(buf.Bytes()), dstFS.Root)
			require.Error(t, err)
			assert.Contains(t, err.Error(), memberName)
			assert.False(t, dstFS.Exists("/pwned.txt"))
		})
	}
}

func TestExtract_EnforcesDecompressionLimits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("member count", func(t *testing.T) {
		t.Parallel()
		limits := targz.DefaultLimits()
		limits.MaxMemberCount = 2

		dstFS := filesystem.New()
		archive := createArchive(t, map[string]string{
			"a.txt": "aaa",
			"b.txt": "bbb",
			"c.txt": "ccc",
		})
		err := targz.ExtractWithLimits(ctx, dstFS, bytes.NewReader(archive), dstFS.Join(dstFS.Root, "target"), limits)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "too many members")
	})

	t.Run("per-member size", func(t *testing.T) {
		t.Parallel()
		limits := targz.DefaultLimits()
		limits.MaxMemberSize = 16

		dstFS := filesystem.New()
		archive := createArchive(t, map[string]string{
			"big.txt": strings.Repeat("x", 100),
		})
		err := targz.ExtractWithLimits(ctx, dstFS, bytes.NewReader(archive), dstFS.Join(dstFS.Root, "target"), limits)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "exceeds per-file limit")
	})

	t.Run("total size", func(t *testing.T) {
		t.Parallel()
		limits := targz.DefaultLimits()
		limits.MaxTotalSize = 50

		dstFS := filesystem.New()
		archive := createArchive(t, map[string]string{
			"one.txt": strings.Repeat("x", 40),
			"two.txt": strings.Repeat("y", 40),
		})
		err := targz.ExtractWithLimits(ctx, dstFS, bytes.NewReader(archive), dstFS.Join(dstFS.Root, "target"), limits)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "total decompressed size")
	})
}

func TestCheckLimits_EnforcesDecompressionLimits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("member size", func(t *testing.T) {
		t.Parallel()
		limits := targz.DefaultLimits()
		limits.MaxMemberSize = 16

		archive := createArchive(t, map[string]string{
			"big.txt": strings.Repeat("x", 100),
		})
		err := targz.CheckLimitsWith(ctx, bytes.NewReader(archive), limits)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "exceeds per-file limit")
	})

	t.Run("valid archive", func(t *testing.T) {
		t.Parallel()
		archive := createArchive(t, map[string]string{
			"ok.txt": "fine",
		})
		require.NoError(t, targz.CheckLimits(ctx, bytes.NewReader(archive)))
	})
}

func TestExtractToFiles_Roundtrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	archive := createArchive(t, map[string]string{
		"Chart.yaml":            "name: mychart",
		"templates/deploy.yaml": "kind: Deployment",
	})

	files, err := targz.ExtractToFiles(ctx, bytes.NewReader(archive))
	require.NoError(t, err)
	require.Len(t, files, 2)
	assert.Equal(t, "name: mychart", string(files["Chart.yaml"]))
	assert.Equal(t, "kind: Deployment", string(files["templates/deploy.yaml"]))
}

func TestExtractToFiles_SkipsDirectories(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	require.NoError(t, tw.WriteHeader(&tar.Header{
		Name:     "chartdir/",
		Typeflag: tar.TypeDir,
		Mode:     0o755,
	}))
	require.NoError(t, tw.WriteHeader(&tar.Header{
		Name:     "chartdir/Chart.yaml",
		Typeflag: tar.TypeReg,
		Mode:     0o644,
		Size:     int64(len("name: mychart")),
	}))
	_, err := tw.Write([]byte("name: mychart"))
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, gzw.Close())

	files, err := targz.ExtractToFiles(ctx, bytes.NewReader(buf.Bytes()))
	require.NoError(t, err)
	require.Len(t, files, 1)
	assert.Equal(t, "name: mychart", string(files["chartdir/Chart.yaml"]))
}

func TestExtractToFiles_RejectsPathTraversal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	archive := createArchive(t, map[string]string{
		"../evil.txt": "malicious content",
	})

	_, err := targz.ExtractToFiles(ctx, bytes.NewReader(archive))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "path traversal is not allowed")
}

func TestExtractToFiles_RejectsUnsupportedFileType(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	require.NoError(t, tw.WriteHeader(&tar.Header{
		Name:     "link",
		Typeflag: tar.TypeSymlink,
		Linkname: "/etc/passwd",
		Mode:     0o777,
	}))
	require.NoError(t, tw.Close())
	require.NoError(t, gzw.Close())

	_, err := targz.ExtractToFiles(ctx, bytes.NewReader(buf.Bytes()))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported type")
}

func TestExtractToFiles_EnforcesLimits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("member count", func(t *testing.T) {
		t.Parallel()
		limits := targz.DefaultLimits()
		limits.MaxMemberCount = 2

		archive := createArchive(t, map[string]string{
			"a.txt": "aaa",
			"b.txt": "bbb",
			"c.txt": "ccc",
		})
		_, err := targz.ExtractToFilesWithLimits(ctx, bytes.NewReader(archive), limits)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "too many members")
	})

	t.Run("per-member size", func(t *testing.T) {
		t.Parallel()
		limits := targz.DefaultLimits()
		limits.MaxMemberSize = 16

		archive := createArchive(t, map[string]string{
			"big.txt": strings.Repeat("x", 100),
		})
		_, err := targz.ExtractToFilesWithLimits(ctx, bytes.NewReader(archive), limits)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "exceeds per-file limit")
	})

	t.Run("total size", func(t *testing.T) {
		t.Parallel()
		limits := targz.DefaultLimits()
		limits.MaxMemberSize = 1024
		limits.MaxTotalSize = 10

		archive := createArchive(t, map[string]string{
			"a.txt": strings.Repeat("a", 8),
			"b.txt": strings.Repeat("b", 8),
		})
		_, err := targz.ExtractToFilesWithLimits(ctx, bytes.NewReader(archive), limits)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "exceeds limit")
	})
}

func TestExtractToFiles_GivesEachFileItsOwnBuffer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// The same content in two members must not share a buffer: the cached map
	// is only safe while callers treat the content as immutable, and one aliased
	// write would corrupt the other member.
	archive := createArchive(t, map[string]string{
		"a.txt": "shared-content",
		"b.txt": "shared-content",
	})

	files, err := targz.ExtractToFiles(ctx, bytes.NewReader(archive))
	require.NoError(t, err)
	require.Len(t, files, 2)
	assert.NotSame(t, &files["a.txt"][0], &files["b.txt"][0])

	files["a.txt"][0] = 'X'
	assert.Equal(t, "shared-content", string(files["b.txt"]))
}
