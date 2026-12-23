package inventory

import (
	"context"
)

type statisticsService struct {
	repo StatisticsRepo
}

var _ StatisticsService = statisticsService{}

func NewStatisticsService(repo StatisticsRepo) statisticsService {
	return statisticsService{
		repo: repo,
	}
}

func (s statisticsService) Get(ctx context.Context) (Statistics, error) {
	return s.repo.Get(ctx)
}
