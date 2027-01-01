package ui

import (
	"cmp"

	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/rendering"
	"crude/tui/theme"
)

// SemanticColor is a design-system color role. Feature code may only request
// these roles (never raw hex) when painting through ui controls.
type SemanticColor uint8

const (
	ColorFg SemanticColor = iota
	ColorBg
	ColorMuted
	ColorAccent
	ColorAccent2
	ColorSuccess
	ColorError
	ColorWarning
	ColorBorder
	ColorSelection
	ColorTextSelection
	ColorTextSelectionFg
	ColorHover
	ColorShadow
	ColorSubPaneBg
	// ColorFrameBg is the fill of the shell around its panels: the header, the
	// navigation rail, the footer and the gaps.
	ColorFrameBg
	ColorPopupBg
	ColorPopupBorder
	ColorPopupBorderFocused
	ColorPopupTitle
	ColorPopupTitleFocused
	ColorPopupDivider
	ColorPopupSubtleBg
	ColorPopupButtonBg
	ColorPopupButtonFg
	ColorIncompleteBg
	ColorCursor
	// Diff colour roles mapped from theme.Colors.Diff so chat tool-body rows
	// resolve through TokenSet and follow theme preset switches.
	ColorDiffFile
	ColorDiffHunk
	ColorDiffContext
	ColorDiffAddition
	ColorDiffDeletion
	// Diff background bands tint the full row behind changed lines.
	ColorDiffAdditionBg
	ColorDiffDeletionBg
	ColorToolTitle
	ColorToolOperand
	ColorActivityText // Supporting strip text, more distinct than muted metadata.
	ColorRemoteHeaderBg
	ColorStatusGit
)

// ControlState is the interactive state matrix used for token resolution.
type ControlState uint8

const (
	StateDefault ControlState = iota
	StateHovered
	StateFocused
	StatePressed
	StateSelected
	StateDisabled
	StateInvalid
)

// ResolveControlState applies precedence: disabled > focused > selected > pressed > hovered > default.
func ResolveControlState(disabled, focused, selected, pressed, hovered bool) ControlState {
	switch {
	case disabled:
		return StateDisabled
	case focused:
		return StateFocused
	case selected:
		return StateSelected
	case pressed:
		return StatePressed
	case hovered:
		return StateHovered
	default:
		return StateDefault
	}
}

// TokenSet is a versioned, resolved palette of cell colors derived from a Theme.
// Call Rebuild when the theme pointer changes or its contents are swapped.
// ColorVersion bumps on every rebuild. MetricVersion changes when spacing,
// measurements or glyph choices can affect layout, not on color switches.
type TokenSet struct {
	Version       uint64
	ColorVersion  uint64
	MetricVersion uint64
	theme         *theme.Theme
	colors        map[SemanticColor]cell.Color
	selectionInk  map[cell.Color]cell.Color
	lastMetrics   theme.Metrics
	lastSpacing   theme.Spacing
	lastGlyphs    theme.Glyphs
	lastFontSet   bool
	lastNerdFont  bool
	crudeFont     bool
	showFileIcons bool
	fileIconInk   cell.Color
	fileIcons     map[string]string
}

// NewTokenSet resolves colors from th.
func NewTokenSet(th *theme.Theme) *TokenSet {
	ts := &TokenSet{theme: th, colors: make(map[SemanticColor]cell.Color)}
	ts.Rebuild(th)
	return ts
}

// Rebuild re-resolves all semantic colors and bumps Version.
func (ts *TokenSet) Rebuild(th *theme.Theme) {
	ts.theme = th
	ts.selectionInk = nil
	ts.Version++
	ts.ColorVersion++
	if th == nil {
		ts.colors = map[SemanticColor]cell.Color{}
		ts.lastMetrics = theme.Metrics{}
		ts.lastSpacing = theme.Spacing{}
		ts.lastGlyphs = theme.Glyphs{}
		ts.lastFontSet, ts.lastNerdFont, ts.crudeFont = false, false, false
		ts.showFileIcons = false
		ts.MetricVersion++
		return
	}
	font := th.Tree.Config.UseNerdFont
	fontSet, nerdFont := font != nil, fileicons.NerdFont(font)
	showFileIcons := th.Tree.Config.ShowIcons && nerdFont
	// Resolve once for every host, including a font change on the same
	// theme pointer. Never mutate the shared preset to select an icon set.
	glyphs := theme.WithFontGlyphs(th.Glyphs, nerdFont)
	metricsChanged := th.Metrics != ts.lastMetrics || th.Spacing != ts.lastSpacing || glyphs != ts.lastGlyphs ||
		fontSet != ts.lastFontSet || nerdFont != ts.lastNerdFont || showFileIcons != ts.showFileIcons
	ts.lastMetrics, ts.lastSpacing, ts.lastGlyphs = th.Metrics, th.Spacing, glyphs
	ts.lastFontSet, ts.lastNerdFont = fontSet, nerdFont
	ts.crudeFont = fileicons.CrudeFont(th.Tree.Config.UseCrudeFont)
	ts.showFileIcons = showFileIcons
	ts.fileIconInk = rendering.ThemeColorToCell(th.Tree.Colors.IconFile)
	if metricsChanged || ts.MetricVersion == 0 {
		ts.MetricVersion++
	}
	c := th.Colors
	toolTitle, toolOperand := c.ToolTextColors()
	ts.colors = map[SemanticColor]cell.Color{
		ColorFg:                 rendering.ThemeColorToCell(c.Fg),
		ColorBg:                 rendering.ThemeColorToCell(c.Bg),
		ColorMuted:              rendering.ThemeColorToCell(c.Muted),
		ColorAccent:             rendering.ThemeColorToCell(c.Accent),
		ColorAccent2:            rendering.ThemeColorToCell(c.Accent2),
		ColorSuccess:            rendering.ThemeColorToCell(c.Success),
		ColorError:              rendering.ThemeColorToCell(c.Error),
		ColorWarning:            rendering.ThemeColorToCell(c.Warning),
		ColorBorder:             rendering.ThemeColorToCell(c.Border),
		ColorSelection:          rendering.ThemeColorToCell(c.Selection),
		ColorTextSelection:      rendering.ThemeColorToCell(c.TextSelection),
		ColorTextSelectionFg:    rendering.ThemeColorToCell(c.TextSelectionFg),
		ColorHover:              rendering.ThemeColorToCell(c.Hover),
		ColorShadow:             rendering.ThemeColorToCell(c.Shadow),
		ColorSubPaneBg:          rendering.ThemeColorToCell(c.SubPaneBg),
		ColorFrameBg:            rendering.ThemeColorToCell(c.FrameBg),
		ColorPopupBg:            rendering.ThemeColorToCell(c.PopupBg),
		ColorPopupBorder:        rendering.ThemeColorToCell(c.PopupBorder),
		ColorPopupBorderFocused: rendering.ThemeColorToCell(c.PopupBorderFocused),
		ColorPopupTitle:         rendering.ThemeColorToCell(c.PopupTitle),
		ColorPopupTitleFocused:  rendering.ThemeColorToCell(c.PopupTitleFocused),
		ColorPopupDivider:       rendering.ThemeColorToCell(c.PopupDivider),
		ColorPopupSubtleBg:      rendering.ThemeColorToCell(c.PopupSubtleBg),
		ColorPopupButtonBg:      rendering.ThemeColorToCell(c.PopupButtonBg),
		ColorPopupButtonFg:      rendering.ThemeColorToCell(c.PopupButtonFg),
		ColorIncompleteBg:       rendering.ThemeColorToCell(c.IncompleteBg),
		ColorCursor:             rendering.ThemeColorToCell(c.Muted),
		ColorDiffFile:           rendering.ThemeColorToCell(c.Diff.File),
		ColorDiffHunk:           rendering.ThemeColorToCell(c.Diff.Hunk),
		ColorDiffContext:        rendering.ThemeColorToCell(c.Diff.Context),
		ColorDiffAddition:       rendering.ThemeColorToCell(c.Diff.Add),
		ColorDiffDeletion:       rendering.ThemeColorToCell(c.Diff.Delete),
		ColorDiffAdditionBg:     rendering.ThemeColorToCell(c.Diff.AddBg),
		ColorDiffDeletionBg:     rendering.ThemeColorToCell(c.Diff.DeleteBg),
		ColorToolTitle:          rendering.ThemeColorToCell(toolTitle),
		ColorToolOperand:        rendering.ThemeColorToCell(toolOperand),
		ColorActivityText:       rendering.ThemeColorToCell(c.Muted).Blend(rendering.ThemeColorToCell(c.Fg), 0.3),
		ColorRemoteHeaderBg:     rendering.ThemeColorToCell(c.Bg).Blend(rendering.ThemeColorToCell(c.Fg), 0.055),
		ColorStatusGit:          rendering.ThemeColorToCell(c.StatusGit),
	}
}

// WindowTokens is the token set of a whole page that stands in a window: its
// background is the fill of every other window, and its fields are a step
// lighter than that.
func WindowTokens(page *TokenSet) *TokenSet {
	if page == nil || page.theme == nil {
		return page
	}
	th := *page.theme
	th.Colors.Bg, th.Colors.Gutter = th.Colors.PopupBg, nil // the line numbers stand on the window too
	ts := NewTokenSet(&th)
	fill, ink := ts.Color(ColorPopupBg), ts.Color(ColorFg)
	ts.colors[ColorPopupSubtleBg] = fill.Blend(ink, .07)
	ts.colors[ColorHover] = fill.Blend(ink, .11)
	return ts
}

// Color returns a resolved cell color for the semantic role.
func (ts *TokenSet) Color(role SemanticColor) cell.Color {
	if ts == nil {
		return cell.NoColor
	}
	if c, ok := ts.colors[role]; ok {
		return c
	}
	return cell.NoColor
}

// Theme returns the underlying theme pointer.
func (ts *TokenSet) Theme() *theme.Theme {
	if ts == nil {
		return nil
	}
	return ts.theme
}

// SearchIcon identifies an unlabeled query, even without the icon font.
func SearchIcon(ts *TokenSet) string {
	return ActionIcon{Text: "/", Nerd: DefaultGlyphsFromTokens(ts).Search}.ForFont(ts.NerdFont())
}

// SearchGlyph identifies a bare query at the start of a field.
func SearchGlyph(ts *TokenSet) string {
	return SearchIcon(ts) + " "
}

// SearchGlyphEnd decorates a labelled search field without taking a spare
// column when the icon font is off.
func SearchGlyphEnd(ts *TokenSet) string {
	if ts.NerdFont() {
		return trailingPrompt(SearchIcon(ts), true)
	}
	return ""
}

// ReplaceGlyphEnd disambiguates the unlabeled second field in Find.
func ReplaceGlyphEnd(ts *TokenSet) string {
	icon := ActionIcon{Text: "->", Nerd: DefaultGlyphsFromTokens(ts).Replace}
	return trailingPrompt(icon.ForFont(ts.NerdFont()), ts.NerdFont())
}

// Non-Mono Nerd Fonts can draw into the next cell. Keep it inside the field.
func trailingPrompt(icon string, nerd bool) string {
	if nerd {
		return " " + icon + " "
	}
	return " " + icon
}

// Spacing helpers from the active theme.
func (ts *TokenSet) PadLR() int {
	if ts == nil || ts.theme == nil {
		return 2
	}
	return ts.theme.Spacing.PadLR
}

// Gutter is the blank that the terminal keeps at the right of its last column.
func (ts *TokenSet) Gutter() int {
	if ts == nil || ts.theme == nil {
		return 0
	}
	return ts.theme.Spacing.Gutter
}

func (ts *TokenSet) ButtonGap() int {
	if ts == nil || ts.theme == nil {
		return 2
	}
	return ts.theme.Spacing.ButtonGap
}

func (ts *TokenSet) FieldGap() int {
	if ts == nil || ts.theme == nil {
		return 1
	}
	return ts.theme.Spacing.FieldGap
}

func (ts *TokenSet) DialogPad() int {
	if ts == nil || ts.theme == nil {
		return 2
	}
	return ts.theme.Spacing.DialogPad
}

// FormIndent is the one-column inset of subsection labels under a section
// title (settings rail items under "AI"/"IDE", form fields under a separator).
func (ts *TokenSet) FormIndent() int {
	if ts == nil || ts.theme == nil {
		return 1
	}
	return ts.theme.Spacing.FormIndent
}

// FormTitlePad is the inherited top inset inside a form/settings body.
func (ts *TokenSet) FormTitlePad() int {
	if ts == nil || ts.theme == nil {
		return 1
	}
	return ts.theme.Spacing.FormTitlePad
}

// Glyphs returns the active glyph token table.
func (ts *TokenSet) Glyphs() theme.Glyphs {
	if ts == nil || ts.theme == nil {
		return theme.DefaultGlyphs()
	}
	// Most glyphs are live theme overrides. Read only the font-dependent
	// controls from the set resolved by Rebuild.
	g, def := ts.theme.Glyphs, theme.DefaultGlyphs()
	if ts.Curves() && g.CornerTL == def.CornerTL && g.CornerTR == def.CornerTR && g.CornerBL == def.CornerBL && g.CornerBR == def.CornerBR {
		g.CornerTL, g.CornerTR, g.CornerBL, g.CornerBR = "╭", "╮", "╰", "╯"
	}
	g.Close, g.Errand, g.ErrandWorking = ts.lastGlyphs.Close, ts.lastGlyphs.Errand, ts.lastGlyphs.ErrandWorking
	g.FoldExpanded, g.FoldCollapsed = ts.lastGlyphs.FoldExpanded, ts.lastGlyphs.FoldCollapsed
	g.AccordionClosed, g.AccordionOpen = ts.lastGlyphs.AccordionClosed, ts.lastGlyphs.AccordionOpen
	if g.TreeExpanded == def.TreeExpanded {
		g.TreeExpanded = ts.lastGlyphs.TreeExpanded
	}
	if g.TreeCollapsed == def.TreeCollapsed {
		g.TreeCollapsed = ts.lastGlyphs.TreeCollapsed
	}
	// Control markers are newer than some theme tables; a blank marker would
	// silently erase a switch's state, so missing ones use the reference set.
	// Keep this value lookup allocation-free. Taking field addresses in a
	// temporary pointer table makes the entire glyph table escape on each paint.
	if g.SwitchOn == "" {
		g.SwitchOn = def.SwitchOn
	}
	if g.SwitchOff == "" {
		g.SwitchOff = def.SwitchOff
	}
	if g.CycleLeft == "" {
		g.CycleLeft = def.CycleLeft
	}
	if g.CycleRight == "" {
		g.CycleRight = def.CycleRight
	}
	if g.Modified == "" {
		g.Modified = def.Modified
	}
	if g.FocusEdge == "" {
		g.FocusEdge = def.FocusEdge
	}
	return g
}

// Typography returns the active typography token table.
func (ts *TokenSet) Typography() theme.Typography {
	if ts == nil || ts.theme == nil {
		return theme.DefaultTypography()
	}
	return ts.theme.Type
}

// Metrics returns the active layout metric token table.
func (ts *TokenSet) Metrics() theme.Metrics {
	if ts == nil || ts.theme == nil {
		return theme.DefaultMetrics()
	}
	return ts.theme.Metrics
}

// MetricsChangedSince reports whether layout metrics changed since version.
func (ts *TokenSet) MetricsChangedSince(version uint64) bool {
	if ts == nil {
		return false
	}
	return ts.MetricVersion != version
}

// Curves is the common shape policy. A line theme needs square joins. The
// renderer must also support the specific primitive (font, raster or shape cell).
func (ts *TokenSet) Curves() bool {
	return ts != nil && ts.theme != nil && !ts.Lines() && ts.theme.Shapes != theme.SquareShapes
}

// ShapeCells reports whether the renderer understands direct shape markers.
func (ts *TokenSet) ShapeCells() bool { return ts.Curves() && ts.theme.Shapes == theme.ShapeCells }

// Chips reports whether buttons use a fill instead of brackets. A square
// chip keeps its padding, text and hit target.
func (ts *TokenSet) Chips() bool { return ts.NerdFont() && !ts.Lines() }

// ButtonColors returns fg/bg for a button in the given interactive state.
func (ts *TokenSet) ButtonColors(st ControlState) (fg, bg cell.Color) {
	fg = ts.Color(ColorPopupButtonFg)
	bg = ts.Color(ColorPopupButtonBg)
	switch st {
	case StateDisabled:
		fg = ts.Color(ColorMuted)
		bg = ts.Color(ColorSubPaneBg)
	case StateFocused, StatePressed:
		fg = ts.Color(ColorBg)
		bg = ts.Color(ColorAccent)
	case StateHovered:
		bg = ts.Color(ColorHover)
		fg = ts.Color(ColorFg)
	case StateSelected:
		bg = ts.Color(ColorSelection)
		fg = ts.Color(ColorFg)
	}
	return fg, bg
}

// InputColors returns fg/bg/border for a text field in the given state.
func (ts *TokenSet) InputColors(st ControlState) (fg, bg, border cell.Color) {
	fg = ts.Color(ColorFg)
	bg = ts.Color(ColorPopupBg)
	border = ts.Color(ColorPopupBorder)
	switch st {
	case StateDisabled:
		fg = ts.Color(ColorMuted)
		border = ts.Color(ColorBorder)
	case StateFocused:
		border = ts.Color(ColorPopupBorderFocused)
	case StateInvalid:
		border = ts.Color(ColorError)
	case StateHovered:
		bg = ts.Color(ColorPopupSubtleBg)
	}
	return fg, bg, border
}

// ListRowColors returns fg/bg for a list row.
// Precedence is enforced by the caller via ResolveControlState; colors here
// must keep focused (keyboard) visually stronger and distinct from selected
// (current item in an unfocused region) and hovered.
func (ts *TokenSet) ListRowColors(st ControlState) (fg, bg cell.Color) {
	fg = ts.Color(ColorFg)
	// Lists are opaque controls. Leaving the default background unset replaces
	// already-painted popup cells with inheriting cells, allowing content below
	// a floating window to bleed through behind each label.
	bg = ts.Color(ColorPopupBg)
	switch st {
	case StateDisabled:
		fg = ts.Color(ColorMuted)
	case StateFocused:
		// The row that the keys act on has the fill of the cursor row in the
		// file tree. The accent is for the one thing that is open or on.
		bg = ts.TreeCursorBg()
	case StateSelected:
		bg = ts.Color(ColorSelection)
	case StateHovered:
		bg = ts.Color(ColorHover)
	}
	return fg, bg
}

// ResourceLabel marks an open destination without an icon: its name is bold.
// Keep the contrasting ink of a focused control when it has a focus fill.
func (ts *TokenSet) ResourceLabel(ink cell.Color, focused bool) (cell.Color, cell.Attrs) {
	if !focused {
		ink = ts.Color(ColorFg)
	}
	return ink, cell.AttrBold
}

// MenuInk is the shared text language for lists, menus, and compact docks:
// primary labels/values use ColorFg, meta/inherited/accelerators use
// ColorMuted, and focused/selected rows keep meta readable on the row fill.
func (ts *TokenSet) MenuInk(st ControlState, fg cell.Color) (primary, muted cell.Color) {
	if ts == nil {
		return fg, fg
	}
	primary = fg
	muted = ts.Color(ColorMuted)
	if st == StateFocused || st == StateSelected {
		muted = fg
	}
	if st == StateDisabled {
		primary = muted
	}
	return primary, muted
}

// TextSelectionColors keeps readable ink unchanged. When the selection fill
// would obscure it, move the ink toward the theme's contrasting foreground
// just enough to remain readable, retaining its color rather than flattening
// every syntax token to the same foreground.
// OccurrenceFill is the quiet background of the other occurrences of the
// symbol at the caret. A write is slightly stronger than a read. Both stay
// below find matches and selection, which remain the explicit marks.
func (ts *TokenSet) OccurrenceFill(write bool) cell.Color {
	alpha := float32(0.12)
	if write {
		alpha = 0.22
	}
	return ts.Color(ColorBg).Blend(ts.Color(ColorFg), alpha)
}

// FindMatchFill returns the background of one search match. The selected match
// uses the accent; every other match uses the secondary accent at reduced
// strength, so the two are different hues on every theme and a transcript full
// of matches never reads as one undifferentiated block. Editor, comparison and
// chat find all take this one pair, so a match looks the same everywhere.
func (ts *TokenSet) FindMatchFill(current bool) cell.Color {
	if current {
		return ts.Color(ColorAccent)
	}
	return ts.Color(ColorAccent2).Blend(ts.Color(ColorBg), 0.45)
}

func (ts *TokenSet) TextSelectionColors(fg cell.Color) (cell.Color, cell.Color) {
	bg := ts.Color(ColorTextSelection)
	if fg.IsDefault() {
		return ts.Color(ColorTextSelectionFg), bg
	}
	if ink, ok := ts.selectionInk[fg]; ok {
		return ink, bg
	}
	ink := fg
	if cell.ContrastRatio(fg, bg) < 4.5 {
		target := ts.Color(ColorTextSelectionFg)
		// An invalid custom fallback must still produce readable ink.
		if target.IsDefault() || cell.ContrastRatio(target, bg) < 4.5 {
			target = cell.ContrastInk(bg)
		}
		lo, hi := float32(0), float32(1)
		for range 12 {
			mid := (lo + hi) / 2
			if cell.ContrastRatio(fg.Blend(target, mid), bg) >= 4.5 {
				hi = mid
			} else {
				lo = mid
			}
		}
		ink = fg.Blend(target, hi)
	}
	// Source palettes are small, but untrusted rich text can supply arbitrary
	// colors. Bound the cache and rebuild it with the theme.
	if len(ts.selectionInk) < 256 {
		if ts.selectionInk == nil {
			ts.selectionInk = make(map[cell.Color]cell.Color)
		}
		ts.selectionInk[fg] = ink
	}
	return ink, bg
}

// NerdFont reports the resolved font mode, independent of file icon visibility.
func (ts *TokenSet) NerdFont() bool { return ts != nil && ts.lastNerdFont }

// AgentLogo returns the logo of a provider or an agent program, two cells wide,
// or "" when the terminal cannot draw it or the person wants plain characters.
func (ts *TokenSet) AgentLogo(name string) string {
	if !ts.NerdFont() || !ts.CrudeFont() {
		return ""
	}
	return fileicons.AgentLogo(name)
}

// ModelLogo returns the logo of the maker of a model, two cells wide, or "" when
// nobody knows it or there are no logos.
func (ts *TokenSet) ModelLogo(model string) string {
	if !ts.NerdFont() || !ts.CrudeFont() {
		return ""
	}
	return fileicons.ModelLogo(model)
}

// AwayIcon is the variant of a chat's icon for a chat that began in another
// program: its logo with a tilted arrow in the corner. Without the logos it is
// the sign of a link that leads outside.
func (ts *TokenSet) AwayIcon(icon string) string {
	return cmp.Or(fileicons.AwayLogo(icon), OutsideIcon.ForFont(ts.NerdFont()))
}

// ErrandMark is the icon of Errand, the drop of Crude: full, or low while the
// clock shows that it works. It is two cells wide in Crude's own font, as the
// logos are. Among the letters of a plain rail it is a letter too, small while
// the drop is low.
func (ts *TokenSet) ErrandMark(low bool) string {
	if !ts.NerdFont() {
		if low {
			return "e"
		}
		return "E"
	}
	name, mark := "crude", ts.Glyphs().Errand
	if low {
		name, mark = "crude-half", ts.Glyphs().ErrandWorking
	}
	return cmp.Or(ts.AgentLogo(name), mark)
}

// ChatIcon is the icon of the chats: a stack of three layers, the work with AI
// that a person can open again. It is two cells wide in Crude's own font.
func (ts *TokenSet) ChatIcon() ActionIcon {
	return ActionIcon{Text: "C", Nerd: cmp.Or(ts.AgentLogo("chat"), chatStackGlyph)}
}

// chatStackGlyph is the same stack as one glyph of the Nerd Font.
const chatStackGlyph = "\U000f0f58"

// CrudeFont reports whether the terminal draws Crude RTL's own symbols, one cell
// each. A terminal that gives private-use characters two cells gets the plain
// ones.
func (ts *TokenSet) CrudeFont() bool {
	return ts != nil && ts.crudeFont && rendering.VisibleWidth(string(fileicons.ScrollTrack)) == 1
}

// CountdownInk uses the secondary accent for a live timer and warning ink
// for its final thirty seconds. The time remains readable without color.
func (ts *TokenSet) CountdownInk(seconds int) cell.Color {
	if seconds <= 30 {
		return ts.Color(ColorWarning)
	}
	return ts.Color(ColorAccent2)
}

// Lines reports that windows and panels are separated by lines, not by fills
// (theme.Theme).
func (ts *TokenSet) Lines() bool { return ts != nil && ts.theme != nil && ts.theme.Lines }
