package flasher

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	cowsqldb "github.com/cowsql/go-cowsql/cluster/db"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/cluster/memberfiles"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/mediarecord"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/mediarecord/mediarecordtest"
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

		cluster := onlineCluster{localID: localID}
		records := mediarecord.New(repo, memberfiles.NewTargets(func() memberfiles.Cluster { return cluster }), provisioning.MediaTypeSeedImage, time.Hour, mediarecord.WithCacheTTL(0))

		cache := newImageCache(fsroot.Open(t, t.TempDir()))
		cache.records = &records

		return cache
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

	t.Run("an image another member records first is kept with that member", func(t *testing.T) {
		t.Parallel()

		repo := mediarecordtest.NewRepo()
		holder := newMemberCache(t, repo, 1)

		// The first member records the image between the read and the create of the second one.
		racing := &createHookRepo{Repo: repo, beforeCreate: func() {
			require.NoError(t, holder.write(t.Context(), true, testCacheID, 0, "0123456789ab", bytes.NewReader([]byte(testContent))))
		}}

		other := newMemberCache(t, racing, 2)

		err := other.write(t.Context(), true, testCacheID, 0, "0123456789ab", bytes.NewReader([]byte(testContent)))
		require.ErrorIs(t, err, provisioning.SeedImageStoredByMemberError{MemberID: 1})
		require.NoFileExists(t, absImageFilename(other, true, testCacheID, "0123456789ab"))

		memberID, _, err := flasherOf(other).SeededImageHolder(t.Context(), testCacheID, "0123456789ab")
		require.NoError(t, err)
		require.Equal(t, int64(1), memberID)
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
