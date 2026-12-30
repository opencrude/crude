package shellfooter

import (
	"cmp"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

const ScreenID ui.ComponentID = "shell/footer"

type Segment struct {
	Text string
	// Icon is painted before the label but is not part of the destination name.
	Icon string
	// Indicator holds the digits of a count. Text names the full action.
	Indicator string
	// Compact is a complete action label for a rail too narrow for Text.
	// Detail is the unabridged text: what the action opens, or the name of the
	// control with all of its counts.
	Compact, Detail string
	// Role is the ink for plain text. Pills choose contrasting ink for their fill.
	Role ui.SemanticColor
	// Pill paints a padded control on a theme-derived background. FillRole
	// supplies its hue: a quiet tint until the panel is open.
	FillRole ui.SemanticColor
	Pill     bool
	// Active is the open panel: the one control with a full fill.
	Active bool
	// Primary is the one action to press next, such as Send. It has a full
	// fill too.
	Primary   bool
	Attention bool
	Blink     bool
	Extra     string // optional detail dropped before the pill name
	Action    string
	TargetID  string
	Priority  int
}

// Projection is the footer's two groups. A group is either a pill strip (every
// segment a Pill) or a plain text row; the separator between segments follows
// the group's kind, so the two never mix inside one group: pills abut their
// neighbours and plain segments keep the dotted separator.
type Projection struct {
	Left  []Segment
	Right []Segment
	// Dock is the touch navigation bar of a phone. Its destinations share the
	// entire width evenly, each centred in its own press area. A dock
	// replaces the guidance of Left: a finger has no shortcut keys.
	Dock  []Segment
	Phone bool // touch strip, without the desktop divider
	// Rail stands the phone's Dock at the left edge, top to bottom.
	Rail bool
	// ReserveGuidance keeps the right strip from moving when a view's
	// live status changes length.
	ReserveGuidance bool
	// Progress animates the existing separator without inventing a percentage.
	Progress bool
}

type ActionMsg struct {
	Action   string
	TargetID string
	Detail   string
}

type guideRun struct {
	x    int
	text string
	role ui.SemanticColor
}

type Screen struct {
	ui.Base
	tokens       *ui.TokenSet
	projection   Projection
	actions      ui.ActionSpans
	guides       []guideRun
	widthProfile uint64
	layoutDirty  bool
	overflow     []Segment
	leftFit      segmentFit
	rightFit     segmentFit
	ranked       []Segment
	progress     *ui.ProgressRule
	row          int              // the strip's row: 1 under the rule, 0 alone
	surface      ui.SemanticColor // the strip's background
}

func New(th *theme.Theme, _ *ui.ActionRegistry) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	return &Screen{Base: ui.NewBase(ScreenID), tokens: tokens, progress: ui.NewProgressRule("shell/footer/progress", tokens), row: 1, surface: ui.ColorBg}
}

// Children returns the actions fitted into the footer.
func (s *Screen) Children() []ui.Component { return s.actions.Children() }

func (s *Screen) SetProjection(projection Projection) bool {
	changed := !slices.Equal(s.projection.Left, projection.Left) || !slices.Equal(s.projection.Right, projection.Right) ||
		!slices.Equal(s.projection.Dock, projection.Dock) ||
		s.projection.ReserveGuidance != projection.ReserveGuidance || s.projection.Progress != projection.Progress || s.projection.Phone != projection.Phone || s.projection.Rail != projection.Rail
	s.layoutDirty = s.layoutDirty || changed
	s.projection = projection
	s.progress.SetActive(projection.Progress)
	return changed
}

// SetTokens updates the footer colors and progress rule.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	if s.tokens != tokens {
		s.tokens, s.layoutDirty = tokens, true
		s.progress.SetTokens(tokens)
	}
}

func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: 2})
}

func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	old := s.Bounds()
	s.SetBounds(r)
	s.row, s.surface = 1, ui.ColorBg
	if r.H == 1 || s.projection.Phone || len(s.projection.Dock) > 0 {
		s.row, s.surface = 0, ui.ColorPopupBg
	}
	progress := ui.Rect{W: r.W, H: 1}
	if r.H < 2 || s.row == 0 && !s.projection.Progress {
		progress = ui.Rect{}
	}
	if r.H >= 2 && s.projection.Progress {
		s.row = 1
	}
	s.progress.Layout(ctx, progress)
	generation := rendering.WidthProfileGeneration()
	if !s.layoutDirty && old.W == r.W && old.H == r.H && generation == s.widthProfile {
		return
	}
	s.layoutDirty, s.widthProfile = false, generation
	s.actions.Begin(s.ID(), s.tokens)
	s.guides, s.overflow = s.guides[:0], s.overflow[:0]
	if !r.Empty() {
		s.layoutStrip(ctx, r.W)
	}
	s.actions.End()
}

func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	r := s.Bounds()
	if r.Empty() || buf == nil {
		return
	}
	bg := s.tokens.Color(s.surface)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	if s.row != 0 {
		s.progress.Paint(buf, ox+r.X, oy+r.Y, ctx)
	}
	for _, guide := range s.guides {
		buf.WriteString(ox+r.X+guide.x, oy+r.Y+s.row, guide.text, s.tokens.Color(guide.role), bg, 0)
	}
}

func (s *Screen) layoutStrip(ctx ui.LayoutContext, width int) {
	leftRail, rightRail := ui.ShellContentRail(s.tokens, width)
	if len(s.projection.Dock) > 0 {
		s.layoutDock(ctx, width)
		return
	}
	innerW := max(0, rightRail-leftRail)
	// Preserve a bounded guidance/feedback group before fitting navigation.
	// Panel destinations can overflow into More; a transient completion notice
	// cannot, and adding an app utility must not silently crowd it out.
	leftSeparator := groupSeparator(s.projection.Left)
	rightSeparator := groupSeparator(s.projection.Right)
	rightBudget := innerW
	if hasPills(s.projection.Right) {
		width := innerW / 2
		if !s.projection.ReserveGuidance {
			guidance := s.leftFit.fit(s.projection.Left, width, leftSeparator)
			width = segmentsWidth(guidance, leftSeparator)
			if left := s.projection.Left; len(left) == 1 && left[0].Compact != "" {
				// Try the whole sentence before overflowing to its short action.
				// Keep More and all active or attention pills reachable.
				available := innerW - 2 - max(rendering.VisibleWidth("More")+2, keptPillsWidth(s.projection.Right, rightSeparator))
				if full := rendering.VisibleWidth(left[0].Text); full <= available {
					width = full
				}
			}
		}
		if width > 0 {
			rightBudget = max(0, innerW-width-2)
		}
		// The open panel and pills that need attention outrank hints: keep
		// room for them and More whenever the rail can hold them.
		rightBudget = max(rightBudget, min(innerW, keptPillsWidth(s.projection.Right, rightSeparator)))
	} else {
		rightBudget = max(8, innerW/2)
	}
	// A live control strip is not optional help. Reserve its measured
	// width before panel overflow, even if it needs more than half the rail.
	if hasPills(s.projection.Left) && s.projection.Left[0].Active {
		rightBudget = min(rightBudget, max(0, innerW-segmentsWidth(s.projection.Left, leftSeparator)-2))
	}
	right := s.rightFit.fit(s.projection.Right, rightBudget, rightSeparator)
	// A compact action strip already has its own More destination. Keep
	// the primary action at the edge instead of appending a second More.
	if hasPills(s.projection.Right) && len(right) < len(s.projection.Right) && !slices.ContainsFunc(right, func(s Segment) bool { return s.Action == "footer-more" }) {
		more := Segment{Text: "More", FillRole: ui.ColorMuted, Pill: true, Action: "footer-more", Priority: 0}
		budget := max(0, rightBudget-rendering.VisibleWidth(more.Text)-2)
		s.ranked = append(s.ranked[:0], s.projection.Right...)
		ranked := s.ranked
		for index := range ranked {
			if ranked[index].Active || ranked[index].Attention {
				ranked[index].Priority = min(-2, ranked[index].Priority)
			} else if ranked[index].Action == "workspace" {
				ranked[index].Priority = -1
			}
		}
		right = s.rightFit.fit(ranked, budget, rightSeparator)
		for _, segment := range s.projection.Right {
			found := false
			for _, visible := range right {
				if visible.Action == segment.Action {
					found = true
					break
				}
			}
			if !found {
				s.overflow = append(s.overflow, segment)
			}
		}
		if rightBudget >= rendering.VisibleWidth(more.Text)+1 {
			right = append(right, more)
		}
	}
	rightW := paintedGroupWidth(right, rightSeparator)
	left := s.leftFit.fit(s.projection.Left, max(0, innerW-rightW-2), leftSeparator)
	s.layoutGroup(ctx, leftRail, left, leftSeparator)
	// The left budget already reserves separation when hints fit. Do not reserve
	// a phantom gap when they collapse: a full-width strip must stay on the rail.
	rightX := rightRail - rightW
	s.layoutGroup(ctx, rightX, right, rightSeparator)
}

// layoutDock uses the full width, including the edges. Give every control
// the same share. Drop all labels together before they run into each other.
func (s *Screen) layoutDock(ctx ui.LayoutContext, width int) {
	dock := s.projection.Dock
	h := s.Bounds().H
	if s.projection.Rail {
		for i, slot := range ui.PhoneRailSlots(width, h, len(dock)) {
			segment := dock[i]
			style := ui.SpanStyle{Surface: s.surface, Tab: true, TabIcon: (width - ui.LargeIconCols) / 2, Active: segment.Active, Attention: segment.Attention,
				IconAbove: segment.Icon, Badge: segment.Indicator, Tooltip: cmp.Or(segment.Detail, segment.Text)}
			s.actions.Place(ctx, slot, segment.Text, segment.Action, segment.TargetID, style)
		}
		return
	}
	x, y := 0, 0
	if len(s.projection.Left) > 0 {
		// A temporary notice takes the first row, not a destination.
		budget := width - 2
		if h == 1 {
			budget -= 3 * len(dock)
		}
		if left := s.leftFit.fit(s.projection.Left, budget, " · "); len(left) > 0 {
			s.layoutGroup(ctx, 1, left, " · ")
			if h > 1 {
				y, h = 1, h-1
			} else {
				x = width - 3*len(dock)
			}
		}
	}
	area := width - x
	if s.projection.Phone {
		// The phone tab bar: icons only, evenly spaced and centred, the
		// active destination on a pill. The label names the control.
		iconW := ui.LargeIconCols
		for _, segment := range dock {
			if segment.Icon == "" {
				iconW = max(iconW, rendering.VisibleWidth(segment.Text)) // plain mode: the names
			}
		}
		slots, icons := ui.PhoneTabSlots(area, len(dock), iconW)
		for i, segment := range dock {
			if i >= len(slots) {
				break
			}
			slot := slots[i]
			style := ui.SpanStyle{Surface: s.surface, Tab: true, TabIcon: icons[i], Active: segment.Active, Attention: segment.Attention,
				IconAbove: segment.Icon, Badge: segment.Indicator, Tooltip: cmp.Or(segment.Detail, segment.Text)}
			s.actions.Place(ctx, ui.Rect{X: x + slot.X, Y: y, W: slot.W, H: h}, segment.Text, segment.Action, segment.TargetID, style)
		}
		return
	}
	labels := true
	for _, segment := range dock {
		if segment.Indicator == "" && rendering.VisibleWidth(segment.Text)+1 > area/len(dock) {
			labels = false
			break
		}
	}
	for i, segment := range dock {
		w := area / len(dock)
		if i < area%len(dock) {
			w++
		}
		text, icon := segment.Text, segment.Icon
		if segment.Indicator != "" {
			// Stack the count below its icon on a touch dock. Keep the
			// digits even when the navigation labels no longer fit.
			text = segment.Indicator
			if h == 1 {
				text, icon = icon+text, ""
			}
		} else if !labels {
			text, icon = dockIcon(segment), ""
		}
		ink := segment.Role
		if segment.Active || segment.Attention {
			ink = ui.ColorAccent
		}
		style := ui.SpanStyle{Ink: ink, Surface: s.surface, Active: segment.Active, Attention: segment.Attention,
			IconAbove: icon, PadLeft: max(0, (w-rendering.VisibleWidth(text))/2), Tooltip: cmp.Or(segment.Detail, segment.Text)}
		s.actions.Place(ctx, ui.Rect{X: x, Y: y, W: w, H: h}, text, segment.Action, segment.TargetID, style)
		x += w
	}
}

// dockIcon is the narrow form of a destination: its icon, or its name.
func dockIcon(segment Segment) string {
	if segment.Icon != "" {
		return segment.Icon
	}
	return segment.Text
}

// paintedGroupWidth measures the columns layoutGroup uses for a group. A pill
// strip drops its trailing pad on the last pill so the strip's label and its
// fill both end exactly on the shared rail instead of a column short of it.
func paintedGroupWidth(segments []Segment, separator string) int {
	width := segmentsWidth(segments, separator)
	if len(segments) > 0 && segments[len(segments)-1].Pill && width > 0 {
		width--
	}
	return width
}

// groupSeparator keeps the pill strip contiguous: color changes are the only
// boundaries. Plain guidance segments keep their dotted separator.
func groupSeparator(segments []Segment) string {
	if hasPills(segments) {
		return ""
	}
	return " · "
}

func (s *Screen) layoutGroup(ctx ui.LayoutContext, x int, segments []Segment, separator string) {
	for i, segment := range segments {
		if i > 0 && separator != "" {
			s.guides = append(s.guides, guideRun{x, separator, ui.ColorMuted})
			x += rendering.VisibleWidth(separator)
		}
		label := segmentLabel(segment)
		w := rendering.VisibleWidth(label)
		pad := 0
		if segment.Pill {
			pad = 1
			w++
			if i != len(segments)-1 {
				w++
			}
		}
		if segment.Action == "" {
			s.guides = append(s.guides, guideRun{x + pad, label, segment.Role})
		} else {
			style := ui.SpanStyle{Ink: segment.Role, Surface: s.surface, Fill: segment.FillRole,
				Pill: segment.Pill, Active: segment.Active || segment.Primary, Attention: segment.Attention, Blink: segment.Blink, PadLeft: pad}
			if segment.Pill {
				style.Tooltip = segment.Detail
			}
			if segment.Indicator != "" {
				style.Tooltip = segment.Text
			}
			h := 1
			if s.projection.Phone && len(s.projection.Dock) == 0 {
				h = s.Bounds().H - s.row
			}
			s.actions.Place(ctx, ui.Rect{X: x, Y: s.row, W: w, H: h}, label, segment.Action, segment.TargetID, style)
		}
		x += w
	}
}

// HandleAction sends the mounted footer action to the shell.
func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	target, _ := action.Payload.(string)
	msg := ActionMsg{Action: action.ID, TargetID: target}
	for _, segment := range s.projection.Left {
		if segment.Action == action.ID && segment.TargetID == target {
			msg.Detail = segment.Detail
			break
		}
	}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }}
}

func (s *Screen) Semantics() ui.Semantics {
	parts := make([]string, 0, len(s.projection.Dock)+len(s.projection.Left)+len(s.projection.Right))
	for _, segment := range append(append(append([]Segment(nil), s.projection.Dock...), s.projection.Left...), s.projection.Right...) {
		parts = append(parts, segment.Text)
	}
	return ui.Semantics{Role: ui.RoleGroup, Label: strings.Join(parts, " ")}
}

// SegmentBounds returns the mounted control's footer-local bounds for menus.
func (s *Screen) SegmentBounds(action string) (ui.Rect, bool) { return s.actions.Bounds(action) }

func (s *Screen) Overflow() []Segment { return append([]Segment(nil), s.overflow...) }

// segmentFit reuses bounded footer-sized scratch between frames. Guidance and
// overflow fitting must not allocate a fresh projection on every idle paint.
type segmentFit struct {
	indices  []int
	kept     []bool
	segments []Segment
}

func (f *segmentFit) fit(segments []Segment, width int, separator string) []Segment {
	f.segments = f.segments[:0]
	if width <= 0 {
		return f.segments
	}
	f.indices = f.indices[:0]
	for index, segment := range segments {
		if segment.Text != "" {
			f.indices = append(f.indices, index)
		}
	}
	slices.SortStableFunc(f.indices, func(i, j int) int { return cmp.Compare(segments[i].Priority, segments[j].Priority) })
	f.kept = slices.Grow(f.kept[:0], len(segments))[:len(segments)]
	clear(f.kept)
	used, count := 0, 0
	for _, index := range f.indices {
		needed := segmentWidth(segments[index])
		if segments[index].Pill {
			// Conservative: a strip's last pill drops its trailing pad, so a kept
			// set paints up to one column narrower than measured here.
			needed += 2
		}
		if count > 0 {
			needed += rendering.VisibleWidth(separator)
		}
		if used+needed <= width {
			f.kept[index], used, count = true, used+needed, count+1
		}
	}
	// A transient notice is a single, non-actionable priority-zero segment.
	// On a narrow rail, retain its leading meaning instead of dropping the
	// whole notice and letting the navigation strip take its space.
	if count == 0 && len(f.indices) == 1 {
		segment := segments[f.indices[0]]
		if segment.Compact != "" && rendering.VisibleWidth(segment.Compact) <= width {
			segment.Text = segment.Compact
			f.segments = append(f.segments, segment)
			return f.segments
		}
		if segment.Priority == 0 && !segment.Pill && segment.Action == "" {
			segment.Text = rendering.TruncateLine(segment.Text, width)
			f.segments = append(f.segments, segment)
			return f.segments
		}
	}
	for index, segment := range segments {
		if f.kept[index] {
			if segment.Extra != "" { // Spend only the room left after all destinations fit.
				if n := rendering.VisibleWidth(segment.Extra) + 1; used+n <= width {
					segment.Text += " " + segment.Extra
					used += n
				}
			}
			f.segments = append(f.segments, segment)
		}
	}
	return f.segments
}

func hasPills(segments []Segment) bool {
	for _, segment := range segments {
		if segment.Pill {
			return true
		}
	}
	return false
}

// keptPillsWidth is the width of Workspace, the open panel, and panels
// that need attention, plus the More pill, measured as the
// overflow fit measures them. It allocates nothing on the paint path.
func keptPillsWidth(segments []Segment, separator string) int {
	width, count := 0, 0
	for _, segment := range segments {
		if !segment.Pill || segment.Action != "workspace" && !segment.Active && !segment.Attention {
			continue
		}
		if count > 0 {
			width += rendering.VisibleWidth(separator)
		}
		width += segmentWidth(segment) + 2
		count++
	}
	if count == 0 {
		return 0
	}
	return width + rendering.VisibleWidth("More") + 2
}

func segmentsWidth(segments []Segment, separator string) int {
	width := 0
	for index, segment := range segments {
		if index > 0 {
			width += rendering.VisibleWidth(separator)
		}
		width += segmentWidth(segment)
		if segment.Pill {
			width += 2
		}
	}
	return width
}

// A count can have a joined inline label (@2) while keeping its icon and
// digits separate for the two-row touch dock.
func (s Segment) inlineParts() (icon, label string) {
	if s.Indicator != "" && s.Icon != "" {
		if s.Compact != "" {
			return "", s.Compact
		}
		return s.Icon, s.Indicator
	}
	return s.Icon, s.Text
}

func segmentWidth(segment Segment) int {
	icon, label := segment.inlineParts()
	width := rendering.VisibleWidth(label)
	if icon != "" {
		width += rendering.VisibleWidth(icon) + 1
	}
	return width
}

func segmentLabel(segment Segment) string {
	icon, label := segment.inlineParts()
	if icon == "" {
		return label
	}
	return icon + " " + label
}
