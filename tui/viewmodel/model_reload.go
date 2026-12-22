package viewmodel

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/scene3d"
	"crude/tui/screens/sceneview"
	"crude/tui/window"
	"crude/types/usertext"
)

// An open model tab follows its files on disk. The project watcher reports
// changes in two ways: workspace.FileWatcherMsg from the local file tree
// watcher, and shellport.ClientFilesChangedMsg from the core's watcher. A
// change to the model file or to a buffer file that the model uses waits
// modelReloadDelay, so that one save that writes several times reads once,
// then reads and parses the model again off Update. The new scene replaces
// the old one in the same view, which keeps its camera. A failed reload keeps
// the last scene and shows a notice. Files outside the project folder are
// not watched, so a change to them shows only when the tab opens again.

// modelReloadDelay is how long a model tab waits after the last reported
// change before it reads the file again.
const modelReloadDelay = 250 * time.Millisecond

// modelReloadDueMsg starts the read of a reload when no newer change came.
type modelReloadDueMsg struct {
	tab        window.TabID
	screen     *sceneview.Screen
	seq        uint64
	generation uint64
}

// modelReloadedMsg carries the scene of a finished reload back to Update.
type modelReloadedMsg struct {
	tab        window.TabID
	screen     *sceneview.Screen
	seq        uint64
	generation uint64
	scene      *scene3d.Scene
	resources  []string
	err        error
}

// reloadLocalModelFiles reloads the model tabs that show or use path, after
// the local file tree watcher reported a change.
func (m *App) reloadLocalModelFiles(path string) tea.Cmd {
	path = filepath.Clean(path)
	return m.reloadModelTabs(func(file string) bool { return filepath.Clean(file) == path })
}

// reloadCoreModelFiles reloads the model tabs that show or use a changed
// path, after the core's watcher reported changes. A resync, which means the
// watcher may have lost events, reloads every model tab.
func (m *App) reloadCoreModelFiles(changes []coreprotocol.FileChange) tea.Cmd {
	// A Windows watcher can send native separators while picture imports
	// use the core's canonical paths. The shell may run on another OS.
	files, _ := m.ws.(shellport.ClientFiles)
	key := func(file string) string {
		if files != nil && file != "" {
			return files.CanonicalClientPath(file)
		}
		return file
	}
	paths := make(map[string]bool, len(changes))
	for _, change := range changes {
		if change.Resync {
			return m.reloadModelTabs(func(string) bool { return true })
		}
		if change.Path != "" && !change.Git {
			paths[key(change.Path)] = true
		}
	}
	if len(paths) == 0 {
		return nil
	}
	return m.reloadModelTabs(func(file string) bool { return paths[key(file)] })
}

// reloadModelTabs schedules a reload of each model tab whose file, or one of
// whose resource files, changed reports. A newer change restarts the wait.
func (m *App) reloadModelTabs(changed func(string) bool) tea.Cmd {
	m.refreshPictureFiles(changed)
	if m.panes.layout == nil || m.Win == nil {
		return nil
	}
	generation := m.workspaces.switchGen.Load()
	var cmds []tea.Cmd
	for id, view := range m.panes.layout.views {
		tab := m.Win.TabByID(id)
		if view.large != nil && isLargeTab(tab) && changed(tab.Resource.ID) {
			view.large.Refresh()
			continue
		}
		if view.pdf != nil && isPDFTab(tab) && changed(tab.Resource.ID) {
			view.modelReload++
			cmds = append(cmds, schedulePDFReload(pdfReloadDueMsg{tab: id, screen: view.pdf, seq: view.modelReload,
				generation: generation}))
			continue
		}
		if view.scene == nil || !isModelTab(tab) {
			continue
		}
		if !changed(tab.Resource.ID) && !slices.ContainsFunc(view.modelResources, changed) {
			continue
		}
		view.modelReload++
		due := modelReloadDueMsg{tab: id, screen: view.scene, seq: view.modelReload, generation: generation}
		cmds = append(cmds, tea.Tick(modelReloadDelay, func(time.Time) tea.Msg { return due }))
	}
	return tea.Batch(cmds...)
}

// currentModelReload returns the view of a reload message when the message
// is still the newest reload of the same open view in this workspace.
func (m *App) currentModelReload(tab window.TabID, screen *sceneview.Screen, seq, generation uint64) (*mainPaneView, *window.Tab) {
	if m.panes.layout == nil || m.Win == nil || generation != m.workspaces.switchGen.Load() {
		return nil, nil
	}
	view := m.panes.layout.views[tab]
	current := m.Win.TabByID(tab)
	if view == nil || view.scene != screen || view.modelReload != seq || !isModelTab(current) {
		return nil, nil
	}
	return view, current
}

// startModelReload reads the model again with the same file authority as an
// open, on a client I/O worker.
func (m *App) startModelReload(msg modelReloadDueMsg) tea.Cmd {
	_, tab := m.currentModelReload(msg.tab, msg.screen, msg.seq, msg.generation)
	if tab == nil {
		return nil
	}
	path := tab.Resource.ID
	files, remote := m.ws.(shellport.ClientFiles)
	readFiles, external := paneReadAuthority(files, remote, m.ws.RootPath(), path)
	lane := m.images.residency.workLane()
	return m.clientIOCommand(context.Background(), func(owner context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(owner, 2*time.Minute)
		defer cancel()
		result := modelReloadedMsg{tab: msg.tab, screen: msg.screen, seq: msg.seq, generation: msg.generation}
		result.scene, result.resources, result.err = preparePaneModel(ctx, readFiles, path, external, lane)
		return result
	})
}

// applyModelReloaded shows the reloaded scene in its view, which keeps its
// camera. A stale result is dropped; a failure keeps the last scene.
func (m *App) applyModelReloaded(msg modelReloadedMsg) {
	view, _ := m.currentModelReload(msg.tab, msg.screen, msg.seq, msg.generation)
	if view == nil {
		return
	}
	if msg.err != nil {
		if !errors.Is(msg.err, context.Canceled) {
			m.Feedback.NotifyErrorDetail(usertext.Join(modelFailure("Could not reload the 3D model", msg.err),
				"The tab shows the last version that opened"), msg.err.Error())
		}
		return
	}
	view.modelResources = msg.resources
	view.scene.ReplaceScene(msg.scene)
	m.markScenePaint(view.scene.ID())
	m.forceFrame()
}
