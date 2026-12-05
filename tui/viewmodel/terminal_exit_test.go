package viewmodel

import (
	"runtime"
	"testing"

	"crude/workspace/terminalruntime"

	"crude/tui/screens/shellterm"
)

func TestTerminalExitRemovesInstanceFromManagerAndDock(t *testing.T) {
	app := newFullTestApp(t)
	app.terminals.screens["dead"] = shellterm.New(app.Theme, "dead", "dead")
	app.terminals.dock.Mount("dead", app.terminals.screens["dead"])
	app.handleTerminalExited(terminalruntime.ExitedMsg{ID: "dead", ExitCode: 0})
	if app.terminals.dock.Contains("dead") || app.terminals.screens["dead"] != nil {
		t.Fatal("natural terminal exit left a stale dock instance")
	}
}

func TestTerminalLateReadCannotReopenClosedScreen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix PTY workload")
	}
	app := newFullTestApp(t)
	info, err := createAppTerminal(t, app, terminalruntime.CreateOptions{Command: "/bin/cat", Cols: 20, Rows: 4})
	if err != nil {
		t.Fatal(err)
	}
	app.dockTerminal(info.ID)
	msg := app.terminalCommand(shellterm.Command{ID: info.ID, Kind: shellterm.CommandReadRows, Start: -1})()
	app.closeTerminal(info.ID)
	_, next := app.Update(msg)
	runTerminalCommand(t, app, next)
	if app.terminals.screens[info.ID] != nil || app.terminals.dock.Contains(info.ID) || app.terminals.leases[info.ID].Generation != 0 {
		t.Fatal("late successful projection resurrected closed terminal")
	}
}
