package cache

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"github.com/go-git/go-git/v5"

	"github.com/Roshick/manifest-maestro/pkg/filesystem"
	"github.com/Roshick/manifest-maestro/pkg/targz"

	aucache "github.com/Roshick/go-autumn-synchronization/cache"
	aulogging "github.com/StephanHCB/go-autumn-logging"
)

const (
	// referenceCacheTTL is how long a resolved ref -> commit hash mapping
	// is reused before hitting the git remote again. Moving targets
	// (branches) may serve a slightly stale hash for up to this long;
	// pinned references are unaffected.
	referenceCacheTTL     = 30 * time.Second
	tarballCacheRetention = 15 * time.Minute
)

type Git interface {
	CloneCommit(context.Context, string, string) (*git.Repository, error)

	ToHash(ctx context.Context, repositoryURL string, gitReference string) (string, error)
}

type GitRepositoryCache struct {
	git Git
	// refCache must be separate from tarballCache so their GetOrSet flights cannot collide.
	refCache     aucache.Cache[string]
	tarballCache aucache.Cache[[]byte]
}

func NewGitRepositoryCache(
	git Git,
	refCache aucache.Cache[string],
	tarballCache aucache.Cache[[]byte],
) *GitRepositoryCache {
	return &GitRepositoryCache{
		git:          git,
		refCache:     refCache,
		tarballCache: tarballCache,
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
		aulogging.Logger.Ctx(loadCtx).
			Info().
			Printf("cache miss for git repository with key '%s', retrieving from remote", key)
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
// from the short-retention reference cache when possible and otherwise
// deduplicating concurrent remote lookups.
func (c *GitRepositoryCache) toHashCached(
	ctx context.Context, repositoryURL string, gitReference string,
) (string, error) {
	lookupKey := c.cacheKey(repositoryURL, gitReference)
	hash, err := c.refCache.GetOrSet(ctx, lookupKey, func(loadCtx context.Context) (string, error) {
		return c.git.ToHash(loadCtx, repositoryURL, gitReference)
	}, referenceCacheTTL)
	if err != nil {
		return "", err
	}
	if hash == nil {
		return "", fmt.Errorf("cache returned no commit hash for key '%s'", lookupKey)
	}
	return *hash, nil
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
