package ui

import (
	"math"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// TabsChrome selects the background the strip sits on: shell chrome uses the
// shell background, popup chrome the popup background. It never changes the
// strip's structure; every tab bar in the app shares one look.
type TabsChrome uint8

const (
	TabsPopup TabsChrome = iota
	TabsShell
)

// Tab sizing policy (one rule for every surface):
//   - Content-sized: width = label + attention marker + close affordance.
//   - Long labels ellipsis-truncate. File context keeps a separate budget.
//   - Overflow: shrink tabs proportionally down to their minimum widths.
//   - If still too narrow: horizontally scroll so the active tab stays visible.
const (
	tabMaxLabelW   = 28
	tabMaxContextW = 40
	tabMinW        = 20 // shrink floor: an icon, a name that says something and ×
	tabGap         = 2
	// A file title shared by several open files names its distinguishing
	// folder in parentheses with a trailing slash: "main.go (cmd/)".
	tabDetailOpen  = " ("
	tabDetailClose = "/)"
)

// FileContextTitle is the one written form of a filename that other open
// files share: the name, then its distinguishing folder as "(dir/)". Tabs and
// pane-window titles use it; an empty folder leaves the name alone.
func FileContextTitle(name, folder string) string {
	if folder == "" {
		return name
	}
	return name + tabDetailText(folder)
}

func tabDetailText(folder string) string {
	return tabDetailOpen + strings.TrimSuffix(folder, "/") + tabDetailClose
}

// tabIconGap stands between the icon and the name of a tab. It is one column:
// a tab is one piece, and the wide space is the one between two tabs. An icon of
// a Nerd Font reaches over half of it, and the one of a terminal over all of it.
// The name keeps its place when the state of an agent changes the icon, also
// where the terminal gives the head of an agent two columns.
func tabIconGap(icon string) string {
	wide := rendering.VisibleWidth(AgentIcon.Nerd)
	if icon == TerminalIcon.Nerd {
		wide++
	}
	return strings.Repeat(" ", max(1, wide+1-rendering.VisibleWidth(icon)))
}

// TabStatus decorates a name without changing its identity or hit area.
// A Nerd glyph takes the status ink; otherwise the name does.
type TabStatus struct {
	NerdIcon string
	Color    SemanticColor
	Pulse    bool
	// Mark is a second icon, for a state that must not hide whose tab it is.
	Mark      string
	MarkColor SemanticColor
}

func (s TabStatus) icon(tokens *TokenSet) string {
	if tokens.NerdFont() {
		return s.NerdIcon
	}
	return ""
}

// prefix is the icon of the state before the name.
func (s TabStatus) prefix(tokens *TokenSet) string {
	icon := s.icon(tokens)
	if icon == "" {
		return ""
	}
	icon += tabIconGap(icon)
	if s.Mark != "" {
		icon += s.Mark + tabIconGap(s.Mark)
	}
	return icon
}

// Change only ink, never the glyph, label width, or selection underline.
func (s TabStatus) paint(buf *surface.CellBuffer, x, y int, label string, bg cell.Color, attr cell.Attrs, tokens *TokenSet, frame int) {
	if s.NerdIcon == "" || tokens == nil {
		return
	}
	ink := tokens.Color(s.Color)
	if s.Pulse {
		const period = 2800
		weight := float32(0.5 - 0.5*math.Cos(2*math.Pi*float64(frame%period)/period))
		ink = ink.Blend(tokens.Color(ColorFg), 0.55*weight)
	}
	if icon := s.icon(tokens); icon != "" {
		if !strings.HasPrefix(label, icon) {
			return
		}
		if prefix := s.prefix(tokens); s.Mark != "" && strings.HasPrefix(label, prefix) {
			buf.WriteString(x+rendering.VisibleWidth(icon+tabIconGap(icon)), y, s.Mark, tokens.Color(s.MarkColor), bg, 0)
		}
		label, attr = icon, 0
	} else if s.Color == ColorMuted {
		return
	} else if s.Color == ColorWarning || s.Color == ColorError {
		attr |= cell.AttrUnderline
	}
	buf.WriteString(x, y, label, ink, bg, attr)
}

// Pulsing reports a status glyph or label whose ink follows the frame. Only the
// strip's own cells change, so its owner can repaint the strip alone.
func (t *Tabs) Pulsing() bool {
	for _, item := range t.items {
		if item.Status.Pulse && item.Status.NerdIcon != "" && (t.tokens.NerdFont() || item.Status.Color != ColorMuted) {
			return true
		}
	}
	return false
}

// TabItem is one entry in a Tabs control. Icon is optional: a file tab carries
// the file-type icon the file tree and Find in Files show for that file, in
// IconColor. Tabs without an icon paint their label only.
type TabItem struct {
	ID           string
	Label        string
	CompactLabel string
	Detail       string // optional secondary context, retained when the label shrinks
	Closable     bool
	Attention    bool
	Icon         string
	IconColor    cell.Color
	Status       TabStatus
}

// TabDrag identifies a dragged tab and the current screen-coordinate pointer.
// Tabs emits tabs.drag and tabs.drop without changing tab order or ownership.
// InStrip reports that the pointer is over the tab's own strip, where the
// strip previews a reorder itself; hosts show placement only outside it.
type TabDrag struct {
	ID      string
	X, Y    int
	InStrip bool
}

type tabRange struct {
	// start/end bound the tab's cell: hover fill, hit area, and active
	// underline. labelStart is where the label content is drawn, which is the
	// cell start except for the first visible tab, whose cell reaches back to
	// the bar's left edge while its content keeps the bar's leading inset.
	start, end, closeStart, labelStart int
}

// Tabs is a horizontal retained tab strip with keyboard and mouse parity.
//
// Structure (the shared shell mode strip is the reference):
//
//	row 0: labels; active accent+bold, others muted, hover fills the tab
//	row 1: baseline rule; border ink, accent when the strip is focused, and
//	       accent under the active tab so the selection reads at a glance
//
// The strip owns its baseline. Parents may publish a wider rule row (RuleBleed)
// so a docked strip's rule still runs edge to edge, exactly like Form and
// ActionBar consumers do with their own rules.
type Tabs struct {
	Base
	items          []TabItem
	active         int
	hover          int
	tokens         *TokenSet
	ranges         []tabRange
	chrome         TabsChrome
	surface        SemanticColor
	surfaceSet     bool
	barFocused     bool
	scroll         int // first visible tab index when the strip overflows past min widths
	ruleBleed      bool
	bleedX         int
	bleedW         int
	labelInset     int
	manualScroll   bool
	compact        bool
	scrollMax      int
	scrollButtons  [2]Rect
	scrollHover    int
	phone          bool // a long row that a finger drags (tabs_phone.go)
	strip          phoneStrip
	nested         bool // SetNested
	draggable      bool
	pressID        string
	pressX, pressY int
	dragging       bool
	grabOffset     int // pointer column inside the pressed tab
	dragLocalX     int
	inStrip        bool
	slides         map[string]tabSlide
	settleUntil    time.Time
	now            func() time.Time // test clock; nil uses time.Now
	// pointerFocus marks focus that arrived by clicking a tab. The heavy
	// focus baseline is reserved for deliberate keyboard navigation, so a
	// click never leaves the strip looking "stuck" in focus.
	pointerFocus bool
	// tooltip describes a tab on demand. It runs only for the hovered tab
	// when the shell asks, never per frame.
	tooltip func(id string) string
}

// ActivatedByPointer reports whether the latest selection came from a click.
// Hosts use it to return keyboard focus to the tab's content.
func (t *Tabs) ActivatedByPointer() bool { return t.pointerFocus }

func NewTabs(id ComponentID, tokens *TokenSet) *Tabs {
	return &Tabs{Base: NewBase(id), active: -1, hover: -1, scrollHover: -1, tokens: tokens}
}

func (t *Tabs) SetTokens(tokens *TokenSet) { t.tokens = tokens }

// SetDraggable opts into pointer drag actions. Other consumers remain click-only.
func (t *Tabs) SetDraggable(v bool) {
	t.draggable = v
	if !v {
		t.CancelPointerCapture()
	}
}

// SetTooltipFunc supplies the hover text of a tab by its ID. An empty result
// means the tab has no tooltip.
func (t *Tabs) SetTooltipFunc(fn func(id string) string) { t.tooltip = fn }

// Tooltip implements TooltipSource for the hovered tab's label cell.
func (t *Tabs) Tooltip() (string, Rect, bool) {
	if t.tooltip == nil || t.dragging || t.hover < 0 || t.hover >= len(t.items) || t.hover >= len(t.ranges) {
		return "", Rect{}, false
	}
	r := t.ranges[t.hover]
	if r.start < 0 || r.end <= r.start {
		return "", Rect{}, false
	}
	text := t.tooltip(t.items[t.hover].ID)
	if strings.TrimSpace(text) == "" {
		return "", Rect{}, false
	}
	return text, Rect{X: r.start, W: r.end - r.start, H: 1}, true
}

// Dragging reports whether the pressed tab has crossed the drag threshold.
func (t *Tabs) Dragging() bool { return t.dragging }

// DraggedItem is the tab being dragged out of its strip. Inside the strip the
// tab itself follows the pointer, so hosts show a drag ghost only for this.
func (t *Tabs) DraggedItem() (TabItem, bool) {
	if !t.dragging || t.inStrip {
		return TabItem{}, false
	}
	for _, item := range t.items {
		if item.ID == t.pressID {
			return item, true
		}
	}
	return TabItem{}, false
}

// CancelPointerCapture clears the gesture without changing selection or order.
// Tabs shown in a previewed order slide back to their slots.
func (t *Tabs) CancelPointerCapture() {
	if t.dragging {
		t.beginSettle()
	}
	t.pressID, t.dragging, t.inStrip = "", false, false
}

// LabelRowEnd returns the end of painted labels and overflow controls, in local
// columns. A host can place a trailing action here when there is room.
func (t *Tabs) LabelRowEnd() int {
	if t.scrollMax > 0 || t.phone && t.strip.limit > 0 {
		return max(0, t.Bounds().W)
	}
	end := 0
	for _, r := range t.ranges {
		end = max(end, r.end)
	}
	for _, r := range t.scrollButtons {
		if !r.Empty() {
			end = max(end, r.X+r.W)
		}
	}
	return end
}

// SetChrome selects the strip's background palette (shell or popup).
func (t *Tabs) SetChrome(chrome TabsChrome) { t.chrome = chrome }

// SetBarFocused marks keyboard focus on the tab strip: the baseline rule turns
// accent-heavy so focus is distinct from hover and from the active tab.
func (t *Tabs) SetBarFocused(focused bool) { t.barFocused = focused }

// SetNested marks a strip that stands below another strip. A phone then shows
// one rule for both: this strip has only the underline of its active tab.
func (t *Tabs) SetNested(nested bool) { t.nested = nested }

// SetRuleFullBleed allows the baseline rule to span the parent-published row
// geometry instead of the strip's own bounds (docked surfaces opt in).
func (t *Tabs) SetRuleFullBleed(v bool) { t.ruleBleed = v }

// SetRuleBleed is called by the parent at layout time with the deck row
// geometry: offsetX columns sit left of the strip origin, width is the full
// row width. Mirrors Form/ActionBar/panel-deck rule publishing.
func (t *Tabs) SetRuleBleed(offsetX, width int) { t.bleedX, t.bleedW = offsetX, width }

// SetLabelInset insets the label row from the strip's left edge while the
// baseline rule keeps spanning the full row from that edge. This is the shape a
// bar takes when its labels need breathing room beside neighbouring chrome (the
// main tab bar beside the navigation rail): the labels, their hit areas, the
// hover fill, and the active underline shift together, so the assignment stays
// legible and nothing is left floating left of the rule.
func (t *Tabs) SetLabelInset(n int) { t.labelInset = max(0, n) }

// LabelInset returns the label-row inset.
func (t *Tabs) LabelInset() int { return t.labelInset }

// ruleSpan resolves the baseline rule columns for a strip of contentW columns.
func (t *Tabs) ruleSpan(contentW int) (x, w int) {
	if t.ruleBleed && t.bleedW-t.bleedX > contentW {
		return -t.bleedX, t.bleedW
	}
	return 0, contentW
}

// SetScroll sets the first visible tab index (used by tests).
func (t *Tabs) SetScroll(offset int) {
	t.scroll = max(0, offset)
	t.manualScroll = true
	if rect := t.Bounds(); !rect.Empty() {
		t.ranges = t.computeRanges(rect.W)
	}
}

func (t *Tabs) ScrollBy(delta int) bool {
	next := min(t.scrollMax, max(0, t.scroll+delta))
	if next == t.scroll {
		return false
	}
	t.SetScroll(next)
	t.hover, t.scrollHover = -1, -1
	return true
}

// ScrollOffset returns the first visible tab index.
func (t *Tabs) ScrollOffset() int { return t.scroll }

// SyncHover sets hover index (-1 clears).
func (t *Tabs) SyncHover(index int) {
	if index < 0 || index >= len(t.items) {
		t.hover = -1
		return
	}
	t.hover = index
}

// HoverIndex returns the current hover index.
func (t *Tabs) HoverIndex() int { return t.hover }

// HitTest returns the tab index and whether the close affordance was hit.
func (t *Tabs) HitTest(localX int) (int, bool) { return t.hit(localX) }

// CloseLocalX returns the local X of the close glyph for tabIndex, or -1.
func (t *Tabs) CloseLocalX(tabIndex int) int {
	if tabIndex < 0 || tabIndex >= len(t.ranges) {
		return -1
	}
	hit := t.ranges[tabIndex]
	if hit.start < 0 || hit.end <= hit.start || !t.items[tabIndex].Closable {
		return -1
	}
	return hit.closeStart
}

func (t *Tabs) SetItems(items []TabItem, activeID string) {
	previousActive := t.ActiveID()
	anchor := ""
	if t.manualScroll && t.scroll < len(t.items) {
		anchor = t.items[t.scroll].ID
	}
	t.items = append(t.items[:0], items...)
	for id := range t.slides {
		if t.indexOfID(id) < 0 {
			delete(t.slides, id)
		}
	}
	if t.pressID != "" {
		found := false
		for _, item := range t.items {
			if item.ID == t.pressID {
				found = true
				break
			}
		}
		if !found {
			t.CancelPointerCapture()
		}
	}
	t.active = -1
	for i := range t.items {
		if t.items[i].ID == activeID {
			t.active = i
			break
		}
	}
	if t.active < 0 && len(t.items) > 0 {
		t.active = 0
	}
	if previousActive != t.ActiveID() {
		t.manualScroll = false
	} else if anchor != "" {
		for index, item := range t.items {
			if item.ID == anchor {
				t.scroll = index
				break
			}
		}
	}
	if r := t.Bounds(); !r.Empty() {
		t.ranges = t.computeRanges(r.W)
	}
}

func (t *Tabs) ActiveID() string {
	if t.active < 0 || t.active >= len(t.items) {
		return ""
	}
	return t.items[t.active].ID
}

// StripHeight is the row count every tab bar reserves: labels + baseline.
const StripHeight = 2

func (t *Tabs) Measure(_ LayoutContext, cs Constraints) Size {
	return cs.ClampSize(Size{W: cs.MaxW, H: StripHeight})
}

// Layout measures the tabs and keeps the active one in view.
func (t *Tabs) Layout(ctx LayoutContext, r Rect) {
	t.phone = ctx.Phone()
	t.SetBounds(r)
	t.ranges = t.computeRanges(r.W)
}

// Measure the gap and glyph without building a string for every tab on resize.
func (t *Tabs) closeWidth() int { return 1 + rendering.VisibleWidth(t.tokens.Glyphs().Close) }

// idealTabWidth is the content-sized width: ordinary strips never pad short
// labels out to a fixed slot, so the active underline matches the label.
// The caller passes the composed display label, which already carries the
// attention prefix; adding it here as well padded every dirty tab with two
// stray columns between the filename and its close glyph.
func (t *Tabs) idealTabWidth(i int, displayLabel string) int {
	w := rendering.VisibleWidth(displayLabel)
	if t.items[i].Closable {
		w += t.closeWidth()
	}
	return max(1, w)
}

func (t *Tabs) displayLabel(i int) string {
	label, detail := t.fitLabel(i, tabMaxContextW)
	return label + detail
}

func (t *Tabs) fitLabel(i, width int) (label, detail string) {
	item := t.items[i]
	label = item.Label
	if t.compact && item.CompactLabel != "" {
		label = item.CompactLabel
	}
	prefix := ""
	if item.Attention && item.Status.NerdIcon == "" {
		prefix = "● "
	}
	if status := item.Status.prefix(t.tokens); status != "" {
		prefix = status
	} else if item.Icon != "" {
		prefix = item.Icon + tabIconGap(item.Icon) + prefix
	}
	if item.Detail == "" {
		return rendering.TruncateVisual(prefix+label, min(tabMaxLabelW, width), "…"), ""
	}
	available := min(tabMaxContextW, width) - rendering.VisibleWidth(prefix)
	labelW, detailW := rendering.VisibleWidth(label), rendering.VisibleWidth(item.Detail)
	sepW := rendering.VisibleWidth(tabDetailOpen + tabDetailClose)
	switch {
	case available <= 0:
		return rendering.TruncateVisual(prefix, width, ""), ""
	case labelW+sepW+detailW <= available:
		return prefix + label, tabDetailText(item.Detail)
	case available < sepW+4:
		return prefix, fitTabDetail(item.Detail, available)
	default:
		// Prefer a complete short parent. For two long parts give both a
		// share rather than spending every available cell on the filename.
		detailW = min(detailW, max((available-sepW)/2, available-sepW-labelW))
		labelW = available - sepW - detailW
		return prefix + rendering.TruncateVisual(label, labelW, "…"),
			tabDetailText(fitTabDetail(item.Detail, detailW))
	}
}

func fitTabDetail(detail string, width int) string {
	// A directory suffix starts with the component that distinguishes it
	// from a longer common tail. Do not spend scarce cells on that tail.
	if strings.Contains(strings.TrimLeft(detail, "/"), "/") {
		return rendering.TruncateVisual(detail, width, "…")
	}
	return rendering.TruncateMiddleVisual(detail, width, "…")
}

// shareTabWidths gives each tab the width of its name. When they do not fit,
// the widest ones become narrower first, all to one width and never below
// tabMinW, so a short name stays complete.
func shareTabWidths(ideal []int, room int) []int {
	limit := tabMaxContextW + tabMaxLabelW
	for ; limit > tabMinW; limit-- {
		sum := 0
		for _, w := range ideal {
			sum += min(w, limit)
		}
		if sum <= room {
			break
		}
	}
	widths := make([]int, len(ideal))
	for i, w := range ideal {
		widths[i] = min(w, limit)
	}
	return widths
}

func (t *Tabs) computeRanges(width int) []tabRange {
	n := len(t.items)
	ranges := make([]tabRange, n)
	t.scrollButtons = [2]Rect{}
	t.scrollMax = 0
	t.compact = false
	if n == 0 || width <= 0 {
		t.scroll = 0
		return ranges
	}

	// Labels are laid out in the content width left of the row after the
	// label-row inset, then offset back into strip coordinates so the baseline
	// keeps spanning the whole row.
	inset := t.labelInset
	if inset > width-1 {
		inset = max(0, width-1)
	}
	if t.phone {
		t.scroll = 0
		return t.layoutPhone(ranges, width, inset)
	}
	avail := width - inset

	ideal := make([]int, n)
	total := 0
	for i := range t.items {
		ideal[i] = t.idealTabWidth(i, t.displayLabel(i))
		total += ideal[i]
	}
	gaps := n - 1
	total += gaps * tabGap
	if total > avail {
		t.compact = true
		total = gaps * tabGap
		for index := range t.items {
			ideal[index] = t.idealTabWidth(index, t.displayLabel(index))
			total += ideal[index]
		}
	}

	widths := ideal
	if total > avail {
		widths = shareTabWidths(ideal, avail-gaps*tabGap)
	}

	sum := 0
	for _, w := range widths {
		sum += w
	}
	needScroll := sum+gaps*tabGap > avail
	contentEnd := width
	if !needScroll {
		t.scroll = 0
		t.manualScroll = false
	} else {
		leftWidth, rightWidth := rendering.VisibleWidth(" ‹ "), rendering.VisibleWidth(" › ")
		controlsWidth := leftWidth + rightWidth
		if width > controlsWidth {
			t.scrollButtons = [2]Rect{{X: width - controlsWidth, W: leftWidth, H: 1}, {X: width - rightWidth, W: rightWidth, H: 1}}
			contentEnd -= controlsWidth
			inset = min(inset, max(0, contentEnd-1))
			avail = contentEnd - inset
		}
		t.scrollMax = n - 1
		suffixWidth := widths[n-1]
		for index := n - 2; index >= 0; index-- {
			if suffixWidth+tabGap+widths[index] > avail {
				break
			}
			suffixWidth += tabGap + widths[index]
			t.scrollMax = index
		}
		t.scroll = min(t.scrollMax, max(0, t.scroll))
		if !t.manualScroll {
			t.ensureActiveVisible(widths, avail)
			t.scroll = min(t.scrollMax, t.scroll)
		}
	}

	if needScroll {
		// The tabs that fit share the room that the first hidden one leaves.
		last, used := t.scroll, widths[t.scroll]
		for last+1 < n && used+tabGap+widths[last+1] <= avail {
			last++
			used += tabGap + widths[last]
		}
		copy(widths[t.scroll:last+1], shareTabWidths(ideal[t.scroll:last+1], avail-(last-t.scroll)*tabGap))
	}

	x := inset
	for i := range n {
		if i < t.scroll {
			ranges[i] = tabRange{start: -1, end: -1, closeStart: -1, labelStart: -1}
			continue
		}
		w := widths[i]
		if x >= contentEnd {
			ranges[i] = tabRange{start: -1, end: -1, closeStart: -1, labelStart: -1}
			continue
		}
		if x+w > contentEnd && i > t.scroll {
			ranges[i] = tabRange{start: -1, end: -1, closeStart: -1, labelStart: -1}
			continue
		}
		end := min(contentEnd, x+w)
		closeStart := end
		if t.items[i].Closable {
			closeStart = max(x, end-t.closeWidth())
		}
		ranges[i] = tabRange{start: x, end: end, closeStart: closeStart, labelStart: x}
		x = end + tabGap
	}
	if inset > 0 && t.scroll < n && ranges[t.scroll].start == inset {
		// The leading inset is bar-level breathing room, not part of a tab: the
		// first visible tab still owns every column up to the bar's left edge,
		// so its hover fill, hit area, and active underline reach that edge
		// while its label content stays inset.
		ranges[t.scroll].start = 0
	}
	return ranges
}

// ensureActiveVisible scrolls so the active tab fits in width at min sizes.
func (t *Tabs) ensureActiveVisible(widths []int, width int) {
	n := len(widths)
	if n == 0 || t.active < 0 {
		t.scroll = 0
		return
	}
	if t.scroll > t.active {
		t.scroll = t.active
	}
	activeEnd := 0
	for index := t.scroll; index <= t.active; index++ {
		if index > t.scroll {
			activeEnd += tabGap
		}
		activeEnd += widths[index]
	}
	for activeEnd > width && t.scroll < t.active {
		activeEnd -= widths[t.scroll] + tabGap
		t.scroll++
	}
}

// focused reports whether the strip paints its focus treatment: the shell
// forwards bar focus, every other surface relies on Host focus.
func (t *Tabs) focused(ctx PaintContext) bool {
	return t.barFocused || ctx.Focused && !t.pointerFocus && !t.phone
}

func (t *Tabs) Paint(buf *surface.CellBuffer, originX, originY int, ctx PaintContext) {
	r := t.Bounds()
	if r.H <= 0 || (r.W <= 0 && (!t.ruleBleed || t.bleedW <= 0)) {
		return
	}
	bg := t.color(ColorBg)
	if t.surfaceSet {
		bg = t.color(t.surface)
	} else if t.chrome != TabsShell {
		bg = t.color(ColorPopupBg)
	}
	muted := t.color(ColorMuted)
	accent := t.color(ColorAccent)
	hover := t.color(ColorHover)
	border := t.color(ColorBorder)
	FillRect(buf, originX, originY, r, cell.BlankCell(bg))

	// Baseline row: one rule for the whole strip, wider than the strip when
	// the parent published a rule row.
	glyph := FirstRune(DefaultGlyphsFromTokens(t.tokens).BorderH, '-')
	if r.H > 1 && (!t.nested || !t.phone) {
		ruleX, ruleW := t.ruleSpan(r.W)
		for x := range ruleW {
			buf.Set(originX+r.X+ruleX+x, originY+r.Y+1, cell.NewCell(glyph, border, bg, 0))
		}
	}
	// With the keyboard on the strip, its open tab has a fill and a heavier line.
	focused := t.focused(ctx)
	if focused {
		glyph = FirstRune("━", '-')
	}

	// A phone paints the whole long row and then shows a part of it.
	shown, row, rowX, rowY, rowW := t.paintRanges(r.W), buf, originX+r.X, originY+r.Y, r.W
	if t.phone {
		row = surface.NewCellBuffer(max(1, t.strip.length), 1)
		row.Fill(cell.BlankCell(bg))
		shown, rowX, rowY, rowW = t.strip.places, 0, 0, t.strip.length
	}
	drag := -1
	if t.dragging {
		drag = t.indexOfID(t.pressID)
	}
	order := make([]int, 0, len(t.items))
	for i := range t.items {
		if i != drag {
			order = append(order, i)
		}
	}
	if drag >= 0 {
		// The dragged tab paints last, above the tabs it slides over.
		order = append(order, drag)
	}
	for _, i := range order {
		item := t.items[i]
		if i >= len(shown) {
			continue
		}
		hit := shown[i]
		w := hit.end - hit.start
		if w <= 0 || hit.start < 0 || hit.end > rowW {
			continue
		}
		itemFG, itemBG, attr := muted, bg, cell.Attrs(0)
		switch {
		case i == drag:
			// Lifted: hover fill marks the tab that moves with the pointer.
			itemFG, itemBG, attr = accent, hover, cell.AttrBold
		case i == t.active:
			// The line below the label has the accent; the label only gets
			// full ink, so the strip has one mark for the open tab.
			itemFG, attr = t.color(ColorFg), cell.AttrBold
			if focused {
				itemBG = hover
			}
		case i == t.hover && !t.dragging:
			itemBG = hover
		}

		close := ""
		if item.Closable {
			close = " " + t.tokens.Glyphs().Close
		}
		closeW := rendering.VisibleWidth(close)
		fit := max(0, hit.end-hit.labelStart-closeW)
		label, detail := t.fitLabel(i, fit)
		labelW := rendering.VisibleWidth(label + detail)

		FillRect(row, 0, 0, Rect{X: rowX + hit.start, Y: rowY, W: w, H: 1}, cell.BlankCell(itemBG))
		// Content starts at labelStart, not the cell start: the first visible
		// tab's cell reaches the bar's left edge so its fill and underline do,
		// while its label keeps the bar's leading inset.
		x, y := rowX+hit.labelStart, rowY
		pad := max(0, hit.end-hit.labelStart-labelW-closeW)
		text := label + detail + strings.Repeat(" ", pad) + close
		row.WriteString(x, y, rendering.TruncateVisual(text, hit.end-hit.labelStart, ""), itemFG, itemBG, attr)
		if detail != "" {
			detailX := x + rendering.VisibleWidth(label)
			row.WriteString(detailX, y, rendering.TruncateVisual(detail, x+hit.end-hit.labelStart-closeW-detailX, ""), muted, itemBG, 0)
		}
		if item.Status.NerdIcon != "" {
			item.Status.paint(row, x, y, label, itemBG, attr, t.tokens, ctx.Frame)
		} else if item.Icon != "" && item.IconColor != cell.NoColor && strings.HasPrefix(label, item.Icon) {
			// The icon keeps its file-type ink on every tab state.
			row.WriteString(x, y, item.Icon, item.IconColor, itemBG, 0)
		}
		// The active tab owns its slice of the baseline: same slot as the
		// rule, accent ink, so the selected mode is unambiguous even when the
		// strip itself is unfocused.
		if i == t.active && i != drag && r.H > 1 && !t.phone {
			for underlineX := hit.start; underlineX < hit.end; underlineX++ {
				buf.Set(originX+r.X+underlineX, originY+r.Y+1, cell.NewCell(glyph, accent, bg, cell.AttrBold))
			}
		}
	}
	if t.phone {
		t.showPhoneRow(buf, row, originX+r.X, originY+r.Y, bg, cell.NewCell(glyph, accent, bg, cell.AttrBold))
	}
	for index, rect := range t.scrollButtons {
		if rect.Empty() {
			continue
		}
		color, background := muted, bg
		enabled := t.scroll > 0
		label := " ‹ "
		if index == 1 {
			enabled, label = t.scroll < t.scrollMax, " › "
		}
		if !enabled {
			color = border
		} else if t.scrollHover == index {
			background = hover
		}
		buf.WriteString(originX+r.X+rect.X, originY+r.Y, label, color, background, 0)
	}
}

// Handle switches, closes, drags and scrolls tabs.
func (t *Tabs) Handle(ctx EventContext, evt Event) EventResult {
	switch evt.Kind {
	case EventKey:
		if len(t.items) == 0 {
			return EventResult{}
		}
		t.pointerFocus = false
		var next int
		switch {
		case evt.Key.Code == tea.KeyLeft || evt.Key.String() == "ctrl+[":
			next = (t.active - 1 + len(t.items)) % len(t.items)
		case evt.Key.Code == tea.KeyRight || evt.Key.String() == "ctrl+]":
			next = (t.active + 1) % len(t.items)
		case evt.Key.Code == tea.KeyHome:
			next = 0
		case evt.Key.Code == tea.KeyEnd:
			next = len(t.items) - 1
		case evt.Key.Code == tea.KeyEnter || evt.Key.Code == tea.KeyDown || evt.Key.Code == tea.KeyTab:
			return EventResult{Handled: true, Action: &Action{ID: "tabs.enter", Payload: t.ActiveID()}, Invalidate: InvalidateFocus | InvalidatePaint}
		default:
			return EventResult{}
		}
		t.active = next
		t.manualScroll = false
		if r := t.Bounds(); !r.Empty() {
			t.ranges = t.computeRanges(r.W)
		}
		return EventResult{Handled: true, Action: &Action{ID: "tabs.activate", Payload: t.ActiveID()}, Invalidate: InvalidateLayout | InvalidatePaint}
	case EventMouseMotion:
		if t.pressID != "" {
			dx, dy := ctx.ScreenX-t.pressX, ctx.ScreenY-t.pressY
			if t.dragging || dx >= 2 || dx <= -2 || dy >= 1 || dy <= -1 {
				if !t.dragging {
					t.seedSlides()
				}
				t.dragging = true
				inStrip := t.dragMotion(ctx)
				return EventResult{Handled: true, Action: &Action{ID: "tabs.drag", Payload: TabDrag{ID: t.pressID, X: ctx.ScreenX, Y: ctx.ScreenY, InStrip: inStrip}}, Invalidate: InvalidatePaint}
			}
		}
		index, _ := t.hit(ctx.LocalX)
		if ctx.LocalY != 0 {
			index = -1
		}
		scrollHover := -1
		for button, rect := range t.scrollButtons {
			if rect.Contains(ctx.LocalX, ctx.LocalY) {
				scrollHover = button
			}
		}
		if index != t.hover || scrollHover != t.scrollHover {
			t.hover = index
			t.scrollHover = scrollHover
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		}
		return EventResult{Handled: true}
	case EventMouseClick:
		middle := evt.MouseClick.Button == tea.MouseMiddle
		if evt.MouseClick.Button != tea.MouseLeft && !middle {
			return EventResult{}
		}
		t.CancelPointerCapture()
		for index, rect := range t.scrollButtons {
			if rect.Contains(ctx.LocalX, ctx.LocalY) {
				if middle {
					return EventResult{Handled: true}
				}
				t.ScrollBy(2*index - 1)
				return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
			}
		}
		index, closeHit := t.hit(ctx.LocalX)
		if index < 0 || middle && (ctx.LocalY != 0 || !t.items[index].Closable) {
			return EventResult{Handled: true}
		}
		if closeHit || middle {
			return EventResult{Handled: true, Action: &Action{ID: "tabs.close", Payload: t.items[index].ID}, Invalidate: InvalidateLayout | InvalidatePaint}
		}
		if t.draggable && ctx.LocalY == 0 {
			t.pressID, t.pressX, t.pressY = t.items[index].ID, ctx.ScreenX, ctx.ScreenY
			t.grabOffset = ctx.LocalX - t.ranges[index].labelStart
		}
		t.active = index
		t.manualScroll = false
		t.pointerFocus = true
		if r := t.Bounds(); !r.Empty() {
			t.ranges = t.computeRanges(r.W)
		}
		return EventResult{Handled: true, Action: &Action{ID: "tabs.activate", Payload: t.items[index].ID}, Invalidate: InvalidateLayout | InvalidateFocus | InvalidatePaint}
	case EventMouseRelease:
		if evt.MouseRelease.Button == tea.MouseLeft && t.pressID != "" {
			id, dragged := t.pressID, t.dragging
			var reorder *TabReorder
			if dragged && t.dragMotion(ctx) {
				if drag := t.indexOfID(id); drag >= 0 && drag < len(t.ranges) && t.ranges[drag].start >= 0 {
					reorder = &TabReorder{ID: id, BeforeID: t.reorderTarget(drag, t.reorderSlot(drag))}
				}
			}
			t.CancelPointerCapture()
			if reorder != nil {
				return EventResult{Handled: true, Action: &Action{ID: "tabs.reorder", Payload: *reorder}, Invalidate: InvalidatePaint}
			}
			if dragged {
				return EventResult{Handled: true, Action: &Action{ID: "tabs.drop", Payload: TabDrag{ID: id, X: ctx.ScreenX, Y: ctx.ScreenY}}, Invalidate: InvalidatePaint}
			}
			return EventResult{Handled: true}
		}
	case EventMouseWheel:
		if t.phone {
			return EventResult{} // a finger drags the strip (SideScroller)
		}
		delta := 0
		switch evt.MouseWheel.Button {
		case tea.MouseWheelLeft, tea.MouseWheelUp:
			delta = -1
		case tea.MouseWheelRight, tea.MouseWheelDown:
			delta = 1
		default:
			return EventResult{}
		}
		if t.ScrollBy(delta) {
			return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
		}
		return EventResult{Handled: true}
	}
	return EventResult{}
}

// TouchTarget lets a finger press just above or below the labels choose a
// tab: the strip is only a label row and its rule.
func (t *Tabs) TouchTarget() bool { return len(t.items) > 0 }

func (t *Tabs) hit(x int) (int, bool) {
	near, distance := -1, phoneTabReach+1
	for i, hit := range t.ranges {
		if hit.start < 0 || hit.end <= hit.start {
			continue
		}
		if x >= hit.start && x < hit.end {
			return i, t.items[i].Closable && x >= hit.closeStart
		}
		if d := max(hit.start-x, x-hit.end+1); d < distance {
			near, distance = i, d
		}
	}
	if t.phone {
		return near, false
	}
	return -1, false
}

// phoneTabReach is how many columns beside a label still belong to its tab
// for a finger: a label is one line tall and often short.
const phoneTabReach = 4

// SetSurfaceBackground selects the fill a content tab strip sits on. Without
// it, shell chrome uses ColorBg and other strips the popup fill.
func (t *Tabs) SetSurfaceBackground(role SemanticColor) { t.surface, t.surfaceSet = role, true }

func (t *Tabs) color(role SemanticColor) cell.Color {
	if t.tokens == nil {
		return cell.NoColor
	}
	return t.tokens.Color(role)
}

func (t *Tabs) Semantics() Semantics {
	return Semantics{Role: RoleGroup, Label: "Tabs", Value: t.ActiveID(), Selected: t.active >= 0}
}
