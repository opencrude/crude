package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/fileicons"
	"crude/tui/screens/activitybar"
	"crude/tui/screens/agentrail"
	"crude/tui/screens/launcher"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace"
)

func TestRailTooltipsStayBesideTheIcon(t *testing.T) {
	app := railApp(t)
	app.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	_ = app.View()
	for _, id := range []ui.ComponentID{activitybar.ScreenID, agentrail.ScreenID} {
		rail, ok := app.rootHost.ScreenRect(id)
		if !ok || rail.Empty() {
			t.Fatalf("rail %s not visible", id)
		}
		anchor := ui.Rect{X: rail.X + 1, Y: rail.Y + 2, W: 1, H: 1}
		app.openTooltip(&tooltipTarget{source: id, text: "Account", anchor: anchor})
		popup := app.overlayHost.Window(ui.OverlayTooltip)
		if popup == nil {
			t.Fatal("no tooltip")
		}
		x, y := popup.Position()
		w, _ := popup.Size()
		want := rail.X + rail.W
		if id == agentrail.ScreenID {
			want = rail.X - w
		}
		lines := strings.Split(tooltipText(app), "\n")
		if i := anchor.Y - y; x != want || i < 0 || i >= len(lines) || !strings.Contains(lines[i], "Account") {
			t.Errorf("%s: tooltip at %d,%d, want text at %d,%d: %q", id, x, y, want, anchor.Y, lines)
		}
		app.hideTooltip()
	}
}

func TestAgentTabUsesItsOwnAccountLogo(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	id := addBackendTestOrchestrator(t, app)
	t.Cleanup(wsOf(app).CloseAllSessions)
	paneJourneySize(app, 140, 30)
	app.switchToAgentView(id)
	sess := app.ws.SessionForAgent(id)
	sess.Settings = &workspace.SessionSettingsState{}
	sess.Settings.Effective.AccountID = "chosen"
	app.activity.agents.accounts = []agentrail.Agent{{ID: "other", Provider: "claude"}, {ID: "chosen", Provider: "chatgpt"}}
	for _, c := range []struct {
		font, private bool
		want          string
	}{{true, false, fileicons.AgentLogo("openai")}, {true, true, fileicons.AgentLogo("openai")}, {false, false, ui.AgentIcon.Nerd}} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = new(true)
		th.Tree.Config.UseCrudeFont = new(c.font)
		app.rootHost.SetTheme(th)
		sess.Incognito = c.private
		status := app.tabStatus(*app.Win.ActiveTab())
		if status.NerdIcon != c.want || status.NerdIcon == "" || (status.Mark == ui.IncognitoIcon.Nerd) != c.private {
			t.Errorf("font=%v private=%v: tab shows %+v, want %q", c.font, c.private, status, c.want)
		}
	}
}

func TestLauncherReservesASquareForTheBrand(t *testing.T) {
	app := newFullTestApp(t)
	for _, proto := range []tea.ImageProtocol{tea.ImageNone, tea.ImageKitty, tea.ImageSixel} {
		app.images.pictures.drawn.graphics = ui.ImageGraphics{Protocol: proto, CellWidth: 11, CellHeight: 19}
		cols := app.brandRoom()
		side := launcher.BrandRows * 19
		if proto == tea.ImageNone && cols != 0 || proto != tea.ImageNone && (cols*11 < side || (cols-1)*11 >= side) {
			t.Errorf("protocol %v reserves %d columns for %d pixels", proto, cols, side)
		}
	}
}
