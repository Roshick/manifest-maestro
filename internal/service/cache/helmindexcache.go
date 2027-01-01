package cache

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/Masterminds/semver/v3"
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
	GetIndex(context.Context, *url.URL) ([]byte, error)
}

// IndexEntry is a validated chart version entry of a repository index.
// Entries are immutable once parsed: callers must treat them (and the URL
// slices they carry) as read-only.
type IndexEntry struct {
	Name    string
	Version string
	URLs    []string
	Digest  string
}

// IndexLookup is an immutable, parsed projection of a Helm repository index:
// per chart name, the validated chart versions in descending semver order.
// It replaces re-parsing the index on every request; lookups never hand out
// pointers into the cached data.
type IndexLookup struct {
	entries map[string][]IndexEntry
}

// Get returns the entry for the given chart name and version, replicating the
// semantics of helm's repo.IndexFile.Get: an exact version match wins,
// otherwise the highest version satisfying the semver constraint is returned
// (an empty version matches any version, prereleases excluded). The returned
// entry is a copy and must be treated as read-only.
func (l *IndexLookup) Get(name, version string) (*IndexEntry, error) {
	versions, ok := l.entries[name]
	if !ok {
		return nil, repo.ErrNoChartName
	}
	if len(versions) == 0 {
		return nil, repo.ErrNoChartVersion
	}

	if version != "" {
		for i := range versions {
			if version == versions[i].Version {
				entry := versions[i]
				return &entry, nil
			}
		}
	}

	// an empty version constraint matches any version, like helm's IndexFile.Get
	constraintText := version
	if constraintText == "" {
		constraintText = "*"
	}
	constraint, err := semver.NewConstraint(constraintText)
	if err != nil {
		return nil, err
	}
	for i := range versions {
		parsed, parseErr := semver.NewVersion(versions[i].Version)
		if parseErr != nil {
			continue
		}
		if constraint.Check(parsed) {
			entry := versions[i]
			return &entry, nil
		}
	}
	return nil, fmt.Errorf("no chart version found for %s-%s", name, version)
}

type HelmIndexCache struct {
	helmRemote HelmIndexRemote
	// indexCache caches parsed lookups. The cached values are immutable by
	// construction (built once during parsing, never modified afterwards), so
	// a native cache without copy-per-access is safe here.
	indexCache aucache.Cache[IndexLookup]
}

func NewHelmIndexCache(
	helmRemote HelmIndexRemote,
	indexCache aucache.Cache[IndexLookup],
) *HelmIndexCache {
	return &HelmIndexCache{
		helmRemote: helmRemote,
		indexCache: indexCache,
	}
}

// RetrieveIndex returns the parsed lookup for a chart repository index,
// fetching and parsing it from the remote on a cache miss. The lookup is
// immutable and safe to share between requests.
func (c *HelmIndexCache) RetrieveIndex(ctx context.Context, repositoryURL string) (*IndexLookup, error) {
	parsedURL, err := url.Parse(repositoryURL)
	if err != nil {
		return nil, NewInvalidHelmRepositoryURLErrorWithCause(repositoryURL, err)
	}

	cacheKey := c.cacheKey(parsedURL)
	lookup, err := c.indexCache.GetOrSet(ctx, cacheKey, func(loadCtx context.Context) (IndexLookup, error) {
		aulogging.Logger.Ctx(loadCtx).
			Info().
			Printf("cache miss for helm repository index with key '%s', retrieving from remote", cacheKey)
		indexBytes, remoteErr := c.helmRemote.GetIndex(loadCtx, parsedURL)
		if remoteErr != nil {
			return IndexLookup{}, remoteErr
		}
		index, parseErr := c.parseIndex(indexBytes)
		if parseErr != nil {
			// The remote served an index we cannot use: an upstream content
			// failure (502), not a client error.
			return IndexLookup{}, NewInvalidHelmIndexError(repositoryURL, parseErr)
		}
		return *projectIndex(index), nil
	}, helmIndexRetention)
	if err != nil {
		return nil, err
	}
	if lookup == nil {
		return nil, fmt.Errorf("cache returned no helm repository index for key '%s'", cacheKey)
	}
	aulogging.Logger.Ctx(ctx).Debug().Printf("retrieved helm repository index from cache with key '%s'", cacheKey)
	return lookup, nil
}

func (c *HelmIndexCache) cacheKey(repositoryURL *url.URL) string {
	return repositoryURL.String()
}

// projectIndex converts a parsed helm index into the immutable lookup
// projection, copying the entries so no pointer into the parsed index escapes.
func projectIndex(index *repo.IndexFile) *IndexLookup {
	lookup := &IndexLookup{entries: make(map[string][]IndexEntry, len(index.Entries))}
	for name, versions := range index.Entries {
		entries := make([]IndexEntry, 0, len(versions))
		for _, version := range versions {
			if version == nil {
				continue
			}
			entries = append(entries, IndexEntry{
				Name:    version.Name,
				Version: version.Version,
				URLs:    slices.Clone(version.URLs),
				Digest:  version.Digest,
			})
		}
		lookup.entries[name] = entries
	}
	return lookup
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
		for idx, cv := range slices.Backward(cvs) {
			if cv == nil {
				cvs = append(cvs[:idx], cvs[idx+1:]...)
				continue
			}
			if cv.APIVersion == "" {
				cv.APIVersion = repo.APIVersionV1
			}
			if err := cv.Validate(); err != nil {
				cvs = append(cvs[:idx], cvs[idx+1:]...)
			}
		}
		index.Entries[name] = cvs
	}
	index.SortEntries()

	return index, nil
}
