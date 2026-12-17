package cache

import (
	"bytes"
	"context"
	"fmt"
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
	referenceCacheTTL = 30 * time.Second
)

type Git interface {
	CloneCommit(context.Context, string, string) (*git.Repository, error)

	ToHash(ctx context.Context, repositoryURL string, gitReference string) (string, error)
}

type GitRepositoryCache struct {
	git          Git
	tarballCache cache.Cache[[]byte]

	// in-flight deduplication: concurrent misses for the same key share
	// one remote fetch instead of stampeding the remote.
	flight singleflight.Group

	// in-process cache of resolved git references so warm requests skip
	// the remote ToHash call entirely. Expiration is tracked per entry
	// because the in-memory cache implementation does not enforce the
	// TTL passed to Set. Unlike the tarball cache this one is deliberately
	// not injected: it is short-lived, process-local stampede suppression
	// rather than data worth sharing between replicas, so there is no
	// deployment-time backend choice to make for it.
	refHashCache cache.Cache[referenceHash]
}

type referenceHash struct {
	Hash      string
	ExpiresAt time.Time
}

func NewGitRepositoryCache(git Git, tarballCache cache.Cache[[]byte]) *GitRepositoryCache {
	return &GitRepositoryCache{
		git:          git,
		tarballCache: tarballCache,
		refHashCache: cache.NewMemoryCache[referenceHash](),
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
	cached, err := c.tarballCache.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	if cached != nil {
		aulogging.Logger.Ctx(ctx).Info().Printf("cache hit for git repository with key '%s'", key)
		return *cached, nil
	}
	aulogging.Logger.Ctx(ctx).Info().Printf("cache miss for git repository with key '%s', retrieving from remote", key)
	return c.refreshRepositorySingle(ctx, repositoryURL, commitHash)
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

	if cached, err := c.refHashCache.Get(ctx, lookupKey); err != nil {
		return "", err
	} else if cached != nil && time.Now().Before(cached.ExpiresAt) {
		return cached.Hash, nil
	}

	hash, err, _ := c.flight.Do(lookupKey, func() (any, error) {
		hash, err := c.git.ToHash(ctx, repositoryURL, gitReference)
		if err != nil {
			return "", err
		}
		if err := c.refHashCache.Set(
			ctx, lookupKey, referenceHash{Hash: hash, ExpiresAt: time.Now().Add(referenceCacheTTL)}, referenceCacheTTL,
		); err != nil {
			aulogging.Logger.Ctx(ctx).Warn().WithErr(err).Printf("failed to cache reference hash with key '%s'", lookupKey)
		}
		return hash, nil
	})
	if err != nil {
		return "", err
	}
	return hash.(string), nil
}

// refreshRepositorySingle collapses concurrent cache misses for the same key
// into a single remote fetch.
func (c *GitRepositoryCache) refreshRepositorySingle(
	ctx context.Context, repositoryURL string, commitHash string,
) ([]byte, error) {
	key := c.cacheKey(repositoryURL, commitHash)

	value, err, _ := c.flight.Do(key, func() (any, error) {
		tarball, err := c.refreshRepository(ctx, repositoryURL, commitHash)
		if err != nil {
			return nil, err
		}
		return tarball, nil
	})
	if err != nil {
		return nil, err
	}
	return value.([]byte), nil
}

func (c *GitRepositoryCache) refreshRepository(
	ctx context.Context,
	repositoryURL string,
	commitHash string,
) ([]byte, error) {

	key := c.cacheKey(repositoryURL, commitHash)
	tarball, err := c.fetchAsTarball(ctx, repositoryURL, commitHash)
	if err != nil {
		return nil, err
	}
	if err = c.tarballCache.Set(ctx, key, tarball, 15*time.Minute); err != nil {
		aulogging.Logger.Ctx(ctx).Warn().WithErr(err).Printf("failed to cache git repository with key '%s'", key)
	} else {
		aulogging.Logger.Ctx(ctx).Info().Printf("successfully cached git repository with key '%s'", key)
	}

	return tarball, nil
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
