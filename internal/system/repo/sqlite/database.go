package sqlite

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"

	"github.com/FuturFusion/operations-center/internal/sql/dbschema"
	dbdriver "github.com/FuturFusion/operations-center/internal/sql/sqlite"
	"github.com/FuturFusion/operations-center/internal/system"
	"github.com/FuturFusion/operations-center/internal/util/logger"
)

// databaseFilename is the name of the database file used by dbdriver.Open.
const databaseFilename = "local.db"

// inventoryTables are omitted from a snapshot, they are synced again after a restore.
var inventoryTables = []string{
	"images",
	"instances",
	"networks",
	"network_acls",
	"network_address_sets",
	"network_forwards",
	"network_integrations",
	"network_load_balancers",
	"network_peers",
	"network_zones",
	"profiles",
	"projects",
	"storage_buckets",
	"storage_pools",
	"storage_volumes",
}

// imageTables are omitted from a snapshot without images, they are fetched again from the image sources.
var imageTables = []string{
	"incus_images",
}

// DumpFunc returns the files of a consistent copy of the global database by file name. The write-ahead log ends in "-wal".
type DumpFunc func(ctx context.Context) (map[string][]byte, error)

type database struct {
	dump DumpFunc
}

var _ system.DatabaseRepo = database{}

func NewDatabase(dump DumpFunc) database {
	return database{
		dump: dump,
	}
}

func (d database) Snapshot(ctx context.Context, dir string, options system.BackupOptions) error {
	err := d.writeDump(ctx, dir)
	if err != nil {
		return err
	}

	snapshot, err := dbdriver.Open(dir)
	if err != nil {
		return err
	}

	defer func() {
		err := snapshot.Close()
		if err != nil {
			slog.WarnContext(ctx, "Failed to close database snapshot", slog.String("directory", dir), logger.Err(err))
		}
	}()

	// Moves the write-ahead log of the dump into the database file, which is archived alone.
	var journalMode string
	err = snapshot.QueryRowContext(ctx, `PRAGMA journal_mode=DELETE`).Scan(&journalMode)
	if err != nil {
		return fmt.Errorf("Failed to checkpoint database snapshot: %w", err)
	}

	// SQLite reports a failed switch by returning the previous journal mode.
	if !strings.EqualFold(journalMode, "delete") {
		return fmt.Errorf("Failed to checkpoint database snapshot: journal mode is %q", journalMode)
	}

	_, err = snapshot.ExecContext(ctx, `PRAGMA foreign_keys=OFF`)
	if err != nil {
		return fmt.Errorf("Failed to disable foreign keys on database snapshot: %w", err)
	}

	tables := inventoryTables
	if !options.Images {
		tables = append(slices.Clone(tables), imageTables...)
	}

	for _, table := range tables {
		_, err = snapshot.ExecContext(ctx, `DELETE FROM `+table)
		if err != nil {
			return fmt.Errorf("Failed to remove table %q from database snapshot: %w", table, err)
		}
	}

	_, err = snapshot.ExecContext(ctx, `VACUUM`)
	if err != nil {
		return fmt.Errorf("Failed to compact database snapshot: %w", err)
	}

	return snapshot.Close()
}

// writeDump writes the dump of the global database as databaseFilename to dir.
func (d database) writeDump(ctx context.Context, dir string) error {
	files, err := d.dump(ctx)
	if err != nil {
		return fmt.Errorf("Failed to create database snapshot: %w", err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}

	defer root.Close()

	var written bool
	for name, data := range files {
		filename := databaseFilename
		if strings.HasSuffix(name, "-wal") {
			filename += "-wal"
		} else if written {
			return fmt.Errorf("Failed to create database snapshot: unexpected file %q", name)
		} else {
			written = true
		}

		err = root.WriteFile(filename, data, 0o600)
		if err != nil {
			return fmt.Errorf("Failed to write database snapshot: %w", err)
		}
	}

	if !written {
		return errors.New("Failed to create database snapshot: the dump holds no database")
	}

	return nil
}

func (d database) SchemaVersion(ctx context.Context, dir string) (current int, latest int, _ error) {
	db, err := dbdriver.Open(dir)
	if err != nil {
		return -1, -1, err
	}

	defer func() {
		err := db.Close()
		if err != nil {
			slog.WarnContext(ctx, "Failed to close database of backup", slog.String("directory", dir), logger.Err(err))
		}
	}()

	return dbschema.Version(ctx, db.DB)
}

func (d database) IsStandalone(ctx context.Context, dir string) (bool, error) {
	db, err := dbdriver.Open(dir)
	if err != nil {
		return false, err
	}

	defer func() {
		err := db.Close()
		if err != nil {
			slog.WarnContext(ctx, "Failed to close database of backup", slog.String("directory", dir), logger.Err(err))
		}
	}()

	// A standalone server is the only member, with the address 0.0.0.0.
	var members, standalone int

	err = db.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(CASE WHEN address = '0.0.0.0' THEN 1 END) FROM cluster_members`).Scan(&members, &standalone)
	if err != nil {
		return false, fmt.Errorf("Failed to read the members of the database: %w", err)
	}

	return members == 1 && standalone == 1, nil
}
