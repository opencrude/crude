package remotes

import (
	"fmt"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/activitylist"
	"crude/tui/surface"
	"crude/tui/ui"
)

// GuideBody is a body that leads through a few steps.
type GuideBody interface {
	activitylist.PageBody
	// Steps are the names of the steps and the one that is on screen.
	Steps() ([]string, int)
	// Scene is the picture above the words, if the step has one.
	Scene() (Scene, bool)
}

// SceneState is what happens between the two devices of a scene.
type SceneState int

const (
	// SceneApart shows two devices that do not know each other.
	SceneApart SceneState = iota
	// SceneWorking shows that one looks for the other.
	SceneWorking
	// SceneJoined shows two devices that are paired.
	SceneJoined
)

// Scene is a picture of two devices and the way between them.
type Scene struct {
	Other ui.ActionIcon
	Name  string // of the other device
	State SceneState
}

// GuideClosedMsg says that the person closed the window of a guide.
type GuideClosedMsg struct{ Target *Guide }

// Guide gives a pairing a window with room: the steps at the top, a picture of
// the two devices, and one thing to do at a time below them.
type Guide struct {
	ui.Base
	tokens *ui.TokenSet
	body   GuideBody
	scene  ui.Rect
}

// The size of a guide. It holds the most that its steps show, so the window keeps
// its size through them: a link and its problem, or the scan code beside
// its words.
const (
	GuideWidth     = 74
	GuideScanWidth = 92
	GuideHeight    = 22
	// GuideScanHeight holds the whole code with the steps above it.
	GuideScanHeight = 29
	// GuideAskHeight holds the question that comes before the code. The window
	// grows once, when there is a code to show.
	GuideAskHeight = 19
)

const (
	guideInset = -bodyInset // the text of the body stands below the title of the window
	sceneRows  = 4
	sceneTile  = 24
	sceneWay   = 16 // the least columns between the devices
)

// NewGuide puts body in a guide.
func NewGuide(id ui.ComponentID, body GuideBody, tokens *ui.TokenSet) *Guide {
	return &Guide{Base: ui.NewBase(id), body: body, tokens: tokens}
}

// SetTokens sets the colors.
func (g *Guide) SetTokens(tokens *ui.TokenSet) { g.tokens = tokens }

// Children returns the body.
func (g *Guide) Children() []ui.Component { return []ui.Component{g.body} }

// Measure takes the whole window.
func (g *Guide) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// Layout gives the body the room below the steps and the picture.
func (g *Guide) Layout(ctx ui.LayoutContext, r ui.Rect) {
	g.SetBounds(r)
	top := 2
	g.scene = ui.Rect{}
	if _, ok := g.body.Scene(); ok && r.W >= 2*sceneTile+sceneWay && r.H >= sceneRows+14 {
		g.scene = ui.Rect{X: guideInset + bodyInset, Y: top, W: r.W, H: sceneRows}
		top += sceneRows
	}
	g.body.Layout(ctx, ui.Rect{X: guideInset, Y: min(top, r.H), W: max(0, r.W-2*guideInset), H: max(0, r.H-top)})
}

// NeedsFrame keeps the way between the devices moving while one looks for the
// other.
func (g *Guide) NeedsFrame() bool {
	scene, ok := g.body.Scene()
	return ok && scene.State == SceneWorking
}

// Paint draws the steps and the picture.
func (g *Guide) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	r := g.Bounds()
	if r.Empty() || g.tokens == nil {
		return
	}
	bg := g.tokens.Color(ui.ColorBg)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	left := guideInset + bodyInset
	width := r.W - 2*left
	if body, ok := g.body.(activitylist.PageDetail); ok {
		if detail := body.HeaderDetail(); detail != "" {
			width -= rendering.VisibleWidth(detail)
			buf.WriteString(ox+r.X+left+width, oy+r.Y, detail, g.tokens.Color(ui.ColorMuted), bg, 0)
			width -= 2
		}
	}
	g.paintSteps(buf, ox+r.X+left, oy+r.Y, width, bg)
	if scene, ok := g.body.Scene(); ok && !g.scene.Empty() {
		scene.paint(buf, ox+r.X+g.scene.X, oy+r.Y+g.scene.Y, g.scene.W, ctx.Frame, g.tokens, bg)
	}
}

// paintSteps draws the names of the steps, or only the current one where they do
// not fit.
func (g *Guide) paintSteps(buf *surface.CellBuffer, x, y, width int, bg cell.Color) {
	muted := g.tokens.Color(ui.ColorMuted)
	steps, at := g.body.Steps()
	const between = "  ›  "
	whole := (len(steps) - 1) * rendering.VisibleWidth(between)
	for _, step := range steps {
		whole += rendering.VisibleWidth(step) + 2
	}
	if whole > width && at < len(steps) {
		name := fmt.Sprintf("%d of %d  %s", at+1, len(steps), steps[at])
		buf.WriteString(x, y, rendering.TruncateVisual(name, max(0, width), "…"), g.tokens.Color(ui.ColorFg), bg, cell.AttrBold)
		return
	}
	for i, step := range steps {
		if i > 0 {
			x = buf.WriteString(x, y, between, muted, bg, 0)
		}
		ink, attr := muted, cell.Attrs(0)
		switch {
		case i < at:
			if g.tokens.NerdFont() {
				x = buf.WriteString(x, y, ui.IconText(ui.CheckIcon.Nerd, ""), g.tokens.Color(ui.ColorSuccess), bg, 0)
			}
		case i == at:
			ink, attr = g.tokens.Color(ui.ColorFg), cell.AttrBold
		}
		x = buf.WriteString(x, y, step, ink, bg, attr)
	}
}

func (s Scene) paint(buf *surface.CellBuffer, x, y, width, frame int, tokens *ui.TokenSet, bg cell.Color) {
	tile := func(x int, icon ui.ActionIcon, name string, ink ui.SemanticColor) {
		fill := ui.FilterSurface(tokens)
		ui.PaintCard(buf, ui.Rect{X: x, Y: y, W: sceneTile, H: sceneRows}, fill, bg, tokens)
		if glyph := icon.ForFont(tokens.NerdFont()); glyph != "" {
			buf.WriteString(x+(sceneTile-rendering.VisibleWidth(glyph))/2, y+1, glyph, tokens.Color(ink), fill, 0)
		}
		name = rendering.TruncateVisual(name, sceneTile-2, "…")
		buf.WriteString(x+(sceneTile-rendering.VisibleWidth(name))/2, y+2, name, tokens.Color(ui.ColorFg), fill, 0)
	}
	ink := ui.ColorMuted
	if s.State == SceneJoined {
		ink = ui.ColorSuccess
	}
	tile(x, ui.ComputerIcon, "This computer", ink)
	tile(x+width-sceneTile, s.Other, s.Name, ink)
	const period = 1500 // for one way across
	way, row, length := x+sceneTile+2, y+1, width-2*sceneTile-4
	muted, step := tokens.Color(ui.ColorMuted), 0
	if s.State == SceneWorking {
		step = frame % period * length / period
	}
	for i := range length {
		switch {
		case s.State == SceneJoined && i == length/2:
			buf.WriteString(way+i, row, ui.CheckIcon.ForFont(tokens.NerdFont()), tokens.Color(ui.ColorSuccess), bg, 0)
		case s.State == SceneJoined:
			buf.WriteString(way+i, row, "─", tokens.Color(ui.ColorBorder), bg, 0)
		case s.State == SceneWorking && i == step:
			buf.WriteString(way+i, row, "●", tokens.Color(ui.ColorAccent), bg, 0)
		case s.State == SceneWorking && (i == step-1 || i == step+1):
			// The dot is wider than its column in most fonts.
		case i%2 == 0:
			buf.WriteString(way+i, row, "·", muted, bg, 0)
		}
	}
}

// Handle makes Esc close the window.
func (g *Guide) Handle(_ ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() && evt.Key.Code == tea.KeyEsc && evt.Key.Mod == 0 {
		return g.close()
	}
	return ui.EventResult{}
}

// HandleAction closes the window where the page would go back to its list.
func (g *Guide) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	if action.ID == activitylist.ActionBack {
		return g.close()
	}
	return ui.EventResult{}
}

func (g *Guide) close() ui.EventResult {
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return GuideClosedMsg{Target: g} }}
}

// Semantics names the guide.
func (g *Guide) Semantics() ui.Semantics { return g.body.Semantics() }
