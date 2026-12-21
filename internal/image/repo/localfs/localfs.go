package localfs

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/image"
	"github.com/FuturFusion/operations-center/internal/util/file"
	"github.com/FuturFusion/operations-center/internal/util/iox"
)

type localfs struct {
	root *os.Root
}

var _ image.ImageIncusFileRepo = localfs{}

// New returns an incus image files repository, which stores the files in root.
func New(root *os.Root) *localfs {
	return &localfs{
		root: root,
	}
}

func (l localfs) UsageInformation(_ context.Context) (domain.UsageInformation, error) {
	return file.UsageInformationForPath(l.root.Name())
}

// imagePath returns the path of img, extended by elements, relative to the
// root. Every path element must be a single file name. This keeps the path
// inside the root.
func imagePath(img *image.IncusImage, elements ...string) (string, error) {
	for _, element := range append([]string{img.OperatingSystem, img.Release, img.Architecture, img.Variant}, elements...) {
		err := image.ValidateIncusImageFilename(element)
		if err != nil {
			return "", err
		}
	}

	return filepath.Join(append([]string{img.FilePath()}, elements...)...), nil
}

func (l localfs) Exists(ctx context.Context, img *image.IncusImage, versionIdentifier string, filename string) (bool, error) {
	name, err := imagePath(img, versionIdentifier, filename)
	if err != nil {
		return false, err
	}

	_, err = l.root.Stat(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}

		return false, err
	}

	return true, nil
}

func (l localfs) Get(ctx context.Context, img *image.IncusImage, versionIdentifier string, filename string) (io.ReadCloser, int64, error) {
	name, err := imagePath(img, versionIdentifier, filename)
	if err != nil {
		return nil, 0, err
	}

	f, err := l.root.Open(name)
	if err != nil {
		return nil, 0, err
	}

	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}

	return f, fi.Size(), nil
}

func (l localfs) Put(ctx context.Context, img *image.IncusImage, versionIdentifier string, filename string, content io.ReadCloser) (image.CommitFunc, image.CancelFunc, int64, error) {
	name, err := imagePath(img, versionIdentifier, filename)
	if err != nil {
		return nil, content.Close, 0, err
	}

	var temporaryName string
	var target *os.File
	committed := false
	closed := false

	// A failed commit closes the files already. Cancel must not close them again.
	closeFiles := func() error {
		if closed {
			return nil
		}

		closed = true

		contentCloseErr := content.Close()

		var targetCloseErr error
		if target != nil {
			targetCloseErr = target.Close()
		}

		return errors.Join(contentCloseErr, targetCloseErr)
	}

	cancel := func() error {
		if committed {
			return nil
		}

		closeErr := closeFiles()

		var temporaryFileRemoveErr error
		if temporaryName != "" && file.PathExistsIn(l.root, temporaryName) {
			temporaryFileRemoveErr = l.root.Remove(temporaryName)
		}

		return errors.Join(closeErr, temporaryFileRemoveErr)
	}

	err = l.root.MkdirAll(filepath.Dir(name), 0o700)
	if err != nil {
		return nil, cancel, 0, err
	}

	// Parallel downloads of the same file must not write to the same temporary file.
	target, temporaryName, err = file.CreateTempIn(l.root, filepath.Dir(name), filepath.Base(name)+".*.partial")
	if err != nil {
		return nil, cancel, 0, err
	}

	size, err := iox.SafeCopy(target, content)
	if err != nil {
		return nil, cancel, 0, err
	}

	commit := func() (err error) {
		defer func() {
			if file.PathExistsIn(l.root, temporaryName) {
				removeErr := l.root.Remove(temporaryName)
				if removeErr != nil {
					err = errors.Join(err, removeErr)
				}
			}
		}()

		closeErr := closeFiles()
		temporaryFileRenameErr := l.root.Rename(temporaryName, name)

		err = errors.Join(closeErr, temporaryFileRenameErr)
		if err != nil {
			return err
		}

		committed = true

		return nil
	}

	return commit, cancel, size, err
}

func (l localfs) Delete(ctx context.Context, img *image.IncusImage) error {
	return l.removeAll(img)
}

func (l localfs) DeleteVersion(ctx context.Context, img *image.IncusImage, versionIdentifier string) error {
	return l.removeAll(img, versionIdentifier)
}

func (l localfs) DeleteVersionFile(ctx context.Context, img *image.IncusImage, versionIdentifier string, filename string) error {
	return l.removeAll(img, versionIdentifier, filename)
}

func (l localfs) removeAll(img *image.IncusImage, elements ...string) error {
	name, err := imagePath(img, elements...)
	if err != nil {
		return err
	}

	return l.root.RemoveAll(name)
}

// RemovePartialFiles removes the temporary files of downloads that a crash
// interrupted. Call it only while no download runs.
func (l localfs) RemovePartialFiles() error {
	var errs []error
	err := fs.WalkDir(l.root.FS(), ".", func(name string, dirEntry fs.DirEntry, err error) error {
		if err != nil {
			errs = append(errs, err)
			return nil
		}

		if dirEntry.IsDir() || !strings.HasSuffix(dirEntry.Name(), ".partial") {
			return nil
		}

		err = l.root.Remove(name)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}

		return nil
	})

	return errors.Join(append(errs, err)...)
}
