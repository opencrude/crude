// Package problems is the Problems pane: every problem a language server or
// project check reported, grouped by file. Search ranks shallow files first;
// outside search the worst problem comes first.
//
// The screen owns presentation, selection and copy only. The owner supplies a
// Model and handles OpenMsg and ActionMsg; nothing here reads files or talks
// to a language server.
package problems

import (
	"crude/text/textsearch"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/insight"
)

// Component IDs used by the Problems screen.
const (
	ScreenID ui.ComponentID = "problems"
	FilterID ui.ComponentID = "problems/filter"
	ListID   ui.ComponentID = "problems/list"

	actionFirstResult                = "problems.first-result" // Enter in the search field
	ScrollID          ui.ComponentID = "problems/scroll"
	refreshID         ui.ComponentID = "problems/action/refresh"
	statusID          ui.ComponentID = "problems/action/status"
	statusAction                     = "problems:status"

	// listTop is the first list row: the header row, then its rule.
	listTop = 2
)

// Severity orders problems: errors first.
type Severity uint8

const (
	Error Severity = iota
	Warning
	Information
	Hint
)

// Problem is one reported problem. Line and Col are 1-based.
type Problem struct {
	Path     string
	Folder   string // workspace-relative folder; empty at the root
	Line     int
	Col      int
	Severity Severity
	Message  string
	Source   string // the producer, for example "compiler"
	Code     string
	Evidence insight.State
	Binding  string
	Limited  bool
	// Freshness says whether the problem's result describes the file now.
	// Out-of-date problems are listed after the others and are not counted.
	Freshness insight.Freshness
	// Setup says that the server cannot find a header or module the file
	// uses, most likely because of its project setup. Such problems are
	// listed after the others with a Setup tag and are not counted.
	Setup bool
	// Note is a short reason the problem cannot be opened now. Empty when
	// Go to problem works.
	Note string
	// Ref is the owner's reference, returned unchanged in OpenMsg.
	Ref any
}

// Status carries check information for the shell footer and a pane action.
type Status struct {
	Text string // short footer text, such as "Restricted mode"
	// Detail is the full reason behind Text. The footer menu and agent reads
	// show it; the footer itself stays short.
	Detail      string
	Servers     string   // running and failed servers, beside severity counts during analysis
	Progress    []string // short counts per server and root
	Attention   bool
	Action      string
	ActionLabel string
}

// Reason is the full status for a reader with room for it.
func (s Status) Reason() string {
	if s.Detail != "" {
		return s.Detail
	}
	return s.Text
}

// RefreshAction is the ActionMsg of the Refresh link: ask the language
// servers to check again without restarting the ones that work.
const RefreshAction = "problems:refresh"

const refreshLabel = "Refresh"

// Model is everything the pane shows.
type Model struct {
	Problems []Problem
	// Checked is false until any check produced results.
	Checked bool
	// Incomplete distinguishes observed clean results from complete checking.
	Incomplete bool
	Status     Status
	// Refresh shows the Refresh link. It is off while language servers cannot
	// run, because the status action is then the next step.
	Refresh bool
}

// OpenMsg asks the owner to show the problem in its file.
type OpenMsg struct{ Problem Problem }

// ActionMsg asks the owner to run the status action.
type ActionMsg struct{ Action string }

type group struct {
	path, name, folder string
	problems           []Problem
	counts             [4]int
	worst              Severity
	// wait occupies the file row while its previous problems are invalid.
	wait       string
	unverified bool
	// setup is a file whose every problem is from setup; such files sort
	// last. Freshness never moves a file: it changes while a server works,
	// and a file that jumped down and back up made the list twitch.
	setup bool
}

// row is a file row (problem < 0) or one visual line of a problem.
// The same projection owns painting, selection and pointer coordinates.
type row struct {
	group, problem int
	line           int
	text           string
	expandable     bool
	part           rowPart // what the row shows on a phone
}

// Screen is the Problems pane.
type Screen struct {
	ui.Base
	tokens    *ui.TokenSet
	filter    *ui.FilterField
	list      *list
	scrollbar *ui.ScrollbarControl
	model     Model
	modelAt   time.Time
	groups    []group
	rows      []row
	collapsed map[string]bool
	expanded  map[string]bool
	columns   columns
	// counts holds the shown problems by severity, and the out-of-date and
	// setup ones, derived once per rebuild for the header.
	counts           [4]int
	outOfDate, setup int
	unverified       int
	// wraps caches wrapped message lines for one message width, so a change
	// to one file does not wrap every other file's messages again.
	wraps         map[string][]string
	wrapRoom      int
	query         textsearch.Filter
	inset         int
	ruleInset     int
	link, refresh *statusLinkControl
	focus         func(ui.ComponentID)
	phone         bool // touch rows (phone.go)
}

func New(th *theme.Theme) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	ts := ui.NewTokenSet(th)
	s := &Screen{Base: ui.NewBase(ScreenID), tokens: ts, collapsed: map[string]bool{}, expanded: map[string]bool{}}
	s.filter = ui.NewFilterField(FilterID, ts)
	s.filter.SetPlaceholder("Search problems")
	s.filter.SetPromptPlacement(ui.PromptEnd)
	s.filter.SetSubmitAction(actionFirstResult)
	s.filter.OnChanged(s.applySearch)
	s.list = &list{Base: ui.NewBase(ListID), owner: s, scroll: ui.NewScrollModel(), hover: -1}
	s.scrollbar = ui.NewScrollbarControl(ScrollID, s.list.scroll, ts)
	s.scrollbar.SetSurfaceBackground(ui.ColorBg)
	s.refresh = s.newStatusLink(refreshID, refreshLabel, RefreshAction)
	s.link = s.newStatusLink(statusID, "", statusAction)
	s.SetTokens(ts)
	return s
}

func (s *Screen) applySearch(value string) {
	// Old rows index the old groups. A new search neither restores that
	// cursor nor completes a pointer gesture against a reordered file.
	s.rows = s.rows[:0]
	s.list.CancelPointerCapture()
	s.list.lastClickKey, s.list.lastClickAt = "", time.Time{}
	wasEmpty := s.query.Empty()
	s.query = textsearch.CompileFilter(strings.TrimSpace(value))
	if wasEmpty != s.query.Empty() {
		// Inspections keep their exact display order off the UI thread.
		s.groups = slices.Clone(s.groups)
		s.orderGroups()
	}
	s.rebuild()
	s.list.cursor, s.list.anchor, s.list.hover = 0, 0, -1
	s.list.scroll.ScrollTo(0)
}

func (s *Screen) SetTokens(ts *ui.TokenSet) {
	if ts == nil {
		return
	}
	s.tokens = ts
	s.filter.SetTokens(ts)
	s.filter.SetPrompt(ui.SearchGlyphEnd(ts))
	s.scrollbar.SetTokens(ts)
	for _, link := range s.statusControls() {
		link.SetTokens(ts)
	}
}

func (s *Screen) SetTheme(th *theme.Theme) {
	if th != nil {
		s.SetTokens(ui.NewTokenSet(th))
	}
}

// SetFocusHandler lets Tab and Down move keys between the filter and the
// list through the owner's Host.
func (s *Screen) SetFocusHandler(fn func(ui.ComponentID)) { s.focus = fn }

func (s *Screen) focusID(id ui.ComponentID) ui.EventResult {
	if s.focus != nil {
		s.focus(id)
	}
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
}

// SetDockHeaderInset keeps the header clear of the dock's own buttons.
func (s *Screen) SetDockHeaderInset(width int) {
	if width = max(0, width); s.inset != width {
		s.inset = width
		s.rebuild()
	}
}

// PreferredFocus puts keys on the list: arrows move, Ctrl+C copies.
func (s *Screen) PreferredFocus() ui.ComponentID { return ListID }

// SetModel replaces the problems. The selected problem stays selected when it
// is still reported.
func (s *Screen) SetModel(model Model) {
	l := s.list
	cursor, anchor := l.rowLocation(l.cursor), l.rowLocation(l.anchor)
	top := l.rowLocation(l.scroll.Offset())
	press := l.rowLocation(l.press)
	pressY := l.press - l.scroll.Offset()
	s.rows = s.rows[:0]
	s.model = model
	s.modelAt = time.Now()
	s.groups = buildGroups(model.Problems)
	s.orderGroups()
	if len(s.expanded) > 0 {
		retained := make(map[string]bool)
		for _, p := range model.Problems {
			if key := problemKey(p); s.expanded[key] {
				retained[key] = true
			}
		}
		s.expanded = retained
	}
	s.rebuild()
	if index := l.findLocation(cursor, true); index >= 0 {
		l.cursor = index
	}
	if index := l.findLocation(anchor, true); index >= 0 {
		l.anchor = index
	} else {
		l.anchor = l.cursor
	}
	if index := l.findLocation(top, true); index >= 0 {
		l.scroll.ScrollTo(index)
	}
	if l.pressing {
		index := l.findLocation(press, false)
		if index < 0 || index-l.scroll.Offset() != pressY {
			l.CancelPointerCapture()
			l.lastClickKey, l.lastClickAt = "", time.Time{}
		} else {
			l.press = index
		}
	}
	l.hover = -1
}

// Model returns the shown model.
func (s *Screen) Model() Model { return s.model }

// SetCheckStatus updates the header controls and footer evidence without
// regrouping or rewrapping the findings.
func (s *Screen) SetCheckStatus(status Status, checked, incomplete, refresh bool) {
	s.model.Status = status
	s.model.Checked, s.model.Incomplete, s.model.Refresh = checked, incomplete, refresh
	s.modelAt = time.Now()
}

// buildGroups orders problems within each file by severity, line and column.
func buildGroups(problems []Problem) []group {
	byPath := map[string]int{}
	var groups []group
	for _, problem := range problems {
		index, ok := byPath[problem.Path]
		if !ok {
			index = len(groups)
			byPath[problem.Path] = index
			groups = append(groups, group{path: problem.Path, name: filepath.Base(problem.Path), folder: problem.Folder, worst: Hint, setup: true})
		}
		g := &groups[index]
		g.problems = append(g.problems, problem)
		if problem.Freshness.Superseded() {
			g.wait = problem.Note
		} else if problem.Freshness == insight.FreshUnverified {
			g.unverified = true
		} else if problem.counted() {
			g.counts[min(int(problem.Severity), 3)]++
		}
		g.worst = min(g.worst, problem.Severity)
		g.setup = g.setup && problem.Setup
	}
	for i := range groups {
		sort.SliceStable(groups[i].problems, func(a, b int) bool {
			x, y := groups[i].problems[a], groups[i].problems[b]
			if x.Severity != y.Severity {
				return x.Severity < y.Severity
			}
			if x.Line != y.Line {
				return x.Line < y.Line
			}
			return x.Col < y.Col
		})
	}
	return groups
}

func (s *Screen) orderGroups() {
	groups := s.groups
	less := func(a, b int) bool {
		if groups[a].setup != groups[b].setup {
			return !groups[a].setup
		}
		if groups[a].worst != groups[b].worst {
			return groups[a].worst < groups[b].worst
		}
		return groups[a].path < groups[b].path
	}
	if s.query.Empty() {
		sort.SliceStable(groups, less)
		return
	}
	textsearch.SortTree(groups, func(i int) int { return textsearch.FolderDepth(groups[i].folder) }, less)
}

func (s *Screen) matches(g group, p Problem) bool {
	return matchesQuery(s.query, g, p)
}

func matchesQuery(query textsearch.Filter, g group, p Problem) bool {
	if query.Empty() {
		return true
	}
	return query.Match(g.name, g.folder, p.Message, p.Source)
}

func (s *Screen) rebuild() {
	key, selected := s.list.cursorKey()
	width := max(0, s.Bounds().W)
	viewport := max(0, s.Bounds().H-s.contentStart())
	if s.phone {
		s.buildRows(width) // the scroll position stands on the margin
		s.list.clamp()
		if selected {
			s.list.selectKey(key)
		}
		return
	}
	// Every shown problem takes at least one row. When they already exceed
	// the viewport, lay out once beside the scrollbar.
	if width > ui.ScrollbarWidth && s.minimumRows() > viewport {
		width -= ui.ScrollbarWidth
		s.buildRows(width)
	} else {
		s.buildRows(width)
		if len(s.rows) > viewport && width > ui.ScrollbarWidth {
			width -= ui.ScrollbarWidth
			s.buildRows(width)
		}
	}
	s.list.clamp()
	if selected {
		s.list.selectKey(key)
	}
}

// minimumRows counts file rows and one row per problem in expanded files.
func (s *Screen) minimumRows() int {
	n := 0
	for _, g := range s.groups {
		n++
		if !s.collapsed[g.path] && g.wait == "" {
			n += len(g.problems)
		}
	}
	return n
}

func problemKey(p Problem) string {
	return p.Path + "\x00" + strconv.Itoa(p.Line) + "\x00" + strconv.Itoa(p.Col) + "\x00" + strconv.Itoa(int(p.Severity)) + "\x00" + p.Source + "\x00" + p.Message
}

// wrapMessage returns the message's display lines for room columns. Lines are
// cached per room; the cache is bounded and starts over when it fills.
func (s *Screen) wrapMessage(message string, room int) []string {
	if room != s.wrapRoom || len(s.wraps) > 16384 {
		s.wraps, s.wrapRoom = make(map[string][]string), room
	}
	if lines, ok := s.wraps[message]; ok {
		return lines
	}
	lines := rendering.WordWrap(strings.Join(strings.Fields(message), " "), room)
	if len(lines) == 0 {
		lines = []string{""}
	}
	s.wraps[message] = lines
	return lines
}

// End-aligned counts and source locations need one clear cell at the
// edge. Do not inset the row background, pointer target, filter or track.
func metadataWidth(width int) int { return max(0, width-1) }

func (s *Screen) buildRows(width int) {
	width = metadataWidth(width)
	s.columns = columns{}
	s.counts, s.outOfDate, s.setup, s.unverified = [4]int{}, 0, 0, 0
	tagWidths := make(map[string]int)
	for _, g := range s.groups {
		waiting := false
		for _, p := range g.problems {
			if !s.matches(g, p) {
				continue
			}
			if p.Freshness.Superseded() {
				if !waiting {
					s.outOfDate++
					waiting = true
				}
				continue
			} else if p.Freshness == insight.FreshUnverified {
				s.unverified++
			} else if p.Setup {
				s.setup++
			} else {
				s.counts[min(int(p.Severity), 3)]++
			}
			// Positions are ASCII digits and a colon.
			s.columns.position = max(s.columns.position, digits(p.Line)+1+digits(p.Col))
			tag := problemTag(p)
			w, ok := tagWidths[tag]
			if !ok {
				w = rendering.VisibleWidth(tag)
				tagWidths[tag] = w
			}
			s.columns.tag = max(s.columns.tag, w)
		}
	}
	s.columns.tag = min(s.columns.tag, 20)
	if width < 60 {
		s.columns.tag = 0
	}
	room := max(1, width-s.columns.position-6)
	if s.columns.tag > 0 {
		room = max(1, room-s.columns.tag-2)
	}
	s.rows = s.rows[:0]
	for gi, g := range s.groups {
		start := len(s.rows)
		if s.phone {
			s.appendPhoneFile(gi)
		} else {
			s.rows = append(s.rows, row{group: gi, problem: -1})
		}
		shown := 0
		for pi, p := range g.problems {
			if !s.matches(g, p) {
				continue
			}
			shown++
			if s.phone && !s.collapsed[g.path] && !p.Freshness.Superseded() {
				s.appendPhoneProblem(gi, pi, p, s.Bounds().W)
				continue
			}
			if !s.collapsed[g.path] && !p.Freshness.Superseded() {
				var lines []string
				if width > 0 {
					lines = s.wrapMessage(p.Message, room)
				} else {
					lines = []string{strings.Join(strings.Fields(p.Message), " ")}
				}
				expandable := len(lines) > 3
				count := len(lines)
				if expandable && !s.expanded[problemKey(p)] {
					count = 3
				}
				for i, text := range lines[:count] {
					if i == count-1 && count < len(lines) {
						text = rendering.TruncateVisual(text, max(0, room-1), "") + "…"
					}
					s.rows = append(s.rows, row{group: gi, problem: pi, line: i, text: text, expandable: expandable})
				}
			}
		}
		if shown == 0 {
			s.rows = s.rows[:start]
		}
	}
}

func (s *Screen) headerSpan(width int) (left, right int) {
	return filterWidth(width) + 2, width - s.inset - 1
}

// contentStart leaves a second action row when the header cannot fit the
// repair action beside the filter and counts.
func (s *Screen) contentStart() int {
	if s.phone {
		return phoneListTop
	}
	if s.wrapStatusAction() {
		return listTop + 1
	}
	return listTop
}

func countPartsWidth(parts []countPart) int {
	w := 0
	for i, part := range parts {
		if i > 0 {
			w += 2
		}
		w += rendering.VisibleWidth(part.text)
	}
	return w
}

// shownProblems are the problems that pass the filter, in display order.
func (s *Screen) shownProblems() []Problem {
	var out []Problem
	for _, g := range s.groups {
		for _, p := range g.problems {
			if s.matches(g, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

func (s *Screen) Children() []ui.Component {
	children := []ui.Component{s.filter, s.list}
	if s.scrollbar.Needed() {
		children = append(children, s.scrollbar)
	}
	for _, link := range s.statusControls() {
		if !link.Bounds().Empty() {
			children = append(children, link)
		}
	}
	return children
}

func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// filterWidth leaves the rest of the header row to the counts and status.
func filterWidth(width int) int {
	return min(max(10, width/3), 48, max(0, width))
}

func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.ruleInset = ctx.DockInset
	changed := s.Bounds().W != r.W || s.Bounds().H != r.H || s.phone != ctx.Phone()
	s.SetBounds(r)
	s.phone = ctx.Phone()
	top := s.contentStart()
	changed = changed || s.list.Bounds().Y != min(top, r.H)
	listH := max(0, r.H-top)
	s.list.scroll.SetViewport(listH)
	if changed {
		s.rebuild()
	}
	if s.phone {
		s.layoutPhone(ctx, r)
		s.list.scroll.Clamp()
		return
	}
	s.filter.Layout(ctx, ui.Rect{W: filterWidth(r.W), H: min(1, r.H)})
	s.list.Layout(ctx, s.scrollbar.LayoutRight(ctx, ui.Rect{Y: min(top, r.H), W: r.W, H: listH}, 0))
	s.layoutActions(ctx)
	s.list.scroll.Clamp()
}

func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := s.Bounds()
	if r.Empty() {
		return
	}
	t := s.tokens
	bg := t.Color(ui.ColorBg)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	ruleY := s.contentStart() - 1
	if ruleY < r.H && !s.phone {
		rule := ui.FirstRune(t.Glyphs().BorderH, '-')
		for x := -s.ruleInset; x < r.W+s.ruleInset; x++ {
			buf.Set(ox+r.X+x, oy+r.Y+ruleY, cell.NewCell(rule, t.Color(ui.ColorBorder), bg, 0))
		}
	}
	s.paintHeader(buf, ox+r.X, oy+r.Y, r.W)
}

// paintHeader writes findings only. The footer owns language status and hints.
func (s *Screen) paintHeader(buf *surface.CellBuffer, x, y, width int) {
	t := s.tokens
	bg := t.Color(ui.ColorBg)
	left, right := s.headerSpan(width)
	row := 0
	if s.phone {
		left, right, row = 0, width, phoneCountsRow
	}
	for _, link := range s.statusControls() {
		if rect := link.Bounds(); !rect.Empty() && rect.Y == row {
			right = min(right, rect.X-1)
		}
	}
	if row >= s.Bounds().H || len(s.rows) == 0 {
		return // emptyState says it
	}
	y += row
	parts := s.countParts(false)
	if countPartsWidth(parts) > right-left {
		parts = s.countParts(true)
	}
	cx := left
	for _, part := range parts {
		w := rendering.VisibleWidth(part.text)
		if cx+w > right {
			break
		}
		buf.WriteString(x+cx, y, part.text, t.Color(part.role), bg, 0)
		cx += w + 2
	}
}

// emptyState is the page without problems: what the counts would say.
func (s *Screen) emptyState() ui.EmptyState {
	if !s.query.Empty() && len(s.model.Problems) > 0 {
		return ui.NoMatches
	}
	parts := s.countParts(false)
	if len(parts) == 0 {
		return ui.EmptyState{}
	}
	state := ui.EmptyState{Icon: ui.CheckCircleIcon, Title: strings.TrimSuffix(parts[0].text, ".")}
	hint := make([]string, 0, len(parts))
	for _, part := range parts[1:] {
		hint = append(hint, part.text)
	}
	state.Hint = strings.Join(hint, " · ")
	if !s.model.Checked {
		state.Icon.Nerd = ui.ProblemsIcon.Nerd
		if state.Hint == "" {
			state.Hint = "Results come from the language tools of the files you open."
		}
	}
	return state
}

type countPart struct {
	text string
	role ui.SemanticColor
}

// countParts is the header summary: only kinds that are present, or one
// plain sentence when there are none.
func (s *Screen) countParts(compact bool) []countPart {
	counts, outOfDate, setup := s.counts, s.outOfDate, s.setup
	var parts []countPart
	for severity, count := range counts {
		if count > 0 {
			label := plural(count, severityNoun(Severity(severity)))
			if compact || s.Bounds().W <= 60 && !s.phone {
				label = ui.DiagnosticCount(severity+1, count, s.tokens.NerdFont())
			} else if s.tokens.NerdFont() {
				label = ui.ActionIcon{Nerd: ui.DiagnosticGlyph(severity+1, true)}.Prefix(true, label)
			}
			parts = append(parts, countPart{label, severityRole(Severity(severity))})
		}
	}
	if len(parts) == 0 {
		switch {
		case outOfDate > 0 || setup > 0 || s.unverified > 0:
		case !s.query.Empty() && len(s.model.Problems) > 0:
			parts = append(parts, countPart{"No problems match the filter.", ui.ColorMuted})
		case !s.model.Checked:
			parts = append(parts, countPart{"No results yet.", ui.ColorMuted})
		case s.model.Incomplete:
			parts = append(parts, countPart{"No problems reported.", ui.ColorMuted})
		default:
			parts = append(parts, countPart{"No problems.", ui.ColorMuted})
		}
	}
	if setup > 0 {
		parts = append(parts, countPart{strconv.Itoa(setup) + " setup", ui.ColorMuted})
	}
	if s.unverified > 0 {
		label := strconv.Itoa(s.unverified) + " not confirmed"
		if compact {
			label = strconv.Itoa(s.unverified) + " unconfirmed"
		}
		parts = append(parts, countPart{label, ui.ColorMuted})
	}
	if outOfDate > 0 {
		label := plural(outOfDate, "file") + " awaiting reports"
		if compact {
			label = strconv.Itoa(outOfDate) + " waiting"
		}
		parts = append(parts, countPart{label, ui.ColorMuted})
	}
	return parts
}

func plural(n int, noun string) string {
	if n == 1 || noun == "information" {
		return strconv.Itoa(n) + " " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

func severityNoun(s Severity) string {
	return [...]string{"error", "warning", "information", "hint"}[min(int(s), 3)]
}

func severityRole(s Severity) ui.SemanticColor {
	return ui.DiagnosticColor(int(s) + 1)
}

// Handle routes keyboard navigation among the Problems controls.
func (s *Screen) Handle(_ ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() && evt.Key.Code == tea.KeyTab {
		return s.stepFocus(FilterID, evt.Key.Mod.Contains(tea.ModShift))
	}
	// Down from the filter goes directly to the result list.
	if evt.IsKey() && evt.Key.Code == tea.KeyDown {
		return s.focusID(ListID)
	}
	return ui.EventResult{}
}

func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Problems"}
}

// Line is the copy text of one problem: path:line:col, severity, message and
// source, tab-free so it pastes cleanly anywhere.
func Line(p Problem) string {
	text := fmt.Sprintf("%s:%d:%d  %s  %s", p.Path, p.Line, p.Col, severityNoun(p.Severity), p.Message)
	if p.Source != "" {
		text += "  (" + p.Source + ")"
	}
	return text
}

func linesText(problems []Problem) string {
	lines := make([]string, 0, len(problems))
	for _, p := range problems {
		if !p.Freshness.Superseded() {
			lines = append(lines, Line(p))
		}
	}
	return strings.Join(lines, "\n")
}

// RevealFile brings the first current result of a file into view. Preserve a
// search that already includes it; clear only a search that hides the file.
func (s *Screen) RevealFile(path string) bool {
	if s.collapsed[path] {
		delete(s.collapsed, path)
		s.rebuild()
	}
	for {
		for i, row := range s.rows {
			if row.problem >= 0 && s.groups[row.group].path == path {
				s.list.move(i, false)
				return true
			}
		}
		if s.query.Empty() {
			return false
		}
		s.filter.SetValue("")
		s.applySearch("")
	}
}

// SelectionText is the copy text of the selected rows. A file row stands for
// every problem in that file.
func (s *Screen) SelectionText() string { return linesText(s.list.selectedProblems()) }

// AllText is the copy text of every shown problem.
func (s *Screen) AllText() string { return linesText(s.shownProblems()) }

// Selected returns the problem under the cursor, if the cursor is on one.
func (s *Screen) Selected() (Problem, bool) { return s.list.cursorProblem() }

// ContextRow reads the problem and copy text at the clicked row without
// changing keyboard selection. A click inside a range copies that range.
func (s *Screen) ContextRow(localX, localY int) (Problem, string, bool) {
	lr := s.list.Bounds()
	if !lr.Contains(localX, localY) {
		return Problem{}, "", false
	}
	index := s.list.scroll.Offset() + localY - lr.Y
	if index < 0 || index >= len(s.rows) {
		return Problem{}, "", false
	}
	problem, onProblem := s.list.problemAt(index)
	if s.list.inSelection(index) {
		return problem, s.SelectionText(), onProblem
	}
	return problem, linesText(s.list.problemsInRange(index, index)), onProblem
}

// OpenSelected asks the owner to open the problem under the cursor.
func (s *Screen) OpenSelected() tea.Cmd {
	problem, ok := s.list.cursorProblem()
	if !ok || problem.Note != "" {
		return nil
	}
	return func() tea.Msg { return OpenMsg{Problem: problem} }
}

// list is the scrolled problem list. Selection is a row range from anchor to
// cursor; a drag or Shift+arrow extends it, and Ctrl+C copies it.
type list struct {
	ui.Base
	owner        *Screen
	scroll       *ui.ScrollModel
	cursor       int
	anchor       int
	hover        int
	press        int
	dragged      bool
	pressing     bool
	lastClickKey string
	lastClickAt  time.Time
}

func (l *list) clamp() {
	n := len(l.owner.rows)
	l.cursor = min(max(0, l.cursor), max(0, n-1))
	l.anchor = min(max(0, l.anchor), max(0, n-1))
	if l.hover >= n {
		l.hover = -1
	}
	l.scroll.SetContent(n)
	l.scroll.Clamp()
}

func (l *list) rowKey(index int) string {
	if index < 0 || index >= len(l.owner.rows) {
		return ""
	}
	r := l.owner.rows[index]
	g := l.owner.groups[r.group]
	if r.problem < 0 {
		return g.path
	}
	return problemKey(g.problems[r.problem])
}

// problemRowLocation keeps a continuation line, and falls back to the file
// header when a new report removes the selected diagnostic.
type problemRowLocation struct {
	path, key string
	line      int
}

func (l *list) rowLocation(index int) problemRowLocation {
	if index < 0 || index >= len(l.owner.rows) {
		return problemRowLocation{}
	}
	r := l.owner.rows[index]
	return problemRowLocation{path: l.owner.groups[r.group].path, key: l.rowKey(index), line: r.line}
}

func (l *list) findLocation(loc problemRowLocation, fileFallback bool) int {
	if loc.path == "" {
		return -1
	}
	fallback := -1
	for index, r := range l.owner.rows {
		if l.owner.groups[r.group].path != loc.path {
			continue
		}
		if r.line == loc.line && l.rowKey(index) == loc.key {
			return index
		}
		if fileFallback && r.problem < 0 {
			fallback = index
		}
	}
	return fallback
}

func (l *list) cursorKey() (string, bool) {
	key := l.rowKey(l.cursor)
	return key, key != ""
}

func (l *list) selectKey(key string) {
	for index := range l.owner.rows {
		if l.rowKey(index) == key {
			l.cursor, l.anchor = index, index
			return
		}
	}
}

func (l *list) inSelection(index int) bool {
	lo, hi := min(l.anchor, l.cursor), max(l.anchor, l.cursor)
	return index >= lo && index <= hi || l.sameProblem(index, lo) || l.sameProblem(index, hi)
}

func (l *list) sameProblem(a, b int) bool {
	rows := l.owner.rows
	return a >= 0 && b >= 0 && a < len(rows) && b < len(rows) &&
		rows[a].group == rows[b].group && rows[a].problem == rows[b].problem
}

func (l *list) cursorProblem() (Problem, bool) {
	return l.problemAt(l.cursor)
}

func (l *list) problemAt(index int) (Problem, bool) {
	if index < 0 || index >= len(l.owner.rows) {
		return Problem{}, false
	}
	r := l.owner.rows[index]
	if r.problem < 0 {
		return Problem{}, false
	}
	return l.owner.groups[r.group].problems[r.problem], true
}

func (l *list) selectedProblems() []Problem {
	return l.problemsInRange(min(l.anchor, l.cursor), max(l.anchor, l.cursor))
}

func (l *list) problemsInRange(lo, hi int) []Problem {
	if len(l.owner.rows) == 0 {
		return nil
	}
	seen := map[[2]int]bool{}
	var out []Problem
	add := func(gi, pi int) {
		if key := [2]int{gi, pi}; !seen[key] {
			seen[key] = true
			out = append(out, l.owner.groups[gi].problems[pi])
		}
	}
	for index := lo; index <= hi && index < len(l.owner.rows); index++ {
		r := l.owner.rows[index]
		g := l.owner.groups[r.group]
		if r.problem >= 0 {
			add(r.group, r.problem)
			continue
		}
		for pi, p := range g.problems {
			if l.owner.matches(g, p) {
				add(r.group, pi)
			}
		}
	}
	return out
}

func (l *list) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

func (l *list) move(index int, extend bool) ui.EventResult {
	if len(l.owner.rows) == 0 {
		return ui.EventResult{Handled: true}
	}
	l.cursor = min(max(0, index), len(l.owner.rows)-1)
	if !extend {
		l.anchor = l.cursor
	}
	l.scroll.EnsureVisible(l.cursor)
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
}

func (l *list) toggle(index int, open bool) ui.EventResult {
	if index < 0 || index >= len(l.owner.rows) {
		return ui.EventResult{Handled: true}
	}
	r := l.owner.rows[index]
	if r.problem >= 0 {
		key := l.rowKey(index)
		if !r.expandable || l.owner.expanded[key] == open {
			return ui.EventResult{Handled: true}
		}
		l.owner.expanded[key] = open
		l.owner.rebuild()
		l.selectKey(key)
		l.scroll.EnsureVisible(l.cursor)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	}
	path := l.owner.groups[r.group].path
	if l.owner.collapsed[path] == !open {
		return ui.EventResult{Handled: true}
	}
	l.owner.collapsed[path] = !open
	l.owner.rebuild()
	l.selectKey(path)
	l.scroll.EnsureVisible(l.cursor)
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
}

// activate opens a problem row and folds or unfolds a file row.
func (l *list) activate(index int) ui.EventResult {
	if index < 0 || index >= len(l.owner.rows) {
		return ui.EventResult{Handled: true}
	}
	r := l.owner.rows[index]
	if r.problem < 0 {
		return l.toggle(index, l.owner.collapsed[l.owner.groups[r.group].path])
	}
	return ui.EventResult{Handled: true, Cmd: l.owner.OpenSelected()}
}

func (l *list) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	y := ctx.LocalY
	switch evt.Kind {
	case ui.EventKey:
		return l.handleKey(ctx, evt)
	case ui.EventMouseMotion:
		index := l.scroll.Offset() + y
		if l.pressing {
			// A drag selects a row range and scrolls at the edges.
			if y < 0 {
				l.scroll.ScrollBy(-1)
			} else if y >= l.scroll.Viewport() {
				l.scroll.ScrollBy(1)
			}
			index = min(max(0, l.scroll.Offset()+y), len(l.owner.rows)-1)
			if index != l.press {
				l.dragged = true
			}
			l.cursor = max(0, index)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
		if index < 0 || index >= len(l.owner.rows) || y < 0 || y >= l.scroll.Viewport() {
			index = -1
		}
		if index != l.hover {
			l.hover = index
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
		return ui.EventResult{Handled: true}
	case ui.EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft {
			return ui.EventResult{}
		}
		if y < 0 && !l.pressing {
			return ui.EventResult{Handled: true}
		}
		index := l.scroll.Offset() + y
		if index < 0 || index >= len(l.owner.rows) {
			return ui.EventResult{Handled: true}
		}
		if evt.MouseClick.Mod.Contains(tea.ModShift) {
			l.cursor = index
		} else {
			l.cursor, l.anchor = index, index
		}
		l.press, l.pressing, l.dragged = index, true, false
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus}
	case ui.EventMouseRelease:
		if !l.pressing {
			return ui.EventResult{}
		}
		l.pressing = false
		if l.dragged || l.anchor != l.cursor || l.cursor != l.press || l.cursor < 0 || l.cursor >= len(l.owner.rows) ||
			y < 0 || y >= l.scroll.Viewport() || l.scroll.Offset()+y != l.press {
			l.lastClickKey, l.lastClickAt = "", time.Time{}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
		if l.owner.rows[l.cursor].problem < 0 || l.owner.phone {
			l.lastClickKey, l.lastClickAt = "", time.Time{}
			return l.activate(l.cursor)
		}
		if ctx.LocalX < 2 && l.owner.rows[l.cursor].expandable {
			l.lastClickKey, l.lastClickAt = "", time.Time{}
			return l.toggle(l.cursor, !l.owner.expanded[l.rowKey(l.cursor)])
		}
		key, now := l.rowKey(l.cursor), time.Now()
		if key != "" && key == l.lastClickKey && now.Sub(l.lastClickAt) <= 500*time.Millisecond {
			l.lastClickKey, l.lastClickAt = "", time.Time{}
			return l.activate(l.cursor)
		}
		l.lastClickKey, l.lastClickAt = key, now
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	case ui.EventMouseWheel:
		delta := evt.WheelDelta()
		if delta == 0 {
			return ui.EventResult{}
		}
		l.scroll.ScrollBy(delta)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	return ui.EventResult{}
}

// CancelPointerCapture ends a drag that lost the pointer; the range stays.
func (l *list) CancelPointerCapture() { l.pressing = false }

func (l *list) handleKey(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	key := evt.Key
	shift := key.Mod.Contains(tea.ModShift)
	if key.Mod.Contains(tea.ModCtrl) {
		switch key.Code {
		case 'c':
			text := l.owner.SelectionText()
			if text == "" {
				return ui.EventResult{Handled: true}
			}
			return ui.EventResult{Handled: true, Cmd: ctx.CopyText(text)}
		case 'a':
			if len(l.owner.rows) > 0 {
				l.anchor, l.cursor = 0, len(l.owner.rows)-1
			}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
		return ui.EventResult{}
	}
	switch key.Code {
	case tea.KeyUp:
		index := l.cursor - 1
		for index >= 0 && l.sameProblem(index, l.cursor) {
			index--
		}
		for index > 0 && l.owner.rows[index].line > 0 {
			index--
		}
		return l.move(index, shift)
	case tea.KeyDown:
		index := l.cursor + 1
		for index < len(l.owner.rows) && l.sameProblem(index, l.cursor) {
			index++
		}
		return l.move(index, shift)
	case tea.KeyPgUp:
		return l.move(l.cursor-max(1, l.scroll.Viewport()-1), shift)
	case tea.KeyPgDown:
		return l.move(l.cursor+max(1, l.scroll.Viewport()-1), shift)
	case tea.KeyHome:
		return l.move(0, shift)
	case tea.KeyEnd:
		return l.move(len(l.owner.rows)-1, shift)
	case tea.KeyEnter:
		return l.activate(l.cursor)
	case tea.KeySpace:
		if r := l.cursor; r >= 0 && r < len(l.owner.rows) && l.owner.rows[r].problem >= 0 {
			return l.toggle(r, !l.owner.expanded[l.rowKey(r)])
		}
		return l.activate(l.cursor)
	case tea.KeyRight:
		return l.toggle(l.cursor, true)
	case tea.KeyLeft:
		if l.cursor >= 0 && l.cursor < len(l.owner.rows) {
			if r := l.owner.rows[l.cursor]; r.problem >= 0 {
				if l.owner.expanded[l.rowKey(l.cursor)] {
					return l.toggle(l.cursor, false)
				}
				// Left from a problem goes to its file row.
				l.selectKey(l.owner.groups[r.group].path)
				l.scroll.EnsureVisible(l.cursor)
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
			}
		}
		return l.toggle(l.cursor, false)
	case tea.KeyTab:
		return l.owner.stepFocus(ListID, evt.Key.Mod.Contains(tea.ModShift))
	case tea.KeyEsc:
		if l.anchor != l.cursor {
			l.anchor = l.cursor
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
	}
	return ui.EventResult{}
}

// columns are the right-aligned widths shared by every visible row, so the
// tags and positions line up.
type columns struct{ tag, position int }

func problemTag(p Problem) string {
	if p.Note != "" {
		return p.Note
	}
	if p.Setup {
		return "Setup"
	}
	return p.Source
}

// waiting reports whether the problem's result waits for its server: it is
// being checked again or was never confirmed. Its row is grey and it does
// not count.
func waiting(p Problem) bool {
	return p.Freshness.Superseded() || p.Freshness == insight.FreshUnverified
}

// counted reports whether the header and the file row count the problem.
func (p Problem) counted() bool {
	return !p.Freshness.Superseded() && p.Freshness != insight.FreshUnverified && !p.Setup
}

// digits is the printed width of a line or column number.
func digits(n int) int {
	w := 1
	if n < 0 {
		w, n = 2, -n
	}
	for ; n >= 10; n /= 10 {
		w++
	}
	return w
}

func position(p Problem) string { return fmt.Sprintf("%d:%d", p.Line, p.Col) }

func (l *list) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	r := l.Bounds()
	t := l.owner.tokens
	if r.Empty() || t == nil {
		return
	}
	x0, y0 := ox+r.X, oy+r.Y
	bg := t.Color(ui.ColorBg)
	if len(l.owner.rows) == 0 {
		l.owner.emptyState().Paint(buf, ox, oy, r, t, bg, l.owner.phone)
		return
	}
	cols := l.owner.columns
	end := min(len(l.owner.rows), l.scroll.Offset()+r.H)
	for index := l.scroll.Offset(); index < end; index++ {
		y := y0 + index - l.scroll.Offset()
		rowBg := bg
		switch {
		case l.inSelection(index) && (ctx.Focused || l.sameProblem(index, l.cursor)):
			rowBg = t.Color(ui.ColorSelection)
		case l.sameProblem(index, l.hover):
			rowBg = t.Color(ui.ColorHover)
		}
		if l.owner.phone {
			rowBg = bg
		}
		ui.FillRect(buf, 0, 0, ui.Rect{X: x0, Y: y, W: r.W, H: 1}, cell.BlankCell(rowBg))
		if l.owner.phone {
			l.paintPhoneRow(buf, x0, y, r.W, l.owner.rows[index], rowBg)
			continue
		}
		attr := cell.Attrs(0)
		if index == l.cursor && ctx.Focused {
			attr = cell.AttrBold
		}
		row := l.owner.rows[index]
		g := l.owner.groups[row.group]
		if row.problem < 0 {
			l.paintFile(buf, x0, y, metadataWidth(r.W), g, rowBg, attr)
			continue
		}
		l.paintProblem(buf, x0, y, metadataWidth(r.W), g.problems[row.problem], row, cols, rowBg, attr)
	}
}

// File rows: chevron, name, folder; counts at the right edge.
func (l *list) paintFile(buf *surface.CellBuffer, x, y, width int, g group, bg cell.Color, attr cell.Attrs) {
	t := l.owner.tokens
	glyphs := t.Glyphs()
	chevron := ui.FirstRune(glyphs.TreeExpanded, '▾')
	if l.owner.collapsed[g.path] {
		chevron = ui.FirstRune(glyphs.TreeCollapsed, '▸')
	}
	buf.Set(x, y, cell.NewCell(chevron, t.Color(ui.ColorMuted), bg, 0))
	var counts []countPart
	countsW := 0
	status := g.wait
	if status == "" && g.unverified {
		status = "Not confirmed"
	}
	if status != "" {
		label := rendering.TruncateVisual(status, width/2, "…")
		counts = append(counts, countPart{label, ui.ColorMuted})
		countsW += rendering.VisibleWidth(label) + 2
	}
	for severity, count := range g.counts {
		if count > 0 {
			text := ui.DiagnosticCount(severity+1, count, t.NerdFont())
			counts = append(counts, countPart{text, severityRole(Severity(severity))})
			countsW += rendering.VisibleWidth(text) + 2
		}
	}
	nameX := x + 2
	room := max(0, width-2-countsW)
	// A file whose problems wait for their server is grey, so old errors do
	// not look like current ones.
	iconInk, nameInk, nameAttr := cell.NoColor, t.Color(ui.ColorFg), attr|cell.AttrBold
	if g.wait != "" {
		iconInk, nameInk, nameAttr = t.Color(ui.ColorMuted), t.Color(ui.ColorMuted), attr
	}
	if bg == t.Color(ui.ColorSelection) {
		iconInk = cell.ContrastColor(bg)
	}
	prefix := t.PaintFileIcon(buf, nameX, y, room, g.name, iconInk, bg)
	nameX, room = nameX+prefix, room-prefix
	name := rendering.TruncateVisual(g.name, room, "…")
	buf.WriteString(nameX, y, name, nameInk, bg, nameAttr)
	if folder := g.folder; folder != "" {
		folderX := nameX + rendering.VisibleWidth(name) + 2
		if folderRoom := x + width - countsW - folderX; folderRoom > 3 {
			buf.WriteString(folderX, y, rendering.TruncateVisual(folder, folderRoom, "…"), t.Color(ui.ColorMuted), bg, 0)
		}
	}
	cx := x + width - countsW + 2
	for _, part := range counts {
		if cx >= x {
			buf.WriteString(cx, y, part.text, t.Color(part.role), bg, 0)
		}
		cx += rendering.VisibleWidth(part.text) + 2
	}
}

// Problem rows: severity glyph and message under the file name; the tag and
// position columns are right-aligned and shared by every visible row.
func (l *list) paintProblem(buf *surface.CellBuffer, x, y, width int, p Problem, row row, cols columns, bg cell.Color, attr cell.Attrs) {
	t := l.owner.tokens
	glyphX := x + 2
	if row.line == 0 {
		if row.expandable {
			chevron := t.Glyphs().TreeCollapsed
			if l.owner.expanded[problemKey(p)] {
				chevron = t.Glyphs().TreeExpanded
			}
			buf.WriteString(x, y, chevron, t.Color(ui.ColorAccent2), bg, 0)
		}
		glyphRole := severityRole(p.Severity)
		if waiting(p) {
			glyphRole = ui.ColorMuted
		}
		buf.WriteString(glyphX, y, ui.DiagnosticGlyph(int(p.Severity)+1, t.NerdFont()), t.Color(glyphRole), bg, 0)
	}
	posX := x + width - cols.position
	pos := position(p)
	if row.line == 0 {
		buf.WriteString(posX+cols.position-rendering.VisibleWidth(pos), y, pos, t.Color(ui.ColorMuted), bg, 0)
	}
	tagX := posX
	if cols.tag > 0 {
		tagX = posX - 2 - cols.tag
		tag := rendering.TruncateVisual(problemTag(p), cols.tag, "…")
		role := ui.ColorMuted
		if p.Setup && !waiting(p) {
			role = ui.ColorWarning
		}
		if row.line == 0 {
			buf.WriteString(tagX, y, tag, t.Color(role), bg, 0)
		}
	}
	messageX := glyphX + 2
	room := max(0, tagX-2-messageX)
	ink := ui.ColorFg
	if p.Note != "" {
		ink = ui.ColorMuted
	}
	buf.WriteString(messageX, y, rendering.TruncateVisual(row.text, room, "…"), t.Color(ink), bg, attr)
}

func (l *list) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleList, Label: "Problems"}
}
