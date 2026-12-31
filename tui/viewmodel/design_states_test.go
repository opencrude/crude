package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/types/conversation"
)

func TestPaletteHeightFollowsResultsAndKeepsTop(t *testing.T) {
	app, cw := openCommandPaletteForInteractionTest(t, nil)
	list := ui.CommandPaletteList(cw)
	fw := app.overlayHost.Window(ui.OverlayCommandPalette)
	_, top := fw.Position()
	_, full := fw.Size()
	if len(list.Items()) <= full || full != min(28, app.height-6) {
		t.Fatalf("many commands: %d rows for %d items", full, len(list.Items()))
	}
	query := "Application Settings"
	app.dispatchFloatingWindowKey(tea.KeyPressMsg{Code: 'a', Text: query})
	app.View()
	_, y := fw.Position()
	_, short := fw.Size()
	n := len(list.Items())
	if n == 0 || !list.Items()[0].Selectable() || short >= full || short != n+5 || y != top || !strings.Contains(sweepText(app), list.Items()[0].Label) {
		t.Fatalf("%q: %d items, height %d -> %d, top %d -> %d:\n%s", query, n, full, short, top, y, sweepText(app))
	}
	for range query {
		app.dispatchFloatingWindowKey(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	app.View()
	if _, h := fw.Size(); h != full || len(list.Items()) <= full {
		t.Errorf("clearing the query left %d rows for %d items", h, len(list.Items()))
	}
}

func TestDesktopEmptyChatGivesWayToFirstMessage(t *testing.T) {
	app, _ := newRealShellApp(t)
	runAppCommand(t, app, app.launcherNewSession())
	paint := func() string { app.forceFrame(); app.View(); return sweepText(app) }
	const hint = "Ask anything about this workspace."
	if text := paint(); !strings.Contains(text, hint) || strings.Contains(text, "Incognito chat") {
		t.Fatalf("missing empty chat:\n%s", text)
	}
	const prompt = "Check the parser."
	app.appendActiveMessage(conversation.ChatMessage{Role: conversation.RoleUser, Content: prompt})
	if text := paint(); strings.Contains(text, hint) || !strings.Contains(text, prompt) {
		t.Fatalf("first message did not replace the hint:\n%s", text)
	}
}
