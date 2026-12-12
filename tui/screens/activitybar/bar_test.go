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

// Every entry must occupy an identical, balanced block: the glyph on the
// band's middle row, and hover/active highlights covering the whole band.
// A one-row marker beside a two-row hover box reads as misalignment.
func TestEntriesArePaintedAsUniformBands(t *testing.T) {
	th := theme.DefaultDark()
	s := New(th)
	s.SetActive(ViewFiles)
	host := mountRail(s, Width, (len(views)+1)*RowStride+2)
	if RowStride%2 == 0 {
		t.Fatalf("RowStride=%d must be odd so the glyph has an exact middle row", RowStride)
	}

	buf := surface.NewCellBuffer(Width, (len(views)+1)*RowStride+2)
	host.Paint(buf)
	for i, v := range views {
		y := i*RowStride + iconRow
		want := []rune(v.Icon(s.nerdFont))[0]
		if got := buf.Get(iconCol, y).Char; got != want {
			t.Fatalf("%s glyph at row %d = %q want %q", v.Label(), y, got, want)
		}
	}

	accent := ui.NewTokenSet(th).Color(ui.ColorAccent)
	for dy := range RowStride {
		if got := buf.Get(outerGutterCol, dy); got.Char != ' ' {
			t.Fatalf("outer gutter row %d is not blank: %q", dy, got.Char)
		}
		if got := buf.Get(markerCol, dy); got.Char != '▌' || !got.FG.Equal(accent) {
			t.Fatalf("active marker must span the whole band; row %d = %q", dy, got.Char)
		}
	}
	if buf.Get(markerCol, RowStride).Char == '▌' {
		t.Fatal("active marker must stop at its own band")
	}
	for dy := range RowStride {
		if got := buf.Get(panelPadCol, dy); got.Char != ' ' {
			t.Fatalf("panel padding row %d is not blank: %q", dy, got.Char)
		}
		if got := buf.Get(afterIconCol, dy); got.Char != ' ' {
			t.Fatalf("extra hover pad row %d is not blank: %q", dy, got.Char)
		}
		if got := buf.Get(ruleCol, dy); got.Char != '│' || host.HitTest(ruleCol, dy) != ScreenID {
			t.Fatalf("rail boundary row %d must be visible and outside every control: %q", dy, got.Char)
		}
	}
}

func TestHoverBandCoversWholeEntry(t *testing.T) {
	th := theme.DefaultDark()
	s := New(th)
	s.SetActive(ViewFiles)
	host := mountRail(s, Width, len(views)*RowStride+2)
	// Hover the Terminals entry on its last row.
	host.Handle(tea.MouseMotionMsg{X: iconCol, Y: 2*RowStride + RowStride - 1})

	buf := surface.NewCellBuffer(Width, len(views)*RowStride+2)
	host.Paint(buf)
	hover := ui.NewTokenSet(th).Color(ui.ColorHover)
	for dy := range RowStride {
		y := 2*RowStride + dy
		if buf.Get(outerGutterCol, y).BG.Equal(hover) {
			t.Fatalf("outer gutter must not join the hover band at row %d", y)
		}
		for x := markerCol; x < ruleCol; x++ {
			if !buf.Get(x, y).BG.Equal(hover) {
				t.Fatalf("hover band gap at (%d,%d)", x, y)
			}
		}
		if buf.Get(ruleCol, y).BG.Equal(hover) {
			t.Fatalf("button hover must stop before the divider at row %d", y)
		}
	}
	if buf.Get(iconCol, 2*RowStride-1).BG.Equal(hover) {
		t.Fatal("hover must not bleed into the entry above")
	}
	// Nerd-font glyphs often paint into the next cell, so the extra column
	// after the badge is part of the hover band: visible pads match.
	if !buf.Get(afterIconCol, 2*RowStride+iconRow).BG.Equal(hover) {
		t.Fatal("hover must include the extra column after the icon")
	}
}

// A collapsed panel has to look collapsed: keeping the accent marker lit
// claims a panel is open when the rail is the only thing on screen.
func TestActiveMarkerTracksPanelVisibility(t *testing.T) {
	th := theme.DefaultDark()
	s := New(th)
	s.SetActive(ViewFiles)
	host := mountRail(s, Width, len(views)*RowStride)

	s.SetPanelOpen(false)
	host.MarkLayout()
	buf := surface.NewCellBuffer(Width, len(views)*RowStride)
	host.Paint(buf)
	if buf.Get(markerCol, iconRow).Char == '▌' {
		t.Fatal("collapsed sidebar must not paint an active marker")
	}
	if buf.Get(iconCol, iconRow).Char == 0 {
		t.Fatal("the current view's glyph must stay visible while collapsed")
	}

	s.SetPanelOpen(true)
	host.MarkLayout()
	buf = surface.NewCellBuffer(Width, len(views)*RowStride)
	host.Paint(buf)
	if buf.Get(markerCol, iconRow).Char != '▌' {
		t.Fatal("an open panel must paint its active marker")
	}
}

func TestHoverPaintsOnlyWhileHostHoversRail(t *testing.T) {
	th := theme.DefaultDark()
	s := New(th)
	host := mountRail(s, Width, 20)
	host.Handle(tea.MouseMotionMsg{X: iconCol, Y: 3})
	if host.Hovered() != s.buttons[ViewAgents].ID() {
		t.Fatal("Host did not hover the agent control")
	}
	hover := ui.NewTokenSet(th).Color(ui.ColorHover)

	buf := surface.NewCellBuffer(Width, 20)
	host.Paint(buf)
	if !buf.Get(1, 3).BG.Equal(hover) {
		t.Fatal("hovered rail row should paint hover bg while host hovers the rail")
	}

	buf = surface.NewCellBuffer(Width, 20)
	host.Handle(tea.MouseMotionMsg{X: ruleCol, Y: 3})
	host.Paint(buf)
	if buf.Get(1, 3).BG.Equal(hover) {
		t.Fatal("stale hover must not paint after the pointer left the rail")
	}
}

func TestAgentsIconIsRobotNotCogs(t *testing.T) {
	// nf-md-robot, not the Android logo or the cogs this rail used to carry.
	if got := ViewAgents.Icon(true); got != "\U000f06a9" {
		t.Fatalf("nerd-font agents icon=%q want nf-md-robot", got)
	}
	if got := SettingsIcon(true); got != "\uf085" {
		t.Fatalf("nerd-font settings icon=%q want nf-fa-cogs", got)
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
			if got := buf.Get(3, y).Char; got != []rune(test.view.Icon(s.nerdFont))[0] {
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
			res := host.Handle(tea.MouseClickMsg{X: 5, Y: test.y, Button: tea.MouseLeft})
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
	for x := 4; x <= 6; x++ {
		lane = append(lane, buf.Get(x, y).Char)
	}
	return strings.TrimSpace(string(lane))
}

func TestCountBadgeNeverOverwritesWideIconOrDivider(t *testing.T) {
	ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{Exact: map[string]int{"\U000f06a9": 2}})
	t.Cleanup(func() { ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{}) })
	s := New(theme.DefaultDark())
	s.nerdFont = true
	s.SetBadge(ViewAgents, 6)
	for _, width := range []int{4, 5, 6, 7, Width} {
		host := mountRail(s, width, 24)
		buf := surface.NewCellBuffer(width, 24)
		host.Paint(buf)
		if width >= 5 {
			if got := buf.Get(3, 4); got.Char != '\U000f06a9' || got.Width != 2 {
				t.Fatalf("width=%d badge erased the wide icon: %+v", width, got)
			}
			if got := buf.Get(4, 4).Width; got != 0 {
				t.Fatalf("width=%d icon continuation overwritten: width=%d", width, got)
			}
		}
		if width >= 6 && buf.Get(5, 3).Char != '6' {
			t.Fatalf("width=%d badge must sit above/right of the full icon", width)
		}
		if width == Width {
			for y := 3; y <= 5; y++ {
				if got := buf.Get(ruleCol, y).Char; got != '│' {
					t.Fatalf("badge crossed the divider at row %d: %q", y, got)
				}
			}
		}
	}
}

// "99+" is three glyphs wide, so it backs up one column instead of hitting the
// divider or disappearing.
func TestOverflowCountKeepsThreeGlyphLane(t *testing.T) {
	s := New(theme.DefaultDark())
	s.SetBadge(ViewAgents, 120)
	host := mountRail(s, Width, 24)
	buf := surface.NewCellBuffer(Width, 24)
	host.Paint(buf)
	if got := badgeLane(buf, 3); got != "99+" {
		t.Fatalf("overflow badge=%q want 99+", got)
	}
	if got := buf.Get(ruleCol, 3).Char; got != '│' {
		t.Fatalf("overflow badge crossed the divider: %q", got)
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
	if buf.Get(markerCol, y).Char == '▌' {
		t.Fatal("settings gear must not paint an active-view marker")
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

func TestSettingsHoverBandCoversWholeEntry(t *testing.T) {
	th := theme.DefaultDark()
	s := New(th)
	s.SetActive(ViewFiles)
	h := len(views)*RowStride + RowStride + 2
	host := mountRail(s, Width, h)
	top := settingsBandTop(h)
	host.Handle(tea.MouseMotionMsg{X: iconCol, Y: top + RowStride - 1})

	buf := surface.NewCellBuffer(Width, h)
	host.Paint(buf)
	hover := ui.NewTokenSet(th).Color(ui.ColorHover)
	for dy := range RowStride {
		y := top + dy
		if buf.Get(outerGutterCol, y).BG.Equal(hover) {
			t.Fatalf("outer gutter must not join the settings hover band at row %d", y)
		}
		for x := markerCol; x < ruleCol; x++ {
			if !buf.Get(x, y).BG.Equal(hover) {
				t.Fatalf("settings hover band gap at (%d,%d)", x, y)
			}
		}
		if buf.Get(ruleCol, y).BG.Equal(hover) {
			t.Fatalf("settings hover must stop before the divider at row %d", y)
		}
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
			}
			if got := buf.Get(iconCol, y).Char; got != want {
				t.Fatalf("nerd=%t %s=%q want %q", nerd, v.Label(), got, want)
			}
		}
	}
}
