package viewmodel

import (
	"runtime"
	"strings"
	"testing"

	"crude/tui/screens/shellterm"
	"crude/types/control"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/terminalruntime"
)

// The reported defect: after exit, the dead terminal stayed on the screen of
// every window until someone found the close button.
func TestTypedExitClosesTheTerminalInEveryWindow(t *testing.T) {
	shell := setting.Terminal{Shell: setting.TerminalShellCustom, Command: "/bin/sh", Args: []string{"-i"}, LoginShell: "off"}
	if runtime.GOOS == "windows" {
		shell.Command, shell.Args = "cmd.exe", []string{"/d", "/q", "/k", "prompt $G"}
	}
	rt := remoteJourneyRuntime(t, "", func(ws *workspace.Workspace) {
		defaults := ws.AppDefaults()
		defaults.Terminal = shell
		ws.SetAppDefaults(defaults)
	})
	root := t.TempDir()
	first := newRemoteJourneyShell(t, rt, root)
	second := newRemoteJourneyShell(t, rt, root)
	shells := []remoteJourneyShell{first, second}
	opened := requestShellForTest(t, rt, shells, first, "terminal.open", struct{}{}, nil)
	if opened.State != control.Applied || len(opened.ResourceIDs) != 1 {
		t.Fatalf("open receipt: %+v", opened)
	}
	id := opened.ResourceIDs[0]
	remoteJourneyUntil(t, shells, func() bool {
		_, peer := second.app.termMgr().Get(id)
		return peer && first.app.terminals.leases[id].Generation != 0
	})
	second.app.focusTerminal(id)
	remoteJourneyUntil(t, shells, func() bool { return second.app.terminals.dock.Contains(id) })
	remoteJourneyUntil(t, shells, func() bool { return strings.TrimSpace(paintedText(first.app)) != "" && first.app.terminalOwnsKeys() })
	typeTerminalText(t, first, "exit\r")
	remoteJourneyUntil(t, shells, func() bool {
		for _, shell := range shells {
			if _, kept := shell.app.termMgr().Get(id); kept || shell.app.terminals.screens[id] != nil || shell.app.terminals.dock.Contains(id) {
				return false
			}
		}
		return true
	})
	if first.app.terminalOwnsKeys() {
		t.Fatal("keys still go to the closed terminal")
	}
}

func TestRemovedTerminalUnmountsFromDock(t *testing.T) {
	app := newFullTestApp(t)
	app.terminals.screens["dead"] = shellterm.New(app.Theme, "dead", "dead")
	app.terminals.dock.Mount("dead", app.terminals.screens["dead"])
	app.handleTerminalExited(terminalruntime.ExitedMsg{ID: "dead", ExitCode: 0})
	if app.terminals.dock.Contains("dead") || app.terminals.screens["dead"] != nil {
		t.Fatal("core removal left a stale dock instance")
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
