package gitpanel

import (
	"crude/text/textsearch"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// RepositoryRow describes a worktree. Root is its exact identity; the other
// fields are display text.
type RepositoryRow struct {
	Root, Name, Path, Branch string
}

const (
	// RepositoryListID identifies the list on the Repositories tab.
	RepositoryListID = "gitpanel/repositories"
	// RepositoryFilterID identifies the repository filter.
	RepositoryFilterID = "gitpanel/repository-filter"
	// OpenRepositoryPathID is the Open path… button on the Repositories tab.
	OpenRepositoryPathID = "gitpanel/open-repository-path"
	// RepositoryActionsID is the Repository actions button on the Repositories tab.
	RepositoryActionsID = "gitpanel/repository-actions"

	actionRepositoryActivate = "gitpanel.repository-activate"

	// Column caps keep one long name or branch from pushing the path off
	// every row; the cell truncates with an ellipsis.
	repositoryNameMax     = 32
	repositoryBranchMax   = 28
	repositoryStatusW     = 18
	repositoryLocationMax = 32
	repositoryCommitMin   = 12
	repositoryColumnGap   = 2
	repositoryFilterMax   = 40
	repositoryFilterMin   = 16
)

// SetRepositories updates the repository inventory without switching the panel
// to another worktree. State is optional loading or error copy.
func (panel *Panel) SetRepositories(rows []RepositoryRow, state string) {
	tab := panel.repos
	state = repositoryLabel(state)
	if state == tab.state && slices.Equal(tab.rows, rows) {
		return
	}
	countChanged := len(tab.rows) != len(rows)
	tab.state = state
	tab.rows = slices.Clone(rows)
	tab.measure()
	tab.setItems(true)
	panel.preferAllRepositories()
	if countChanged {
		panel.sync()
	}
}

// RepositoryRows resolves marked worktrees by their exact roots.
func (panel *Panel) RepositoryRows() *ui.List { return panel.repos.list }

// SelectedRepository is the exact root of the highlighted Repositories row.
func (panel *Panel) SelectedRepository() (string, bool) {
	item, ok := panel.repos.list.Selected()
	if !ok || item.Disabled || item.ID == "" {
		return "", false
	}
	return item.ID, true
}

// RepositoryAt returns the exact worktree at a list-local viewport row.
func (panel *Panel) RepositoryAt(row int) string {
	item, ok := panel.repos.list.ItemAtRow(row)
	if !ok || item.Disabled {
		return ""
	}
	return item.ID
}

// repositoryTab is the Repositories tab: a filter and two actions on one
// toolbar row, then one row per worktree with name, branch and location
// columns. It uses the whole panel width, like Branches.
type repositoryTab struct {
	ui.Base
	owner     *Panel
	filter    *repositoryFilter
	list      *ui.List
	bar       *ui.ScrollbarControl
	open      *ui.Button
	actions   *ui.Button
	rows      []RepositoryRow
	states    map[string]RepositoryState
	state     string
	shown     int
	nameW     int
	branchW   int
	locationW int
	summary   ui.Rect
	header    ui.Rect
	// current is the open repository's row state, derived once per status
	// snapshot rather than on every paint.
	current RepositoryState
}

// RepositoryState is what a row says about its worktree: uncommitted
// changes, distance from the upstream branch, a stopped operation and the
// last commit. Known is false until the shell has read it.
type RepositoryState struct {
	Known, Failed bool
	Changes       int
	Ahead, Behind int
	Operation     string
	LastSubject   string
	LastCommit    time.Time
}

// RepositoryStateOf is a row's view of a status snapshot.
func RepositoryStateOf(snapshot gitrepo.Snapshot) RepositoryState {
	paths := make(map[string]bool, len(snapshot.Changes))
	for _, change := range snapshot.Changes {
		paths[change.Path] = true
	}
	state := RepositoryState{Known: true, Changes: len(paths), Ahead: snapshot.Ahead, Behind: snapshot.Behind, Operation: snapshot.Operation}
	if len(snapshot.RecentCommits) > 0 {
		state.LastSubject, state.LastCommit = snapshot.RecentCommits[0].Subject, snapshot.RecentCommits[0].When
	}
	return state
}

// rowState is the details of one row; the open repository's row follows the
// panel's own status, never an older read.
func (tab *repositoryTab) rowState(root string) RepositoryState {
	if root != "" && root == tab.owner.snapshot.RepositoryRoot {
		return tab.current
	}
	return tab.states[root]
}

// SetRepositoryStates replaces the per-row details, keyed by exact root.
func (panel *Panel) SetRepositoryStates(states map[string]RepositoryState) {
	panel.repos.states = states
}

// VisibleRepositories are the roots on screen in the Repositories list: the
// only rows whose details the shell needs to read.
func (panel *Panel) VisibleRepositories() []string {
	list := panel.repos.list
	if panel.mode != ModeRepositories || list.Bounds().Empty() {
		return nil
	}
	items := list.Items()
	start := min(len(items), max(0, list.Scroll().Offset()))
	end := min(len(items), start+list.Scroll().Viewport())
	roots := make([]string, 0, end-start)
	for _, item := range items[start:end] {
		if !item.Disabled && item.ID != "" {
			roots = append(roots, item.ID)
		}
	}
	return roots
}

func newRepositoryTab(owner *Panel) *repositoryTab {
	tab := &repositoryTab{Base: ui.NewBase("gitpanel/repository-tab"), owner: owner}
	tab.list = ui.NewList(RepositoryListID, owner.tokens)
	tab.list.SetActivateAction(actionRepositoryActivate)
	tab.list.SetRowActions(ActionRepositoryActions)
	tab.list.SetMarkStyle(ui.RowChecksOnSelection)
	tab.list.SetActivateOnClick(true)
	tab.list.SetDefaultRowBackground(ui.ColorBg)
	tab.list.SetRowPainter(tab.paintRow)
	tab.bar = ui.NewScrollbarControl(ui.NewID(RepositoryListID, "scrollbar"), tab.list.Scroll(), owner.tokens)
	tab.filter = &repositoryFilter{FilterField: ui.NewFilterField(RepositoryFilterID, owner.tokens), list: tab.list}
	tab.filter.SetPlaceholder("Search repositories")
	tab.filter.SetPrompt(ui.SearchGlyphEnd(owner.tokens))
	tab.filter.SetPromptPlacement(ui.PromptEnd)
	tab.filter.SetSubmitAction(actionRepositoryActivate)
	tab.filter.OnChanged(func(string) { tab.setItems(false) })
	tab.open = ui.NewButton(OpenRepositoryPathID, "Open path…", ActionOpenRepositoryPath)
	tab.actions = ui.NewButton(RepositoryActionsID, "Repository actions", ActionRepositoryActions)
	for _, button := range []*ui.Button{tab.open, tab.actions} {
		button.SetVariant(ui.VariantSecondary)
	}
	tab.setItems(true)
	return tab
}

func (tab *repositoryTab) setTokens(tokens *ui.TokenSet) {
	tab.list.SetTokens(tokens)
	tab.filter.SetTokens(tokens)
	tab.filter.SetPrompt(ui.SearchGlyphEnd(tokens))
	tab.bar.SetTokens(tokens)
}

func repositoryLabel(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '\uFFFD'
		}
		return r
	}, s)
}

// location is the path column: empty when the path only repeats the name.
func (row RepositoryRow) location() string {
	switch path := repositoryLabel(row.Path); path {
	case ".":
		return "Workspace folder"
	case "", repositoryLabel(row.Name):
		return ""
	default:
		return path
	}
}

func (row RepositoryRow) name() string {
	if name := repositoryLabel(row.Name); name != "" {
		return name
	}
	if path := repositoryLabel(row.Path); path != "" {
		return path
	}
	return repositoryLabel(row.Root)
}

// label names the repository in the status row.
func (tab *repositoryTab) label(root string) string {
	if root == "" || len(tab.rows) < 2 {
		return ""
	}
	for _, row := range tab.rows {
		if row.Root == root {
			if path := repositoryLabel(row.Path); path != "" && path != "." {
				return path
			}
			return row.name()
		}
	}
	return ""
}

// setItems filters rows. A refresh keeps the cursor on the same root and the
// viewport where the reader left it; a new query starts at the first match.
func (tab *repositoryTab) setItems(stable bool) {
	query := strings.TrimSpace(tab.filter.Value())
	match := textsearch.CompileFilter(query)
	current := tab.owner.snapshot.RepositoryRoot
	items := make([]ui.ListItem, 0, len(tab.rows))
	for _, row := range tab.rows {
		if row.Root == "" || !match.Match(row.Path, row.Name, row.Branch) {
			continue
		}
		items = append(items, ui.ListItem{ID: row.Root, Label: row.name(), Detail: repositoryLabel(row.Branch), Payload: row})
	}
	if query != "" {
		penalty := func(i int) int {
			row := items[i].Payload.(RepositoryRow)
			return match.CasePenalty(row.Path, row.Name, row.Branch)
		}
		textsearch.SortTree(items, func(i int) int {
			return textsearch.FolderDepth(items[i].Payload.(RepositoryRow).Path)
		}, func(i, j int) bool { return penalty(i) < penalty(j) })
	}
	tab.shown = len(items)
	if len(items) == 0 {
		items = append(items, ui.ListItem{ID: "", Label: tab.emptyText(query), Disabled: true})
	}
	if stable {
		currentIndex := slices.IndexFunc(items, func(item ui.ListItem) bool { return current != "" && item.ID == current })
		previous, had := tab.list.Selected()
		tab.list.SetItemsStable(items)
		switch {
		case had && previous.ID != "" && !slices.ContainsFunc(items, func(item ui.ListItem) bool { return item.ID == previous.ID }):
			// The row under the cursor is gone: never retarget Enter to
			// another repository.
			tab.list.Selection().ClearSelection()
		case (!had || previous.ID == "") && currentIndex >= 0:
			tab.list.SelectIndex(currentIndex)
		}
		return
	}
	// A new query starts at its first match. Clearing the query returns
	// to the row the user had reached, not to the top of the list.
	previous, had := tab.list.Selected()
	tab.list.SetItems(items)
	if query == "" && had && previous.ID != "" {
		for index, item := range items {
			if item.ID == previous.ID {
				tab.list.SelectIndex(index)
				break
			}
		}
	}
}

// measure sizes the columns from every row, not the matches, so they stay
// put while the user types a filter. It runs when the rows change, not per
// keystroke.
func (tab *repositoryTab) measure() {
	tab.nameW, tab.branchW, tab.locationW = 0, 0, 0
	for _, row := range tab.rows {
		tab.nameW = max(tab.nameW, rendering.VisibleWidth(row.name()))
		tab.branchW = max(tab.branchW, rendering.VisibleWidth(repositoryLabel(row.Branch)))
		tab.locationW = max(tab.locationW, rendering.VisibleWidth(row.location()))
	}
	tab.nameW, tab.branchW = min(tab.nameW, repositoryNameMax), min(tab.branchW, repositoryBranchMax)
	tab.locationW = min(tab.locationW, repositoryLocationMax)
}

func (tab *repositoryTab) emptyText(query string) string {
	switch {
	case tab.state != "" && len(tab.rows) == 0:
		return tab.state
	case len(tab.rows) == 0:
		return "No Git repositories found in this workspace. Use Open path to choose one."
	default:
		return fmt.Sprintf("No repository matches %q.", query)
	}
}

// summaryText counts the list, or states a refresh in progress or failed.
func (tab *repositoryTab) summaryText() (string, ui.SemanticColor) {
	switch {
	case tab.state != "" && len(tab.rows) > 0:
		return tab.state, ui.ColorWarning
	case len(tab.rows) == 0:
		return "", ui.ColorMuted
	case strings.TrimSpace(tab.filter.Value()) != "":
		return fmt.Sprintf("%d of %d", tab.shown, len(tab.rows)), ui.ColorMuted
	case len(tab.rows) == 1:
		return "1 repository", ui.ColorMuted
	}
	return fmt.Sprintf("%d repositories", len(tab.rows)), ui.ColorMuted
}

func (tab *repositoryTab) revealRoot(root string) {
	for index, item := range tab.list.Items() {
		if root != "" && root == item.ID {
			tab.list.SelectIndex(index)
			return
		}
	}
}

func (tab *repositoryTab) hasRows() bool { return tab.shown > 0 }

func (tab *repositoryTab) Children() []ui.Component {
	children := make([]ui.Component, 0, 5)
	for _, child := range []ui.Component{tab.filter, tab.open, tab.actions, tab.list, tab.bar} {
		if child == tab.filter && tab.owner.sideWidth > 0 {
			continue // Panel puts the filter beside the branch.
		}
		if !child.Bounds().Empty() {
			children = append(children, child)
		}
	}
	return children
}

func (tab *repositoryTab) appendFocusOrder(order []ui.ComponentID) []ui.ComponentID {
	for _, child := range []ui.Component{tab.filter, tab.list, tab.open, tab.actions} {
		if !child.Bounds().Empty() {
			order = append(order, child.ID())
		}
	}
	return order
}

func (tab *repositoryTab) Measure(_ ui.LayoutContext, constraints ui.Constraints) ui.Size {
	return constraints.ClampSize(ui.Size{W: constraints.MaxW, H: constraints.MaxH})
}

// Layout puts the filter and the two actions on the toolbar row, left to
// right like the History buttons, and the count at its right end when it
// fits. A narrow panel drops Repository actions first (Alt+A still opens
// it), then Open path.
func (tab *repositoryTab) Layout(ctx ui.LayoutContext, bounds ui.Rect) {
	tab.SetBounds(bounds)
	tab.list.SetInlineTouchDetail(tab.owner.sideWidth > 0)
	for _, child := range []ui.Component{tab.filter, tab.open, tab.actions} {
		child.Layout(ctx, ui.Rect{})
	}
	tab.summary, tab.header = ui.Rect{}, ui.Rect{}
	if ctx.Phone() {
		tab.layoutPhone(ctx, bounds)
		return
	}
	top, row := 0, 0
	if bounds.H >= 12 {
		row = 1 // the search stands clear of the branch above it
	}
	if bounds.H >= 2 && bounds.W >= repositoryFilterMin {
		avail := bounds.W - 1 // match the list’s active gutter
		buttons := []*ui.Button{tab.open, tab.actions}
		widths := []int{tab.open.Measure(ctx, ui.Loose(avail, 1)).W, tab.actions.Measure(ctx, ui.Loose(avail, 1)).W}
		used := func(n int) int {
			total := 0
			for i := range n {
				total += 1 + widths[i]
			}
			return total
		}
		count := len(buttons)
		for count > 0 && repositoryFilterMin+used(count) > avail {
			count--
		}
		filterW := min(repositoryFilterMax, avail-used(count))
		if text, _ := tab.summaryText(); text != "" {
			// Prefer the count over a wider filter, never over a usable one.
			if want := avail - used(count) - rendering.VisibleWidth(text) - repositoryColumnGap; want >= repositoryFilterMin {
				filterW = min(filterW, want)
			}
		}
		// Child rectangles are local to the tab.
		tab.filter.Layout(ctx, ui.Rect{X: 1, Y: row, W: filterW, H: 1})
		x := 1 + filterW
		for i := range count {
			x++
			buttons[i].Layout(ctx, ui.Rect{X: x, Y: row, W: widths[i], H: 1})
			x += widths[i]
		}
		if rest := bounds.W - x - repositoryColumnGap; rest > 0 {
			tab.summary = ui.Rect{X: x + repositoryColumnGap, Y: row, W: rest, H: 1}
		}
		top = row + 1
	}
	if top > 0 && bounds.H-top >= 8 {
		top++ // the search stands clear of the table, as in History
	}
	// Column titles sit above the rows they name when the list keeps at
	// least two rows.
	if top > 0 && bounds.H-top >= 3 {
		tab.header = ui.Rect{Y: top, H: 1}
		top++
	}
	list := tab.bar.LayoutRight(ctx, ui.Rect{Y: top, W: bounds.W, H: max(0, bounds.H-top)}, 0)
	tab.list.Layout(ctx, list)
	if tab.header.H > 0 {
		tab.header.W = list.W
	}
}

// layoutPhone places the tab for a finger: the search bar, then the
// repositories as touch rows without column titles. The two actions are in
// the app bar's menu (Panel.PhoneMenu).
func (tab *repositoryTab) layoutPhone(ctx ui.LayoutContext, bounds ui.Rect) {
	y := 0
	if tab.owner.sideWidth == 0 {
		tab.filter.Layout(ctx, ui.Rect{Y: 1, W: bounds.W, H: ui.PhoneTargetRows})
		y = 1 + ui.PhoneTargetRows + ui.PhoneSearchGap(bounds.H)
	}
	list := ui.Rect{Y: y, W: bounds.W, H: max(0, bounds.H-y)}
	tab.list.Layout(ctx, list)
	tab.bar.Layout(ctx, ui.Rect{X: list.W - 1, Y: y, W: 1, H: list.H})
}

func (tab *repositoryTab) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	tokens := tab.owner.tokens
	bounds := tab.Bounds()
	bg, muted := tokens.Color(ui.ColorBg), tokens.Color(ui.ColorMuted)
	if row := tab.header; !row.Empty() && tab.shown > 0 {
		g := tab.list.RowGutters(row.W)
		row.X += g.Left
		cols := tab.columns(row.W - g.Left - g.Right)
		y := oy + bounds.Y + row.Y
		for _, title := range []struct {
			span repositorySpan
			text string
		}{{cols.name, "Repository"}, {cols.branch, "Branch"}, {cols.status, "Status"}, {cols.commit, "Last commit"}, {cols.location, "Location"}} {
			if title.span.w > 0 {
				buf.WriteString(ox+bounds.X+row.X+title.span.x, y, rendering.TruncateVisual(title.text, title.span.w, "…"), muted, bg, 0)
			}
		}
	}
	row := tab.summary
	if row.Empty() {
		return
	}
	text, role := tab.summaryText()
	if text == "" || rendering.VisibleWidth(text) > row.W {
		return
	}
	x := ox + bounds.X + row.X + row.W - rendering.VisibleWidth(text)
	buf.WriteString(x, oy+bounds.Y+row.Y, text, tokens.Color(role), bg, 0)
}

type repositorySpan struct{ x, w int }

// repositoryColumns places every column once for the header and the rows,
// so titles and values always start in the same column. Widths come from all
// rows, not the visible ones, so nothing moves while scrolling or filtering.
type repositoryColumns struct {
	name, branch, status, commit, location repositorySpan
}

func (tab *repositoryTab) columns(width int) repositoryColumns {
	const gap = repositoryColumnGap
	var cols repositoryColumns
	x, end := 1, width-1
	if end-x <= 0 {
		return cols
	}
	nameW := max(tab.nameW, rendering.VisibleWidth("Repository"))
	branchW := max(tab.branchW, rendering.VisibleWidth("Branch"))
	switch avail := end - x; {
	case nameW+gap+branchW <= avail:
	case avail >= 8+gap+4:
		// A narrow row shares the space; the name keeps eight columns.
		nameW = min(nameW, max(8, avail-gap-branchW))
		branchW = avail - nameW - gap
	default:
		nameW, branchW = avail, 0
	}
	cols.name = repositorySpan{x, nameW}
	x += nameW + gap
	if branchW > 0 {
		cols.branch = repositorySpan{x, branchW}
		x += branchW + gap
	}
	if x+repositoryStatusW <= end {
		cols.status = repositorySpan{x, repositoryStatusW}
		x += repositoryStatusW + gap
	}
	if tab.locationW > 0 && end-x >= tab.locationW+gap+repositoryCommitMin {
		cols.location = repositorySpan{end - tab.locationW, tab.locationW}
		end -= tab.locationW + gap
	}
	if end-x >= repositoryCommitMin {
		cols.commit = repositorySpan{x, end - x}
	}
	return cols
}

// paintRow draws the name, branch and location columns. Names start in the
// column of the filter and the status row, and text ends in the column of the
// count above; the open repository's name is in the accent ink, like the
// active tab.
func (tab *repositoryTab) paintRow(buf *surface.CellBuffer, x, y, width int, item ui.ListItem, state ui.ControlState, _ ui.PaintContext, tokens *ui.TokenSet) {
	bg, fg, muted := paintRowFrame(buf, x, y, width, tokens, state)
	row, ok := item.Payload.(RepositoryRow)
	if !ok {
		buf.WriteString(x+1, y, rendering.TruncateVisual(item.Label, max(0, width-2), "…"), fg, bg, 0)
		return
	}
	nameInk, attr := fg, cell.Attrs(0)
	if row.Root == tab.owner.snapshot.RepositoryRoot {
		nameInk, attr = tokens.ResourceLabel(fg, state == ui.StateFocused)
	}
	cols := tab.columns(width)
	cell := func(span repositorySpan, text string, color cell.Color, attr cell.Attrs) {
		if span.w > 0 && text != "" {
			buf.WriteString(x+span.x, y, rendering.TruncateVisual(text, span.w, "…"), color, bg, attr)
		}
	}
	cell(cols.name, row.name(), nameInk, attr)
	cell(cols.branch, repositoryLabel(row.Branch), fg, 0)
	if cols.status.w > 0 {
		tab.paintStatus(buf, x+cols.status.x, y, cols.status.w, tab.rowState(row.Root), state, fg, muted, bg, tokens)
	}
	if last := tab.rowState(row.Root); last.Known && !last.LastCommit.IsZero() {
		age := ui.RelativeAge(last.LastCommit, time.Now())
		if span := cols.commit; span.w > rendering.VisibleWidth(age)+repositoryColumnGap {
			subjectW := span.w - rendering.VisibleWidth(age) - repositoryColumnGap
			cell(repositorySpan{span.x, subjectW}, repositoryLabel(last.LastSubject), muted, 0)
			cell(repositorySpan{span.x + span.w - rendering.VisibleWidth(age), rendering.VisibleWidth(age)}, age, muted, 0)
		}
	}
	cell(cols.location, row.location(), muted, 0)
}

// paintStatus states what is happening in a worktree in one cell: a stopped
// operation, uncommitted changes or "clean", then commits to push and pull.
// The open repository's details come from its own status.
func (tab *repositoryTab) paintStatus(buf *surface.CellBuffer, x, y, width int, st RepositoryState, state ui.ControlState, fg, muted, bg cell.Color, tokens *ui.TokenSet) {
	ink := func(role ui.SemanticColor) cell.Color {
		if state == ui.StateFocused {
			return fg
		}
		return tokens.Color(role)
	}
	type part struct {
		text  string
		color cell.Color
	}
	var parts []part
	switch {
	case !st.Known:
		parts = append(parts, part{"…", muted})
	case st.Failed:
		parts = append(parts, part{"Not readable", muted})
	default:
		if st.Operation != "" {
			parts = append(parts, part{operationVerb(st.Operation, false), ink(ui.ColorWarning)})
		}
		switch {
		case st.Changes == 1:
			parts = append(parts, part{"1 change", ink(ui.ColorWarning)})
		case st.Changes > 1:
			parts = append(parts, part{fmt.Sprintf("%d changes", st.Changes), ink(ui.ColorWarning)})
		case st.Operation == "":
			parts = append(parts, part{"clean", muted})
		}
		if st.Ahead > 0 {
			parts = append(parts, part{fmt.Sprintf("↑%d", st.Ahead), ink(ui.ColorSuccess)})
		}
		if st.Behind > 0 {
			parts = append(parts, part{fmt.Sprintf("↓%d", st.Behind), ink(ui.ColorWarning)})
		}
	}
	col, end := x, x+width
	for i, p := range parts {
		if i > 0 {
			col++
		}
		w := rendering.VisibleWidth(p.text)
		if col+w > end {
			break
		}
		buf.WriteString(col, y, p.text, p.color, bg, 0)
		col += w
	}
}

// repositoryFilter sends list navigation to the list, so a user can type a
// query, move to the match and press Enter without leaving the field.
type repositoryFilter struct {
	*ui.FilterField
	list *ui.List
}

func (*repositoryFilter) WheelTarget() ui.ComponentID { return ScreenID }

func (filter *repositoryFilter) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() {
		switch evt.Key.Code {
		case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown:
			return filter.list.Handle(ctx, evt)
		}
	}
	return filter.FilterField.Handle(ctx, evt)
}
