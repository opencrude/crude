package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
)

const (
	problemFixAction  = "problem.fix"
	problemCopyAction = "problem.copy"
)

// problemActions are the buttons below a problem that a person opened. The
// pointer and the keyboard use the same ones: Tab reaches them.
func (m *App) problemActions(reader *richReader) *ui.ActionBar {
	var buttons []ui.ActionBarButton
	if _, ok := m.ws.(shellport.CodeActions); ok && m.manualLSPAvailable() {
		buttons = append(buttons, ui.ActionBarButton{Label: "Show fixes", Action: problemFixAction, Enabled: true, Variant: ui.VariantPrimary})
	}
	buttons = append(buttons, ui.ActionBarButton{Label: "Copy", Action: problemCopyAction, Enabled: true, Variant: ui.VariantSecondary})
	bar := ui.NewActionBar(ui.NewID(reader.ID(), "actions"), m.rootHost.Tokens(), buttons...)
	bar.SetSurfaceBackground(ui.ColorPopupBg)
	reader.actionRows = ui.FrameActionRows
	return bar
}

// runProblemAction runs a button of the problem that is open. ok is false for
// any other action.
func (m *App) runProblemAction(id string) (cmd tea.Cmd, ok bool) {
	var reader *richReader
	switch detail, card := m.problems.detail, m.lsp.hoverCard; {
	case detail != nil:
		reader = detail.reader
	case card != nil:
		reader = card.reader
	}
	switch id {
	case problemFixAction:
		m.closeDiagnosticDetail()
		m.closeSymbolHoverCard()
		return m.requestCodeActionsCmd(), true
	case problemCopyAction:
		if reader == nil {
			return nil, true
		}
		return m.clipboardCopyCommand(reader.Text()), true
	}
	return nil, false
}
