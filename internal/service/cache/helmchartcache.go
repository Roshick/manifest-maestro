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
}

func NewHelmChartCache(
	helmRemote HelmChartRemote,
	helmIndexCache *HelmIndexCache,
	chartCache aucache.Cache[[]byte],
) *HelmChartCache {
	return &HelmChartCache{
		helmRemote:     helmRemote,
		helmIndexCache: helmIndexCache,
		chartCache:     chartCache,
	}
}

func (c *HelmChartCache) RetrieveChart(
	ctx context.Context,
	chartReference openapi.HelmChartRepositoryChartReference,
) ([]byte, error) {
	if strings.HasPrefix(chartReference.RepositoryURL, "https://") ||
		strings.HasPrefix(chartReference.RepositoryURL, "http://") {
		return c.retrieveHelmChartViaHTTP(ctx, chartReference)
	} else if strings.HasPrefix(
		chartReference.RepositoryURL,
		"oci://",
	) {
		return c.retrieveHelmChartViaOCI(ctx, chartReference)
	}
	return nil, NewInvalidHelmRepositoryURLError(chartReference.RepositoryURL)
}

func (c *HelmChartCache) RetrieveChartToFileSystem(
	ctx context.Context,
	chartReference openapi.HelmChartRepositoryChartReference,
	fileSystem *filesystem.FileSystem,
) error {
	tarball, err := c.RetrieveChart(ctx, chartReference)
	if err != nil {
		return err
	}
	if err = targz.Extract(ctx, fileSystem, bytes.NewBuffer(tarball), fileSystem.Root); err != nil {
		return err
	}
	return nil
}

func (c *HelmChartCache) retrieveHelmChartViaOCI(
	ctx context.Context,
	chartReference openapi.HelmChartRepositoryChartReference,
) ([]byte, error) {
	//nolint:gosec // url.JoinPath builds an http(s) URL, not a filesystem path; traversal elements are cleaned by the url package
	chartURL, err := url.JoinPath(chartReference.RepositoryURL, chartReference.ChartName)
	if err != nil {
		return nil, NewInvalidHelmRepositoryURLErrorWithCause(chartReference.RepositoryURL, err)
	}

	parsedURL, err := url.Parse(chartURL)
	if err != nil {
		return nil, NewInvalidHelmRepositoryURLErrorWithCause(chartReference.RepositoryURL, err)
	}

	if chartReference.ChartVersion != nil {
		parsedURL.Path = fmt.Sprintf("%s:%s", parsedURL.Path, *chartReference.ChartVersion)
	}

	return c.retrieveChart(ctx, parsedURL, parsedURL.String(), ociChartRetention)
}

func (c *HelmChartCache) retrieveHelmChartViaHTTP(
	ctx context.Context,
	chartReference openapi.HelmChartRepositoryChartReference,
) ([]byte, error) {
	index, err := c.helmIndexCache.RetrieveIndex(ctx, chartReference.RepositoryURL)
	if err != nil {
		return nil, err
	}

	chartVersion := utils.DefaultIfNil(chartReference.ChartVersion, "")
	chartEntry, err := index.Get(chartReference.ChartName, chartVersion)
	if err != nil || len(chartEntry.URLs) == 0 {
		return nil, helmremote.NewRepositoryChartNotFoundError(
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
			return nil, NewInvalidHelmIndexError(chartReference.RepositoryURL, err)
		}
	}

	parsedURL, err := url.Parse(chartURL)
	if err != nil {
		// Same as above: a malformed chart URL in the index is an upstream
		// content failure.
		return nil, NewInvalidHelmIndexError(chartReference.RepositoryURL, err)
	}

	return c.retrieveChart(ctx, parsedURL, c.cacheKey(parsedURL, chartEntry.Digest), helmChartRetention)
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
