package system

import "errors"

// ErrRestoreRolledBack reports a restore, which has been rolled back or discarded.
var ErrRestoreRolledBack = errors.New("Restore did not complete, the state before the restore is in place")

// MemberFiles is a set of files of a store, which another cluster member stores.
type MemberFiles struct {
	Store string

	// Name is the slash separated path of the directory in the store.
	Name string

	MemberName    string
	MemberAddress string
}

// BackupOptions selects the optional content of a backup.
type BackupOptions struct {
	Images  bool
	Updates bool
}
