package ui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// DecisionKeyHint tells the user how to focus a guarded decision's buttons. The
// footer shows it (KeyHints).
const DecisionKeyHint = "Tab"

// ButtonVariant controls the visual style of a button in an ActionBar.
type ButtonVariant int

const (
	// VariantSecondary is the look of a button that names no other: a bar
	// has one main action at most, and it says so.
	VariantSecondary ButtonVariant = iota
	// VariantPrimary is the main action.
	VariantPrimary
	// VariantDanger deletes or stops something.
	VariantDanger
	// VariantGhost has no fill of its own.
	VariantGhost
)

// ActionBarButton is a button in an ActionBar.
type ActionBarButton struct {
	ID       ComponentID
	Label    string
	Action   string
	Shortcut string
	Variant  ButtonVariant
	Enabled  bool
	// KeepWithNext wraps this button with the next when both fit on one row.
	KeepWithNext bool
	// On marks a setting that is on. A menu shows it with a check.
	On bool
}

// PhoneMenu is a page whose commands stand in the app bar's menu on a phone.
// A page has room for what it shows and for the one command people come for;
// Refresh, export and the like are one tap away on every page, in one place.
// The page answers them as it answers its own buttons (Host.RunAction).
type PhoneMenu interface{ PhoneMenu() []ActionBarButton }

// ActionBar presents buttons for form save/cancel/reset actions.
type ActionBar struct {
	Base
	buttons       []actionBarBtn
	tokens        *TokenSet
	gap           int
	links         bool
	alignEnd      bool
	leadingCount  int // first buttons stay left; the rest stay right
	focused       int
	hovered       int
	cancelAction  string
	exitForward   string
	exitBackward  string
	bubbleTab     bool
	boundedArrows bool
	showRule      bool
	spaced        bool // SetSpaced
	hint          string
	hintWidth     int
	buttonsStart  int
	buttonsEnd    int
	surfaceRole   SemanticColor
	surfaceSet    bool
	ruleFullBleed bool
	ruleBleedX    int
	ruleBleedW    int
	wrap          bool
	wrapped       bool
	// touch lays the buttons out for a finger (TouchButtonRects). Layout and
	// Measure record it, so the height queries agree with the last layout.
	touch bool
	tight bool // rows of buttons stand together (LayoutContext.Short)
	quiet bool // SetQuiet
	// labelGen is the keyboard profile generation the shortcut captions were
	// resolved for; a profile change re-resolves them before measuring.
	labelGen    uint64
	finger      bool // the captions are dropped (setFinger)
	staleLabels bool // the captions do not match finger
}

// LayoutFloating places the one command of a list page for a finger as every
// phone list does: a floating action button at the end of r's last rows, above
// the bottom margin. It returns the rows of r that stay for the list. A bar
// with more commands, or a page too short for the button, keeps its rows.
func (ab *ActionBar) LayoutFloating(ctx LayoutContext, r Rect, icon string) int {
	if len(ab.buttons) == 0 {
		ab.Layout(ctx, Rect{})
		return r.H
	}
	h := ab.HeightAt(ctx, r.W, r.H)
	at := Rect{X: r.X, W: r.W, H: h}
	floating := ""
	if len(ab.buttons) == 1 && ab.touch && !ab.showRule {
		floating = icon
		at.W = min(r.W, FABWidth(icon, ab.buttons[0].title))
		at.X = r.X + r.W - at.W
	}
	for i := range ab.buttons {
		ab.buttons[i].button.floating = floating
	}
	at.Y = max(r.Y, r.Y+r.H-1-h)
	ab.Layout(ctx, at)
	return max(0, at.Y-1-r.Y)
}

type actionBarBtn struct {
	title        string // label without the shortcut caption
	label        string
	action       string
	shortcut     string
	variant      ButtonVariant
	enabled      bool
	keepWithNext bool
	button       *Button
}

// NewActionBar creates an action bar with the given buttons.
func NewActionBar(id ComponentID, tokens *TokenSet, btns ...ActionBarButton) *ActionBar {
	ab := &ActionBar{
		Base:         NewBase(id),
		tokens:       tokens,
		gap:          2,
		alignEnd:     true,
		hovered:      -1,
		exitForward:  ActionBarExitForward,
		exitBackward: ActionBarExitBackward,
		buttons:      make([]actionBarBtn, len(btns)),
	}
	ab.labelGen = KeyboardProfileGeneration()
	for i, b := range btns {
		label := actionBarLabel(b.Label, b.Shortcut)
		bid := b.ID
		if bid == RootID {
			bid = NewID(id, b.Label)
		}
		btn := NewButton(bid, label, b.Action)
		if tokens != nil {
			btn.SetTokens(tokens)
		}
		btn.SetDisabled(!b.Enabled)
		btn.SetVariant(b.Variant)
		ab.buttons[i] = actionBarBtn{
			title:        b.Label,
			label:        label,
			action:       b.Action,
			shortcut:     b.Shortcut,
			variant:      b.Variant,
			enabled:      b.Enabled,
			keepWithNext: b.KeepWithNext,
			button:       btn,
		}
	}
	return ab
}

// SetButtons reconciles by stable component ID so live projections do not
// replace focused, hovered, or pressed controls on every update.
func (ab *ActionBar) SetButtons(btns ...ActionBarButton) {
	existing := make(map[ComponentID]actionBarBtn, len(ab.buttons))
	focusedID := ComponentID("")
	if ab.focused >= 0 && ab.focused < len(ab.buttons) {
		focusedID = ab.buttons[ab.focused].button.ID()
	}
	for _, button := range ab.buttons {
		existing[button.button.ID()] = button
	}
	next := make([]actionBarBtn, 0, len(btns))
	for _, spec := range btns {
		id := spec.ID
		if id == RootID {
			id = NewID(ab.ID(), spec.Label)
		}
		label := ab.labelFor(spec.Label, spec.Shortcut)
		button, ok := existing[id]
		if !ok {
			button.button = NewButton(id, label, spec.Action)
		} else if button.label != label {
			button.button.SetLabel(label)
		}
		button.title, button.label, button.action, button.shortcut = spec.Label, label, spec.Action, spec.Shortcut
		button.variant, button.enabled = spec.Variant, spec.Enabled
		button.keepWithNext = spec.KeepWithNext
		button.button.SetActionID(spec.Action)
		button.button.SetTokens(ab.tokens)
		button.button.SetDisabled(!spec.Enabled)
		button.button.SetVariant(spec.Variant)
		next = append(next, button)
	}
	ab.buttons = next
	ab.focused = min(ab.focused, max(0, len(ab.buttons)-1))
	for index := range ab.buttons {
		if focusedID != "" && ab.buttons[index].button.ID() == focusedID {
			ab.focused = index
			break
		}
	}
	ab.syncButtonSurface()
	ab.chooseLead()
}

// NewDockedActionBar packs buttons from the left on the chat surface, with a
// rule above the row so dock actions read as the last form line.
func NewDockedActionBar(id ComponentID, tokens *TokenSet, btns ...ActionBarButton) *ActionBar {
	ab := NewActionBar(id, tokens, btns...)
	ab.SetAlignEnd(false)
	ab.SetShowRule(true)
	ab.SetSurfaceBackground(ColorBg)
	ab.SetRuleFullBleed(true)
	return ab
}

// SetCancelAction configures the typed action emitted for Escape.
func (ab *ActionBar) SetCancelAction(action string) { ab.cancelAction = action }

// SetAlignEnd right-aligns buttons (default). False packs them from the left.
func (ab *ActionBar) SetAlignEnd(v bool) { ab.alignEnd = v }

// SetLeadingCount keeps the first count buttons at the start of a
// right-aligned row. Both groups still share the bar's focus, width budget
// and hit testing. A narrow row reduces the gap and labels, not its actions.
func (ab *ActionBar) SetLeadingCount(count int) { ab.leadingCount = max(0, count) }

// SetSpaced leaves the row of the rule blank. The answers of a question stand
// below its text and need no line.
func (ab *ActionBar) SetSpaced(on bool) { ab.spaced = on }

// SetShowRule paints a divider on the first row and places buttons below it.
func (ab *ActionBar) SetShowRule(v bool) { ab.showRule = v }

// SetQuiet keeps the accent fill of a finger's buttons off this bar, for a
// bar beside the one whose first button leads the page.
func (ab *ActionBar) SetQuiet(v bool) { ab.quiet = v }

// SetWrap lets a dock reserve multiple rows instead of eliding decision labels.
func (ab *ActionBar) SetWrap(v bool) { ab.wrap = v }

// SetRuleFullBleed configures whether the rule may expand beyond the bar's
// own width when the parent supplies a wider bleed row. Docked bars opt in
// so the rule spans the whole deck row edge to edge while buttons stay in
// the padded column. Per-rule control stays with the bar; the parent only
// supplies the row geometry.
func (ab *ActionBar) SetRuleFullBleed(v bool) { ab.ruleFullBleed = v }

// SetRuleBleed is called by the parent (PanelDeck) at layout time with the
// deck row geometry a full-bleed rule may span: offsetX columns left of the
// bar's own origin, width the total row width. Width 0 keeps the rule
// bounded to the bar's own width.
func (ab *ActionBar) SetRuleBleed(offsetX, width int) { ab.ruleBleedX, ab.ruleBleedW = offsetX, width }

// SetHint sets optional trailing guidance painted at the opposite end of the
// button row: right of left-packed docked buttons, left of right-aligned
// floating ones. The bar paints it only when the whole text fits beside the
// buttons, so decisions never shrink or disappear for a hint.
func (ab *ActionBar) SetHint(text string) {
	ab.hint = text
	ab.hintWidth = rendering.VisibleWidth(text)
}

// SetSurfaceBackground is the idle button fill (dock ColorBg, popup ColorPopupBg).
func (ab *ActionBar) SetSurfaceBackground(role SemanticColor) {
	ab.surfaceRole = role
	ab.surfaceSet = true
	ab.syncButtonSurface()
}

func (ab *ActionBar) syncButtonSurface() {
	if !ab.surfaceSet || ab.tokens == nil {
		return
	}
	bg := ab.tokens.Color(ab.surfaceRole)
	for i := range ab.buttons {
		ab.buttons[i].button.SetSurfaceBackground(bg)
	}
}

// ButtonLabelsForTest returns the visible button labels in layout order.
func (ab *ActionBar) ButtonLabelsForTest() []string {
	if ab == nil {
		return nil
	}
	out := make([]string, len(ab.buttons))
	for i, b := range ab.buttons {
		out[i] = b.label
	}
	return out
}

// SetBoundedArrows keeps arrows at the sides and bottom of a form. Tab still cycles.
func (ab *ActionBar) SetBoundedArrows(enabled bool) { ab.boundedArrows = enabled }

func (ab *ActionBar) FocusFirst() { ab.focused = 0 }

// FocusedAction is the action of the button that Enter activates.
func (ab *ActionBar) FocusedAction() string {
	if ab == nil || ab.focused < 0 || ab.focused >= len(ab.buttons) {
		return ""
	}
	return ab.buttons[ab.focused].action
}

func (ab *ActionBar) FocusLast() {
	if n := len(ab.buttons); n > 0 {
		ab.focused = n - 1
	}
}

func (ab *ActionBar) PreferredHeight() int {
	rule := 0
	if ab.showRule {
		rule = 1
	}
	if ab.touch {
		return rule + TouchButtonsHeight(max(1, ab.Bounds().W), ab.titles())
	}
	return rule + 1
}

// HeightAt reports the rows the bar needs at width for the pointer of ctx,
// out of room rows for the whole surface: touch buttons for a finger when
// they take at most a third of the room, else one compact row of buttons
// (wrapped when narrow), so a short screen keeps its content. Ask it, not
// PreferredHeightAtWidth, before the bar's first layout in a context.
func (ab *ActionBar) HeightAt(ctx LayoutContext, width, room int) int {
	ab.setFinger(ctx.Touch)
	ab.tight = ctx.Short
	ab.touch = ctx.Touch && !ab.links
	if ab.touch && ab.touchHeight(width) > room/3 {
		ab.touch = false
	}
	return ab.PreferredHeightAtWidth(width)
}

// TouchHeightBeside is HeightAt for a finger in a card whose owner knows what
// must stay beside the bar: touch buttons when content rows still fit in
// room with them, else one compact row.
func (ab *ActionBar) TouchHeightBeside(width, content, room int) int {
	finger := LayoutContext{Touch: true, Compact: true, Short: ab.tight}
	if touch := ab.HeightAt(finger, width, 1<<12); touch+content <= room {
		return touch
	}
	return ab.HeightAt(finger, width, 0) // no room: one compact row
}

// TouchColumnWidth is the width of the bar with its touch buttons one below
// the other.
func (ab *ActionBar) TouchColumnWidth() int {
	width := 0
	for _, title := range ab.titles() {
		width = max(width, TouchButtonWidth(title))
	}
	return width
}

// touchHeight is the height of the bar's touch buttons at width, with its
// rule.
func (ab *ActionBar) touchHeight(width int) int {
	h := TouchButtonsHeight(max(1, width), ab.titles())
	if ab.showRule {
		h++
	}
	return h
}

// PreferredHeightAtWidth reports the rows required to retain complete labels
// for the pointer of the bar's last layout (HeightAt sets it).
func (ab *ActionBar) PreferredHeightAtWidth(width int) int {
	ab.syncShortcutLabels()
	if ab.touch {
		rule := 0
		if ab.showRule {
			rule = 1
		}
		return rule + TouchButtonsHeight(width, ab.titles())
	}
	return ab.PreferredHeight() + actionRowsHeight(max(1, len(ab.wrappedRows(width))), ab.tight) - 1
}

// titles are the button labels without shortcut captions: a finger has no
// keyboard to press them with.
func (ab *ActionBar) titles() []string {
	titles := make([]string, len(ab.buttons))
	for i := range ab.buttons {
		titles[i] = ab.buttons[i].title
	}
	return titles
}

func (ab *ActionBar) labelWidth(label string) int {
	if ab.links {
		return rendering.VisibleWidth(label) + 2
	}
	return ButtonWidth(label)
}

// OneRowWidth is the width that keeps every button on one row for a mouse.
func (ab *ActionBar) OneRowWidth() int {
	ab.syncShortcutLabels()
	width := max(0, len(ab.buttons)-1) * ab.gap
	for i := range ab.buttons {
		width += ab.labelWidth(ab.buttons[i].label)
	}
	return width
}

type actionBarRow struct{ start, end, width int }

// actionRowStride is the distance of two rows of buttons: the blank row between
// them keeps their fills apart. Without room for it the rows stand together.
const actionRowStride = 2

// actionRowsHeight is the height of rows of buttons, tight on a short screen.
func actionRowsHeight(rows int, tight bool) int {
	if tight {
		return rows
	}
	return actionRowStride*(rows-1) + 1
}

// rowStride is the distance that fits rows of buttons in height.
func rowStride(rows, height int) int {
	if actionRowStride*(rows-1) < height {
		return actionRowStride
	}
	return 1
}

func (ab *ActionBar) wrappedRows(width int) []actionBarRow {
	if !ab.wrap || width < 1 || len(ab.buttons) < 2 {
		return nil
	}
	buttonWidth := func(i int) int { return min(width, ab.labelWidth(ab.buttons[i].label)) }
	return packActionRows(width, ab.gap, len(ab.buttons), buttonWidth, func(i int) bool { return ab.buttons[i].keepWithNext })
}

// Keep controls intact and in focus order. Both the action bar and confirm
// frames measure the same groups that their pointer targets use.
func packActionRows(width, spacing, count int, buttonWidth func(int) int, keep func(int) bool) []actionBarRow {
	var rows []actionBarRow
	row := actionBarRow{}
	for i := 0; i < count; {
		end, w := i+1, buttonWidth(i)
		for end < count && keep != nil && keep(end-1) {
			combined := w + spacing + buttonWidth(end)
			if combined > width {
				break
			}
			end, w = end+1, combined
		}
		gap := 0
		if row.end > row.start {
			gap = spacing
			if row.width+gap+w > width {
				rows = append(rows, row)
				row, gap = actionBarRow{start: i}, 0
			}
		}
		row.end, row.width = end, row.width+gap+w
		i = end
	}
	return append(rows, row)
}

// SetExitActions overrides the Tab-out actions (defaults actionbar.exit.*).
func (ab *ActionBar) SetExitActions(forward, backward string) {
	if forward != "" {
		ab.exitForward = forward
	}
	if backward != "" {
		ab.exitBackward = backward
	}
}

// SetBubbleTab lets the parent handle Tab at either end of the bar.
func (ab *ActionBar) SetBubbleTab(bubble bool) { ab.bubbleTab = bubble }

// SetEnabled updates a button by action ID without rebuilding the bar.
func (ab *ActionBar) SetEnabled(action string, enabled bool) bool {
	for i := range ab.buttons {
		if ab.buttons[i].action != action {
			continue
		}
		ab.buttons[i].enabled = enabled
		ab.buttons[i].button.SetDisabled(!enabled)
		return true
	}
	return false
}

// SetLabel updates a button's visible label without replacing the retained
// button component or its focus state.
func (ab *ActionBar) SetLabel(action, label string) bool {
	for i := range ab.buttons {
		if ab.buttons[i].action != action {
			continue
		}
		full := ab.labelFor(label, ab.buttons[i].shortcut)
		if ab.buttons[i].label == full {
			return true // action exists; callers must not recreate the bar
		}
		ab.buttons[i].title, ab.buttons[i].label = label, full
		ab.buttons[i].button.SetLabel(full)
		if !ab.Bounds().Empty() {
			ab.Layout(LayoutContext{}, ab.Bounds())
		}
		return true
	}
	return false
}

func (ab *ActionBar) SetTokens(ts *TokenSet) {
	ab.tokens = ts
	for i := range ab.buttons {
		ab.buttons[i].button.SetTokens(ts)
	}
	ab.syncButtonSurface()
}

func (ab *ActionBar) Children() []Component {
	// Buttons are retained by the bar so it can provide one focus scope and
	// translate actions at the screen boundary.
	return nil
}

// actionBarLabel appends a button's shortcut caption. Modifier chords go
// through FormatShortcut so "ctrl+s" and "Ctrl+S" read alike and semantic
// chords name the key this terminal delivers; a bare key ("a", "n") stays as
// typed so it never reads as Shift+key.
func actionBarLabel(title, shortcut string) string {
	if shortcut == "" {
		return title
	}
	caption := shortcut
	if _, ok := ChordLabel(shortcut); ok || strings.Contains(shortcut, "+") {
		caption = FormatShortcut(strings.ToLower(shortcut))
	}
	return title + " (" + caption + ")"
}

// setFinger drops the shortcut captions for a finger, which has no keyboard to
// press them with, also in a compact row, and brings them back for a mouse.
func (ab *ActionBar) setFinger(on bool) {
	if ab.finger != on {
		ab.finger, ab.staleLabels = on, true
	}
	ab.syncShortcutLabels()
}

// labelFor adds the shortcut to a label between brackets. A chip has only its
// words: the footer names the keys of the focused controls (KeyHints).
func (ab *ActionBar) labelFor(title, shortcut string) string {
	if ab.finger || ab.tokens != nil && ab.tokens.Chips() {
		return title
	}
	return actionBarLabel(title, shortcut)
}

// KeyHints names the keys of the bar for the footer. A guarded decision wants
// its buttons focused first, so that typed text never answers it.
func (ab *ActionBar) KeyHints(guarded bool) []HintSegment {
	if guarded {
		return []HintSegment{ChordSeg(DecisionKeyHint, "choose an answer")}
	}
	var hints []HintSegment
	for _, button := range ab.buttons {
		if button.shortcut != "" && button.enabled {
			hints = append(hints, ChordSeg(button.shortcut, strings.ToLower(strings.TrimSuffix(button.title, "…"))))
		}
	}
	return append(hints, ChordSeg("Enter", "choose"))
}

// syncShortcutLabels re-resolves shortcut captions after a keyboard profile
// change (the terminal's keyboard-enhancement answer can arrive after the bar
// was built).
func (ab *ActionBar) syncShortcutLabels() {
	gen := KeyboardProfileGeneration()
	if ab.labelGen == gen && !ab.staleLabels {
		return
	}
	ab.labelGen, ab.staleLabels = gen, false
	for i := range ab.buttons {
		ab.buttons[i].label = ab.labelFor(ab.buttons[i].title, ab.buttons[i].shortcut)
		ab.buttons[i].button.SetLabel(ab.buttons[i].label)
	}
}

// Measure reports the bar's size at cs: touch buttons for a finger when
// they fit the height, else compact rows.
func (ab *ActionBar) Measure(ctx LayoutContext, cs Constraints) Size {
	ab.setFinger(ctx.Touch)
	ab.tight = ctx.Short
	ab.touch = ctx.Touch && !ab.links && ab.touchHeight(cs.MaxW) <= cs.MaxH
	if ab.touch {
		return cs.ClampSize(Size{W: cs.MaxW, H: ab.PreferredHeightAtWidth(cs.MaxW)})
	}
	totalW := 0
	for i := range ab.buttons {
		totalW += ab.labelWidth(ab.buttons[i].label)
		if i < len(ab.buttons)-1 {
			totalW += ab.gap
		}
	}
	return cs.ClampSize(Size{W: totalW, H: ab.PreferredHeightAtWidth(min(totalW, cs.MaxW))})
}

// chooseLead gives the accent fill of a touch bar to its first primary
// action; the others stay quiet.
func (ab *ActionBar) chooseLead() {
	lead := slices.IndexFunc(ab.buttons, func(b actionBarBtn) bool {
		return b.variant == VariantPrimary && b.title != "Cancel" && (b.action == "" || b.action != ab.cancelAction)
	})
	for i := range ab.buttons {
		ab.buttons[i].button.quiet = i != lead || ab.quiet
	}
}

// Layout places the buttons in r: touch buttons for a finger when they fit,
// else compact ones.
func (ab *ActionBar) Layout(ctx LayoutContext, r Rect) {
	ab.chooseLead()
	ab.setFinger(ctx.Touch)
	ab.tight = ctx.Short
	ab.SetBounds(r)
	ab.wrapped = false
	for i := range ab.buttons {
		ab.buttons[i].button.dense = false
	}
	// Touch buttons need their full height; a shorter bar keeps compact
	// buttons on one row (or wrapped rows) instead of losing them.
	ab.touch = ctx.Touch && !ab.links && ab.touchHeight(r.W) <= r.H
	if r.Empty() {
		for i := range ab.buttons {
			ab.buttons[i].button.Layout(ctx, Rect{})
		}
		ab.buttonsStart, ab.buttonsEnd = 0, 0
		return
	}
	if ab.touch {
		// Touch buttons share the phone geometry. The hint row is keyboard
		// guidance, so it is not painted (wrapped).
		ab.wrapped = true
		y := 0
		if ab.showRule {
			y = 1
		}
		for i, rect := range TouchButtonRects(r.W, ab.titles()) {
			rect.Y += y
			if rect.Y+rect.H > r.H {
				rect = Rect{}
			}
			ab.buttons[i].button.SetLabel(ab.buttons[i].title)
			ab.buttons[i].button.Layout(ctx, rect)
		}
		ab.buttonsStart, ab.buttonsEnd = 0, r.W
		return
	}
	if rows := ab.wrappedRows(r.W); len(rows) > 1 && r.H >= ab.PreferredHeight()+len(rows)-1 {
		ab.wrapped = true
		y := ab.PreferredHeight() - 1
		stride := rowStride(len(rows), r.H-y)
		for _, row := range rows {
			x := 0
			if ab.alignEnd && row.start >= ab.leadingCount {
				x = r.W - row.width
			}
			for i := row.start; i < row.end; i++ {
				if ab.alignEnd && i == ab.leadingCount && i > row.start {
					x += max(0, r.W-row.width)
				}
				b := &ab.buttons[i]
				b.button.dense = stride == 1
				label := b.label
				if ab.labelWidth(label) > r.W {
					label = b.title
				}
				b.button.SetLabel(label)
				w := min(r.W, ab.labelWidth(label))
				b.button.Layout(ctx, Rect{X: x, Y: y, W: w, H: 1})
				x += w + ab.gap
			}
			y += stride
		}
		return
	}
	totalW := 0
	widths := make([]int, len(ab.buttons))
	for i := range ab.buttons {
		ab.buttons[i].button.SetLabel(ab.buttons[i].label)
		bw := ab.labelWidth(ab.buttons[i].label)
		widths[i] = bw
		totalW += bw
		if i < len(ab.buttons)-1 {
			totalW += ab.gap
		}
	}
	// Shortcut hints yield before any decision disappears. Keep the complete
	// labels as source state so widening restores them and key routing remains
	// unchanged. Gaps yield next; only remaining overflow shrinks labels.
	if totalW > r.W {
		totalW = max(0, len(widths)-1) * ab.gap
		for i := range ab.buttons {
			label := ab.buttons[i].title
			ab.buttons[i].button.SetLabel(label)
			widths[i] = ab.labelWidth(label)
			totalW += widths[i]
		}
	}
	gap := ab.gap
	if totalW > r.W && len(widths) > 1 {
		buttonsW := totalW - (len(widths)-1)*gap
		gap = min(gap, max(0, (r.W-buttonsW)/(len(widths)-1)))
		totalW = buttonsW + (len(widths)-1)*gap
	}
	if totalW > r.W {
		available := max(0, r.W-max(0, len(widths)-1)*gap)
		lo, hi := 0, available
		for lo < hi {
			capWidth := lo + (hi-lo+1)/2
			sum := 0
			for _, width := range widths {
				sum += min(width, capWidth)
			}
			if sum <= available {
				lo = capWidth
			} else {
				hi = capWidth - 1
			}
		}
		remaining := available
		for _, width := range widths {
			remaining -= min(width, lo)
		}
		totalW = max(0, len(widths)-1) * gap
		for i, width := range widths {
			widths[i] = min(width, lo)
			if width > lo && remaining > 0 {
				widths[i]++
				remaining--
			}
			totalW += widths[i]
		}
	}
	x := 0
	if ab.alignEnd && ab.leadingCount == 0 {
		x = max(0, r.W-totalW)
	}
	y := 0
	if ab.showRule {
		y = 1
	}
	ab.buttonsStart = x
	ab.buttonsEnd = x
	for i := range ab.buttons {
		if ab.alignEnd && ab.leadingCount > 0 && i == ab.leadingCount {
			x += max(0, r.W-totalW)
		}
		ab.buttons[i].button.Layout(ctx, Rect{X: x, Y: min(y, r.H), W: widths[i], H: min(1, max(0, r.H-y))})
		x += widths[i] + gap
		ab.buttonsEnd = x - gap
	}
}

func (ab *ActionBar) Paint(buf *surface.CellBuffer, originX, originY int, ctx PaintContext) {
	r := ab.Bounds()
	if r.Empty() {
		return
	}
	if ab.showRule && ab.tokens != nil && r.W > 0 {
		bg := ab.tokens.Color(ColorPopupBg)
		if ab.surfaceSet {
			bg = ab.tokens.Color(ab.surfaceRole)
		}
		divider := ab.tokens.Color(ColorPopupDivider)
		ox, oy := originX+r.X, originY+r.Y
		ruleX, ruleW := 0, r.W
		if ab.ruleFullBleed && ab.ruleBleedW-ab.ruleBleedX > ruleW {
			ruleX, ruleW = -ab.ruleBleedX, ab.ruleBleedW
		}
		FillRect(buf, 0, 0, Rect{X: ox, Y: oy, W: r.W, H: r.H}, cell.BlankCell(bg))
		if !ab.spaced {
			buf.WriteString(ox+ruleX, oy, strings.Repeat(string(FirstRune(ab.tokens.Glyphs().BorderH, '─')), max(0, ruleW)), divider, bg, 0)
		}
	}
	for i := range ab.buttons {
		buttonCtx := ctx
		buttonCtx.Focused = ctx.Focused && i == ab.focused
		buttonCtx.Hovered = ctx.Hovered && i == ab.hovered
		// One button of a row is strong: the one that Enter runs.
		quiet := ab.buttons[i].button.quiet
		ab.buttons[i].button.quiet = quiet || ctx.Focused && i != ab.focused
		if ab.links {
			ab.buttons[i].button.paintActionLink(buf, originX+r.X, originY+r.Y, buttonCtx, false)
		} else {
			ab.buttons[i].button.Paint(buf, originX+r.X, originY+r.Y, buttonCtx)
		}
		ab.buttons[i].button.quiet = quiet
	}
	ab.paintHint(buf, originX+r.X, originY+r.Y, r)
}

// paintHint paints the trailing guidance on the button row itself, at the end
// opposite the buttons. It is dropped entirely — never truncated into a
// fragment and never pressed against a button — when the row cannot hold it.
func (ab *ActionBar) paintHint(buf *surface.CellBuffer, originX, originY int, r Rect) {
	if ab.wrapped || ab.hint == "" || ab.hintWidth <= 0 || ab.tokens == nil {
		return
	}
	y := 0
	if ab.showRule {
		y = 1
	}
	if y >= r.H {
		return
	}
	start, end := 0, r.W
	if len(ab.buttons) > 0 {
		if ab.alignEnd {
			end = ab.buttonsStart - ab.gap
		} else {
			start = ab.buttonsEnd + ab.gap
		}
	}
	if end-start < ab.hintWidth {
		return
	}
	x := start
	if !ab.alignEnd {
		x = end - ab.hintWidth
	}
	buf.WriteString(originX+x, originY+y, ab.hint, ab.tokens.Color(ColorMuted), cell.NoColor, 0)
}

func (ab *ActionBar) Handle(ctx EventContext, evt Event) EventResult {
	if ab.Bounds().Empty() {
		return EventResult{}
	}
	if evt.IsKey() {
		key := evt.Key
		if key.Code == tea.KeyEsc && ab.cancelAction != "" {
			return EventResult{Handled: true, Action: &Action{ID: ab.cancelAction}, Invalidate: InvalidatePaint}
		}
		for i := range ab.buttons {
			if MatchesShortcut(key, ab.buttons[i].shortcut) && ab.buttons[i].enabled {
				ab.focused = i
				return EventResult{Handled: true, Action: &Action{ID: ab.buttons[i].action}, Invalidate: InvalidateFocus | InvalidatePaint}
			}
		}
		switch key.Code {
		case tea.KeyTab:
			if key.Mod.Contains(tea.ModShift) {
				if ab.focused == 0 {
					if ab.bubbleTab {
						return EventResult{}
					}
					return EventResult{Handled: true, Action: &Action{ID: ab.exitBackward}, Invalidate: InvalidateFocus | InvalidatePaint}
				}
				ab.focused--
				return EventResult{Handled: true, Invalidate: InvalidatePaint}
			}
			if len(ab.buttons) > 0 && ab.focused == len(ab.buttons)-1 {
				if ab.bubbleTab {
					return EventResult{}
				}
				return EventResult{Handled: true, Action: &Action{ID: ab.exitForward}, Invalidate: InvalidateFocus | InvalidatePaint}
			}
			ab.focused++
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case tea.KeyLeft:
			if n := len(ab.buttons); n > 0 && (!ab.boundedArrows || ab.focused > 0) {
				ab.focused = (ab.focused - 1 + n) % n
			}
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case tea.KeyRight:
			if n := len(ab.buttons); n > 0 && (!ab.boundedArrows || ab.focused+1 < n) {
				ab.focused = (ab.focused + 1) % n
			}
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case tea.KeyUp:
			if ab.focusInAdjacentRow(-1) {
				return EventResult{Handled: true, Invalidate: InvalidatePaint}
			}
			return EventResult{Handled: true, Action: &Action{ID: ab.exitBackward}, Invalidate: InvalidateFocus | InvalidatePaint}
		case tea.KeyDown:
			if ab.focusInAdjacentRow(1) || ab.boundedArrows {
				return EventResult{Handled: true, Invalidate: InvalidatePaint}
			}
			return EventResult{Handled: true, Action: &Action{ID: ab.exitForward}, Invalidate: InvalidateFocus | InvalidatePaint}
		}
		if ab.focused < 0 || ab.focused >= len(ab.buttons) {
			return EventResult{}
		}
		return ab.handleButton(ab.focused, ctx, evt)
	}
	if evt.Kind == EventMouseMotion {
		hovered := ab.buttonAt(ctx.LocalX, ctx.LocalY)
		if hovered != ab.hovered {
			ab.hovered = hovered
			return EventResult{Handled: hovered >= 0, Invalidate: InvalidatePaint}
		}
		return EventResult{Handled: hovered >= 0}
	}
	if evt.Kind == EventMouseClick && evt.MouseClick.Button == tea.MouseLeft {
		index := ab.buttonAt(ctx.LocalX, ctx.LocalY)
		if index < 0 {
			return EventResult{}
		}
		ab.focused = index
		return ab.handleButton(index, ctx, evt)
	}
	return EventResult{}
}

func (ab *ActionBar) focusInAdjacentRow(delta int) bool {
	if !ab.wrapped || ab.focused < 0 || ab.focused >= len(ab.buttons) {
		return false
	}
	bounds := ab.buttons[ab.focused].button.Bounds()
	best, distance, rows := -1, 0, 0
	for i := range ab.buttons {
		next := ab.buttons[i].button.Bounds()
		away := (next.Y - bounds.Y) * delta
		if away <= 0 || next.Empty() || !ab.buttons[i].enabled || best >= 0 && away > rows {
			continue
		}
		if away < rows || best < 0 {
			best, rows, distance = -1, away, 1<<30
		}
		d := 2*next.X + next.W - 2*bounds.X - bounds.W
		if d < 0 {
			d = -d
		}
		if d < distance {
			best, distance = i, d
		}
	}
	if best < 0 {
		return false
	}
	ab.focused = best
	return true
}

func (ab *ActionBar) buttonAt(x, y int) int {
	for i := range ab.buttons {
		if ab.buttons[i].button.Bounds().Contains(x, y) {
			return i
		}
	}
	return -1
}

// ButtonBounds reports the bar-local bounds of the button carrying the
// given action ID. ok is false when no mounted button carries it.
func (ab *ActionBar) ButtonBounds(action string) (Rect, bool) {
	if ab == nil {
		return Rect{}, false
	}
	for i := range ab.buttons {
		if ab.buttons[i].action == action {
			return ab.buttons[i].button.Bounds(), true
		}
	}
	return Rect{}, false
}

// ActionEnabled reports whether the button carrying the action ID is
// enabled. False when no mounted button carries the action.
func (ab *ActionBar) ActionEnabled(action string) bool {
	if ab == nil {
		return false
	}
	for i := range ab.buttons {
		if ab.buttons[i].action == action {
			return ab.buttons[i].enabled
		}
	}
	return false
}

// Empty reports whether this bar has no actions to lay out or focus.
func (ab *ActionBar) Empty() bool { return len(ab.buttons) == 0 }

// ButtonLabels returns the visible button labels in layout order.
func (ab *ActionBar) ButtonLabels() []string {
	if ab == nil {
		return nil
	}
	out := make([]string, len(ab.buttons))
	for i := range ab.buttons {
		out[i] = ab.buttons[i].label
	}
	return out
}

// FocusButton focuses the button at index (mouse path: click focuses
// without activation; activation stays an explicit Enter/second click).
// Returns false when the index is out of range.
func (ab *ActionBar) FocusButton(index int) bool {
	if ab == nil || index < 0 || index >= len(ab.buttons) {
		return false
	}
	if ab.focused == index {
		return true
	}
	ab.focused = index
	return true
}

func (ab *ActionBar) handleButton(index int, ctx EventContext, evt Event) EventResult {
	b := ab.buttons[index].button
	br := b.Bounds()
	return b.Handle(EventContext{
		Theme:   ctx.Theme,
		Focused: ctx.Focused && index == ab.focused,
		LocalX:  ctx.LocalX - br.X,
		LocalY:  ctx.LocalY - br.Y,
		ScreenX: ctx.ScreenX,
		ScreenY: ctx.ScreenY,
	}, evt)
}
