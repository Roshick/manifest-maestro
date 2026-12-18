package cache

import (
	"bytes"
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/Roshick/manifest-maestro/pkg/filesystem"
	"github.com/Roshick/manifest-maestro/pkg/targz"
	"github.com/go-git/go-git/v5"
	"golang.org/x/sync/singleflight"

	"github.com/Roshick/go-autumn-synchronization/cache"
	aulogging "github.com/StephanHCB/go-autumn-logging"
)

const (
	// referenceCacheTTL is how long a resolved ref -> commit hash mapping
	// is reused before hitting the git remote again. Moving targets
	// (branches) may serve a slightly stale hash for up to this long;
	// pinned references are unaffected.
	referenceCacheTTL        = 30 * time.Second
	referenceCacheMaxEntries = 1024
	tarballCacheRetention    = 15 * time.Minute
)

type Git interface {
	CloneCommit(context.Context, string, string) (*git.Repository, error)

	ToHash(ctx context.Context, repositoryURL string, gitReference string) (string, error)
}

type GitRepositoryCache struct {
	git          Git
	tarballCache cache.Cache[[]byte]

	// refFlight only deduplicates reference lookups. Tarball loads are
	// deduplicated by tarballCache.GetOrSet under their commit-hash keys.
	refFlight singleflight.Group
	refCache  *referenceHashCache
}

type referenceHash struct {
	hash      string
	expiresAt time.Time
}

type referenceHashCache struct {
	mu         sync.Mutex
	entries    map[string]referenceHash
	maxEntries int
}

func newReferenceHashCache(maxEntries int) *referenceHashCache {
	if maxEntries < 1 {
		maxEntries = 1
	}
	return &referenceHashCache{
		entries:    make(map[string]referenceHash),
		maxEntries: maxEntries,
	}
}

func (c *referenceHashCache) get(key string, now time.Time) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.entries[key]
	if !ok {
		return "", false
	}
	if !now.Before(entry.expiresAt) {
		delete(c.entries, key)
		return "", false
	}
	return entry.hash, true
}

func (c *referenceHashCache) set(key string, hash string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.entries[key]; !exists {
		for cachedKey, entry := range c.entries {
			if !now.Before(entry.expiresAt) {
				delete(c.entries, cachedKey)
			}
		}
		if len(c.entries) >= c.maxEntries {
			oldestKey := ""
			var oldestExpiry time.Time
			for cachedKey, entry := range c.entries {
				if oldestKey == "" || entry.expiresAt.Before(oldestExpiry) {
					oldestKey = cachedKey
					oldestExpiry = entry.expiresAt
				}
			}
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = referenceHash{hash: hash, expiresAt: now.Add(referenceCacheTTL)}
}

func NewGitRepositoryCache(git Git, tarballCache cache.Cache[[]byte]) *GitRepositoryCache {
	return &GitRepositoryCache{
		git:          git,
		tarballCache: tarballCache,
		refCache:     newReferenceHashCache(referenceCacheMaxEntries),
	}
}

func (c *GitRepositoryCache) RetrieveRepository(
	ctx context.Context, repositoryURL string, gitReference string,
) ([]byte, error) {
	commitHash, err := c.toHashCached(ctx, repositoryURL, gitReference)
	if err != nil {
		return nil, err
	}

	key := c.cacheKey(repositoryURL, commitHash)
	cached, err := c.tarballCache.GetOrSet(ctx, key, func(loadCtx context.Context) ([]byte, error) {
		aulogging.Logger.Ctx(loadCtx).Info().Printf("cache miss for git repository with key '%s', retrieving from remote", key)
		return c.fetchAsTarball(loadCtx, repositoryURL, commitHash)
	}, tarballCacheRetention)
	if err != nil {
		return nil, err
	}
	if cached == nil {
		return nil, fmt.Errorf("cache returned no tarball for key '%s'", key)
	}
	aulogging.Logger.Ctx(ctx).Debug().Printf("retrieved git repository from cache with key '%s'", key)
	return *cached, nil
}

func (c *GitRepositoryCache) RetrieveRepositoryToFileSystem(
	ctx context.Context, repositoryURL string, gitReference string, fileSystem *filesystem.FileSystem,
) error {
	tarball, err := c.RetrieveRepository(ctx, repositoryURL, gitReference)
	if err != nil {
		return err
	}
	if err = targz.Extract(ctx, fileSystem, bytes.NewBuffer(tarball), fileSystem.Root); err != nil {
		return err
	}
	return nil
}

// toHashCached resolves a git reference to a commit hash, serving the result
// from an in-process short-TTL cache when possible and otherwise
// deduplicating concurrent remote lookups.
func (c *GitRepositoryCache) toHashCached(
	ctx context.Context, repositoryURL string, gitReference string,
) (string, error) {
	lookupKey := c.cacheKey(repositoryURL, gitReference)

	if hash, ok := c.refCache.get(lookupKey, time.Now()); ok {
		return hash, nil
	}

	resultCh := c.refFlight.DoChan(lookupKey, func() (any, error) {
		if hash, ok := c.refCache.get(lookupKey, time.Now()); ok {
			return hash, nil
		}
		hash, err := c.git.ToHash(ctx, repositoryURL, gitReference)
		if err != nil {
			return "", err
		}
		c.refCache.set(lookupKey, hash, time.Now())
		return hash, nil
	})
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case result := <-resultCh:
		if result.Err != nil {
			return "", result.Err
		}
		hash, ok := result.Val.(string)
		if !ok {
			return "", fmt.Errorf("unexpected Git reference lookup result type %T", result.Val)
		}
		return hash, nil
	}
}

func (c *GitRepositoryCache) fetchAsTarball(
	ctx context.Context,
	repositoryURL string,
	commitHash string,
) ([]byte, error) {
	repo, err := c.git.CloneCommit(ctx, repositoryURL, commitHash)
	if err != nil {
		return nil, err
	}

	tree, err := repo.Worktree()
	if err != nil {
		return nil, err
	}

	repoBuffer := new(bytes.Buffer)
	if err = targz.CompressFromBilly(ctx, tree.Filesystem, repoBuffer); err != nil {
		return nil, err
	}
	return repoBuffer.Bytes(), nil
}

func (c *GitRepositoryCache) cacheKey(repositoryURL string, gitReference string) string {
	return fmt.Sprintf("%s|%s", repositoryURL, gitReference)
}
