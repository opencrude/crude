package activitybar

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// iconRow is the band-local row that carries the icon: the middle of each
// RowStride band, so a badge can sit on the row above or below it.
const iconRow = RowStride / 2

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
			if got := buf.Get(iconCol, 3*RowStride+iconRow).Char; got != []rune(ViewRemotes.Icon(s.nerdFont))[0] {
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

// Every entry has the same block: the glyph in the exact middle, blank cells
// around it, and a tile of the same shape behind the open and the hovered one.
func TestEntriesHaveOneShape(t *testing.T) {
	if RowStride%2 == 0 || ruleCol%2 == 0 {
		t.Fatalf("a band of %d by %d cells has no middle cell", ruleCol, RowStride)
	}
	for _, nerd := range []bool{true, false} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = &nerd
		s := New(th)
		s.SetActive(ViewFiles)
		height := (len(views)+1)*RowStride + 2
		host := mountRail(s, Width, height)
		host.Handle(tea.MouseMotionMsg{X: 0, Y: 2*RowStride + RowStride - 1})
		buf := surface.NewCellBuffer(Width, height)
		host.Paint(buf)
		behind := s.tokens.Color(ui.ColorBg)
		for i, v := range views {
			var shape [RowStride]string
			for dy := range RowStride {
				for x := range ruleCol {
					shape[dy] += string(buf.Get(x, i*RowStride+dy).Char)
				}
				if got := buf.Get(ruleCol, i*RowStride+dy); got.Char != '│' || !got.BG.Equal(behind) || host.HitTest(ruleCol, i*RowStride+dy) != ScreenID {
					t.Fatalf("row %d: the border is not outside the button: %+v", dy, got)
				}
			}
			icon := string([]rune(v.Icon(nerd))[0])
			want := [RowStride]string{"     ", "  " + icon + "  ", "     "}
			filled := v == ViewFiles || v == ViewWorkspaces
			if filled && nerd {
				want = [RowStride]string{"▗▄▄▄▄", "▐ " + icon + "  ", "▝▀▀▀▀"}
			}
			if shape != want {
				t.Fatalf("nerd=%t %s = %q, want %q", nerd, v.Label(), shape, want)
			}
			if got := !buf.Get(iconCol, i*RowStride+iconRow).BG.Equal(behind); got != filled {
				t.Fatalf("nerd=%t %s: tile=%t", nerd, v.Label(), got)
			}
			if full := !buf.Get(0, i*RowStride).BG.Equal(behind); full != (filled && !nerd) {
				t.Fatalf("nerd=%t %s: the whole band is filled=%t", nerd, v.Label(), full)
			}
		}
	}
}

func TestOpenTileTracksPanelVisibility(t *testing.T) {
	s := New(theme.DefaultDark())
	s.SetActive(ViewFiles)
	host := mountRail(s, Width, len(views)*RowStride)
	for _, open := range []bool{true, false, true} {
		s.SetPanelOpen(open)
		host.MarkLayout()
		buf := surface.NewCellBuffer(Width, len(views)*RowStride)
		host.Paint(buf)
		icon := buf.Get(iconCol, iconRow)
		if tile := !icon.BG.Equal(s.tokens.Color(ui.ColorBg)); tile != open {
			t.Fatalf("panel open=%t, tile=%t", open, tile)
		}
		if icon.Char == ' ' || icon.FG.Equal(s.tokens.Color(ui.ColorMuted)) {
			t.Fatal("the icon of the current view is not visible")
		}
	}
}

func TestHoverPaintsOnlyWhileHostHoversRail(t *testing.T) {
	s := New(theme.DefaultDark())
	host := mountRail(s, Width, 20)
	host.Handle(tea.MouseMotionMsg{X: iconCol, Y: 3})
	if host.Hovered() != s.buttons[ViewAgents].ID() {
		t.Fatal("Host did not hover the agent control")
	}
	filled := func(buf *surface.CellBuffer) bool {
		return !buf.Get(iconCol, RowStride+iconRow).BG.Equal(s.tokens.Color(ui.ColorBg))
	}

	buf := surface.NewCellBuffer(Width, 20)
	host.Paint(buf)
	if !filled(buf) {
		t.Fatal("hovered rail row should paint hover bg while host hovers the rail")
	}

	buf = surface.NewCellBuffer(Width, 20)
	host.Handle(tea.MouseMotionMsg{X: ruleCol, Y: 3})
	host.Paint(buf)
	if filled(buf) {
		t.Fatal("stale hover must not paint after the pointer left the rail")
	}
}

func TestAgentsIconIsRobotNotCogs(t *testing.T) {
	// nf-md-robot, not the Android logo or the cogs this rail used to carry.
	if got := ViewAgents.Icon(true); got != "\U000f06a9" {
		t.Fatalf("nerd-font agents icon=%q want nf-md-robot", got)
	}
}

func TestCountBadgesAreReadableAndRaised(t *testing.T) {
	for _, test := range []struct {
		name string
		view View
		n    int
		want string
		y    int
	}{
		{"agents raised", ViewAgents, 2, "2", 3},
		{"files raised", ViewFiles, 1, "1", 0},
		{"workspaces raised", ViewWorkspaces, 4, "4", 6},
		{"remotes raised", ViewRemotes, 3, "3", 9},
		{"agents two digits", ViewAgents, 10, "10", 3},
		{"agents largest two digits", ViewAgents, 99, "99", 3},
		{"agents overflow", ViewAgents, 100, "99+", 3},
		{"zero absent", ViewAgents, 0, "", 3},
		{"negative absent", ViewAgents, -1, "", 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := New(theme.DefaultDark())
			s.SetBadge(test.view, test.n)
			host := mountRail(s, Width, 24)
			buf := surface.NewCellBuffer(Width, 24)
			host.Paint(buf)
			if got := badgeLane(buf, test.y); got != test.want {
				t.Fatalf("badge=%q want %q", got, test.want)
			}
			band := slices.Index(s.order, test.view) * RowStride
			y := band + iconRow
			if got := buf.Get(iconCol, y).Char; got != []rune(test.view.Icon(s.nerdFont))[0] {
				t.Fatalf("badge replaced the %s icon: %q", test.view.Label(), got)
			}
			// No tiny script glyph or baseline duplicate may remain anywhere
			// else in the badge lane. Placement, not font glyph size, sets
			// its level.
			for row := band; row < band+RowStride; row++ {
				if row == test.y {
					continue
				}
				if got := badgeLane(buf, row); got != "" {
					t.Fatalf("badge lane on row %d=%q want empty", row, got)
				}
			}
			res := host.Handle(tea.MouseClickMsg{X: ruleCol - 1, Y: test.y, Button: tea.MouseLeft})
			if res.Action == nil || res.Action.ID != ActionSelect || res.Action.Payload != test.view {
				t.Fatalf("badge click must select its own destination: %+v", res)
			}
			s.SetBadge(test.view, 0)
			host.MarkLayout()
			host.Paint(buf)
			if got := badgeLane(buf, test.y); got != "" {
				t.Fatalf("cleared count left stale badge %q", got)
			}
		})
	}
}

// badgeLane returns the painted count cells on one row of an entry band.
func badgeLane(buf *surface.CellBuffer, y int) string {
	var lane []rune
	for x := iconCol; x < ruleCol; x++ {
		if y%RowStride == iconRow && x == iconCol {
			continue // the icon, not a count
		}
		lane = append(lane, buf.Get(x, y).Char)
	}
	return strings.TrimSpace(string(lane))
}

func TestCountBadgeNeverOverwritesWideIconOrDivider(t *testing.T) {
	ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{Exact: map[string]int{"\U000f06a9": 2}})
	t.Cleanup(func() { ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{}) })
	s := New(theme.DefaultDark())
	s.nerdFont = true
	for _, count := range []int{6, 42, 120} {
		s.SetBadge(ViewAgents, count)
		for _, width := range []int{3, 4, Width} {
			host := mountRail(s, width, 24)
			buf := surface.NewCellBuffer(width, 24)
			host.Paint(buf)
			column := min(iconCol, width/2)
			if got := buf.Get(column, RowStride+iconRow); width > column+1 && (got.Char != '\U000f06a9' || got.Width != 2 || buf.Get(column+1, RowStride+iconRow).Width != 0) {
				t.Fatalf("width=%d count=%d erased the wide icon: %+v", width, count, got)
			}
			if width == Width {
				if got := badgeLane(buf, RowStride); got != badgeText(count) {
					t.Fatalf("count %d reads %q", count, got)
				}
				for y := RowStride; y < 2*RowStride; y++ {
					if got := buf.Get(ruleCol, y).Char; got != '│' {
						t.Fatalf("the count crossed the border at row %d: %q", y, got)
					}
				}
			}
		}
	}
}

func TestSettingsGearPaintsAtBottom(t *testing.T) {
	th := theme.DefaultDark()
	s := New(th)
	h := len(views)*RowStride + RowStride + 2
	host := mountRail(s, Width, h)
	buf := surface.NewCellBuffer(Width, h)
	host.Paint(buf)

	y := settingsBandTop(h) + iconRow
	want := []rune(SettingsIcon(s.nerdFont))[0]
	if got := buf.Get(iconCol, y).Char; got != want {
		t.Fatalf("settings glyph at row %d = %q want %q", y, got, want)
	}
	if !buf.Get(iconCol, y).BG.Equal(s.tokens.Color(ui.ColorBg)) {
		t.Fatal("Settings has the tile of the open view")
	}
	// Destination icons stay at the top of the rail.
	if got := buf.Get(iconCol, iconRow).Char; got == want {
		t.Fatal("settings gear must not replace the Files icon")
	}
}

func TestClickSettingsEmitsAction(t *testing.T) {
	s := New(theme.DefaultDark())
	h := len(views)*RowStride + RowStride + 4
	host := mountRail(s, Width, h)
	res := host.Handle(tea.MouseClickMsg{X: iconCol, Y: settingsBandTop(h) + iconRow, Button: tea.MouseLeft})
	if !res.Handled || res.Action == nil || res.Action.ID != ActionSelect || res.Action.Payload != ViewSettings {
		t.Fatalf("result=%+v", res)
	}
}

func TestSettingsHoverHasTheTileOfAnEntry(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(true)
	s := New(th)
	h := len(views)*RowStride + RowStride + 2
	host := mountRail(s, Width, h)
	top := settingsBandTop(h)
	host.Handle(tea.MouseMotionMsg{X: iconCol, Y: top + RowStride - 1})
	buf := surface.NewCellBuffer(Width, h)
	host.Paint(buf)
	if buf.Get(0, top).Char != '▗' || buf.Get(ruleCol-1, top+RowStride-1).Char != '▀' || buf.Get(iconCol, top+iconRow).BG.Equal(s.tokens.Color(ui.ColorBg)) {
		t.Fatal("the hovered Settings has no tile")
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
	res = host.Handle(tea.MouseClickMsg{X: iconCol, Y: s.visibleCount(h)*RowStride + iconRow, Button: tea.MouseLeft})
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
			y := i*RowStride + iconRow
			if v == ViewSettings {
				y = s.settings.Bounds().Y + iconRow
			}
			want := rune("FAWRS"[i])
			if nerd {
				want = []rune(v.Icon(true))[0]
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
