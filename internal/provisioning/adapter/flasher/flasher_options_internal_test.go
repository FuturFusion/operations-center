package flasher

import (
	"context"
	"crypto/tls"
	"testing"
	"time"

	"github.com/google/uuid"
	incustls "github.com/lxc/incus/v7/shared/tls"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/cluster/memberfiles"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/mediarecord"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/mediarecord/mediarecordtest"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/internal/util/testing/fsroot"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestNew_WithCacheUsage(t *testing.T) {
	certPEM, keyPEM, err := incustls.GenerateMemCert(false, false)
	require.NoError(t, err)

	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)

	noSpace := func() (domain.UsageInformation, error) {
		return domain.UsageInformation{TotalSpaceBytes: 100, AvailableSpaceBytes: 1}, nil
	}

	tests := []struct {
		name    string
		options func(t *testing.T) []Option
	}{
		{
			name: "cache root first",
			options: func(t *testing.T) []Option {
				t.Helper()

				return []Option{WithCacheRoot(fsroot.Open(t, t.TempDir())), WithCacheUsage(noSpace)}
			},
		},
		{
			name: "cache usage first",
			options: func(t *testing.T) []Option {
				t.Helper()

				return []Option{WithCacheUsage(noSpace), WithCacheRoot(fsroot.Open(t, t.TempDir()))}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			flasher := New("https://operations-center.local:8443", cert, tc.options(t)...)

			err := flasher.cache.checkFreeSpace(1)

			errassert.DomainError(domain.ErrConstraintViolation, api.ErrorReasonInsufficientStorage)(t, err)
		})
	}
}

func TestNew_optionOrder(t *testing.T) {
	t.Parallel()

	certPEM, keyPEM, err := incustls.GenerateMemCert(false, false)
	require.NoError(t, err)

	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)

	noLeader := WithLeaderContext(func(context.Context) (context.Context, context.CancelFunc, bool) {
		return nil, nil, false
	})

	targets := memberfiles.NewTargets(func() memberfiles.Cluster { return nil })
	records := WithMediaRecords(mediarecord.New(mediarecordtest.NewRepo(), targets, provisioning.MediaTypeSeedImage, time.Hour))

	tests := []struct {
		name    string
		options func(cacheRoot Option) []Option
	}{
		{
			name: "cache root first",
			options: func(cacheRoot Option) []Option {
				return []Option{cacheRoot, noLeader, records}
			},
		},
		{
			name: "cache root last",
			options: func(cacheRoot Option) []Option {
				return []Option{noLeader, records, cacheRoot}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			cacheRoot := WithCacheRoot(fsroot.Open(t, t.TempDir()))

			// Run test
			flasher := New("https://operations-center.local:8443", cert, tc.options(cacheRoot)...)
			_, prepareErr := flasher.PrepareSeededImage(t.Context(), testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(gzipSource(t, testContent)))

			// Assert
			require.ErrorIs(t, prepareErr, errNotLeader)
			require.NotNil(t, flasher.cache.records)
		})
	}
}
