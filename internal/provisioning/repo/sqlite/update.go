package sqlite

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/FuturFusion/operations-center/internal/cluster/memberfiles"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/sqlite/entities"
	"github.com/FuturFusion/operations-center/internal/sql/sqlite"
	"github.com/FuturFusion/operations-center/internal/sql/sqlite/query"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/shared/api"
)

type update struct {
	db sqlite.DBTX
}

var (
	_ provisioning.UpdateRepo           = &update{}
	_ memberfiles.FileTargetRepo        = &update{}
	_ memberfiles.PendingFileTargetRepo = &update{}
)

func NewUpdate(db sqlite.DBTX) *update {
	return &update{
		db: db,
	}
}

func (u update) Upsert(ctx context.Context, in provisioning.Update) error {
	return transaction.ForceTx(ctx, transaction.GetDBTX(ctx, u.db), func(ctx context.Context, tx transaction.TX) error {
		_, err := entities.GetUpdate(ctx, transaction.GetDBTX(ctx, u.db), in.UUID)
		if errors.Is(err, domain.ErrNotFound) {
			_, err = entities.CreateUpdate(ctx, transaction.GetDBTX(ctx, u.db), in)
			if err != nil {
				return err
			}
		}

		if err != nil {
			return err
		}

		err = entities.UpdateUpdate(ctx, tx, in.UUID, in)
		if err != nil {
			return err
		}

		return nil
	})
}

func (u update) AssignChannels(ctx context.Context, id uuid.UUID, channelNames []string) error {
	err := transaction.ForceTx(ctx, u.db, func(ctx context.Context, tx transaction.TX) error {
		update, err := entities.GetUpdate(ctx, tx, id)
		if err != nil {
			return err
		}

		return entities.UpdateUpdateChannels(ctx, tx, update.ID, channelNames)
	})
	if err != nil {
		return err
	}

	return nil
}

func (u update) GetAll(ctx context.Context) (provisioning.Updates, error) {
	var updates provisioning.Updates

	err := transaction.ForceTx(ctx, transaction.GetDBTX(ctx, u.db), func(ctx context.Context, tx transaction.TX) error {
		var err error
		updates, err = entities.GetUpdates(ctx, transaction.GetDBTX(ctx, u.db))
		if err != nil {
			return err
		}

		return u.enrichChannels(ctx, tx, updates)
	})
	if err != nil {
		return nil, err
	}

	return updates, nil
}

func (u update) GetAllWithFilter(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
	var updates provisioning.Updates

	err := transaction.ForceTx(ctx, transaction.GetDBTX(ctx, u.db), func(ctx context.Context, tx transaction.TX) error {
		var err error
		updates, err = entities.GetUpdates(ctx, transaction.GetDBTX(ctx, u.db), filter)
		if err != nil {
			return err
		}

		return u.enrichChannels(ctx, tx, updates)
	})
	if err != nil {
		return nil, err
	}

	return updates, nil
}

func (u update) GetAllUUIDs(ctx context.Context) ([]uuid.UUID, error) {
	return transaction.DoAndReturn(ctx, func(ctx context.Context) ([]uuid.UUID, error) {
		return entities.GetUpdateNames(ctx, transaction.GetDBTX(ctx, u.db))
	})
}

func (u update) GetAllUUIDsWithFilter(ctx context.Context, filter provisioning.UpdateFilter) ([]uuid.UUID, error) {
	return transaction.DoAndReturn(ctx, func(ctx context.Context) ([]uuid.UUID, error) {
		return entities.GetUpdateNames(ctx, transaction.GetDBTX(ctx, u.db), filter)
	})
}

func (u update) GetByUUID(ctx context.Context, id uuid.UUID) (*provisioning.Update, error) {
	var update *provisioning.Update

	err := transaction.ForceTx(ctx, transaction.GetDBTX(ctx, u.db), func(ctx context.Context, tx transaction.TX) error {
		var err error

		update, err = entities.GetUpdate(ctx, tx, id)
		if err != nil {
			return err
		}

		updates := provisioning.Updates{*update}
		err = u.enrichChannels(ctx, tx, updates)
		*update = updates[0]
		return err
	})
	if err != nil {
		return nil, err
	}

	return update, nil
}

func (u update) enrichChannels(ctx context.Context, tx transaction.TX, updates provisioning.Updates) error {
	for i := range updates {
		channels, err := entities.GetUpdateChannels(ctx, tx, updates[i].ID)
		if err != nil {
			return err
		}

		channelNames := make([]string, 0, len(channels))
		for _, channel := range channels {
			channelNames = append(channelNames, channel.Name)
		}

		updates[i].Channels = channelNames
	}

	return nil
}

func (u update) DeleteByUUID(ctx context.Context, id uuid.UUID) error {
	return transaction.Do(ctx, func(ctx context.Context) error {
		return entities.DeleteUpdate(ctx, transaction.GetDBTX(ctx, u.db), id)
	})
}

func (u update) GetUpdatesByAssignedChannelName(ctx context.Context, name string, filter ...provisioning.UpdateFilter) (provisioning.Updates, error) {
	var updates provisioning.Updates

	err := transaction.ForceTx(ctx, transaction.GetDBTX(ctx, u.db), func(ctx context.Context, tx transaction.TX) error {
		var err error
		updates, err = entities.GetUpdatesByAssignedChannelName(ctx, transaction.GetDBTX(ctx, u.db), name, filter...)
		if err != nil {
			return err
		}

		return u.enrichChannels(ctx, tx, updates)
	})
	if err != nil {
		return nil, err
	}

	return updates, nil
}

// GetUnitsByTarget returns the files of the ready updates stored on the member memberID.
func (u update) GetUnitsByTarget(ctx context.Context, memberID int64) ([]memberfiles.Unit, error) {
	return transaction.DoAndReturn(ctx, func(ctx context.Context) ([]memberfiles.Unit, error) {
		return u.unitsByTarget(ctx, memberID, api.UpdateStatusReady)
	})
}

// DeletePendingUnitsByTarget deletes the pending updates of the member memberID and returns their files.
// The next refresh downloads these updates again.
func (u update) DeletePendingUnitsByTarget(ctx context.Context, memberID int64) ([]memberfiles.Unit, error) {
	return transaction.DoAndReturn(ctx, func(ctx context.Context) ([]memberfiles.Unit, error) {
		units, err := u.unitsByTarget(ctx, memberID, api.UpdateStatusPending)
		if err != nil {
			return nil, err
		}

		for _, unit := range units {
			_, err = transaction.GetDBTX(ctx, u.db).ExecContext(ctx, `DELETE FROM updates WHERE id = ?`, unit.ID)
			if err != nil {
				return nil, err
			}
		}

		return units, nil
	})
}

func (u update) unitsByTarget(ctx context.Context, memberID int64, status api.UpdateStatus) ([]memberfiles.Unit, error) {
	var units []memberfiles.Unit

	err := query.Scan(ctx, transaction.GetDBTX(ctx, u.db), `SELECT id, uuid FROM updates WHERE member_id = ? AND status = ?`, func(scan func(dest ...any) error) error {
		var unit memberfiles.Unit

		err := scan(&unit.ID, &unit.Name)
		if err != nil {
			return err
		}

		unit.Store = memberfiles.StoreUpdates
		units = append(units, unit)

		return nil
	}, memberID, status)
	if err != nil {
		return nil, err
	}

	return units, nil
}

// SetUnitTarget records that the member memberID stores the files of the update unit.
func (u update) SetUnitTarget(ctx context.Context, unit memberfiles.Unit, memberID int64) error {
	return transaction.Do(ctx, func(ctx context.Context) error {
		_, err := transaction.GetDBTX(ctx, u.db).ExecContext(ctx, `UPDATE updates SET member_id = ? WHERE id = ?`, memberID, unit.ID)
		return err
	})
}
