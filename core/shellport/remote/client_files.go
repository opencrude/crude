package remote

import (
	"context"
	"path"
	"strings"

	"crude/workspace/pathbrowse"
	"crude/workspace/projectstore"

	"crude/core/coreprotocol"
	"crude/core/shellport"
)

var _ shellport.ClientFiles = (*Workspace)(nil)
var _ shellport.WorkspaceFolderCreator = (*Workspace)(nil)

// CanonicalClientPath is lexical and uses the core root, never local Getwd/Abs.
// Slash normalization also preserves drive-qualified core paths on Unix clients.
func (w *Workspace) CanonicalClientPath(value string) string {
	// An attached root is host-absolute. A POSIX root can contain literal
	// backslashes; do not convert any part of it (or its filenames).
	root := w.root
	if strings.HasPrefix(root, "/") && !strings.HasPrefix(root, "//") {
		if path.IsAbs(value) {
			return path.Clean(value)
		}
		return path.Join(root, value)
	}
	root = strings.ReplaceAll(root, `\`, "/")
	value = strings.ReplaceAll(value, `\`, "/")
	vol := windowsVolume(root)
	if v := windowsVolume(value); v != "" {
		vol, value = v, value[len(v):]
	} else if !path.IsAbs(value) {
		value = path.Join("/", root[len(vol):], value)
	}
	tail := path.Clean("/" + value)
	if tail == "/" && !strings.HasSuffix(vol, ":") {
		return vol
	}
	return vol + tail
}

// windowsVolume splits a slash-normalized host path at its drive or share.
// Keep .. inside that volume, also for extended-length drive and UNC paths.
func windowsVolume(s string) string {
	if len(s) >= 3 && s[1:3] == ":/" {
		return s[:2]
	}
	if !strings.HasPrefix(s, "//") {
		return ""
	}
	start := 2
	if len(s) >= 8 && strings.EqualFold(s[:8], "//?/UNC/") {
		start = 8
	}
	server, rest, ok := strings.Cut(s[start:], "/")
	if !ok || server == "" {
		return ""
	}
	share, _, _ := strings.Cut(rest, "/")
	if share == "" {
		return ""
	}
	return s[:start+len(server)+1+len(share)]
}

func (w *Workspace) browseClientDirectory(ctx context.Context, value string, external bool) ([]coreprotocol.ClientDirectoryEntry, error) {
	method := coreprotocol.ClientFilesBrowse
	if external {
		method = coreprotocol.ClientFilesBrowseExternal
	}
	var out coreprotocol.ClientDirectoryEntries
	err := w.call(ctx, method, coreprotocol.FilePathRequest{Path: w.CanonicalClientPath(value)}, &out)
	return out, err
}

// BrowseDirectory lists the folders under a path for the client file browser.
func (w *Workspace) BrowseDirectory(ctx context.Context, value string) ([]coreprotocol.ClientDirectoryEntry, error) {
	return w.browseClientDirectory(ctx, value, false)
}

// BrowseExternalDirectory lists folders outside the workspace for the client file browser.
func (w *Workspace) BrowseExternalDirectory(ctx context.Context, value string) ([]coreprotocol.ClientDirectoryEntry, error) {
	return w.browseClientDirectory(ctx, value, true)
}

// CatalogFiles lists paths in the logical workspace checkout.
func (w *Workspace) CatalogFiles(ctx context.Context, includeHidden bool) (pathbrowse.Catalog, error) {
	return w.CatalogExecutionFiles(ctx, "", includeHidden)
}

// CatalogExecutionFiles lists paths in the selected execution checkout. An empty ID selects the logical workspace.
func (w *Workspace) CatalogExecutionFiles(ctx context.Context, id string, includeHidden bool) (pathbrowse.Catalog, error) {
	var out pathbrowse.Catalog
	err := w.call(ctx, coreprotocol.FilesCatalog, coreprotocol.FileCatalogRequest{ExecutionID: id, IncludeHidden: includeHidden}, &out)
	return out, err
}

// CatalogFolders is request-owned navigation, not a project search catalog.
// The specified root is resolved on the core host, including over SSH.
func (w *Workspace) CatalogFolders(ctx context.Context, root string, includeHidden bool) (pathbrowse.Catalog, error) {
	var out pathbrowse.Catalog
	err := w.call(ctx, coreprotocol.StartupCatalog, coreprotocol.StartupCatalogRequest{Root: root, IncludeHidden: includeHidden}, &out)
	return out, err
}

// CatalogExternalFiles searches the folder explicitly chosen in the file
// picker. The core validates its own paths and reads no file contents.
func (w *Workspace) CatalogExternalFiles(ctx context.Context, root string, includeHidden bool) (pathbrowse.Catalog, error) {
	var out pathbrowse.Catalog
	err := w.call(ctx, coreprotocol.ClientFilesCatalogExternal, coreprotocol.ClientCatalogRequest{Root: w.CanonicalClientPath(root), IncludeHidden: includeHidden}, &out)
	return out, err
}

func (w *Workspace) CreateWorkspaceFolder(ctx context.Context, parent, name string) (string, error) {
	var out coreprotocol.StartupCreateFolderResult
	err := w.call(ctx, coreprotocol.StartupCreateFolder, coreprotocol.StartupCreateFolderRequest{Parent: parent, Name: name}, &out)
	return out.Path, err
}
func (w *Workspace) readClientFile(ctx context.Context, value string, external bool) ([]byte, error) {
	return w.ReadClientFileLimit(ctx, value, external, coreprotocol.MaxFileRead)
}
func (w *Workspace) ReadClientFileLimit(ctx context.Context, value string, external bool, maxBytes int) ([]byte, error) {
	w.connMu.Lock()
	client, id := w.client, w.id
	w.connMu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(w.ctx, cancel)
	defer stop()
	return client.ReadClientFileLimit(ctx, id, w.CanonicalClientPath(value), external, maxBytes)
}
func (w *Workspace) ReadClientFile(ctx context.Context, value string) ([]byte, error) {
	return w.readClientFile(ctx, value, false)
}
func (w *Workspace) ReadExternalClientFile(ctx context.Context, value string) ([]byte, error) {
	return w.readClientFile(ctx, value, true)
}

// ListSavedWorkspaces returns the workspaces that the core has saved.
func (w *Workspace) ListSavedWorkspaces(ctx context.Context) ([]projectstore.Info, error) {
	var out coreprotocol.WorkspaceInfos
	err := w.callCancellable(ctx, coreprotocol.SavedWorkspaces, &coreprotocol.Empty{}, &out)
	return out, err
}

// ReadWorkspaceActivity returns the recent activity of each saved workspace.
func (w *Workspace) ReadWorkspaceActivity(ctx context.Context) (map[string]projectstore.Activity, error) {
	var out coreprotocol.WorkspaceActivities
	err := w.callCancellable(ctx, coreprotocol.SavedWorkspaceActivity, &coreprotocol.Empty{}, &out)
	return out, err
}

// WorkspaceCatalogNamespace is the profile's immutable backend namespace, not
// the path or workspace ID (both can be identical on disjoint hosts).
func (w *Workspace) WorkspaceCatalogNamespace() string { return w.namespace }
