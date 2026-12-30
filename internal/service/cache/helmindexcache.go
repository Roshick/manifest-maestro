package cache

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"time"

	aucache "github.com/Roshick/go-autumn-synchronization/cache"
	aulogging "github.com/StephanHCB/go-autumn-logging"
	"helm.sh/helm/v4/pkg/repo/v1"
	"sigs.k8s.io/yaml"
)

const (
	// helmIndexRetention periodically refreshes repository metadata.
	helmIndexRetention = 15 * time.Minute
)

type HelmIndexRemote interface {
	GetIndex(context.Context, url.URL) ([]byte, error)
}

type HelmIndexCache struct {
	helmRemote HelmIndexRemote
	indexCache aucache.Cache[[]byte]
}

func NewHelmIndexCache(helmRemote HelmIndexRemote, indexCache aucache.Cache[[]byte]) *HelmIndexCache {
	return &HelmIndexCache{
		helmRemote: helmRemote,
		indexCache: indexCache,
	}
}

func (c *HelmIndexCache) RetrieveIndex(ctx context.Context, repositoryURL string) (*repo.IndexFile, error) {
	parsedURL, err := url.Parse(repositoryURL)
	if err != nil {
		return nil, NewInvalidHelmRepositoryURLErrorWithCause(repositoryURL, err)
	}

	cacheKey := c.cacheKey(parsedURL)
	indexBytes, err := c.indexCache.GetOrSet(ctx, cacheKey, func(loadCtx context.Context) ([]byte, error) {
		aulogging.Logger.Ctx(loadCtx).
			Info().
			Printf("cache miss for helm repository index with key '%s', retrieving from remote", cacheKey)
		return c.helmRemote.GetIndex(loadCtx, *parsedURL)
	}, helmIndexRetention)
	if err != nil {
		return nil, err
	}
	if indexBytes == nil {
		return nil, fmt.Errorf("cache returned no helm repository index for key '%s'", cacheKey)
	}
	aulogging.Logger.Ctx(ctx).Debug().Printf("retrieved helm repository index from cache with key '%s'", cacheKey)
	index, err := c.parseIndex(*indexBytes)
	if err != nil {
		// The remote served an index we cannot use: an upstream content
		// failure (502), not a client error.
		return nil, NewInvalidHelmIndexError(repositoryURL, err)
	}
	return index, nil
}

func (c *HelmIndexCache) cacheKey(repositoryURL *url.URL) string {
	return repositoryURL.String()
}

func (c *HelmIndexCache) parseIndex(data []byte) (*repo.IndexFile, error) {
	index := &repo.IndexFile{}

	if len(data) == 0 {
		return nil, repo.ErrEmptyIndexYaml
	}
	if json.Valid(data) {
		if err := json.Unmarshal(data, index); err != nil {
			return nil, err
		}
	} else {
		if err := yaml.UnmarshalStrict(data, index); err != nil {
			return nil, err
		}
	}
	if index.APIVersion == "" {
		return index, repo.ErrNoAPIVersion
	}

	for name, cvs := range index.Entries {
		for idx := len(cvs) - 1; idx >= 0; idx-- {
			if cvs[idx] == nil {
				cvs = append(cvs[:idx], cvs[idx+1:]...)
				continue
			}
			if cvs[idx].APIVersion == "" {
				cvs[idx].APIVersion = repo.APIVersionV1
			}
			if err := cvs[idx].Validate(); err != nil {
				cvs = append(cvs[:idx], cvs[idx+1:]...)
			}
		}
		index.Entries[name] = cvs
	}
	index.SortEntries()

	return index, nil
}
