package viewmodel

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/tui/screens/shellfooter"
)

// drainUpdateCommands runs a command tree and feeds its messages back to
// the app. The list's one-second recheck is skipped: the tests deliver it
// themselves when they want it.
func drainUpdateCommands(t *testing.T, app *App, cmd tea.Cmd) {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for steps := 0; len(queue) > 0; steps++ {
		if steps > 64 {
			t.Fatal("the update commands did not settle")
		}
		next := queue[0]
		queue = queue[1:]
		if next == nil {
			continue
		}
		done := make(chan tea.Msg, 1)
		go func() { done <- next() }()
		var msg tea.Msg
		select {
		case msg = <-done:
		case <-time.After(300 * time.Millisecond):
			continue // a tick
		}
		if batch, ok := msg.(tea.BatchMsg); ok {
			queue = append(queue, batch...)
			continue
		}
		if msg == nil {
			continue
		}
		if _, ok := msg.(updateWorkTickMsg); ok {
			continue
		}
		_, follow := app.Update(msg)
		queue = append(queue, follow)
	}
}

func clickUpdateText(t *testing.T, app *App, text string) {
	t.Helper()
	x, y, ok := presentedTextAt(app, text)
	if !ok {
		t.Fatalf("no painted %q", text)
	}
	for _, msg := range []tea.Msg{tea.MouseClickMsg{X: x + 1, Y: y, Button: tea.MouseLeft}, tea.MouseReleaseMsg{X: x + 1, Y: y, Button: tea.MouseLeft}} {
		_, cmd := app.Update(msg)
		drainUpdateCommands(t, app, cmd)
	}
}

// waitingUpdate is a restart that waits for two agents and a terminal in
// two workspaces.
func waitingUpdate(root string) coreprotocol.UpdateStatus {
	return coreprotocol.UpdateStatus{State: coreprotocol.UpdateReady, Latest: "v1.1.0", Program: "/installed/crude",
		Restart: coreprotocol.UpdateRestartWaiting, RestartID: "r1", Waiting: "Waiting for 3 items of running work.",
		Blockers: []coreprotocol.UpdateBlocker{
			{Kind: coreprotocol.UpdateBlockAgent, Root: "/work/other", ID: "agent-basil", Name: "Basil", Detail: "1 background command"},
			{Kind: coreprotocol.UpdateBlockAgent, Root: root, ID: "agent-gone", Name: "Amber", Detail: "Working"},
			{Kind: coreprotocol.UpdateBlockTerminal, Root: root, ID: "term-9", Name: "Build", Detail: "Running go."},
		}}
}

// Restart to update with running work opens one list of that work instead
// of a silent wait, and its three choices act on the core's restart.
func TestRestartToUpdateListsTheWorkThatBlocksIt(t *testing.T) {
	for _, size := range [][2]int{{120, 36}, {64, 22}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) { testUpdateWorkList(t, size[0], size[1]) })
	}
}

func testUpdateWorkList(t *testing.T, width, height int) {
	start := func(t *testing.T) (*App, *updateTestWorkspace) {
		t.Helper()
		app, w := newUpdateApp(t, coreprotocol.UpdateStatus{State: coreprotocol.UpdateReady, Latest: "v1.1.0", Program: "/installed/crude"})
		app.Update(tea.WindowSizeMsg{Width: width, Height: height})
		app.ConfigureUpdateRelaunch(true)
		w.root = filepath.Join(t.TempDir(), "crude")
		drainUpdateCommands(t, app, app.executePaletteCommand("update.restart"))
		if strings.Join(w.actions, ",") != coreprotocol.UpdateRestartMethod {
			t.Fatalf("Restart to update sent %v", w.actions)
		}
		w.update = waitingUpdate(w.root)
		app.syncUpdate()
		if !app.overlayHost.IsOpen(updateWorkOverlay) {
			t.Fatal("running work did not open the list")
		}
		for _, text := range []string{"This work is still running.", "Amber", "Working", "Build", "Running go.", "Basil",
			"Inspect", "[ Force Update Now ]", "[ Cancel Update ]", "Search running work"} {
			if _, _, ok := presentedTextAt(app, text); !ok {
				t.Fatalf("the list does not show %q", text)
			}
		}
		// This workspace's work comes first.
		_, amberY, _ := presentedTextAt(app, "Amber")
		_, basilY, _ := presentedTextAt(app, "Basil")
		if amberY >= basilY {
			t.Fatal("work in another workspace is listed before this workspace's work")
		}
		if segment, ok := app.updateFooterSegment(); !ok || segment.Text != "Update waits for 3 items: show" {
			t.Fatalf("footer = %q", segment.Text)
		}
		return app, w
	}

	t.Run("force", func(t *testing.T) {
		app, w := start(t)
		clickUpdateText(t, app, "[ Force Update Now ]")
		if got := w.actions[len(w.actions)-1]; got != coreprotocol.UpdateRestartForceMethod {
			t.Fatalf("Force Update Now sent %v", w.actions)
		}
		w.update.Forced = true
		app.syncUpdate()
		if _, _, ok := presentedTextAt(app, "Stopping the work"); !ok {
			t.Fatal("the list does not say that Crude stops the work")
		}
		// The core closes windows: the list must not hold its own window.
		w.update.Restart, w.update.Blockers, w.update.Waiting = coreprotocol.UpdateRestartNow, nil, ""
		app.syncUpdate()
		if app.overlayHost.IsOpen(updateWorkOverlay) || !app.Quit {
			t.Fatal("the window did not close for the forced restart")
		}
	})

	t.Run("cancel", func(t *testing.T) {
		app, w := start(t)
		_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
		drainUpdateCommands(t, app, cmd)
		if got := w.actions[len(w.actions)-1]; got != coreprotocol.UpdateRestartCancelMethod {
			t.Fatalf("Esc sent %v", w.actions)
		}
		if app.overlayHost.IsOpen(updateWorkOverlay) {
			t.Fatal("Cancel Update left the list open")
		}
		if notice := newestNotice(t, app); !strings.Contains(notice.Summary, "keeps this version") {
			t.Fatalf("notice = %q", notice.Summary)
		}
		// The core withdraws the restart; the list stays closed.
		w.update.Restart, w.update.Blockers, w.update.Waiting = "", nil, ""
		app.syncUpdate()
		if app.overlayHost.IsOpen(updateWorkOverlay) || app.Quit {
			t.Fatal("a cancelled update reopened the list or closed the window")
		}
	})

	t.Run("inspect", func(t *testing.T) {
		app, w := start(t)
		clickUpdateText(t, app, "[ Inspect ]")
		if app.overlayHost.IsOpen(updateWorkOverlay) {
			t.Fatal("Inspect left the list over the work it opens")
		}
		if notice := newestNotice(t, app); notice.Summary != "Amber is no longer available." {
			t.Fatalf("Inspect did not open the agent: %q", notice.Summary)
		}
		if last := w.actions[len(w.actions)-1]; last != coreprotocol.UpdateRestartMethod {
			t.Fatalf("Inspect changed the restart: %v", w.actions)
		}
		// The restart still waits; a status change does not reopen the list
		// over the work, and the footer does.
		app.syncUpdate()
		if app.overlayHost.IsOpen(updateWorkOverlay) {
			t.Fatal("the list reopened over the inspected work")
		}
		segment, ok := app.updateFooterSegment()
		if !ok {
			t.Fatal("the footer lost the waiting restart")
		}
		app.Update(shellfooter.ActionMsg{Action: segment.Action, TargetID: segment.TargetID})
		if !app.overlayHost.IsOpen(updateWorkOverlay) {
			t.Fatal("the footer did not open the list again")
		}
	})
}
