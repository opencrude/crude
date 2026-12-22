package statusoverview

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/statuscenter"
)

// A notice exposes its actions in place. A refresh during a click must not
// redirect the command to a newer notice or drop the original owner.
func TestDockedItemActionsAreCommandRows(t *testing.T) {
	projection := testProjection()
	projection = append([]Item{{ID: "lsp:lua", Label: "lua-language-server", Lines: []DetailLine{{Label: "Error", Value: "not installed"}},
		Actions: []statuscenter.Action{{ID: "lsp:restart", Label: "Retry", Enabled: true}, {ID: "lsp:hidden", Label: "Hidden", Enabled: false}}}}, projection...)
	screen := NewDocked(theme.DefaultDark(), projection)
	host := ui.NewHost(theme.DefaultDark(), screen)
	host.Resize(80, 16)
	host.Layout()
	host.Focus(ListID)
	if !screen.Select("lsp:lua") {
		t.Fatal("item missing")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	host.Layout()
	buf := surface.NewCellBuffer(80, 16)
	host.Paint(buf)
	retryY := -1
	for y := range 16 {
		row := PlainRow(buf, y, 80)
		if strings.Contains(row, "[ Retry ]") {
			retryY = y
		}
		if strings.Contains(row, "Hidden") {
			t.Fatalf("disabled action painted: %q", row)
		}
	}
	if retryY < 0 {
		t.Fatal("expanded item did not offer its action")
	}
	click := host.Handle(tea.MouseClickMsg{X: 10, Y: retryY, Button: tea.MouseLeft})
	if click.Cmd == nil {
		t.Fatal("clicking the action row did nothing")
	}
	screen.SetItems(nil)
	if msg, ok := click.Cmd().(NavigateMsg); !ok || msg.Action != "lsp:restart" || msg.Item.ID != "lsp:lua" {
		t.Fatalf("clicked action row sent %+v", click.Cmd())
	}
	screen.SetItems(projection)
	screen.Select("lsp:lua")
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if result.Cmd == nil {
		t.Fatal("Enter on the action row did nothing")
	}
	if msg, ok := result.Cmd().(NavigateMsg); !ok || msg.Action != "lsp:restart" || msg.Item.ID != "lsp:lua" {
		t.Fatalf("action row sent %+v", result.Cmd())
	}
}
