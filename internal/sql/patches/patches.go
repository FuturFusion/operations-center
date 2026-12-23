package patches

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/image"
	dbdriver "github.com/FuturFusion/operations-center/internal/sql/sqlite"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/file"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/pathutil"
	"github.com/FuturFusion/operations-center/shared/api"
)

type patchStage int

// Define the stages that patches can run at.
const (
	noStageSet patchStage = iota
	PreSecurityInfrastructure
)

type patchScope int

const (
	// scopeCluster patches change the database or the shared config and run once per cluster.
	scopeCluster patchScope = iota

	// scopeMember patches change the files of a member and run once on every member.
	scopeMember
)

/*
Patches are one-time actions that are sometimes needed to update:

  - move things around on the filesystem
  - migrate settings in the configuration

Those patches are applied at startup time after the database schema
has been fully updated. Patches can therefore assume a working database.
A patch runs again, if the server stops before the patch is recorded as applied.
Patches must therefore be safe to run again.

DO NOT use this mechanism for database schema updates. Schema updates must be
done through the separate schema update mechanism.

Only append to the patches list, never remove entries and never re-order them.
*/
var patches = []patch{
	{name: "rename_channels_to_upstream_channels", stage: PreSecurityInfrastructure, scope: scopeCluster, run: patchRenameChannelsToUpstreamChannels},
	{name: "remove_var_lib_operations_center_terraform_dirs", stage: PreSecurityInfrastructure, scope: scopeMember, run: patchRemoveVarLibOperationCenterTerraformDirs},
	{name: "remove_var_cache_operations_center_acme_dir", stage: PreSecurityInfrastructure, scope: scopeMember, run: patchRemoveVarCacheOperationsCenterACMEDir},
	{name: "incus_images_per_source_directory", stage: PreSecurityInfrastructure, scope: scopeMember, run: patchIncusImagesPerSourceDirectory},
}

func patchRenameChannelsToUpstreamChannels(ctx context.Context, name string, _ dbdriver.DBTX, _ int64, _ *os.Root, _ *os.Root) error {
	updatesCfg := config.GetUpdates()

	updatesCfg.FilterExpression = strings.ReplaceAll(updatesCfg.FilterExpression, "channels", "upstream_channels")
	return config.UpdateUpdates(ctx, updatesCfg.UpdatesPut)
}

func patchRemoveVarLibOperationCenterTerraformDirs(ctx context.Context, name string, _ dbdriver.DBTX, _ int64, varRoot *os.Root, _ *os.Root) error {
	err := varRoot.RemoveAll("servercerts")
	if err != nil {
		return err
	}

	return varRoot.RemoveAll("terraform")
}

func patchRemoveVarCacheOperationsCenterACMEDir(ctx context.Context, name string, _ dbdriver.DBTX, _ int64, _ *os.Root, cacheRoot *os.Root) error {
	return cacheRoot.RemoveAll("acme")
}

func patchIncusImagesPerSourceDirectory(ctx context.Context, name string, db dbdriver.DBTX, memberID int64, varRoot *os.Root, _ *os.Root) error {
	// Move the files from "images/<os>/<release>/<arch>/<variant>" to
	// "images/<source>/<os>/<release>/<arch>/<variant>". Before, images of
	// different sources could share a directory.
	// Each member moves only the files of the images it stores.
	const newDir = "images"

	// A source can have the same name as an operating system, so the old tree
	// moves to "images/.v1" first. Source names cannot contain ".". The old tree
	// stays inside "images", because "images" might be a mount point.
	oldDir := filepath.Join(newDir, ".v1")

	images, err := getIncusImagesLocalFirst(ctx, db, memberID)
	if err != nil {
		return err
	}

	oldExists, err := file.ExistsIn(varRoot, oldDir)
	if err != nil {
		return fmt.Errorf("Failed to check %q: %w", oldDir, err)
	}

	if !oldExists {
		newExists, err := file.ExistsIn(varRoot, newDir)
		if err != nil {
			return fmt.Errorf("Failed to check %q: %w", newDir, err)
		}

		if !newExists {
			return nil
		}

		// Only move the directories of the images. Other entries stay, for
		// example "lost+found" of a mount point.
		err = moveDirEntries(varRoot, newDir, oldDir, incusImageOperatingSystemDirs(images))
		if err != nil {
			return err
		}
	}

	// Move the files outside of a transaction. A transaction might be retried,
	// but it can not roll back the move.
	missingVersions := make(map[int64][]string, len(images))
	for _, img := range images {
		missing, err := moveIncusImageVersions(ctx, varRoot, oldDir, newDir, img)
		if err != nil {
			return err
		}

		if len(missing) > 0 {
			missingVersions[img.ID] = missing
		}
	}

	err = removeIncusImageVersions(ctx, db, memberID, missingVersions)
	if err != nil {
		return err
	}

	// Keep the old tree. It marks the move as started until the patch is
	// recorded as applied. Then the daemon removes all unknown files in "images".
	logLeftoverFiles(ctx, varRoot, oldDir)

	return nil
}

// moveIncusImageVersions moves the versions of img from oldDir to newDir. It returns the versions without files.
func moveIncusImageVersions(ctx context.Context, varRoot *os.Root, oldDir string, newDir string, img image.IncusImage) ([]string, error) {
	oldImageDir := filepath.Join(oldDir, strings.ToLower(img.OperatingSystem), strings.ToLower(img.Release), strings.ToLower(img.Architecture), strings.ToLower(img.Variant))
	newImageDir := filepath.Join(newDir, img.FilePath())

	validImagePath := isIncusImagePathValid(img)

	var missing []string
	for versionIdentifier := range img.Versions {
		if !validImagePath || !pathutil.IsPathElement(versionIdentifier) {
			slog.WarnContext(ctx, "Remove incus image version with an invalid path", slog.String("source", img.Source), slog.String("image", img.Name), slog.String("version", versionIdentifier))
			missing = append(missing, versionIdentifier)
			continue
		}

		newVersionDir := filepath.Join(newImageDir, versionIdentifier)
		moved, err := file.ExistsIn(varRoot, newVersionDir)
		if err != nil {
			return nil, fmt.Errorf("Failed to check %q: %w", newVersionDir, err)
		}

		if moved {
			continue
		}

		oldVersionDir := filepath.Join(oldImageDir, versionIdentifier)
		exists, err := file.ExistsIn(varRoot, oldVersionDir)
		if err != nil {
			return nil, fmt.Errorf("Failed to check %q: %w", oldVersionDir, err)
		}

		if !exists {
			slog.WarnContext(ctx, "Remove incus image version without files", slog.String("source", img.Source), slog.String("image", img.Name), slog.String("version", versionIdentifier))
			missing = append(missing, versionIdentifier)
			continue
		}

		err = varRoot.MkdirAll(newImageDir, 0o700)
		if err != nil {
			return nil, fmt.Errorf("Failed to create %q: %w", newImageDir, err)
		}

		err = varRoot.Rename(oldVersionDir, newVersionDir)
		if err != nil {
			return nil, fmt.Errorf("Failed to move %q to %q: %w", oldVersionDir, newVersionDir, err)
		}
	}

	return missing, nil
}

// removeIncusImageVersions removes the versions, given by image ID, from the images stored on the member memberID.
func removeIncusImageVersions(ctx context.Context, db dbdriver.DBTX, memberID int64, versions map[int64][]string) error {
	return transaction.Do(ctx, func(ctx context.Context) error {
		dbtx := transaction.GetDBTX(ctx, db)

		for imageID, identifiers := range versions {
			// Other members might already run and change or remove the image.
			var imageVersions api.IncusImageVersions
			err := dbtx.QueryRowContext(ctx, `SELECT versions FROM incus_images WHERE id = ? AND member_id = ?`, imageID, memberID).Scan(&imageVersions)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}

			if err != nil {
				return fmt.Errorf("Failed to get versions of incus image %d: %w", imageID, err)
			}

			for _, identifier := range identifiers {
				delete(imageVersions, identifier)
			}

			_, err = dbtx.ExecContext(ctx, `UPDATE incus_images SET versions = ? WHERE id = ?`, imageVersions, imageID)
			if err != nil {
				return fmt.Errorf("Failed to update versions of incus image %d: %w", imageID, err)
			}
		}

		return nil
	})
}

// getIncusImagesLocalFirst returns the incus images stored on the member memberID.
// Images of other sources can be downloaded again. Local images cannot, so they get the files first.
func getIncusImagesLocalFirst(ctx context.Context, db dbdriver.DBTX, memberID int64) (image.IncusImages, error) {
	return transaction.DoAndReturn(ctx, func(ctx context.Context) (image.IncusImages, error) {
		rows, err := transaction.GetDBTX(ctx, db).QueryContext(ctx, `
SELECT incus_images.id, incus_image_sources.name, incus_images.name, operating_system, release, architecture, variant, versions
  FROM incus_images
  JOIN incus_image_sources ON incus_images.incus_image_source_id = incus_image_sources.id
  WHERE incus_images.member_id = ?
  ORDER BY incus_image_sources.name <> ?, incus_images.id`, memberID, api.IncusImageSourceLocal)
		if err != nil {
			return nil, fmt.Errorf("Failed to get incus images: %w", err)
		}

		defer func() { _ = rows.Close() }()

		var images image.IncusImages
		for rows.Next() {
			var img image.IncusImage
			err = rows.Scan(&img.ID, &img.Source, &img.Name, &img.OperatingSystem, &img.Release, &img.Architecture, &img.Variant, &img.Versions)
			if err != nil {
				return nil, fmt.Errorf("Failed to scan incus image: %w", err)
			}

			images = append(images, img)
		}

		err = rows.Err()
		if err != nil {
			return nil, fmt.Errorf("Failed to get incus images: %w", err)
		}

		return images, nil
	})
}

func incusImageOperatingSystemDirs(images image.IncusImages) []string {
	dirs := make([]string, 0, len(images))
	for _, img := range images {
		dir := strings.ToLower(img.OperatingSystem)
		if pathutil.IsPathElement(dir) {
			dirs = append(dirs, dir)
		}
	}

	slices.Sort(dirs)
	return slices.Compact(dirs)
}

func moveDirEntries(root *os.Root, dir string, target string, names []string) error {
	partialDir := target + ".partial"
	err := root.MkdirAll(partialDir, 0o700)
	if err != nil {
		return fmt.Errorf("Failed to create %q: %w", partialDir, err)
	}

	for _, name := range names {
		if name == filepath.Base(partialDir) {
			continue
		}

		err = root.Rename(filepath.Join(dir, name), filepath.Join(partialDir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return fmt.Errorf("Failed to move %q to %q: %w", name, partialDir, err)
		}
	}

	// The final rename marks the move as complete. A failed move continues on
	// the next run.
	err = root.Rename(partialDir, target)
	if err != nil {
		return fmt.Errorf("Failed to move %q to %q: %w", partialDir, target, err)
	}

	return nil
}

func logLeftoverFiles(ctx context.Context, root *os.Root, dir string) {
	err := fs.WalkDir(root.FS(), dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}

		slog.WarnContext(ctx, "Remove incus image file without image", slog.String("path", path))
		return nil
	})
	if err != nil {
		slog.WarnContext(ctx, "Failed to list the incus image files without image", slog.String("path", dir), logger.Err(err))
	}
}

func isIncusImagePathValid(img image.IncusImage) bool {
	for _, element := range []string{img.Source, img.OperatingSystem, img.Release, img.Architecture, img.Variant} {
		if !pathutil.IsPathElement(element) {
			return false
		}
	}

	return true
}
