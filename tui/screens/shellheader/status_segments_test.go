package shellheader

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func TestStatusSegmentsKeepCriticalAndActionableAtNarrowWidth(t *testing.T) {
	screen := New(theme.DefaultDark())
	screen.SetProjection(Projection{
		LeftSegments: []Segment{{Text: "crude", Role: ui.ColorAccent}},
		RightSegments: []Segment{
			{Text: "Waiting 8s", Role: ui.ColorFg, Action: "agent.details", Priority: 1},
			{Text: "Context 11%", Role: ui.ColorMuted, Priority: 4},
			{Text: "IDE: LSP failed", Role: ui.ColorError, Action: "workspace", Priority: 0},
			{Text: "Help", Role: ui.ColorMuted, Action: "help", Priority: 2},
		},
	})
	host := ui.NewHost(theme.DefaultDark(), screen)
	host.Resize(50, 2)
	buf := surface.NewCellBuffer(50, 2)
	host.Paint(buf)
	var line strings.Builder
	for x := range 50 {
		line.WriteRune(buf.Get(x, 0).Char)
	}
	if !strings.Contains(line.String(), "LSP failed") || !strings.Contains(line.String(), "Waiting") {
		t.Fatalf("narrow header hid critical context: %q", line.String())
	}
	hit := screen.ActionBounds("workspace")
	if hit.Empty() {
		t.Fatal("critical segment had no mounted control")
	}
	host.Handle(tea.MouseMotionMsg{X: hit.X, Y: hit.Y})
	host.Paint(buf)
	if !buf.Get(hit.X, hit.Y).BG.Equal(ui.NewTokenSet(theme.DefaultDark()).Color(ui.ColorHover)) {
		t.Fatal("header action did not display the shared hover state")
	}
	result := host.Handle(tea.MouseClickMsg{X: hit.X, Y: hit.Y, Button: tea.MouseLeft})
	if result.Cmd == nil {
		t.Fatal("critical segment was not clickable")
	}
	if msg, ok := result.Cmd().(ActionMsg); !ok || msg.Action != "workspace" {
		t.Fatalf("action=%#v", result.Cmd())
	}
	key := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if key.Cmd == nil || key.Cmd().(ActionMsg).Action != "workspace" {
		t.Fatal("the focused header action did not activate from the keyboard")
	}
}

func TestHeaderSharesUnusedSpaceWithGitCounts(t *testing.T) {
	th := theme.DefaultDark()
	screen := New(th)
	screen.SetProjection(Projection{LeftSegments: []Segment{{Text: "Crude"}, {Text: "@ capture-review"}, {Text: "Edit 1"}, {Text: "↑1", Action: "out"}, {Text: "↓30", Action: "in"}}, RightSegments: []Segment{{Text: "Agent", Action: "agent"}}})
	host := ui.NewHost(th, screen)
	host.Resize(110, 2)
	host.Paint(surface.NewCellBuffer(110, 2))
	for _, id := range []string{"in", "out", "agent"} {
		if screen.ActionBounds(id).Empty() {
			t.Fatalf("missing %s", id)
		}
	}
}
