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
	// defaultReferenceCacheTTL is how long a resolved ref -> commit hash mapping
	// is reused before hitting the git remote again. Moving targets
	// (branches) may serve a slightly stale hash for up to this long;
	// pinned references are unaffected. Override with WithReferenceCacheTTL.
	defaultReferenceCacheTTL = 30 * time.Second
	// tarballCacheRetention and filesCacheRetention share a lifetime: the
	// expanded files are derived from the tarball, so refreshing one without
	// the other could serve a mix of commits.
	tarballCacheRetention = 15 * time.Minute
	filesCacheRetention   = 15 * time.Minute
)

// GitRepositoryCacheOption overrides a default of the GitRepositoryCache.
type GitRepositoryCacheOption func(*GitRepositoryCache)

// WithReferenceCacheTTL sets how long a resolved ref -> commit hash mapping
// is reused before hitting the git remote again (default: 30s). Moving targets
// (branches) may serve a slightly stale hash for up to this long; pinned
// references are unaffected.
func WithReferenceCacheTTL(ttl time.Duration) GitRepositoryCacheOption {
	return func(c *GitRepositoryCache) {
		c.refCacheTTL = ttl
	}
}

type Git interface {
	CloneCommit(context.Context, string, string) (*git.Repository, error)

	ToHash(ctx context.Context, repositoryURL string, gitReference string) (string, error)
}

type GitRepositoryCache struct {
	git Git
	// refCache must be separate from tarballCache so their GetOrSet flights cannot collide.
	refCache     aucache.Cache[string]
	tarballCache aucache.Cache[[]byte]
	// filesCache holds the expanded repository files (member path to content)
	// per commit, so a cache hit does not pay gzip decompression and tar
	// parsing again. Cached values are immutable by contract: they are built
	// once during extraction and only ever read; callers materialize them
	// into per-request filesystems, which copy the content on write.
	filesCache aucache.Cache[map[string][]byte]
	// refCacheTTL bounds how long the resolved ref -> commit hash mapping is
	// reused; see WithReferenceCacheTTL.
	refCacheTTL time.Duration
}

func NewGitRepositoryCache(
	git Git,
	refCache aucache.Cache[string],
	tarballCache aucache.Cache[[]byte],
	filesCache aucache.Cache[map[string][]byte],
	opts ...GitRepositoryCacheOption,
) *GitRepositoryCache {
	c := &GitRepositoryCache{
		git:          git,
		refCache:     refCache,
		tarballCache: tarballCache,
		filesCache:   filesCache,
		refCacheTTL:  defaultReferenceCacheTTL,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

func (c *GitRepositoryCache) RetrieveRepository(
	ctx context.Context, repositoryURL string, gitReference string,
) ([]byte, error) {
	commitHash, err := c.toHashCached(ctx, repositoryURL, gitReference)
	if err != nil {
		return nil, err
	}

	key := c.cacheKey(repositoryURL, commitHash)
	return c.retrieveTarball(ctx, repositoryURL, commitHash, key)
}

// RetrieveRepositoryToFileSystem materializes the repository of the given
// reference into a fresh filesystem. Expanded files are served from the
// files cache when possible, so repeated requests do not decompress and
// unpack the tarball again. The filesystem receives copies of the cached
// content, so callers may modify it without affecting the cache or other
// requests.
func (c *GitRepositoryCache) RetrieveRepositoryToFileSystem(
	ctx context.Context, repositoryURL string, gitReference string, fileSystem *filesystem.FileSystem,
) error {
	commitHash, err := c.toHashCached(ctx, repositoryURL, gitReference)
	if err != nil {
		return err
	}

	key := c.cacheKey(repositoryURL, commitHash)
	files, err := c.filesCache.GetOrSet(ctx, key, func(loadCtx context.Context) (map[string][]byte, error) {
		tarball, tarballErr := c.retrieveTarball(loadCtx, repositoryURL, commitHash, key)
		if tarballErr != nil {
			return nil, tarballErr
		}
		return targz.ExtractToFiles(loadCtx, bytes.NewReader(tarball))
	}, filesCacheRetention)
	if err != nil {
		return err
	}
	if files == nil {
		return fmt.Errorf("cache returned no repository files for key '%s'", key)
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

// retrieveTarball returns the cached tarball of a commit, fetching and
// compressing it from the git remote on a cache miss.
func (c *GitRepositoryCache) retrieveTarball(
	ctx context.Context, repositoryURL string, commitHash string, key string,
) ([]byte, error) {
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

// toHashCached resolves a git reference to a commit hash, serving the result
// from the short-retention reference cache when possible and otherwise
// deduplicating concurrent remote lookups.
func (c *GitRepositoryCache) toHashCached(
	ctx context.Context, repositoryURL string, gitReference string,
) (string, error) {
	lookupKey := c.cacheKey(repositoryURL, gitReference)
	hash, err := c.refCache.GetOrSet(ctx, lookupKey, func(loadCtx context.Context) (string, error) {
		return c.git.ToHash(loadCtx, repositoryURL, gitReference)
	}, c.refCacheTTL)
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
