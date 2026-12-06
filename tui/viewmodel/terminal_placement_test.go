package viewmodel

import (
	"testing"

	"crude/workspace/terminalruntime"

	"crude/tui/ui"
	"crude/types/setting"
)

func TestNewTerminalOpensWhereSettingsPlaceIt(t *testing.T) {
	app, ws := newRealShellApp(t)
	defaults := ws.AppDefaults()
	defaults.Terminal.Placement = setting.TerminalPlacementFloating
	ws.SetAppDefaults(defaults)
	created, ok := app.openNewTerminal()().(terminalCreatedMsg)
	if !ok || created.err != nil {
		t.Fatalf("terminal creation: %+v", created)
	}
	t.Cleanup(func() { app.closeTerminal(created.info.ID) })
	_, next := app.Update(created)
	runTerminalCommand(t, app, next)
	if !app.overlayHost.IsOpen(ui.TerminalOverlayID(created.info.ID)) {
		t.Fatal("Floating placement did not open the new terminal in a window")
	}
	if app.terminals.dock.ActiveID() == created.info.ID {
		t.Fatal("a floating terminal was also mounted in the dock")
	}
	if app.terminals.placement(created.info.ID) != terminalruntime.Floating {
		t.Fatalf("placement = %v; want floating", app.terminals.placement(created.info.ID))
	}
}
