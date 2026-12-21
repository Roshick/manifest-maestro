package kustomize

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"sigs.k8s.io/kustomize/api/konfig"
	"sigs.k8s.io/kustomize/api/types"

	"github.com/Roshick/manifest-maestro/pkg/filesystem"
)

var urlSchemeRegex = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*://`)

// rejectRemoteReferences ensures that neither the kustomization at rootPath nor any local kustomization
// it includes references remote files or repositories. Kustomize fetches such references with an
// unrestricted HTTP client (or git), which would allow requests to arbitrary, e.g. internal, hosts.
func rejectRemoteReferences(fileSystem *filesystem.FileSystem, rootPath string) error {
	checker := remoteReferenceChecker{
		fileSystem: fileSystem,
		visited:    make(map[string]bool),
	}
	return checker.check(rootPath)
}

// remoteReferenceChecker walks a tree of kustomizations while remembering the
// directories it has already checked.
type remoteReferenceChecker struct {
	fileSystem *filesystem.FileSystem
	visited    map[string]bool
}

func (checker remoteReferenceChecker) check(dir string) error {
	if checker.visited[dir] {
		return nil
	}
	checker.visited[dir] = true

	kustomization, filePath, err := readKustomization(checker.fileSystem, dir)
	if err != nil || kustomization == nil {
		// unreadable kustomizations are reported by kustomize itself
		return nil //nolint:nilerr // see above
	}
	if err = checkRemoteReferences(kustomization, filePath); err != nil {
		return err
	}
	return checker.descendLocalReferences(dir, kustomization, filePath)
}

// checkRemoteReferences reports the first reference kustomize would fetch remotely.
func checkRemoteReferences(k *types.Kustomization, filePath string) error {
	for _, path := range referencedPaths(k) {
		if isRemoteReference(path) {
			return fmt.Errorf(
				"kustomization '%s' references remote location '%s', only local files are supported",
				filePath,
				path,
			)
		}
	}
	return nil
}

// descendLocalReferences checks every local kustomization the given one refers to,
// expanding glob patterns and descending into matched directories.
func (checker remoteReferenceChecker) descendLocalReferences(
	dir string,
	k *types.Kustomization,
	filePath string,
) error {
	for _, path := range localKustomizationPaths(k) {
		subDir := checker.fileSystem.Join(dir, path)
		if checker.fileSystem.IsDir(subDir) {
			if err := checker.check(subDir); err != nil {
				return err
			}
			continue
		}
		if !strings.ContainsAny(path, "*?[") {
			// plain file reference, no kustomization to descend into
			continue
		}
		// the reference is a glob pattern; kustomize resolves it to matching files
		// and directories, so expand it and check every matched directory
		matches, err := globMatches(checker.fileSystem, dir, path)
		if err != nil {
			return fmt.Errorf("failed to expand kustomization reference '%s' in '%s': %w", path, filePath, err)
		}
		for _, match := range matches {
			if !checker.fileSystem.IsDir(match) {
				continue
			}
			if err = checker.check(match); err != nil {
				return err
			}
		}
	}
	return nil
}

// globMatches expands a glob pattern relative to baseDir and returns the matching paths.
// Unlike fileSystem.Glob, directories are included in the result, so nested kustomizations
// below a matched directory are discovered. Patterns may span multiple segments, e.g.
// "overlays/*/nested/*"; non-existing intermediate directories contribute no matches.
func globMatches(fileSystem *filesystem.FileSystem, baseDir, pattern string) ([]string, error) {
	segments := strings.Split(filepath.ToSlash(pattern), "/")
	matches := []string{baseDir}
	for _, segment := range segments {
		if segment == "" || segment == "." {
			continue
		}
		var err error
		matches, err = matchSegment(fileSystem, matches, segment)
		if err != nil {
			return nil, err
		}
		if len(matches) == 0 {
			break
		}
	}
	return matches, nil
}

// matchSegment expands a single glob segment against the entries of every directory in dirs.
func matchSegment(fileSystem *filesystem.FileSystem, dirs []string, segment string) ([]string, error) {
	var next []string
	for _, dir := range dirs {
		entries, err := fileSystem.ReadDir(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		for _, entry := range entries {
			matched, matchErr := filepath.Match(segment, entry)
			if matchErr != nil {
				return nil, matchErr
			}
			if matched {
				next = append(next, fileSystem.Join(dir, entry))
			}
		}
	}
	return next, nil
}

func readKustomization(fileSystem *filesystem.FileSystem, dir string) (*types.Kustomization, string, error) {
	for _, fileName := range konfig.RecognizedKustomizationFileNames() {
		filePath := fileSystem.Join(dir, fileName)
		if !fileSystem.Exists(filePath) || fileSystem.IsDir(filePath) {
			continue
		}
		content, err := fileSystem.ReadFile(filePath)
		if err != nil {
			return nil, filePath, err
		}
		kustomization := &types.Kustomization{}
		if err = kustomization.Unmarshal(content); err != nil {
			return nil, filePath, err
		}
		kustomization.FixKustomization()
		return kustomization, filePath, nil
	}
	return nil, "", nil
}

// localKustomizationPaths returns all entries that may refer to further kustomizations.
func localKustomizationPaths(k *types.Kustomization) []string {
	// Bases is deprecated; readKustomization already folds it into Resources via FixKustomization.
	paths := make([]string, 0, len(k.Resources)+len(k.Components))
	paths = append(paths, k.Resources...)
	return append(paths, k.Components...)
}

// referencedPaths returns all entries of a kustomization that kustomize loads as file or directory.
func referencedPaths(k *types.Kustomization) []string {
	paths := localKustomizationPaths(k)
	paths = append(paths, k.Crds...)
	paths = append(paths, k.Configurations...)
	paths = append(paths, k.Generators...)
	paths = append(paths, k.Transformers...)
	paths = append(paths, k.Validators...)
	// The deprecated patch fields are live on this path: kustomize's production load path
	// (internal/target/kusttarget.go) never calls FixKustomizationPreMarshalling, so they are
	// not folded into Patches. Upstream kustomize reads them the same way with the same
	// suppression, e.g. internal/localizer/localizer.go and internal/target/kusttarget_configplugin.go.
	//nolint:staticcheck // deprecated fields are still read by kustomize and may carry remote references
	for _, patch := range k.PatchesStrategicMerge {
		paths = append(paths, string(patch))
	}
	//nolint:staticcheck // deprecated fields are still read by kustomize and may carry remote references
	for _, patch := range append(k.Patches, k.PatchesJson6902...) {
		paths = append(paths, patch.Path)
	}
	for _, replacement := range k.Replacements {
		paths = append(paths, replacement.Path)
	}
	if path, ok := k.OpenAPI["path"]; ok {
		paths = append(paths, path)
	}
	generatorArgs := make([]types.GeneratorArgs, 0, len(k.ConfigMapGenerator)+len(k.SecretGenerator))
	for _, args := range k.ConfigMapGenerator {
		generatorArgs = append(generatorArgs, args.GeneratorArgs)
	}
	for _, args := range k.SecretGenerator {
		generatorArgs = append(generatorArgs, args.GeneratorArgs)
	}
	for _, args := range generatorArgs {
		for _, source := range args.FileSources {
			// file sources have the form [{key}=]{path}
			if _, path, found := strings.Cut(source, "="); found {
				paths = append(paths, path)
			}
			paths = append(paths, source)
		}
		paths = append(paths, args.EnvSources...)
		paths = append(paths, args.EnvSource)
	}
	return paths
}

// isRemoteReference reports paths that kustomize would fetch via HTTP or clone via git.
func isRemoteReference(path string) bool {
	path = strings.ToLower(strings.TrimSpace(path))
	return urlSchemeRegex.MatchString(path) || strings.HasPrefix(path, "git@") || strings.HasPrefix(path, "git::")
}
