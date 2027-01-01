package startup

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/filepicker"
	"crude/tui/screens/launcher"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/statuscenter"
)

const (
	goID       ui.ComponentID = "startup/go"
	openID     ui.ComponentID = "startup/open"
	quitID     ui.ComponentID = "startup/quit"
	previousID ui.ComponentID = "startup/previous"
	pathID     ui.ComponentID = "startup/path"
	pathGoID   ui.ComponentID = "startup/path-go"
	moreID     ui.ComponentID = "startup/more"
	issuesID   ui.ComponentID = "startup/issues"
)

type phase uint8

const (
	introduction phase = iota
	selection
	picking
)

type screen struct {
	ui.Base
	tokens                             *ui.TokenSet
	mode                               phase
	initial                            coreprotocol.StartupSnapshot
	goButton, open, quit, pathGo, more *ui.Button
	// last is the workspace to continue, previous the others or the matches
	// of search (workspaces.go).
	last                 *launcher.Card
	previous             *launcher.WorkspaceRows
	search               *ui.FilterField
	others               int  // workspaces besides the last one
	searching            bool // a phone gives the page to the search
	scrollbar            *ui.ScrollbarControl
	path                 *ui.TextField
	issues               *ui.TextArea
	picker               *filepicker.Screen
	frame                *ui.WindowFrame
	body                 *pickerBody
	notice, pickerNotice string
	content              ui.Rect
	// phone lays the page out on the phone grid for a finger: the wordmark
	// and the row of the page title.
	phone    bool
	banner   ui.Rect
	titleRow int
	// noticeRow and otherRow are the rows of the notice and of the title of
	// the list on a phone, or -1.
	noticeRow, otherRow int
	// lines are the words of the page on a desktop, in rows of the window.
	lines []pageLine
}

// pageLine is one line of words in the column of the page.
type pageLine struct {
	row, col int
	text     string
	role     ui.SemanticColor
	attr     cell.Attrs
}

const newWorkspaceLabel = "New workspace"

// emptyWorkspaces guides a person with no workspace yet.
const emptyWorkspaces = "Open a project folder to begin."

// Phone page geometry: the wordmark two rows below the top edge, the page
// title two rows below it, and the primary action on the bottom margin.
const (
	phoneTop      = 2
	phoneTitleRow = phoneTop + ui.BannerHeight + 2
)

type pickerBody struct {
	ui.Base
	owner *screen
}

func newScreen(th *theme.Theme, picker *filepicker.Screen, initial coreprotocol.StartupSnapshot) *screen {
	tokens := ui.NewTokenSet(th)
	s := &screen{Base: ui.NewBase("startup"), tokens: tokens, initial: initial, picker: picker, mode: selection}
	if initial.ShowIntroduction {
		s.mode = introduction
	}
	s.goButton = ui.NewButton(goID, "Let's go!", "startup.go")
	s.open = ui.NewButton(openID, newWorkspaceLabel, "startup.open")
	s.quit = ui.NewButton(quitID, "Quit", "startup.quit")
	s.pathGo = ui.NewButton(pathGoID, "Go", "startup.path")
	s.more = ui.NewButton(moreID, "More folders", "startup.more")
	s.path = ui.NewTextField(pathID, tokens)
	s.path.SetSubmitAction("startup.path")
	s.path.SetPlaceholder("Enter a folder path")
	s.issues = ui.NewTextArea(issuesID, tokens, true)
	s.issues.SetReadOnly(true)
	s.previous = launcher.NewWorkspaceRows(previousID, tokens, openWorkspaceAction)
	s.last = launcher.NewCard(continueID, tokens, openWorkspaceAction)
	s.search = ui.NewFilterField(searchID, tokens)
	s.search.SetPrompt(ui.SearchGlyphEnd(tokens))
	s.search.SetPromptPlacement(ui.PromptEnd)
	s.search.SetPlaceholder("Search workspaces")
	s.search.SetSubmitAction("startup.search")
	s.search.OnChanged(func(string) { s.listWorkspaces() })
	s.listWorkspaces()
	s.scrollbar = ui.NewScrollbarControl("startup/previous-scroll", s.previous.Scroll(), tokens)
	s.body = &pickerBody{Base: ui.NewBase("startup/picker-body"), owner: s}
	s.frame = ui.NewWindowFrame("startup/picker-frame", ui.FrameWindow, tokens)
	s.frame.SetTitle("New workspace")
	s.frame.SetClosable(true)
	s.frame.SetContent(s.body)
	s.SetTokens(tokens)
	return s
}

func (s *screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	for _, b := range []*ui.Button{s.goButton, s.open, s.quit, s.pathGo, s.more} {
		b.SetTokens(tokens)
		b.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	}
	s.pathGo.SetSurfaceBackground(tokens.Color(ui.ColorPopupBg))
	s.more.SetSurfaceBackground(tokens.Color(ui.ColorPopupBg))
	s.goButton.SetVariant(ui.VariantPrimary)
	// A new workspace leads only while there is nothing to continue.
	s.open.SetVariant(ui.VariantSecondary)
	s.open.SetLabel(ui.ActionIcon{Nerd: ui.AddIcon.Nerd}.Prefix(tokens.NerdFont() && !s.phone, newWorkspaceLabel))
	if !s.hasLast() {
		s.open.SetVariant(ui.VariantPrimary)
	}
	s.last.SetTokens(tokens)
	s.search.SetTokens(tokens)
	s.quit.SetVariant(ui.VariantSecondary)
	s.pathGo.SetVariant(ui.VariantSecondary)
	s.more.SetVariant(ui.VariantSecondary)
	s.path.SetTokens(tokens)
	s.issues.SetTokens(tokens)
	s.issues.SetBackgroundColor(tokens.Color(ui.ColorBg))
	if s.mode == picking {
		s.issues.SetBackgroundColor(tokens.Color(ui.ColorPopupBg))
	}
	s.previous.SetTokens(tokens)
	s.scrollbar.SetTokens(tokens)
	s.frame.SetTokens(tokens)
	s.picker.SetTokens(tokens)
}
func (s *screen) Children() []ui.Component {
	var children []ui.Component
	switch s.mode {
	case introduction:
		children = []ui.Component{s.goButton}
	case picking:
		return []ui.Component{s.frame}
	default:
		children = []ui.Component{s.last, s.search, s.previous, s.scrollbar, s.open, s.quit}
	}
	if s.mode != picking && s.issues.Value() != "" {
		children = append(children, s.issues)
	}
	return children
}

func (s *screen) setIssues(issues []statuscenter.OperationIssue) {
	var blocks []string
	for _, issue := range issues {
		parts := []string{issue.Title}
		if issue.Path != "" {
			parts = append(parts, "Location: "+issue.Path)
		}
		for _, part := range []string{issue.Summary, issue.Guidance, issue.Detail} {
			if part != "" {
				parts = append(parts, part)
			}
		}
		blocks = append(blocks, strings.Join(parts, "\n"))
	}
	text := strings.Join(blocks, "\n\n")
	if text != s.issues.Value() {
		s.issues.SetValue(text)
		s.issues.SetCursorFlat(0)
	}
}
func (s *screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.lines = s.lines[:0]
	if phone := ctx.Phone() && s.mode != picking; phone != s.phone {
		s.phone = phone
		s.open.SetLabel(ui.ActionIcon{Nerd: ui.AddIcon.Nerd}.Prefix(s.tokens.NerdFont() && !phone, newWorkspaceLabel))
		s.search.SetInset(0)
		if phone {
			s.search.SetInset(launcher.RowInset)
		}
	}
	if s.phone {
		s.layoutPhone(ctx, r)
		return
	}
	if s.mode == picking {
		// A phone shows the folder browser as a sheet over the whole
		// screen, as it shows every dialog.
		phone := ctx.Phone()
		s.frame.SetSheet(phone)
		if phone {
			s.frame.Layout(ctx, ui.Rect{W: r.W, H: r.H})
			return
		}
		fw, fh := min(112, max(0, r.W-2)), min(34, max(0, r.H-3))
		s.frame.Layout(ctx, ui.Rect{X: max(0, (r.W-fw)/2), Y: max(0, (r.H-fh)/2), W: fw, H: fh})
		return
	}
	for _, part := range s.Children() {
		part.Layout(ctx, ui.Rect{})
	}
	if s.previous.SetPhoneWidth(0) {
		s.listWorkspaces()
	}
	side := 2
	if r.W < 48 {
		side = 1
	}
	w := min(ui.PageWidth, max(0, r.W-2*side))
	s.content = ui.Rect{X: (r.W - w) / 2, W: w, H: r.H}
	if s.mode == introduction {
		s.layoutIntroduction(ctx, r)
	} else {
		s.layoutSelection(ctx, r)
	}
}

// The parts of a page that do not depend on what it says: the wordmark with
// the room below it, and the keys in the last row but one.
const (
	markRows = 1 + ui.BannerHeight + 2 // never against the edge of the window
	keysRows = 3                       // with a blank row above and below
)

// say adds a line of words that starts at the edge of the page.
func (s *screen) say(row int, text string, role ui.SemanticColor, attr cell.Attrs) {
	s.lines = append(s.lines, pageLine{row: row, text: text, role: role, attr: attr})
}

// center adds a line of words in the middle of the page.
func (s *screen) center(row int, text string, role ui.SemanticColor, attr cell.Attrs) {
	col := max(0, (s.content.W-rendering.VisibleWidth(text))/2)
	s.lines = append(s.lines, pageLine{row: row, col: col, text: text, role: role, attr: attr})
}

// startPage places the wordmark above need rows of content, and returns the
// first row of the content and the row after the last one it can use. A low
// window gives up the wordmark first. extra are rows that the content can use
// but does not need.
func (s *screen) startPage(r ui.Rect, need, extra int) (top, bottom int) {
	bottom = max(0, r.H-keysRows)
	mark := 0
	if bottom >= markRows+need {
		mark = markRows
	}
	if !ui.CompactWidth(r.W) {
		// As on the page of a workspace, more room stays below than above.
		top = max(0, bottom-mark-need-extra) * 2 / 5
	}
	s.content.Y, s.banner = top, ui.Rect{}
	if mark > 0 {
		s.banner = ui.Rect{X: s.content.X + max(0, (s.content.W-ui.BannerWidth)/2), Y: top + 1, W: min(ui.BannerWidth, s.content.W), H: ui.BannerHeight}
	}
	return top + mark, bottom
}

// rowOf places buttons side by side in the middle of a row.
func (s *screen) rowOf(ctx ui.LayoutContext, row int, buttons ...*ui.Button) {
	total := 2 * (len(buttons) - 1)
	for _, b := range buttons {
		total += b.Measure(ctx, ui.Loose(s.content.W, 1)).W
	}
	x := s.content.X + max(0, (s.content.W-total)/2)
	for _, b := range buttons {
		width := b.Measure(ctx, ui.Loose(s.content.W, 1)).W
		b.Layout(ctx, ui.Rect{X: x, Y: row, W: min(width, max(0, s.content.X+s.content.W-x)), H: 1})
		x += width + 2
	}
}

// issueRows is the height of the block of startup issues: its title and the
// text, up to most rows of it.
func (s *screen) issueRows(most int) int {
	if s.issues.Value() == "" {
		return 0
	}
	rows := 0
	for line := range strings.SplitSeq(s.issues.Value(), "\n") {
		rows += max(1, len(rendering.WordWrap(line, max(1, s.content.W-iconCols-2))))
		if rows >= most {
			return 1 + most
		}
	}
	return 1 + rows
}

// layoutIssues places the startup issues from row on.
func (s *screen) layoutIssues(ctx ui.LayoutContext, row, rows int) {
	if rows < 2 {
		return
	}
	s.issues.SetBackgroundColor(s.tokens.Color(ui.ColorBg))
	s.say(row, ui.WarningIcon.ForFont(s.tokens.NerdFont()), ui.ColorWarning, 0)
	s.lines = append(s.lines, pageLine{row: row, col: iconCols, text: issuesTitle, role: ui.ColorWarning})
	s.issues.Layout(ctx, ui.Rect{X: s.content.X + iconCols, Y: row + 1, W: max(0, s.content.W-iconCols), H: rows - 1})
}

// iconCols are the columns of an icon and the gap after it.
const iconCols = 3

const issuesTitle = "Startup issues · Tab to read · Arrow keys to scroll"

// introductionFeatures say what Crude is for.
var introductionFeatures = []struct {
	icon ui.ActionIcon
	text string
}{
	{ui.EditIcon, "Edit project files."},
	{ui.BranchIcon, "Compare changes with Git."},
	{ui.TerminalIcon, "Run commands in built-in terminals."},
	{ui.AgentIcon, "Use AI agents, skills, and MCP tools."},
}

// layoutIntroduction places the first page that a new person sees.
func (s *screen) layoutIntroduction(ctx ui.LayoutContext, r ui.Rect) {
	features := len(introductionFeatures)
	issues := s.issueRows(5)
	if issues > 0 {
		issues++ // a blank row above
	}
	stride := 2
	// The title, the features, the button and what comes next, with the blank
	// rows between them.
	rows := func() int { return 2 + stride*(features-1) + 1 + 2 + 1 + 2 + issues }
	if r.H-keysRows < markRows+rows() {
		stride = 1
	}
	row, bottom := s.startPage(r, rows(), 0)
	s.center(row, "Welcome to Crude", ui.ColorFg, cell.AttrBold)
	row += 2
	wide := 0
	for _, feature := range introductionFeatures {
		wide = max(wide, iconCols+rendering.VisibleWidth(feature.text))
	}
	col := max(0, (s.content.W-wide)/2)
	for _, feature := range introductionFeatures {
		icon := ui.ActionIcon{Text: "•", Nerd: feature.icon.Nerd}.ForFont(s.tokens.NerdFont())
		s.lines = append(s.lines, pageLine{row: row, col: col, text: icon, role: ui.ColorAccent},
			pageLine{row: row, col: col + iconCols, text: feature.text, role: ui.ColorFg})
		row += stride
	}
	row += 3 - stride
	s.rowOf(ctx, row, s.goButton)
	hint := "Choose a project folder next. You can edit files without an account."
	if s.content.W < rendering.VisibleWidth(hint) {
		hint = "Choose a project folder next."
	}
	s.center(row+2, hint, ui.ColorMuted, 0)
	if issues > 0 {
		s.layoutIssues(ctx, row+4, min(issues-1, bottom-row-4))
	}
	s.center(r.H-2, "Enter Start   Esc Quit", ui.ColorMuted, 0)
}

// layoutSelection places what a person can open: the card of the last
// workspace, the actions below it, and then the other workspaces.
func (s *screen) layoutSelection(ctx ui.LayoutContext, r ui.Rect) {
	c := &s.content
	issues := s.issueRows(5)
	if issues > 0 {
		issues++ // a blank row above
	}
	if !s.hasLast() {
		row, bottom := s.startPage(r, 4+issues, 0)
		s.center(row, emptyWorkspaces, ui.ColorFg, 0)
		s.center(row+1, s.problem(), s.problemRole(), 0)
		s.rowOf(ctx, row+3, s.open, s.quit)
		if issues > 0 {
			s.layoutIssues(ctx, row+5, min(issues-1, bottom-row-5))
		}
		s.center(r.H-2, "Enter Open   Esc Quit", ui.ColorMuted, 0)
		return
	}
	// The title and the card, the actions, and the title of the other ones.
	const cardBlock, actionBlock, titleBlock = 2 + launcher.CardRows, 2, 3
	need, rows := cardBlock+actionBlock+issues, 0
	if s.others > 0 {
		rows = len(s.previous.Items())
		if s.hasSearch() {
			rows = max(rows, s.others) // the page stands still during a search
		}
		need += titleBlock + min(rows, 3)
	}
	row, bottom := s.startPage(r, need, max(0, rows-3))
	s.say(row, "Continue", ui.ColorMuted, 0)
	if text := s.problem(); text != "" {
		const col = len("Continue") + 2
		s.lines = append(s.lines, pageLine{row: row, col: col, text: text, role: s.problemRole()})
	}
	s.last.Layout(ctx, ui.Rect{X: c.X, Y: row + 2, W: c.W, H: launcher.CardRows})
	row += cardBlock
	s.rowOf(ctx, row+1, s.open, s.quit)
	row += actionBlock
	if room := min(rows, bottom-issues-row-titleBlock); s.others > 0 && room > 0 {
		s.layoutOthers(ctx, row+1, room)
		row += titleBlock + room
	}
	if issues > 0 {
		s.layoutIssues(ctx, row+1, min(issues-1, bottom-row-1))
	}
	hint := "Enter Open   ↑↓ Choose   Esc Quit"
	if s.hasSearch() && s.content.W >= 52 {
		hint = "Enter Open   ↑↓ Choose   Type to search   Esc Quit"
	}
	s.center(r.H-2, hint, ui.ColorMuted, 0)
}

// layoutOthers places the title of the other workspaces, with their search at
// its end, and rows of them from row on. Their text stands on the edges of the
// card. A filled row goes past it, where the page has room for that.
func (s *screen) layoutOthers(ctx ui.LayoutContext, row, rows int) {
	c := s.content
	s.say(row, "Other workspaces", ui.ColorMuted, 0)
	if s.hasSearch() {
		w := min(28, c.W/2)
		s.search.Layout(ctx, ui.Rect{X: c.X + c.W - w, Y: row, W: w, H: 1})
	}
	list := ui.Rect{X: c.X, Y: row + 2, W: c.W, H: rows}
	if c.X >= launcher.RowInset {
		list.X, list.W = c.X-launcher.RowInset, c.W+2*launcher.RowInset
	}
	if len(s.previous.Items()) > list.H {
		if c.X <= launcher.RowInset {
			list.W-- // no column is left beside the rows
		}
		s.scrollbar.Layout(ctx, ui.Rect{X: list.X + list.W, Y: list.Y, W: 1, H: list.H})
	}
	s.previous.Layout(ctx, list)
}

// layoutChoices places what a person can open on a phone, from row top of the
// page to row bottom: the notice, the card of the last workspace, then the title, the
// search and the rows of the others. The title of the page is at top.
func (s *screen) layoutChoices(ctx ui.LayoutContext, c ui.Rect, top, bottom, cardH, searchH int) {
	s.noticeRow, s.otherRow = -1, -1
	for _, part := range []ui.Component{s.last, s.search, s.previous, s.scrollbar} {
		part.Layout(ctx, ui.Rect{})
	}
	if s.mode != selection {
		return
	}
	if s.previous.SetPhoneWidth(c.W) {
		s.listWorkspaces()
	}
	row := top + 2 // a blank row: a finger needs no density
	if s.problem() != "" {
		s.noticeRow = row
		row += 2
	}
	if !s.hasLast() {
		return
	}
	if !s.searching {
		s.last.Layout(ctx, ui.Rect{X: c.X, Y: c.Y + row, W: c.W, H: min(cardH, max(0, bottom-row))})
		row += cardH + 1
		if bottom-row > 4*ui.PhoneTargetRows {
			row++
		}
	}
	if s.others == 0 || row+1 >= bottom {
		return
	}
	if s.searching {
		row = top // the search takes the place of the titles
	} else {
		s.otherRow = row
		row += 2
	}
	if s.hasSearch() {
		s.search.Layout(ctx, ui.Rect{X: c.X, Y: c.Y + row, W: c.W, H: min(searchH, max(0, bottom-row))})
		row += searchH + 1
	}
	// A marked row reaches one column past its text, which stays on the
	// margin; the scrollbar stands in the margin.
	list := ui.Rect{X: c.X - 1, Y: c.Y + row, W: c.W + 2, H: max(0, bottom-row)}
	s.previous.Layout(ctx, list)
	s.scrollbar.Layout(ctx, ui.Rect{X: c.X + c.W + ui.PhoneMargin - 1, Y: list.Y, W: 1, H: list.H})
}

// problem is what the person must know before they choose, or "".
func (s *screen) problem() string {
	switch {
	case s.notice != "":
		return s.notice
	case s.initial.WorkspacesError != "":
		return "Could not load workspaces: " + s.initial.WorkspacesError
	}
	return s.initial.PathError
}

// problemRole is the color of problem: a check in progress is no warning.
func (s *screen) problemRole() ui.SemanticColor {
	if s.notice == checkingFolder {
		return ui.ColorMuted
	}
	return ui.ColorWarning
}

// checkingFolder is the notice while the core looks at the chosen folder.
const checkingFolder = "Checking project folder…"

// layoutPhone places the page on the phone grid: content on the side
// margin, list rows as touch targets and one full-width primary action on
// the bottom margin, with any startup issues just above it. Keyboard hints
// and Quit, which closes a desktop window, have no place on a phone. A phone
// on its side has few rows: the wordmark stands beside the page, not above it.
func (s *screen) layoutPhone(ctx ui.LayoutContext, r ui.Rect) {
	m, bottomGap := ui.PhoneMargin, ui.PhoneMargin
	bannerW, bannerH := ui.BannerWidth, ui.BannerHeight
	page := ui.Rect{W: r.W, H: r.H}
	s.titleRow = phoneTitleRow
	s.banner = ui.Rect{X: max(0, (r.W-bannerW)/2), Y: phoneTop, W: min(r.W, bannerW), H: bannerH}
	if left := r.W / 2; left >= bannerW+2*m && r.H < phoneTitleRow+4+3*ui.PhoneTargetRows {
		page = ui.Rect{X: left, W: r.W - left, H: r.H}
		s.titleRow, bottomGap = 1, 1
		s.banner = ui.Rect{X: (left - bannerW) / 2, Y: max(0, (r.H-bannerH)/2), W: bannerW, H: bannerH}
	}
	s.content = ui.Rect{X: page.X + m, W: max(0, page.W-2*m), H: r.H}
	action := ui.Rect{X: s.content.X, Y: max(0, r.H-bottomGap-ui.PhoneTargetRows), W: s.content.W, H: ui.PhoneTargetRows}
	for _, b := range []*ui.Button{s.goButton, s.open, s.quit} {
		b.Layout(ctx, ui.Rect{})
	}
	s.issues.Layout(ctx, ui.Rect{})
	if s.searching {
		// The keyboard leaves half a screen: the search and its matches.
		s.banner, s.titleRow = ui.Rect{}, 1
		s.layoutChoices(ctx, s.content, s.titleRow, r.H, launcher.PhoneGoRows, ui.PhoneTargetRows)
		return
	}
	// bottom is the first row below the page's content: the issues when
	// there are any, else the action.
	bottom := action.Y
	if s.issues.Value() != "" {
		issueH := min(6, max(0, action.Y-s.titleRow-6))
		s.issues.SetBackgroundColor(s.tokens.Color(ui.ColorBg))
		s.issues.Layout(ctx, ui.Rect{X: s.content.X, Y: action.Y - 1 - issueH, W: s.content.W, H: issueH})
		bottom = action.Y - 1 - issueH
	}
	s.layoutChoices(ctx, s.content, s.titleRow, bottom-1, launcher.PhoneGoRows, ui.PhoneTargetRows)
	if s.mode == introduction {
		s.goButton.Layout(ctx, action)
		return
	}
	s.open.Layout(ctx, action)
}

// paintPhone paints the page text on the phone grid.
func (s *screen) paintPhone(buf *surface.CellBuffer, ox, oy int, r ui.Rect, bg cell.Color) {
	c := s.content
	x := ox + r.X + c.X
	write := func(row int, text string, role ui.SemanticColor, attr cell.Attrs) {
		if row >= 0 && row < r.H {
			buf.WriteString(x, oy+r.Y+row, rendering.TruncateVisual(text, c.W, "…"), s.tokens.Color(role), bg, attr)
		}
	}
	if !s.banner.Empty() {
		ui.PaintBanner(buf, ox+r.X+s.banner.X, oy+r.Y+s.banner.Y, s.banner.W, s.tokens, bg)
	}
	if s.mode == introduction {
		write(s.titleRow, "Welcome to Crude", ui.ColorFg, cell.AttrBold)
		nerd := s.tokens.NerdFont()
		features := []struct {
			icon ui.ActionIcon
			text string
		}{
			{ui.ActionIcon{Text: "•", Nerd: ui.EditIcon.Nerd}, "Edit project files"},
			{ui.ActionIcon{Text: "•", Nerd: ui.BranchIcon.Nerd}, "Compare changes with Git"},
			{ui.ActionIcon{Text: "•", Nerd: ui.TerminalIcon.Nerd}, "Run commands in terminals"},
			{ui.ActionIcon{Text: "•", Nerd: ui.AgentIcon.Nerd}, "Use AI agents, skills and MCP tools"},
		}
		for i, feature := range features {
			row := s.titleRow + 2 + i*2
			if row >= r.H || !s.goButton.Bounds().Empty() && row >= s.goButton.Bounds().Y {
				break
			}
			icon := feature.icon.ForFont(nerd)
			buf.WriteString(x, oy+r.Y+row, icon, s.tokens.Color(ui.ColorAccent), bg, 0)
			label := ui.PhoneLabelCol - ui.PhoneMargin
			buf.WriteString(x+label, oy+r.Y+row, rendering.TruncateVisual(feature.text, max(0, c.W-label), "…"), s.tokens.Color(ui.ColorFg), bg, 0)
		}
		caption := "Choose a project folder next."
		if b := s.goButton.Bounds(); !b.Empty() && b.Y-2 > s.titleRow+2*len(features) {
			buf.WriteString(x+max(0, (c.W-rendering.VisibleWidth(caption))/2), oy+r.Y+b.Y-2, caption, s.tokens.Color(ui.ColorMuted), bg, 0)
		}
		return
	}
	s.writeTitles(s.titleRow, write)
}

// writeTitles writes the page's own text: its title, the notice and the title
// of the other workspaces.
func (s *screen) writeTitles(title int, write func(row int, text string, role ui.SemanticColor, attr cell.Attrs)) {
	switch {
	case s.searching:
	case s.hasLast():
		write(title, "Continue", ui.ColorFg, cell.AttrBold)
	default:
		write(title, emptyWorkspaces, ui.ColorFg, cell.AttrBold)
	}
	if s.noticeRow >= 0 {
		write(s.noticeRow, s.problem(), ui.ColorWarning, 0)
	}
	if s.otherRow >= 0 {
		write(s.otherRow, "Other workspaces", ui.ColorFg, cell.AttrBold)
	}
}

func (s *screen) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := s.Bounds()
	bg := s.tokens.Color(ui.ColorBg)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	if s.phone {
		s.paintPhone(buf, ox, oy, r, bg)
		return
	}
	if s.mode == picking {
		if s.notice != "" {
			buf.WriteString(ox+r.X+1, oy+r.Y+max(0, r.H-1), rendering.TruncateVisual(s.notice, max(0, r.W-2), "…"), s.tokens.Color(s.problemRole()), bg, 0)
		}
		return
	}
	if !s.banner.Empty() {
		ui.PaintBanner(buf, ox+r.X+s.banner.X, oy+r.Y+s.banner.Y, s.banner.W, s.tokens, bg)
	}
	c := s.content
	for _, line := range s.lines {
		if line.row < 0 || line.row >= r.H || line.col >= c.W {
			continue
		}
		buf.WriteString(ox+r.X+c.X+line.col, oy+r.Y+line.row, rendering.TruncateVisual(line.text, c.W-line.col, "…"), s.tokens.Color(line.role), bg, line.attr)
	}
}

// RoundBoxes are the boxes of the page that have round corners.
func (s *screen) RoundBoxes() []ui.Rect {
	switch {
	case s.phone:
		return nil
	case s.mode == picking:
		if s.frame.IsSheet() {
			return nil
		}
		return []ui.Rect{s.frame.Bounds()}
	case s.last.Bounds().Empty():
		return nil
	}
	return []ui.Rect{s.last.Bounds()}
}

func (s *screen) Handle(_ ui.EventContext, e ui.Event) ui.EventResult {
	if e.IsKey() && e.Key.Code == tea.KeyEsc {
		action := "startup.quit"
		if s.mode == picking {
			action = "startup.cancel"
		}
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: action}}
	}
	return ui.EventResult{}
}
func (s *screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Crude startup"}
}
func (b *pickerBody) Children() []ui.Component {
	s := b.owner
	children := []ui.Component{s.path, s.pathGo, s.more, s.picker}
	if s.issues.Value() != "" {
		children = append(children, s.issues)
	}
	return children
}
func (b *pickerBody) Layout(ctx ui.LayoutContext, r ui.Rect) {
	b.SetBounds(r)
	s := b.owner
	if ctx.Phone() {
		b.layoutPhone(ctx, r)
		return
	}
	goW, moreW := min(8, r.W), min(18, max(0, r.W-8))
	if s.more.Semantics().Disabled {
		moreW = 0
	}
	const inset = ui.WindowInset
	fieldW := max(0, r.W-goW-1-2*inset)
	if moreW > 0 {
		fieldW = max(0, fieldW-moreW-1)
	}
	if s.picker.CreatingFolder() {
		s.path.Layout(ctx, ui.Rect{})
		s.pathGo.Layout(ctx, ui.Rect{})
		s.more.Layout(ctx, ui.Rect{})
	} else {
		s.path.Layout(ctx, ui.Rect{X: inset, W: fieldW, H: 1})
		s.pathGo.Layout(ctx, ui.Rect{X: inset + fieldW + 1, W: goW, H: 1})
		s.more.Layout(ctx, ui.Rect{X: inset + fieldW + goW + 2, W: moreW, H: 1})
	}
	issueH := 0
	if s.issues.Value() != "" {
		issueH = min(6, max(0, r.H-7))
		s.issues.SetBackgroundColor(s.tokens.Color(ui.ColorPopupBg))
		s.issues.Layout(ctx, ui.Rect{X: inset, Y: max(2, r.H-2-issueH), W: max(0, r.W-2*inset), H: max(0, issueH-1)})
	}
	bottom := issueH
	if s.pickerNotice != "" || issueH > 0 {
		bottom += 2
	}
	s.picker.Layout(ctx, ui.Rect{Y: 2, W: r.W, H: max(0, r.H-2-bottom)})
}

// layoutPhone gives the browser the sheet: its path, search and touch rows
// replace the path field. More folders stays while a large folder has
// more to show.
func (b *pickerBody) layoutPhone(ctx ui.LayoutContext, r ui.Rect) {
	s := b.owner
	s.path.Layout(ctx, ui.Rect{})
	s.pathGo.Layout(ctx, ui.Rect{})
	top := 0
	if !s.more.Semantics().Disabled && !s.picker.CreatingFolder() {
		s.more.Layout(ctx, ui.Rect{X: ui.PhoneMargin, Y: 1, W: max(0, r.W-2*ui.PhoneMargin), H: ui.PhoneTargetRows})
		top = 1 + ui.PhoneTargetRows
	} else {
		s.more.Layout(ctx, ui.Rect{})
	}
	issueH := 0
	if s.issues.Value() != "" {
		issueH = min(6, max(0, r.H-top-12))
		s.issues.SetBackgroundColor(s.tokens.Color(ui.ColorPopupBg))
		s.issues.Layout(ctx, ui.Rect{X: ui.PhoneMargin, Y: max(top, r.H-2-issueH), W: max(0, r.W-2*ui.PhoneMargin), H: max(0, issueH-1)})
	} else {
		s.issues.Layout(ctx, ui.Rect{})
	}
	bottom := issueH
	if s.pickerNotice != "" || issueH > 0 {
		bottom += 2
	}
	s.picker.Layout(ctx, ui.Rect{Y: top, W: r.W, H: max(0, r.H-top-bottom)})
}

// WindowNote and WindowRules are those of the folder browser, which stands
// below the path.
func (b *pickerBody) WindowNote() (string, ui.SemanticColor) { return b.owner.picker.WindowNote() }

func (b *pickerBody) WindowRules() []int {
	at := b.owner.picker.Bounds().Y
	var rows []int
	for _, row := range b.owner.picker.WindowRules() {
		rows = append(rows, at+row)
	}
	if !b.owner.path.Bounds().Empty() {
		rows = append(rows, 1)
	}
	return rows
}

func (b *pickerBody) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	s := b.owner
	r := b.Bounds()
	bg := s.tokens.Color(ui.ColorPopupBg)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	inset := ui.WindowInset
	if s.path.Bounds().Empty() {
		inset = 0
	} else {
		ui.PaintWindowRule(buf, ox+r.X, oy+r.Y, ui.Rect{Y: 1, W: r.W, H: 1}, s.tokens)
	}
	if s.issues.Value() != "" {
		buf.WriteString(ox+r.X+inset, oy+r.Y+max(0, s.issues.Bounds().Y-1), rendering.TruncateVisual("Startup issues · Tab to read · Arrow keys to scroll", r.W-2*inset, "…"), s.tokens.Color(ui.ColorWarning), bg, cell.AttrBold)
	}
	if s.pickerNotice != "" && r.H > 0 {
		buf.WriteString(ox+r.X+inset, oy+r.Y+r.H-1, rendering.TruncateVisual(s.pickerNotice, r.W-2*inset, "…"), s.tokens.Color(ui.ColorMuted), bg, 0)
	}
}
