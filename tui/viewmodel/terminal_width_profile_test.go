package viewmodel

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestTerminalWidthProfileInvalidatesOpenFloatingWindow(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).RootPath = t.TempDir()
	app.openWorkspaceSettings()
	window := floatSettingsForTest(app)
	if window == nil {
		t.Fatal("settings window not open")
	}
	window.Render(app.renderCtx)
	if window.IsContentDirty() {
		t.Fatal("settings window should be clean after initial render")
	}

	app.applyTerminalWidthProfile(tea.TerminalWidthProfileMsg{Measured: 12, Corrections: 2})
	if !window.IsContentDirty() {
		t.Fatal("width calibration did not invalidate retained settings content")
	}
}

func TestTerminalWidthProfileWithoutMeasurementsDoesNotInvalidateWindow(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).RootPath = t.TempDir()
	app.openWorkspaceSettings()
	window := floatSettingsForTest(app)
	if window == nil {
		t.Fatal("settings window not open")
	}
	window.Render(app.renderCtx)

	app.applyTerminalWidthProfile(tea.TerminalWidthProfileMsg{})
	if window.IsContentDirty() {
		t.Fatal("empty calibration unexpectedly invalidated retained content")
	}
	app.terminals.textSizing = true
	app.applyTerminalWidthProfile(tea.TerminalWidthProfileMsg{})
	if app.terminals.textSizing || !window.IsContentDirty() {
		t.Fatal("lost sizing support left a two-row layout on screen")
	}
}
