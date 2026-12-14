package token_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cowsqldb "github.com/cowsql/go-cowsql/cluster/db"
	"github.com/google/uuid"
	"github.com/lxc/incus-os/incus-osd/api/images"
	incustls "github.com/lxc/incus/v7/shared/tls"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/cluster/memberfiles"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/flasher"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/mediarecord/mediarecordtest"
	adapterMock "github.com/FuturFusion/operations-center/internal/provisioning/adapter/mock"
	svcMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/mock"
	provisioningToken "github.com/FuturFusion/operations-center/internal/provisioning/token"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/internal/util/testing/fsroot"
	"github.com/FuturFusion/operations-center/shared/api"
)

const (
	seedImageAccessSeed    = "seed"
	seedImageAccessChannel = "stable"
)

// TestTokenService_preparedSeedImageAccess covers the access to a prepared
// image after a leader change. Member A is the old leader. It prepared the
// image. Member B is the new leader. It changes the token seed. Both members
// have their own files, but share the database.
func TestTokenService_preparedSeedImageAccess(t *testing.T) {
	t.Parallel()

	otherSeeds := provisioning.TokenImageSeedConfigs{
		Install: api.SeedInstall{Version: "1", ForceReboot: true},
	}

	tests := []struct {
		name string

		// duringPrepare runs while member A generates the image.
		duringPrepare func(t *testing.T, w *seedImageWorld)

		// afterPrepare runs after member A stored the image.
		afterPrepare func(t *testing.T, w *seedImageWorld)

		assertErr       require.ErrorAssertionFunc
		wantGenerations int64
		wantRecords     int
	}{
		{
			name:          "public token seed",
			duringPrepare: noSeedImageChange,
			afterPrepare:  noSeedImageChange,

			assertErr:       require.NoError,
			wantGenerations: 0,
			wantRecords:     1,
		},
		{
			name: "case 1: the generation ends after the token seed became private",
			duringPrepare: func(t *testing.T, w *seedImageWorld) {
				t.Helper()

				w.setPublic(t, false)
			},
			afterPrepare: noSeedImageChange,

			assertErr:       errassert.NotFoundError,
			wantGenerations: 0,
			wantRecords:     1, // The late record of member A does not give access.
		},
		{
			name:          "case 2: an old leader still has the file",
			duringPrepare: noSeedImageChange,
			afterPrepare: func(t *testing.T, w *seedImageWorld) {
				t.Helper()

				w.setPublic(t, false)
			},

			assertErr:       errassert.NotFoundError,
			wantGenerations: 0,
			wantRecords:     0,
		},
		{
			name:          "case 3: public, private and public again with other content",
			duringPrepare: noSeedImageChange,
			afterPrepare: func(t *testing.T, w *seedImageWorld) {
				t.Helper()

				w.setPublic(t, false)
				w.setSeeds(t, otherSeeds)
				w.setPublic(t, true)
			},

			assertErr:       errassert.NotFoundError,
			wantGenerations: 0,
			wantRecords:     0,
		},
		{
			name:          "case 3b: public, private and public again with the same content",
			duringPrepare: noSeedImageChange,
			afterPrepare: func(t *testing.T, w *seedImageWorld) {
				t.Helper()

				w.setPublic(t, false)
				w.setPublic(t, true)
			},

			assertErr:       require.NoError,
			wantGenerations: 1, // The old file is not used.
			wantRecords:     1,
		},
		{
			name:          "case 4: deleted and created again with the same name and other content",
			duringPrepare: noSeedImageChange,
			afterPrepare: func(t *testing.T, w *seedImageWorld) {
				t.Helper()

				require.NoError(t, w.leader.svc.DeleteTokenSeedByName(t.Context(), w.tokenID, seedImageAccessSeed, true))
				_, err := w.leader.svc.CreateTokenSeed(t.Context(), provisioning.TokenSeed{Token: w.tokenID, Name: seedImageAccessSeed, Public: true, Seeds: otherSeeds})
				require.NoError(t, err)
			},

			assertErr:       errassert.NotFoundError,
			wantGenerations: 0,
			wantRecords:     0,
		},
		{
			name:          "case 4b: deleted and created again with the same name and the same content",
			duringPrepare: noSeedImageChange,
			afterPrepare: func(t *testing.T, w *seedImageWorld) {
				t.Helper()

				require.NoError(t, w.leader.svc.DeleteTokenSeedByName(t.Context(), w.tokenID, seedImageAccessSeed, true))
				_, err := w.leader.svc.CreateTokenSeed(t.Context(), provisioning.TokenSeed{Token: w.tokenID, Name: seedImageAccessSeed, Public: true})
				require.NoError(t, err)
			},

			assertErr:       require.NoError,
			wantGenerations: 1, // The old file is not used.
			wantRecords:     1,
		},
		{
			name:          "case 5: the token is deleted",
			duringPrepare: noSeedImageChange,
			afterPrepare: func(t *testing.T, w *seedImageWorld) {
				t.Helper()

				require.NoError(t, w.leader.svc.DeleteByUUID(t.Context(), w.tokenID))
			},

			assertErr:       errassert.NotFoundError,
			wantGenerations: 0,
			wantRecords:     0,
		},
		{
			name:          "case 5b: the token is removed automatically after its last use",
			duringPrepare: noSeedImageChange,
			afterPrepare: func(t *testing.T, w *seedImageWorld) {
				t.Helper()

				_, err := w.leader.svc.Consume(t.Context(), w.tokenID)
				require.NoError(t, err)
			},

			assertErr:       errassert.NotFoundError,
			wantGenerations: 0,
			wantRecords:     0,
		},
		{
			name:          "renamed to another name and back",
			duringPrepare: noSeedImageChange,
			afterPrepare: func(t *testing.T, w *seedImageWorld) {
				t.Helper()

				require.NoError(t, w.leader.svc.RenameTokenSeed(t.Context(), w.tokenID, seedImageAccessSeed, "other", true))
				require.NoError(t, w.leader.svc.RenameTokenSeed(t.Context(), w.tokenID, "other", seedImageAccessSeed, true))
			},

			assertErr:       require.NoError,
			wantGenerations: 1, // The old file is not used.
			wantRecords:     1,
		},
		{
			name:          "only the description changes",
			duringPrepare: noSeedImageChange,
			afterPrepare: func(t *testing.T, w *seedImageWorld) {
				t.Helper()

				tokenSeed := w.tokenSeed(t)
				tokenSeed.Description = "new description"
				require.NoError(t, w.leader.svc.UpdateTokenSeed(t.Context(), tokenSeed, true))
			},

			assertErr:       require.NoError,
			wantGenerations: 0,
			wantRecords:     1,
		},
		{
			name:          "the content changes and the token seed stays public",
			duringPrepare: noSeedImageChange,
			afterPrepare: func(t *testing.T, w *seedImageWorld) {
				t.Helper()

				w.setSeeds(t, otherSeeds)
			},

			// Content changes keep the image revision while the token seed stays public.
			// So the stored image is still served.
			assertErr:       require.NoError,
			wantGenerations: 0,
			wantRecords:     1,
		},
		{
			name:          "the database is not available",
			duringPrepare: noSeedImageChange,
			afterPrepare: func(t *testing.T, w *seedImageWorld) {
				t.Helper()

				w.setAccessErr(boom.Error)
			},

			assertErr:       boom.ErrorIs,
			wantGenerations: 0,
			wantRecords:     1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			w := newSeedImageWorld(t)

			w.duringGeneration = func() { tc.duringPrepare(t, w) }

			fingerprintID, err := w.oldLeader.svc.PrepareTokenSeedImage(t.Context(), w.tokenID, seedImageAccessSeed, api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, seedImageAccessChannel)
			require.NoError(t, err)
			w.waitForPreparedImage(t)
			require.Len(t, w.oldLeader.cachedImages(t), 1, "member A stores the prepared image")

			tc.afterPrepare(t, w)

			generationsBefore := w.generations.Load()

			// Run test
			contentFromNewLeader, errFromNewLeader := w.request(t, w.leader, fingerprintID)
			contentFromOldLeader, errFromOldLeader := w.request(t, w.oldLeader, fingerprintID)

			// Assert
			tc.assertErr(t, errFromNewLeader, "request through the new leader")
			tc.assertErr(t, errFromOldLeader, "request through the old leader")
			require.Equal(t, w.wantContent(errFromNewLeader), contentFromNewLeader, "the new leader only serves the image with access")
			require.Equal(t, w.wantContent(errFromOldLeader), contentFromOldLeader, "the old leader only serves the image with access")
			require.Equal(t, tc.wantGenerations, w.generations.Load()-generationsBefore, "a stored image is only used, if its image revision is current")
			require.Len(t, w.records.All(t), tc.wantRecords, "a request without access records no image")
		})
	}
}

func TestTokenService_seedImageStoredByOtherMember(t *testing.T) {
	t.Parallel()

	// Setup
	w := newSeedImageWorld(t)

	image, err := w.oldLeader.svc.GetSeekableTokenImageFromTokenSeed(t.Context(), w.tokenID, seedImageAccessSeed, api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, seedImageAccessChannel)
	require.NoError(t, err)
	require.NoError(t, image.Content.Close())

	generationsBefore := w.generations.Load()

	// Run test
	_, err = w.leader.svc.GetSeekableTokenImageFromTokenSeed(t.Context(), w.tokenID, seedImageAccessSeed, api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, seedImageAccessChannel)

	// Assert
	require.ErrorIs(t, err, provisioning.SeedImageStoredByMemberError{MemberID: w.oldLeader.id}, "the new leader forwards to the member storing the image")
	require.Equal(t, generationsBefore, w.generations.Load(), "the image is not generated a second time")
	copies, err := filepath.Glob(filepath.Join(w.leader.cacheDir, "*", "*.img"))
	require.NoError(t, err)
	require.Empty(t, copies, "the new leader stores no copy")

	records := w.records.All(t)
	require.Len(t, records, 1)
	require.Equal(t, w.oldLeader.id, records[0].MemberID, "the record of the member storing the image is kept")
}

func TestTokenService_prepareSeedImageStoredByOtherMember(t *testing.T) {
	t.Parallel()

	// Setup
	w := newSeedImageWorld(t)

	_, err := w.oldLeader.svc.PrepareTokenSeedImage(t.Context(), w.tokenID, seedImageAccessSeed, api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, seedImageAccessChannel)
	require.NoError(t, err)
	w.waitForPreparedImage(t)

	// The new leader took over the record while the old leader was offline.
	w.records.repo.SetMember(w.leader.id)

	generationsBefore := w.generations.Load()

	// Run test
	_, err = w.oldLeader.svc.PrepareTokenSeedImage(t.Context(), w.tokenID, seedImageAccessSeed, api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, seedImageAccessChannel)

	// Assert
	require.NoError(t, err, "The image is prepared, because another member stores it")
	require.Equal(t, generationsBefore, w.generations.Load(), "The image is not generated a second time")
	require.Empty(t, w.oldLeader.cachedImages(t), "The old leader removes its leftover copy")

	records := w.records.All(t)
	require.Len(t, records, 1, "The image has one record")
	require.Equal(t, w.leader.id, records[0].MemberID, "The record of the member storing the image is kept")
}

func noSeedImageChange(t *testing.T, _ *seedImageWorld) {
	t.Helper()
}

// seedImageWorld is a cluster of two members, which share the database.
type seedImageWorld struct {
	tokenID      uuid.UUID
	imageContent string

	mu         sync.Mutex
	tokenSeeds map[string]provisioning.TokenSeed
	token      *provisioning.Token
	accessErr  error

	// duringGeneration runs once, while an image is generated.
	duringGeneration func()

	// generations counts how often an image is generated.
	generations atomic.Int64

	records   *seedImageRecords
	oldLeader *seedImageMember
	leader    *seedImageMember
}

type seedImageMember struct {
	id       int64
	svc      provisioning.TokenService
	cacheDir string
}

func newSeedImageWorld(t *testing.T) *seedImageWorld {
	t.Helper()

	w := &seedImageWorld{
		tokenID:      uuidA,
		imageContent: strings.Repeat("incus-os-0123456789", 2500) + strings.Repeat("\x00", 64*1024) + strings.Repeat("incus-os-0123456789", 2500),
		tokenSeeds:   map[string]provisioning.TokenSeed{},
		records:      &seedImageRecords{repo: mediarecordtest.NewRepo()},
	}

	w.token = &provisioning.Token{UUID: w.tokenID, UsesRemaining: 1, ExpireAt: time.Now().Add(time.Hour), Channel: seedImageAccessChannel, AutoRemove: true}
	w.tokenSeeds[seedImageAccessSeed] = provisioning.TokenSeed{Token: w.tokenID, Name: seedImageAccessSeed, Public: true, ImageRevision: uuid.NewString()}

	var compressed bytes.Buffer

	gzipWriter := gzip.NewWriter(&compressed)

	_, err := gzipWriter.Write([]byte(w.imageContent))
	require.NoError(t, err)
	require.NoError(t, gzipWriter.Close())

	certPEM, keyPEM, err := incustls.GenerateMemCert(false, false)
	require.NoError(t, err)

	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)

	w.oldLeader = w.newMember(t, 1, compressed.Bytes(), cert)
	w.leader = w.newMember(t, 2, compressed.Bytes(), cert)

	return w
}

func (w *seedImageWorld) newMember(t *testing.T, id int64, compressed []byte, cert tls.Certificate) *seedImageMember {
	t.Helper()

	cacheDir := t.TempDir()
	records := mediarecordtest.ClusterRecords(w.records.repo, twoMemberCluster{localID: id}, provisioning.MediaTypeSeedImage, time.Hour)
	imageFlasher := flasher.New("https://operations-center.local:8443", cert, flasher.WithCacheRoot(fsroot.Open(t, cacheDir)), flasher.WithMediaRecords(records), flasher.WithCacheUsage(func() (domain.UsageInformation, error) {
		return domain.UsageInformation{TotalSpaceBytes: 1 << 40, AvailableSpaceBytes: 1 << 40}, nil
	}))

	updateUUID := uuid.MustParse("6c1ea9a2-8f1c-4a4f-9f2d-3e5b7c9d1a20")

	updateSvc := &svcMock.UpdateServiceMock{
		GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
			return provisioning.Updates{{UUID: updateUUID}}, nil
		},
		GetUpdateAllFilesFunc: func(ctx context.Context, id uuid.UUID) (provisioning.UpdateFiles, error) {
			return provisioning.UpdateFiles{{Filename: "IncusOS_1.iso.gz", Type: images.UpdateFileTypeImageISO, Architecture: images.UpdateFileArchitecture64BitX86}}, nil
		},
		GetUpdateFileByFilenameFunc: func(ctx context.Context, id uuid.UUID, filename string) (io.ReadCloser, int, error) {
			return &generationCountingReader{Reader: bytes.NewReader(compressed), world: w}, len(compressed), nil
		},
	}

	channelSvc := &svcMock.ChannelServiceMock{
		GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Channel, error) {
			return &provisioning.Channel{Name: name}, nil
		},
	}

	client := &adapterMock.TokenClientPortMock{
		GetSecurityConfigFunc: func(ctx context.Context, server provisioning.Server) (provisioning.ServerSystemSecurity, error) {
			return provisioning.ServerSystemSecurity{}, nil
		},
	}

	svc := provisioningToken.New(w.repo(), updateSvc, channelSvc, imageFlasher, client)

	return &seedImageMember{id: id, svc: svc, cacheDir: cacheDir}
}

// repo returns the token repo of the shared database.
func (w *seedImageWorld) repo() *mock.TokenRepoMock {
	return &mock.TokenRepoMock{
		GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Token, error) {
			w.mu.Lock()
			defer w.mu.Unlock()

			if w.token == nil || w.token.UUID != id {
				return nil, domain.NewErrorf(domain.ErrNotFound, "", "Token not found")
			}

			token := *w.token

			return &token, nil
		},
		UpdateFunc: func(ctx context.Context, token provisioning.Token) error {
			w.mu.Lock()
			defer w.mu.Unlock()

			w.token = &token

			return nil
		},
		DeleteByUUIDFunc: func(ctx context.Context, id uuid.UUID) error {
			w.mu.Lock()
			defer w.mu.Unlock()

			w.token = nil
			w.tokenSeeds = map[string]provisioning.TokenSeed{}

			return nil
		},
		GetTokenSeedAllNamesFunc: func(ctx context.Context, id uuid.UUID) ([]string, error) {
			w.mu.Lock()
			defer w.mu.Unlock()

			names := make([]string, 0, len(w.tokenSeeds))
			for name := range w.tokenSeeds {
				names = append(names, name)
			}

			return names, nil
		},
		GetTokenSeedByNameFunc: func(ctx context.Context, id uuid.UUID, name string) (*provisioning.TokenSeed, error) {
			w.mu.Lock()
			defer w.mu.Unlock()

			tokenSeed, ok := w.tokenSeeds[name]
			if !ok {
				return nil, domain.NewErrorf(domain.ErrNotFound, "", "Token seed not found")
			}

			return &tokenSeed, nil
		},
		GetTokenSeedImageAccessFunc: func(ctx context.Context, id uuid.UUID, name string) (provisioning.TokenSeedImageAccess, error) {
			w.mu.Lock()
			defer w.mu.Unlock()

			if w.accessErr != nil {
				return provisioning.TokenSeedImageAccess{}, w.accessErr
			}

			tokenSeed, ok := w.tokenSeeds[name]
			if !ok {
				return provisioning.TokenSeedImageAccess{}, domain.NewErrorf(domain.ErrNotFound, "", "Token seed not found")
			}

			return provisioning.TokenSeedImageAccess{Public: tokenSeed.Public, ImageRevision: tokenSeed.ImageRevision}, nil
		},
		CreateTokenSeedFunc: func(ctx context.Context, tokenSeed provisioning.TokenSeed) (int64, error) {
			w.mu.Lock()
			defer w.mu.Unlock()

			w.tokenSeeds[tokenSeed.Name] = tokenSeed

			return 1, nil
		},
		UpdateTokenSeedFunc: func(ctx context.Context, tokenSeed provisioning.TokenSeed) error {
			w.mu.Lock()
			defer w.mu.Unlock()

			w.tokenSeeds[tokenSeed.Name] = tokenSeed

			return nil
		},
		RenameTokenSeedFunc: func(ctx context.Context, id uuid.UUID, oldName string, newName string, imageRevision string) error {
			w.mu.Lock()
			defer w.mu.Unlock()

			tokenSeed := w.tokenSeeds[oldName]
			delete(w.tokenSeeds, oldName)

			tokenSeed.Name = newName
			tokenSeed.ImageRevision = imageRevision
			w.tokenSeeds[newName] = tokenSeed

			return nil
		},
		DeleteTokenSeedByNameFunc: func(ctx context.Context, id uuid.UUID, name string) error {
			w.mu.Lock()
			defer w.mu.Unlock()

			delete(w.tokenSeeds, name)

			return nil
		},
	}
}

func (w *seedImageWorld) tokenSeed(t *testing.T) provisioning.TokenSeed {
	t.Helper()

	w.mu.Lock()
	defer w.mu.Unlock()

	return w.tokenSeeds[seedImageAccessSeed]
}

// setPublic changes the token seed through the new leader.
func (w *seedImageWorld) setPublic(t *testing.T, public bool) {
	t.Helper()

	tokenSeed := w.tokenSeed(t)
	tokenSeed.Public = public

	require.NoError(t, w.leader.svc.UpdateTokenSeed(t.Context(), tokenSeed, true))
}

// setSeeds changes the token seed through the new leader.
func (w *seedImageWorld) setSeeds(t *testing.T, seeds provisioning.TokenImageSeedConfigs) {
	t.Helper()

	tokenSeed := w.tokenSeed(t)
	tokenSeed.Seeds = seeds

	require.NoError(t, w.leader.svc.UpdateTokenSeed(t.Context(), tokenSeed, true))
}

func (w *seedImageWorld) setAccessErr(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.accessErr = err
}

func (w *seedImageWorld) member(id int64) *seedImageMember {
	if id == w.oldLeader.id {
		return w.oldLeader
	}

	return w.leader
}

// request asks leader for the image like the API handler does. The leader
// forwards the request to the member, which stores the image.
func (w *seedImageWorld) request(t *testing.T, leader *seedImageMember, fingerprintID string) (string, error) {
	t.Helper()

	memberID, available, err := leader.svc.PreparedTokenSeedImageHolder(t.Context(), w.tokenID, seedImageAccessSeed, api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, seedImageAccessChannel, fingerprintID)
	if err != nil {
		return "", err
	}

	server := leader
	if available {
		server = w.member(memberID)
	}

	image, err := server.svc.GetPreparedTokenSeedImage(t.Context(), w.tokenID, seedImageAccessSeed, api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, seedImageAccessChannel, fingerprintID)
	if err != nil {
		return "", err
	}

	defer func() { _ = image.Content.Close() }()

	content, err := io.ReadAll(image.Content)
	require.NoError(t, err)

	return string(content), nil
}

// wantContent returns the content a request returns: nothing on error.
func (w *seedImageWorld) wantContent(err error) string {
	if err != nil {
		return ""
	}

	return w.imageContent
}

// waitForPreparedImage waits until member A stored the image, which it
// prepares in the background, and recorded it.
func (w *seedImageWorld) waitForPreparedImage(t *testing.T) {
	t.Helper()

	require.Eventually(t, func() bool {
		entries, err := os.ReadDir(filepath.Join(w.oldLeader.cacheDir, "public"))
		if err != nil || !slices.ContainsFunc(entries, func(entry os.DirEntry) bool {
			return strings.HasSuffix(entry.Name(), ".img")
		}) {
			return false
		}

		medias, err := w.records.repo.GetAllWithFilter(t.Context(), provisioning.MediaFilter{})

		return err == nil && len(medias) > 0
	}, 10*time.Second, 10*time.Millisecond, "member A prepares the image in the background")
}

func (m *seedImageMember) cachedImages(t *testing.T) []string {
	t.Helper()

	entries, err := os.ReadDir(filepath.Join(m.cacheDir, "public"))
	require.NoError(t, err)

	var names []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".img") {
			names = append(names, entry.Name())
		}
	}

	return names
}

type seedImageRecords struct {
	repo *mediarecordtest.Repo
}

func (r *seedImageRecords) All(t *testing.T) provisioning.Medias {
	t.Helper()

	medias, err := r.repo.GetAllWithFilter(t.Context(), provisioning.MediaFilter{})
	require.NoError(t, err)

	return medias
}

// generationCountingReader counts a generation, when the compressed image is
// read for the first time.
type generationCountingReader struct {
	io.Reader

	world   *seedImageWorld
	counted bool
}

func (r *generationCountingReader) Read(p []byte) (int, error) {
	if !r.counted {
		r.counted = true
		r.world.generations.Add(1)

		r.world.mu.Lock()
		duringGeneration := r.world.duringGeneration
		r.world.duringGeneration = nil
		r.world.mu.Unlock()

		if duringGeneration != nil {
			duringGeneration()
		}
	}

	return r.Reader.Read(p)
}

func (r *generationCountingReader) Close() error {
	return nil
}

// twoMemberCluster is a cluster of the online members 1 and 2.
type twoMemberCluster struct {
	memberfiles.Cluster

	localID int64
}

func (c twoMemberCluster) LocalMemberID() (int64, error) {
	return c.localID, nil
}

func (twoMemberCluster) GetMembersByID(context.Context) (map[int64]cowsqldb.NodeInfo, error) {
	return map[int64]cowsqldb.NodeInfo{
		1: {ID: 1, Name: "m1", Heartbeat: time.Now()},
		2: {ID: 2, Name: "m2", Heartbeat: time.Now()},
	}, nil
}

func (twoMemberCluster) HeartbeatOfflineThreshold() time.Duration {
	return time.Minute
}
