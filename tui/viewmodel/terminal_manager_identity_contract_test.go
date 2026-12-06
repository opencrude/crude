package viewmodel

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"crude/workspace/terminalruntime"

	"crude/internal/terminalvt"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

func TestStaleTerminalMessagesCannotTargetReplacementManagerSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("in-app PTYs are unix-only")
	}
	app := newTestApp(t)
	oldInfo, err := createAppTerminal(t, app, terminalruntime.CreateOptions{
		Command: "/bin/cat",
		CWD:     t.TempDir(),
		Cols:    20,
		Rows:    8,
		Title:   "old",
	})
	if err != nil {
		t.Fatalf("create old terminal: %v", err)
	}
	oldService := wsOf(app).Terminals
	oldService.CloseAll()
	app.discardTerminalUI()
	app.workspaces.switchGen.Add(1)

	newMgr := terminalruntime.NewManager(t.TempDir())
	wsOf(app).TermMgr = newMgr
	wsOf(app).Terminals = nil
	newInfo, err := createAppTerminal(t, app, terminalruntime.CreateOptions{
		Command: "/bin/cat",
		CWD:     t.TempDir(),
		Cols:    20,
		Rows:    8,
		Title:   "new",
	})
	if err != nil {
		t.Fatalf("create replacement terminal: %v", err)
	}
	t.Cleanup(func() {
		app.terminals.dropScreen(newInfo.ID)
		newMgr.CloseAll()
	})
	if oldInfo.ID == newInfo.ID {
		t.Fatalf("replacement manager reused terminal ID %q", oldInfo.ID)
	}

	newScreen := app.ensureTermScreen(newInfo.ID, newInfo.Title)
	if bounds := newScreen.Bounds(); bounds.W != newInfo.Cols || bounds.H != newInfo.Rows {
		t.Fatalf("replacement fixture has no matching native grid: bounds=%+v created=%dx%d", bounds, newInfo.Cols, newInfo.Rows)
	}

	// These represent messages already queued by the old manager when the
	// workspace replacement happened. None may materialize an old screen or
	// target the replacement manager's terminal.
	_ = app.applyTerminalProjection(terminalProjectionMsg{service: oldService, projection: terminalruntime.Projection{Info: terminalruntime.Info{ID: oldInfo.ID, Title: "stale-output"}}})
	app.applyTerminalTitle(oldInfo.ID, "stale-title")
	app.handleTerminalExited(terminalruntime.ExitedMsg{ID: oldInfo.ID, ExitCode: 9, Err: "stale-exit"})

	if app.terminals.screens[oldInfo.ID] != nil {
		t.Fatal("stale output materialized a screen from the replacement manager")
	}
	if got := newScreen.Title(); got != newInfo.DisplayName() {
		t.Fatalf("stale old message mutated replacement name to %q, want %q", got, newInfo.DisplayName())
	}
	if current, ok := newMgr.Get(newInfo.ID); !ok || current.Title != "new" {
		t.Fatalf("stale old message changed replacement application metadata: %+v", current)
	}
	result := newScreen.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: 'x', Text: "x"}))
	runTerminalCommand(t, app, result.Cmd)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		projection, err := app.ws.Terminals().Rows(newInfo.ID, terminalvt.RowRequest{Start: -1})
		if err == nil && (projection.Info.Cols != newInfo.Cols || projection.Info.Rows != newInfo.Rows) {
			t.Fatalf("fixture resized the native grid while checking stale-message input: got=%dx%d want=%dx%d", projection.Info.Cols, projection.Info.Rows, newInfo.Cols, newInfo.Rows)
		}
		if err == nil && strings.Contains(terminalProjectionText(projection), "x") {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("replacement terminal stopped accepting input after stale exit")
}
