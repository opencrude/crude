package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/editor"
	"crude/tui/ui"
)

func (m *App) applyTerminalWidthProfile(msg tea.TerminalWidthProfileMsg) {
	sizingChanged := m.terminals.textSizing != msg.TextSizing
	m.terminals.textSizing = msg.TextSizing
	if sizingChanged {
		m.syncLargeText()
		m.refreshPictures()
	}
	if m.ws.Logger() != nil {
		m.ws.Logger().Info("TERM", "width_calibrated",
			"measured", msg.Measured,
			"corrections", msg.Corrections,
			"ambiguous_width", msg.AmbiguousWidth,
			"legacy_graphemes", msg.LegacyGraphemeClusters,
			"cluster_sum", msg.ClusterSum,
			"text_sizing", msg.TextSizing,
			"changed", msg.Changed,
		)
	}
	if msg.Measured == 0 && !sizingChanged {
		return
	}

	// Width is a layout primitive. Every retained presentation cache must cross
	// this barrier together before the renderer's forced clean redraw.
	m.framePresented = false
	if m.rootHost != nil {
		m.rootHost.CancelPointerCapture()
		m.rootHost.MarkLayout()
	}
	m.subPaneProjections.InvalidateWidthProfile()
	m.sessions.projections.InvalidateWidthProfile()
	for _, state := range m.agents.prompts {
		if state.question != nil {
			state.question.InvalidateWidthProfile()
		}
	}
	m.comparison.widthGen++
	m.comparison.reflow = true

	seenEditors := make(map[*editor.Editor]struct{}, len(m.EditorState.Tabs)+1)
	if m.EditorState.Editor != nil {
		seenEditors[m.EditorState.Editor] = struct{}{}
		m.EditorState.Editor.InvalidateWidthProfile()
	}
	for _, view := range m.EditorState.Views {
		if view.Editor == nil {
			continue
		}
		if _, seen := seenEditors[view.Editor]; seen {
			continue
		}
		seenEditors[view.Editor] = struct{}{}
		view.Editor.InvalidateWidthProfile()
	}

	if m.windowManager != nil {
		for _, window := range m.windowManager.Windows() {
			if window == nil {
				continue
			}
			if content, ok := window.Content.(interface{ Host() *ui.Host }); ok {
				if host := content.Host(); host != nil {
					host.CancelPointerCapture()
					host.MarkLayout()
				}
			}
			window.MarkContentDirty()
		}
	}
}
