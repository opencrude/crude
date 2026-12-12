package viewmodel

import (
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/filetree"
	"crude/types/insight"
)

type diagnosticTreeProjection struct {
	id        string
	state     insight.State
	freshness insight.Freshness
	visible   bool
	counts    filetree.DiagCounts
}

// projectTreeDiagnostic publishes one count projection to the footer and tree.
// A local edit invalidates it on the edit frame, before the core replies.
func (m *App) projectTreeDiagnostic(path string, facts insight.Diagnostics) {
	facts.Freshness = m.problemFreshness(path, facts)
	projection := diagnosticTreeProjection{id: facts.ID, state: facts.State, freshness: facts.Freshness, counts: countedDiagnostics(facts),
		visible: m.ws.LSPMgr() == nil || m.ws.LSPMgr().ShowDiagnosticsInTree()}
	if m.lsp.treeProjection == nil {
		m.lsp.treeProjection = make(map[string]diagnosticTreeProjection)
	}
	previous, exists := m.lsp.treeProjection[path]
	if exists && previous == projection || !exists && facts.ID == "" {
		return
	}
	if facts.ID == "" {
		delete(m.lsp.treeProjection, path)
	} else {
		m.lsp.treeProjection[path] = projection
	}
	if !exists || previous.freshness != projection.freshness || previous.counts != projection.counts {
		// A document acknowledgement can make an already received batch
		// current, without another diagnostics message. All three views
		// must change together on that frame.
		m.problems.changed(path)
	}
	m.problems.errors += projection.counts.Errors - previous.counts.Errors
	m.problems.warnings += projection.counts.Warnings - previous.counts.Warnings
	m.problems.info += projection.counts.Hints - previous.counts.Hints
	if m.Tree == nil || m.Tree.Model == nil {
		return
	}
	var counts filetree.DiagCounts
	if projection.visible {
		counts = projection.counts
	}
	m.Tree.Model.SetDiagnostics(path, counts.Errors, counts.Warnings, counts.Hints)
	if m.tree.screen != nil {
		m.tree.screen.RefreshStatus()
	}
}

// countedDiagnostics counts the problems a result still claims: none for an
// out-of-date or setup result. Problems lists those rows apart, the tree and
// footer leave them out. Navigation has stricter source requirements.
func countedDiagnostics(facts insight.Diagnostics) (c filetree.DiagCounts) {
	if !facts.Counted() {
		return
	}
	for _, d := range facts.Diagnostics {
		switch d.Severity {
		case insight.DiagError:
			c.Errors++
		case insight.DiagWarning:
			c.Warnings++
		default:
			c.Hints++
		}
	}
	return
}

func (m *App) canNavigateDiagnostic(path string, facts insight.Diagnostics) bool {
	if facts.Freshness.Superseded() || facts.Freshness == insight.FreshUnverified {
		return false
	}
	// A project check reports a file from disk. Opening the file reads the
	// same disk text, so the location applies unless an editor holds unsaved
	// changes for it.
	if facts.FromProjectCheck() && facts.Boundary.Source.Path == path {
		tab := m.EditorState.Tabs[path]
		return tab == nil || tab.Editor == nil || !tab.Editor.Modified()
	}
	if !facts.HasExactSource() || facts.Boundary.Source.Path != path {
		return false
	}
	if tab := m.EditorState.Tabs[path]; tab != nil && tab.Editor != nil {
		return tab.Editor.MatchesDiagnosticSource(facts)
	}
	// A connected open validates the captured batch against the actual mounted
	// canonical source before positioning. A disk-only buffer cannot prove it.
	_, live := m.ws.(shellport.LiveDocuments)
	return live
}

func (m *App) diagnosticForNavigation(path string, d insight.LSPDiagnostic) (insight.Diagnostics, bool) {
	if m.ws.LSPMgr() == nil {
		return insight.Diagnostics{}, false
	}
	facts, ok := m.ws.LSPMgr().FileDiagnostics(path)
	if !ok {
		return facts, false
	}
	if slices.Contains(facts.Diagnostics, d) {
		return facts, true
	}
	return facts, false
}

// Captures provenance along with wire coordinates. Source can overtake the
// asynchronous open; neither a matching path nor equal bytes revives this batch.
func (m *App) queueLiveDiagnosticNavigation(path string, d insight.LSPDiagnostic, facts insight.Diagnostics) bool {
	if _, ok := m.ws.(shellport.LiveDocuments); !ok {
		return false
	}
	cmd := m.openPaneFiles([]string{path}, m.Win.ActiveGroup())
	if cmd != nil {
		facts = insight.CloneDiagnostics(facts)
		m.editor.commands = append(m.editor.commands, func() tea.Msg {
			msg := cmd().(paneFilesOpenedMsg)
			msg.position, msg.diagnosticFacts = &d, &facts
			return msg
		})
	}
	return true
}
