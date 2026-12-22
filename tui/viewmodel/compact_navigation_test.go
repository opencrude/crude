package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/internal/providersim"
	"crude/tui/screens/shellheader"
	"crude/tui/ui"
	"crude/workspace"
)

func TestPhoneWorkspaceNavigation(t *testing.T) {
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	app.registerOverlayHandlers()
	openEditorTabs(t, app, "sample.txt")
	app.View()
	desktop := app.mainPaneBounds()
	for _, size := range []ui.Size{{W: 44, H: 28}, {W: 32, H: 20}, {W: 47, H: 24}} {
		app.Update(tea.WindowSizeMsg{Width: size.W, Height: size.H})
		app.View()
		if app.shellSlotActive(shellActivitySlot) || app.sidebarHostVisible() || app.mainPaneBounds().W != size.W {
			t.Fatalf("%+v: sidebar crowds the editor: %+v", size, app.mainPaneBounds())
		}
		if _, ok := app.footerSegmentRect("phone.save"); !ok {
			t.Fatalf("%+v: Save not mounted", size)
		}
		menu := app.headerScreen.ActionBounds("navigation.open")
		if menu.Empty() {
			t.Fatalf("no Menu at %+v", size)
		}
		icon := strings.TrimSpace(paneJourneyText(app, app.headerActionRect("navigation.open")))
		if icon != "☰" && icon != "\ueb94" || strings.Contains(shellBufferRow(app, menu.Y), "Menu") {
			t.Fatalf("expected only the hamburger at %+v, got %q", size, icon)
		}
		if brand := app.headerScreen.ActionBounds(shellheader.ConnectionAction); brand.X != menu.X+menu.W || !strings.Contains(shellBufferRow(app, menu.Y), icon+" Crude") {
			t.Fatalf("menu and wordmark need one shared gap: %+v %+v %q", menu, brand, shellBufferRow(app, menu.Y))
		}
		rowJourneyClick(t, app, menu.X+1, menu.Y, tea.MouseLeft)
		if !app.drawerOpen() {
			t.Fatal("Menu did not open the drawer")
		}
		settleDrawer(t, app)
		paint := app.View().RenderContent()
		for _, label := range []string{"Files", "Agents", "Settings", "Terminal", "Git", "Errand"} {
			if !strings.Contains(paint, label) {
				t.Fatalf("missing %s: %s", label, paint)
			}
		}
		rowJourneyKey(t, app, tea.KeyEnter)
		if !app.sidebarHostVisible() || app.mainPaneBounds().W != 0 {
			t.Fatalf("%+v: Files and editor must not share the phone: %+v", size, app.mainPaneBounds())
		}
		back := app.headerScreen.ActionBounds("navigation.back")
		if back.Empty() {
			t.Fatal("no Back")
		}
		rowJourneyClick(t, app, back.X+1, back.Y, tea.MouseLeft)
		if app.sidebarHostVisible() || !strings.Contains(app.View().RenderContent(), "sample.txt") {
			t.Fatal("Back lost the editor")
		}
	}
	app.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	app.View()
	if app.mainPaneBounds() != desktop || !app.shellSlotActive(shellActivitySlot) || !app.sidebarHostVisible() {
		t.Fatalf("desktop layout not restored: %+v, want %+v", app.mainPaneBounds(), desktop)
	}
}

func TestPhoneComposerUsesDraftReceipt(t *testing.T) {
	t.Run("mouse", func(t *testing.T) { checkCompactDraft(t, false) })
	t.Run("touch", func(t *testing.T) { checkCompactDraft(t, true) })
}

func checkCompactDraft(t *testing.T, touch bool) {
	server := simulatedChat(t, simulatedAnswer("PHONE REPLY"))
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat), func(w *workspace.Workspace) { restrictFixture(t, w) })
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	id := remoteJourneyCreate(t, shell)
	app := shell.app
	app.Update(tea.WindowSizeMsg{Width: 44, Height: 28})
	app.setFocusInput()
	if touch {
		hostOnBrowser(t, app)
		useFinger(t, app, true)
		y := app.composer.rect.Y
		paint := shellBufferRow(app, y) + "\n" + shellBufferRow(app, y+1) + "\n" + shellBufferRow(app, y+2)
		if !strings.Contains(paint, "Message ") || strings.Contains(paint, "Enter to send") || !strings.Contains(paint, "╭") || !strings.Contains(paint, "╯") {
			t.Fatalf("empty phone composer lacks a field or recipient: %s", paint)
		}
		if _, found := app.footerSegmentRect("phone.send"); found {
			t.Fatal("Send is still in navigation")
		}
		app.composer.input.SetInput(strings.Repeat("wide draft ", 20))
		for _, size := range []struct{ h, dock int }{{20, 2}, {45, 3}} {
			h := size.h
			app.Update(tea.WindowSizeMsg{Width: 44, Height: h})
			app.View()
			r := app.composer.rect
			if r.X != 1 || r.W != 42 || r.Y+r.H != h-size.dock || r.H < 3 || app.composer.input.Value() != strings.Repeat("wide draft ", 20) {
				t.Fatalf("resized draft at %d: %+v", h, r)
			}
		}
	}
	app.composer.input.SetInput("Old text")
	old := app.compactPrimary()
	app.composer.input.SetInput("Phone message")
	app.View()
	if old.Action != "phone.send" || app.runCompactAction(old.Action, old.TargetID) != nil || app.composer.input.Value() != "Phone message" {
		t.Fatal("stale press submitted a new draft")
	}
	send, ok := app.footerSegmentRect("phone.send")
	if touch {
		draft := app.composer.rect
		controls := app.composer.screen.Children()
		if len(controls) != 1 {
			t.Fatalf("draft actions %d: %s", len(controls), app.View().RenderContent())
		}
		send, ok = app.rootHost.ScreenRect(controls[0].ID())
		if !ok || send.Y != draft.Y || send.H != 3 || send.W < 5 || send.X+send.W >= draft.X+draft.W || !strings.Contains(shellBufferRow(app, send.Y+1), "Send") {
			t.Fatalf("Send %+v outside draft %+v: %s", send, draft, app.View().RenderContent())
		}
		rowJourneyClick(t, app, send.X-1, send.Y+1, tea.MouseLeft)
		if app.composer.input.Value() != "Phone message" || app.ws.AgentTurnActive(id) {
			t.Fatal("a tap beside Send submitted the draft")
		}
	}
	if !ok {
		t.Fatalf("no Send: %s", app.View().RenderContent())
	}
	rowJourneyClick(t, app, send.X+1, send.Y, tea.MouseLeft)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return !app.ws.AgentTurnActive(id) && app.composer.input.Value() == "" && strings.Contains(app.View().RenderContent(), "PHONE REPLY")
	})
}

func TestDesktopSendUsesCurrentDraft(t *testing.T) {
	server := simulatedChat(t, simulatedAnswer("DESKTOP REPLY"))
	rt := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat), func(w *workspace.Workspace) { restrictFixture(t, w) })
	shell := newRemoteJourneyShell(t, rt, t.TempDir())
	id := remoteJourneyCreate(t, shell)
	app := shell.app
	app.setFocusInput()
	app.composer.input.SetInput("Old text")
	old := app.compactPrimary()
	app.composer.input.SetInput("Desktop message")
	app.View()
	if app.runCompactAction(old.Action, old.TargetID) != nil || app.composer.input.Value() != "Desktop message" {
		t.Fatal("stale Send changed a newer draft")
	}
	controls := app.composer.screen.Children()
	if len(controls) != 1 || controls[0].Semantics().Label != "Send" {
		t.Fatal("desktop send not available")
	}
	r, ok := app.rootHost.ScreenRect(controls[0].ID())
	if !ok || r.Empty() {
		t.Fatal("send outside composer")
	}
	rowJourneyClick(t, app, r.X+1, r.Y, tea.MouseLeft)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return !app.ws.AgentTurnActive(id) && app.composer.input.Value() == "" && strings.Contains(app.View().RenderContent(), "DESKTOP REPLY")
	})
}
