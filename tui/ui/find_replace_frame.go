package ui

import (
	"fmt"
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
)

// Component IDs inside a find/replace frame.
const (
	FRFrameID      = "find-replace"
	FRFindField    = "find-replace/find"
	FRReplaceField = "find-replace/replace"

	// FRToggleCase / FRToggleWord / FRToggleRegex are the case-sensitivity,
	// whole-word, and regex filters ("Aa", "ab", ".*"). FRToggleReplace shows
	// and hides the replace row.
	FRToggleCase    ComponentID = "find-replace/toggle-case"
	FRToggleWord    ComponentID = "find-replace/toggle-word"
	FRToggleRegex   ComponentID = "find-replace/toggle-regex"
	FRToggleReplace ComponentID = "find-replace/toggle-replace"

	// FRStatus is the match counter ("3 of 10", "No results"), or a longer
	// text such as why a pattern is wrong.
	FRStatus ComponentID = "find-replace/status"

	// FRActions owns the previous, next, Close and Replace buttons.
	FRActions ComponentID = "find-replace/actions"
)

// ActionOpenFind asks the shell to open the Find window over the document that
// has the focus. A document that Find can search implements FindTarget.
const ActionOpenFind = "find.open-window"

// FindQuery is what the Find window looks for.
type FindQuery struct {
	Text, Replace                   string
	CaseSensitive, WholeWord, Regex bool
}

// FindState is what a document found. Current is the selected match, from 0,
// or -1. Status stands in place of the count while it is not known.
type FindState struct {
	Count, Current int
	Status, Error  string
	// Plain is a document that finds plain text only: no whole words and no
	// patterns.
	Plain bool
}

// FindTarget is a document that the Find window searches. Every document has
// the same window; only what a match is belongs to the document.
type FindTarget interface {
	// FindTitle names the document.
	FindTitle() string
	// FindQuery is the last search of the document, to go on with. A selected
	// word can take its place.
	FindQuery() FindQuery
	SetFind(q FindQuery)
	StepFind(forward bool)
	FindState() FindState
	// CloseFind removes the marks of the matches.
	CloseFind()
}

// FindReplacer is a FindTarget whose text can change. ReplaceFind replaces the
// selected match, or all, and returns how many it replaced.
type FindReplacer interface {
	FindTarget
	ReplaceFind(all bool) int
}

// FindReplaceFrameSpec is the state that the Find strip shows.
type FindReplaceFrameSpec struct {
	Title        string // the document that the search covers
	FindValue    string
	ReplaceValue string
	ReplaceMode  bool
	FocusedField int // 0=find, 1=replace
	Width        int
	// Phone builds the find bar of a phone (find_phone.go).
	Phone bool

	// Filter toggles, mirrored from the editor's SearchState.
	CaseSensitive bool
	WholeWord     bool
	Regex         bool

	// CanReplace offers the replace row.
	CanReplace bool
	// Plain has no filter for whole words and patterns.
	Plain bool

	// Match counter; CurrentIdx is 0-based, -1 when there are no matches.
	MatchCount int
	CurrentIdx int
	Error      string

	// StatusText replaces the derived counter when the owning search cannot
	// state a settled count yet (still counting, or waiting for text the
	// renderer has not drawn). Empty uses the counter.
	StatusText string
}

// BuildFindReplaceFrame builds the Find strip: a band over the whole width of
// a document, below its tabs, in every kind of document. The query and its
// filters come first, then the previous and next match with the count, and
// Close at the end. Replace has a row of its own with the same columns. A
// hairline below each row separates it from the next one and from the
// document. A narrow document puts the controls below the query, and a phone
// gets the bar of find_phone.go.
func BuildFindReplaceFrame(th *theme.Theme, spec FindReplaceFrameSpec) *ComponentWidget {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := NewTokenSet(th)
	if spec.Title == "" {
		spec.Title = "Find"
	}
	body := newFindBody(spec, tokens)
	if spec.Phone {
		return focusFindField(newPhoneFindFrame(th, tokens, body, spec.Title, spec.Width), spec)
	}
	frame := NewWindowFrame(NewID(RootID, FRFrameID), FrameSheet, tokens)
	frame.SetBare()
	frame.SetFill(ColorBg)
	frame.SetTitle(spec.Title)
	frame.SetContent(body)
	size := body.Measure(LayoutContext{Theme: th}, Loose(spec.Width, 1<<12))
	return focusFindField(NewComponentWidget(th, frame, spec.Width, size.H), spec)
}

// focusFindField focuses the field that spec names, Find by default.
func focusFindField(cw *ComponentWidget, spec FindReplaceFrameSpec) *ComponentWidget {
	if spec.FocusedField == 1 && spec.ReplaceMode {
		cw.Focus(FRReplaceField)
	} else {
		cw.Focus(FRFindField)
	}
	return cw
}

// matchCountText is the live match counter.
func matchCountText(matchCount, currentIdx int) string {
	switch {
	case matchCount <= 0:
		return "No results"
	case currentIdx < 0:
		return fmt.Sprintf("%d matches", matchCount)
	default:
		return fmt.Sprintf("%d of %d", currentIdx+1, matchCount)
	}
}

const (
	findInset     = 1  // the text starts with the text of the tabs above
	findChipCols  = 4  // a filter: its label with a column on each side
	findIconCols  = 3  // a bare icon with a column on each side
	findFieldCols = 20 // the least width of the query beside its controls
	findFieldMax  = 64 // its width in a wide document; a longer text gets more
	// findSideCols is the room after the query: the line, then the steps with
	// the count and Close, or the two Replace buttons.
	findSideCols = 32
)

// findBody is Find and Replace for every size.
type findBody struct {
	Base
	tokens        *TokenSet
	phone         bool
	surface       SemanticColor
	lines         []int         // the hairlines
	split         Rect          // the line after the query
	find, replace *findFieldBox // replace is nil in Find
	status        *Label
	toggles       []*ToggleButton // case, whole word, regex, and Replace when the text can change
	icons         [3]*Button      // previous, next, Close
	replaceOne    *Button
	replaceAll    *Button
}

func newFindBody(spec FindReplaceFrameSpec, tokens *TokenSet) *findBody {
	th := tokens.Theme()
	find := NewSearchInput(FRFindField, tokens)
	find.SetPlaceholder("Find")
	if !spec.Phone {
		find.SetPlaceholder("Find in " + spec.Title)
	}
	find.SetValue(spec.FindValue)
	b := &findBody{Base: NewBase(FRActions), tokens: tokens, phone: spec.Phone,
		surface: ColorBg,
		status:  NewLabel(FRStatus, "", th)}
	if spec.Phone {
		b.surface = ColorPopupBg
	}
	b.find = newFindFieldBox(FRFindBox, find, "", spec.Phone, tokens)
	b.icons = newFindIcons(spec.Phone, b.surface, tokens)

	toggle := func(id ComponentID, label, action string, on bool) {
		t := NewToggleButton(id, label, action, tokens)
		t.SetChecked(on)
		t.SetChip(true)
		t.SetSurfaceBackground(b.surface)
		b.toggles = append(b.toggles, t)
	}
	toggle(FRToggleCase, "Aa", "find.toggle-case", spec.CaseSensitive)
	if !spec.Plain {
		toggle(FRToggleWord, "ab", "find.toggle-word", spec.WholeWord)
		toggle(FRToggleRegex, ".*", "find.toggle-regex", spec.Regex)
	}
	replaceIcon := ActionIcon{Text: "->", Nerd: "\ueb3d "}.ForFont(tokens.NerdFont())
	if spec.CanReplace || spec.ReplaceMode {
		toggle(FRToggleReplace, replaceIcon, "find.toggle-replace", spec.ReplaceMode)
	}

	b.status.SetColorRole(ColorMuted)
	if spec.FindValue != "" {
		b.status.SetText(matchCountText(spec.MatchCount, spec.CurrentIdx))
	}
	if spec.StatusText != "" {
		b.status.SetText(spec.StatusText)
	}
	if spec.Error != "" {
		b.status.SetText("Not a valid pattern: " + spec.Error)
		b.status.SetColorRole(ColorError)
	}
	if spec.ReplaceMode {
		field := NewTextField(FRReplaceField, tokens)
		field.SetPlaceholder("Replace with")
		field.SetValue(spec.ReplaceValue)
		b.replace = newFindFieldBox(FRReplaceBox, field, strings.TrimSpace(replaceIcon), spec.Phone, tokens)
		b.replaceOne = NewButton(NewID(FRActions, "one"), "Replace", "find.replace.one")
		b.replaceAll = NewButton(NewID(FRActions, "all"), "Replace all", "find.replace.all")
		b.replaceOne.SetVariant(VariantPrimary)
		b.replaceAll.SetVariant(VariantSecondary)
		for _, button := range []*Button{b.replaceOne, b.replaceAll} {
			button.SetTokens(tokens)
			button.SetSurfaceBackground(tokens.Color(b.surface))
		}
	}
	for _, button := range []*Button{b.icons[0], b.icons[1], b.replaceOne, b.replaceAll} {
		if button != nil {
			button.SetDisabled(spec.MatchCount == 0)
		}
	}
	return b
}

// controlID is the filter or button of a find action, or empty.
func (b *findBody) controlID(action string) ComponentID {
	for _, toggle := range b.toggles {
		if toggle.actionID == action {
			return toggle.ID()
		}
	}
	if button := b.button(action); button != nil {
		return button.ID()
	}
	return ""
}

// button is the control of a find action, or nil.
func (b *findBody) button(action string) *Button {
	for _, button := range []*Button{b.icons[0], b.icons[1], b.icons[2], b.replaceOne, b.replaceAll} {
		if button != nil && button.actionID == action {
			return button
		}
	}
	return nil
}

// Children implements Parent.
func (b *findBody) Children() []Component {
	children := []Component{b.find, b.icons[0], b.icons[1], b.icons[2], b.status}
	for _, toggle := range b.toggles {
		children = append(children, toggle)
	}
	if b.replace != nil {
		children = append(children, b.replace, b.replaceOne, b.replaceAll)
	}
	return children
}

// findStrip is where the strip puts its parts in a document of width columns.
type findStrip struct {
	narrow      bool // the controls stand below the query
	field, side int  // the end of the query and the start of what follows it
	message     bool // the status needs a row of its own
	rows        int
}

func (b *findBody) strip(width int) findStrip {
	chips := len(b.toggles) * findChipCols
	s := findStrip{rows: 2}
	s.narrow = width < findInset+findFieldCols+chips+findSideCols
	statusW := rendering.VisibleWidth(b.status.Text())
	if s.narrow {
		s.rows++
		s.field = max(0, width-findIconCols)
		s.message = chips+2*findIconCols+1+statusW+findInset > width
	} else {
		text := b.find.field.Edit().Len()
		if b.replace != nil {
			text = max(text, b.replace.field.Edit().Len())
		}
		s.field = findInset + min(max(findFieldMax, text+5), width-findInset-chips-findSideCols)
		s.side = s.field + chips + 1
		s.message = s.side+1+2*findIconCols+1+statusW > width-findIconCols-1
	}
	if b.replace != nil {
		s.rows += 2
		if s.narrow {
			s.rows++
		}
	}
	if s.message {
		s.rows++
	}
	return s
}

// Measure reports the rows of the strip.
func (b *findBody) Measure(_ LayoutContext, cs Constraints) Size {
	if b.phone {
		return cs.ClampSize(Size{W: cs.MaxW, H: b.phoneRows(cs.MaxW)})
	}
	return cs.ClampSize(Size{W: cs.MaxW, H: b.strip(cs.MaxW).rows})
}

// Layout places the rows of the strip.
func (b *findBody) Layout(ctx LayoutContext, r Rect) {
	b.SetBounds(r)
	b.lines, b.split = b.lines[:0], Rect{}
	if b.phone {
		b.layoutPhone(ctx, r)
		return
	}
	s := b.strip(r.W)
	b.find.Layout(ctx, Rect{X: findInset, W: max(0, s.field-findInset), H: 1})
	b.icons[2].Layout(ctx, Rect{X: r.W - findIconCols, W: findIconCols, H: 1})
	x, y := s.field, 0
	if s.narrow {
		x, y = 0, 1
	}
	for _, toggle := range b.toggles {
		toggle.Layout(ctx, Rect{X: x, Y: y, W: findChipCols, H: 1})
		x += findChipCols
	}
	if !s.narrow {
		b.split = Rect{X: s.side, W: 1, H: 1}
		x = s.side + 1
	}
	for i := range 2 {
		b.icons[i].Layout(ctx, Rect{X: x, Y: y, W: findIconCols, H: 1})
		x += findIconCols
	}
	x++
	y++
	if s.message {
		b.status.Layout(ctx, Rect{X: findInset, Y: y, W: max(0, r.W-2*findInset), H: 1})
		y++
	} else {
		b.status.Layout(ctx, Rect{X: x, Y: y - 1, W: rendering.VisibleWidth(b.status.Text()), H: 1})
	}
	b.lines = append(b.lines, y)
	y++
	if b.replace == nil {
		return
	}
	field, at, buttons := Rect{X: findInset, Y: y, W: max(0, s.side-1-findInset), H: 1}, s.side+2, y
	if s.narrow {
		y++
		field.W, at, buttons = max(0, r.W-2*findInset), findInset, y
	} else {
		b.split.H = 3
	}
	b.replace.Layout(ctx, field)
	one, all := b.replaceOne.Measure(ctx, Loose(r.W, 1)).W, b.replaceAll.Measure(ctx, Loose(r.W, 1)).W
	b.replaceOne.Layout(ctx, Rect{X: at, Y: buttons, W: min(one, max(0, r.W-at)), H: 1})
	b.replaceAll.Layout(ctx, Rect{X: at + one + 1, Y: buttons, W: min(all, max(0, r.W-at-one-1)), H: 1})
	b.lines = append(b.lines, y+1)
}

// Paint draws the lines. The frame fills the strip and the controls paint
// themselves.
func (b *findBody) Paint(buf *surface.CellBuffer, ox, oy int, _ PaintContext) {
	if b.phone {
		return
	}
	r := b.Bounds()
	ox, oy = ox+r.X, oy+r.Y
	g := b.tokens.Glyphs()
	ink, fill := b.tokens.Color(ColorBorder), b.tokens.Color(b.surface)
	rule, bar := FirstRune(g.BorderH, '─'), FirstRune(g.BorderV, '│')
	for y := range b.split.H {
		buf.Set(ox+b.split.X, oy+b.split.Y+y, cell.NewCell(bar, ink, fill, 0))
	}
	for i, y := range b.lines {
		for x := range r.W {
			buf.Set(ox+x, oy+y, cell.NewCell(rule, ink, fill, 0))
		}
		if b.split.W > 0 && bar == '│' && rule == '─' {
			joint := '┴'
			if i < len(b.lines)-1 {
				joint = '┼'
			}
			buf.Set(ox+b.split.X, oy+y, cell.NewCell(joint, ink, fill, 0))
		}
	}
}

// Handle takes nothing: the shell routes presses by the controls' bounds.
func (b *findBody) Handle(EventContext, Event) EventResult { return EventResult{} }

// Semantics names the window's content.
func (b *findBody) Semantics() Semantics { return Semantics{Role: RoleGroup, Label: "find"} }

func findBodyOf(cw *ComponentWidget) *findBody {
	if cw == nil {
		return nil
	}
	var find func(Component) *findBody
	find = func(c Component) *findBody {
		if body, ok := c.(*findBody); ok {
			return body
		}
		if p, ok := c.(Parent); ok {
			for _, child := range p.Children() {
				if body := find(child); body != nil {
					return body
				}
			}
		}
		return nil
	}
	return find(cw.Root())
}

func findFrame(c Component) *WindowFrame {
	if c == nil {
		return nil
	}
	if f, ok := c.(*WindowFrame); ok {
		return f
	}
	if p, ok := c.(Parent); ok {
		for _, ch := range p.Children() {
			if found := findFrame(ch); found != nil {
				return found
			}
		}
	}
	return nil
}

func findLabel(c Component, id ComponentID) *Label {
	if c == nil {
		return nil
	}
	if c.ID() == id {
		if l, ok := c.(*Label); ok {
			return l
		}
	}
	if p, ok := c.(Parent); ok {
		for _, ch := range p.Children() {
			if found := findLabel(ch, id); found != nil {
				return found
			}
		}
	}
	return nil
}

// FindReplaceFrameFindField returns the find TextField from a framed find/replace.
func FindReplaceFrameFindField(cw *ComponentWidget) *TextField {
	if cw == nil {
		return nil
	}
	return findTextField(cw.Root(), FRFindField)
}

// FindReplaceFrameReplaceField returns the replace TextField from a framed find/replace.
func FindReplaceFrameReplaceField(cw *ComponentWidget) *TextField {
	if cw == nil {
		return nil
	}
	return findTextField(cw.Root(), FRReplaceField)
}

// FindReplaceFrameStatus returns the painted counter text ("3 of 10",
// "No results", or the owner's own text while it cannot state a count).
func FindReplaceFrameStatus(cw *ComponentWidget) string {
	if cw == nil {
		return ""
	}
	if lbl := findLabel(cw.Root(), FRStatus); lbl != nil {
		return lbl.Text()
	}
	return ""
}

// FindReplaceFrameTitle returns the frame's title, which names the surface the
// search describes.
func FindReplaceFrameTitle(cw *ComponentWidget) string {
	if cw == nil {
		return ""
	}
	if fr := findFrame(cw.Root()); fr != nil {
		return fr.Title()
	}
	return ""
}

// findActionIDs are the filters and the buttons of the window.
var findActionIDs = []string{"find.toggle-case", "find.toggle-word", "find.toggle-regex", "find.toggle-replace",
	"find.prev", "find.next", "find.replace.one", "find.replace.all", "find.close"}

// FindReplaceActionAt maps window-local coordinates to the action of the
// filter or button there (findActionIDs), or "".
func FindReplaceActionAt(cw *ComponentWidget, localX, localY int) string {
	for _, action := range findActionIDs {
		if r, ok := FindReplaceActionBounds(cw, action); ok && r.Contains(localX, localY) {
			return action
		}
	}
	return ""
}

// FindReplaceActionBounds reports the window-local bounds of a filter or a
// button as the Host painted it. ok is false when it has no place, for example
// Replace in Find.
func FindReplaceActionBounds(cw *ComponentWidget, action string) (r Rect, ok bool) {
	body := findBodyOf(cw)
	if body == nil || cw.Host() == nil {
		return Rect{}, false
	}
	id := body.controlID(action)
	if id == "" {
		return Rect{}, false
	}
	r, ok = cw.Host().ScreenRect(id)
	return r, ok && !r.Empty()
}

// HoverFindReplace moves the Host's hover to the filter or button under the
// pointer, or away. It reports whether it moved.
func HoverFindReplace(cw *ComponentWidget, localX, localY int) bool {
	body := findBodyOf(cw)
	if body == nil || cw.Host() == nil {
		return false
	}
	target := RootID
	if action := FindReplaceActionAt(cw, localX, localY); action != "" {
		target = body.controlID(action)
	}
	if cw.Host().Hovered() == target {
		return false
	}
	cw.Host().SetHovered(target)
	cw.MarkContentDirty()
	return true
}

// FindReplaceButtonEnabled reports whether the control of action takes a
// press. Without a match there is nothing to go to or replace.
func FindReplaceButtonEnabled(cw *ComponentWidget, action string) bool {
	body := findBodyOf(cw)
	if body == nil {
		return false
	}
	button := body.button(action)
	return button == nil && body.controlID(action) != "" || button != nil && !button.disabled
}
