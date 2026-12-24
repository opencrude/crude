package ui

import (
	"fmt"
	"strings"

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

	// FRStatus is the match counter ("3 of 10", "No results"). FRMessage is a
	// longer text below the find row, such as why a pattern is wrong.
	FRStatus  ComponentID = "find-replace/status"
	FRMessage ComponentID = "find-replace/message"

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

// FindReplaceFrameSpec configures a WindowFrame-backed find/replace popover.
type FindReplaceFrameSpec struct {
	Title        string // per-tab title (editor BaseTitle); defaults to "Find"
	FindValue    string
	ReplaceValue string
	ReplaceMode  bool
	FocusedField int // 0=find, 1=replace
	Width        int
	Height       int
	// Phone builds the find bar of a phone (find_phone.go), not a window.
	Phone bool
	// MaxWidth is the screen's width: the frame never grows past it, so a
	// phone keeps every control on screen. Zero sets no limit.
	MaxWidth int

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

// BuildFindReplaceFrame builds the Find window: the query field, the filters,
// the count and the previous and next match on one row, then Replace. A
// narrow pane puts the controls below the field, and a phone gets the bar of
// find_phone.go. Both forms share one width, so that opening Replace never
// moves the window.
func BuildFindReplaceFrame(th *theme.Theme, spec FindReplaceFrameSpec) *ComponentWidget {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := NewTokenSet(th)
	body := newFindBody(spec, tokens)
	title := spec.Title
	if title == "" {
		title = "Find"
	}
	if spec.Phone {
		return focusFindField(newPhoneFindFrame(th, tokens, body, title, spec.Width), spec)
	}
	w := max(spec.Width, findMinWidth)
	if spec.MaxWidth > 0 {
		w = min(w, spec.MaxWidth)
	}
	frame := NewWindowFrame(NewID(RootID, FRFrameID), FramePopover, tokens)
	frame.SetTitle(title)
	if tokens.NerdFont() {
		frame.SetIcon(SearchIcon(tokens))
	}
	frame.SetClosable(true)
	frame.SetContent(body)
	h := frame.Measure(LayoutContext{Theme: th}, Constraints{MinW: w, MaxW: w, MaxH: 24}).H
	return focusFindField(NewComponentWidget(th, frame, w, max(h, spec.Height)), spec)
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

// matchCountText renders the live match counter for the status label. The
// counter shares the buttons row: it paints on the left, the buttons pack
// the right, and the row never grows the box; long counters truncate from
// the right edge of the label's slice only.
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
	findFrameCols = 6  // borders and padding of the window
	findMinWidth  = 36 // the least width of the window
	findChipCols  = 4  // a filter: its label with a column on each side
	findIconCols  = 3
	findCountCols = 12 // the counter
	findFieldCols = 20 // the least width of a field beside its controls
	findChips     = 4
)

// findControlCols is the width of the filters, the counter and the previous
// and next buttons on one row.
const findControlCols = findChips*findChipCols + 1 + findCountCols + 1 + 2*findIconCols

// FindWindowWidth is the width of the Find window for the longer of its texts,
// at most limit.
func FindWindowWidth(text, limit int) int {
	const base = findFrameCols + findControlCols + 1 + 28
	return max(min(max(base, findFrameCols+findControlCols+1+text+5), 96, limit), findMinWidth)
}

// findBody is Find and Replace for every size.
type findBody struct {
	Base
	tokens          *TokenSet
	phone           bool
	find, replace   *findFieldBox // replace is nil in Find
	status, message *Label
	toggles         []*ToggleButton // case, whole word, regex, and Replace when the text can change
	icons           [3]*Button      // previous, next, Close
	replaceOne      *Button
	replaceAll      *Button
}

func newFindBody(spec FindReplaceFrameSpec, tokens *TokenSet) *findBody {
	th := tokens.Theme()
	find := NewSearchInput(FRFindField, tokens)
	find.SetPlaceholder("Find")
	find.SetValue(spec.FindValue)
	b := &findBody{Base: NewBase(FRActions), tokens: tokens, phone: spec.Phone,
		find: newFindFieldBox(FRFindBox, find, "", spec.Phone, tokens), icons: newFindIcons(spec.Phone, tokens),
		status: NewLabel(FRStatus, "", th), message: NewLabel(FRMessage, "", th)}

	toggle := func(id ComponentID, label, action string, on bool) {
		t := NewToggleButton(id, label, action, tokens)
		t.SetChecked(on)
		t.SetChip(true)
		if spec.Phone {
			t.SetSurfaceBackground(ColorPopupBg)
		}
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
	if !spec.Phone && rendering.VisibleWidth(b.status.Text()) > findCountCols {
		b.message.SetText(b.status.Text())
		b.message.SetColorRole(ColorMuted)
		if spec.Error != "" {
			b.message.SetColorRole(ColorError)
		}
		b.status.SetText("")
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
			button.SetSurfaceBackground(tokens.Color(ColorPopupBg))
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
	children := []Component{b.find, b.icons[0], b.icons[1], b.icons[2], b.status, b.message}
	for _, toggle := range b.toggles {
		children = append(children, toggle)
	}
	if b.replace != nil {
		children = append(children, b.replace, b.replaceOne, b.replaceAll)
	}
	return children
}

// narrow reports a window whose controls stand below their field.
func (b *findBody) narrow(width int) bool { return width < findControlCols+1+findFieldCols }

// Measure reports the rows of the window's content.
func (b *findBody) Measure(_ LayoutContext, cs Constraints) Size {
	if b.phone {
		return cs.ClampSize(Size{W: cs.MaxW, H: b.phoneRows()})
	}
	rows := 1
	if b.replace != nil {
		rows += 2 // a blank row between the fields
	}
	if b.narrow(cs.MaxW) {
		rows *= 2
		if b.replace != nil {
			rows--
		}
	}
	if b.message.Text() != "" {
		rows++
	}
	return cs.ClampSize(Size{W: cs.MaxW, H: rows})
}

// Layout places the field with its controls at the end of the row, or below
// the field in a narrow window, then Replace with the same columns.
func (b *findBody) Layout(ctx LayoutContext, r Rect) {
	b.SetBounds(r)
	if b.phone {
		b.layoutPhone(ctx, r)
		return
	}
	narrow := b.narrow(r.W)
	field, controls, y := r.W, 0, 0
	if narrow {
		y = 1
	} else {
		field = r.W - findControlCols - 1
		controls = field + 1
	}
	b.find.Layout(ctx, Rect{W: field, H: 1})
	x := controls
	for _, toggle := range b.toggles {
		toggle.Layout(ctx, Rect{X: x, Y: y, W: findChipCols, H: 1})
		x += findChipCols
	}
	arrows := r.W - 2*findIconCols
	b.icons[0].Layout(ctx, Rect{X: arrows, Y: y, W: findIconCols, H: 1})
	b.icons[1].Layout(ctx, Rect{X: arrows + findIconCols, Y: y, W: findIconCols, H: 1})
	b.icons[2].Layout(ctx, Rect{}) // the window has its own
	count := min(rendering.VisibleWidth(b.status.Text()), max(0, arrows-1-x))
	b.status.Layout(ctx, Rect{X: arrows - 1 - count, Y: y, W: count, H: 1})
	y++
	message := Rect{}
	if b.message.Text() != "" {
		message = Rect{X: findFieldPad, Y: y, W: max(0, r.W-findFieldPad), H: 1}
		y++
	}
	b.message.Layout(ctx, message)
	if b.replace == nil {
		return
	}
	y++
	b.replace.Layout(ctx, Rect{Y: y, W: field, H: 1})
	if narrow {
		y++
	}
	one, all := b.replaceOne.Measure(ctx, Loose(r.W, 1)).W, b.replaceAll.Measure(ctx, Loose(r.W, 1)).W
	b.replaceOne.Layout(ctx, Rect{X: controls, Y: y, W: one, H: 1})
	b.replaceAll.Layout(ctx, Rect{X: controls + one + 1, Y: y, W: min(all, max(0, r.W-controls-one-1)), H: 1})
}

// Paint is a no-op: the frame fills the window and the controls paint
// themselves.
func (b *findBody) Paint(*surface.CellBuffer, int, int, PaintContext) {}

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
