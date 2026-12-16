package markdownlive

import (
	"github.com/alecthomas/chroma/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/ui"
)

// palette is the theme as the view paints it. It is built again when the
// theme or the font changes.
type palette struct {
	fg, bg, muted, accent, accent2 cell.Color
	success, warning, danger       cell.Color
	border, codeBg, codeBorder     cell.Color
	selBg, selFg, cursor           cell.Color
	code                           *chroma.Style
	ink                            map[chroma.TokenType]cell.Color
	nerd                           bool
	glyphs                         glyphs
	// version changes with every palette, so cached layouts know it.
	version uint64
}

var paletteVersion uint64

func newPalette(th *theme.Theme, tokens *ui.TokenSet) *palette {
	if th == nil {
		th = theme.DefaultDark()
	}
	if tokens == nil {
		tokens = ui.NewTokenSet(th)
	}
	paletteVersion++
	p := &palette{
		fg: tokens.Color(ui.ColorFg), bg: tokens.Color(ui.ColorBg), muted: tokens.Color(ui.ColorMuted),
		accent: tokens.Color(ui.ColorAccent), accent2: tokens.Color(ui.ColorAccent2),
		success: tokens.Color(ui.ColorSuccess), warning: tokens.Color(ui.ColorWarning), danger: tokens.Color(ui.ColorError),
		border: tokens.Color(ui.ColorBorder), cursor: tokens.Color(ui.ColorCursor),
		codeBg:     rendering.ThemeColorToCell(th.Colors.Code.Bg),
		codeBorder: rendering.ThemeColorToCell(th.Colors.Code.Border),
		code:       rendering.SourceStyle(th),
		ink:        make(map[chroma.TokenType]cell.Color),
		nerd:       tokens.NerdFont(),
		version:    paletteVersion,
	}
	p.selFg, p.selBg = tokens.TextSelectionColors(p.fg)
	if p.codeBg.IsDefault() {
		p.codeBg = tokens.Color(ui.ColorSubPaneBg)
	}
	if p.codeBorder.IsDefault() {
		p.codeBorder = p.border
	}
	p.glyphs = newGlyphs(p.nerd)
	return p
}

// tokenColor is the text color of one kind of code token.
func (p *palette) tokenColor(kind chroma.TokenType) cell.Color {
	if ink, ok := p.ink[kind]; ok {
		return ink
	}
	ink := p.fg
	if p.code != nil {
		if entry := p.code.Get(kind); entry.Colour.IsSet() {
			ink = rendering.LipglossColorToCell(entry.Colour.String())
		}
	}
	p.ink[kind] = ink
	return ink
}

// headingColor is the color of a heading of a level.
func (p *palette) headingColor(level int) cell.Color {
	switch level {
	case 1:
		return p.accent
	case 2:
		return p.accent2
	case 3:
		return p.fg
	default:
		return p.muted
	}
}

// alert is a GitHub alert: a block quote that starts with [!NOTE] or another
// kind.
type alert struct {
	label string
	icon  string
	color func(*palette) cell.Color
}

var alerts = map[string]alert{
	"NOTE":      {"Note", "", func(p *palette) cell.Color { return p.accent }},
	"TIP":       {"Tip", "", func(p *palette) cell.Color { return p.success }},
	"IMPORTANT": {"Important", "", func(p *palette) cell.Color { return p.accent2 }},
	"WARNING":   {"Warning", "", func(p *palette) cell.Color { return p.warning }},
	"CAUTION":   {"Caution", "", func(p *palette) cell.Color { return p.danger }},
}

// glyphs are the symbols the view draws. A Nerd Font gives icons; without
// one the view uses plain characters that every font has.
type glyphs struct {
	bullets            [3]string
	taskOpen, taskDone string
	image              string
	code               string
	diagram            string
	quote              string
	rule               string
	h1, h2             string
	alertIcons         bool
	link               string
	tableH, tableV     string
	corners            [9]string // ┌ ┬ ┐ ├ ┼ ┤ └ ┴ ┘
}

func newGlyphs(nerd bool) glyphs {
	g := glyphs{
		bullets:  [3]string{"•", "◦", "‣"},
		taskOpen: "[ ]", taskDone: "[x]",
		image: "", code: "", diagram: "",
		quote: "▎", rule: "─", h1: "━", h2: "─",
		tableH: "─", tableV: "│",
		corners: [9]string{"┌", "┬", "┐", "├", "┼", "┤", "└", "┴", "┘"},
	}
	if nerd {
		g.taskOpen, g.taskDone = "", ""
		g.image, g.code, g.diagram = "", "", ""
		g.alertIcons = true
		g.link = ""
	}
	return g
}
