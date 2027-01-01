package agentrail

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/fileicons"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

const testWidth = 5

func mountRail(t *testing.T, font bool, height int, agents ...Agent) (*Screen, *ui.Host) {
	t.Helper()
	th := theme.DefaultDark()
	th.Shapes = theme.RasterCurves
	th.Tree.Config.UseNerdFont, th.Tree.Config.UseCrudeFont = new(font), new(font)
	s := New(ui.NewTokenSet(th))
	s.SetAgents(agents)
	host := ui.NewHost(th, s)
	host.Resize(testWidth, height)
	host.Layout()
	return s, host
}

func railRow(host *ui.Host, height, row int) string {
	buf := surface.NewCellBuffer(testWidth, height)
	host.Paint(buf)
	text := ""
	for x := range testWidth {
		if c := buf.Get(x, row); c.Char > ' ' {
			text += string(c.Char)
		}
	}
	return text
}

var fourAgents = []Agent{
	{ID: "a", Provider: "claude-acp", Name: "Work", Note: "5 hours 40%", Program: true}, {ID: "b", Provider: "acp-kimi-code", Name: "Kimi", Program: true},
	{ID: "c", Provider: "chatgpt", Name: "Codex"}, {ID: "d", Provider: "my-own", Name: "local model"},
}

// A program starts an agent. An account opens its usage.
func TestClickOnALogoStartsItsProgram(t *testing.T) {
	_, host := mountRail(t, true, 20, fourAgents...)
	for i, agent := range fourAgents {
		want := fileicons.AgentLogo(agent.Provider)
		if want == "" {
			want = ui.AgentIcon.Nerd // no logo: the robot, on the axis of the logos
		}
		if got := railRow(host, 20, i*ui.RailStride); got != want {
			t.Errorf("%s shows %q, want %q", agent.Name, got, want)
		}
		// Both rows of a button are its target.
		for row := range ui.RailStride {
			result := host.Handle(tea.MouseClickMsg{X: 1, Y: i*ui.RailStride + row, Button: tea.MouseLeft})
			if release := host.Handle(tea.MouseReleaseMsg{X: 1, Y: i*ui.RailStride + row, Button: tea.MouseLeft}); result.Action == nil {
				result = release
			}
			action := ActionOpen
			if agent.Program {
				action = ActionStart
			}
			if result.Action == nil || result.Action.ID != action || result.Action.Payload != agent.ID {
				t.Fatalf("%s row %d ran %+v", agent.Name, row, result.Action)
			}
		}
	}
}

func TestLowRailOffersTheRest(t *testing.T) {
	s, host := mountRail(t, true, 5, fourAgents...)
	if got := railRow(host, 5, 4); got != "…" {
		t.Fatalf("the last row shows %q", got)
	}
	if agents := s.AgentsAt(3); len(agents) != 1 || agents[0].ID != "b" {
		t.Fatalf("row 3 is %+v", agents)
	}
	if s.AgentsAt(4) != nil {
		t.Fatal("the button for the rest is an account")
	}
}

func TestRailNeedsNoFont(t *testing.T) {
	_, host := mountRail(t, false, 20, fourAgents...)
	for i, want := range []string{"W", "K", "C", "L"} {
		if got := railRow(host, 20, i*ui.RailStride); got != want {
			t.Errorf("row %d shows %q, want %q", i, got, want)
		}
	}
}

func TestTooltipSaysTheAccountAndItsPlan(t *testing.T) {
	s, host := mountRail(t, true, 20, fourAgents...)
	host.Handle(tea.MouseMotionMsg{X: 1, Y: 0})
	host.Paint(surface.NewCellBuffer(testWidth, 20))
	if text, _, ok := s.buttons[0].Tooltip(); !ok || text != "New chat · Work · 5 hours 40%" {
		t.Fatalf("the tooltip is %q, %v", text, ok)
	}
}

// Two accounts of one service have one logo. A click opens its menu, with the
// account used last first, and never starts an agent.
func TestAccountsOfOneServiceShareTheirLogo(t *testing.T) {
	s, host := mountRail(t, true, 20,
		Agent{ID: "home", Provider: "chatgpt", Name: "Home", Used: 1, Note: "Weekly 90%"},
		Agent{ID: "claude", Provider: "claude-acp", Name: "Claude"},
		Agent{ID: "work", Provider: "chatgpt", Name: "Work", Used: 2, Note: "Weekly 40%"},
		Agent{ID: "x", Provider: "own-1", Name: "Server one"}, Agent{ID: "y", Provider: "own-2", Name: "Server two"})
	if got := len(s.Children()); got != 4 {
		t.Fatalf("%d logos, want one for each service and one for each own server", got)
	}
	result := host.Handle(tea.MouseClickMsg{X: 1, Y: 0, Button: tea.MouseLeft})
	if release := host.Handle(tea.MouseReleaseMsg{X: 1, Y: 0, Button: tea.MouseLeft}); result.Action == nil {
		result = release
	}
	if result.Action == nil || result.Action.ID != ActionOpen || result.Action.Payload != "work" {
		t.Fatalf("the click ran %+v", result.Action)
	}
	if agents := s.AgentsAt(0); len(agents) != 2 || agents[0].ID != "work" || agents[1].ID != "home" {
		t.Fatalf("the logo has %+v", agents)
	}
	if text, _, _ := s.buttons[0].Tooltip(); text != "Work · Weekly 40%\nHome · Weekly 90%" {
		t.Fatalf("the tooltip is %q", text)
	}
}

// The line below a logo shows what is left of the plan. An account that reports
// none has no line, and a low plan warns.
func TestPlanLineBelowTheLogo(t *testing.T) {
	for _, test := range []struct {
		agent Agent
		cells int
		role  ui.SemanticColor
	}{
		{Agent{ID: "a", Provider: "chatgpt"}, 0, 0},
		{Agent{ID: "a", Provider: "chatgpt", Metered: true, Left: 100}, 2, ui.ColorMuted},
		{Agent{ID: "a", Provider: "chatgpt", Metered: true, Left: 15}, 2, 0},
		{Agent{ID: "a", Provider: "chatgpt", Metered: true}, 2, ui.ColorError},
	} {
		s, host := mountRail(t, true, 20, test.agent)
		buf := surface.NewCellBuffer(testWidth, 20)
		host.Paint(buf)
		cells := 0
		for x := range testWidth {
			c := buf.Get(x, 1)
			if c.Char != fileicons.MeterCell(0) && c.Char != fileicons.MeterCell(1) {
				continue
			}
			cells++
			if test.role != 0 && !c.FG.Equal(s.tokens.Color(test.role)) {
				t.Errorf("%+v: cell %d has %v", test.agent, x, c.FG)
			}
		}
		if cells != test.cells {
			t.Errorf("%+v: %d cells, want %d", test.agent, cells, test.cells)
		}
	}
}

// The terminal keeps a column free at its right edge, or the rail does. The
// logos have the margin of the icons at the left edge in both.
func TestRailKeepsTheMarginOfTheLeftEdge(t *testing.T) {
	for gutter, want := range map[int]int{0: 5, 1: 4, 2: 4} {
		if got := Width(gutter); got != want {
			t.Errorf("a gutter of %d gives %d columns, want %d", gutter, got, want)
		}
	}
}

func TestRightRailMirrorsLeftIconColumn(t *testing.T) {
	for _, gutter := range []int{0, 1} {
		for _, nerd := range []bool{false, true} {
			s, host := mountRail(t, nerd, 8, Agent{ID: "a", Name: "Code", Provider: "chatgpt", Metered: true, Left: 75})
			s.SetDetails(false)
			width := Width(gutter)
			host.Resize(width, 8)
			host.MarkLayout()
			buf := surface.NewCellBuffer(width, 8)
			host.Paint(buf)
			for _, y := range []int{0, ui.RailStride, ui.RailStride + 1} {
				start := 0
				for start < width && buf.Get(start, y).Char <= ' ' {
					start++
				}
				if start != ui.RailIconColumn || width-start-1+gutter != ui.RailIconColumn {
					t.Fatalf("gutter %d, icons %v, row %d: first cell %d of %d", gutter, nerd, y, start, width)
				}
			}
		}
	}
}
