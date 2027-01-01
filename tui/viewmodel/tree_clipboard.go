package viewmodel

import (
	"runtime"
	"slices"

	tea "charm.land/bubbletea/v2"
	"crude/tui/rendering"
)

func (c *treeClipboard) names() []string {
	if len(c.paths) != 0 {
		return c.paths
	}
	return []string{c.path}
}

// A desktop clipboard belongs to the shell, not the core. Never offer paths
// from a different host to the operating system or read an SSH host's files.
func (m *App) desktopFileClipboard() bool {
	if m.viewer.hosted != nil || m.viewer.ssh || rendering.RemoteTerminalSession() {
		return false
	}
	state := asyncIOStateFor(m)
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.clipboardBackend.readFiles != nil && state.clipboardBackend.writeFiles != nil
}

func (m *App) publishTreeFiles() tea.Cmd {
	clip := m.tree.clip
	if !m.localFileHost() || !m.desktopFileClipboard() || clip.cut && runtime.GOOS != "windows" {
		clip.localOnly = true
		return nil
	}
	return m.clipboardAsyncCommand(m.prepareClipboardAsyncRequest(clipboardAsyncRequestMsg{operation: clipboardAsyncWriteFiles, files: clip}))
}

func (m *App) pasteTreeEntry(dir string) tea.Cmd {
	if !m.desktopFileClipboard() || m.treeClipboardReady() && m.tree.clip.localOnly {
		return m.pasteLocalTreeEntry(dir)
	}
	return m.clipboardAsyncCommand(m.prepareClipboardAsyncRequest(clipboardAsyncRequestMsg{operation: clipboardAsyncPasteFiles, files: m.tree.clip, destination: dir}))
}

func (m *App) deliverTreeClipboard(result clipboardAsyncResultMsg) tea.Cmd {
	request := result.request
	clip := request.files
	if clip != m.tree.clip || m.viewer.hosted != nil || m.viewer.ssh {
		return nil
	}
	if request.operation == clipboardAsyncWriteFiles {
		if clip != nil && clip.owner == m.ws {
			clip.sequence = result.fileSequence
			clip.localOnly = result.operationErr != nil
			if clip.localOnly {
				m.Feedback.NotifyInfo("Copied in Crude only. Paste in Files.")
			}
		}
		return nil
	}
	if m.treeClipboardReady() && clip.localOnly {
		return m.pasteLocalTreeEntry(request.destination)
	}
	if result.operationErr != nil {
		m.Feedback.NotifyFailure("Could not read the file clipboard", result.operationErr)
		return nil
	}
	if len(result.paths) == 0 {
		m.tree.clip = nil
		m.Feedback.NotifyInfo("Copy a file or folder first.")
		return nil
	}
	if m.treeClipboardReady() && slices.Equal(clip.names(), result.paths) && (clip.sequence != 0 && clip.sequence == result.fileSequence || !clip.cut && clip.sequence == 0) {
		return m.pasteLocalTreeEntry(request.destination)
	}
	// An external list never authorizes a move. Review the same immutable
	// destination and use the same local copy / remote upload as a file drop.
	m.tree.clip = nil
	if len(result.paths) > maxDropFiles {
		m.Feedback.NotifyError("Copy up to 128 files at a time.")
		return nil
	}
	for _, name := range result.paths {
		if !validDropPath(name, runtime.GOOS == "windows") {
			m.Feedback.NotifyError("Choose files on this computer.")
			return nil
		}
	}
	if m.viewer.drop != nil || m.Win == nil || m.focusedPopup() != nil {
		m.Feedback.NotifyInfo("Close the open dialog and paste again.")
		return nil
	}
	d := m.newDesktopDrop()
	d.target, d.store = composerTarget{}, nil
	d.paths, d.directory, d.preferred = result.paths, request.destination, dropCopy
	if !d.canImport(m) {
		m.Feedback.NotifyError("Open a workspace folder to paste files.")
		return nil
	}
	m.viewer.drop = d
	m.reviewDesktopDrop(d)
	return nil
}
