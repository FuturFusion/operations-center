package channel

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"sort"
	"strconv"

	"github.com/google/uuid"
	"github.com/lxc/incus-os/incus-osd/api/images"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/lifecycle"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/shared/api"
	"github.com/FuturFusion/operations-center/shared/api/system"
)

type channelService struct {
	repo       provisioning.ChannelRepo
	clusterSvc provisioning.ClusterService
	serverSvc  provisioning.ServerService
	tokenSvc   provisioning.TokenService
	updateSvc  provisioning.UpdateService
}

var _ provisioning.ChannelService = &channelService{}

func New(repo provisioning.ChannelRepo, updateSvc provisioning.UpdateService) *channelService {
	service := &channelService{
		repo:      repo,
		updateSvc: updateSvc,
	}

	// Register for the UpdatesValidateSignal to validate the updates channels.
	// The way through signals is chosen here to prevent a dependency cycle
	// between the config and the provisioning package.
	listenerKey := uuid.New().String()
	lifecycle.UpdatesValidateSignal.AddListenerWithErr(service.validateUpdatesConfig, listenerKey)
	runtime.AddCleanup(service, func(listenerKey string) {
		lifecycle.UpdatesValidateSignal.RemoveListener(listenerKey)
	}, listenerKey)

	return service
}

func (s *channelService) SetServerService(serverSvc provisioning.ServerService) {
	s.serverSvc = serverSvc
}

func (s *channelService) SetClusterService(clusterSvc provisioning.ClusterService) {
	s.clusterSvc = clusterSvc
}

func (s *channelService) SetTokenService(tokenSvc provisioning.TokenService) {
	s.tokenSvc = tokenSvc
}

func (s *channelService) Create(ctx context.Context, newChannel provisioning.Channel) (provisioning.Channel, error) {
	err := newChannel.ValidateCreate()
	if err != nil {
		return provisioning.Channel{}, err
	}

	newChannel.ID, err = s.repo.Create(ctx, newChannel)
	if err != nil {
		return provisioning.Channel{}, err
	}

	return newChannel, nil
}

func (s *channelService) GetAll(ctx context.Context) (provisioning.Channels, error) {
	return s.repo.GetAll(ctx)
}

func (s *channelService) GetAllNames(ctx context.Context) ([]string, error) {
	return s.repo.GetAllNames(ctx)
}

func (s *channelService) GetByName(ctx context.Context, name string) (*provisioning.Channel, error) {
	if name == "" {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Channel name cannot be empty")
	}

	return s.repo.GetByName(ctx, name)
}

func (s *channelService) Update(ctx context.Context, newChannel provisioning.Channel) error {
	err := newChannel.Validate()
	if err != nil {
		return err
	}

	return s.repo.Update(ctx, newChannel)
}

func (s *channelService) DeleteByName(ctx context.Context, name string) error {
	if name == "" {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Channel name cannot be empty")
	}

	updatesConfig := config.GetUpdates()
	if name == updatesConfig.UpdatesDefaultChannel || name == updatesConfig.ServerDefaultChannel {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Channel %q is configured as default channel and can not be deleted", name).
			WithHintf(`Change "updates.updates_default_channel" and "updates.server_default_channel" to another channel first.`).
			WithDetail("channel", name)
	}

	return transaction.Do(ctx, func(ctx context.Context) error {
		updates, err := s.updateSvc.GetUpdatesByAssignedChannelName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get updates assigned to channel %q: %w", name, err)
		}

		if len(updates) > 0 {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Channel %q is assigned to %d updates and can not be deleted", name, len(updates)).
				WithHintf("Assign the updates to another channel first.").
				WithDetail("channel", name).
				WithDetail("update_count", strconv.Itoa(len(updates)))
		}

		servers, err := s.serverSvc.GetAll(ctx)
		if err != nil {
			return fmt.Errorf("Failed to fetch servers: %w", err)
		}

		for _, server := range servers {
			// The database references the assigned channel. The channel reported in the version data can differ.
			if name == server.Channel {
				return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Channel %q is used by server %q and can not be deleted", name, server.Name).
					WithHintf("Move the server to another update channel first.").
					WithDetail("channel", name).
					WithDetail("server", server.Name)
			}
		}

		clusters, err := s.clusterSvc.GetAll(ctx)
		if err != nil {
			return fmt.Errorf("Failed to fetch clusters: %w", err)
		}

		for _, cluster := range clusters {
			if name == cluster.Channel {
				return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Channel %q is used by cluster %q and can not be deleted", name, cluster.Name).
					WithHintf("Move the cluster to another update channel first.").
					WithDetail("channel", name).
					WithDetail("cluster", cluster.Name)
			}
		}

		tokens, err := s.tokenSvc.GetAll(ctx)
		if err != nil {
			return fmt.Errorf("Failed to fetch tokens: %w", err)
		}

		for _, token := range tokens {
			if name == token.Channel {
				return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Channel %q is used by token %q and can not be deleted", name, token.UUID.String()).
					WithHintf("Move the token to another update channel or remove the token first.").
					WithDetail("channel", name).
					WithDetail("token", token.UUID.String())
			}
		}

		err = s.repo.DeleteByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to delete channel: %w", err)
		}

		return nil
	})
}

func (s channelService) validateUpdatesConfig(ctx context.Context, su system.Updates) error {
	if su.UpdatesDefaultChannel == "" {
		return domain.NewValidationErrf(`Invalid config, "updates.updates_default_channel" can not be empty`)
	}

	_, err := s.repo.GetByName(ctx, su.UpdatesDefaultChannel)
	if err != nil {
		return domain.NewValidationErrf(`Invalid config, failed to get "updates.updates_default_channel": %v`, err)
	}

	if su.ServerDefaultChannel == "" {
		return domain.NewValidationErrf(`Invalid config, "updates.server_default_channel" can not be empty`)
	}

	_, err = s.repo.GetByName(ctx, su.ServerDefaultChannel)
	if err != nil {
		return domain.NewValidationErrf(`Invalid config, failed to get "updates.server_default_channel": %v`, err)
	}

	return nil
}

func (s channelService) GetChangelogByName(ctx context.Context, name string, architecture images.UpdateFileArchitecture) (api.UpdateChangelogs, error) {
	updates, err := s.updateSvc.GetAllWithFilter(ctx, provisioning.UpdateFilter{
		Channel: new(name),
	})
	if err != nil {
		return nil, fmt.Errorf("Failed to get updates for channel %q: %w", name, err)
	}

	if len(updates) == 0 {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Channel %q does not contain any updates, so it has no changelog", name).
			WithHintf("Assign an update to the channel first.").
			WithDetail("channel", name)
	}

	sort.Sort(updates)

	// Updates with the same version have the same changes. Keep one per version.
	updates = slices.CompactFunc(updates, func(a provisioning.Update, b provisioning.Update) bool {
		return a.Version == b.Version
	})

	if len(updates) == 1 {
		changelog, err := s.updateSvc.GetChangelog(ctx, updates[0].UUID, uuid.Nil, architecture)
		if err != nil {
			return nil, fmt.Errorf("Failed to get changelog for update %s: %w", updates[0].UUID.String(), err)
		}

		return api.UpdateChangelogs{changelog}, nil
	}

	channelChangelog := make(api.UpdateChangelogs, 0, len(updates)-1)
	for i := range updates[:len(updates)-1] {
		currentID := updates[i].UUID
		priorID := updates[i+1].UUID

		changelog, err := s.updateSvc.GetChangelog(ctx, currentID, priorID, architecture)
		if err != nil {
			return nil, fmt.Errorf("Failed to get changelog for update %s: %w", currentID.String(), err)
		}

		channelChangelog = append(channelChangelog, changelog)
	}

	return channelChangelog, nil
}
