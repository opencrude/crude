package remote

import (
	"context"
	"errors"
	"path"
	"strings"

	"crude/internal/typstpkg"
	"crude/workspace/pathbrowse"
	"crude/workspace/projectstore"

	"crude/core/coreprotocol"
	"crude/core/shellport"
)

var _ shellport.ClientFiles = (*Workspace)(nil)
var _ shellport.WorkspaceFolderCreator = (*Workspace)(nil)
var _ shellport.FileImporter = (*Workspace)(nil)

// ImportFile sends a client snapshot to the attached workspace. A change of
// connection never retargets the second half of a transfer.
func (w *Workspace) ImportFile(ctx context.Context, directory, name, source string, data []byte, progress func(int64, int64)) (string, error) {
	view := w.rpc()
	if view.Client == nil {
		return "", errDisconnected
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(w.ctx, cancel)
	defer stop()
	return view.ImportFile(ctx, w.CanonicalClientPath(directory), name, source, data, progress)
}

// ResolvePickerPath resolves an explicit absolute selection on the core host.
func (w *Workspace) ResolvePickerPath(ctx context.Context, value string) (coreprotocol.ClientDirectoryEntry, error) {
	var out coreprotocol.ClientDirectoryEntry
	err := w.call(ctx, coreprotocol.ClientFilesResolve, coreprotocol.FilePathRequest{Path: value}, &out)
	return out, err
}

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
	vol := pathbrowse.WindowsVolume(root)
	if v := pathbrowse.WindowsVolume(value); v != "" {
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

// BrowseDirectory lists the folders under a path in the current workspace.
func (w *Workspace) BrowseDirectory(ctx context.Context, value string) ([]coreprotocol.ClientDirectoryEntry, error) {
	var out coreprotocol.ClientDirectoryEntries
	err := w.call(ctx, coreprotocol.ClientFilesBrowse, coreprotocol.FilePathRequest{Path: w.CanonicalClientPath(value)}, &out)
	return out, err
}

// BrowseExternalDirectory includes drive roots belonging to the selected core.
func (w *Workspace) BrowseExternalDirectory(ctx context.Context, value string) (coreprotocol.ExternalDirectory, error) {
	var out coreprotocol.ExternalDirectory
	err := w.call(ctx, coreprotocol.ClientFilesBrowseExternal, coreprotocol.FilePathRequest{Path: w.CanonicalClientPath(value)}, &out)
	return out, err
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
// The specified root is resolved on the core host, also for a remote core.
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

// ReadTypstPackage fetches one versioned package on the trusted workspace host.
func (w *Workspace) ReadTypstPackage(ctx context.Context, spec string) ([]byte, error) {
	client, id := w.conn()
	if client == nil {
		return nil, errDisconnected
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(w.ctx, cancel)
	defer stop()
	var out coreprotocol.TypstPackageRequest
	data, _, err := client.DownloadBulk(ctx, id, coreprotocol.FilesTypstPackage, &coreprotocol.TypstPackageRequest{Spec: spec}, &out, typstpkg.MaxArchive)
	if err != nil {
		return nil, err
	}
	if out.Spec != spec {
		return nil, errors.New("the Typst package does not match the request")
	}
	return data, nil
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

// ReadWorkspaceResources lists one retained workspace without switching to it.
func (w *Workspace) ReadWorkspaceResources(ctx context.Context, id, root string) (projectstore.Resources, error) {
	var out coreprotocol.WorkspaceResources
	err := w.callCancellable(ctx, coreprotocol.SavedWorkspaceResources, &coreprotocol.WorkspaceResourcesRequest{ID: id, Root: root}, &out)
	return out.Items, err
}

// WorkspaceCatalogNamespace is the profile's immutable backend namespace, not
// the path or workspace ID (both can be identical on disjoint hosts).
func (w *Workspace) WorkspaceCatalogNamespace() string { return w.namespace }
