package activitybar

import (
	"slices"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func mountRail(s *Screen, width, height int) *ui.Host {
	host := ui.NewHost(s.th, s)
	host.Resize(width, height)
	host.Layout()
	return host
}

func TestActivityBandsUseMountedHitTargets(t *testing.T) {
	s := New(theme.DefaultDark())
	host := mountRail(s, Width, (len(views)+2)*RowStride)
	for i, want := range views {
		for dy := range RowStride {
			y := i*RowStride + dy
			if got := host.HitTest(iconCol, y); got != s.buttons[want].ID() {
				t.Fatalf("row %d hit %q, want %s", y, got, want.Label())
			}
			if v, ok := s.ViewAt(y); !ok || v != want {
				t.Fatalf("context menu row %d diverged from the button: %v", y, v)
			}
		}
	}
	if _, ok := s.ViewAt(len(views) * RowStride); ok {
		t.Fatal("passive gap below the destinations became a target")
	}
}

func TestClickEmitsSelect(t *testing.T) {
	s := New(theme.DefaultDark())
	host := mountRail(s, Width, 20)
	res := host.Handle(tea.MouseClickMsg{X: iconCol, Y: 2 * RowStride, Button: tea.MouseLeft})
	if !res.Handled || res.Action == nil || res.Action.ID != ActionSelect {
		t.Fatalf("result=%+v", res)
	}
	view, ok := res.Action.Payload.(View)
	if !ok || view != ViewWorkspaces {
		t.Fatalf("payload=%v", res.Action.Payload)
	}
}

func TestWorkspaceSwitcherRemainsBelowAgentsInEveryProjection(t *testing.T) {
	for _, ids := range [][]string{{"files", "agents", "skills", "mcp"}, {"mcp", "agents", "files"}, {"skills"}, {"workspaces", "files", "agents"}, {}} {
		s := New(theme.DefaultDark())
		s.SetOrder(ids)
		want := 0
		count := 0
		for i, v := range s.order {
			if v == ViewAgents {
				want = i + 1
			}
			if v == ViewWorkspaces {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("%v switcher count=%d", ids, count)
		}
		if want > 0 && s.order[want] != ViewWorkspaces {
			t.Fatalf("%v misplaced switcher: %v", ids, s.order)
		}
	}
}

func TestConnectionsGlobeIsFourthAndStaysBesideWorkspaces(t *testing.T) {
	want := []View{ViewFiles, ViewAgents, ViewWorkspaces, ViewRemotes, ViewSettings}
	if got := Views(); !slices.Equal(got, want) {
		t.Fatalf("default rail=%v, want %v", got, want)
	}
	for _, ids := range [][]string{
		{"files", "agents", "workspaces", "skills", "mcp"},
		{"files", "agents", "workspaces", "skills", "mcp", "remotes"},
		{"remotes", "files", "agents", "skills", "mcp"},
	} {
		s := New(theme.DefaultDark())
		s.SetOrder(ids)
		if !slices.Equal(s.order, want[:len(want)-1]) {
			t.Fatalf("stored order %v projects to %v, want %v", ids, s.order, want[:len(want)-1])
		}
		for _, height := range []int{24, 18} {
			host := mountRail(s, Width, height)
			buf := surface.NewCellBuffer(Width, height)
			host.Paint(buf)
			if got := buf.Get(iconCol, 3*RowStride).Char; got != []rune(ViewRemotes.Icon(s.tokens))[0] {
				t.Fatalf("height=%d fourth icon=%q, want Connections", height, got)
			}
			for dy := range RowStride {
				res := host.Handle(tea.MouseClickMsg{X: iconCol, Y: 3*RowStride + dy, Button: tea.MouseLeft})
				if res.Action == nil || res.Action.Payload != ViewRemotes {
					t.Fatalf("fourth-band click selects another destination: %+v", res)
				}
			}
		}
	}
	for _, ids := range [][]string{{"files", "skills"}, {"skills"}, {}} {
		s := New(theme.DefaultDark())
		s.SetOrder(ids)
		index := slices.Index(s.order, ViewWorkspaces)
		if index < 0 || s.order[index+1] != ViewRemotes || slices.Index(s.order[index+2:], ViewRemotes) >= 0 {
			t.Fatalf("primary navigation is missing, duplicated or separated: %v", s.order)
		}
	}
}

// The icons stand in one column at one distance from the first row of the rail
// to its last row. Only the ink shows the open and the hovered entry.
func TestEntriesHaveOneShape(t *testing.T) {
	for _, nerd := range []bool{true, false} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = &nerd
		s := New(th)
		s.SetActive(ViewFiles)
		s.SetErrand(Errand{Label: "Workspace Errand", Ink: ui.ColorAccent2})
		const height = 21
		host := mountRail(s, Width, height)
		host.Handle(tea.MouseMotionMsg{X: 0, Y: 2*RowStride + 1})
		buf := surface.NewCellBuffer(Width, height)
		host.Paint(buf)
		behind := s.tokens.Color(ui.ColorBg)
		want := map[int]rune{height - 1: []rune(ViewSettings.Icon(s.tokens))[0], height - 1 - RowStride: []rune(s.tokens.ErrandMark(false))[0]}
		for i, v := range views {
			want[i*RowStride] = []rune(v.Icon(s.tokens))[0]
		}
		for y := range height {
			for x := range Width {
				c, icon := buf.Get(x, y), want[y]
				switch {
				case !c.BG.Equal(behind):
					t.Fatalf("nerd=%t: the rail has a fill at %d,%d", nerd, x, y)
				case x == ruleCol:
					if c.Char != '│' || host.HitTest(x, y) != ScreenID {
						t.Fatalf("row %d: the border is not outside the buttons: %+v", y, c)
					}
				case x == iconCol && icon != 0:
					if c.Char != icon {
						t.Fatalf("nerd=%t row %d = %q, want %q", nerd, y, c.Char, icon)
					}
				case c.Char != ' ' && c.Char != 0:
					t.Fatalf("nerd=%t: %q stands beside the icons at %d,%d", nerd, c.Char, x, y)
				}
			}
		}
		for i, role := range []ui.SemanticColor{ui.ColorAccent, ui.ColorMuted, ui.ColorFg, ui.ColorMuted} {
			if got := buf.Get(iconCol, i*RowStride).FG; !got.Equal(s.tokens.Color(role)) {
				t.Fatalf("nerd=%t %s has ink %v, want %v", nerd, views[i].Label(), got, s.tokens.Color(role))
			}
		}
	}
}

func TestAccentTracksPanelVisibility(t *testing.T) {
	s := New(theme.DefaultDark())
	s.SetActive(ViewFiles)
	host := mountRail(s, Width, len(views)*RowStride)
	for _, open := range []bool{true, false, true} {
		s.SetPanelOpen(open)
		host.MarkLayout()
		buf := surface.NewCellBuffer(Width, len(views)*RowStride)
		host.Paint(buf)
		icon := buf.Get(iconCol, 0)
		if accent := icon.FG.Equal(s.tokens.Color(ui.ColorAccent)); accent != open {
			t.Fatalf("panel open=%t, accent=%t", open, accent)
		}
		if icon.Char == ' ' || icon.FG.Equal(s.tokens.Color(ui.ColorMuted)) {
			t.Fatal("the icon of the current view is not visible")
		}
	}
}

func TestHoverPaintsOnlyWhileHostHoversRail(t *testing.T) {
	s := New(theme.DefaultDark())
	host := mountRail(s, Width, 20)
	host.Handle(tea.MouseMotionMsg{X: iconCol, Y: RowStride + 1})
	if host.Hovered() != s.buttons[ViewAgents].ID() {
		t.Fatal("Host did not hover the agent control")
	}
	ink := func() cell.Color {
		buf := surface.NewCellBuffer(Width, 20)
		host.Paint(buf)
		return buf.Get(iconCol, RowStride).FG
	}
	if !ink().Equal(s.tokens.Color(ui.ColorFg)) {
		t.Fatal("the icon under the pointer is not brighter")
	}
	host.Handle(tea.MouseMotionMsg{X: ruleCol, Y: RowStride + 1})
	if !ink().Equal(s.tokens.Color(ui.ColorMuted)) {
		t.Fatal("stale hover must not paint after the pointer left the rail")
	}
}

func TestChatsUsesTheChatIconNotTheAgentIcon(t *testing.T) {
	for _, crude := range []bool{false, true} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = new(true)
		th.Tree.Config.UseCrudeFont = &crude
		tokens := ui.NewTokenSet(th)
		if got := ViewAgents.Icon(tokens); got != tokens.ChatIcon().Nerd || got == ui.AgentIcon.Nerd || got == "" {
			t.Fatalf("Crude font=%v: chat icon %q", crude, got)
		}
	}
}

// The rail shows icons and nothing beside them: a number has no room there. The
// count stays with the entry for the drawer of a phone, which writes it out.
func TestRailShowsNoCounts(t *testing.T) {
	s := New(theme.DefaultDark())
	host := mountRail(s, Width, 24)
	quiet, counted := surface.NewCellBuffer(Width, 24), surface.NewCellBuffer(Width, 24)
	host.Paint(quiet)
	s.SetBadge(ViewAgents, 42)
	host.MarkLayout()
	host.Paint(counted)
	for y := range 24 {
		for x := range Width {
			if quiet.Get(x, y) != counted.Get(x, y) {
				t.Fatalf("the count painted %q at %d,%d", counted.Get(x, y).Char, x, y)
			}
		}
	}
	if s.BadgeCount(ViewAgents) != 42 {
		t.Fatal("the rail lost the count")
	}
}

func TestSettingsGearPaintsAtBottom(t *testing.T) {
	th := theme.DefaultDark()
	s := New(th)
	h := len(views)*RowStride + RowStride + 2
	host := mountRail(s, Width, h)
	buf := surface.NewCellBuffer(Width, h)
	host.Paint(buf)

	y := h - 1
	want := []rune(SettingsIcon(s.tokens.NerdFont()))[0]
	if got := buf.Get(iconCol, y).Char; got != want {
		t.Fatalf("settings glyph at row %d = %q want %q", y, got, want)
	}
	if !buf.Get(iconCol, y).BG.Equal(s.tokens.Color(ui.ColorBg)) {
		t.Fatal("Settings has the tile of the open view")
	}
	// Destination icons stay at the top of the rail.
	if got := buf.Get(iconCol, 0).Char; got == want {
		t.Fatal("settings gear must not replace the Files icon")
	}
}

func TestClickSettingsEmitsAction(t *testing.T) {
	s := New(theme.DefaultDark())
	h := len(views)*RowStride + RowStride + 4
	host := mountRail(s, Width, h)
	res := host.Handle(tea.MouseClickMsg{X: iconCol, Y: settingsBandTop(h), Button: tea.MouseLeft})
	if !res.Handled || res.Action == nil || res.Action.ID != ActionSelect || res.Action.Payload != ViewSettings {
		t.Fatalf("result=%+v", res)
	}
}

func TestShortRailKeepsSettingsAndOverflow(t *testing.T) {
	s := New(theme.DefaultDark())
	h := len(views) * RowStride
	host := mountRail(s, Width, h)
	if !SettingsAt(h-1, h) {
		t.Fatal("short rail must keep Settings reachable")
	}
	res := host.Handle(tea.MouseClickMsg{X: iconCol, Y: h - 1, Button: tea.MouseLeft})
	if res.Action == nil || res.Action.ID != ActionSelect || res.Action.Payload != ViewSettings {
		t.Fatal("bottom band must activate Settings")
	}
	res = host.Handle(tea.MouseClickMsg{X: iconCol, Y: s.visibleCount(h) * RowStride, Button: tea.MouseLeft})
	if res.Action == nil || res.Action.ID != ActionOverflow {
		t.Fatal("hidden destinations must remain reachable through More")
	}
	for _, view := range Views() {
		if view.Label() == "Terminals" {
			t.Fatal("terminals must not appear in the rail")
		}
	}
}

func TestRailSwitchesWithTheHostFont(t *testing.T) {
	s := New(theme.DefaultDark())
	h := mountRail(s, Width, 20)
	for _, nerd := range []bool{false, true, false} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = &nerd
		h.SetTheme(th)
		h.Layout()
		buf := surface.NewCellBuffer(Width, 20)
		h.Paint(buf)
		for i, v := range Views() {
			y := i * RowStride
			if v == ViewSettings {
				y = 19
			}
			want := rune("FCWRS"[i])
			if nerd {
				want = []rune(v.Icon(s.tokens))[0]
				if v == ViewSettings {
					want = '\uf013' // filled nf-fa-gear, like the folder and briefcase
				}
			}
			if got := buf.Get(iconCol, y).Char; got != want {
				t.Fatalf("nerd=%t %s=%q want %q", nerd, v.Label(), got, want)
			}
		}
	}
}

// Errand has the drop of Crude, which empties while it works, and below it the
// line of its plan on the row before Settings. In Crude's own font the drop is
// two cells wide, on the axis of the other icons.
func TestErrandShowsItsPlanBelowTheDrop(t *testing.T) {
	const height = 21
	for _, crude := range []bool{false, true} {
		th := theme.DefaultDark()
		th.Shapes = theme.RasterCurves
		th.Tree.Config.UseNerdFont, th.Tree.Config.UseCrudeFont = new(true), &crude
		s := New(th)
		s.SetErrand(Errand{Label: "Workspace Errand", Ink: ui.ColorAccent2, Working: true, Left: 50, Metered: true})
		host := mountRail(s, Width, height)
		paint := func(frame int) (icon string, line [2]cell.Cell) {
			host.SetFrame(frame)
			buf := surface.NewCellBuffer(Width, height)
			host.Paint(buf)
			row := height - 1 - RowStride
			for x := iconCol; x < ruleCol && buf.Get(x, row).Char != ' '; x++ {
				icon += string(buf.Get(x, row).Char)
			}
			return icon, [2]cell.Cell{buf.Get(iconCol, row+1), buf.Get(iconCol+1, row+1)}
		}
		full, line := paint(ui.ActivityBlinkPhaseMillis / 2)
		empty, _ := paint(ui.ActivityBlinkPhaseMillis + 1)
		if full != s.tokens.ErrandMark(false) || empty != s.tokens.ErrandMark(true) || full == empty {
			t.Fatalf("crude=%t: Errand paints %q and %q", crude, full, empty)
		}
		halves := [2]rune{'▔', '▔'}
		if crude {
			halves = [2]rune{fileicons.MeterCell(0), fileicons.MeterCell(1)}
		}
		if line[0].Char != halves[0] || line[1].Char != halves[1] || !line[0].FG.Equal(s.tokens.Color(ui.ColorAccent2)) || !line[1].FG.Equal(s.tokens.Color(ui.ColorBorder)) {
			t.Fatalf("crude=%t: half a plan is %+v", crude, line)
		}
		if !SettingsAt(height-2, height) || host.HitTest(iconCol, height-2) != s.settings.ID() {
			t.Fatal("the line of the plan takes the clicks of Settings")
		}
	}
}
