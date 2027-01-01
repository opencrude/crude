package viewmodel

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi/kitty"

	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/rendering"
	"crude/tui/screens/termdock"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/eventbus"
)

// frameApp is a desktop shell with a file tree and one open file.
func frameApp(t *testing.T, nerd bool) *App {
	t.Helper()
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	app.registerOverlayHandlers()
	th := *app.Theme
	th.Tree.Config.UseNerdFont = &nerd
	app.applyTheme(&th)
	openEditorTabs(t, app, "sample.txt")
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 34})
	app.View()
	return app
}

func (m *App) shellCell(x, y int) cell.Cell { return m.mainSurf.Buffer().Get(x, y) }

// The header, rail and footer are one frame, and the panels stand on it.
func TestPanelsStandOnTheFrame(t *testing.T) {
	app := frameApp(t, true)
	tokens := app.rootHost.Tokens()
	page, frame := tokens.Color(ui.ColorBg), tokens.Color(ui.ColorFrameBg)
	main := app.panes.layout.Bounds()
	for name, at := range map[string][2]int{"header": {60, 0}, "rail": {3, 20}, "footer": {30, app.height - 1}, "right edge": {app.width - 1, 12}} {
		if got := app.shellCell(at[0], at[1]).BG; !got.Equal(frame) {
			t.Errorf("%s has fill %v, want the frame %v", name, got, frame)
		}
	}
	if got := app.shellCell(main.X+main.W/2, main.Y+main.H/2).BG; !got.Equal(page) {
		t.Errorf("the panel has fill %v, want the page %v", got, page)
	}
	if main.X+main.W != app.width-app.agentRailWidth() || app.agentRailWidth() == 0 {
		t.Errorf("the panel ends at %d of %d", main.X+main.W, app.width)
	}
	// A font with icons does not establish support for curves. Each end
	// must use exactly the same straight fill as the inner cells of its row.
	for _, y := range []int{main.Y - 1, main.Y + main.H} {
		mid := app.shellCell(main.X+5, y)
		for _, x := range []int{main.X, main.X + main.W - 1} {
			c := app.shellCell(x, y)
			if c.Char != '▄' || !c.FG.Equal(mid.FG) || !c.BG.Equal(mid.BG) {
				t.Errorf("uneven edge at %d,%d = %q", x, y, c.Char)
			}
		}
	}
}

// A terminal without graphics uses straight edges, and with 16 colors
// or none it shows the page and the frame alike. The shell stays readable.
func TestFrameInSimpleTerminals(t *testing.T) {
	app := frameApp(t, false)
	main := app.panes.layout.Bounds()
	if c := app.shellCell(main.X, main.Y-1); c.Char != '▄' {
		t.Errorf("a corner without the icon font is %q, want a square one", c.Char)
	}
	app.Update(tea.ColorProfileMsg{Profile: colorprofile.ANSI})
	app.View()
	main = app.panes.layout.Bounds()
	if !app.rootHost.Tokens().Lines() {
		t.Fatal("16 colors do not bring the lines back")
	}
	if c := app.shellCell(main.X+20, main.Y-1); c.Char != '─' {
		t.Errorf("no line below the header: %q", c.Char)
	}
	if main.X+main.W != app.width {
		t.Errorf("the panel leaves a gap that nothing shows: %d of %d", main.X+main.W, app.width)
	}
	app.toggleCommandPalette()
	app.View()
	corner := func() rune {
		window := app.windowManager.StackedWindows()[0]
		return window.ContentSurface().Buffer().Get(0, 0).Char
	}
	if got := corner(); got != '┌' {
		t.Errorf("a window has no border in 16 colors: %q", got)
	}
	app.Update(tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
	app.View()
	if app.rootHost.Tokens().Lines() || corner() == '┌' {
		t.Errorf("true color keeps the lines: %q", corner())
	}
}

// Space that a person keeps around the shell is a part of the frame.
func TestPaddingBelongsToTheFrame(t *testing.T) {
	app := frameApp(t, true)
	th := *app.Theme
	th.Spacing.Frame = theme.Insets{Top: 1, Right: 2, Bottom: 1, Left: 2}
	app.applyTheme(&th)
	app.forceFrame()
	app.View()
	frame := app.rootHost.Tokens().Color(ui.ColorFrameBg)
	for name, at := range map[string][2]int{"above": {60, 0}, "below": {60, app.height - 1}, "left": {0, 12}, "right": {app.width - 1, 12}, "corner": {0, 0}} {
		if got := app.shellCell(at[0], at[1]).BG; !got.Equal(frame) {
			t.Errorf("the space %s has fill %v, want the frame %v", name, got, frame)
		}
	}
}

// Each frame names the pictures that its cells show, also for a panel or a
// window that did not change. Without the name a terminal shows the letter of
// the placeholder in the color of its number.
func TestEveryPictureCellHasItsPicture(t *testing.T) {
	app := frameApp(t, true)
	sink := make(markdownSink, 256)
	app.eventBus = eventbus.New()
	app.eventBus.SetSink(sink)
	app.resetPictures()
	app.terminals.images = terminalImageState{started: true, supported: true, placeholders: true, profileKnown: true, trueColor: true, cellWidth: 10, cellHeight: 20}
	app.refreshPaneImageGraphics()
	app.toggleWorkspacePanel(termdock.PanelProblems)
	app.toggleCommandPalette()
	pumpMarkdown(t, app, sink, func() bool { // workers draw them
		app.View()
		return len(app.images.frame) >= 10
	})
	for frame := range 4 {
		app.View()
		known := map[cell.Color]bool{}
		for _, placement := range app.images.placements {
			known[rendering.ImagePlaceholderColor(placement.Image.ID())] = true
		}
		check := func(name string, buf *surface.CellBuffer) {
			for y := range buf.Height() {
				for x := range buf.Width() {
					if c := buf.Get(x, y); c.Char == kitty.Placeholder && !known[c.FG] {
						t.Fatalf("frame %d: %s shows a picture at %d,%d that the frame does not name", frame, name, x, y)
					}
				}
			}
		}
		check("the shell", app.mainSurf.Buffer())
		for _, window := range app.windowManager.StackedWindows() {
			check(window.ID, window.ContentSurface().Buffer())
		}
	}
}

// A menu that a control asked for stands at that control. One that no control
// on the screen asked for stands in the middle.
func TestMenusOpenAtTheirControl(t *testing.T) {
	app := frameApp(t, true)
	menu := func() *ui.ContextMenuState {
		return &ui.ContextMenuState{Sections: []ui.ContextMenuSection{{Items: []ui.ContextMenuItem{{Label: "One"}, {Label: "Two"}}}}}
	}
	place := func(anchor ui.Rect) ui.Rect {
		app.openMenuFor(anchor, menu())
		app.View()
		window := app.overlayHost.Window(ui.OverlayContextMenu)
		x, y := window.Position()
		w, h := window.Size()
		return ui.Rect{X: x, Y: y, W: w, H: h}
	}
	if r := place(ui.Rect{}); r.X != (app.width-r.W)/2 || r.Y < app.shellTopRow() {
		t.Errorf("a menu without a control stands at %+v", r)
	}
	if r := place(ui.Rect{X: 40, Y: 0, W: 8, H: 1}); r.X != 40 || r.Y != 1 {
		t.Errorf("the menu of a control at 40,0 stands at %+v", r)
	}
	if r := place(ui.Rect{X: 100, Y: app.height - 1, W: 8, H: 1}); r.Y+r.H != app.height-1 {
		t.Errorf("the menu of the footer stands at %+v", r)
	}
	if r := app.headerActionRect("editor-encoding"); r.Empty() {
		t.Error("the header has no encoding")
	} else if at := place(r); at.X > r.X || at.X+at.W < r.X || at.Y != r.Y+1 {
		t.Errorf("the encoding menu stands at %+v, its control at %+v", at, r)
	}
}

// A terminal that shows pictures gets round corners, for panels and windows.
func TestCornersAreRoundWithPictures(t *testing.T) {
	app := frameApp(t, true)
	sink := make(markdownSink, 256)
	app.eventBus = eventbus.New()
	app.eventBus.SetSink(sink)
	app.resetPictures()
	app.terminals.images = terminalImageState{started: true, supported: true, placeholders: true, profileKnown: true, trueColor: true, cellWidth: 10, cellHeight: 20}
	app.refreshPaneImageGraphics()
	app.toggleCommandPalette()
	app.View()
	isPicture := func(c cell.Cell) bool {
		for _, placement := range app.images.placements {
			if c.FG.Equal(rendering.ImagePlaceholderColor(placement.Image.ID())) {
				return true
			}
		}
		return false
	}
	main := app.panes.layout.Bounds()
	pumpMarkdown(t, app, sink, func() bool { // a worker draws it
		app.View()
		window := app.windowManager.StackedWindows()[0].ContentSurface().Buffer()
		return isPicture(app.shellCell(main.X, main.Y-1)) && isPicture(window.Get(0, 0))
	})
	window := app.windowManager.StackedWindows()[0].ContentSurface().Buffer()
	for _, at := range [][2]int{{0, 0}, {window.Width() - 1, 0}, {0, window.Height() - 1}, {window.Width() - 1, window.Height() - 1}} {
		if c := window.Get(at[0], at[1]); !isPicture(c) || !c.BG.IsDefault() {
			t.Errorf("window corner %v is %q on %v", at, c.Char, c.BG)
		}
	}
}

func TestCornerDrawingIsRoundAndOpaqueInside(t *testing.T) {
	fill, frame := cell.NewTrueColor(10, 20, 30), cell.NewTrueColor(200, 200, 200)
	spec := cornerImage{graphics: ui.ImageGraphics{CellWidth: 10, CellHeight: 20}, corner: topLeft, page: fill, frame: frame}
	canvas, err := spec.draw()
	if err != nil {
		t.Fatal(err)
	}
	if c := canvas.NRGBAAt(0, 0); c.R != 200 || c.A != 255 {
		t.Errorf("above the panel: %v", c)
	}
	if c := canvas.NRGBAAt(9, 19); c.R != 10 {
		t.Errorf("inside the panel: %v", c)
	}
	if c := canvas.NRGBAAt(0, 10); c.R < 150 {
		t.Errorf("the corner is not cut: %v", c)
	}
	spec.corner, spec.frame = insideBottomRight, cell.NoColor
	if canvas, err = spec.draw(); err != nil {
		t.Fatal(err)
	}
	if out, in := canvas.NRGBAAt(9, 19), canvas.NRGBAAt(0, 0); out.A > 60 || in.A != 255 {
		t.Errorf("a window corner: outside %v, inside %v", out, in)
	}
}

// contentImages are the pictures of a frame without the round corners of the
// panels and windows, which take one cell each.
func contentImages(view tea.View) []tea.ImagePlacement { return contentPlacements(view.Images) }

func contentPlacements(placements []tea.ImagePlacement) []tea.ImagePlacement {
	return slices.DeleteFunc(slices.Clone(placements), func(p tea.ImagePlacement) bool { return p.Columns == 1 && p.Rows == 1 })
}

// contentPlaceholders reports picture cells in the shell besides its corners.
func contentPlaceholders(app *App) bool {
	corners := map[cell.Color]bool{}
	for _, p := range app.images.placements {
		if p.Columns == 1 && p.Rows == 1 {
			corners[rendering.ImagePlaceholderColor(p.Image.ID())] = true
		}
	}
	buf := app.mainSurf.Buffer()
	for y := range buf.Height() {
		for _, c := range buf.Row(y) {
			if strings.ContainsRune(c.Content, kitty.Placeholder) && !corners[c.FG] {
				return true
			}
		}
	}
	return false
}

// A fill does not show without colors. The row that the keys act on is
// reversed there, and the rows beside it are not.
func TestSelectionShowsWithoutColor(t *testing.T) {
	app := frameApp(t, false)
	app.Update(tea.ColorProfileMsg{Profile: colorprofile.Ascii})
	app.toggleCommandPalette()
	app.View()
	reversed := func() int {
		rows := 0
		screen := uv.NewScreenBuffer(app.width, app.height)
		app.compositor.CurrentSurface().Draw(screen, screen.Bounds())
		for y := range app.height {
			cells := 0
			for x := range app.width {
				if c := screen.CellAt(x, y); c != nil && c.Style.Attrs&uv.AttrReverse != 0 {
					cells++
				}
			}
			if cells > 20 {
				rows++
			}
		}
		return rows
	}
	if got := reversed(); got != 1 {
		t.Fatalf("%d rows are reversed, want the selected one", got)
	}
	app.Update(tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
	app.View()
	if got := reversed(); got != 0 {
		t.Fatalf("%d rows are reversed in true color", got)
	}
}

// The round ends of the footer buttons stand alone where their fill does not
// show, as they did with the icon font and NO_COLOR.
func TestFooterHasNoLooseEndsWithoutColor(t *testing.T) {
	t.Setenv("TMUX", "")
	app := frameApp(t, true)
	ends := func() int {
		n := 0
		for x := range app.width {
			if app.shellCell(x, app.height-1).Char == '\ue0b6' {
				n++
			}
		}
		return n
	}
	if ends() != 0 {
		t.Fatal("icon support alone rounded buttons")
	}
	app.Update(uv.PrimaryDeviceAttributesEvent{61, 4, 28})
	app.Update(uv.CellSizeEvent{Width: 10, Height: 20})
	app.View()
	if ends() == 0 {
		t.Fatal("the footer has no round buttons after graphics negotiation")
	}
	app.Update(tea.ColorProfileMsg{Profile: colorprofile.Ascii})
	app.View()
	if got := ends(); got != 0 {
		t.Fatalf("%d footer buttons keep their ends without color", got)
	}
}

func TestSquareCornersUntilGraphicsAreConfirmed(t *testing.T) {
	t.Setenv("TMUX", "")
	app := frameApp(t, true)
	th := *app.Theme
	th.Tree.Config.UseCrudeFont = new(true)
	app.applyTheme(&th)
	app.toggleWorkspacePanel(termdock.PanelGit)
	app.toggleCommandPalette()
	app.View()
	square := func() {
		t.Helper()
		app.View()
		check := func(buf *surface.CellBuffer) {
			t.Helper()
			for y := range buf.Height() {
				for _, c := range buf.Row(y) {
					if strings.ContainsRune("╭╮╰╯◖◗▗▖▝▘▟▙▜▛\ue0b6\ue0b4", c.Char) || c.Char == fileicons.GapStart || c.Char == fileicons.GapEnd || c.Char >= fileicons.RowCorner(false, true, true) && c.Char <= fileicons.RowCorner(true, false, true) {
						t.Fatalf("unconfirmed curve or step: %U on row %d", c.Char, y)
					}
				}
			}
		}
		check(app.mainSurf.Buffer())
		check(app.windowManager.StackedWindows()[0].ContentSurface().Buffer())
	}
	square()
	app.Update(uv.PrimaryDeviceAttributesEvent{61, 4, 28})
	square()
	app.Update(uv.CellSizeEvent{Width: 10, Height: 20})
	app.View()
	if !app.rootHost.Tokens().Curves() {
		t.Fatal("did not enable curves with a measured graphics terminal")
	}
	if host := windowContentHost(app.windowManager.StackedWindows()[0]); host == nil || !host.Tokens().Curves() {
		t.Fatal("open window missed graphics reply")
	}
	preset := app.Theme.Name
	app.ApplyThemePreset(preset)
	if !app.rootHost.Tokens().Curves() {
		t.Fatal("preset switch discarded graphics")
	}
	app.Update(uv.CellSizeEvent{Width: 129, Height: 20})
	square()
	app.Update(uv.CellSizeEvent{Width: 10, Height: 20})
	app.View()
	app.Update(tea.ResumeMsg{})
	square()
	if len(app.images.frame) != 0 || app.rootHost.Tokens().Curves() {
		t.Fatal("stale curve placement after resume")
	}
}

func TestAttachedProgramProbesAfterPreLayout(t *testing.T) {
	app := frameApp(t, true)
	first := app.terminals.images.probeID
	app.SetProgram(tea.NewProgram(app))
	defer app.SetProgram(nil)
	_, cmd := app.Update(tea.WindowSizeMsg{Width: 120, Height: 34})
	if cmd == nil || app.terminals.images.probeID == first || !app.terminals.images.started {
		t.Fatal("pre-attachment size swallowed the terminal probe")
	}
	id := app.terminals.images.probeID
	app.Update(tea.WindowSizeMsg{Width: 53, Height: 18})
	if app.terminals.images.probeID != id {
		t.Fatal("resize restarted negotiation")
	}
}
