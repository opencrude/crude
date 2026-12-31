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

// titleRow is the first row under the banner, on every page before a
// workspace is open.
const titleRow = ui.BannerHeight + 1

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
	// the list, or -1.
	noticeRow, otherRow int
}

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
	s.open = ui.NewButton(openID, "New workspace", "startup.open")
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
	s.search.SetInset(launcher.RowInset)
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
	s.phone = ctx.Phone() && s.mode != picking
	if s.phone {
		s.layoutPhone(ctx, r)
		return
	}
	// Reduce the margins before clipping the wordmark on a phone.
	margin := min(4, max(0, (r.W-rendering.VisibleWidth(ui.BannerText()[0]))/2))
	w := min(76, max(0, r.W-2*margin))
	// The page grows with its list, up to a height that reads as one page.
	h := min(24, max(0, r.H-2))
	if rows := len(s.previous.Items()); s.mode == selection && rows > 0 {
		h = min(max(h, titleRow+launcher.CardRows+rows+9), 38, max(0, r.H-2))
	}
	y := max(0, (r.H-h)/2)
	if ui.CompactWidth(r.W) {
		// A phone is tall and narrow: start at the top and give the rest of
		// the height to the workspace list instead of blank rows around it.
		h, y = r.H, 0
	}
	s.content = ui.Rect{X: max(0, (r.W-w)/2), Y: y, W: w, H: h}
	c := s.content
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
	s.goButton.Layout(ctx, ui.Rect{X: c.X, Y: c.Y + min(19, max(0, c.H-2)), W: min(15, c.W), H: 1})
	bottom := c.H - 3 // the first row that the page's text cannot use
	if s.issues.Value() != "" {
		s.issues.SetBackgroundColor(s.tokens.Color(ui.ColorBg))
		issueH := min(5, max(0, c.H-titleRow-8))
		if s.hasLast() {
			// Keep the card and at least one row between the banner and the
			// bounded issue reader, including at 80x24.
			issueH = min(5, max(0, c.H-titleRow-launcher.CardRows-8))
		}
		issueY := max(0, c.H-3-issueH)
		s.issues.Layout(ctx, ui.Rect{X: c.X, Y: c.Y + issueY, W: c.W, H: issueH})
		bottom = issueY - 1
		if s.mode == introduction {
			s.goButton.Layout(ctx, ui.Rect{X: c.X, Y: c.Y + max(0, issueY-2), W: min(15, c.W), H: 1})
		}
	}
	s.layoutChoices(ctx, c, titleRow, bottom, launcher.CardRows, 1)
	buttonY := c.Y + max(0, c.H-2)
	openW := min(ui.ButtonWidth("New workspace"), c.W)
	if !s.hasLast() {
		buttonY = min(buttonY, c.Y+titleRow+2)
	}
	s.open.Layout(ctx, ui.Rect{X: c.X, Y: buttonY, W: openW, H: 1})
	s.quit.Layout(ctx, ui.Rect{X: c.X + min(openW+2, c.W), Y: c.Y + max(0, c.H-2), W: min(ui.ButtonWidth("Quit"), max(0, c.W-openW-2)), H: 1})
	if !s.hasLast() {
		s.quit.Layout(ctx, ui.Rect{X: c.X, Y: c.Y + max(0, c.H-2), W: min(ui.ButtonWidth("Quit"), c.W), H: 1})
	}
}

// layoutChoices places what a person can open, from row top of the page to
// row bottom: the notice, the card of the last workspace, then the title, the
// search and the rows of the others. The title of the page is at top.
func (s *screen) layoutChoices(ctx ui.LayoutContext, c ui.Rect, top, bottom, cardH, searchH int) {
	s.noticeRow, s.otherRow = -1, -1
	for _, part := range []ui.Component{s.last, s.search, s.previous, s.scrollbar} {
		part.Layout(ctx, ui.Rect{})
	}
	if s.mode != selection {
		return
	}
	width := 0
	if s.phone {
		width = c.W
	}
	if s.previous.SetPhoneWidth(width) {
		s.listWorkspaces()
	}
	row := top + 1
	if s.phone {
		row++ // a blank row: a finger needs no density
	}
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
		if s.phone && bottom-row > 4*ui.PhoneTargetRows {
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
		row++
		if s.phone {
			row++
		}
	}
	if s.hasSearch() {
		s.search.Layout(ctx, ui.Rect{X: c.X, Y: c.Y + row, W: c.W, H: min(searchH, max(0, bottom-row))})
		row += searchH + 1
	}
	list := ui.Rect{X: c.X, Y: c.Y + row, W: c.W, H: max(0, bottom-row)}
	bar := ui.Rect{X: c.X + c.W - 1, Y: list.Y, W: 1, H: list.H}
	if s.phone {
		// A marked row reaches one column past its text, which stays on the
		// margin; the scrollbar stands in the margin.
		list.X, list.W = list.X-1, list.W+2
		bar.X = c.X + c.W + ui.PhoneMargin - 1
	} else if len(s.previous.Items()) > list.H {
		list.W--
	} else {
		bar = ui.Rect{} // the rows take its column
	}
	s.previous.Layout(ctx, list)
	s.scrollbar.Layout(ctx, bar)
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

// layoutPhone places the page on the phone grid: content on the side
// margin, list rows as touch targets and one full-width primary action on
// the bottom margin, with any startup issues just above it. Keyboard hints
// and Quit, which closes a desktop window, have no place on a phone. A phone
// on its side has few rows: the wordmark stands beside the page, not above it.
func (s *screen) layoutPhone(ctx ui.LayoutContext, r ui.Rect) {
	m, bottomGap := ui.PhoneMargin, ui.PhoneMargin
	bannerW, bannerH := rendering.VisibleWidth(ui.BannerText()[0]), len(ui.BannerText())
	page := ui.Rect{W: r.W, H: r.H}
	s.titleRow = phoneTitleRow
	s.banner = ui.Rect{X: max(0, (r.W-bannerW)/2), Y: phoneTop, W: min(r.W, bannerW+2), H: bannerH}
	if left := r.W / 2; left >= bannerW+2*m && r.H < phoneTitleRow+4+3*ui.PhoneTargetRows {
		page = ui.Rect{X: left, W: r.W - left, H: r.H}
		s.titleRow, bottomGap = 1, 1
		s.banner = ui.Rect{X: (left - bannerW) / 2, Y: max(0, (r.H-bannerH)/2), W: bannerW + 2, H: bannerH}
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
			{ui.ActionIcon{Text: "•", Nerd: "\uf044"}, "Edit project files"},
			{ui.ActionIcon{Text: "•", Nerd: ui.BranchIcon.Nerd}, "Compare changes with Git"},
			{ui.ActionIcon{Text: "•", Nerd: "\uf120"}, "Run commands in terminals"},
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
	c := s.content
	x, y := ox+r.X+c.X, oy+r.Y+c.Y
	write := func(row int, text string, role ui.SemanticColor, attr cell.Attrs) {
		if row < 0 || row >= c.H {
			return
		}
		buf.WriteString(x, y+row, rendering.TruncateVisual(text, c.W, "…"), s.tokens.Color(role), bg, attr)
	}
	if s.mode == picking {
		if s.notice != "" {
			buf.WriteString(ox+r.X+1, oy+r.Y+max(0, r.H-1), rendering.TruncateVisual(s.notice, max(0, r.W-2), "…"), s.tokens.Color(ui.ColorWarning), bg, 0)
		}
		return
	}
	ui.PaintBanner(buf, x, y, c.W, s.tokens, bg)
	if s.mode == introduction {
		write(7, "Welcome to Crude", ui.ColorFg, cell.AttrBold)
		features := []string{"Edit project files.", "Compare changes with Git.", "Run commands in built-in terminals.", "Use AI agents, skills, and MCP tools."}
		stride := 2
		if s.issues.Value() != "" || c.H < 19 {
			stride = 1
		}
		for i, feature := range features {
			write(9+i*stride, feature, ui.ColorFg, 0)
		}
		hint := "Select a project folder next. You can edit files without an account."
		if c.W < rendering.VisibleWidth(hint) {
			hint = "Select a project folder next."
		}
		write(min(21, max(0, c.H-1)), hint, ui.ColorMuted, 0)
		return
	}
	s.writeTitles(titleRow, write)
	if s.issues.Value() != "" {
		write(s.issues.Bounds().Y-c.Y-1, "Startup issues · Tab to read · Arrow keys to scroll", ui.ColorWarning, cell.AttrBold)
	}
	hint := "Enter Open   ↑↓ Choose   Esc Quit"
	if s.hasSearch() {
		hint = "Enter Open   ↑↓ Choose   Type to search   Esc Quit"
	}
	write(max(0, c.H-1), rendering.TruncateVisual(hint, c.W, "…"), ui.ColorMuted, 0)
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
	fieldW := max(0, r.W-goW-moreW-2-2*inset)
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
