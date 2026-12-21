package helm

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	aulogging "github.com/StephanHCB/go-autumn-logging"
	"golang.org/x/sync/errgroup"
	"helm.sh/helm/v4/pkg/chart/loader/archive"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	"helm.sh/helm/v4/pkg/ignore"

	openapi "github.com/Roshick/manifest-maestro-api"
	"github.com/Roshick/manifest-maestro/internal/service/cache"
	"github.com/Roshick/manifest-maestro/internal/utils"
	"github.com/Roshick/manifest-maestro/pkg/filesystem"
)

const (
	chartsDir = "charts"
)

type ChartProvider struct {
	helmChartCache     *cache.HelmChartCache
	gitRepositoryCache *cache.GitRepositoryCache
}

func NewChartProvider(
	helmChartCache *cache.HelmChartCache,
	gitRepositoryCache *cache.GitRepositoryCache,
) *ChartProvider {
	return &ChartProvider{
		helmChartCache:     helmChartCache,
		gitRepositoryCache: gitRepositoryCache,
	}
}

func (p *ChartProvider) GetHelmChart(
	ctx context.Context,
	abstractReference openapi.HelmChartReference,
) (*Chart, error) {
	if reference := abstractReference.HelmChartRepositoryChartReference; reference != nil {
		return p.getHelmChartFromHelmRepositoryChartReference(ctx, *reference)
	}
	if reference := abstractReference.GitRepositoryPathReference; reference != nil {
		return p.getHelmChartFromGitRepositoryPathReference(ctx, *reference)
	}
	return nil, NewChartReferenceInvalidError()
}

func (p *ChartProvider) getHelmChartFromGitRepositoryPathReference(
	ctx context.Context,
	reference openapi.GitRepositoryPathReference,
) (*Chart, error) {
	fileSystem := filesystem.New()

	targetPath := fileSystem.Root
	if !utils.IsEmpty(reference.Path) {
		if fileSystem.IsAbs(*reference.Path) {
			return nil, fmt.Errorf("git source path cannot be absolute")
		}
		// Reject traversal segments so the path cannot reference anything
		// outside the requested subdirectory (same rule as targz's
		// rejectUnsafeMember).
		if slices.Contains(strings.Split(filepath.ToSlash(*reference.Path), "/"), "..") {
			return nil, fmt.Errorf("git source path cannot contain '..' segments: path traversal is not allowed")
		}
		targetPath = fileSystem.Join(targetPath, *reference.Path)
	}

	err := p.gitRepositoryCache.RetrieveRepositoryToFileSystem(
		ctx,
		reference.RepositoryURL,
		reference.Reference,
		fileSystem,
	)
	if err != nil {
		return nil, err
	}

	helmChart, err := p.buildChart(ctx, fileSystem, targetPath)
	if err != nil {
		return nil, NewChartBuildError(err)
	}
	return helmChart, nil
}

func (p *ChartProvider) getHelmChartFromHelmRepositoryChartReference(
	ctx context.Context,
	reference openapi.HelmChartRepositoryChartReference,
) (*Chart, error) {
	fileSystem := filesystem.New()

	err := p.helmChartCache.RetrieveChartToFileSystem(ctx, reference, fileSystem)
	if err != nil {
		return nil, err
	}

	targetPath := fileSystem.Join(fileSystem.Root, reference.ChartName)
	helmChart, err := p.buildChart(ctx, fileSystem, targetPath)
	if err != nil {
		return nil, NewChartBuildError(err)
	}
	return helmChart, nil
}

func (p *ChartProvider) buildChart(
	ctx context.Context,
	fileSystem *filesystem.FileSystem,
	targetPath string,
) (*Chart, error) {
	aulogging.Logger.Ctx(ctx).Info().Printf("building chart at %s", targetPath)

	helmChart, err := p.loadChart(ctx, fileSystem, targetPath)
	if err != nil {
		return nil, err
	}

	chartsPath := fileSystem.Join(targetPath, chartsDir)
	if err = fileSystem.MkdirAll(chartsPath); err != nil {
		return nil, err
	}

	// First pass: resolve local dependencies and identify remote ones to fetch in parallel.
	resolvedDeps, remoteDeps, err := p.resolveLocalDependencies(ctx, fileSystem, helmChart, targetPath, chartsPath)
	if err != nil {
		return nil, err
	}

	// Second pass: fetch all remote dependencies in parallel.
	if len(remoteDeps) > 0 {
		g, gCtx := errgroup.WithContext(ctx)
		var mu sync.Mutex
		for _, rd := range remoteDeps {
			dep := rd
			g.Go(func() error {
				dependencyChart, innerErr := p.fetchRemoteDependency(gCtx, dep.dependency)
				if innerErr != nil {
					return innerErr
				}
				mu.Lock()
				resolvedDeps[dep.index] = dependencyChart
				mu.Unlock()
				return nil
			})
		}
		if err = g.Wait(); err != nil {
			return nil, err
		}
	}

	// Add dependencies in order.
	for _, depChart := range resolvedDeps {
		if depChart != nil {
			helmChart.AddDependency(depChart)
		}
	}

	return &Chart{
		chart:      helmChart,
		fileSystem: fileSystem,
		targetPath: targetPath,
	}, nil
}

// resolveLocalDependencyPath resolves the single local candidate path for a
// dependency: an explicit file:// repository path, a packaged chart tarball,
// or an extracted chart directory. An empty result means no local candidate
// exists, so the dependency must be fetched remotely.
func resolveLocalDependencyPath(
	fileSystem *filesystem.FileSystem,
	targetPath string,
	chartsPath string,
	dependency *chart.Dependency,
) string {
	if localPath, isFile := strings.CutPrefix(dependency.Repository, "file://"); isFile {
		return fileSystem.Join(targetPath, localPath)
	}
	tarball := fileSystem.Join(chartsPath, fmt.Sprintf("%s-%s.tgz", dependency.Name, dependency.Version))
	if fileSystem.Exists(tarball) {
		return tarball
	}
	chartDir := fileSystem.Join(chartsPath, dependency.Name)
	if fileSystem.Exists(chartDir) {
		return chartDir
	}
	return ""
}

// fetchRemoteDependency retrieves the chart tarball for a dependency from the
// helm chart cache and decompresses it. A single BudgetedReader is shared with
// nested subcharts so helm's cumulative decompression limits
// (decompression-bomb protection) apply to the whole dependency tree,
// matching what loader.LoadArchive enforces internally.
func (p *ChartProvider) fetchRemoteDependency(
	ctx context.Context,
	dependency *chart.Dependency,
) (*chart.Chart, error) {
	chartBytes, err := p.helmChartCache.RetrieveChart(ctx, openapi.HelmChartRepositoryChartReference{
		RepositoryURL: dependency.Repository,
		ChartName:     dependency.Name,
		ChartVersion:  new(dependency.Version),
	})
	if err != nil {
		return nil, err
	}
	// Decompress the cached tarball exactly once: walk the gzip/tar stream
	// into memory with helm's own loader and feed the resulting files back
	// into the chart loader.
	budget := archive.NewBudgetedReader(archive.MaxDecompressedChartSize, archive.MaxChartTarEntryCount)
	files, err := archive.LoadArchiveFilesWithBudget(bytes.NewReader(chartBytes), budget)
	if err != nil {
		return nil, err
	}
	return loader.LoadFilesWithBudget(files, budget)
}

// remoteDep remembers where a dependency must be placed and which dependency
// it came from, so the parallel fetch can fill the right slot afterwards.
type remoteDep struct {
	index      int
	dependency *chart.Dependency
}

// resolveLocalDependencies resolves the local dependencies of a chart: for
// each dependency it validates the metadata and tries the local candidate
// paths first. Dependencies without a matching local chart are returned as
// remoteDep entries to be fetched in parallel by the caller.
func (p *ChartProvider) resolveLocalDependencies(
	ctx context.Context,
	fileSystem *filesystem.FileSystem,
	helmChart *chart.Chart,
	targetPath string,
	chartsPath string,
) ([]*chart.Chart, []remoteDep, error) {
	resolvedDeps := make([]*chart.Chart, len(helmChart.Metadata.Dependencies))
	var remoteDeps []remoteDep

	for i, dependency := range helmChart.Metadata.Dependencies {
		if err := dependency.Validate(); err != nil {
			return nil, nil, err
		}

		candidatePath := resolveLocalDependencyPath(fileSystem, targetPath, chartsPath, dependency)
		if candidatePath != "" {
			dependencyChart, innerErr := p.loadChart(ctx, fileSystem, candidatePath)
			if innerErr != nil {
				return nil, nil, innerErr
			}
			if dependencyChart.Metadata.Version == dependency.Version {
				resolvedDeps[i] = dependencyChart
				continue
			}
		}
		remoteDeps = append(remoteDeps, remoteDep{index: i, dependency: dependency})
	}

	return resolvedDeps, remoteDeps, nil
}

func (p *ChartProvider) loadChart(
	ctx context.Context,
	fileSystem *filesystem.FileSystem,
	targetPath string,
) (*chart.Chart, error) {
	rules, err := parseHelmIgnore(ctx, fileSystem, targetPath)
	if err != nil {
		return nil, err
	}

	files, err := collectChartFiles(fileSystem, targetPath, rules)
	if err != nil {
		return nil, err
	}

	return loader.LoadFiles(files)
}

// parseHelmIgnore parses the chart's .helmignore file, falling back to
// helm's default ignore rules when no ignore file exists. The default
// rules are always added on top of an explicit ignore file.
func parseHelmIgnore(
	ctx context.Context,
	fileSystem *filesystem.FileSystem,
	targetPath string,
) (*ignore.Rules, error) {
	rules := ignore.Empty()
	ignoreFilePath := fileSystem.Join(targetPath, ignore.HelmIgnore)
	if fileSystem.Exists(ignoreFilePath) {
		ignoreFile, err := fileSystem.Open(ignoreFilePath)
		if err != nil {
			return nil, err
		}
		defer func() {
			if innerErr := ignoreFile.Close(); innerErr != nil {
				aulogging.Logger.Ctx(ctx).Warn().WithErr(innerErr).Printf("failed to close '%s'", ignoreFilePath)
			}
		}()
		rules, err = ignore.Parse(ignoreFile)
		if err != nil {
			return nil, err
		}
	}
	rules.AddDefaults()

	return rules, nil
}

// collectChartFiles walks the chart directory and reads every regular,
// non-ignored file into memory, ready to be handed to helm's chart loader.
func collectChartFiles(
	fileSystem *filesystem.FileSystem,
	targetPath string,
	rules *ignore.Rules,
) ([]*archive.BufferedFile, error) {
	files := make([]*archive.BufferedFile, 0)
	walk := func(filePath string, fileInfo fs.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !fileInfo.Mode().IsRegular() {
			return fmt.Errorf("cannot load irregular file '%s'", filePath)
		}

		newFilePath := strings.TrimPrefix(filePath, targetPath)
		newFilePath = strings.TrimPrefix(newFilePath, fileSystem.Separator)
		if newFilePath == "" {
			return nil
		}

		if fileInfo.IsDir() {
			if rules.Ignore(newFilePath, fileInfo) {
				return fileSystem.SkipDir()
			}
			return nil
		}
		if rules.Ignore(newFilePath, fileInfo) {
			return nil
		}

		data, err := fileSystem.ReadFile(filePath)
		if err != nil {
			return fmt.Errorf("error reading %s: %w", newFilePath, err)
		}
		files = append(files, &archive.BufferedFile{Name: filepath.ToSlash(newFilePath), Data: data})
		return nil
	}

	if err := fileSystem.Walk(targetPath, walk); err != nil {
		return nil, err
	}

	return files, nil
}
