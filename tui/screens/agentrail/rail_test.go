package agentrail

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/fileicons"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func mountRail(t *testing.T, font bool, height int, agents ...Agent) (*Screen, *ui.Host) {
	t.Helper()
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont, th.Tree.Config.UseCrudeFont = new(font), new(font)
	s := New(ui.NewTokenSet(th))
	s.SetAgents(agents)
	host := ui.NewHost(th, s)
	host.Resize(Width, height)
	host.Layout()
	return s, host
}

func railRow(host *ui.Host, height, row int) string {
	buf := surface.NewCellBuffer(Width, height)
	host.Paint(buf)
	text := ""
	for x := range Width {
		if c := buf.Get(x, row); c.Char > ' ' {
			text += string(c.Char)
		}
	}
	return text
}

var fourAgents = []Agent{
	{ID: "a", Provider: "claude-acp", Name: "Work", Note: "5 hours 40%"}, {ID: "b", Provider: "acp-kimi-code", Name: "Kimi"},
	{ID: "c", Provider: "chatgpt", Name: "Codex"}, {ID: "d", Provider: "my-own", Name: "local model"},
}

func TestClickOnALogoStartsItsAccount(t *testing.T) {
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
			if result.Action == nil || result.Action.ID != ActionStart || result.Action.Payload != agent.ID {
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
	if agent, ok := s.AgentAt(3); !ok || agent.ID != "b" {
		t.Fatalf("row 3 is %+v", agent)
	}
	if _, ok := s.AgentAt(4); ok {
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
	host.Paint(surface.NewCellBuffer(Width, 20))
	if text, _, ok := s.buttons[0].Tooltip(); !ok || text != "New agent · Work · 5 hours 40%" {
		t.Fatalf("the tooltip is %q, %v", text, ok)
	}
}
