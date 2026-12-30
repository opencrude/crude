package viewmodel

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/remoteconn"
	"crude/core/shellport"
	"crude/internal/buildinfo"
	"crude/tui/rendering"
	"crude/tui/screens/connectionpopover"
	"crude/tui/screens/shellchat"
	"crude/tui/screens/shellheader"
	"crude/tui/surface"
	"crude/tui/ui"
)

// Only the transport observation is injected. Header layout, pointer dispatch,
// focus, overlay lifecycle and painted output use the real shell.
type connectionHealthWorkspace struct {
	shellport.Workspace
	status shellport.RemoteStatus
}

func (w *connectionHealthWorkspace) BackendStatus() shellport.RemoteStatus { return w.status }

func TestConnectionHealthLivesOnWordmarkNotTelemetry(t *testing.T) {
	for _, width := range []int{160, 60, 32} {
		app := newFullTestApp(t)
		original := app.ws
		t.Cleanup(func() { app.ws = original })
		app.width, app.height = width, 32
		app.ws = &connectionHealthWorkspace{Workspace: app.ws, status: shellport.RemoteStatus{State: "connected", Carrier: "local", RTT: 200 * time.Microsecond}}
		app.paintShellFrame()
		line := shellBufferRow(app, app.frameTopRow())
		if !strings.Contains(line, "Crude") {
			t.Fatalf("width %d lost wordmark: %q", width, line)
		}
		for _, unwanted := range []string{"Local", "connected", "local", " ms", "Crude !", "Crude x"} {
			if strings.Contains(line, unwanted) {
				t.Fatalf("healthy header still spends space on %q: %q", unwanted, line)
			}
		}
		if rendering.VisibleWidth(line) > width {
			t.Fatalf("header exceeds %d columns: %q", width, line)
		}
		// A narrow header puts Menu before the wordmark: find the name.
		r, _ := app.screenRectOf(app.headerScreen.ID())
		before, _, _ := strings.Cut(line, "Crude")
		mark := app.headerScreen.ActionBounds(shellheader.ConnectionAction)
		if mark.Empty() || r.X+mark.X != rendering.VisibleWidth(before) {
			t.Fatalf("width %d: the wordmark control %+v is not on the painted name %q", width, mark, line)
		}
		app.dispatchMouseMotion(tea.MouseMotionMsg{X: r.X + mark.X + 2, Y: r.Y})
		if !app.overlayHost.IsOpen(ui.OverlayConnectionHealth) {
			t.Fatalf("width %d: hovering the Crude wordmark did not reveal connection details", width)
		}
	}
}

func connectionPopoverText(app *App) string {
	fw := app.overlayHost.Window(ui.OverlayConnectionHealth)
	if fw == nil {
		return ""
	}
	w, h := fw.Size()
	surf := surface.NewSurface("connection-test", w, h, app.mainSurf.Buffer().Get(0, 0))
	fw.Content.Render(surf, app.renderCtx)
	var b strings.Builder
	for y := range h {
		b.WriteString(shellchat.PlainRow(surf.Buffer(), y, w))
		b.WriteByte('\n')
	}
	return b.String()
}

func newConnectionHealthApp(t *testing.T) (*App, *connectionHealthWorkspace) {
	t.Helper()
	app := newFullTestApp(t)
	app.AddOrchestrator("owner")
	original := app.ws
	t.Cleanup(func() { app.ws = original })
	w := &connectionHealthWorkspace{Workspace: original, status: shellport.RemoteStatus{State: "connected", Carrier: "web", RTT: 38 * time.Millisecond}}
	app.ws = w
	app.width, app.height = 120, 36
	app.composer.input.SetInput("retained draft")
	app.paintShellFrame()
	return app, w
}

func TestConnectionHealthWordmarkStatesAndFastClock(t *testing.T) {
	app, w := newConnectionHealthApp(t)
	app.Theme.Tree.Config.UseNerdFont = new(false)
	for _, tc := range []struct {
		state, marker string
		rtt           time.Duration
		fast          bool
	}{
		{"connected", "", 249 * time.Millisecond, false},
		{"connected", "Crude !", 250 * time.Millisecond, false},
		{"connecting", "", 0, true},
		{"reconnecting", "Crude !", 0, true},
		{"offline", "Crude x", 0, false},
		{"connected", "", 38 * time.Millisecond, false},
	} {
		w.status.State, w.status.RTT = tc.state, tc.rtt
		app.paintShellFrame()
		line := shellBufferRow(app, app.frameTopRow())
		if tc.marker != "" && !strings.Contains(line, tc.marker) {
			t.Fatalf("%s %s missing attention: %q", tc.state, tc.rtt, line)
		}
		if tc.marker == "" && (strings.Contains(line, "Crude !") || strings.Contains(line, "Crude x")) {
			t.Fatalf("settled connection kept an obsolete marker: %q", line)
		}
		if app.wantsFastTick() != tc.fast || app.headerScreen.NeedsAnimation() != tc.fast {
			t.Fatalf("%s: wrong animation cadence fast=%v", tc.state, app.wantsFastTick())
		}
	}
	app.workspaces.attachPending = true
	app.paintShellFrame()
	if !app.headerScreen.NeedsAnimation() || !app.wantsFastTick() {
		t.Fatal("workspace attachment did not animate the brand")
	}
}

func TestConnectionHealthHoverLiveDetailsAndFocus(t *testing.T) {
	app, w := newConnectionHealthApp(t)
	app.remotes = &remoteManagerState{current: "development", snapshot: remoteconn.Snapshot{Connections: []remoteconn.Connection{{ID: "development", Name: "Development"}}}}
	anchor := app.headerActionRect(shellheader.ConnectionAction)
	focus, agent, group := app.rootHost.Focused(), app.AgentView.ActiveID(), app.Win.ActiveGroup()
	app.dispatchMouseMotion(tea.MouseMotionMsg{X: anchor.X + 2, Y: anchor.Y})
	if app.connectionHover == nil {
		t.Fatal("wordmark hover did not open")
	}
	if app.windowManager.Focused() != nil || app.rootHost.Focused() != focus || app.AgentView.ActiveID() != agent || app.Win.ActiveGroup() != group {
		t.Fatal("hover stole focus or changed the active view")
	}
	for _, label := range []string{"Connection to core", "State        Connected", "Development", "Encrypted web link", "Reply time   38 ms · Normal", "Connections", "Report a bug"} {
		if text := connectionPopoverText(app); !strings.Contains(text, label) {
			t.Fatalf("detail omitted %q: %s", label, text)
		}
	}
	if text := connectionPopoverText(app); strings.Contains(text, "communicating normally") || strings.Contains(text, "Connected to core") {
		t.Fatalf("normal connection repeats its tag as prose: %s", text)
	}
	fw := app.overlayHost.Window(ui.OverlayConnectionHealth)
	x, y := fw.Position()
	app.dispatchMouseMotion(tea.MouseMotionMsg{X: x + 4, Y: y + 2})
	if app.connectionHover == nil {
		t.Fatal("moving into the adjacent popover dismissed it")
	}
	w.status.RTT = 520 * time.Millisecond
	app.syncConnectionHover()
	if text := connectionPopoverText(app); !strings.Contains(text, "State        Slow") || !strings.Contains(text, "Reply time   520 ms · Slow") || strings.Contains(text, "Normal") {
		t.Fatalf("open details did not follow slow link: %s", text)
	}
	w.status.State = "reconnecting"
	app.syncConnectionHover()
	if text := connectionPopoverText(app); !strings.Contains(text, "State        Reconnecting") || !strings.Contains(text, "Reply time   520 ms · last sample ") {
		t.Fatalf("reconnecting details dishonest: %s", text)
	}
	app.dispatchKeyPress(tea.KeyPressMsg{Code: 'x', Text: "x"})
	if app.connectionHover != nil || app.composer.input.Value() != "retained draftx" {
		t.Fatal("passive reader took typing or consumed the draft")
	}
}

func TestConnectionDetailsShowDistinctNativeBuilds(t *testing.T) {
	app, w := newConnectionHealthApp(t)
	app.tuiBuildID = "0123456789abcdef"
	w.status.CoreVersion, w.status.CoreBuildID = "v0.8.0-rc.1", "fedcba9876543210"
	app.openConnectionHover(shellheader.ConnectionAction)
	for _, want := range []string{
		"This window  " + buildinfo.Version + " / 0123456789abcdef",
		"Core         v0.8.0-rc.1 / fedcba9876543210",
	} {
		if text := connectionPopoverText(app); !strings.Contains(text, want) {
			t.Fatalf("connection details lost %q:\n%s", want, text)
		}
	}
	w.status.State = "reconnecting"
	app.syncConnectionHover()
	if detail := app.connectionProjection().Detail; !strings.Contains(detail, "Core         v0.8.0-rc.1 / fedcba9876543210 · last connection") {
		t.Fatalf("the last core build was not labelled as such:\n%s", detail)
	}
	w.status.CoreVersion, w.status.CoreBuildID = "", ""
	app.syncConnectionHover()
	if text := connectionPopoverText(app); !strings.Contains(text, "Core         Not known yet") || strings.Contains(text, "v0.8.0-rc.1") || strings.Contains(text, "fedcba9876543210") {
		t.Fatalf("missing core build was fabricated or kept from a different connection:\n%s", text)
	}
}

func TestConnectedConnectionDetailsUsesServerImage(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	runtime.SetBuildID("c0dec0dec0dec0de")
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	shell.app.paintShellFrame()
	shell.app.openConnectionHover(shellheader.ConnectionAction)
	text := connectionPopoverText(shell.app)
	if len(shell.app.tuiBuildID) != 16 {
		t.Fatalf("shell did not identify its native image: %q", shell.app.tuiBuildID)
	}
	for _, want := range []string{
		"This window  " + buildinfo.Version + " / " + shell.app.tuiBuildID,
		"Core         " + buildinfo.Version + " / c0dec0dec0dec0de",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("connected popover omitted %q:\n%s", want, text)
		}
	}
}

func TestConnectionHealthDismissalAndLifetimeBoundaries(t *testing.T) {
	for _, scenario := range []string{"leave", "escape", "outside", "modal", "workspace", "replacement", "capture", "tiny"} {
		t.Run(scenario, func(t *testing.T) {
			app, _ := newConnectionHealthApp(t)
			anchor := app.headerActionRect(shellheader.ConnectionAction)
			app.dispatchMouseMotion(tea.MouseMotionMsg{X: anchor.X + 2, Y: anchor.Y})
			old := app.connectionHover
			if old == nil {
				t.Fatal("hover did not open")
			}
			switch scenario {
			case "leave":
				app.dispatchMouseMotion(tea.MouseMotionMsg{X: app.width - 2, Y: app.height - 3})
			case "escape":
				app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEsc})
			case "outside":
				app.dispatchMouseClick(tea.MouseClickMsg{X: app.width - 2, Y: app.height - 3, Button: tea.MouseLeft})
			case "modal":
				openOverlayFixture(t, app, overlayOutsideFixture{id: ui.OverlayDirtyClose, policy: ui.ModalDialogPolicy()})
				app.syncConnectionHover()
			case "workspace":
				app.beginWorkspaceSwitch()
			case "replacement":
				app.workspaces.switchGen.Add(1)
				app.syncConnectionHover()
			case "capture":
				app.rootHost.CapturePointer(app.chat.screen.ID(), tea.MouseLeft)
				app.dispatchMouseMotion(tea.MouseMotionMsg{X: anchor.X, Y: anchor.Y, Button: tea.MouseLeft})
				app.rootHost.CancelPointerCapture()
			case "tiny":
				app.width, app.height = 18, 8
				app.syncConnectionHover()
			}
			if app.connectionHover != nil || app.overlayHost.IsOpen(ui.OverlayConnectionHealth) || app.composer.input.Value() != "retained draft" {
				t.Fatal("popover outlived its owner/gesture or consumed the draft")
			}
			if cmd := app.handleConnectionHealthAction(connectionpopover.ActionMsg{Screen: old.body, Action: "connections"}); cmd != nil {
				t.Fatal("a stale panel action survived its lifetime")
			}
		})
	}
}

func TestConnectionHealthClickAndKeyboardAccess(t *testing.T) {
	app, _ := newConnectionHealthApp(t)
	focus := app.rootHost.Focused()
	anchor := app.headerActionRect(shellheader.ConnectionAction)
	_, cmd := app.dispatchMouseClick(tea.MouseClickMsg{X: anchor.X + 2, Y: anchor.Y, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	app.dispatchMouseRelease(tea.MouseReleaseMsg{X: anchor.X + 2, Y: anchor.Y, Button: tea.MouseLeft})
	if app.connectionHover == nil {
		t.Fatal("wordmark click did not open details")
	}
	if app.rootHost.Focused() != focus || app.FocusStack.Top() == FocusTree {
		t.Fatal("wordmark click sent keyboard focus to the sidebar below it")
	}
	app.clearConnectionHover()
	runAppCommand(t, app, app.executePaletteCommand("remote.health"))
	if fw := app.windowManager.Focused(); fw == nil || fw.ID != string(ui.OverlayConnectionHealth) {
		t.Fatal("palette details are not keyboard accessible")
	}
	h := app.connectionHover
	runAppCommand(t, app, app.forwardEventToWindowContent(app.windowManager.Focused(), tea.KeyPressMsg{Code: tea.KeyTab}))
	if h.widget.Host().Focused() != connectionpopover.ActionsID {
		t.Fatal("Tab did not reach native actions")
	}
	app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEsc})
	if app.connectionHover != nil || app.composer.input.Value() != "retained draft" {
		t.Fatal("Escape failed to dismiss keyboard details")
	}
	// The wordmark uses painted hit geometry, not a second viewmodel width.
	if got := app.headerScreen.ActionBounds(shellheader.ConnectionAction).W; got <= 5 {
		t.Fatalf("wordmark hit width=%d", got)
	}
}

func TestConnectionHealthRoundTripIsMeasuredNotInvented(t *testing.T) {
	app, w := newConnectionHealthApp(t)
	for _, tc := range []struct {
		rtt  time.Duration
		want string
	}{
		{0, "Not measured yet"},
		{200 * time.Microsecond, "<1 ms · Normal"},
		{38 * time.Millisecond, "38 ms · Normal"},
		{80 * time.Millisecond, "80 ms · A little slow"},
		{250 * time.Millisecond, "250 ms · Slow"},
	} {
		w.status.RTT = tc.rtt
		p := app.connectionProjection()
		if !strings.Contains(p.Detail, "Reply time   "+tc.want+"\n") || strings.Contains(p.Detail, " 0 ms ") {
			t.Fatalf("RTT %s misrepresented: %s", tc.rtt, p.Detail)
		}
	}
}

func TestConnectionHealthSelectionKeepsOwnershipAndCopies(t *testing.T) {
	app, w := newConnectionHealthApp(t)
	anchor := app.headerActionRect(shellheader.ConnectionAction)
	app.dispatchMouseMotion(tea.MouseMotionMsg{X: anchor.X + 2, Y: anchor.Y})
	h := app.connectionHover
	if h == nil {
		t.Fatal("details did not open")
	}
	fw := app.overlayHost.Window(ui.OverlayConnectionHealth)
	_ = connectionPopoverText(app)
	r, _ := h.widget.Host().ScreenRect(connectionpopover.DetailID)
	x, y := fw.Position()
	x, y = x+r.X, y+r.Y
	var copied string
	reader := h.widget.Host().Component(connectionpopover.DetailID).(interface{ SetClipboardCopy(func(string) tea.Cmd) })
	reader.SetClipboardCopy(func(text string) tea.Cmd { copied = text; return nil })
	app.dispatchMouseClick(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	app.dispatchMouseMotion(tea.MouseMotionMsg{X: x + 10, Y: y, Button: tea.MouseLeft})
	w.status.RTT = 520 * time.Millisecond
	app.syncConnectionHover()
	if app.connectionHover != h || !h.widget.Host().HasPointerCapture() {
		t.Fatal("metric refresh interrupted the selection")
	}
	// Release outside the popover keeps the original range and does not
	// become a composer or chat gesture.
	_, cmd := app.dispatchMouseRelease(tea.MouseReleaseMsg{X: app.width - 2, Y: app.height - 2, Button: tea.MouseLeft})
	if cmd != nil || copied != "" || h.widget.Host().HasPointerCapture() || !h.body.HasActiveSelection() {
		t.Fatal("release copied, lost the range or kept capture")
	}
	app.syncConnectionHover()
	if !h.body.HasActiveSelection() {
		t.Fatal("a metric refresh after release lost the selection")
	}
	_, cmd = app.dispatchKeyPress(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	runAppCommand(t, app, cmd)
	if !strings.Contains(copied, "Connection") || app.composer.input.Value() != "retained draft" {
		t.Fatalf("explicit copy = %q", copied)
	}
	app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEsc})
	if app.connectionHover != h || h.body.HasActiveSelection() {
		t.Fatal("Esc must clear the range before closing the connection reader")
	}
	app.syncConnectionHover()
	if text := connectionPopoverText(app); !strings.Contains(text, "520 ms") {
		t.Fatalf("live refresh did not resume after selection: %s", text)
	}
}

func TestConnectionDetailsShowTUIAndCoreUptime(t *testing.T) {
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	h := connectionHealth{
		name: "Local", tuiBuildID: "tui", tuiStarted: now.Add(-65 * time.Minute), now: now,
		status: shellport.RemoteStatus{State: "connected", Carrier: "local", CoreBuildID: "core", CoreStartedAt: now.Add(-51 * time.Hour)},
	}
	detail := h.projection().Detail
	for _, want := range []string{"Open for     1h 5m", "Running for  2d 3h"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("connection details lack %q:\n%s", want, detail)
		}
	}
	h.status = shellport.RemoteStatus{State: "reconnecting", CoreStartedAt: now.Add(-90 * time.Second)}
	if detail := h.projection().Detail; !strings.Contains(detail, "Running for  1m 30s · last connection") {
		t.Fatalf("a lost link must label core uptime as last observed:\n%s", detail)
	}
	h.status = shellport.RemoteStatus{State: "connected"}
	if detail := h.projection().Detail; !strings.Contains(detail, "Running for  Not known yet") {
		t.Fatalf("unknown core start must not invent an uptime:\n%s", detail)
	}
}

func TestRemoteHeaderShowsSignalAndTintOnlyOnRemote(t *testing.T) {
	app, w := newConnectionHealthApp(t)
	for _, nerd := range []bool{true, false} {
		app.Theme.Tree.Config.UseNerdFont = &nerd
		mark := "Remote"
		glyphs := []string{"...", "|..", "||.", "|||"}
		if nerd {
			mark, glyphs = "\uf233", []string{"\U000f08bf", "\U000f08bc", "\U000f08bd", "\U000f08be"}
		}
		w.status.Carrier = "web"
		for level, rtt := range []time.Duration{0, 310 * time.Millisecond, 125 * time.Millisecond, 35 * time.Millisecond} {
			w.status.RTT = rtt
			app.paintShellFrame()
			line := shellBufferRow(app, app.frameTopRow())
			if !strings.Contains(line, ui.IconText(mark, "Crude")) && !strings.Contains(line, mark+" Crude") || !strings.HasSuffix(strings.TrimSpace(line), glyphs[level]) {
				t.Fatalf("RTT %s: remote marker or rightmost signal missing from %q", rtt, line)
			}
		}
		signal := app.headerActionRect(shellheader.ConnectionSignalAction)
		if signal.Empty() || !app.mainSurf.Buffer().Get(signal.X, signal.Y).BG.Equal(app.rootHost.Tokens().Color(ui.ColorRemoteHeaderBg)) {
			t.Fatal("signal was not painted on the remote header tint")
		}
		app.dispatchMouseMotion(tea.MouseMotionMsg{X: signal.X, Y: signal.Y})
		if h := app.connectionHover; h == nil || h.anchor != signal || !strings.Contains(connectionPopoverText(app), "35 ms") {
			t.Fatal("signal hover did not open measured link details")
		}
		app.clearConnectionHover()
		w.status.Carrier = "local"
		app.paintShellFrame()
		if !app.headerActionRect(shellheader.ConnectionSignalAction).Empty() || strings.Contains(shellBufferRow(app, app.frameTopRow()), mark+" Crude") || app.mainSurf.Buffer().Get(signal.X, signal.Y).BG.Equal(app.rootHost.Tokens().Color(ui.ColorRemoteHeaderBg)) {
			t.Fatal("remote chrome survived return to the local core")
		}
	}
}

func TestRemoteHeaderTintStaysCloseToTheThemeBackground(t *testing.T) {
	app, w := newConnectionHealthApp(t)
	w.status.Carrier = "web"
	for _, preset := range []string{"dark", "light"} {
		app.ApplyThemePreset(preset)
		app.paintShellFrame()
		anchor := app.headerActionRect(shellheader.ConnectionAction)
		if anchor.Empty() {
			t.Fatalf("%s has no remote wordmark", preset)
		}
		tint := app.mainSurf.Buffer().Get(anchor.X, anchor.Y).BG
		bg := app.rootHost.Tokens().Color(ui.ColorBg)
		if tint.Equal(bg) {
			t.Fatalf("%s has no visible remote tint", preset)
		}
		for _, d := range []int{int(tint.R) - int(bg.R), int(tint.G) - int(bg.G), int(tint.B) - int(bg.B)} {
			if d < -16 || d > 16 {
				t.Fatalf("%s remote strip overwhelms the shell background: %v on %v", preset, tint, bg)
			}
		}
	}
}
