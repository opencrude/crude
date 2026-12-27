package filetree

// FileEvent represents the type of change that occurred to a file or directory.
type FileEvent int

const (
	// FileCreated is emitted when a new file or directory is created.
	FileCreated FileEvent = iota
	// FileModified is emitted when an existing file or directory is modified.
	FileModified
	// FileDeleted is emitted when a file or directory is removed.
	FileDeleted
	// FileRenamed is emitted when a file or directory is renamed/moved.
	FileRenamed
)

// String returns a human-readable name for the event type.
func (e FileEvent) String() string {
	switch e {
	case FileCreated:
		return "FileCreated"
	case FileModified:
		return "FileModified"
	case FileDeleted:
		return "FileDeleted"
	case FileRenamed:
		return "FileRenamed"
	default:
		return "Unknown"
	}
}

// FileChangeEvent describes a single file system change.
type FileChangeEvent struct {
	// Type is the kind of change (created, modified, deleted, renamed).
	Type FileEvent

	// Path is the absolute path of the changed file or directory.
	Path string

	// OldPath is the previous path for renames; empty for other event types.
	OldPath string
}
