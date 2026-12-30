package shellfooter

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/theme"
	"crude/tui/ui"
)

func stripSegments() []Segment {
	return []Segment{
		{Text: "Problems", FillRole: ui.ColorError, Pill: true, Priority: 1, Action: "problems"},
		{Text: "Notices", FillRole: ui.ColorAccent, Pill: true, Priority: 1, Action: "notices"},
		{Text: "Terminals", FillRole: ui.ColorSuccess, Pill: true, Priority: 1, Action: "terminals"},
		{Text: "Board", FillRole: ui.ColorAccent2, Pill: true, Action: "board"},
		{Text: "Memory", FillRole: ui.ColorMuted, Pill: true, Action: "memory"},
		{Text: "Workspace", FillRole: ui.ColorAccent2, Pill: true, Action: "workspace"},
	}
}

func TestVividStripFillsAndHitTargetsAcrossThemes(t *testing.T) {
	for _, th := range theme.AllPresets() {
		t.Run(th.Name, func(t *testing.T) {
			// Every control retains its own hue when active, not one shared fill.
			for active := -1; active < len(stripSegments()); active++ {
				segments := stripSegments()
				if active >= 0 {
					segments[active].Active = true
				}
				screen, host, buf := paintFooterBuffer(th, Projection{Right: segments}, 100)
				tokens := ui.NewTokenSet(th)
				if len(screen.Children()) != len(segments) {
					t.Fatalf("got %d targets, want %d", len(screen.Children()), len(segments))
				}
				previous := cell.NoColor
				for index, segment := range segments {
					hit, ok := screen.SegmentBounds(segment.Action)
					if !ok || hit.Empty() {
						t.Fatalf("missing mounted target: %s", segment.Text)
					}
					fg, _ := tokens.StatusStripColors(segment.FillRole, segment.Active, segment.Attention)
					bg := tokens.StatusStripFillBeside(segment.FillRole, segment.Active, segment.Attention, previous)
					previous = bg
					attr := cell.Attrs(0)
					if segment.Active {
						attr = cell.AttrBold
					}
					for x := hit.X; x < (hit.X + hit.W); x++ {
						painted := buf.Get(x, 1)
						if !painted.BG.Equal(bg) || painted.BG.Equal(tokens.Color(ui.ColorBg)) || !painted.FG.Equal(fg) || painted.Attr != attr {
							t.Fatalf("%s column %d has wrong fill/ink: %+v", segment.Text, x, painted)
						}
						res := host.Handle(tea.MouseClickMsg{X: x, Y: 1, Button: tea.MouseLeft})
						if !res.Handled || res.Cmd == nil {
							t.Fatalf("padding/label column %d is not clickable", x)
						}
						if msg := res.Cmd().(ActionMsg); msg.Action != segment.Action {
							t.Fatalf("column %d action=%q want %q", x, msg.Action, segment.Action)
						}
					}
					if index > 0 {
						previous, _ := screen.SegmentBounds(segments[index-1].Action)
						if previous.X+previous.W != hit.X {
							t.Fatal("strip contains a gap between controls")
						}
						if buf.Get(hit.X-1, 1).BG.Equal(buf.Get(hit.X, 1).BG) {
							t.Fatal("neighboring colors do not define a boundary")
						}
					}
				}
			}
		})
	}
}

func TestWorkspaceSurvivesNarrowFooter(t *testing.T) {
	for _, width := range []int{16, 24, 36, 40, 48} {
		screen, row := paintFooter(t, Projection{Right: stripSegments()}, width)
		children := screen.Children()
		if len(children) == 0 {
			t.Fatalf("width %d lost all controls: %q", width, row)
		}
		_, right := railColumns(width)
		last := children[len(children)-1].Bounds()
		if last.X+last.W != right {
			t.Fatalf("width %d: controls do not end at right rail", width)
		}
		available := make(map[string]bool)
		for _, key := range append(stripSegments(), Segment{Action: "footer-more"}) {
			_, available[key.Action] = screen.SegmentBounds(key.Action)
		}
		for _, segment := range screen.Overflow() {
			available[segment.Action] = true
		}
		for _, action := range []string{"problems", "notices", "terminals", "board", "memory", "workspace"} {
			if !available[action] {
				t.Fatalf("width %d lost %s, including overflow: %q", width, action, row)
			}
		}
		if len(screen.Overflow()) > 0 && !available["footer-more"] {
			t.Fatalf("width %d has unreachable overflow", width)
		}
	}
}

func TestTouchingPillsWithEqualHuesKeepVisibleBoundaries(t *testing.T) {
	for _, th := range theme.AllPresets() {
		for _, width := range []int{24, 49, 100} {
			segments := stripSegments()
			// A repeated hue can come from shared attention or from fitting
			// away the normally intervening panel, including beside More.
			for i := range segments {
				segments[i].FillRole = ui.ColorMuted
			}
			screen, _, buf := paintFooterBuffer(th, Projection{Right: segments}, width)
			for i, child := range screen.Children() {
				bounds := child.Bounds()
				color := buf.Get(bounds.X, 1)
				if cell.ContrastRatio(color.FG, color.BG) < 4.5 {
					t.Fatalf("%s width %d unreadable pill at %d", th.Name, width, bounds.X)
				}
				if i > 0 && buf.Get(bounds.X-1, 1).BG.Equal(color.BG) {
					t.Fatalf("%s width %d merged neighboring controls at %d", th.Name, width, bounds.X)
				}
			}
		}
	}
}

func TestThemeSwitchRecolorsMountedPillsWithoutMovingThem(t *testing.T) {
	segments := []Segment{
		{Text: "Git", FillRole: ui.ColorStatusGit, Pill: true, Action: "git"},
		{Text: "Performance", FillRole: ui.ColorMuted, Pill: true, Action: "performance"},
	}
	screen, host, buf := paintFooterBuffer(theme.DefaultDark(), Projection{Right: segments}, 52)
	bounds := make(map[string]ui.Rect)
	before := make(map[string]cell.Color)
	for _, s := range segments {
		bounds[s.Action], _ = screen.SegmentBounds(s.Action)
		before[s.Action] = buf.Get(bounds[s.Action].X, 1).BG
	}
	light := theme.DefaultLight()
	host.SetTheme(light)
	host.Paint(buf)
	previous := cell.NoColor
	for _, s := range segments {
		b, ok := screen.SegmentBounds(s.Action)
		got := buf.Get(b.X, 1).BG
		want := ui.NewTokenSet(light).StatusStripFillBeside(s.FillRole, false, false, previous)
		previous = want
		if !ok || b != bounds[s.Action] || got.Equal(before[s.Action]) || !got.Equal(want) {
			t.Fatalf("%s did not adopt the new theme at the same bounds: %+v %+v", s.Action, b, got)
		}
	}
}
