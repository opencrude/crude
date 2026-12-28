package viewmodel

import (
	tea "charm.land/bubbletea/v2"
	"crude/tui/screens/diffview"
	"crude/tui/screens/gitdiff"
	"crude/tui/ui"
)

type comparisonGeometryMsg struct {
	workspace, generation uint64
	results               []diffview.SourceGeometryReadyMsg
}

// Calibration changes only prepared geometry. Never redo Git I/O, diffing or
// source-size work on Update, and never publish another workspace's result.
func (m *App) drainComparisonGeometry() tea.Cmd {
	if !m.comparison.reflow || m.asyncIOStopped.Load() {
		return nil
	}
	m.comparison.reflow = false
	if m.comparison.reflowCancel != nil {
		m.comparison.reflowCancel()
	}
	ctx, cancel := m.git.sourceControlContext()
	m.comparison.reflowCancel = cancel
	m.comparison.geometryGen++
	msg := comparisonGeometryMsg{workspace: m.workspaces.switchGen.Load(), generation: m.comparison.geometryGen}
	var commands []tea.Cmd
	for _, doc := range m.diffDocuments() {
		doc.BeginGeometryReflow()
	}
	for _, view := range m.comparison.localDiffs {
		view.screen.ComparisonReader().BeginGeometryReflow()
	}
	for source := range m.comparisonGeometrySources() {
		if cmd := source.ReflowCommand(ctx); cmd != nil {
			commands = append(commands, cmd)
		}
	}
	return m.comparison.command(cancel, func() tea.Msg {
		defer cancel()
		for _, cmd := range commands {
			msg.results = append(msg.results, cmd().(diffview.SourceGeometryReadyMsg))
		}
		return msg
	})
}

func (m *App) applyComparisonGeometry(msg comparisonGeometryMsg) {
	if m.asyncIOStopped.Load() || msg.workspace != m.workspaces.switchGen.Load() || msg.generation != m.comparison.geometryGen {
		return
	}
	m.comparison.geometryGen++
	m.comparison.reflowCancel = nil
	// A closed/replaced reader must not publish into an orphaned source. Shared
	// sources still retained by another review remain eligible.
	active := m.comparisonGeometrySources()
	for _, result := range msg.results {
		if !active[result.Source()] {
			continue
		}
		if _, err := result.Apply(); err != nil && m.Feedback != nil {
			m.Feedback.NotifyFailure("Could not show the comparison", err)
		}
	}
	for _, doc := range m.diffDocuments() {
		doc.InvalidateWidthProfile()
	}
	for _, view := range m.comparison.localDiffs {
		view.screen.InvalidateWidthProfile()
	}
	if m.rootHost != nil {
		m.rootHost.MarkLayout()
	}
	m.forceFrame()
}

// diffDocuments lists every retained diff, shown or not: Git, the reviews,
// Local History and the windows that ask about a change.
func (m *App) diffDocuments() []*gitdiff.Document {
	var documents []*gitdiff.Document
	if m.git.panel != nil {
		documents = append(documents, m.git.panel.ComparisonDocuments()...)
	}
	for _, view := range m.git.reviews {
		documents = append(documents, view.screen.Document())
	}
	if m.history.panel != nil {
		documents = append(documents, m.history.panel.PreviewDocument())
	}
	return append(documents, m.windowDiffDocuments()...)
}

// windowDiffDocuments lists the diffs in open windows.
func (m *App) windowDiffDocuments() []*gitdiff.Document {
	if m.windowManager == nil {
		return nil
	}
	var documents []*gitdiff.Document
	for _, fw := range m.windowManager.Windows() {
		if frame, ok := fw.Content.(*ui.WindowFrameWidget); ok {
			if body, ok := frame.Body().(interface {
				ComparisonDocuments() []*gitdiff.Document
			}); ok {
				documents = append(documents, body.ComparisonDocuments()...)
			}
		}
	}
	return documents
}

func (c *comparisonFeature) cancelGeometry() {
	if c.reflowCancel != nil {
		c.reflowCancel()
		c.reflowCancel = nil
	}
	c.geometryGen++
	c.reflow = false
}

func (m *App) comparisonGeometrySources() map[diffview.SourceLines]bool {
	retained := make(map[diffview.SourceLines]bool)
	add := func(current []diffview.SourceLines) {
		for _, source := range current {
			retained[source] = true
		}
	}
	if m.git.panel != nil {
		for _, file := range m.git.panel.PreparedList() {
			add(file.SourceGeometry())
		}
	}
	for _, doc := range m.diffDocuments() {
		add(doc.SourceGeometry())
	}
	for _, view := range m.comparison.localDiffs {
		add(view.screen.ComparisonReader().SourceGeometry())
	}
	return retained
}

func (m *App) cancelOrphanedComparisonGeometry(sources []diffview.SourceLines) {
	retained := m.comparisonGeometrySources()
	for _, source := range sources {
		if !retained[source] {
			source.CancelReflow()
		}
	}
}
