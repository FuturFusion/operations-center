package sqlite

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/FuturFusion/operations-center/internal/cluster/memberfiles"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/image"
	"github.com/FuturFusion/operations-center/internal/image/repo/sqlite/entities"
	"github.com/FuturFusion/operations-center/internal/sql/sqlite"
	"github.com/FuturFusion/operations-center/internal/sql/sqlite/query"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
)

type incusImage struct {
	db sqlite.DBTX
}

var (
	_ image.ImageIncusRepo       = &incusImage{}
	_ memberfiles.FileTargetRepo = &incusImage{}
)

func NewIncusImage(db sqlite.DBTX) *incusImage {
	return &incusImage{
		db: db,
	}
}

func (i incusImage) Create(ctx context.Context, in image.IncusImage) (int64, error) {
	return transaction.DoAndReturn(ctx, func(ctx context.Context) (int64, error) {
		return entities.CreateIncusImage(ctx, transaction.GetDBTX(ctx, i.db), in)
	})
}

func (i incusImage) GetAll(ctx context.Context) (image.IncusImages, error) {
	return i.getAllWithFilter(ctx, nil)
}

func (i incusImage) GetAllWithFilter(ctx context.Context, filter image.IncusImageFilter) (image.IncusImages, error) {
	return i.getAllWithFilter(ctx, &filter)
}

func (i incusImage) getAllWithFilter(ctx context.Context, filter *image.IncusImageFilter) (image.IncusImages, error) {
	return transaction.DoAndReturn(ctx, func(ctx context.Context) (image.IncusImages, error) {
		var servers image.IncusImages
		var err error

		if filter == nil {
			servers, err = entities.GetIncusImages(ctx, transaction.GetDBTX(ctx, i.db))
		} else {
			servers, err = entities.GetIncusImages(ctx, transaction.GetDBTX(ctx, i.db), *filter)
		}

		if err != nil {
			return nil, err
		}

		return servers, nil
	})
}

func (i incusImage) ExistsByName(ctx context.Context, source string, name string) (bool, error) {
	return transaction.DoAndReturn(ctx, func(ctx context.Context) (bool, error) {
		return entities.IncusImageExists(ctx, transaction.GetDBTX(ctx, i.db), source, name)
	})
}

func (i incusImage) GetByName(ctx context.Context, source string, name string) (*image.IncusImage, error) {
	return transaction.DoAndReturn(ctx, func(ctx context.Context) (*image.IncusImage, error) {
		incusImage, err := entities.GetIncusImage(ctx, transaction.GetDBTX(ctx, i.db), source, name)
		if err != nil {
			return nil, err
		}

		return incusImage, nil
	})
}

func (i incusImage) Update(ctx context.Context, in image.IncusImage) error {
	return transaction.ForceTx(ctx, transaction.GetDBTX(ctx, i.db), func(ctx context.Context, tx transaction.TX) error {
		return entities.UpdateIncusImage(ctx, tx, in.Source, in.Name, in)
	})
}

// Upsert creates the image or updates it, keeping the member storing its files.
func (i incusImage) Upsert(ctx context.Context, in image.IncusImage) error {
	return transaction.ForceTx(ctx, transaction.GetDBTX(ctx, i.db), func(ctx context.Context, tx transaction.TX) error {
		_, err := entities.GetIncusImage(ctx, tx, in.Source, in.Name)
		if errors.Is(err, domain.ErrNotFound) {
			_, err = entities.CreateIncusImage(ctx, tx, in)
			return err
		}

		if err != nil {
			return err
		}

		return entities.UpdateIncusImage(ctx, tx, in.Source, in.Name, in)
	})
}

func (i incusImage) DeleteByName(ctx context.Context, source string, name string) error {
	return transaction.Do(ctx, func(ctx context.Context) error {
		return entities.DeleteIncusImage(ctx, transaction.GetDBTX(ctx, i.db), source, name)
	})
}

// GetUnitsByTarget returns the files of the images stored on the member memberID.
func (i incusImage) GetUnitsByTarget(ctx context.Context, memberID int64) ([]memberfiles.Unit, error) {
	return transaction.DoAndReturn(ctx, func(ctx context.Context) ([]memberfiles.Unit, error) {
		var units []memberfiles.Unit

		err := query.Scan(ctx, transaction.GetDBTX(ctx, i.db), `
SELECT incus_images.id, incus_image_sources.name, operating_system, release, architecture, variant
  FROM incus_images
  JOIN incus_image_sources ON incus_images.incus_image_source_id = incus_image_sources.id
  WHERE member_id = ?`, func(scan func(dest ...any) error) error {
			var unit memberfiles.Unit
			var img image.IncusImage

			err := scan(&unit.ID, &img.Source, &img.OperatingSystem, &img.Release, &img.Architecture, &img.Variant)
			if err != nil {
				return err
			}

			unit.Store = memberfiles.StoreImages
			unit.Name = filepath.ToSlash(img.FilePath())
			units = append(units, unit)

			return nil
		}, memberID)
		if err != nil {
			return nil, err
		}

		return units, nil
	})
}

// SetUnitTarget records that the member memberID stores the files of the image unit.
func (i incusImage) SetUnitTarget(ctx context.Context, unit memberfiles.Unit, memberID int64) error {
	return transaction.Do(ctx, func(ctx context.Context) error {
		_, err := transaction.GetDBTX(ctx, i.db).ExecContext(ctx, `UPDATE incus_images SET member_id = ? WHERE id = ?`, memberID, unit.ID)
		return err
	})
}
