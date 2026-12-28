// Package statistics counts the provisioning entities.
package statistics

import (
	"context"
	"iter"
	"maps"
	"slices"
	"time"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/shared/api"
)

type statisticsService struct {
	repo provisioning.StatisticsRepo

	now func() time.Time
}

var _ provisioning.StatisticsService = statisticsService{}

type Option func(s *statisticsService)

func WithNow(now func() time.Time) Option {
	return func(s *statisticsService) {
		s.now = now
	}
}

func New(repo provisioning.StatisticsRepo, opts ...Option) statisticsService {
	s := statisticsService{
		repo: repo,
		now:  time.Now,
	}

	for _, opt := range opts {
		opt(&s)
	}

	return s
}

func (s statisticsService) Get(ctx context.Context) (provisioning.Statistics, error) {
	statistics, err := s.repo.Get(ctx, s.now())
	if err != nil {
		return provisioning.Statistics{}, err
	}

	serverKeys := make([]provisioning.ServerStatisticsKey, 0, len(api.ServerTypes)*len(api.ServerStatuses))
	for serverType := range api.ServerTypes {
		for status := range api.ServerStatuses {
			serverKeys = append(serverKeys, provisioning.ServerStatisticsKey{Type: serverType, Status: status})
		}
	}

	statistics.Servers = withKeys(statistics.Servers, slices.Values(serverKeys))
	statistics.Clusters = withKeys(statistics.Clusters, maps.Keys(api.ClusterStatuses))
	statistics.ClusterOperations = withKeys(statistics.ClusterOperations, maps.Keys(api.ClusterUpdatesInProgress))
	statistics.Tokens = withKeys(statistics.Tokens, slices.Values(provisioning.TokenStatuses))

	return statistics, nil
}

// withKeys adds the missing keys with a count of 0. It keeps all existing counts.
func withKeys[K comparable](counts map[K]int, keys iter.Seq[K]) map[K]int {
	filled := make(map[K]int, len(counts))
	for key := range keys {
		filled[key] = 0
	}

	maps.Copy(filled, counts)

	return filled
}
