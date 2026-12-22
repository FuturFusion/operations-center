package domain

// FileUnit is a directory of a store whose files are stored by a single member.
type FileUnit struct {
	Store string

	// Name is the slash separated path of the directory in the store.
	Name string

	// ID identifies the unit in the repository providing it.
	ID int64
}
