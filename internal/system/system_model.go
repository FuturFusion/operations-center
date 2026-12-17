package system

import "errors"

// ErrRestoreRolledBack reports a restore, which has been rolled back or discarded.
var ErrRestoreRolledBack = errors.New("Restore did not complete, the state before the restore is in place")

// BackupOptions selects the optional content of a backup.
type BackupOptions struct {
	Images  bool
	Updates bool
}
