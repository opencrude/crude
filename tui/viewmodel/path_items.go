package viewmodel

import (
	"path"
	"path/filepath"
	"strings"

	"crude/tui/ui"
)

// openInTerminalItem opens a terminal in a folder, or in the folder of a file.
func (m *App) openInTerminalItem(target string, folder bool) ui.ContextMenuItem {
	if !folder {
		target = pathFolder(target)
	}
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	return ui.ContextMenuItem{Label: "Open in terminal", Mark: m.menuMark(ui.TerminalIcon), Action: func() {
		if m.ws == owner && generation == m.workspaces.switchGen.Load() {
			m.runDetachedAsyncCmd(m.openTerminalAt(target, "", nil))
		}
	}}
}

// desktopRevealItem shows a file or folder in the file manager.
func (m *App) desktopRevealItem(target string, folder bool) ui.ContextMenuItem {
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	return ui.ContextMenuItem{Label: desktopRevealLabel(), Mark: m.menuMark(ui.FolderIcon), Action: func() {
		if m.ws == owner && generation == m.workspaces.switchGen.Load() {
			m.runDetachedAsyncCmd(m.revealTreePath(target, folder))
		}
	}}
}

// pathFolder is the folder of a file on the core's computer. That computer
// can have other separators than this one.
func pathFolder(file string) string {
	if strings.HasPrefix(file, "/") {
		return path.Dir(file)
	}
	return filepath.Dir(file)
}
