// Package shellheader provides the native persistent header chrome.
package shellheader

import (
	"slices"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

const ScreenID ui.ComponentID = "shellheader"

const ConnectionAction = "connection-health"
const ConnectionSignalAction = "connection-signal"

// Agent selectors share one compact menu when the individual controls do not fit.
const (
	AccessAction  = "agent.access"
	AccountAction = "agent.account"
	ModelAction   = "agent.model"
	EffortAction  = "agent.effort"
	AgentAction   = "agent.options"
	UsageAction   = "agent.usage"
	CostAction    = "agent.cost"
)

// ConnectionState affects only the wordmark's ink and attention mark. The
// viewmodel derives it from the attached transport, never agent/provider work.
type ConnectionState uint8

const (
	ConnectionReady ConnectionState = iota
	ConnectionConnecting
	ConnectionReconnecting
	ConnectionSlow
	ConnectionOffline
)

// Wordmark links the Crude name and any connection warning to connection details.
func Wordmark(state ConnectionState, nerd bool) Segment {
	text := "Crude"
	switch state {
	case ConnectionReconnecting, ConnectionSlow:
		text += " " + ui.WarningIcon.ForFont(nerd)
	case ConnectionOffline:
		text += " " + ui.ErrorIcon.ForFont(nerd)
	}
	return Segment{Text: text, Role: ui.ColorAccent, Action: ConnectionAction}
}

// Projection is the presentation data for one header paint.
type Projection struct {
	ModelName     string
	YOLO          bool
	StartTime     time.Time
	Usage         string // plain-text usage/readiness (from status UsageView)
	ViewLabel     string
	Width         int
	LeftSegments  []Segment
	RightSegments []Segment
	// NavSegments are the Go Back / Go Forward arrows, painted right after
	// the wordmark (the first left segment) like an IDE title bar.
	NavSegments []Segment
	Connection  ConnectionState
	Remote      bool
	Phone       bool // large touch actions instead of a separator
}

type Segment struct {
	Text string
	// Short replaces Text when the full text does not fit, so the segment
	// keeps its place instead of disappearing.
	Short    string
	Role     ui.SemanticColor
	Action   string
	TargetID string
	Priority int
	Tooltip  string
	// Level draws a line in the place of the first cells of Text. Short has
	// no line.
	Level ui.Level
}

type ActionMsg struct {
	Action   string
	TargetID string
}

type positionedRun struct {
	x int
	paintRun
}

type paintRun struct {
	text string
	fg   cell.Color
	attr cell.Attrs
}

// Screen paints the two-row header (content + separator) via Host.Paint.
type Screen struct {
	ui.Base
	th           *theme.Theme
	tokens       *ui.TokenSet
	proj         Projection
	actions      ui.ActionSpans
	runs         []positionedRun
	widthProfile uint64
	layoutDirty  bool
}

// nowFunc is a test seam for deterministic paint goldens (the header renders
// an elapsed clock). Production uses time.Now; tests freeze it.
var nowFunc = time.Now

// New creates a header screen.
func New(th *theme.Theme) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	return &Screen{
		Base:   ui.NewBase(ScreenID),
		th:     th,
		tokens: ui.NewTokenSet(th),
	}
}

// SetTokens updates runtime theme tokens.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	if s.tokens != tokens {
		s.tokens, s.layoutDirty = tokens, true
	}
}

// SetTheme replaces the theme used for spacing and colors.
func (s *Screen) SetTheme(th *theme.Theme) {
	if th == nil {
		return
	}
	s.th = th
	s.SetTokens(ui.NewTokenSet(th))
}

// SetProjection updates header content for the next paint.
func (s *Screen) SetProjection(p Projection) bool {
	old := s.proj
	changed := old.ModelName != p.ModelName || old.YOLO != p.YOLO || old.StartTime != p.StartTime || old.Usage != p.Usage || old.ViewLabel != p.ViewLabel || old.Width != p.Width || old.Connection != p.Connection || old.Remote != p.Remote || old.Phone != p.Phone ||
		!slices.Equal(old.LeftSegments, p.LeftSegments) || !slices.Equal(old.RightSegments, p.RightSegments) ||
		!slices.Equal(old.NavSegments, p.NavSegments)
	s.layoutDirty = s.layoutDirty || changed
	s.proj = p
	return changed
}

// Children returns the actions fitted into the header.
func (s *Screen) Children() []ui.Component { return s.actions.Children() }

func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	h := 2
	if cs.MaxH > 0 && cs.MaxH < h {
		h = cs.MaxH
	}
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: h})
}

func (s *Screen) layoutWidth() int {
	width := s.Bounds().W
	if s.proj.Width > 0 {
		width = min(width, s.proj.Width)
	}
	return width
}

// Layout fits header status and navigation within the available width.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	old := s.Bounds()
	s.SetBounds(r)
	generation := rendering.WidthProfileGeneration()
	if !s.layoutDirty && old.W == r.W && old.H == r.H && generation == s.widthProfile {
		return
	}
	s.layoutDirty, s.widthProfile = false, generation
	s.actions.Begin(s.ID(), s.tokens)
	s.runs = s.runs[:0]
	left, right := ui.ShellContentRail(s.tokens, s.layoutWidth())
	if !r.Empty() && (len(s.proj.LeftSegments) > 0 || len(s.proj.RightSegments) > 0) {
		if s.proj.Phone {
			s.layoutPhone(ctx, s.layoutWidth())
		} else {
			s.layoutSegments(ctx, left, right-left)
		}
	}
	s.actions.End()
}

func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	b := s.Bounds()
	if b.Empty() || buf == nil {
		return
	}
	width := s.layoutWidth()
	// The whole phone header is tappable, including the space above
	// and below its centred labels.
	row := 0
	if s.proj.Phone {
		row = (b.H - 1) / 2
	}
	if s.proj.Phone || s.proj.Remote {
		role := phoneSurface
		if s.proj.Remote && !s.proj.Phone {
			role = ui.ColorRemoteHeaderBg
		}
		h := 1
		if s.proj.Phone {
			h = b.H
		}
		buf.FillRect(surface.Rect{X: ox + b.X, Y: oy + b.Y, W: width, H: h}, cell.BlankCell(s.color(role)))
	}
	leftRail, rightRail := ui.ShellContentRail(s.tokens, width)
	innerW := max(rightRail-leftRail, 1)

	if len(s.proj.LeftSegments) > 0 || len(s.proj.RightSegments) > 0 {
		for _, run := range s.runs {
			buf.WriteString(ox+b.X+run.x, oy+b.Y+row, run.text, run.fg, cell.NoColor, run.attr)
		}
	} else {
		left, right := s.buildRuns(innerW)
		y := oy + b.Y
		x := ox + b.X + leftRail
		writeRuns(buf, x, y, left)
		rightW := runsWidth(right)
		writeRuns(buf, ox+b.X+leftRail+innerW-rightW, y, right)
	}

	// Separator row
	border := s.color(ui.ColorBorder)
	sepY := oy + b.Y + 1
	if b.H >= 2 && !s.proj.Phone {
		buf.WriteString(ox+b.X, sepY, strings.Repeat(string(ui.FirstRune(s.tokens.Glyphs().BorderH, '─')), max(0, b.W)), border, cell.NoColor, 0)
	}
}

// HandleAction sends the mounted header action to the shell.
func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	target, _ := action.Payload.(string)
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ActionMsg{Action: action.ID, TargetID: target} }}
}

func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleLabel, Label: "Header"}
}

func (s *Screen) NeedsAnimation() bool {
	return s.connectionAnimates() || s.levelWorks()
}

// LevelMoves reports whether a level moves to its new place at frame.
func (s *Screen) LevelMoves(frame int) bool { return s.actions.Moving(frame) }

func (s *Screen) levelWorks() bool {
	return slices.ContainsFunc(s.proj.RightSegments, func(segment Segment) bool { return segment.Level.Working })
}

func (s *Screen) connectionAnimates() bool {
	return s.proj.Connection == ConnectionConnecting || s.proj.Connection == ConnectionReconnecting
}

// ActionBounds returns the mounted control's header-local bounds for popovers.
func (s *Screen) ActionBounds(action string) ui.Rect {
	r, _ := s.actions.Bounds(action)
	return r
}

func (s *Screen) color(role ui.SemanticColor) cell.Color {
	if s.tokens != nil {
		return s.tokens.Color(role)
	}
	return cell.NoColor
}

// Phone app bar slots: every control owns a slot this wide, with its icon
// in the middle column. The leading icon sits on the phone margin and the
// title starts on the phone label column, as rows below it do.
const phoneSlot = ui.PhoneLabelCol

// phoneSurface is the background of the app bar and of the tab bar below: one
// frame around the page. A phone always works on another computer, so its bar
// needs no color for that; the connection signal shows the state.
const phoneSurface = ui.ColorPopupBg

// layoutPhone places the phone app bar: the leading control, the title and
// the trailing controls, each in a slot as tall as the bar.
func (s *Screen) layoutPhone(ctx ui.LayoutContext, width int) {
	x := 0
	for _, segment := range s.proj.LeftSegments[:min(1, len(s.proj.LeftSegments))] {
		s.placePhoneSlot(ctx, x, segment, ui.LargeIconStartMark)
		x += phoneSlot
	}
	end := width
	right := s.proj.RightSegments[:min(3, len(s.proj.RightSegments))]
	for i, segment := range slices.Backward(right) {
		end -= phoneSlot
		if end < x {
			break
		}
		mark := ui.LargeIconMark
		if i == len(right)-1 {
			mark = ui.LargeIconEndMark
		}
		s.placePhoneSlot(ctx, end, segment, mark)
	}
	if len(s.proj.NavSegments) > 0 {
		title := s.proj.NavSegments[0]
		room := max(0, end-x-1)
		title.Text = rendering.TruncateVisual(title.Text, room, "…")
		s.runs = append(s.runs, positionedRun{x, paintRun{text: title.Text, fg: s.color(title.Role), attr: cell.AttrBold}})
	}
}

// placePhoneSlot mounts one icon control in a full-height slot at x. The
// icon sits on the slot's middle columns, and mark puts the outer icons of the
// bar on the page's margins.
func (s *Screen) placePhoneSlot(ctx ui.LayoutContext, x int, segment Segment, mark string) {
	icon := ui.LargeIcon(segment.Text, mark)
	pad := max(0, (phoneSlot-rendering.VisibleWidth(icon))/2)
	label := strings.Repeat(" ", pad) + icon + strings.Repeat(" ", max(0, phoneSlot-pad-rendering.VisibleWidth(icon)))
	style := ui.SpanStyle{Ink: segment.Role, Tooltip: segment.Tooltip, Surface: phoneSurface}
	s.actions.Place(ctx, ui.Rect{X: x, W: phoneSlot, H: s.Bounds().H}, label, segment.Action, segment.TargetID, style)
}

func (s *Screen) layoutSegments(ctx ui.LayoutContext, x, innerW int) {
	nav := s.proj.NavSegments
	navW, gap := 0, 2
	if len(s.proj.LeftSegments) > 0 && len(nav) > 0 {
		// The compact menu already owns the gap before the wordmark.
		if strings.HasSuffix(s.proj.LeftSegments[0].Text, " ") {
			gap = 0
		}
		navW = gap + segmentWidth(nav, " ")
	}
	leftBudget := min(innerW, max(10, innerW/3)+navW)
	left := fitIdentity(s.proj.LeftSegments, leftBudget-navW)
	leftW := segmentWidth(left, "  ")
	if len(left) == 0 {
		navW = 0
	}
	leftW += navW
	right := s.fitRight(max(0, innerW-leftW-2), " · ")
	// A control on the right is worth more than the rest of a long path.
	if len(right) < len(s.proj.RightSegments) {
		if short := shortIdentity(left, s.proj.LeftSegments); segmentWidth(short, "  ") < leftW-navW {
			shortW := segmentWidth(short, "  ") + navW
			if more := s.fitRight(max(0, innerW-shortW-2), " · "); len(more) > len(right) {
				left, leftW, right = short, shortW, more
			}
		}
	}
	rightW := segmentWidth(right, " · ")
	// The initial split protects the right side. Give its unused cells back
	// to the identity group before omitting a branch or one of its counts.
	if room := innerW - rightW - 2 - navW; room > leftBudget-navW && leftW-navW < segmentWidth(s.proj.LeftSegments, "  ") {
		left = fitIdentity(s.proj.LeftSegments, room)
		leftW = segmentWidth(left, "  ") + navW
	}
	if navW > 0 {
		// Wordmark, then the arrows, then the rest of the identity.
		s.layoutGroup(ctx, x, left[:1], "  ")
		localX := segmentWidth(left[:1], "  ") + gap
		s.layoutGroup(ctx, x+localX, nav, " ")
		if len(left) > 1 {
			localX += navW - gap + 2
			s.layoutGroup(ctx, x+localX, left[1:], "  ")
		}
	} else {
		s.layoutGroup(ctx, x, left, "  ")
	}
	rightX := max(leftW+2, innerW-rightW)
	s.layoutGroup(ctx, x+rightX, right, " · ")
}

func (s *Screen) layoutGroup(ctx ui.LayoutContext, x int, segments []Segment, separator string) {
	for i, segment := range segments {
		if i > 0 {
			gap := rendering.VisibleWidth(separator)
			if !ui.IsIcon(segment.Text) { // a dot parts words; an icon stands by itself
				s.runs = append(s.runs, positionedRun{x, paintRun{text: separator, fg: s.color(ui.ColorMuted)}})
			}
			x += gap
		}
		width := rendering.VisibleWidth(segment.Text)
		bold := segment.Role == ui.ColorAccent
		if segment.Action == "" {
			attrs := cell.Attrs(0)
			if bold {
				attrs = cell.AttrBold
			}
			s.runs = append(s.runs, positionedRun{x, paintRun{text: segment.Text, fg: s.color(segment.Role), attr: attrs}})
		} else {
			style := ui.SpanStyle{Ink: segment.Role, Bold: bold, Tooltip: segment.Tooltip, Halo: !s.proj.Phone, Level: segment.Level}
			h := 1
			if s.proj.Phone {
				style.Surface, h = ui.ColorPopupBg, s.Bounds().H
			}
			if s.proj.Remote {
				style.Surface = ui.ColorRemoteHeaderBg
			}
			if segment.Action == ConnectionAction {
				if suffix, ok := strings.CutPrefix(segment.Text, "Crude"); ok {
					style.AccentSuffix, style.SuffixInk = suffix, ui.ColorWarning
					if s.proj.Connection == ConnectionOffline {
						style.SuffixInk = ui.ColorError
					}
					if s.connectionAnimates() {
						style.TideWidth = rendering.VisibleWidth("Crude")
					}
				}
			}
			s.actions.Place(ctx, ui.Rect{X: x, W: width, H: h}, segment.Text, segment.Action, segment.TargetID, style)
		}
		x += width
	}
}

// fitRight never leaves a partial set of connection selectors. Collapse
// them as a unit, preserving the access warning and the usage readings.
func (s *Screen) fitRight(width int, separator string) []Segment {
	all := s.proj.RightSegments
	fitted := fitSegments(all, width, separator, false)
	isChoice := func(seg Segment) bool {
		return seg.Action == AccountAction || seg.Action == ModelAction || seg.Action == EffortAction
	}
	first := slices.IndexFunc(all, isChoice)
	if first < 0 {
		return fitted
	}
	n := 0
	for _, seg := range fitted {
		if isChoice(seg) {
			n++
		}
	}
	if n == 3 {
		return fitted
	}
	folded := make([]Segment, 0, len(all))
	for i, seg := range all {
		if i == first {
			mark := ui.DropdownChevron(s.tokens)
			label, short := "Agent "+mark, "⋯"
			if slices.ContainsFunc(all, func(s Segment) bool { return s.Action == EffortAction && s.Short == "∞" }) {
				label, short = "∞ Agent "+mark, "∞"
			}
			folded = append(folded, Segment{Text: label, Short: short, Role: ui.ColorMuted, Tooltip: "Agent settings", Action: AgentAction, TargetID: seg.TargetID, Priority: -1})
		}
		if !isChoice(seg) {
			folded = append(folded, seg)
		}
	}
	return fitSegments(folded, width, separator, false)
}

// fitIdentity reserves room for the controls before expanding paths and
// branch names. Never shorten a count or make its target a partial number.
func fitIdentity(all []Segment, width int) []Segment {
	if segmentWidth(all, "  ") <= width {
		return all
	}
	return fitSegments(all, width, "  ", true)
}

// shortIdentity returns the fitted segments with their short text.
func shortIdentity(fitted, all []Segment) []Segment {
	out := slices.Clone(fitted)
	for i := range out {
		for _, segment := range all {
			if segment.Action == out[i].Action && segment.Short != "" && rendering.VisibleWidth(segment.Short) < rendering.VisibleWidth(out[i].Text) {
				out[i].Text = segment.Short
			}
		}
	}
	return out
}

func fitSegments(segments []Segment, width int, separator string, compactFirst bool) []Segment {
	if width <= 0 {
		return nil
	}
	indices := make([]int, 0, len(segments))
	for index, segment := range segments {
		if segment.Text != "" {
			indices = append(indices, index)
		}
	}
	sort.SliceStable(indices, func(i, j int) bool {
		return segments[indices[i]].Priority < segments[indices[j]].Priority
	})
	kept := make([]string, len(segments))
	used, count := 0, 0
	for _, index := range indices {
		sep := 0
		if count > 0 {
			sep = rendering.VisibleWidth(separator)
		}
		full, short := segments[index].Text, segments[index].Short
		if compactFirst && short != "" {
			full, short = short, full
		}
		for _, text := range [...]string{full, short} {
			if needed := sep + rendering.VisibleWidth(text); text != "" && used+needed <= width {
				kept[index], used, count = text, used+needed, count+1
				break
			}
		}
	}
	if compactFirst {
		// Expand the branch before the workspace path: the folder name is
		// already visible. Keep both ends of a name that still does not fit.
		for i := len(kept) - 1; i >= 0 && used < width; i-- {
			if kept[i] == "" || kept[i] == segments[i].Text {
				continue
			}
			current := rendering.VisibleWidth(kept[i])
			expanded := rendering.TruncateMiddleVisual(segments[i].Text, current+width-used, "…")
			if extra := rendering.VisibleWidth(expanded) - current; extra > 0 {
				kept[i] = expanded
				used += extra
			}
		}
	}
	out := make([]Segment, 0, count)
	for index, segment := range segments {
		if kept[index] != "" {
			if kept[index] != segment.Text {
				segment.Level = ui.Level{}
			}
			segment.Text = kept[index]
			out = append(out, segment)
		}
	}
	return out
}

func segmentWidth(segments []Segment, separator string) int {
	width := 0
	for index, segment := range segments {
		if index > 0 {
			width += rendering.VisibleWidth(separator)
		}
		width += rendering.VisibleWidth(segment.Text)
	}
	return width
}

func (s *Screen) buildRuns(innerW int) (left, right []paintRun) {
	muted := s.color(ui.ColorMuted)
	accent := s.color(ui.ColorAccent)
	errC := s.color(ui.ColorError)
	headerFG := accent
	if s.th != nil {
		headerFG = rendering.ThemeColorToCell(s.th.Colors.Accent)
	}

	modelBudget := max(1, (s.proj.Width-4)/3)
	if s.proj.Width <= 0 {
		modelBudget = max(1, (innerW-4)/3)
	}
	model := rendering.TruncateLine(s.proj.ModelName, modelBudget)

	left = []paintRun{{text: "crude", fg: headerFG, attr: cell.AttrBold}}
	if model != "" {
		left = append(left, paintRun{text: "  ", fg: muted}, paintRun{text: model, fg: muted})
	}
	if s.proj.ViewLabel != "" {
		left = append(left,
			paintRun{text: "  ", fg: muted},
			paintRun{text: "⟨" + s.proj.ViewLabel + "⟩", fg: accent, attr: cell.AttrBold},
		)
	}

	usage := s.proj.Usage
	start := s.proj.StartTime
	if start.IsZero() {
		start = nowFunc()
	}
	clock := nowFunc().Sub(start).Truncate(time.Second).String()

	appendRight := func(usageText string) []paintRun {
		var parts [][]paintRun
		if s.proj.YOLO {
			parts = append(parts, []paintRun{{text: ui.IconText(ui.WarningIcon.ForFont(s.tokens.NerdFont()), "YOLO"), fg: errC, attr: cell.AttrBold}})
		}
		if usageText != "" {
			parts = append(parts, []paintRun{{text: usageText, fg: muted}})
		}
		parts = append(parts, []paintRun{{text: clock, fg: muted}})
		var out []paintRun
		for i, p := range parts {
			if i > 0 {
				out = append(out, paintRun{text: "  ·  ", fg: muted})
			}
			out = append(out, p...)
		}
		return out
	}

	right = appendRight(usage)
	overflow := runsWidth(left) + runsWidth(right) - innerW
	if overflow > 0 && usage != "" {
		usage = rendering.TruncateLine(usage, max(0, rendering.VisibleWidth(usage)-overflow))
		right = appendRight(usage)
	}
	leftBudget := innerW - runsWidth(right)
	if runsWidth(left) > leftBudget {
		left = truncateRuns(left, max(0, leftBudget))
	}
	return left, right
}

func runsWidth(runs []paintRun) int {
	w := 0
	for _, r := range runs {
		w += rendering.VisibleWidth(r.text)
	}
	return w
}

func writeRuns(buf *surface.CellBuffer, x, y int, runs []paintRun) {
	for _, r := range runs {
		if r.text == "" {
			continue
		}
		buf.WriteString(x, y, r.text, r.fg, cell.NoColor, r.attr)
		x += rendering.VisibleWidth(r.text)
	}
}

func truncateRuns(runs []paintRun, maxW int) []paintRun {
	if maxW <= 0 {
		return nil
	}
	var out []paintRun
	used := 0
	for _, r := range runs {
		tw := rendering.VisibleWidth(r.text)
		if used+tw <= maxW {
			out = append(out, r)
			used += tw
			continue
		}
		remain := maxW - used
		if remain <= 0 {
			break
		}
		out = append(out, paintRun{
			text: rendering.TruncateLine(r.text, remain),
			fg:   r.fg,
			attr: r.attr,
		})
		break
	}
	return out
}

// PlainLine returns a plain-text one-line header for tests.
func PlainLine(p Projection) string {
	s := New(theme.DefaultDark())
	s.SetProjection(p)
	pad := s.th.Spacing.PadLR
	innerW := max(p.Width-pad*2, 1)
	left, right := s.buildRuns(innerW)
	var lb, rb strings.Builder
	for _, r := range left {
		lb.WriteString(r.text)
	}
	for _, r := range right {
		rb.WriteString(r.text)
	}
	spacer := max(innerW-rendering.VisibleWidth(lb.String())-rendering.VisibleWidth(rb.String()), 0)
	return lb.String() + strings.Repeat(" ", spacer) + rb.String()
}
