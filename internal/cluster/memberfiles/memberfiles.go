package memberfiles

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"syscall"
	"time"
)

// Stores, each one is the directory of the same name in the var dir.
const (
	StoreUpdates   = "updates"
	StoreImages    = "images"
	StoreArtifacts = "artifacts"

	// StoreBMCRecordings is not accessible for the other members.
	StoreBMCRecordings = "bmc-recordings"
)

// DeleteStores removes all files of all stores in varRoot, e.g. when the database is replaced.
func DeleteStores(varRoot *os.Root) error {
	stores := []string{StoreUpdates, StoreImages, StoreArtifacts, StoreBMCRecordings}

	errs := make([]error, 0, len(stores))
	for _, store := range stores {
		errs = append(errs, deleteStore(varRoot, store))
	}

	return errors.Join(errs...)
}

// Covers file systems with timestamps of one second. A larger margin keeps files
// written right before a quick restart.
const unknownFileMargin = time.Second

var processStart = time.Now()

func writtenBeforeStart(entry fs.DirEntry) bool {
	info, err := entry.Info()

	return err == nil && info.ModTime().Before(processStart.Add(-unknownFileMargin))
}

// DeleteUnknownFiles deletes the files in root whose path is not listed in known.
// It also deletes the directories left empty.
// It keeps the entries modified less than a second before this process started.
// A file system with coarse timestamps can date a file written right now, for example by an upload, slightly earlier.
func DeleteUnknownFiles(root *os.Root, known map[string]bool) error {
	var dirs []string
	err := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}

			return err
		}

		if name == "." {
			return nil
		}

		if entry.IsDir() {
			if writtenBeforeStart(entry) {
				dirs = append(dirs, name)
			}

			return nil
		}

		if known[name] || !writtenBeforeStart(entry) {
			return nil
		}

		return root.Remove(name)
	})
	if err != nil {
		return err
	}

	// Directories are walked in lexical order, so children come after their parents.
	for _, d := range slices.Backward(dirs) {
		err = root.Remove(d)
		if err != nil && !errors.Is(err, syscall.ENOTEMPTY) {
			return err
		}
	}

	return nil
}

// DeleteUnknownFilesIn deletes the unknown files of store in varRoot like DeleteUnknownFiles.
func DeleteUnknownFilesIn(varRoot *os.Root, store string, known map[string]bool) error {
	root, err := varRoot.OpenRoot(store)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	defer root.Close()

	return DeleteUnknownFiles(root, known)
}
