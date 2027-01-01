//nolint:testpackage // references the unexported defaultReferenceCacheTTL production constant
package cache

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	aucache "github.com/Roshick/go-autumn-synchronization/cache"
	"github.com/go-git/go-git/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Roshick/manifest-maestro/pkg/filesystem"
	"github.com/Roshick/manifest-maestro/test/mock/cachemock"
	"github.com/Roshick/manifest-maestro/test/mock/gitmock"
)

func TestGitRepositoryCache_RetrieveRepository_CacheMiss(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	gitMock := gitmock.NewMock().
		WithToHash(func(_ context.Context, _ string, _ string) (string, error) {
			return "abc123commithashthatisfortycharactersss", nil
		}).
		WithCloneCommit(func(_ context.Context, _ string, _ string) (*git.Repository, error) {
			return gitmock.CreateRepoFromDir("../../../test/resources/mocks/git-repositories/test")
		})
	refCacheMock := cachemock.New[string]()
	cacheMock := cachemock.New[[]byte]()

	gitRepoCache := NewGitRepositoryCache(gitMock, refCacheMock, cacheMock, cachemock.New[map[string][]byte]())

	tarball, err := gitRepoCache.RetrieveRepository(ctx, "https://example.com/repo.git", "refs/heads/main")
	require.NoError(t, err)
	assert.NotEmpty(t, tarball, "tarball should not be empty")
}

func TestGitRepositoryCache_RetrieveRepository_CacheHit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	gitMock := gitmock.NewMock().
		WithToHash(func(_ context.Context, _ string, _ string) (string, error) {
			return "abc123commithashthatisfortycharactersss", nil
		})
	refCacheMock := cachemock.New[string]()
	cacheMock := cachemock.New[[]byte]()

	// Pre-populate cache
	_ = cacheMock.Set(
		ctx,
		"https://example.com/repo.git|abc123commithashthatisfortycharactersss",
		[]byte("cached-tarball"),
		0,
	)

	gitRepoCache := NewGitRepositoryCache(gitMock, refCacheMock, cacheMock, cachemock.New[map[string][]byte]())

	tarball, err := gitRepoCache.RetrieveRepository(ctx, "https://example.com/repo.git", "refs/heads/main")
	require.NoError(t, err)
	assert.Equal(t, []byte("cached-tarball"), tarball)

	// CloneCommit should NOT have been called since we had a cache hit
	assert.Equal(t, int32(0), gitMock.CloneCommitCallCount.Load(), "CloneCommit should not be called on cache hit")
}

func TestGitRepositoryCache_UsesInjectedReferenceCache(t *testing.T) {
	t.Parallel()
	const repositoryURL = "https://example.com/repo.git"
	const ref = "refs/heads/main"
	const commitHash = "abc123commithashthatisfortycharactersss"
	ctx := context.Background()

	t.Run("hit", func(t *testing.T) {
		t.Parallel()
		refCache := cachemock.New[string]()
		tarballCache := cachemock.New[[]byte]()
		require.NoError(t, refCache.Set(ctx, repositoryURL+"|"+ref, commitHash, 0))
		require.NoError(t, tarballCache.Set(ctx, repositoryURL+"|"+commitHash, []byte("cached-tarball"), 0))

		gitMock := gitmock.NewMock().WithToHash(func(_ context.Context, _ string, _ string) (string, error) {
			return commitHash, nil
		})
		gitRepoCache := NewGitRepositoryCache(gitMock, refCache, tarballCache, cachemock.New[map[string][]byte]())

		tarball, err := gitRepoCache.RetrieveRepository(ctx, repositoryURL, ref)
		require.NoError(t, err)
		assert.Equal(t, []byte("cached-tarball"), tarball)
		assert.Zero(t, gitMock.ToHashCallCount.Load(), "a populated injected ref cache should bypass Git")
	})

	t.Run("miss stores resolved hash", func(t *testing.T) {
		t.Parallel()
		refCache := cachemock.New[string]()
		tarballCache := cachemock.New[[]byte]()
		require.NoError(t, tarballCache.Set(ctx, repositoryURL+"|"+commitHash, []byte("cached-tarball"), 0))

		gitMock := gitmock.NewMock().WithToHash(func(_ context.Context, _ string, _ string) (string, error) {
			return commitHash, nil
		})
		gitRepoCache := NewGitRepositoryCache(gitMock, refCache, tarballCache, cachemock.New[map[string][]byte]())

		_, err := gitRepoCache.RetrieveRepository(ctx, repositoryURL, ref)
		require.NoError(t, err)
		assert.Equal(t, int32(1), gitMock.ToHashCallCount.Load())
		cachedHash, err := refCache.Get(ctx, repositoryURL+"|"+ref)
		require.NoError(t, err)
		require.NotNil(t, cachedHash)
		assert.Equal(t, commitHash, *cachedHash)
	})
}

func TestGitRepositoryCache_RetrieveRepository_ToHashCalledOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	gitMock := gitmock.NewMock().
		WithToHash(func(_ context.Context, _ string, _ string) (string, error) {
			return "abc123commithashthatisfortycharactersss", nil
		}).
		WithCloneCommit(func(_ context.Context, _ string, _ string) (*git.Repository, error) {
			return gitmock.CreateRepoFromDir("../../../test/resources/mocks/git-repositories/test")
		})
	refCacheMock := cachemock.New[string]()
	cacheMock := cachemock.New[[]byte]()

	gitRepoCache := NewGitRepositoryCache(gitMock, refCacheMock, cacheMock, cachemock.New[map[string][]byte]())

	_, err := gitRepoCache.RetrieveRepository(ctx, "https://example.com/repo.git", "refs/heads/main")
	require.NoError(t, err)

	// ToHash should be called exactly once per request.
	toHashCalls := gitMock.ToHashCallCount.Load()
	t.Logf("ToHash was called %d times", toHashCalls)
	assert.Equal(t, int32(1), toHashCalls, "ToHash should be called exactly once")
}

func TestGitRepositoryCache_RetrieveRepositoryToFileSystem_ToHashCallCount(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	gitMock := gitmock.NewMock().
		WithToHash(func(_ context.Context, _ string, _ string) (string, error) {
			return "abc123commithashthatisfortycharactersss", nil
		}).
		WithCloneCommit(func(_ context.Context, _ string, _ string) (*git.Repository, error) {
			return gitmock.CreateRepoFromDir("../../../test/resources/mocks/git-repositories/test")
		})
	refCacheMock := cachemock.New[string]()
	cacheMock := cachemock.New[[]byte]()

	gitRepoCache := NewGitRepositoryCache(gitMock, refCacheMock, cacheMock, cachemock.New[map[string][]byte]())

	fs := filesystem.New()
	err := gitRepoCache.RetrieveRepositoryToFileSystem(ctx, "https://example.com/repo.git", "refs/heads/main", fs)
	require.NoError(t, err)

	// ToHash should be called exactly once, even through RetrieveRepositoryToFileSystem.
	toHashCalls := gitMock.ToHashCallCount.Load()
	t.Logf("ToHash was called %d times for RetrieveRepositoryToFileSystem", toHashCalls)
	assert.Equal(t, int32(1), toHashCalls, "ToHash should be called exactly once")

	// Verify the filesystem has content
	assert.True(t, fs.Exists(fs.Join(fs.Root, "Chart.yaml")), "Chart.yaml should exist in filesystem")
}

func TestGitRepositoryCache_RetrieveRepositoryToFileSystem_CacheHit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	gitMock := gitmock.NewMock().
		WithToHash(func(_ context.Context, _ string, _ string) (string, error) {
			return "abc123commithashthatisfortycharactersss", nil
		}).
		WithCloneCommit(func(_ context.Context, _ string, _ string) (*git.Repository, error) {
			return gitmock.CreateRepoFromDir("../../../test/resources/mocks/git-repositories/test")
		})
	refCacheMock := cachemock.New[string]()
	cacheMock := cachemock.New[[]byte]()

	gitRepoCache := NewGitRepositoryCache(gitMock, refCacheMock, cacheMock, cachemock.New[map[string][]byte]())

	// First call: cache miss, should clone
	fs1 := filesystem.New()
	err := gitRepoCache.RetrieveRepositoryToFileSystem(ctx, "https://example.com/repo.git", "refs/heads/main", fs1)
	require.NoError(t, err)
	assert.Equal(t, int32(1), gitMock.CloneCommitCallCount.Load(), "CloneCommit should be called once on cache miss")

	// Second call: cache hit, should NOT clone
	fs2 := filesystem.New()
	err = gitRepoCache.RetrieveRepositoryToFileSystem(ctx, "https://example.com/repo.git", "refs/heads/main", fs2)
	require.NoError(t, err)
	assert.Equal(t, int32(1), gitMock.CloneCommitCallCount.Load(), "CloneCommit should still be 1 on cache hit")

	// Both filesystems should have the same content
	assert.True(t, fs2.Exists(fs2.Join(fs2.Root, "Chart.yaml")), "Chart.yaml should exist in second filesystem")
}

func TestGitRepositoryCache_BranchCloneDoesNotCollideWithPinnedRefLookup(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const repositoryURL = "https://example.com/repo.git"
		const commitHash = "abc123commithashthatisfortycharactersss"
		cloneStarted := make(chan struct{})
		releaseClone := make(chan struct{})

		gitMock := gitmock.NewMock().
			WithToHash(func(_ context.Context, _ string, ref string) (string, error) {
				if ref != "main" && ref != commitHash {
					return "", fmt.Errorf("unexpected ref %q", ref)
				}
				return commitHash, nil
			}).
			WithCloneCommit(func(ctx context.Context, _ string, _ string) (*git.Repository, error) {
				close(cloneStarted)
				select {
				case <-releaseClone:
					return gitmock.CreateRepoFromDir("../../../test/resources/mocks/git-repositories/test")
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			})
		gitRepoCache := NewGitRepositoryCache(
			gitMock,
			aucache.NewMemoryCache[string](),
			aucache.NewMemoryCache[[]byte](),
			aucache.NewNativeCache[map[string][]byte](),
		)

		type result struct {
			tarball []byte
			err     error
		}
		results := make(chan result, 2)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			tarball, err := gitRepoCache.RetrieveRepository(context.Background(), repositoryURL, "main")
			results <- result{tarball: tarball, err: err}
		}()
		<-cloneStarted
		go func() {
			defer wg.Done()
			tarball, err := gitRepoCache.RetrieveRepository(context.Background(), repositoryURL, commitHash)
			results <- result{tarball: tarball, err: err}
		}()

		synctest.Wait()
		close(releaseClone)
		wg.Wait()
		close(results)

		for result := range results {
			require.NoError(t, result.err)
			assert.NotEmpty(t, result.tarball)
		}
		assert.Equal(
			t,
			int32(2),
			gitMock.ToHashCallCount.Load(),
			"branch and pinned references must resolve independently",
		)
		assert.Equal(t, int32(1), gitMock.CloneCommitCallCount.Load(), "both requests must share the same tarball load")
	})
}

func TestGitRepositoryCache_DeduplicatesConcurrentMisses(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const repositoryURL = "https://example.com/repo.git"
		const commitHash = "abc123commithashthatisfortycharactersss"
		const requestCount = 8
		toHashStarted := make(chan struct{})
		releaseToHash := make(chan struct{})
		cloneStarted := make(chan struct{})
		releaseClone := make(chan struct{})

		gitMock := gitmock.NewMock().
			WithToHash(func(ctx context.Context, _ string, _ string) (string, error) {
				close(toHashStarted)
				select {
				case <-releaseToHash:
					return commitHash, nil
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}).
			WithCloneCommit(func(ctx context.Context, _ string, _ string) (*git.Repository, error) {
				close(cloneStarted)
				select {
				case <-releaseClone:
					return gitmock.CreateRepoFromDir("../../../test/resources/mocks/git-repositories/test")
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			})
		gitRepoCache := NewGitRepositoryCache(
			gitMock,
			aucache.NewMemoryCache[string](),
			aucache.NewMemoryCache[[]byte](),
			aucache.NewNativeCache[map[string][]byte](),
		)

		var wg sync.WaitGroup
		results := make(chan error, requestCount)
		wg.Add(requestCount)
		for range requestCount {
			go func() {
				defer wg.Done()
				tarball, err := gitRepoCache.RetrieveRepository(context.Background(), repositoryURL, "main")
				if err == nil && len(tarball) == 0 {
					err = fmt.Errorf("retrieved an empty tarball")
				}
				results <- err
			}()
		}

		<-toHashStarted
		synctest.Wait()
		close(releaseToHash)
		<-cloneStarted
		synctest.Wait()
		close(releaseClone)
		wg.Wait()
		close(results)

		for err := range results {
			require.NoError(t, err)
		}
		assert.Equal(t, int32(1), gitMock.ToHashCallCount.Load())
		assert.Equal(t, int32(1), gitMock.CloneCommitCallCount.Load())
	})
}

func TestGitRepositoryCache_RefreshesReferenceAfterTTL(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const repositoryURL = "https://example.com/repo.git"
		const firstHash = "abc123commithashthatisfortycharactersss"
		const secondHash = "def456commithashthatisfortycharactersss"
		ctx := context.Background()

		resolvedHash := firstHash
		gitMock := gitmock.NewMock().
			WithToHash(func(_ context.Context, _ string, _ string) (string, error) {
				return resolvedHash, nil
			})
		tarballCache := aucache.NewMemoryCache[[]byte]()
		require.NoError(t, tarballCache.Set(ctx, repositoryURL+"|"+firstHash, []byte("first"), 0))
		require.NoError(t, tarballCache.Set(ctx, repositoryURL+"|"+secondHash, []byte("second"), 0))
		gitRepoCache := NewGitRepositoryCache(
			gitMock, aucache.NewMemoryCache[string](), tarballCache, aucache.NewNativeCache[map[string][]byte](),
		)

		tarball, err := gitRepoCache.RetrieveRepository(ctx, repositoryURL, "main")
		require.NoError(t, err)
		assert.Equal(t, []byte("first"), tarball)

		resolvedHash = secondHash
		time.Sleep(defaultReferenceCacheTTL - time.Nanosecond)
		tarball, err = gitRepoCache.RetrieveRepository(ctx, repositoryURL, "main")
		require.NoError(t, err)
		assert.Equal(t, []byte("first"), tarball, "a resolved reference is reused within its TTL")
		assert.Equal(t, int32(1), gitMock.ToHashCallCount.Load())

		time.Sleep(time.Nanosecond)
		tarball, err = gitRepoCache.RetrieveRepository(ctx, repositoryURL, "main")
		require.NoError(t, err)
		assert.Equal(t, []byte("second"), tarball, "a reference is resolved again once its TTL has elapsed")
		assert.Equal(t, int32(2), gitMock.ToHashCallCount.Load())
		assert.Equal(t, int32(0), gitMock.CloneCommitCallCount.Load())
	})
}

func TestGitRepositoryCache_WithReferenceCacheTTLOverridesDefault(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const repositoryURL = "https://example.com/repo.git"
		const firstHash = "abc123commithashthatisfortycharactersss"
		const secondHash = "def456commithashthatisfortycharactersss"
		ctx := context.Background()

		resolvedHash := firstHash
		gitMock := gitmock.NewMock().
			WithToHash(func(_ context.Context, _ string, _ string) (string, error) {
				return resolvedHash, nil
			})
		tarballCache := aucache.NewMemoryCache[[]byte]()
		require.NoError(t, tarballCache.Set(ctx, repositoryURL+"|"+firstHash, []byte("first"), 0))
		require.NoError(t, tarballCache.Set(ctx, repositoryURL+"|"+secondHash, []byte("second"), 0))
		gitRepoCache := NewGitRepositoryCache(
			gitMock, aucache.NewMemoryCache[string](), tarballCache, aucache.NewNativeCache[map[string][]byte](),
			WithReferenceCacheTTL(2*time.Second),
		)

		tarball, err := gitRepoCache.RetrieveRepository(ctx, repositoryURL, "main")
		require.NoError(t, err)
		assert.Equal(t, []byte("first"), tarball)

		resolvedHash = secondHash

		// Still within the configured 2s TTL: the stale mapping is served.
		time.Sleep(time.Second)
		tarball, err = gitRepoCache.RetrieveRepository(ctx, repositoryURL, "main")
		require.NoError(t, err)
		assert.Equal(t, []byte("first"), tarball)
		assert.Equal(t, int32(1), gitMock.ToHashCallCount.Load())

		// Past the configured TTL: the reference is resolved again, long
		// before the default 30s would have expired.
		time.Sleep(time.Second + time.Nanosecond)
		tarball, err = gitRepoCache.RetrieveRepository(ctx, repositoryURL, "main")
		require.NoError(t, err)
		assert.Equal(t, []byte("second"), tarball)
		assert.Equal(t, int32(2), gitMock.ToHashCallCount.Load())
	})
}

func TestGitRepositoryCache_RetrieveRepositoryToFileSystem_FilesCacheHitSkipsRemote(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const repositoryURL = "https://example.com/repo.git"
	const commitHash = "abc123commithashthatisfortycharactersss"

	gitMock := gitmock.NewMock().
		WithToHash(func(_ context.Context, _ string, _ string) (string, error) {
			return commitHash, nil
		}).
		WithCloneCommit(func(_ context.Context, _ string, _ string) (*git.Repository, error) {
			return gitmock.CreateRepoFromDir("../../../test/resources/mocks/git-repositories/test")
		})
	filesCache := cachemock.New[map[string][]byte]()
	require.NoError(t, filesCache.Set(
		ctx,
		repositoryURL+"|"+commitHash,
		map[string][]byte{"Chart.yaml": []byte("name: from-files-cache")},
		0,
	))

	refCache := cachemock.New[string]()
	require.NoError(t, refCache.Set(ctx, repositoryURL+"|refs/heads/main", commitHash, 0))

	gitRepoCache := NewGitRepositoryCache(gitMock, refCache, cachemock.New[[]byte](), filesCache)

	fs := filesystem.New()
	err := gitRepoCache.RetrieveRepositoryToFileSystem(ctx, repositoryURL, "refs/heads/main", fs)
	require.NoError(t, err)

	assert.Equal(t, int32(0), gitMock.CloneCommitCallCount.Load(), "a files cache hit must not clone")
	assert.Equal(t, int32(0), gitMock.ToHashCallCount.Load(), "a populated ref cache must not hit git")

	content, readErr := fs.ReadFile(fs.Join(fs.Root, "Chart.yaml"))
	require.NoError(t, readErr)
	assert.Equal(t, "name: from-files-cache", string(content))
}

func TestGitRepositoryCache_RetrieveRepositoryToFileSystem_FilesystemIsolation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	gitMock := gitmock.NewMock().
		WithToHash(func(_ context.Context, _ string, _ string) (string, error) {
			return "abc123commithashthatisfortycharactersss", nil
		}).
		WithCloneCommit(func(_ context.Context, _ string, _ string) (*git.Repository, error) {
			return gitmock.CreateRepoFromDir("../../../test/resources/mocks/git-repositories/test")
		})
	filesCache := cachemock.New[map[string][]byte]()
	gitRepoCache := NewGitRepositoryCache(
		gitMock,
		cachemock.New[string](),
		cachemock.New[[]byte](),
		filesCache,
	)

	// First request materializes and then mutates its filesystem.
	fs1 := filesystem.New()
	err := gitRepoCache.RetrieveRepositoryToFileSystem(ctx, "https://example.com/repo.git", "refs/heads/main", fs1)
	require.NoError(t, err)

	chartPath := fs1.Join(fs1.Root, "Chart.yaml")
	original, err := fs1.ReadFile(chartPath)
	require.NoError(t, err)

	err = fs1.WriteFile(chartPath, []byte("mutated by request one"))
	require.NoError(t, err)

	// Second request must see the pristine content from the cache.
	fs2 := filesystem.New()
	err = gitRepoCache.RetrieveRepositoryToFileSystem(ctx, "https://example.com/repo.git", "refs/heads/main", fs2)
	require.NoError(t, err)

	content, err := fs2.ReadFile(fs2.Join(fs2.Root, "Chart.yaml"))
	require.NoError(t, err)
	assert.Equal(t, string(original), string(content), "a mutated filesystem must not leak into the cache")
	assert.Equal(t, int32(1), gitMock.CloneCommitCallCount.Load(), "the second request should not clone again")
}
