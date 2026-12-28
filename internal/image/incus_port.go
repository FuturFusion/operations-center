package image

import (
	"context"
	"errors"
	"io"
	"mime/multipart"

	"github.com/FuturFusion/operations-center/internal/domain"
)

type ImageIncusService interface {
	AddVersion(ctx context.Context, mr *multipart.Reader) (name string, _ error)
	UploadImageName(ctx context.Context, mr *multipart.Reader) (name string, _ error)
	GetAll(ctx context.Context) (IncusImages, error)
	GetAllNames(ctx context.Context) ([]string, error)
	GetByName(ctx context.Context, name string) (*IncusImage, error)
	DeleteByName(ctx context.Context, name string) error
	DeleteVersionByName(ctx context.Context, name string, version string) error
	DeleteBySource(ctx context.Context, sourceName string) error
	GetVersionFileByName(ctx context.Context, name string, version string, filename string) (_ io.ReadCloser, size int64, _ error)
	Update(ctx context.Context, incusImage IncusImage) error
	ValidateFilterExpression(ctx context.Context, filterExpression string) error
	// RefreshFromSource refreshes the images of source.
	// It returns ErrRefreshRunning if a refresh of source is already running.
	RefreshFromSource(ctx context.Context, source IncusImageSource) error

	// Actions on the files stored on this member, requested by other cluster members.
	// SyncLocalImage synchronizes the files of an image stored on this member, ErrSyncRunning if a synchronization of it runs already.
	SyncLocalImage(ctx context.Context, source IncusImageSource, image IncusImage) error
}

// ErrSyncRunning reports that the files of an image are synchronized already, the running synchronization reports its own result.
var ErrSyncRunning = errors.New("The files of the image are synchronized already")

// ErrRefreshRunning reports that a refresh of the image source is already running.
// The running refresh reports its own result.
var ErrRefreshRunning = errors.New("A refresh of the image source is already running")

// ImageFileTargetPort lets other cluster members manage the image files they store.
type ImageFileTargetPort interface {
	// LocalMemberID returns the ID of this member.
	LocalMemberID(ctx context.Context) (int64, error)

	// SyncImage lets the member storing image download any missing files from source and delete the files it no longer needs.
	SyncImage(ctx context.Context, source IncusImageSource, image IncusImage) error

	// DeleteFiles lets the member storing image delete its files.
	DeleteFiles(ctx context.Context, image IncusImage) error
}

type ImageIncusRepo interface {
	Create(ctx context.Context, newIncusImage IncusImage) (int64, error)
	GetAll(ctx context.Context) (IncusImages, error)
	GetAllWithFilter(ctx context.Context, filter IncusImageFilter) (IncusImages, error)
	GetAllNames(ctx context.Context) ([]string, error)
	ExistsByName(ctx context.Context, name string) (bool, error)
	GetByName(ctx context.Context, name string) (*IncusImage, error)
	Update(ctx context.Context, incusImage IncusImage) error
	Upsert(ctx context.Context, incusImage IncusImage) error
	DeleteByName(ctx context.Context, name string) error

	// GetUnitsByTarget returns the units stored on the cluster member memberID.
	GetUnitsByTarget(ctx context.Context, memberID int64) ([]domain.FileUnit, error)

	// SetUnitTarget records that the cluster member memberID stores unit.
	SetUnitTarget(ctx context.Context, unit domain.FileUnit, memberID int64) error
}

type (
	CommitFunc func() error
	CancelFunc func() error
)

type ImageIncusFileRepo interface {
	Exists(ctx context.Context, img *IncusImage, versionIdentifier string, filename string) (bool, error)
	Get(ctx context.Context, img *IncusImage, versionIdentifier string, filename string) (_ io.ReadCloser, size int64, _ error)
	Put(ctx context.Context, img *IncusImage, versionIdentifier string, filename string, content io.ReadCloser) (_ CommitFunc, _ CancelFunc, size int64, _ error)
	Delete(ctx context.Context, img *IncusImage) error
	DeleteVersion(ctx context.Context, img *IncusImage, versionIdentifier string) error
	DeleteVersionFile(ctx context.Context, img *IncusImage, versionIdentifier string, filename string) error
	UsageInformation(ctx context.Context) (domain.UsageInformation, error)
}

type SimplestreamsPort interface {
	GetImageList(ctx context.Context, source IncusImageSource) (IncusImages, error)
	GetFile(ctx context.Context, source IncusImageSource, path string) (io.ReadCloser, error)
}

// XZPort compresses and decompresses content with xz.
type XZPort interface {
	NewReader(ctx context.Context, r io.Reader) (io.ReadCloser, error)
	NewWriter(ctx context.Context, w io.Writer) (io.WriteCloser, error)
}
