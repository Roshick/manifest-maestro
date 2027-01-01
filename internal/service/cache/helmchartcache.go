package cache

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	aucache "github.com/Roshick/go-autumn-synchronization/cache"
	aulogging "github.com/StephanHCB/go-autumn-logging"

	openapi "github.com/Roshick/manifest-maestro-api"
	"github.com/Roshick/manifest-maestro/internal/repository/helmremote"
	"github.com/Roshick/manifest-maestro/internal/utils"
	"github.com/Roshick/manifest-maestro/pkg/filesystem"
	"github.com/Roshick/manifest-maestro/pkg/targz"
)

const (
	// HTTP chart keys include a content digest, so cached chart content is immutable.
	helmChartRetention = 15 * time.Minute
	// OCI chart tags can move to different content, so they use a shorter retention.
	ociChartRetention = 5 * time.Minute
)

type HelmChartRemote interface {
	GetChart(context.Context, *url.URL) ([]byte, error)
}

type HelmChartCache struct {
	helmRemote     HelmChartRemote
	helmIndexCache *HelmIndexCache
	chartCache     aucache.Cache[[]byte]
	// filesCache holds the expanded chart files (member path to content) per
	// chart, so a cache hit does not pay gzip decompression and tar parsing
	// again. Cached values are immutable by contract: they are built once
	// during extraction and only ever read; callers materialize them into
	// per-request filesystems, which copy the content on write.
	filesCache aucache.Cache[map[string][]byte]
}

func NewHelmChartCache(
	helmRemote HelmChartRemote,
	helmIndexCache *HelmIndexCache,
	chartCache aucache.Cache[[]byte],
	filesCache aucache.Cache[map[string][]byte],
) *HelmChartCache {
	return &HelmChartCache{
		helmRemote:     helmRemote,
		helmIndexCache: helmIndexCache,
		chartCache:     chartCache,
		filesCache:     filesCache,
	}
}

// chartResolution identifies where a chart lives and under which cache key
// its tarball and expanded files are stored.
type chartResolution struct {
	chartURL  *url.URL
	cacheKey  string
	retention time.Duration
}

func (c *HelmChartCache) RetrieveChart(
	ctx context.Context,
	chartReference openapi.HelmChartRepositoryChartReference,
) ([]byte, error) {
	resolution, err := c.resolveChart(ctx, chartReference)
	if err != nil {
		return nil, err
	}
	return c.retrieveChart(ctx, resolution.chartURL, resolution.cacheKey, resolution.retention)
}

// RetrieveChartToFileSystem materializes the chart of the given reference
// into a fresh filesystem. Expanded files are served from the files cache
// when possible, so repeated requests do not decompress and unpack the
// tarball again. The filesystem receives copies of the cached content, so
// callers may modify it without affecting the cache or other requests.
func (c *HelmChartCache) RetrieveChartToFileSystem(
	ctx context.Context,
	chartReference openapi.HelmChartRepositoryChartReference,
	fileSystem *filesystem.FileSystem,
) error {
	resolution, err := c.resolveChart(ctx, chartReference)
	if err != nil {
		return err
	}

	files, err := c.filesCache.GetOrSet(
		ctx,
		resolution.cacheKey,
		func(loadCtx context.Context) (map[string][]byte, error) {
			tarball, tarballErr := c.retrieveChart(
				loadCtx,
				resolution.chartURL,
				resolution.cacheKey,
				resolution.retention,
			)
			if tarballErr != nil {
				return nil, tarballErr
			}
			return targz.ExtractToFiles(loadCtx, bytes.NewReader(tarball))
		},
		resolution.retention,
	)
	if err != nil {
		return err
	}
	if files == nil {
		return fmt.Errorf("cache returned no helm chart files for key '%s'", resolution.cacheKey)
	}

	// kyaml copies content when creating a file, so the cached byte slices are
	// never aliased by the filesystem and request-side modifications cannot
	// reach the cache.
	for name, content := range *files {
		if err = fileSystem.WriteFile(fileSystem.Join(fileSystem.Root, name), content); err != nil {
			return err
		}
	}
	return nil
}

// resolveChart maps a chart reference to its remote URL and cache identity
// without fetching the chart itself.
func (c *HelmChartCache) resolveChart(
	ctx context.Context,
	chartReference openapi.HelmChartRepositoryChartReference,
) (chartResolution, error) {
	if strings.HasPrefix(chartReference.RepositoryURL, "https://") ||
		strings.HasPrefix(chartReference.RepositoryURL, "http://") {
		return c.resolveChartViaHTTP(ctx, chartReference)
	} else if strings.HasPrefix(
		chartReference.RepositoryURL,
		"oci://",
	) {
		return c.resolveChartViaOCI(chartReference)
	}
	return chartResolution{}, NewInvalidHelmRepositoryURLError(chartReference.RepositoryURL)
}

func (c *HelmChartCache) resolveChartViaOCI(
	chartReference openapi.HelmChartRepositoryChartReference,
) (chartResolution, error) {
	//nolint:gosec // url.JoinPath builds an http(s) URL, not a filesystem path; traversal elements are cleaned by the url package
	chartURL, err := url.JoinPath(chartReference.RepositoryURL, chartReference.ChartName)
	if err != nil {
		return chartResolution{}, NewInvalidHelmRepositoryURLErrorWithCause(chartReference.RepositoryURL, err)
	}

	parsedURL, err := url.Parse(chartURL)
	if err != nil {
		return chartResolution{}, NewInvalidHelmRepositoryURLErrorWithCause(chartReference.RepositoryURL, err)
	}

	if chartReference.ChartVersion != nil {
		parsedURL.Path = fmt.Sprintf("%s:%s", parsedURL.Path, *chartReference.ChartVersion)
	}

	return chartResolution{
		chartURL:  parsedURL,
		cacheKey:  parsedURL.String(),
		retention: ociChartRetention,
	}, nil
}

func (c *HelmChartCache) resolveChartViaHTTP(
	ctx context.Context,
	chartReference openapi.HelmChartRepositoryChartReference,
) (chartResolution, error) {
	index, err := c.helmIndexCache.RetrieveIndex(ctx, chartReference.RepositoryURL)
	if err != nil {
		return chartResolution{}, err
	}

	chartVersion := utils.DefaultIfNil(chartReference.ChartVersion, "")
	chartEntry, err := index.Get(chartReference.ChartName, chartVersion)
	if err != nil || len(chartEntry.URLs) == 0 {
		return chartResolution{}, helmremote.NewRepositoryChartNotFoundError(
			chartReference.RepositoryURL,
			chartReference.ChartName,
			chartVersion,
		)
	}

	chartURL := chartEntry.URLs[0]
	// no protocol => url is relative
	if !strings.Contains(chartURL, "://") {
		//nolint:gosec // url.JoinPath builds an http(s) URL, not a filesystem path; traversal elements are cleaned by the url package
		chartURL, err = url.JoinPath(chartReference.RepositoryURL, chartURL)
		if err != nil {
			// The chart URL came from the index content served by the
			// repository, so a broken URL is invalid upstream content (502),
			// not bad client input.
			return chartResolution{}, NewInvalidHelmIndexError(chartReference.RepositoryURL, err)
		}
	}

	parsedURL, err := url.Parse(chartURL)
	if err != nil {
		// Same as above: a malformed chart URL in the index is an upstream
		// content failure.
		return chartResolution{}, NewInvalidHelmIndexError(chartReference.RepositoryURL, err)
	}

	return chartResolution{
		chartURL:  parsedURL,
		cacheKey:  c.cacheKey(parsedURL, chartEntry.Digest),
		retention: helmChartRetention,
	}, nil
}

func (c *HelmChartCache) retrieveChart(
	ctx context.Context,
	chartURL *url.URL,
	cacheKey string,
	retention time.Duration,
) ([]byte, error) {
	chartBytes, err := c.chartCache.GetOrSet(ctx, cacheKey, func(loadCtx context.Context) ([]byte, error) {
		aulogging.Logger.Ctx(loadCtx).
			Info().
			Printf("cache miss for helm chart with key '%s', retrieving from remote", cacheKey)
		return c.helmRemote.GetChart(loadCtx, chartURL)
	}, retention)
	if err != nil {
		return nil, err
	}
	if chartBytes == nil {
		return nil, fmt.Errorf("cache returned no helm chart for key '%s'", cacheKey)
	}
	aulogging.Logger.Ctx(ctx).Debug().Printf("retrieved helm chart from cache with key '%s'", cacheKey)
	return *chartBytes, nil
}

func (c *HelmChartCache) cacheKey(chartURL *url.URL, digest string) string {
	return fmt.Sprintf("%s|%s", chartURL.String(), digest)
}
