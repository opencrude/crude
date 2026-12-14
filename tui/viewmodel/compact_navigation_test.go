package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/internal/providersim"
	"crude/tui/screens/shellfooter"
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
		rowJourneyClick(t, app, menu.X+1, menu.Y, tea.MouseLeft)
		if app.LastContextMenu == nil {
			t.Fatal("Menu did not open")
		}
		paint := app.View().RenderContent()
		for _, label := range []string{"Files", "Agents", "Settings", "Terminal", "Git", "Open tabs"} {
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
	server := simulatedChat(t, simulatedAnswer("PHONE REPLY"))
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat), func(w *workspace.Workspace) { restrictFixture(t, w) })
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	id := remoteJourneyCreate(t, shell)
	app := shell.app
	app.Update(tea.WindowSizeMsg{Width: 44, Height: 28})
	app.setFocusInput()
	app.composer.input.SetInput("Old text")
	old := app.compactPrimary()
	app.composer.input.SetInput("Phone message")
	app.View()
	if old.Action != "phone.send" || app.runCompactAction(shellfooter.ActionMsg{Action: old.Action, TargetID: old.TargetID}) != nil || app.composer.input.Value() != "Phone message" {
		t.Fatal("stale press submitted a new draft")
	}
	send, ok := app.footerSegmentRect("phone.send")
	if !ok {
		t.Fatalf("no Send: %s", app.View().RenderContent())
	}
	rowJourneyClick(t, app, send.X+1, send.Y, tea.MouseLeft)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return !app.ws.AgentTurnActive(id) && app.composer.input.Value() == "" && strings.Contains(app.View().RenderContent(), "PHONE REPLY")
	})
}
