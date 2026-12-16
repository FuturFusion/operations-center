package flasher

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cowsqldb "github.com/cowsql/go-cowsql/cluster/db"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/cluster/memberfiles"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/mediarecord"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/mediarecord/mediarecordtest"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/fsroot"
)

func TestImageCache_records(t *testing.T) {
	t.Parallel()

	newCache := func(t *testing.T) (*imageCache, *mediarecordtest.Repo) {
		t.Helper()

		repo := mediarecordtest.NewRepo()
		records := mediarecordtest.Records(repo, provisioning.MediaTypeSeedImage, time.Hour)

		cache := newImageCache(fsroot.Open(t, t.TempDir()))
		cache.records = &records

		return cache, repo
	}

	flasherOf := func(cache *imageCache) *Flasher {
		return &Flasher{cache: cache}
	}

	t.Run("an image of a public token seed is recorded for this member", func(t *testing.T) {
		t.Parallel()

		cache, _ := newCache(t)
		require.NoError(t, cache.write(t.Context(), true, testCacheID, 0, "0123456789ab", bytes.NewReader([]byte(testContent))))

		memberID, available, err := flasherOf(cache).SeededImageHolder(t.Context(), testCacheID, "0123456789ab")
		require.NoError(t, err)
		require.True(t, available)
		require.Equal(t, int64(1), memberID)
	})

	t.Run("an image of a private token seed is not recorded", func(t *testing.T) {
		t.Parallel()

		cache, _ := newCache(t)
		require.NoError(t, cache.write(t.Context(), false, testCacheID, 0, "0123456789ab", bytes.NewReader([]byte(testContent))))

		_, available, err := flasherOf(cache).SeededImageHolder(t.Context(), testCacheID, "0123456789ab")
		require.NoError(t, err)
		require.False(t, available)
	})

	t.Run("an image recorded for a member, which is gone, is taken over when it is read", func(t *testing.T) {
		t.Parallel()

		cache, repo := newCache(t)
		require.NoError(t, cache.write(t.Context(), true, testCacheID, 0, "0123456789ab", bytes.NewReader([]byte(testContent))))

		repo.SetMember(2)

		image, _, err := cache.open(t.Context(), true, testCacheID, "0123456789ab")
		require.NoError(t, err)
		require.NoError(t, image.Close())

		memberID, available, err := flasherOf(cache).SeededImageHolder(t.Context(), testCacheID, "0123456789ab")
		require.NoError(t, err)
		require.True(t, available)
		require.Equal(t, int64(1), memberID)
	})

	newMemberCache := func(t *testing.T, repo provisioning.MediaRepo, localID int64) *imageCache {
		t.Helper()

		return newClusterMemberCache(t, repo, onlineCluster{localID: localID})
	}

	t.Run("the copy of an image another online member stores is removed instead of recorded", func(t *testing.T) {
		t.Parallel()

		repo := mediarecordtest.NewRepo()
		holder := newMemberCache(t, repo, 1)
		other := newMemberCache(t, repo, 2)

		require.NoError(t, holder.write(t.Context(), true, testCacheID, 0, "0123456789ab", bytes.NewReader([]byte(testContent))))

		err := other.write(t.Context(), true, testCacheID, 0, "0123456789ab", bytes.NewReader([]byte(testContent)))
		require.ErrorIs(t, err, provisioning.SeedImageStoredByMemberError{MemberID: 1})
		require.NoFileExists(t, absImageFilename(other, true, testCacheID, "0123456789ab"))

		memberID, available, err := flasherOf(other).SeededImageHolder(t.Context(), testCacheID, "0123456789ab")
		require.NoError(t, err)
		require.True(t, available)
		require.Equal(t, int64(1), memberID, "The record of the first member is kept")
	})

	t.Run("the prune removes the images of public token seeds by their records", func(t *testing.T) {
		t.Parallel()

		cache, repo := newCache(t)
		require.NoError(t, cache.write(t.Context(), true, testCacheID, 0, "expired00000", bytes.NewReader([]byte(testContent))))

		repo.Expire()

		require.NoError(t, cache.write(t.Context(), true, testCacheID, 0, "recorded0000", bytes.NewReader([]byte(testContent))))

		unrecorded := absImageFilename(cache, true, testCacheID, "unrecorded00")
		require.NoError(t, os.MkdirAll(filepath.Dir(unrecorded), 0o700))
		require.NoError(t, os.WriteFile(unrecorded, []byte(testContent), 0o600))
		require.NoError(t, os.Chtimes(unrecorded, time.Now().Add(-2*time.Hour), time.Now().Add(-2*time.Hour)))

		recentUnrecorded := absImageFilename(cache, true, testCacheID, "recentunrec0")
		require.NoError(t, os.WriteFile(recentUnrecorded, []byte(testContent), 0o600))

		require.NoError(t, cache.prune(t.Context(), time.Hour))

		require.NoFileExists(t, absImageFilename(cache, true, testCacheID, "expired00000"), "An image, whose lease ended, has to be removed")
		require.NoFileExists(t, unrecorded, "An image, which is not recorded and not accessed recently, has to be removed")
		require.FileExists(t, recentUnrecorded, "An image, which is not recorded, but accessed recently, has to be kept")
		require.FileExists(t, absImageFilename(cache, true, testCacheID, "recorded0000"), "An image within its lease has to be kept")

		_, available, err := flasherOf(cache).SeededImageHolder(t.Context(), testCacheID, "expired00000")
		require.NoError(t, err)
		require.False(t, available, "The record of a pruned image is removed")
	})

	t.Run("removing the images of a token seed removes their records", func(t *testing.T) {
		t.Parallel()

		cache, _ := newCache(t)
		otherCacheID := "zzzzzz012345"

		require.NoError(t, cache.write(t.Context(), true, testCacheID, 0, "0123456789ab", bytes.NewReader([]byte(testContent))))
		require.NoError(t, cache.write(t.Context(), true, otherCacheID, 0, "0123456789ab", bytes.NewReader([]byte(testContent))))

		require.NoError(t, flasherOf(cache).RemoveSeededImageRecords(t.Context(), testCacheID[:provisioning.SeedImageCachePrefixLength]))

		_, available, err := flasherOf(cache).SeededImageHolder(t.Context(), testCacheID, "0123456789ab")
		require.NoError(t, err)
		require.False(t, available)

		_, available, err = flasherOf(cache).SeededImageHolder(t.Context(), otherCacheID, "0123456789ab")
		require.NoError(t, err)
		require.True(t, available, "The images of another token seed are kept")
	})
}

func TestImageCache_usedRecordConflict(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		// beforeCreate runs between the read and the create of the record of member 2.
		beforeCreate func(t *testing.T, repo provisioning.MediaRepo, cluster *failingCluster)

		assertErr  require.ErrorAssertionFunc
		assertFile func(t require.TestingT, path string, msgAndArgs ...any)
		wantHolder int64
	}{
		{
			name: "another online member records the image first",
			beforeCreate: func(t *testing.T, repo provisioning.MediaRepo, _ *failingCluster) {
				t.Helper()

				holder := newClusterMemberCache(t, repo, onlineCluster{localID: 1})
				require.NoError(t, holder.write(t.Context(), true, testCacheID, 0, "0123456789ab", bytes.NewReader([]byte(testContent))))
			},

			assertErr: func(t require.TestingT, err error, msgAndArgs ...any) {
				require.ErrorIs(t, err, provisioning.SeedImageStoredByMemberError{MemberID: 1}, msgAndArgs...)
			},
			assertFile: require.NoFileExists,
			wantHolder: 1,
		},
		{
			name: "a parallel request of this member records the image first",
			beforeCreate: func(t *testing.T, repo provisioning.MediaRepo, _ *failingCluster) {
				t.Helper()

				sibling := newClusterMemberCache(t, repo, onlineCluster{localID: 2})
				require.NoError(t, sibling.write(t.Context(), true, testCacheID, 0, "0123456789ab", bytes.NewReader([]byte(testContent))))
			},

			assertErr:  require.NoError,
			assertFile: require.FileExists,
			wantHolder: 2,
		},
		{
			name: "the holder of the record is not available after the conflict",
			beforeCreate: func(t *testing.T, repo provisioning.MediaRepo, cluster *failingCluster) {
				t.Helper()

				holder := newClusterMemberCache(t, repo, onlineCluster{localID: 1})
				require.NoError(t, holder.write(t.Context(), true, testCacheID, 0, "0123456789ab", bytes.NewReader([]byte(testContent))))

				cluster.fail.Store(true)
			},

			assertErr: func(t require.TestingT, err error, msgAndArgs ...any) {
				boom.ErrorIs(t, err, msgAndArgs...)
				require.ErrorIs(t, err, domain.ErrConstraintViolation, msgAndArgs...)
			},
			assertFile: require.FileExists,
			wantHolder: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := mediarecordtest.NewRepo()
			cluster := &failingCluster{onlineCluster: onlineCluster{localID: 2}}
			racing := &createHookRepo{Repo: repo, beforeCreate: func() { tc.beforeCreate(t, repo, cluster) }}
			cache := newClusterMemberCache(t, racing, cluster)

			// Run test
			err := cache.write(t.Context(), true, testCacheID, 0, "0123456789ab", bytes.NewReader([]byte(testContent)))

			// Assert
			tc.assertErr(t, err, "The result of the write of member 2")
			tc.assertFile(t, absImageFilename(cache, true, testCacheID, "0123456789ab"), "The copy of member 2")

			observer := &Flasher{cache: newClusterMemberCache(t, repo, onlineCluster{localID: 1})}
			memberID, available, err := observer.SeededImageHolder(t.Context(), testCacheID, "0123456789ab")
			require.NoError(t, err, "The holder of the image is available")
			require.True(t, available, "The image is recorded")
			require.Equal(t, tc.wantHolder, memberID, "The member in the record")
		})
	}
}

func TestImageCache_recordOfRemovedImage(t *testing.T) {
	t.Parallel()

	const (
		fingerprintID = "0123456789ab"
		otherCacheID  = "zzzzzz012345"
	)

	prefix := testCacheID[:provisioning.SeedImageCachePrefixLength]

	tests := []struct {
		name string

		// remove removes the images or the records of cache after testCacheID has been stored.
		remove func(t *testing.T, cache *imageCache) error

		assertFile        func(t require.TestingT, path string, msgAndArgs ...any)
		wantRecorded      bool
		wantOtherRecorded bool
	}{
		{
			name: "removing the images removes their records",
			remove: func(t *testing.T, cache *imageCache) error {
				t.Helper()

				return (&Flasher{cache: cache}).RemoveSeededImages(t.Context(), prefix)
			},

			assertFile:        require.NoFileExists,
			wantRecorded:      false,
			wantOtherRecorded: true,
		},
		{
			name: "the record of a stored image is kept",
			remove: func(t *testing.T, cache *imageCache) error {
				t.Helper()

				return cache.removeLocalRecordsByPrefix(t.Context(), prefix)
			},

			assertFile:        require.FileExists,
			wantRecorded:      true,
			wantOtherRecorded: true,
		},
		{
			name: "the record of an image, which is gone, is removed",
			remove: func(t *testing.T, cache *imageCache) error {
				t.Helper()

				require.NoError(t, os.Remove(absImageFilename(cache, true, testCacheID, fingerprintID)))

				return cache.removeLocalRecordsByPrefix(t.Context(), prefix)
			},

			assertFile:        require.NoFileExists,
			wantRecorded:      false,
			wantOtherRecorded: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := mediarecordtest.NewRepo()
			cache := newClusterMemberCache(t, repo, onlineCluster{localID: 1})
			require.NoError(t, cache.write(t.Context(), true, testCacheID, 0, fingerprintID, bytes.NewReader([]byte(testContent))))
			require.NoError(t, cache.write(t.Context(), true, otherCacheID, 0, fingerprintID, bytes.NewReader([]byte(testContent))))

			// Run test
			err := tc.remove(t, cache)

			// Assert
			require.NoError(t, err)

			tc.assertFile(t, absImageFilename(cache, true, testCacheID, fingerprintID), "The image")

			observer := &Flasher{cache: newClusterMemberCache(t, repo, onlineCluster{localID: 2})}

			_, available, err := observer.SeededImageHolder(t.Context(), testCacheID, fingerprintID)
			require.NoError(t, err)
			require.Equal(t, tc.wantRecorded, available, "The image is recorded")

			_, available, err = observer.SeededImageHolder(t.Context(), otherCacheID, fingerprintID)
			require.NoError(t, err)
			require.Equal(t, tc.wantOtherRecorded, available, "The image of another token seed is recorded")
		})
	}
}

func TestImageCache_writeRemovedBeforeRecorded(t *testing.T) {
	t.Parallel()

	// Setup
	const fingerprintID = "0123456789ab"

	var cache *imageCache

	repo := mediarecordtest.NewRepo()
	racing := &createHookRepo{Repo: repo, beforeCreate: func() {
		require.NoError(t, cache.removeByPrefix(testCacheID[:provisioning.SeedImageCachePrefixLength]))
	}}
	cache = newClusterMemberCache(t, racing, onlineCluster{localID: 1})

	// Run test
	err := cache.write(t.Context(), true, testCacheID, 0, fingerprintID, bytes.NewReader([]byte(testContent)))

	// Assert
	require.ErrorIs(t, err, domain.ErrOperationNotPermitted, "The image is reported as stale")
	require.NoFileExists(t, absImageFilename(cache, true, testCacheID, fingerprintID), "The image is removed")

	medias, err := repo.GetAllWithFilter(t.Context(), provisioning.MediaFilter{})
	require.NoError(t, err)
	require.Empty(t, medias, "The record of the removed image is removed")
}

// newClusterMemberCache returns the cache of a member of cluster. Its records are stored in repo.
func newClusterMemberCache(t *testing.T, repo provisioning.MediaRepo, cluster memberfiles.Cluster) *imageCache {
	t.Helper()

	records := mediarecord.New(repo, memberfiles.NewTargets(func() memberfiles.Cluster { return cluster }), provisioning.MediaTypeSeedImage, time.Hour, mediarecord.WithCacheTTL(0))

	cache := newImageCache(fsroot.Open(t, t.TempDir()))
	cache.records = &records

	return cache
}

// onlineCluster is a cluster of the online members 1 and 2.
type onlineCluster struct {
	memberfiles.Cluster

	localID int64
}

func (c onlineCluster) LocalMemberID() (int64, error) {
	return c.localID, nil
}

func (onlineCluster) GetMembersByID(context.Context) (map[int64]cowsqldb.NodeInfo, error) {
	return map[int64]cowsqldb.NodeInfo{
		1: {ID: 1, Name: "m1", Heartbeat: time.Now()},
		2: {ID: 2, Name: "m2", Heartbeat: time.Now()},
	}, nil
}

func (onlineCluster) HeartbeatOfflineThreshold() time.Duration {
	return time.Minute
}

// failingCluster is an onlineCluster. Its members are not available once fail is set.
type failingCluster struct {
	onlineCluster

	fail atomic.Bool
}

func (c *failingCluster) GetMembersByID(ctx context.Context) (map[int64]cowsqldb.NodeInfo, error) {
	if c.fail.Load() {
		return nil, boom.Error
	}

	return c.onlineCluster.GetMembersByID(ctx)
}

// createHookRepo runs beforeCreate once before the first create.
type createHookRepo struct {
	*mediarecordtest.Repo

	once         sync.Once
	beforeCreate func()
}

func (r *createHookRepo) Create(ctx context.Context, newMedia provisioning.Media) (int64, error) {
	r.once.Do(r.beforeCreate)

	return r.Repo.Create(ctx, newMedia)
}
