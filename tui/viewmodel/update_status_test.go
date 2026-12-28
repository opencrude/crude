package viewmodel

import (
	"context"
	"errors"
	"slices"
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
	"crude/types/statuscenter"
	"crude/workspace"
)

// Only the core's update status is injected; the popover, footer and
// window lifecycle are the real shell.
type updateTestWorkspace struct {
	*connectionHealthWorkspace
	mu           sync.Mutex
	update       coreprotocol.UpdateStatus
	actions      []string
	checkRequest uint64
	// root replaces the fixture's empty workspace folder when set.
	root string
}

func (w *updateTestWorkspace) RootPath() string {
	if w.root != "" {
		return w.root
	}
	return w.connectionHealthWorkspace.RootPath()
}

func (w *updateTestWorkspace) UpdateStatus() (coreprotocol.UpdateStatus, bool) { return w.update, true }

func (w *updateTestWorkspace) UpdateAction(_ context.Context, method string) (coreprotocol.UpdateStatus, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.actions = append(w.actions, method)
	status := w.update
	if method == coreprotocol.UpdateCheckMethod {
		w.checkRequest = max(w.checkRequest+1, status.CheckSequence+1)
		status.CheckRequest = w.checkRequest
	}
	return status, nil
}

// updateReadCounter verifies that unrelated clock work does not fetch a
// hidden update projection, while the real popover still follows changes.
type updateReadCounter struct {
	*updateTestWorkspace
	reads int
}

func (w *updateReadCounter) UpdateStatus() (coreprotocol.UpdateStatus, bool) {
	w.reads++
	return w.updateTestWorkspace.UpdateStatus()
}

func newUpdateApp(t *testing.T, status coreprotocol.UpdateStatus) (*App, *updateTestWorkspace) {
	t.Helper()
	if status.CheckEpoch == "" {
		status.CheckEpoch = "test-core"
	}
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

func TestDevelopmentBuildUsesConnectionActionRow(t *testing.T) {
	app, w := newUpdateApp(t, coreprotocol.UpdateStatus{State: coreprotocol.UpdateDevelopment})
	app.openConnectionHover(shellheader.ConnectionAction)
	for _, width := range []int{120, 54, 45, 28} {
		app.width = width
		app.syncConnectionHover()
		text := connectionPopoverText(app)
		for line := range strings.SplitSeq(text, "\n") {
			if strings.Contains(line, "Dev build") && (!strings.Contains(line, "Connections") || !strings.Contains(line, "Report a bug")) {
				t.Fatalf("development label is not on the action row at width %d:\n%s", width, text)
			}
		}
		if strings.Contains(text, "Updates:") || strings.Contains(text, "source checkout") || strings.Contains(text, "Check for updates") {
			t.Fatalf("development build shows update prose or action at width %d:\n%s", width, text)
		}
		if !strings.Contains(text, "Report a bug") || !strings.Contains(text, "Connections") || strings.Contains(text, "Close") {
			t.Fatalf("missing or obsolete connection action at width %d:\n%s", width, text)
		}
		// The optional hint yields to both full action labels in a narrow frame.
		if width >= 54 && !strings.Contains(text, "Dev build") {
			t.Fatalf("missing development label at width %d:\n%s", width, text)
		}
	}
	app.width = 120
	w.update.State = coreprotocol.UpdateReady
	w.update.Latest = "v1.1.0"
	app.syncConnectionHover()
	if text := connectionPopoverText(app); strings.Contains(text, "Dev build") || !strings.Contains(text, "Restart to update") {
		t.Fatalf("updated core retained the development label or lost its action:\n%s", text)
	}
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
			"Updates: v1.1.0 is installed. Waiting for agents to finish. Then Crude restarts.", "Show running work", "Update waits for running work: show", false},
		{"waiting restart with its list", coreprotocol.UpdateStatus{State: coreprotocol.UpdateReady, Latest: "v1.1.0", Restart: coreprotocol.UpdateRestartWaiting, Waiting: "Waiting for 2 items of running work.",
			Blockers: []coreprotocol.UpdateBlocker{{Kind: coreprotocol.UpdateBlockAgent, Name: "Amber"}, {Kind: coreprotocol.UpdateBlockTerminal, Name: "Build"}}},
			"Updates: v1.1.0 is installed. Waiting for 2 items of running work.", "Show running work", "Update waits for 2 items: show", false},
		{"up to date", coreprotocol.UpdateStatus{Current: "v1.0.0", CheckedAt: checked},
			"Updates: Crude v1.0.0 is up to date.", "Check for updates", "", false},
		{"off", coreprotocol.UpdateStatus{Mode: "off", Current: "v1.0.0"},
			"Updates: Automatic updates are off.", "Check for updates", "", false},
		{"failed", coreprotocol.UpdateStatus{State: coreprotocol.UpdateFailed, Latest: "v1.1.0", Message: "Crude could not install v1.1.0: disk full"},
			"Updates: Crude could not install v1.1.0: disk full", "Try again", "Update v1.1.0 failed: try again", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			app, _ := newUpdateApp(t, c.status)
			p := app.connectionProjection()
			if strings.Contains(p.Detail, " ago") {
				t.Fatalf("the popover tells when Crude looked for updates: %q", p.Detail)
			}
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
	result, ok := cmd().(updateActionMsg)
	if !ok {
		t.Fatal("the check returned no action result")
	}
	app.applyUpdateAction(result)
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
	app.control.pending = 1
	cmd := app.syncUpdate()
	if cmd == nil || app.Quit {
		t.Fatal("a window with unfinished work closed or stopped checking")
	}
	if notice := newestNotice(t, app); notice.Summary != "Crude cannot restart yet: an agent is using this window." {
		t.Fatalf("waiting notice = %q", notice.Summary)
	}
	app.control.pending = 0
	app.terminals.busy = true
	_, cmd = app.Update(updateRestartRecheckMsg{id: "r1"})
	segment, shown := app.updateFooterSegment()
	if cmd == nil || app.Quit || !shown || !strings.Contains(segment.Text, "terminal operation") || !strings.Contains(app.connectionProjection().Detail, segment.Text) {
		t.Fatalf("the new blocker was not visible in both the footer and the popover: %q", segment.Text)
	}
	app.terminals.busy = false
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

func TestUpdateRestartDoesNotResumeClosedAgent(t *testing.T) {
	restart := coreprotocol.UpdateStatus{State: coreprotocol.UpdateReady, Program: "crude",
		Restart: coreprotocol.UpdateRestartNow, RestartID: "restart"}
	app, _ := newUpdateApp(t, restart)
	app.ConfigureUpdateRelaunch(true)
	app.ActiveSession = &workspace.Session{SessionID: "last-composer", AgentID: "owner"}
	app.handleAgentTabClose(app.Win.ActiveIndex())
	app.syncUpdate()
	if _, sessions, _, ok := app.UpdateRelaunch(); !ok || len(sessions) != 0 {
		t.Fatalf("restart would resume a closed agent: %q, restarting=%v", sessions, ok)
	}
}

// ownedSessionsWorkspace names the session of each agent.
type ownedSessionsWorkspace struct {
	*updateTestWorkspace
	owners map[string]*workspace.Session
}

func (w *ownedSessionsWorkspace) SessionForAgent(id string) *workspace.Session { return w.owners[id] }

// An update restart stops the core, so the window reopens every agent that
// had a tab, not only the selected one: the others used to move to a folded
// Previous agents and looked lost. The selected agent comes last and stays
// selected; incognito and minimized agents stay closed.
func TestUpdateRestartReopensEveryAgentTab(t *testing.T) {
	restart := coreprotocol.UpdateStatus{State: coreprotocol.UpdateReady, Program: "crude",
		Restart: coreprotocol.UpdateRestartNow, RestartID: "restart"}
	app, base := newUpdateApp(t, restart)
	app.ConfigureUpdateRelaunch(true)
	for _, id := range []string{"second", "private", "folded", "third"} {
		app.AddOrchestrator(id)
	}
	app.MinimizeAgent("folded")
	w := &ownedSessionsWorkspace{updateTestWorkspace: base, owners: map[string]*workspace.Session{
		"owner":   {SessionID: "s-owner", AgentID: "owner"},
		"second":  {SessionID: "s-second", AgentID: "second"},
		"private": {SessionID: "s-private", AgentID: "private", Incognito: true},
		"folded":  {SessionID: "s-folded", AgentID: "folded"},
		"third":   {SessionID: "s-third", AgentID: "third"},
	}}
	app.ws = w
	app.switchToAgentView("second")
	app.syncUpdate()
	_, sessions, _, ok := app.UpdateRelaunch()
	if !ok || len(sessions) != 3 || sessions[len(sessions)-1] != "s-second" ||
		!slices.Contains(sessions, "s-owner") || !slices.Contains(sessions, "s-third") {
		t.Fatalf("restart reopens %q, want every open agent with the selected one last", sessions)
	}
}

// The restart's sessions open one after another: one session opens at a time,
// and a request made while another opens would be refused.
func TestStartupRestoreOpensSessionsOneAtATime(t *testing.T) {
	app, _ := newUpdateApp(t, coreprotocol.UpdateStatus{})
	app.sessions.lifecyclePending = true
	_, cmd := app.Update(statuscenter.RestoreStartupMsg{SessionIDs: []string{"a", "b"}})
	if cmd != nil || len(app.sessions.restoreQueue) != 2 {
		t.Fatalf("restore started while a session was opening: queue %q", app.sessions.restoreQueue)
	}
	app.sessions.lifecyclePending = false
	if cmd := app.continueStartupRestore(); cmd == nil || len(app.sessions.restoreQueue) != 1 || app.sessions.restoreQueue[0] != "b" {
		t.Fatalf("the first session did not start: queue %q", app.sessions.restoreQueue)
	}
	app.workspaces.switchGen.Add(1)
	if cmd := app.continueStartupRestore(); cmd != nil || len(app.sessions.restoreQueue) != 0 {
		t.Fatal("a workspace switch kept restoring the old workspace's sessions")
	}
}

// Restart to Update from the palette lists the window's own unfinished work
// instead of refusing, and sends the restart when that work ends.
func TestRestartToUpdateSaysWhatItWaitsFor(t *testing.T) {
	app, w := newUpdateApp(t, coreprotocol.UpdateStatus{State: coreprotocol.UpdateReady, Latest: "v1.1.0"})
	app.control.pending = 1
	if cmd := app.executePaletteCommand("update.restart"); cmd == nil {
		t.Fatal("the held restart does not check again")
	}
	if len(w.actions) != 0 {
		t.Fatalf("the restart was sent while this window had unfinished work: %v", w.actions)
	}
	for _, text := range []string{"This window", "An agent is using this window.", "finishing its own work"} {
		if _, _, ok := presentedTextAt(app, text); !ok {
			t.Fatalf("the list does not show %q", text)
		}
	}
	app.control.pending = 0
	_, cmd := app.Update(updateWorkTickMsg{owner: app.updateUI.restart.owner})
	if cmd == nil {
		t.Fatal("the restart was not sent when the window's work ended")
	}
	drainUpdateCommands(t, app, cmd)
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
	view := describeUpdate(w.update)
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

func TestUpdateStatusIsReadOnlyWhenItsPopoverNeedsIt(t *testing.T) {
	app, w := newUpdateApp(t, coreprotocol.UpdateStatus{State: coreprotocol.UpdateAvailable, Mode: "notify", Latest: "v1.1.0"})
	counted := &updateReadCounter{updateTestWorkspace: w}
	app.ws = counted
	for range 5 {
		_ = app.wantsFastTick()
	}
	if counted.reads != 0 {
		t.Fatalf("hidden update status was read %d times to decide tick cadence", counted.reads)
	}
	app.openConnectionHover(shellheader.ConnectionAction)
	if counted.reads == 0 || !strings.Contains(connectionPopoverText(app), "Install v1.1.0") {
		t.Fatal("the connection popover did not read and show the available update")
	}
	w.update.State = coreprotocol.UpdateReady
	app.syncConnectionHover()
	if !strings.Contains(connectionPopoverText(app), "Restart to update") {
		t.Fatal("the open popover did not follow the installed update")
	}
}

// A completion from a check already in flight cannot answer a later click,
// even if it reaches the shell before the new request is acknowledged.
func TestManualUpdateCheckIgnoresEarlierCompletion(t *testing.T) {
	app, w := newUpdateApp(t, coreprotocol.UpdateStatus{Current: "v1.0.0", Mode: "off", Checking: true, CheckSequence: 5})
	before := len(app.ws.Status().Notifications(true))
	cmd := app.executePaletteCommand("update.check")
	if cmd == nil {
		t.Fatal("the manual check was not sent")
	}
	w.update.Checking = false
	w.update.CheckSequence = 6
	w.update.CheckError = "The earlier check failed"
	app.syncUpdate()
	if len(app.ws.Status().Notifications(true)) != before {
		t.Fatal("an earlier check was reported as the new request")
	}
	msg, ok := cmd().(updateActionMsg)
	if !ok {
		t.Fatal("the check returned no action result")
	}
	app.applyUpdateAction(msg)
	w.update.Checking = true
	app.syncUpdate()
	w.update.Checking = false
	w.update.CheckSequence = 7
	w.update.CheckError = ""
	app.syncUpdate()
	if notice := newestNotice(t, app); notice.Summary != "Crude v1.0.0 is up to date." {
		t.Fatalf("the requested check did not report its own result: %q", notice.Summary)
	}
}

func TestManualUpdateCheckIgnoresAnOlderActionReply(t *testing.T) {
	app, w := newUpdateApp(t, coreprotocol.UpdateStatus{Current: "v1.0.0", Mode: "off"})
	before := len(app.ws.Status().Notifications(true))
	first := app.executePaletteCommand("update.check")().(updateActionMsg)
	second := app.executePaletteCommand("update.check")().(updateActionMsg)
	app.applyUpdateAction(second)
	first.err = errors.New("old request failed")
	app.applyUpdateAction(first)
	w.update.CheckSequence = first.status.CheckRequest
	app.syncUpdate()
	if len(app.ws.Status().Notifications(true)) != before || !app.updateUI.checking {
		t.Fatal("an older action reply or completion replaced the new check")
	}
	w.update.CheckSequence = second.status.CheckRequest
	app.syncUpdate()
	if notice := newestNotice(t, app); notice.Summary != "Crude v1.0.0 is up to date." {
		t.Fatalf("new check result = %q", notice.Summary)
	}
}

func TestManualUpdateCheckReportsCompletionBeforeActionReply(t *testing.T) {
	app, w := newUpdateApp(t, coreprotocol.UpdateStatus{Current: "v1.0.0", Mode: "off"})
	before := len(app.ws.Status().Notifications(true))
	result := app.executePaletteCommand("update.check")().(updateActionMsg)
	w.update.CheckSequence = result.status.CheckRequest
	app.syncUpdate()
	if len(app.ws.Status().Notifications(true)) != before {
		t.Fatal("reported a check before its action was acknowledged")
	}
	app.applyUpdateAction(result)
	if notice := newestNotice(t, app); notice.Summary != "Crude v1.0.0 is up to date." {
		t.Fatalf("completed check result = %q", notice.Summary)
	}
}

func TestManualUpdateCheckDoesNotCrossAWorkspaceGeneration(t *testing.T) {
	app, w := newUpdateApp(t, coreprotocol.UpdateStatus{Current: "v1.0.0", Mode: "off"})
	result := app.executePaletteCommand("update.check")().(updateActionMsg)
	app.applyUpdateAction(result)
	before := len(app.ws.Status().Notifications(true))
	app.workspaces.switchGen.Add(1)
	w.update.CheckSequence = result.status.CheckRequest
	app.syncUpdate()
	app.applyUpdateAction(result)
	if app.updateUI.checking || app.updateUI.checkOwner != nil || len(app.ws.Status().Notifications(true)) != before {
		t.Fatal("a check from an earlier workspace generation was reported")
	}
}

func TestUnrelatedUpdateFailureDoesNotCancelManualCheck(t *testing.T) {
	app, w := newUpdateApp(t, coreprotocol.UpdateStatus{Current: "v1.0.0", Mode: "off"})
	result := app.executePaletteCommand("update.check")().(updateActionMsg)
	app.applyUpdateAction(result)
	app.applyUpdateAction(updateActionMsg{owner: app.ws, generation: app.workspaces.switchGen.Load(), method: coreprotocol.UpdateInstallMethod, err: errors.New("install request failed")})
	if !app.updateUI.checking {
		t.Fatal("an unrelated failure cancelled the manual check")
	}
	w.update.CheckSequence = result.status.CheckRequest
	app.syncUpdate()
	if notice := newestNotice(t, app); notice.Summary != "Crude v1.0.0 is up to date." {
		t.Fatalf("manual check result = %q", notice.Summary)
	}
}

// A new core may reuse a check number. Its completion is not the result of
// an earlier core's request, even if the workspace object survives reconnect.
func TestManualUpdateCheckDoesNotUseAnotherCoreResult(t *testing.T) {
	app, w := newUpdateApp(t, coreprotocol.UpdateStatus{Current: "v1.0.0", Mode: "off", CheckEpoch: "old-core"})
	result := app.executePaletteCommand("update.check")().(updateActionMsg)
	app.applyUpdateAction(result)
	w.update.CheckEpoch = "new-core"
	w.update.CheckSequence = result.status.CheckRequest
	app.syncUpdate()
	if notice := newestNotice(t, app); notice.Summary != "Crude restarted before the update check finished. Check again." {
		t.Fatalf("a different core supplied the check result: %q", notice.Summary)
	}
	if app.updateUI.checking {
		t.Fatal("the old core's check is still pending")
	}
}

// A response may come from a newly connected core before the old replica has
// been replaced. Wait for its replica rather than reporting a false failure.
func TestManualUpdateCheckWaitsForTheAcknowledgedCoreReplica(t *testing.T) {
	app, w := newUpdateApp(t, coreprotocol.UpdateStatus{Current: "v1.0.0", Mode: "off", CheckEpoch: "old-core"})
	before := len(app.ws.Status().Notifications(true))
	result := app.executePaletteCommand("update.check")().(updateActionMsg)
	result.status.CheckEpoch = "new-core"
	app.applyUpdateAction(result)
	if len(app.ws.Status().Notifications(true)) != before || !app.updateUI.checking {
		t.Fatal("an old replica failed the new core's check")
	}
	w.update.CheckEpoch = "new-core"
	w.update.CheckSequence = result.status.CheckRequest
	app.syncUpdate()
	if notice := newestNotice(t, app); notice.Summary != "Crude v1.0.0 is up to date." {
		t.Fatalf("new core check result = %q", notice.Summary)
	}
}
