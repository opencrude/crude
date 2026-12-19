package viewmodel

import (
	"context"
	"errors"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/remoteconn"
	"crude/core/shellport"
	filepickerscreen "crude/tui/screens/filepicker"
	"crude/tui/ui"
	"crude/workspace/pathbrowse"
	"crude/workspace/projectstore"
)

// remoteFolderPicker is the folder picker on another computer, before a
// workspace opens there. Choosing a folder switches to that connection.
type remoteFolderPicker struct {
	id, name string
	folders  shellport.RemoteFolders
	picker   *filepickerscreen.Screen
	// opening is true while the picker opens, so replacing the window it
	// had does not end this navigation.
	opening bool
}

// openRemoteFolders connects to the folders of connection id, then shows
// the shared folder picker on that computer.
func (m *App) openRemoteFolders(id string) tea.Cmd {
	s := m.remotes
	if s == nil || s.manager == nil {
		return nil
	}
	name := "Local"
	if id != remoteconn.Local {
		c, ok := m.remoteConnection(id)
		if !ok || c.NeedsPairing() {
			return nil
		}
		name = c.Name
	}
	manager := s.manager
	return m.remoteJob("folders", id, func(ctx context.Context, r *remoteManagerResult) {
		r.name = name
		r.folders, r.err = manager.Folders(ctx, id)
		if r.err != nil {
			return
		}
		// Start in the home folder of that computer.
		listing, err := r.folders.Browse(ctx, coreprotocol.StartupBrowseRequest{Path: "."})
		if err != nil {
			r.err = err
			return
		}
		r.start = listing.Path
		if len(listing.Places) > 0 && listing.Places[0].Path != "" {
			r.start = listing.Places[0].Path
		}
	})
}

// openRemoteFolderPicker shows the folder picker on remote.folders.
func (m *App) openRemoteFolderPicker(remote *remoteFolderPicker, start string) {
	s := m.remotes
	if s == nil {
		_ = remote.folders.Close()
		return
	}
	m.releaseRemoteFolders()
	m.overlayHost.Close(ui.OverlayFilePicker)
	if m.FilePicker == nil {
		m.FilePicker = filepickerscreen.New(m.Theme)
	}
	remote.picker, remote.opening = m.FilePicker, true
	s.folders = remote
	m.openPickerFor(start, filepickerscreen.ModeFolder, nil)
	remote.opening = false
}

// releaseRemoteFolders ends the remote folder navigation. Closing the
// connection is network work, so it runs off Update.
func (m *App) releaseRemoteFolders() {
	s := m.remotes
	if s == nil || s.folders == nil || s.folders.opening {
		return
	}
	folders := s.folders.folders
	s.folders = nil
	m.runDetachedAsyncCmd(func() tea.Msg { _ = folders.Close(); return nil })
}

// remoteFoldersFor is the remote navigation of target, if the picker shows
// another computer.
func (m *App) remoteFoldersFor(target *filepickerscreen.Screen) *remoteFolderPicker {
	if s := m.remotes; s != nil && s.folders != nil && target != nil && s.folders.picker == target {
		return s.folders
	}
	return nil
}

// pickerFiles is the file source of a picker: the attached workspace, or
// another computer's folders.
func (m *App) pickerFiles(target *filepickerscreen.Screen) (shellport.ClientFiles, bool) {
	if remote := m.remoteFoldersFor(target); remote != nil {
		return remoteFolderFiles{remote.folders}, true
	}
	files, ok := m.ws.(shellport.ClientFiles)
	return files, ok
}

// remoteFolderFiles lets the folder picker browse a remote computer through
// its folder navigation. It reads no file contents.
type remoteFolderFiles struct{ folders shellport.RemoteFolders }

var errRemoteFolderOnly = errors.New("only folders can be browsed before a workspace opens")

func (f remoteFolderFiles) BrowseDirectory(context.Context, string) ([]coreprotocol.ClientDirectoryEntry, error) {
	return nil, errRemoteFolderOnly
}

func (f remoteFolderFiles) BrowseExternalDirectory(ctx context.Context, path string) (coreprotocol.ExternalDirectory, error) {
	r, err := f.folders.Browse(ctx, coreprotocol.StartupBrowseRequest{Path: path})
	return coreprotocol.ExternalDirectory{Entries: r.Entries, Places: r.Places, Drives: r.Drives}, err
}

func (f remoteFolderFiles) CatalogFiles(context.Context, bool) (pathbrowse.Catalog, error) {
	return pathbrowse.Catalog{}, errRemoteFolderOnly
}

func (f remoteFolderFiles) ReadClientFile(context.Context, string) ([]byte, error) {
	return nil, errRemoteFolderOnly
}

func (f remoteFolderFiles) ReadExternalClientFile(context.Context, string) ([]byte, error) {
	return nil, errRemoteFolderOnly
}

func (f remoteFolderFiles) ListSavedWorkspaces(context.Context) ([]projectstore.Info, error) {
	return nil, nil
}

func (f remoteFolderFiles) CanonicalClientPath(path string) string { return path }

// CatalogFolders searches folders on the remote computer.
func (f remoteFolderFiles) CatalogFolders(ctx context.Context, root string, includeHidden bool) (pathbrowse.Catalog, error) {
	return f.folders.Catalog(ctx, root, includeHidden)
}

// CreateWorkspaceFolder makes a new folder on the remote computer.
func (f remoteFolderFiles) CreateWorkspaceFolder(ctx context.Context, parent, name string) (string, error) {
	return f.folders.CreateWorkspaceFolder(ctx, parent, name)
}
