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

func TestCrowdedHeaderKeepsWholeCountsAndTargets(t *testing.T) {
	th := theme.DefaultDark()
	screen := New(th)
	host := ui.NewHost(th, screen)
	counts := []Segment{{Text: "* 12345", Action: "changes", Priority: 2}, {Text: "↑9999", Action: "out", Priority: 2}, {Text: "↓12814", Action: "in", Priority: 2}}
	for _, width := range []int{148, 82, 74, 116, 76, 148} {
		left := []Segment{{Text: "Crude"}, {Text: "workspace/deeply/nested/project", Short: "project", Priority: 1, Action: "folder"}, {Text: "@ release/windows/feature/local-history", Short: "@ release…ory", Priority: 2, Action: "branch"}}
		screen.SetProjection(Projection{LeftSegments: append(left, counts...), RightSegments: []Segment{{Text: "Agent", Action: "agent"}}, NavSegments: []Segment{{Text: "←"}, {Text: "→"}}})
		host.Resize(width, 2)
		buf := surface.NewCellBuffer(width, 2)
		host.Paint(buf)
		for _, seg := range counts {
			r := screen.ActionBounds(seg.Action)
			if r.Empty() || r.X+r.W > width {
				t.Fatalf("width %d lost %s: %+v", width, seg.Text, r)
			}
			var text strings.Builder
			for x := r.X; x < r.X+r.W; x++ {
				text.WriteRune(buf.Get(x, r.Y).Char)
			}
			if text.String() != seg.Text {
				t.Fatalf("width %d target %s shows %q", width, seg.Action, text.String())
			}
			for _, x := range []int{r.X, r.X + r.W - 1} {
				result := host.Handle(tea.MouseClickMsg{X: x, Y: r.Y, Button: tea.MouseLeft})
				if result.Cmd == nil || result.Cmd().(ActionMsg).Action != seg.Action {
					t.Fatalf("width %d %s at %d targeted the wrong action", width, seg.Text, x)
				}
				host.Handle(tea.MouseReleaseMsg{X: x, Y: r.Y, Button: tea.MouseLeft})
			}
		}
		if screen.ActionBounds("folder").Empty() || screen.ActionBounds("branch").Empty() || screen.ActionBounds("agent").Empty() {
			t.Fatalf("width %d dropped an identity or agent action", width)
		}
	}
}
