package viewmodel

import (
	"context"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/editor"
	"crude/types/insight"
	"crude/workspace"
)

// startRename arms rename mode in the LSP popup state.
func (m *App) startRename() {
	_, _ = m.startRenameCmd(), 0
}

func renameReviewRequest(msg lspRenameResultMsg) reviewedEditDialogRequest {
	return reviewedEditDialogRequest{
		owner: msg.owner, revision: msg.revision, generation: msg.generation,
		filePath: msg.filePath, preview: msg.preview, port: msg.port,
		title: "Review rename", intro: fmt.Sprintf("Rename to %q in %d files.", msg.newName, len(msg.preview.Files)),
		applyLabel: "Apply rename", committedLabel: "Renamed",
	}
}

func (m *App) showRenameReview(msg lspRenameResultMsg) {
	m.showReviewedEditDialog(renameReviewRequest(msg))
}

// handleLSPDiagnosticsUpdate processes a diagnostics update that arrived
// through the event bus from the LSP server's reader goroutine. Runs on the
// main Bubble Tea goroutine, so it can safely update the tree model and editor.
func (m *App) handleLSPDiagnosticsUpdate(msg workspace.LSPDiagnosticsMsg) {
	if !m.acceptsLSPGeneration(msg.Generation) {
		return
	}
	// Event delivery and the independent snapshot drain can overtake each other.
	// Re-read this path from the fact authority, never revive an older queued
	// publication merely because its path still names an open editor.
	if service := m.ws.LSPMgr(); service != nil {
		msg.Facts, _ = service.FileDiagnostics(msg.FilePath)
	}
	m.applyLSPDiagnostics(msg.FilePath, msg.Facts)
}

// applyLSPDiagnostics consumes one authority-validated changed projection.
func (m *App) applyLSPDiagnostics(path string, facts insight.Diagnostics) {
	if m.lsp.facts == nil {
		m.lsp.facts = make(map[string]insight.Diagnostics)
	}
	if facts.ID == "" {
		delete(m.lsp.facts, path)
	} else {
		m.lsp.facts[path] = insight.CloneDiagnostics(facts)
	}
	if !m.lsp.retiredBatch(path, facts.ID) {
		delete(m.lsp.retired, path)
	}
	m.problems.changed(path)
	m.projectTreeDiagnostic(path, facts)
	install := func(ed *editor.Editor) {
		ed.SetDiagnosticsVisible(m.ws.LSPMgr() == nil || m.ws.LSPMgr().ShowDiagnosticsInEditor())
		ed.SetDiagnostics(facts)
	}
	if tab := m.EditorState.Tabs[path]; tab != nil && tab.Editor != nil {
		install(tab.Editor)
	} else if ed := m.EditorState.Editor; ed != nil && path == ed.FilePath() && ed.IsOpen() {
		install(ed)
	}

	if m.EditorState.Editor != nil && path == m.EditorState.Editor.FilePath() {
		m.clearDiagHoverPopup()
	}
}

// Each shell reads its own cursor of the workspace's diagnostic log; reading
// never drains it for another shell.
func (m *App) wireLSPDiagnostics() {
	m.lsp.cursor = insight.DiagnosticCursor{}
	m.lsp.facts = nil
	m.lsp.retired = nil
	m.problems.errors, m.problems.warnings, m.problems.info = 0, 0, 0
	m.problems.reset()
	m.lsp.treeProjection = nil
}

// drainLSPDiagnostics applies the files whose results changed after this
// shell's cursor. An unchanged log costs one cursor comparison; a change
// costs only the changed files, and Problems updates them on this frame.
func (m *App) drainLSPDiagnostics() {
	if m.ws.LSPMgr() == nil {
		return
	}
	changes := m.ws.LSPMgr().DiagnosticChanges(m.lsp.cursor)
	if changes.Reset {
		for path := range m.lsp.facts {
			if _, kept := changes.Changed[path]; !kept {
				m.applyLSPDiagnostics(path, insight.Diagnostics{})
			}
		}
	}
	for path, facts := range changes.Changed {
		m.applyLSPDiagnostics(path, facts)
	}
	for _, path := range changes.Removed {
		m.applyLSPDiagnostics(path, insight.Diagnostics{})
	}
	m.lsp.cursor = changes.Cursor
	showTree := m.ws.LSPMgr().ShowDiagnosticsInTree()
	if showTree != m.lsp.treeVisible {
		m.lsp.treeVisible = showTree
		for path, facts := range m.lsp.facts {
			m.projectTreeDiagnostic(path, facts)
		}
	}
	// Independent source publications can catch up without another LSP batch.
	for _, tab := range m.EditorState.Tabs {
		if tab != nil && tab.Editor != nil {
			tab.Editor.SetDiagnosticsVisible(m.ws.LSPMgr().ShowDiagnosticsInEditor())
			for _, view := range tab.Editor.LinkedViews() {
				view.RefreshDiagnostics()
			}
			m.projectTreeDiagnostic(tab.Editor.FilePath(), m.lsp.facts[tab.Editor.FilePath()])
		}
	}
	m.syncProblemsPanel()
}

func (m *App) syncFileTreeDiagnosticsFromLSP() {
	if m == nil || m.ws.LSPMgr() == nil || m.Tree == nil || m.Tree.Model == nil {
		return
	}
	// A replacement tree starts from a complete snapshot, including clears.
	for path := range m.lsp.facts {
		m.applyLSPDiagnostics(path, insight.Diagnostics{})
	}
	m.wireLSPDiagnostics()
	m.Tree.Model.ClearDiagnostics()
	m.drainLSPDiagnostics()
}

// handleFileWatcherEvent processes a file system change that arrived through
// the event bus from the file watcher goroutine. Forwards the change to the
// LSP server for re-analysis.
func (m *App) handleFileWatcherEvent(msg workspace.FileWatcherMsg) tea.Cmd {
	if m.ws.LSPMgr() == nil {
		return nil
	}
	lspMgr := m.ws.LSPMgr()
	if tab := m.EditorState.Tabs[msg.FilePath]; tab != nil && tab.Editor != nil {
		// Inactive unsaved buffers remain editor-owned, not watcher-owned overlays.
		tab.Editor.SignalDiskChanged()
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		lspMgr.NotifyWatchedFilesChanged(ctx, msg.FilePath, msg.ChangeType)
		return nil
	}
}

// startLSPForWorkspace explicitly resumes intelligence for open editor buffers.
func (m *App) startLSPForWorkspace() {
	wsDir := "."
	if m.ws.RootPath() != "" {
		wsDir = m.ws.RootPath()
	}
	if m.ws.Logger() != nil {
		m.ws.Logger().Debug("LSP", "starting_for_workspace", "dir", wsDir)
	}
	if m.ws.LSPMgr() != nil {
		m.ws.LSPMgr().StartForWorkspace(wsDir)
		m.syncFileTreeDiagnosticsFromLSP()
	}
}

// refreshLSP restarts every language server. It is the one owner of
// "Restart language servers"; Problems Refresh rechecks without a restart.
func (m *App) refreshLSP() {
	m.closeSignatureHelp()
	if m.lsp.requestCancel != nil {
		m.lsp.requestCancel()
		m.lsp.requestCancel = nil
		m.lsp.requestCtx = nil
	}
	if m.ws.LSPMgr() == nil {
		return
	}
	wsDir := "."
	if m.ws.RootPath() != "" {
		wsDir = m.ws.RootPath()
	}
	m.ws.LSPMgr().RestartAll(wsDir)
	m.drainLSPDiagnostics()
	m.syncFileTreeDiagnosticsFromLSP()
}

// StopLSP shuts down all LSP server connections.
func (m *App) StopLSP() {
	m.closeSignatureHelp()
	if m.lsp.requestCancel != nil {
		m.lsp.requestCancel()
		m.lsp.requestCancel = nil
		m.lsp.requestCtx = nil
	}
	if m.ws.LSPMgr() != nil {
		m.ws.LSPMgr().Stop()
		m.drainLSPDiagnostics()
	}
}
