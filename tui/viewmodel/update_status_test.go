package viewmodel

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/tui/screens/connectionpopover"
	"crude/tui/screens/shellfooter"
	"crude/tui/screens/shellheader"
	"crude/tui/ui"
)

// Only the core's update status is injected; the popover, footer and
// window lifecycle are the real shell.
type updateTestWorkspace struct {
	*connectionHealthWorkspace
	mu      sync.Mutex
	update  coreprotocol.UpdateStatus
	actions []string
}

func (w *updateTestWorkspace) UpdateStatus() (coreprotocol.UpdateStatus, bool) { return w.update, true }

func (w *updateTestWorkspace) UpdateAction(_ context.Context, method string) (coreprotocol.UpdateStatus, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.actions = append(w.actions, method)
	return w.update, nil
}

func newUpdateApp(t *testing.T, status coreprotocol.UpdateStatus) (*App, *updateTestWorkspace) {
	t.Helper()
	app, health := newConnectionHealthApp(t)
	w := &updateTestWorkspace{connectionHealthWorkspace: health, update: status}
	app.ws = w
	app.paintShellFrame()
	return app, w
}

func paintedShell(app *App) string {
	app.paintShellFrame()
	var b strings.Builder
	for y := range app.height {
		b.WriteString(shellBufferRow(app, y))
		b.WriteByte('\n')
	}
	return b.String()
}

func TestUpdateStatusInPopoverAndFooter(t *testing.T) {
	checked := time.Now().Add(-3 * time.Minute)
	for _, c := range []struct {
		name           string
		status         coreprotocol.UpdateStatus
		row, button    string
		footer         string
		buttonDisabled bool
	}{
		{"ask first", coreprotocol.UpdateStatus{State: coreprotocol.UpdateAvailable, Mode: "notify", Current: "v1.0.0", Latest: "v1.1.0", CheckedAt: checked},
			"Updates: v1.1.0 is available.", "Install v1.1.0", "v1.1.0 is available: install", false},
		{"automatic downloads quietly", coreprotocol.UpdateStatus{State: coreprotocol.UpdateDownloading, Mode: "automatic", Latest: "v1.1.0"},
			"Updates: Downloading v1.1.0…", "Downloading…", "", true},
		{"ready", coreprotocol.UpdateStatus{State: coreprotocol.UpdateReady, Mode: "automatic", Latest: "v1.1.0"},
			"Updates: v1.1.0 is installed. Restart Crude to use it.", "Restart to update", "Update ready: restart to use v1.1.0", false},
		{"waiting restart", coreprotocol.UpdateStatus{State: coreprotocol.UpdateReady, Latest: "v1.1.0", Restart: coreprotocol.UpdateRestartWaiting, Waiting: "Waiting for agents to finish."},
			"Updates: v1.1.0 is installed. Waiting for agents to finish. Then Crude restarts.", "Cancel restart", "Restarts for v1.1.0 when work finishes", false},
		{"off", coreprotocol.UpdateStatus{Mode: "off", Current: "v1.0.0"},
			"Updates: Automatic updates are off.", "Check for updates", "", false},
		{"failed", coreprotocol.UpdateStatus{State: coreprotocol.UpdateFailed, Latest: "v1.1.0", Message: "Crude could not install v1.1.0: disk full"},
			"Updates: Crude could not install v1.1.0: disk full", "Try again", "Update v1.1.0 failed: try again", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			app, _ := newUpdateApp(t, c.status)
			p := app.connectionHealth().projection()
			if !strings.Contains(p.Detail, c.row) || p.UpdateLabel != c.button || p.UpdateEnabled == c.buttonDisabled {
				t.Fatalf("popover: detail %q, button %q enabled %v", p.Detail, p.UpdateLabel, p.UpdateEnabled)
			}
			app.openConnectionHover(shellheader.ConnectionAction)
			if text := connectionPopoverText(app); !strings.Contains(text, c.button) {
				t.Fatalf("the popover does not show %q:\n%s", c.button, text)
			}
			shell := paintedShell(app)
			if c.footer == "" {
				for _, word := range []string{"install", "Update ready", "Restarts for"} {
					if strings.Contains(shell, word) {
						t.Fatalf("the footer shows %q for a state that needs no action:\n%s", word, shell)
					}
				}
				return
			}
			if !strings.Contains(shell, c.footer) {
				t.Fatalf("the footer does not show %q:\n%s", c.footer, shell)
			}
		})
	}
}

// The popover button and the footer notice run the step they name. The
// popover stays open, so its progress stays in view.
func TestUpdateButtonsRunTheirStep(t *testing.T) {
	app, w := newUpdateApp(t, coreprotocol.UpdateStatus{State: coreprotocol.UpdateAvailable, Mode: "notify", Latest: "v1.1.0"})
	app.openConnectionHover(shellheader.ConnectionAction)
	body := app.connectionHover.body
	res := body.HandleAction(ui.EventContext{}, ui.Action{ID: coreprotocol.UpdateInstallMethod})
	_, cmd := app.Update(res.Cmd().(connectionpopover.ActionMsg))
	if cmd == nil {
		t.Fatal("the update button sent nothing")
	}
	if _, ok := cmd().(updateActionMsg); !ok || app.connectionHover == nil {
		t.Fatal("the update request did not run, or the popover closed")
	}
	segment, ok := app.updateFooterSegment()
	if !ok {
		t.Fatal("no footer notice")
	}
	_, cmd = app.Update(shellfooter.ActionMsg{Action: segment.Action, TargetID: segment.TargetID})
	if cmd == nil {
		t.Fatal("the footer notice sent nothing")
	}
	cmd()
	if strings.Join(w.actions, ",") != coreprotocol.UpdateInstallMethod+","+coreprotocol.UpdateInstallMethod {
		t.Fatalf("actions sent: %v", w.actions)
	}
}

// A check the user asked for tells its result once.
func TestManualUpdateCheckTellsItsResult(t *testing.T) {
	app, w := newUpdateApp(t, coreprotocol.UpdateStatus{Current: "v1.0.0", Mode: "off"})
	cmd := app.executePaletteCommand("update.check")
	if cmd == nil {
		t.Fatal("Check for Updates did nothing")
	}
	cmd()
	// Old state can be published between request admission and its check.
	beforeCheck := len(app.ws.Status().Notifications(true))
	app.syncUpdate()
	if len(app.ws.Status().Notifications(true)) != beforeCheck {
		t.Fatal("old state was announced as the new check result")
	}
	w.update.State = coreprotocol.UpdateChecking
	app.syncUpdate()
	w.update.State, w.update.CheckedAt = coreprotocol.UpdateCurrent, time.Now()
	w.update.CheckSequence++
	app.syncUpdate()
	if notice := newestNotice(t, app); notice.Summary != "Crude v1.0.0 is up to date." {
		t.Fatalf("check result = %q", notice.Summary)
	}
	before := len(app.ws.Status().Notifications(true))
	app.syncUpdate()
	if len(app.ws.Status().Notifications(true)) != before {
		t.Fatal("the result was told twice")
	}
}

// When the core restarts into an update, this window waits for its own
// unfinished work, then closes and asks the application to reopen the
// installed program on the same session. A window that cannot reopen the
// program only says what happens.
func TestUpdateRestartClosesAndReopensTheWindow(t *testing.T) {
	restart := coreprotocol.UpdateStatus{State: coreprotocol.UpdateReady, Latest: "v1.1.0", Program: "/home/u/.local/bin/crude",
		Restart: coreprotocol.UpdateRestartNow, RestartID: "r1"}

	app, _ := newUpdateApp(t, restart)
	if cmd := app.syncUpdate(); cmd != nil || app.Quit {
		t.Fatal("a window that cannot reopen the program closed")
	}
	if notice := newestNotice(t, app); !strings.Contains(notice.Summary, "This window reconnects when Crude is back") {
		t.Fatalf("notice = %q", notice.Summary)
	}

	app, _ = newUpdateApp(t, restart)
	app.ConfigureUpdateRelaunch(true)
	app.shellControlPending = 1
	cmd := app.syncUpdate()
	if cmd == nil || app.Quit {
		t.Fatal("a window with unfinished work closed or stopped checking")
	}
	if notice := newestNotice(t, app); !strings.Contains(notice.Summary, "It waits for this window: a terminal, Git or search operation in this window is still running.") {
		t.Fatalf("waiting notice = %q", notice.Summary)
	}
	app.shellControlPending = 0
	_, cmd = app.Update(updateRestartRecheckMsg{id: "r1"})
	if cmd == nil || !app.Quit {
		t.Fatal("the window did not close when its work ended")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("the window did not quit")
	}
	program, _, root, ok := app.UpdateRelaunch()
	if !ok || program != restart.Program || root != app.ws.RootPath() {
		t.Fatalf("relaunch = %q %v", program, ok)
	}
	app.Quit = false
	if cmd := app.syncUpdate(); cmd != nil {
		t.Fatal("one restart closed the window twice")
	}
}

// Restart to Update from the palette waits for the window's own work and
// says so.
func TestRestartToUpdateSaysWhatItWaitsFor(t *testing.T) {
	app, w := newUpdateApp(t, coreprotocol.UpdateStatus{State: coreprotocol.UpdateReady, Latest: "v1.1.0"})
	app.shellControlPending = 1
	if cmd := app.executePaletteCommand("update.restart"); cmd != nil {
		t.Fatal("the restart was sent while this window had unfinished work")
	}
	if notice := newestNotice(t, app); notice.Summary != "Crude cannot restart yet: a terminal, Git or search operation in this window is still running." {
		t.Fatalf("notice = %q", notice.Summary)
	}
	app.shellControlPending = 0
	cmd := app.executePaletteCommand("update.restart")
	if cmd == nil {
		t.Fatal("Restart to Update did nothing")
	}
	cmd()
	if strings.Join(w.actions, ",") != coreprotocol.UpdateRestartMethod {
		t.Fatalf("actions = %v", w.actions)
	}
}

func TestUpdatePopoverRestartDoesNotBlockOnItsOwnWindow(t *testing.T) {
	app, w := newUpdateApp(t, coreprotocol.UpdateStatus{State: coreprotocol.UpdateReady, Latest: "v1.1.0"})
	app.openConnectionHover(shellheader.ConnectionAction)
	app.windowManager.FocusWindow(string(ui.OverlayConnectionHealth))
	body := app.connectionHover.body
	cmd := app.handleConnectionHealthAction(connectionpopover.ActionMsg{Screen: body, Action: coreprotocol.UpdateRestartMethod})
	if cmd == nil || app.connectionHover != nil {
		t.Fatal("the Restart to update button blocked on its own reader")
	}
	cmd()
	if strings.Join(w.actions, ",") != coreprotocol.UpdateRestartMethod {
		t.Fatalf("restart action = %v", w.actions)
	}
}

func TestDevelopmentBuildHasNoUpdateNagOrAction(t *testing.T) {
	app, w := newUpdateApp(t, coreprotocol.UpdateStatus{State: coreprotocol.UpdateDevelopment, Current: "dev"})
	view := describeUpdate(w.update, time.Now())
	if view.Footer != "" || view.Button != "" || view.Action != "" {
		t.Fatalf("development update controls: %+v", view)
	}
	before := len(app.ws.Status().Notifications(true))
	if cmd := app.executePaletteCommand("update.check"); cmd != nil {
		t.Fatal("a development build queued a release check")
	}
	app.syncUpdate()
	if len(w.actions) != 0 || len(app.ws.Status().Notifications(true)) != before {
		t.Fatal("a development build nagged about releases")
	}
}
