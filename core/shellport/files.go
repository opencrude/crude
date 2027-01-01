package shellport

import (
	"context"

	"crude/workspace"
	"crude/workspace/eventbus"
	"crude/workspace/fileio"
	"crude/workspace/fileops"
)

// ProjectFormatter formats saved project files through the core-owned catalog
// formatter and one transactional file owner. It is optional for read-only
// shells and test doubles.
type ProjectFormatter interface {
	FormatProject(context.Context) (workspace.FormatProjectResult, error)
}

// SelectedFormatter formats only the named saved files in a trusted workspace.
type SelectedFormatter interface {
	FormatSelectedFiles(context.Context, []string) (workspace.FormatProjectResult, error)
}

// FileImporter copies a client file or terminal-supplied bytes to a new
// workspace file. Only directory and name are interpreted on the core host.
type FileImporter interface {
	ImportFile(ctx context.Context, directory, name, source string, data []byte, progress func(sent, total int64)) (string, error)
}

// Files is the filesystem mutation and project-search surface.
type Files interface {
	// Documents is the editor save scheduler; nil until EnsureDocuments.
	Documents() DocumentService
	// EnsureDocuments creates the save scheduler on first use and routes its events to bus.
	EnsureDocuments(bus *eventbus.Bus) DocumentService
	// LSPMgr is the language-server manager; nil when unavailable.
	LSPMgr() LSPService
	// CreateFile creates an empty file at the given path. The path must be
	// absolute and under the workspace root. The result is returned directly to
	// the caller.
	CreateFile(path string) fileops.ResultMsg
	// CreateFolder creates a directory (and parents) at the given path. The path
	// must be absolute and under the workspace root. The result is returned
	// directly to the caller.
	CreateFolder(path string) fileops.ResultMsg
	// RenamePath renames a file or folder from oldPath to newPath. Both paths must
	// be absolute and under the workspace root. The result is returned directly to
	// the caller.
	RenamePath(oldPath, newPath string) fileops.ResultMsg
	// CopyPath copies a file or folder to newPath, which must not exist. Both
	// paths must be absolute and under the workspace root. A failed copy
	// leaves nothing behind.
	CopyPath(oldPath, newPath string) fileops.ResultMsg
	// DeletePath removes a file or directory at the given path. Directories are
	// removed recursively. The path must be absolute and under the workspace root.
	// The result is returned directly to the caller.
	DeletePath(ctx context.Context, path string, progress func(string)) fileops.ResultMsg
	// ApplyWorkspaceEdit applies a set of text edits to files on disk.
	// Language edits instead use the immutable ReviewedEdits capability.
	// The result is returned directly to the caller.
	ApplyWorkspaceEdit(edits []fileops.Edit) fileops.ResultMsg
	// StartProjectSearch starts a workspace-rooted search. Completion is published
	// through the event bus as ProjectSearchCompletedMsg; no domain result is returned
	// to the TUI method caller.
	StartProjectSearch(query string, opts fileio.ProjectSearchOptions) uint64
	// CancelProjectSearch stops the active workspace project search.
	CancelProjectSearch()
}
