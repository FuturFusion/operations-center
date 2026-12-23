package image

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"mime/multipart"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/expr-lang/expr"
	incusapi "github.com/lxc/incus/v7/shared/api"
	"go.yaml.in/yaml/v4"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/expropts"
	"github.com/FuturFusion/operations-center/internal/util/iox"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/shared/api"
)

// standaloneMemberID is the member ID of a server that is not clustered.
const standaloneMemberID = 1

// Bound memory use for uploaded JSON and decompressed metadata, even when a small archive expands greatly.
const incusMetadataSizeLimit = 1024 * 1024

type imageIncusService struct {
	repo          ImageIncusRepo
	filesRepo     ImageIncusFileRepo
	simplestreams SimplestreamsPort
	xz            XZPort
	fileTargets   ImageFileTargetPort

	// syncing holds the images whose files this member synchronizes.
	syncing *sync.Map

	// refreshing holds the names of the sources with a running refresh on this member.
	// Parallel refreshes of a source write the same files.
	refreshing *sync.Map
}

var _ ImageIncusService = &imageIncusService{}

// IncusImageOption configures the incus image service.
type IncusImageOption func(service *imageIncusService)

// WithFileTargets lets other cluster members manage the image files they store.
func WithFileTargets(fileTargets ImageFileTargetPort) IncusImageOption {
	return func(service *imageIncusService) {
		service.fileTargets = fileTargets
	}
}

func NewIncusImage(repo ImageIncusRepo, filesRepo ImageIncusFileRepo, simplestreams SimplestreamsPort, xz XZPort, opts ...IncusImageOption) *imageIncusService {
	service := &imageIncusService{
		repo:          repo,
		filesRepo:     filesRepo,
		simplestreams: simplestreams,
		xz:            xz,
		syncing:       &sync.Map{},
		refreshing:    &sync.Map{},
	}

	for _, opt := range opts {
		opt(service)
	}

	return service
}

// UploadImageName returns the name of the image the upload in mr adds a version to, reading only the first part.
func (s *imageIncusService) UploadImageName(ctx context.Context, mr *multipart.Reader) (string, error) {
	imageMetadata, _, err := s.readUploadMetadata(ctx, mr)
	if err != nil {
		return "", err
	}

	os, release, architecture, variant := uploadImageIdentity(imageMetadata)

	return incusImageName(os, release, architecture, variant), nil
}

// readUploadMetadata reads the metadata of an upload from its first part.
func (s *imageIncusService) readUploadMetadata(ctx context.Context, mr *multipart.Reader) (imageMetadata incusapi.ImageMetadata, incusTarXZ []byte, err error) {
	part, err := mr.NextPart()
	if errors.Is(err, io.EOF) {
		return incusapi.ImageMetadata{}, nil, domain.NewValidationErrf("The multipart request has no parts, the metadata tarball is required")
	}

	if err != nil {
		return incusapi.ImageMetadata{}, nil, fmt.Errorf("Add version failed to get first multipart item: %w", err)
	}

	switch part.FormName() {
	case "request_json":
		imageMetadata, incusTarXZ, err = s.metadataFromRequestJSON(ctx, part)

	default:
		// Any other first part is required to be the metadata tarball, which is
		// recognized by its content, not by its name.
		imageMetadata, incusTarXZ, err = s.metadataFromIncusTarXZ(ctx, part)
	}

	if err != nil {
		return incusapi.ImageMetadata{}, nil, fmt.Errorf(`Failed to read metadata: %w`, err)
	}

	return imageMetadata, incusTarXZ, nil
}

// uploadImageIdentity returns the properties of the uploaded image that make up its name.
func uploadImageIdentity(imageMetadata incusapi.ImageMetadata) (os string, release string, architecture string, variant string) {
	os = imageMetadata.Properties["os"]
	release = imageMetadata.Properties["release"]
	architecture = fixArchitectureMapping(imageMetadata.Properties["architecture"])
	variant = imageMetadata.Properties["variant"]

	if release == "" {
		release = "current"
	}

	if variant == "" {
		variant = "default"
	}

	return os, release, architecture, variant
}

func (s *imageIncusService) AddVersion(ctx context.Context, mr *multipart.Reader) (_ string, err error) {
	imageMetadata, incusTarXZ, err := s.readUploadMetadata(ctx, mr)
	if err != nil {
		return "", err
	}

	os, release, architecture, variant := uploadImageIdentity(imageMetadata)
	versionIdentifier := imageMetadata.Properties["serial"]
	description := imageMetadata.Properties["description"]

	if os == "" || architecture == "" || versionIdentifier == "" {
		return "", domain.NewValidationErrf(`Incomplete metadata, not all required properties set os=%q, architecture=%q, version=%q`, os, architecture, versionIdentifier)
	}

	err = api.ValidateIncusImageVersion(versionIdentifier)
	if err != nil {
		return "", fmt.Errorf("Invalid incus image version: %w", err)
	}

	// The version is used as directory name.
	err = ValidateIncusImageFilename(versionIdentifier)
	if err != nil {
		return "", fmt.Errorf("Invalid incus image version: %w", err)
	}

	newImg := IncusImage{
		Source:          api.IncusImageSourceLocal,
		Name:            incusImageName(os, release, architecture, variant),
		Aliases:         []string{fmt.Sprintf("%s/%s/%s", os, release, variant)},
		OperatingSystem: os,
		Release:         release,
		Architecture:    architecture,
		Variant:         variant,
		Description:     description,
		Versions:        make(map[string]api.IncusImageVersion, 1),
	}

	err = newImg.Validate()
	if err != nil {
		return "", fmt.Errorf("Invalid metadata: %w", err)
	}

	name := newImg.Name

	img, err := s.repo.GetByName(ctx, api.IncusImageSourceLocal, name)
	if err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			return "", fmt.Errorf("Failed to get incus image %q: %w", name, err)
		}

		// The files of a new image are stored by this member.
		newImg.MemberID, err = s.localMemberID(ctx)
		if err != nil {
			return "", err
		}

		img = &newImg

		_, err = s.repo.Create(ctx, *img)
		if err != nil {
			return "", fmt.Errorf("Failed to create incus image %q: %w", name, err)
		}
	}

	isLocal, err := s.isLocal(ctx, *img)
	if err != nil {
		return "", err
	}

	if !isLocal {
		//domain-errors:internal Uploads are forwarded to the file target of the image.
		return "", fmt.Errorf("Incus image %q is stored by another cluster member", name)
	}

	_, ok := img.Versions[versionIdentifier]
	if ok {
		return "", domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Version %q already exists for incus image %q", versionIdentifier, name).
			WithHintf("Delete the existing version first or add the image under a different version.").
			WithDetail("image", name).
			WithDetail("version", versionIdentifier)
	}

	incusImageVersion := api.IncusImageVersion{
		Items: map[string]api.IncusImageVersionItem{},
	}

	hash256 := sha256.New()
	incusTarXZReader := iox.NewTeeReadCloser(io.NopCloser(bytes.NewReader(incusTarXZ)), hash256)

	commit, cancel, size, putErr := s.filesRepo.Put(ctx, img, versionIdentifier, "incus.tar.xz", incusTarXZReader)
	defer func() { //nolint:revive // if any of the file put operations fail, we would want to cancel all of them, so having defer in the loop is what we want.
		cancelErr := cancel()
		if cancelErr != nil {
			err = errors.Join(err, cancelErr)
		}
	}()
	if putErr != nil {
		return "", fmt.Errorf(`Failed to put file "incus.tar.xz" for image %q, version %q: %w`, name, versionIdentifier, putErr)
	}

	err = commit()
	if err != nil {
		return "", fmt.Errorf(`Add version failed to complete file put for "incus.tar.xz" of image %q, version %q: %w`, name, versionIdentifier, err)
	}

	incusImageVersion.Items["incus.tar.xz"] = api.IncusImageVersionItem{
		FileType:   "incus.tar.xz",
		Size:       size,
		HashSha256: hex.EncodeToString(hash256.Sum(nil)),
		Path:       filepath.Join("images", img.FilePath(), versionIdentifier, "incus.tar.xz"),
	}

	for {
		var part *multipart.Part
		part, err = mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return "", fmt.Errorf("Add version failed to get multipart item: %w", err)
		}

		if part.FileName() == "incus.tar.xz" {
			return "", domain.NewErrorf(domain.ErrOperationNotPermitted, "", "The metadata tarball is required to be the first part of the multipart request").
				WithHintf("Send the metadata tarball as the first part of the request.")
		}

		// detectErr keeps err the named return value, which the deferred cancel functions report through.
		filename, ftype, content, detectErr := versionItemFromPart(part)
		if detectErr != nil {
			return "", fmt.Errorf("Failed to detect the type of file %q for image %q, version %q: %w", part.FileName(), name, versionIdentifier, detectErr)
		}

		_, ok := incusImageVersion.Items[filename]
		if ok {
			return "", domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Image %q, version %q already has a %q file", name, versionIdentifier, filename).
				WithHintf("Send every image file only once.").
				WithDetail("image", name).
				WithDetail("version", versionIdentifier).
				WithDetail("file_name", filename)
		}

		hash256 := sha256.New()
		partReader := iox.NewTeeReadCloser(content, hash256)

		commit, cancel, size, putErr := s.filesRepo.Put(ctx, img, versionIdentifier, filename, partReader)
		defer func() { //nolint:revive // if any of the file put operations fail, we would want to cancel all of them, so having defer in the loop is what we want.
			cancelErr := cancel()
			if cancelErr != nil {
				err = errors.Join(err, cancelErr)
			}
		}()
		if putErr != nil {
			return "", fmt.Errorf("Failed to put file %q for image %q, version %q: %w", filename, name, versionIdentifier, putErr)
		}

		err = commit()
		if err != nil {
			return "", fmt.Errorf("Add version failed to complete file put for %q of image %q, version %q: %w", filename, name, versionIdentifier, err)
		}

		incusImageVersion.Items[filename] = api.IncusImageVersionItem{
			FileType:   ftype,
			Size:       size,
			HashSha256: hex.EncodeToString(hash256.Sum(nil)),
			Path:       filepath.Join("images", img.FilePath(), versionIdentifier, filename),
		}
	}

	err = s.calculateCombinedHashes(ctx, img, versionIdentifier, &incusImageVersion)
	if err != nil {
		return "", fmt.Errorf("Failed to calculate combined hashes for %q, version %q: %w", name, versionIdentifier, err)
	}

	err = transaction.Do(ctx, func(ctx context.Context) error {
		img, err = s.repo.GetByName(ctx, api.IncusImageSourceLocal, name)
		if err != nil {
			return fmt.Errorf("Failed to get version %q for incus image %q: %w", versionIdentifier, name, err)
		}

		if img.Versions == nil {
			img.Versions = map[string]api.IncusImageVersion{}
		}

		img.Versions[versionIdentifier] = incusImageVersion

		err = s.repo.Update(ctx, *img)
		if err != nil {
			return fmt.Errorf("Failed to update incus image %q: %w", name, err)
		}

		return nil
	})
	if err != nil {
		return "", err
	}

	return name, nil
}

func (s *imageIncusService) metadataFromRequestJSON(ctx context.Context, part *multipart.Part) (_ incusapi.ImageMetadata, incusTarXZ []byte, err error) {
	var requestMetadata api.IncusImagePost

	body, err := io.ReadAll(io.LimitReader(part, incusMetadataSizeLimit+1))
	if err != nil {
		return incusapi.ImageMetadata{}, nil, fmt.Errorf(`Failed to read "request_json": %w`, err)
	}

	if len(body) > incusMetadataSizeLimit {
		return incusapi.ImageMetadata{}, nil, domain.NewValidationErrf(`The "request_json" exceeds the size limit of %d bytes`, incusMetadataSizeLimit)
	}

	err = json.Unmarshal(body, &requestMetadata)
	if err != nil {
		return incusapi.ImageMetadata{}, nil, fmt.Errorf(`Failed to decode metadata from "request_json": %w`, err)
	}

	imageMetadata := incusapi.ImageMetadata{
		Architecture: requestMetadata.Architecture,
		CreationDate: time.Now().Unix(),
		Properties: map[string]string{
			"os":           requestMetadata.OperatingSystem,
			"release":      requestMetadata.Release,
			"architecture": requestMetadata.Architecture,
			"variant":      requestMetadata.Variant,
			"serial":       requestMetadata.Version,
			"description":  fmt.Sprintf("%s %s (%s) (%s)", requestMetadata.OperatingSystem, requestMetadata.Release, requestMetadata.Variant, requestMetadata.Architecture),
		},
	}

	buf := &bytes.Buffer{}
	metadataBody, err := yaml.Marshal(imageMetadata)
	if err != nil {
		return incusapi.ImageMetadata{}, nil, fmt.Errorf(`Failed to yaml encode "metadata.yaml": %w`, err)
	}

	incusTarXZWriter, err := s.xz.NewWriter(ctx, buf)
	if err != nil {
		return incusapi.ImageMetadata{}, nil, fmt.Errorf("Failed to create XZ writer: %w", err)
	}

	tarWriter := tar.NewWriter(incusTarXZWriter)

	defer func() {
		if err == nil {
			// On the happy path, both writers are closed explicitly below, so
			// that the compressed content is flushed into buf before it is
			// read. Closing them again here would report an error.
			return
		}

		err = errors.Join(err, tarWriter.Close(), incusTarXZWriter.Close())
	}()

	err = tarWriter.WriteHeader(&tar.Header{
		Name: "metadata.yaml",
		Size: int64(len(metadataBody)),
		Mode: 0o600,
	})
	if err != nil {
		return incusapi.ImageMetadata{}, nil, fmt.Errorf(`Failed to write header for "metadata.yaml" to incus.tar.xz: %w`, err)
	}

	_, err = tarWriter.Write(metadataBody)
	if err != nil {
		return incusapi.ImageMetadata{}, nil, fmt.Errorf(`Failed to write "metadata.yaml" to incus.tar.xz: %w`, err)
	}

	// Both writers need to be closed before buf is read. xz.NewWriter runs the
	// xz binary as a subprocess, which only writes the compressed content to
	// buf, once its stdin is closed and it has terminated.
	err = tarWriter.Close()
	if err != nil {
		return incusapi.ImageMetadata{}, nil, fmt.Errorf("Failed to close tar writer for incus.tar.xz: %w", err)
	}

	err = incusTarXZWriter.Close()
	if err != nil {
		return incusapi.ImageMetadata{}, nil, fmt.Errorf("Failed to close XZ writer for incus.tar.xz: %w", err)
	}

	return imageMetadata, buf.Bytes(), nil
}

// metadataFromIncusTarXZ reads the metadata of an image from the metadata
// tarball in the given part. The metadata tarball is identified by its content,
// the name it has been uploaded with is only used for error reporting.
func (s *imageIncusService) metadataFromIncusTarXZ(ctx context.Context, part *multipart.Part) (_ incusapi.ImageMetadata, incusTarXZ []byte, err error) {
	const incusTarXZSizeLimit = 64 * 1024

	name := part.FileName()
	if name == "" {
		name = part.FormName()
	}

	// The metadata tarball is small and is stored verbatim, so it is read into
	// memory completely before it is decompressed. Reading one byte beyond the
	// limit detects content, which is too large to be a metadata tarball.
	incusTarXZ, err = io.ReadAll(io.LimitReader(part, incusTarXZSizeLimit+1))
	if err != nil {
		return incusapi.ImageMetadata{}, nil, fmt.Errorf("Failed to read the metadata tarball %q: %w", name, err)
	}

	if len(incusTarXZ) > incusTarXZSizeLimit {
		return incusapi.ImageMetadata{}, nil, domain.NewValidationErrf("The first part of the multipart request %q is not a valid metadata tarball, it exceeds the size limit of %d bytes", name, incusTarXZSizeLimit)
	}

	xzReader, err := s.xz.NewReader(ctx, bytes.NewReader(incusTarXZ))
	if err != nil {
		return incusapi.ImageMetadata{}, nil, fmt.Errorf("Failed to create xz reader for the metadata tarball %q: %w", name, err)
	}

	defer func() {
		_ = xzReader.Close()
	}()

	tr := tar.NewReader(xzReader)

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return incusapi.ImageMetadata{}, nil, domain.NewErrorf(domain.ErrInvalidArgument, "", `The first part of the multipart request %q is not a valid metadata tarball, it does not contain a "metadata.yaml"`, name).
				WithHintf(`Send a metadata tarball, which contains a "metadata.yaml".`)
		}

		if err != nil {
			return incusapi.ImageMetadata{}, nil, domain.NewValidationErrf(`The first part of the multipart request %q is not a valid metadata tarball, expected an xz compressed tarball containing a "metadata.yaml": %v`, name, err)
		}

		if hdr.Name != "metadata.yaml" {
			continue
		}

		metadataBody, err := io.ReadAll(io.LimitReader(tr, incusMetadataSizeLimit+1))
		if err != nil {
			return incusapi.ImageMetadata{}, nil, domain.NewValidationErrf(`Failed to read the "metadata.yaml" of the metadata tarball %q: %v`, name, err)
		}

		if len(metadataBody) > incusMetadataSizeLimit {
			return incusapi.ImageMetadata{}, nil, domain.NewValidationErrf(`The "metadata.yaml" of the metadata tarball %q exceeds the size limit of %d bytes`, name, incusMetadataSizeLimit)
		}

		var imageMetadata incusapi.ImageMetadata
		err = yaml.NewDecoder(bytes.NewReader(metadataBody)).Decode(&imageMetadata)
		if err != nil {
			return incusapi.ImageMetadata{}, nil, domain.NewValidationErrf(`Failed to decode the "metadata.yaml" of the metadata tarball %q: %v`, name, err)
		}

		return imageMetadata, incusTarXZ, nil
	}
}

// versionItemFromPart determines the canonical file name and the simplestreams
// file type of an image version item from the content of the given part.
func versionItemFromPart(part *multipart.Part) (filename string, fileType string, _ io.ReadCloser, err error) {
	extension, content, err := iox.DetectType(part)
	if err != nil {
		return "", "", nil, fmt.Errorf("Failed to read content: %w", err)
	}

	switch extension {
	case ".squashfs":
		return "root.squashfs", "squashfs", iox.NewReadCloser(content, part), nil

	case ".qcow2":
		return "disk.qcow2", "disk-kvm.img", iox.NewReadCloser(content, part), nil

	case ".tar.xz":
		return "root.tar.xz", "root.tar.xz", iox.NewReadCloser(content, part), nil
	}

	return "", "", nil, domain.NewValidationErrf("Unsupported image file %q, expected a squashfs image, a qcow2 disk or an xz compressed tarball", part.FileName())
}

func (s *imageIncusService) calculateCombinedHashes(ctx context.Context, img *IncusImage, versionIdentifier string, incusImageVersion *api.IncusImageVersion) error {
	incusTarXZ := incusImageVersion.Items["incus.tar.xz"]

	for fileName, item := range incusImageVersion.Items {
		if !slices.Contains([]string{"root.tar.xz", "squashfs", "disk-kvm.img"}, item.FileType) {
			continue
		}

		hash256 := sha256.New()

		r, _, err := s.filesRepo.Get(ctx, img, versionIdentifier, "incus.tar.xz")
		if err != nil {
			return fmt.Errorf("Failed to get file %q from incus image %q, version %q: %w", "incus.tar.xz", img.Name, versionIdentifier, err)
		}

		_, err = iox.SafeCopy(hash256, r)
		if err != nil {
			return fmt.Errorf("Failed to read file %q from incus image %q, version %q: %w", fileName, img.Name, versionIdentifier, err)
		}

		r, _, err = s.filesRepo.Get(ctx, img, versionIdentifier, fileName)
		if err != nil {
			return fmt.Errorf("Failed to get file %q from incus image %q, version %q: %w", fileName, img.Name, versionIdentifier, err)
		}

		_, err = iox.SafeCopy(hash256, r)
		if err != nil {
			return fmt.Errorf("Failed to read file %q from incus image %q, version %q: %w", fileName, img.Name, versionIdentifier, err)
		}

		switch item.FileType {
		case "root.tar.xz":
			incusTarXZ.CombinedSha256RootXz = hex.EncodeToString(hash256.Sum(nil))

		case "squashfs":
			incusTarXZ.CombinedSha256SquashFs = hex.EncodeToString(hash256.Sum(nil))

		case "disk-kvm.img":
			incusTarXZ.CombinedSha256DiskKvmImg = hex.EncodeToString(hash256.Sum(nil))
		}
	}

	incusImageVersion.Items["incus.tar.xz"] = incusTarXZ

	return nil
}

func (s *imageIncusService) GetAll(ctx context.Context) (IncusImages, error) {
	imgs, err := s.repo.GetAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("Failed to get incus images: %w", err)
	}

	return imgs, nil
}

func (s *imageIncusService) GetAllBySource(ctx context.Context, source string) (IncusImages, error) {
	imgs, err := s.repo.GetAllWithFilter(ctx, IncusImageFilter{
		Source: &source,
	})
	if err != nil {
		return nil, fmt.Errorf("Failed to get incus images of source %q: %w", source, err)
	}

	return imgs, nil
}

func (s *imageIncusService) GetByName(ctx context.Context, source string, name string) (*IncusImage, error) {
	err := validateIncusImageKey(source, name)
	if err != nil {
		return nil, err
	}

	img, err := s.repo.GetByName(ctx, source, name)
	if err != nil {
		return nil, fmt.Errorf("Failed to get incus image %q of source %q: %w", name, source, err)
	}

	return img, nil
}

func (s *imageIncusService) DeleteByName(ctx context.Context, source string, name string) error {
	err := validateIncusImageKey(source, name)
	if err != nil {
		return err
	}

	err = assertLocalSource(source)
	if err != nil {
		return err
	}

	err = transaction.Do(ctx, func(ctx context.Context) error {
		img, err := s.repo.GetByName(ctx, source, name)
		if err != nil {
			return fmt.Errorf("Failed to get incus image %q of source %q: %w", name, source, err)
		}

		err = s.repo.DeleteByName(ctx, source, name)
		if err != nil {
			return fmt.Errorf("Failed to delete incus image %q of source %q: %w", name, source, err)
		}

		// The files are only deleted once the deletion of the image is committed.
		return transaction.AfterCommit(ctx, func(ctx context.Context) error {
			err := s.filesRepo.Delete(logger.DetachedContext(ctx), img)
			if err != nil {
				return fmt.Errorf("Failed to delete incus image %q of source %q: %w", name, source, err)
			}

			return nil
		})
	})
	if err != nil {
		return err
	}

	return nil
}

func (s *imageIncusService) DeleteBySource(ctx context.Context, sourceName string) error {
	if sourceName == api.IncusImageSourceLocal {
		return errLocalSourceReadOnly()
	}

	err := ValidateIncusImageSourceName(sourceName)
	if err != nil {
		return err
	}

	err = transaction.Do(ctx, func(ctx context.Context) error {
		images, err := s.repo.GetAllWithFilter(ctx, IncusImageFilter{
			Source: new(sourceName),
		})
		if err != nil {
			return fmt.Errorf("Failed to get incus images for source %q: %w", sourceName, err)
		}

		for _, img := range images {
			err := s.deleteFiles(ctx, img)
			if err != nil {
				return fmt.Errorf("Failed to remove files for image %q from source %q: %w", img.Name, sourceName, err)
			}

			err = s.repo.DeleteByName(ctx, img.Source, img.Name)
			if err != nil {
				return fmt.Errorf("Failed to delete image %q (source %q): %w", img.Name, sourceName, err)
			}
		}

		return nil
	})
	if err != nil {
		return err
	}

	return nil
}

func (s *imageIncusService) DeleteVersionByName(ctx context.Context, source string, name string, versionIdentifier string) error {
	err := validateIncusImageKey(source, name)
	if err != nil {
		return err
	}

	err = assertLocalSource(source)
	if err != nil {
		return err
	}

	if versionIdentifier == "" {
		return domain.NewValidationErrf("Incus image version cannot be empty")
	}

	err = transaction.Do(ctx, func(ctx context.Context) error {
		img, err := s.repo.GetByName(ctx, source, name)
		if err != nil {
			return fmt.Errorf("Failed to get incus image %q of source %q: %w", name, source, err)
		}

		_, ok := img.Versions[versionIdentifier]
		if !ok {
			return domain.NewErrorf(domain.ErrNotFound, "", "Incus image %q of source %q has no version %q", name, source, versionIdentifier).
				WithDetail("source", source).
				WithDetail("image", name).
				WithDetail("version", versionIdentifier)
		}

		delete(img.Versions, versionIdentifier)

		err = s.repo.Update(ctx, *img)
		if err != nil {
			return fmt.Errorf("Failed to delete version %q from incus image %q: %w", versionIdentifier, name, err)
		}

		// The files are only deleted once the deletion of the version is committed.
		return transaction.AfterCommit(ctx, func(ctx context.Context) error {
			err := s.filesRepo.DeleteVersion(logger.DetachedContext(ctx), img, versionIdentifier)
			if err != nil {
				return fmt.Errorf("Failed to delete version %q from incus image %q: %w", versionIdentifier, name, err)
			}

			return nil
		})
	})
	if err != nil {
		return err
	}

	return nil
}

func (s *imageIncusService) GetVersionFileByName(ctx context.Context, source string, name string, version string, filename string) (_ io.ReadCloser, size int64, _ error) {
	err := validateIncusImageKey(source, name)
	if err != nil {
		return nil, 0, err
	}

	if version == "" {
		return nil, 0, domain.NewValidationErrf("Incus image version cannot be empty")
	}

	if filename == "" {
		return nil, 0, domain.NewValidationErrf("Filename cannot be empty")
	}

	img, err := s.repo.GetByName(ctx, source, name)
	if err != nil {
		return nil, 0, fmt.Errorf("Failed to get incus image %q of source %q: %w", name, source, err)
	}

	// Only serve files, which are part of the image.
	_, ok := img.Versions[version].Items[filename]
	if !ok {
		return nil, 0, domain.NewErrorf(domain.ErrNotFound, "", "Incus image %q of source %q has no file %q in version %q", name, source, filename, version).
			WithDetail("source", source).
			WithDetail("image", name).
			WithDetail("version", version).
			WithDetail("file_name", filename)
	}

	rc, size, err := s.filesRepo.Get(ctx, img, version, filename)
	if err != nil {
		return nil, 0, fmt.Errorf("Failed get file %q for image %q and version %q: %w", filename, name, version, err)
	}

	return rc, size, nil
}

func (s *imageIncusService) Update(ctx context.Context, incusImage IncusImage) error {
	err := validateIncusImageKey(incusImage.Source, incusImage.Name)
	if err != nil {
		return fmt.Errorf("Failed to validate incus image %q for update: %w", incusImage.Name, err)
	}

	err = assertLocalSource(incusImage.Source)
	if err != nil {
		return err
	}

	err = incusImage.Validate()
	if err != nil {
		return fmt.Errorf("Failed to validate incus image %q for update: %w", incusImage.Name, err)
	}

	err = s.repo.Update(ctx, incusImage)
	if err != nil {
		return fmt.Errorf("Failed to update incus image %q: %w", incusImage.Name, err)
	}

	return nil
}

func (s *imageIncusService) ValidateFilterExpression(ctx context.Context, filterExpression string) error {
	if filterExpression != "" {
		_, err := expropts.Compile(
			filterExpression,
			expr.Env(ExprIncusImageVersionFile{}),
			expr.AsBool(),
			expr.Patch(expropts.UnderlyingBaseTypePatcher{}),
		)
		if err != nil {
			return domain.NewValidationErrf(`Invalid config, failed to compile filter expression: %v`, err)
		}
	}

	return nil
}

// RefreshFromSource refreshes the images from a given Incus image source.
//
// This operations is performed in the following steps:
//
//   - Get latest list of images from the provided source.
//   - Get all existing images for this source from the DB.
//   - Merge the two sets such that only images are downloaded, which pass the filter
//     and are not yet present. Existing images might be updated (e.g. newer versions,
//     missing files) in this process.
//     Images, versions and files the source no longer lists are removed.
//   - Remove the images, version or files, which are marked for removal.
//   - Download the images, version or files, that are part of the resulting state
//     and not yet present on the system.
//   - Store each image only with the files on disk. A new version is only stored
//     with all its files. The next refresh downloads the failed files again.
func (s *imageIncusService) RefreshFromSource(ctx context.Context, source IncusImageSource) error {
	if source.Name == api.IncusImageSourceLocal {
		return errLocalSourceReadOnly()
	}

	// The update to schema v48 replaced empty URLs with an invalid URL. The
	// refresh error becomes a warning, which tells the user to fix the URL.
	err := validateIncusImageSourceURL(source.URL)
	if err != nil {
		return fmt.Errorf("Failed to refresh images from source %q, update the URL of the source: %w", source.Name, err)
	}

	_, running := s.refreshing.LoadOrStore(source.Name, true)
	if running {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "A refresh of image source %q is already running", source.Name).
			WithHintf("Wait for the running refresh to finish.").
			WithDetail("source", source.Name).
			WithCause(ErrRefreshRunning)
	}

	defer s.refreshing.Delete(source.Name)

	originImages, err := s.simplestreams.GetImageList(ctx, source)
	if err != nil {
		return fmt.Errorf("Failed to refresh images from source %q: %w", source.Name, err)
	}

	setIncusImageKeys(source.Name, originImages)

	originImages, err = filterImageVersionFilesByFilterExpression(originImages, source.FilterExpression)
	if err != nil {
		return fmt.Errorf("Failed to filter images from source %q: %w", source.Name, err)
	}

	originImages, conflictingFilePaths, invalidImageNames := validateIncusImages(ctx, source, originImages)

	dbImages, err := s.repo.GetAllWithFilter(ctx, IncusImageFilter{
		Source: new(source.Name),
	})
	if err != nil {
		return fmt.Errorf("Failed to get images from DB for source %q: %w", source.Name, err)
	}

	// The conflict in the image source might be temporary. Keep the existing images.
	dbImages = slices.DeleteFunc(dbImages, func(image IncusImage) bool {
		return conflictingFilePaths[image.FilePath()]
	})

	localMemberID, err := s.localMemberID(ctx)
	if err != nil {
		return err
	}

	imagesToDeleteFromDB := determineImagesToDeleteFromDB(originImages, dbImages)
	for _, image := range imagesToDeleteFromDB {
		err = s.repo.DeleteByName(ctx, image.Source, image.Name)
		if err != nil {
			return fmt.Errorf("Failed to remove obsolete image %q from DB: %w", image.Name, err)
		}

		if invalidImageNames[image.Name] {
			slog.WarnContext(ctx, "Removed incus image, the image source provides an invalid image", slog.String("source", source.Name), slog.String("image", image.Name))
		}

		// The files stored by this member are deleted with the unlisted files below.
		if s.fileTargets != nil && image.MemberID != localMemberID {
			err = s.deleteFiles(ctx, image)
			if err != nil {
				return fmt.Errorf("Failed to delete the files of obsolete image %q: %w", image.Name, err)
			}
		}
	}

	// The images of other members are synchronized by them.
	dbImagesByName := make(map[string]IncusImage, len(dbImages))
	localDBImages := make(IncusImages, 0, len(dbImages))
	for _, image := range dbImages {
		dbImagesByName[image.Name] = image
		if s.fileTargets == nil || image.MemberID == localMemberID {
			localDBImages = append(localDBImages, image)
		}
	}

	originImageVersionFileLookup := getImageVersionFileLookup(originImages)
	dbImageVersionFileLookup := getImageVersionFileLookup(localDBImages)

	// Delete supernoumerous files.
	var errs []error
	for _, image := range localDBImages {
		errs = append(errs, s.deleteUnlistedFiles(ctx, image, originImageVersionFileLookup)...)
	}

	if len(errs) > 0 {
		return fmt.Errorf("Failed to remove supernoumerous images from source %q: %w", source.Name, errors.Join(errs...))
	}

	// Store each image only with the files on disk. The next refresh downloads
	// the missing files again. After a stop, the remaining images are still
	// stored, because their obsolete files are already deleted.
	downloads := imageDownloads{}
	for _, image := range originImages {
		image.MemberID = localMemberID

		dbImage, ok := dbImagesByName[image.Name]
		if ok && s.fileTargets != nil && dbImage.MemberID != localMemberID {
			image.MemberID = dbImage.MemberID

			err = s.fileTargets.SyncImage(ctx, source, image)
			if errors.Is(err, domain.ErrUnavailable) {
				slog.WarnContext(ctx, "Skipping the image of an unreachable cluster member", slog.String("source", source.Name), slog.String("image", image.Name), logger.Err(err))
				continue
			}

			if err != nil {
				downloads.errs = append(downloads.errs, err)
			}

			continue
		}

		s.downloadMissingFiles(ctx, source, image, dbImageVersionFileLookup, &downloads)

		if !ok && len(image.Versions) == 0 {
			continue
		}

		err = s.storeDownloadedImage(ctx, image)
		if err != nil {
			return errors.Join(append([]error{err}, downloads.errs...)...)
		}
	}

	if len(downloads.errs) > 0 {
		return fmt.Errorf("Failed to sync from source %q: %w", source.Name, errors.Join(downloads.errs...))
	}

	return nil
}

// SyncLocalImage downloads the missing files of an image stored on this member from source and deletes the files source no longer lists.
func (s *imageIncusService) SyncLocalImage(ctx context.Context, source IncusImageSource, image IncusImage) error {
	// The leader sends the image as JSON. The image has to belong to source.
	image.Source = source.Name

	// Images of different sources can have the same name.
	key := image.FilePath()

	_, running := s.syncing.LoadOrStore(key, true)
	if running {
		return ErrSyncRunning
	}

	defer s.syncing.Delete(key)

	dbImage, err := s.repo.GetByName(ctx, image.Source, image.Name)
	if err != nil {
		return fmt.Errorf("Failed to get incus image %q of source %q: %w", image.Name, image.Source, err)
	}

	image.MemberID = dbImage.MemberID

	errs := s.deleteUnlistedFiles(ctx, *dbImage, getImageVersionFileLookup(IncusImages{image}))
	if len(errs) > 0 {
		return fmt.Errorf("Failed to delete the files image %q no longer needs: %w", image.Name, errors.Join(errs...))
	}

	downloads := imageDownloads{}
	s.downloadMissingFiles(ctx, source, image, getImageVersionFileLookup(IncusImages{*dbImage}), &downloads)

	errs = downloads.errs

	err = s.storeDownloadedImage(ctx, image)
	if err != nil {
		errs = append([]error{err}, errs...)
	}

	if len(errs) > 0 {
		return fmt.Errorf("Failed to sync image %q from source %q: %w", image.Name, source.Name, errors.Join(errs...))
	}

	return nil
}

// deleteUnlistedFiles deletes the files of image not listed in originLookup.
func (s *imageIncusService) deleteUnlistedFiles(ctx context.Context, image IncusImage, originLookup map[string]bool) []error {
	var errs []error
	for versionIdentifier, version := range image.Versions {
		for filename := range version.Items {
			if originLookup[imageVersionFileIdentifier(image, versionIdentifier, filename)] {
				continue
			}

			err := s.filesRepo.DeleteVersionFile(ctx, &image, versionIdentifier, filename)
			if err != nil {
				errs = append(errs, err)
				continue
			}
		}
	}

	return errs
}

// imageDownloads collects the failures of a refresh. The downloads stop for lack of space or after too many failures.
type imageDownloads struct {
	errs    []error
	stopped bool
}

// downloadMissingFiles downloads the files of image not in dbLookup. It removes the files that are not on disk from image.Versions.
func (s *imageIncusService) downloadMissingFiles(ctx context.Context, source IncusImageSource, image IncusImage, dbLookup map[string]bool, downloads *imageDownloads) {
	if !downloads.stopped {
		// Make sure, we do have enough space left in the files repository before downloading the files.
		err := s.isSpaceAvailable(ctx, image)
		if err != nil {
			downloads.errs = append(downloads.errs, err)
			downloads.stopped = true
		}
	}

	for versionIdentifier, version := range image.Versions {
		hasMetadata := hasMetadataFile(version)

		var downloadedFiles []string
		incomplete := false
		for filename, fileItem := range version.Items {
			if dbLookup[imageVersionFileIdentifier(image, versionIdentifier, filename)] {
				continue
			}

			if downloads.stopped {
				incomplete = true
				delete(version.Items, filename)
				continue
			}

			downloadItem := downloadItem{
				source:            source,
				image:             &image,
				versionIdentifier: versionIdentifier,
				filename:          filename,
				file:              fileItem,
			}
			err := s.downloadFile(ctx, downloadItem)
			if err != nil {
				downloads.errs = append(downloads.errs, err)
				incomplete = true
				delete(version.Items, filename)
				downloads.stopped = len(downloads.errs) >= 10
				continue
			}

			downloadedFiles = append(downloadedFiles, filename)
		}

		// Incus clients cannot use a version with missing files. Keep only
		// the files that were stored before this refresh.
		if incomplete {
			for _, filename := range downloadedFiles {
				err := s.filesRepo.DeleteVersionFile(ctx, &image, versionIdentifier, filename)
				if err != nil {
					downloads.errs = append(downloads.errs, err)
				}

				delete(version.Items, filename)
			}
		}

		// Incus cannot use a version without its metadata file.
		if hasMetadata && !hasMetadataFile(version) || len(version.Items) == 0 {
			for filename := range version.Items {
				err := s.filesRepo.DeleteVersionFile(ctx, &image, versionIdentifier, filename)
				if err != nil {
					downloads.errs = append(downloads.errs, err)
				}
			}

			delete(image.Versions, versionIdentifier)
		}
	}
}

// storeDownloadedImage stores image in the DB. It deletes an image without files.
func (s *imageIncusService) storeDownloadedImage(ctx context.Context, image IncusImage) error {
	if len(image.Versions) == 0 {
		err := s.repo.DeleteByName(ctx, image.Source, image.Name)
		if err != nil {
			return fmt.Errorf("Failed to remove image %q without files from DB: %w", image.Name, err)
		}

		return nil
	}

	err := s.repo.Upsert(ctx, image)
	if err != nil {
		return fmt.Errorf("Failed to update image %q in DB: %w", image.Name, err)
	}

	return nil
}

// localMemberID returns the ID of this member.
func (s *imageIncusService) localMemberID(ctx context.Context) (int64, error) {
	if s.fileTargets == nil {
		return standaloneMemberID, nil
	}

	return s.fileTargets.LocalMemberID(ctx)
}

// isLocal reports whether img is stored on this member.
func (s *imageIncusService) isLocal(ctx context.Context, img IncusImage) (bool, error) {
	if s.fileTargets == nil {
		return true, nil
	}

	localMemberID, err := s.localMemberID(ctx)
	if err != nil {
		return false, err
	}

	return img.MemberID == localMemberID, nil
}

// deleteFiles deletes the files of img on the member storing them. An unreachable member deletes them on its next startup.
func (s *imageIncusService) deleteFiles(ctx context.Context, img IncusImage) error {
	isLocal, err := s.isLocal(ctx, img)
	if err != nil {
		return err
	}

	// The files are only deleted once the deletion of the image is committed.
	return transaction.AfterCommit(ctx, func(ctx context.Context) error {
		ctx = logger.DetachedContext(ctx)

		if isLocal {
			return s.filesRepo.Delete(ctx, &img)
		}

		err := s.fileTargets.DeleteFiles(ctx, img)
		if errors.Is(err, domain.ErrUnavailable) {
			slog.WarnContext(ctx, "Failed to delete the files of an image on its file target", slog.String("image", img.Name), logger.Err(err))
			return nil
		}

		return err
	})
}

func setIncusImageKeys(sourceName string, images IncusImages) {
	// Simplestreams does not define a format for product names, so each image
	// source uses its own. Build the name from the image properties instead.
	for i := range images {
		images[i].Source = sourceName
		images[i].Architecture = fixArchitectureMapping(images[i].Architecture)
		images[i].Name = incusImageName(images[i].OperatingSystem, images[i].Release, images[i].Architecture, images[i].Variant)
	}
}

func incusImageName(os string, release string, architecture string, variant string) string {
	// FilePath is lower case, so names that differ only in case would share the
	// same files.
	return strings.ToLower(strings.Join([]string{os, release, architecture, variant}, ":"))
}

func validateIncusImages(ctx context.Context, source IncusImageSource, images IncusImages) (IncusImages, map[string]bool, map[string]bool) {
	// Image sources often provide unsupported images. Skip them, so they do not
	// fail the refresh.
	validationErrs := make([]error, len(images))
	filePathCount := make(map[string]int, len(images))
	for i, image := range images {
		validationErrs[i] = image.Validate()
		if validationErrs[i] == nil {
			filePathCount[image.FilePath()]++
		}
	}

	// Valid images with the same file path would share their files. Skip all of them.
	conflictingFilePaths := map[string]bool{}
	invalidImageNames := map[string]bool{}
	n := 0
	for i, image := range images {
		err := validationErrs[i]
		if err != nil {
			invalidImageNames[image.Name] = true
		}

		if err == nil && filePathCount[image.FilePath()] > 1 {
			conflictingFilePaths[image.FilePath()] = true
			err = errors.New("Image source provides multiple products for this image")
		}

		if err != nil {
			slog.WarnContext(ctx, "Skipped incus image", slog.String("source", source.Name), slog.String("image", image.Name), slog.String("path", image.FilePath()), logger.Err(err))
			continue
		}

		images[n] = image
		n++
	}

	return images[:n], conflictingFilePaths, invalidImageNames
}

func filterImageVersionFilesByFilterExpression(images IncusImages, filterExpression string) (IncusImages, error) {
	// No filter set defaults to filter everything to prevent users from accidentally downloading
	// huge number of files unnecessarily. If a user wants do download everything on purpose,
	// the filter expression can be set to "true".
	if filterExpression == "" {
		return IncusImages{}, nil
	}

	filterExpressionProgram, err := expropts.Compile(
		filterExpression,
		expr.Env(ExprIncusImageVersionFile{}),
		expr.AsBool(),
		expr.Patch(expropts.UnderlyingBaseTypePatcher{}),
	)
	if err != nil {
		return nil, err
	}

	n := 0
	for i, image := range images {
		for versionIdentifier, version := range image.Versions {
			for filename, fileItem := range version.Items {
				exprIncusImageVersionFile := ExprIncusImageVersionFile{
					Name:            image.Name,
					OperatingSystem: image.OperatingSystem,
					Release:         image.Release,
					Architecture:    image.Architecture,
					Variant:         image.Variant,
					Version:         versionIdentifier,
					Filename:        filename,
					FileType:        fileItem.FileType,
					Size:            fileItem.Size,
				}

				result, err := expr.Run(filterExpressionProgram, exprIncusImageVersionFile)
				if err != nil {
					return nil, err
				}

				if !result.(bool) {
					delete(images[i].Versions[versionIdentifier].Items, filename)
				}
			}

			if len(images[i].Versions[versionIdentifier].Items) == 0 {
				delete(images[i].Versions, versionIdentifier)
			}
		}

		if len(images[i].Versions) == 0 {
			continue
		}

		images[n] = images[i]
		n++
	}

	return images[:n], nil
}

func determineImagesToDeleteFromDB(originImages IncusImages, dbImages IncusImages) IncusImages {
	originImageNames := make(map[string]bool, len(originImages))
	for _, image := range originImages {
		originImageNames[image.Name] = true
	}

	imagesToDeleteFromDB := make(IncusImages, 0, len(dbImages))
	for _, image := range dbImages {
		if originImageNames[image.Name] {
			continue
		}

		imagesToDeleteFromDB = append(imagesToDeleteFromDB, image)
	}

	return imagesToDeleteFromDB
}

func getImageVersionFileLookup(images IncusImages) map[string]bool {
	lookup := map[string]bool{}
	for _, image := range images {
		for versionIdentifier, version := range image.Versions {
			for filename := range version.Items {
				lookup[imageVersionFileIdentifier(image, versionIdentifier, filename)] = true
			}
		}
	}

	return lookup
}

func hasMetadataFile(version api.IncusImageVersion) bool {
	for _, fileItem := range version.Items {
		if fileItem.FileType == "incus.tar.xz" {
			return true
		}
	}

	return false
}

func imageVersionFileIdentifier(image IncusImage, versionIdentifier string, filename string) string {
	return filepath.Join(image.FilePath(), versionIdentifier, filename)
}

func (s *imageIncusService) isSpaceAvailable(ctx context.Context, downloadImage IncusImage) error {
	var requiredSpaceTotal int64
	for _, version := range downloadImage.Versions {
		for _, fileItem := range version.Items {
			requiredSpaceTotal += fileItem.Size
		}
	}

	ui, err := s.filesRepo.UsageInformation(ctx)
	if err != nil {
		return fmt.Errorf("Failed to get usage information: %w", err)
	}

	if ui.TotalSpaceBytes < 1 {
		//domain-errors:internal Programmer error, the files repository reports nonsense.
		return fmt.Errorf("Files repository reported an invalid total space: %d", ui.TotalSpaceBytes)
	}

	if (float64(ui.AvailableSpaceBytes)-float64(requiredSpaceTotal))/float64(ui.TotalSpaceBytes) < 0.1 {
		return domain.NewErrorf(domain.ErrConstraintViolation, api.ErrorReasonInsufficientStorage, "Not enough space available in the files repository, %d bytes are required, %d bytes are available and 10%% of the total space is kept free after the download", requiredSpaceTotal, ui.AvailableSpaceBytes).
			WithHintf("Free space in the files repository, e.g. by removing images which are no longer needed.").
			WithDetail("required_bytes", strconv.FormatInt(requiredSpaceTotal, 10)).
			WithDetail("available_bytes", strconv.FormatUint(ui.AvailableSpaceBytes, 10))
	}

	return nil
}

type downloadItem struct {
	source            IncusImageSource
	image             *IncusImage
	versionIdentifier string
	filename          string
	file              api.IncusImageVersionItem
}

func (s *imageIncusService) downloadFile(ctx context.Context, item downloadItem) (err error) {
	stream, err := s.simplestreams.GetFile(ctx, item.source, item.file.Path)
	if err != nil {
		return fmt.Errorf(`Failed to fetch image %q, version %q, file %q from source %q: %w`, item.image.Name, item.versionIdentifier, item.filename, item.source.Name, err)
	}

	teeStream := stream
	var h hash.Hash

	if item.file.HashSha256 != "" {
		h = sha256.New()
		teeStream = iox.NewTeeReadCloser(stream, h)
	}

	commit, cancel, _, err := s.filesRepo.Put(ctx, item.image, item.versionIdentifier, item.filename, teeStream)
	defer func() {
		cancelErr := cancel()
		if cancelErr != nil {
			err = errors.Join(err, cancelErr)
		}
	}()
	if err != nil {
		return fmt.Errorf(`Failed to save stream for image %q, version %q, file %q from source %q: %w`, item.image.Name, item.versionIdentifier, item.filename, item.source.Name, err)
	}

	if item.file.HashSha256 != "" {
		checksum := hex.EncodeToString(h.Sum(nil))
		if item.file.HashSha256 != checksum {
			return domain.NewErrorf(domain.ErrConstraintViolation, "", "File %q of image %q, version %q does not match the checksum the source %q declares for it", item.filename, item.image.Name, item.versionIdentifier, item.source.Name).
				WithHintf("The download is corrupt or the source is inconsistent, try again and check the source, if it keeps failing.").
				WithDetail("image", item.image.Name).
				WithDetail("version", item.versionIdentifier).
				WithDetail("file", item.filename).
				WithDetail("source", item.source.Name).
				WithDetail("expected_sha256", item.file.HashSha256).
				WithDetail("actual_sha256", checksum)
		}
	}

	return commit()
}

func assertLocalSource(source string) error {
	// The refresh of a source owns its images and would revert the changes.
	if source == api.IncusImageSourceLocal {
		return nil
	}

	return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Images of source %q can not be changed, only images of source %q", source, api.IncusImageSourceLocal).
		WithHintf("Change the filter expression of the source to remove images or files.").
		WithDetail("source", source)
}
