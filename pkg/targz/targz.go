package targz

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-git/go-billy/v5"

	"github.com/Roshick/manifest-maestro/pkg/filesystem"

	aulogging "github.com/StephanHCB/go-autumn-logging"
)

func Compress(
	ctx context.Context,
	fileSystem *filesystem.FileSystem,
	sourcePath string,
	targetSubPath string,
	targetWriter io.Writer,
) error {
	if !fileSystem.Exists(sourcePath) {
		return fmt.Errorf("file at '%s' does not exist", sourcePath)
	}

	gzw := gzip.NewWriter(targetWriter)
	defer func() {
		if err := gzw.Close(); err != nil {
			aulogging.Logger.Ctx(ctx).Warn().WithErr(err).Printf("failed to close gzip writer for '%s'", sourcePath)
		}
	}()
	tw := tar.NewWriter(gzw)
	defer func() {
		if err := tw.Close(); err != nil {
			aulogging.Logger.Ctx(ctx).Warn().WithErr(err).Printf("failed to close tar writer for '%s'", sourcePath)
		}
	}()

	return fileSystem.Walk(sourcePath, func(filePath string, fileInfo fs.FileInfo, err error) error {
		if err != nil {
			return err
		}
		return compressFileEntry(ctx, fileSystem, tw, sourcePath, targetSubPath, filePath, fileInfo)
	})
}

// compressFileEntry writes a single regular file from the walked tree into the tar stream.
func compressFileEntry(
	ctx context.Context,
	fileSystem *filesystem.FileSystem,
	tw *tar.Writer,
	sourcePath string,
	targetSubPath string,
	filePath string,
	fileInfo fs.FileInfo,
) error {
	if !fileInfo.Mode().IsRegular() {
		return fmt.Errorf("cannot compress irregular file '%s'", filePath)
	}
	if fileInfo.IsDir() {
		return nil
	}

	header, err := tar.FileInfoHeader(fileInfo, fileInfo.Name())
	if err != nil {
		return err
	}
	header.Name = strings.TrimPrefix(filePath, sourcePath)
	header.Name = strings.TrimPrefix(header.Name, fileSystem.Separator)
	header.Name = fileSystem.Join(targetSubPath, header.Name)
	if err = tw.WriteHeader(header); err != nil {
		return err
	}

	file, err := fileSystem.Open(filePath)
	if err != nil {
		return err
	}
	if _, err = io.Copy(tw, file); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		aulogging.Logger.Ctx(ctx).Warn().WithErr(err).Printf("failed to close '%s'", filePath)
	}
	return nil
}

const (
	// defaultMaxMemberCount caps the number of entries in a single archive.
	defaultMaxMemberCount = 10000
	// defaultMaxMemberSize caps the decompressed size of a single entry.
	defaultMaxMemberSize = 32 << 20 // 32 MiB
	// defaultMaxTotalSize caps the total decompressed size of an archive.
	defaultMaxTotalSize = 256 << 20 // 256 MiB
)

// Limits applied while extracting an archive to bound the memory a single
// (possibly compressed) archive can expand into.
type Limits struct {
	// MaxMemberCount caps the number of entries in a single archive.
	MaxMemberCount int
	// MaxMemberSize caps the decompressed size of a single archive entry.
	MaxMemberSize int64
	// MaxTotalSize caps the total decompressed size of a single archive.
	MaxTotalSize int64
}

// DefaultLimits returns the limits Extract and CheckLimits enforce.
func DefaultLimits() Limits {
	return Limits{
		MaxMemberCount: defaultMaxMemberCount,
		MaxMemberSize:  defaultMaxMemberSize,
		MaxTotalSize:   defaultMaxTotalSize,
	}
}

// Extract extracts a gzip-compressed tar archive from sourceReader into
// targetPath using DefaultLimits.
func Extract(ctx context.Context, fileSystem *filesystem.FileSystem, sourceReader io.Reader, targetPath string) error {
	return ExtractWithLimits(ctx, fileSystem, sourceReader, targetPath, DefaultLimits())
}

// ExtractWithLimits extracts a gzip-compressed tar archive from sourceReader
// into targetPath, enforcing the given decompression limits.
func ExtractWithLimits(
	ctx context.Context,
	fileSystem *filesystem.FileSystem,
	sourceReader io.Reader,
	targetPath string,
	limits Limits,
) error {
	if err := fileSystem.MkdirAll(targetPath); err != nil {
		return err
	}

	gzr, err := gzip.NewReader(sourceReader)
	if err != nil {
		return err
	}
	defer func() {
		if innerErr := gzr.Close(); innerErr != nil {
			aulogging.Logger.Ctx(ctx).Warn().WithErr(innerErr).Printf("failed to close gzip reader")
		}
	}()
	tr := tar.NewReader(gzr)

	var buf []byte
	var memberCount int
	var totalSize int64
	for {
		header, innerErr := tr.Next()
		if errors.Is(innerErr, io.EOF) {
			break
		}
		if innerErr != nil {
			return innerErr
		}

		if err = rejectUnsafeMember(header.Name); err != nil {
			return err
		}

		memberCount++
		if memberCount > limits.MaxMemberCount {
			return fmt.Errorf(
				"failed to extract archive from '%s': too many members (limit %d)",
				targetPath,
				limits.MaxMemberCount,
			)
		}

		filePath, innerErr := joinedTargetPath(fileSystem, targetPath, header.Name)
		if innerErr != nil {
			return innerErr
		}
		switch header.Typeflag {
		case tar.TypeDir:
			continue
		case tar.TypeReg:
			totalSize, buf, innerErr = admitRegular(
				fileSystem, tr, header, filePath, targetPath, limits, totalSize, buf,
			)
			if innerErr != nil {
				return innerErr
			}
		default:
			return fmt.Errorf("failed to extract file '%s' of unsupported type from '%s'", header.Name, targetPath)
		}
	}

	return nil
}

// ExtractToFiles reads a gzip-compressed tar archive from sourceReader and
// returns its regular files as a map from member name to content, applying the
// same safety limits and tar-slip checks as Extract. Each file gets its own
// buffer, so the returned map can be cached and reused as long as callers
// treat the content as immutable.
func ExtractToFiles(ctx context.Context, sourceReader io.Reader) (map[string][]byte, error) {
	return ExtractToFilesWithLimits(ctx, sourceReader, DefaultLimits())
}

// ExtractToFilesWithLimits reads a gzip-compressed tar archive from
// sourceReader into a map from member name to content, enforcing the given
// decompression limits.
func ExtractToFilesWithLimits(
	_ context.Context,
	sourceReader io.Reader,
	limits Limits,
) (map[string][]byte, error) {
	gzr, err := gzip.NewReader(sourceReader)
	if err != nil {
		return nil, err
	}
	// gzip.Reader.Close never fails for a reader-only stream.
	defer func() { _ = gzr.Close() }()
	tr := tar.NewReader(gzr)

	files := make(map[string][]byte)
	var memberCount int
	var totalSize int64
	for {
		header, innerErr := tr.Next()
		if errors.Is(innerErr, io.EOF) {
			break
		}
		if innerErr != nil {
			return nil, innerErr
		}

		if err = rejectUnsafeMember(header.Name); err != nil {
			return nil, err
		}

		memberCount++
		if memberCount > limits.MaxMemberCount {
			return nil, fmt.Errorf(
				"failed to read archive: too many members (limit %d)",
				limits.MaxMemberCount,
			)
		}
		if header.Typeflag == tar.TypeDir {
			continue
		}
		if header.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("failed to read file '%s' of unsupported type from archive", header.Name)
		}

		if header.Size > limits.MaxMemberSize {
			return nil, fmt.Errorf(
				"failed to read archive: file '%s' decompressed size %d exceeds per-file limit %d",
				header.Name, header.Size, limits.MaxMemberSize,
			)
		}
		totalSize += header.Size
		if totalSize > limits.MaxTotalSize {
			return nil, fmt.Errorf(
				"failed to read archive: total decompressed size %d exceeds limit %d",
				totalSize, limits.MaxTotalSize,
			)
		}

		content := make([]byte, header.Size)
		if _, innerErr = io.ReadFull(tr, content); innerErr != nil {
			return nil, innerErr
		}
		files[header.Name] = content
	}

	return files, nil
}

// joinedTargetPath joins a tar member name onto the extraction target path and
// verifies the result stays inside the target directory. It returns the joined
// path, or an error when the member would escape the target directory
// (defense in depth against tar-slip).
func joinedTargetPath(fileSystem *filesystem.FileSystem, targetPath string, name string) (string, error) {
	filePath := fileSystem.Join(targetPath, name)
	if filePath != targetPath &&
		!strings.HasPrefix(filePath, strings.TrimSuffix(targetPath, fileSystem.Separator)+fileSystem.Separator) {
		return filePath, fmt.Errorf(
			"failed to extract file '%s': path escapes target directory '%s'",
			name,
			targetPath,
		)
	}
	return filePath, nil
}

// admitRegular checks the per-member and total decompressed size limits for a
// regular tar entry and writes it to filePath. It returns the updated total
// decompressed size and the reusable buffer so the caller can keep accounting
// across entries without duplicating the limit logic.
func admitRegular(
	fileSystem *filesystem.FileSystem,
	tr *tar.Reader,
	header *tar.Header,
	filePath string,
	targetPath string,
	limits Limits,
	totalSize int64,
	buf []byte,
) (int64, []byte, error) {
	if header.Size > limits.MaxMemberSize {
		return totalSize, buf, fmt.Errorf(
			"failed to extract file '%s': decompressed size %d exceeds per-file limit %d",
			header.Name, header.Size, limits.MaxMemberSize,
		)
	}
	totalSize += header.Size
	if totalSize > limits.MaxTotalSize {
		return totalSize, buf, fmt.Errorf(
			"failed to extract archive from '%s': total decompressed size %d exceeds limit %d",
			targetPath, totalSize, limits.MaxTotalSize,
		)
	}
	var extractErr error
	buf, extractErr = extractRegularFile(fileSystem, tr, header.Size, filePath, buf)
	return totalSize, buf, extractErr
}

// CheckLimits reads through a gzip-compressed tar archive without extracting
// anything and applies the same member-count, per-member-size and total-size
// limits as Extract. Callers that hand an archive to another extractor (e.g.
// helm's loader.LoadArchive) can validate it beforehand so a decompression
// bomb cannot expand into gigabytes of memory.
func CheckLimits(ctx context.Context, sourceReader io.Reader) error {
	return CheckLimitsWith(ctx, sourceReader, DefaultLimits())
}

// CheckLimitsWith reads through a gzip-compressed tar archive without
// extracting anything and applies the given member-count, per-member-size and
// total-size limits.
func CheckLimitsWith(ctx context.Context, sourceReader io.Reader, limits Limits) error {
	gzr, err := gzip.NewReader(sourceReader)
	if err != nil {
		return err
	}
	defer func() {
		if innerErr := gzr.Close(); innerErr != nil {
			aulogging.Logger.Ctx(ctx).Warn().WithErr(innerErr).Printf("failed to close gzip reader")
		}
	}()
	tr := tar.NewReader(gzr)

	var memberCount int
	var totalSize int64
	for {
		header, innerErr := tr.Next()
		if errors.Is(innerErr, io.EOF) {
			break
		}
		if innerErr != nil {
			return innerErr
		}

		memberCount++
		if memberCount > limits.MaxMemberCount {
			return fmt.Errorf("failed to check archive: too many members (limit %d)", limits.MaxMemberCount)
		}
		if header.Typeflag == tar.TypeReg {
			if header.Size > limits.MaxMemberSize {
				return fmt.Errorf(
					"failed to check archive: file '%s' decompressed size %d exceeds per-file limit %d",
					header.Name, header.Size, limits.MaxMemberSize,
				)
			}
			totalSize += header.Size
			if totalSize > limits.MaxTotalSize {
				return fmt.Errorf(
					"failed to check archive: total decompressed size %d exceeds limit %d",
					totalSize, limits.MaxTotalSize,
				)
			}
		}
	}
	return nil
}

// rejectUnsafeMember rejects tar members whose names try to escape the extraction
// directory. Absolute paths, parent-directory traversals and path-separator oddities
// are refused up front so no caller relies solely on filesystem path cleaning
// (defense in depth against tar-slip).
func rejectUnsafeMember(name string) error {
	if name == "" {
		return fmt.Errorf("failed to extract tar member with empty name")
	}
	if strings.HasPrefix(name, "/") || filepath.IsAbs(name) {
		return fmt.Errorf("failed to extract member '%s': absolute paths are not allowed", name)
	}
	cleaned := path.Clean(name)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return fmt.Errorf("failed to extract member '%s': path traversal is not allowed", name)
	}
	if slices.Contains(strings.Split(cleaned, "/"), "..") {
		return fmt.Errorf("failed to extract member '%s': path traversal is not allowed", name)
	}
	return nil
}

// extractRegularFile reads the current tar entry into buf (grown as needed) and returns it for reuse.
// Reading the exact size and writing once avoids a copy buffer per file and repeated slice growth.
func extractRegularFile(
	fileSystem *filesystem.FileSystem, tr *tar.Reader, size int64, filePath string, buf []byte,
) ([]byte, error) {
	if err := fileSystem.MkdirAll(fileSystem.Dir(filePath)); err != nil {
		return buf, err
	}
	if int64(cap(buf)) < size {
		buf = make([]byte, size)
	}
	buf = buf[:size]
	if _, err := io.ReadFull(tr, buf); err != nil {
		return buf, err
	}
	return buf, fileSystem.WriteFile(filePath, buf)
}

// CompressFromBilly compresses a billy filesystem directly into a tar.gz stream,
// avoiding an intermediate copy to an in-memory filesystem.
func CompressFromBilly(
	ctx context.Context,
	billyFS billy.Filesystem,
	targetWriter io.Writer,
) error {
	gzw := gzip.NewWriter(targetWriter)
	defer func() {
		if err := gzw.Close(); err != nil {
			aulogging.Logger.Ctx(ctx).Warn().WithErr(err).Printf("failed to close gzip writer")
		}
	}()
	tw := tar.NewWriter(gzw)
	defer func() {
		if err := tw.Close(); err != nil {
			aulogging.Logger.Ctx(ctx).Warn().WithErr(err).Printf("failed to close tar writer")
		}
	}()

	return compressBillyDir(ctx, billyFS, tw, "")
}

func compressBillyDir(ctx context.Context, billyFS billy.Filesystem, tw *tar.Writer, currentPath string) error {
	files, err := billyFS.ReadDir(currentPath)
	if err != nil {
		return err
	}

	for _, file := range files {
		filePath := joinBillyPath(currentPath, file.Name())
		if file.IsDir() {
			if innerErr := compressBillyDir(ctx, billyFS, tw, filePath); innerErr != nil {
				return innerErr
			}
			continue
		}
		if innerErr := compressBillyFile(ctx, billyFS, tw, filePath, file); innerErr != nil {
			return innerErr
		}
	}
	return nil
}

// joinBillyPath joins a child entry name onto the current directory path with
// billy's slash separator; an empty current path yields the bare entry name.
func joinBillyPath(currentPath string, name string) string {
	if currentPath == "" {
		return name
	}
	return currentPath + "/" + name
}

// compressBillyFile writes a single regular file from a billy filesystem into
// the tar writer: it builds the tar header, writes it, copies the file contents
// and closes the source, logging (but not failing) a close error.
func compressBillyFile(
	ctx context.Context,
	billyFS billy.Filesystem,
	tw *tar.Writer,
	filePath string,
	fileInfo fs.FileInfo,
) error {
	header, err := tar.FileInfoHeader(fileInfo, fileInfo.Name())
	if err != nil {
		return err
	}
	header.Name = filePath

	if err = tw.WriteHeader(header); err != nil {
		return err
	}

	src, err := billyFS.Open(filePath)
	if err != nil {
		return err
	}
	if _, err = io.Copy(tw, src); err != nil {
		_ = src.Close()
		return err
	}
	if err = src.Close(); err != nil {
		aulogging.Logger.Ctx(ctx).Warn().WithErr(err).Printf("failed to close '%s'", filePath)
	}
	return nil
}
