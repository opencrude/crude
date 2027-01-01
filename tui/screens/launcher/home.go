package launcher

import (
	"cmp"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// homePage is workspace home for a mouse and keys: the mark of Crude, one large
// field for the first message, the things a person opens from here, and below
// them the chats to go on with beside the other workspaces.
type homePage struct {
	owner *Screen

	brand         *brand
	prompt        *promptBox
	lead          *ui.Button
	terminal, git *ui.Button
	chatsTitle    *sectionTitle
	chats         *pageRows
	rule          *ui.ProgressRule
	skills, mcp   *ui.Button
}

func newHomePage(s *Screen) *homePage {
	h := &homePage{owner: s, brand: &brand{Base: ui.NewBase("launcher/brand"), owner: s}}
	h.prompt = newPromptBox(s)
	h.lead = ui.NewButton(LeadID, "Main Agent", LeadAction)
	h.terminal = ui.NewButton(TerminalID, "Terminal", TerminalAction)
	h.git = ui.NewButton(GitID, "Git", GitAction)
	h.skills = ui.NewButton(SkillsID, "Skills", "skills.manage")
	h.mcp = ui.NewButton(MCPID, "MCP servers", "mcp.manage")
	h.chatsTitle = &sectionTitle{Base: ui.NewBase("launcher/chats-title"), owner: s}
	rows := NewWorkspaceRows(ChatListID, s.tokens, activateChatRow)
	h.chats = &pageRows{Base: ui.NewBase(ChatListID), owner: s, rows: rows, label: "Chats"}
	h.rule = ui.NewProgressRule("launcher/rule", s.tokens)
	return h
}

func (h *homePage) setTokens(tokens *ui.TokenSet) {
	h.prompt.field.SetTokens(tokens)
	h.chats.rows.SetTokens(tokens)
	h.rule.SetTokens(tokens)
	for _, button := range []*ui.Button{h.terminal, h.git} {
		button.SetTokens(tokens)
		button.SetVariant(ui.VariantSecondary)
		button.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	}
	h.lead.SetTokens(tokens)
	h.lead.SetSurfaceBackground(tokens.Color(ui.ColorPopupBg))
	for _, button := range []*ui.Button{h.skills, h.mcp} {
		button.SetTokens(tokens)
		button.SetBare()
		button.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	}
}

func (h *homePage) children() []ui.Component {
	return []ui.Component{h.brand, h.prompt, h.lead, h.terminal, h.git, h.chatsTitle, h.chats, h.rule, h.skills, h.mcp}
}

// The icons of the two chips. Without the icon font they are only words.
var (
	newWorkspaceIcon = ui.ActionIcon{Nerd: ui.AddIcon.Nerd}
	terminalIcon     = ui.ActionIcon{Nerd: ui.TerminalIcon.Nerd}
)

// leadModelWidth is the most room of a model beside the agent that leads. The
// menu below it has the whole name.
const leadModelWidth = 32

// sync writes the facts of the workspace into the controls.
func (h *homePage) sync() {
	s := h.owner
	name := s.cwdDisplay
	if cut := strings.LastIndexAny(strings.TrimRight(name, `/\`), `/\`); cut >= 0 {
		name = name[cut+1:]
	}
	h.prompt.name = name
	h.lead.SetChoice("")
	h.nameLead(true)
	s.openWorkspace.SetLabel(newWorkspaceIcon.Prefix(s.nerd && !s.phone, "New workspace"))
	h.terminal.SetLabel(terminalIcon.Prefix(s.nerd, "Terminal"))
	git := "Git"
	if s.place.Changes != "" {
		git += " " + s.place.Changes
	}
	h.git.SetLabel(ui.BranchIcon.Prefix(s.nerd, git))
	h.syncChats()
}

// nameLead writes the agent that leads into its button, with what it runs on
// when there is room for it.
func (h *homePage) nameLead(whole bool) {
	place, lead := h.owner.place, h.owner.place.Lead
	if lead == "" {
		lead = "Main Agent"
	}
	if whole && place.Model != "" {
		lead += " · " + rendering.TruncateVisual(place.Model, leadModelWidth, "…")
	}
	h.lead.SetLabel(ui.ActionIcon{Nerd: cmp.Or(place.Logo, ui.AgentIcon.Nerd)}.Prefix(h.owner.nerd, lead))
}

// suggestions are first messages for a workspace without chats.
func (h *homePage) suggestions() []string {
	texts := []string{"Explain how this project works", "Find a bug and fix it", "Write the tests that are missing", "Suggest the next improvement"}
	if h.owner.place.Changes != "" {
		texts = append([]string{"Review my changes"}, texts[:3]...)
	}
	return texts
}

func (h *homePage) syncChats() {
	s := h.owner
	h.chatsTitle.text = "Continue"
	items := make([]ui.ListItem, 0, 5)
	for _, chat := range s.chats {
		item := ui.ListItem{ID: chat.ID, Label: chat.Label, Detail: chat.LabelSuffix, Prose: true, Icon: chat.Icon, IconMark: chat.IconMark, IconTone: chat.IconTone,
			Trailing: ui.RowBadges{1: chat.Detail}, Payload: chat}
		items = append(items, item)
	}
	if len(items) == 0 {
		h.chatsTitle.text = "Try"
		for _, text := range h.suggestions() {
			items = append(items, ui.ListItem{ID: "try:" + text, Label: text, Prose: true, Icon: ui.LightbulbIcon.ForFont(s.nerd), Payload: text})
		}
	}
	h.chats.rows.cols.measure(items)
	h.chats.rows.SetItemsStable(items)
}

func (h *homePage) setFrame(before, frame int) bool {
	h.rule.SetFrame(frame)
	s := h.owner
	return before != frame && (s.loading || s.starting && ui.ActivityDot(frame) != ui.ActivityDot(before) || sparkleFrame(frame) != sparkleFrame(before))
}

// The sizes of the page. Each part gives its place away when the window is too
// small for it, the mark first.
const (
	promptWidth  = ui.PageWidth
	twoListWidth = 84 // the chats stand beside the workspaces
	promptRows   = 5
	promptShort  = 3
	leastRows    = 3 // of a list
	mostRows     = 5 // of a list: as many as there are chats; the rest scrolls
)

func (h *homePage) layout(ctx ui.LayoutContext, r ui.Rect) {
	s := h.owner
	w, height := max(0, r.W), max(0, r.H)
	if w == 0 || height == 0 {
		return
	}
	side := 2
	if w < 48 {
		side = 0
	}
	centred := func(width int) ui.Rect {
		width = min(width, w-2*side)
		return ui.Rect{X: (w - width) / 2, W: width}
	}
	box := centred(promptWidth)
	two := box.W >= twoListWidth
	// The text of the rows stands on the edges of the prompt. A filled row goes
	// past it, where the page has room for that.
	lists := box
	if box.X >= RowInset {
		lists.X, lists.W = box.X-RowInset, box.W+2*RowInset
	}

	// What fits, from the most to the least important part.
	need := func(rows int) int { return min(rows, max(leastRows, len(s.filtered))) + 2 }
	boxH, chipsH, statusH, brandH := promptShort, 0, 0, 0
	left := height - boxH - 1 - need(leastRows)
	take := func(rows int) bool {
		if left < rows {
			return false
		}
		left -= rows
		return true
	}
	if take(promptRows - promptShort) {
		boxH = promptRows
	}
	if take(2) {
		chipsH = 1
	}
	if take(3) {
		statusH = 1
	}
	if box.W >= brandWidth && take(brandRows+4) {
		brandH = brandRows
	}
	want := min(mostRows, max(len(s.list.rows.Items()), len(h.chats.rows.Items())))
	grow := min(max(0, want-leastRows), max(0, left))
	left -= grow
	y := max(0, left) * 2 / 5
	gap := func(rows int) int { return min(rows, max(0, left-y)) }

	place := func(c ui.Component, at ui.Rect) {
		at.H = min(at.H, max(0, height-at.Y))
		c.Layout(ctx, at)
	}
	if brandH > 0 {
		y++ // never against the edge of the page
		place(h.brand, ui.Rect{X: box.X, Y: y, W: box.W, H: brandH})
		y += brandH + 2
	}
	box.Y, box.H = y, boxH
	place(h.prompt, box)
	if boxH == promptRows {
		h.nameLead(true)
		width := h.lead.Measure(ctx, ui.Loose(box.W, 1)).W
		if width > box.W*3/5 {
			h.nameLead(false)
			width = min(h.lead.Measure(ctx, ui.Loose(box.W, 1)).W, box.W/2)
		}
		place(h.lead, ui.Rect{X: box.X + 1, Y: y + 3, W: width, H: 1})
	}
	y += boxH + 1
	if chipsH > 0 {
		y = h.layoutChips(ctx, box, y) + 1 + gap(1)
	}

	// The lists take what is left above the line of the capabilities.
	bottom := height
	if statusH > 0 {
		h.layoutStatus(ctx, ui.Rect{X: box.X, Y: height - 1, W: box.W, H: 1})
		bottom -= 2
	}
	places := lists
	if two {
		half := (lists.W - 4) / 2
		h.layoutChats(ctx, ui.Rect{X: lists.X, Y: y, W: half, H: max(0, bottom-y)})
		places.X, places.W = lists.X+lists.W-half, half
	} else if len(s.list.rows.Items()) == 0 && !s.loading && s.loadError == "" && !s.hasSearch() {
		// Without another workspace, what to do here is worth more.
		h.layoutChats(ctx, ui.Rect{X: lists.X, Y: y, W: lists.W, H: max(0, bottom-y)})
		return
	} else if room := bottom - y; room >= 2*(leastRows+3) {
		rows := min(len(h.chats.rows.Items()), leastRows) + 2
		h.layoutChats(ctx, ui.Rect{X: lists.X, Y: y, W: lists.W, H: rows})
		y += rows + 1
	}
	h.layoutPlaces(ctx, ui.Rect{X: places.X, Y: y, W: places.W, H: max(0, bottom-y)})
}

// layoutChips places the things to open in one row in the middle.
func (h *homePage) layoutChips(ctx ui.LayoutContext, box ui.Rect, y int) int {
	chips := []*ui.Button{h.owner.openWorkspace, h.terminal, h.git}
	total := 2 * (len(chips) - 1)
	widths := make([]int, len(chips))
	for i, chip := range chips {
		widths[i] = chip.Measure(ctx, ui.Loose(box.W, 1)).W
		total += widths[i]
	}
	for total > box.W && len(chips) > 1 { // the last one gives its place away
		last := len(chips) - 1
		total -= widths[last] + 2
		chips[last].Layout(ctx, ui.Rect{})
		chips = chips[:last]
	}
	x := box.X + max(0, (box.W-total)/2)
	for i, chip := range chips {
		chip.Layout(ctx, ui.Rect{X: x, Y: y, W: widths[i], H: 1})
		x += widths[i] + 2
	}
	return y + 1
}

// layoutStatus places the line that says what agents can use here.
func (h *homePage) layoutStatus(ctx ui.LayoutContext, r ui.Rect) {
	a, b := h.skills.Measure(ctx, ui.Loose(r.W, 1)).W, h.mcp.Measure(ctx, ui.Loose(r.W, 1)).W
	x := r.X + max(0, (r.W-a-b-2)/2)
	h.skills.Layout(ctx, ui.Rect{X: x, Y: r.Y, W: a, H: 1})
	h.mcp.Layout(ctx, ui.Rect{X: x + a + 2, Y: r.Y, W: min(b, max(0, r.X+r.W-x-a-2)), H: 1})
}

func (h *homePage) layoutChats(ctx ui.LayoutContext, r ui.Rect) {
	if r.H < 3 {
		return
	}
	h.chatsTitle.Layout(ctx, ui.Rect{X: r.X + RowInset, Y: r.Y, W: r.W - 2*RowInset, H: 1})
	h.chats.Layout(ctx, ui.Rect{X: r.X, Y: r.Y + 2, W: r.W, H: min(len(h.chats.rows.Items()), r.H-2)})
}

func (h *homePage) layoutPlaces(ctx ui.LayoutContext, r ui.Rect) {
	s := h.owner
	if r.H < 1 {
		return
	}
	title := ui.Rect{X: r.X + RowInset, Y: r.Y, W: max(0, r.W-2*RowInset), H: 1}
	s.placeTitle.text, s.placeTitle.note = "Workspaces", ""
	switch {
	case s.loadError != "":
		s.placeTitle.note = "Not up to date"
		w := min(ui.ButtonWidth("Try again"), title.W)
		s.retry.Layout(ctx, ui.Rect{X: title.X + title.W - w, Y: title.Y, W: w, H: 1})
		title.W = max(0, title.W-w-1)
	case s.hasSearch():
		// The search ends where the facts of the rows end.
		w := min(28, title.W/2)
		s.search.Layout(ctx, ui.Rect{X: title.X + title.W - w, Y: title.Y, W: w, H: 1})
		title.W -= w + 1
	}
	s.placeTitle.Layout(ctx, title)
	h.rule.Layout(ctx, ui.Rect{})
	if s.loading {
		h.rule.Layout(ctx, ui.Rect{X: r.X + RowInset, Y: r.Y + 1, W: max(0, r.W-2*RowInset), H: min(1, r.H-1)})
	}
	rows := ui.Rect{X: r.X, Y: r.Y + 2, W: r.W, H: min(mostRows, max(0, r.H-2))}
	bar := 0
	if len(s.list.rows.Items()) > rows.H && rows.H > 0 {
		bar = 1
	}
	s.list.Layout(ctx, ui.Rect{X: rows.X, Y: rows.Y, W: rows.W - bar, H: rows.H})
	s.scrollbar.Layout(ctx, ui.Rect{X: rows.X + rows.W - bar, Y: rows.Y, W: bar, H: rows.H})
	s.empty.Layout(ctx, ui.Rect{X: rows.X + RowInset, Y: rows.Y, W: max(0, rows.W-2*RowInset), H: rows.H})
}

// promptBox is the field for the first message of a new session. It is as tall
// as a dialog and has the edge of one: the page is about it.
type promptBox struct {
	ui.Base
	owner *Screen
	field *ui.TextField
	name  string // of the workspace
}

func newPromptBox(s *Screen) *promptBox {
	b := &promptBox{Base: ui.NewBase(NewSessionID), owner: s, field: ui.NewTextField(ui.NewID(NewSessionID, "text"), s.tokens)}
	b.field.SetSubmitAction(newSessionAction)
	return b
}

// TextEditor gives the menu of the text its field (TextEditorProvider).
func (b *promptBox) TextEditor() ui.TextClipboardTarget { return b.field }

// AcceptsText is true: the person writes the first message here.
func (b *promptBox) AcceptsText() bool { return true }

func (b *promptBox) textRow() int { return min(1, max(0, b.Bounds().H-1)) }

func (b *promptBox) Layout(ctx ui.LayoutContext, r ui.Rect) {
	b.SetBounds(r)
	hint := "What do you want to do?"
	if long := "What do you want to do in " + b.name + "?"; b.name != "" && rendering.VisibleWidth(long) <= r.W-7 {
		hint = long
	}
	b.field.SetPlaceholder(hint)
	b.field.Layout(ctx, ui.Rect{X: 5, Y: b.textRow(), W: max(1, r.W-7), H: min(1, r.H)})
}

func (b *promptBox) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	r, s := b.Bounds(), b.owner
	if r.Empty() {
		return
	}
	t := s.tokens
	fill, muted := t.Color(ui.ColorPopupBg), t.Color(ui.ColorMuted)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(fill))
	edge := t.Color(ui.ColorPopupBorder)
	switch {
	case ctx.Focused:
		edge = t.Color(ui.ColorPopupBorderFocused)
	case ctx.Hovered:
		edge = edge.Blend(t.Color(ui.ColorFg), .3)
	}
	x, y := ox+r.X, oy+r.Y
	if r.H >= 3 {
		if at := (ui.Rect{X: x, Y: y, W: r.W, H: r.H}); t.Lines() {
			ui.PaintOutline(buf, at, t, edge, t.Color(ui.ColorBg)) // the fill ends at the line
		} else {
			ui.PaintEdge(buf, at, edge, fill, false)
		}
	}
	if r.W < 8 {
		return
	}
	row := y + b.textRow()
	if s.starting {
		buf.WriteString(x+2, row, ui.ActivityDot(s.frame), t.Color(ui.ColorAccent), fill, 0)
		buf.WriteString(x+5, row, truncate("Starting the session…", r.W-7), muted, fill, 0)
	} else {
		buf.WriteString(x+2, row, sparkleFrame(s.frame), muted, fill, 0)
		b.field.SetBackgroundColor(fill)
		b.field.Paint(buf, x, y, ctx)
	}
	if r.H < promptRows {
		return
	}
	// The place of the work ends the last line, across from the agent.
	key := "Enter"
	if s.nerd {
		key = "\U000f0311" // nf-md-keyboard_return
	}
	end := x + r.W - 3
	buf.WriteString(end-rendering.VisibleWidth(key), y+3, key+" ", t.Color(ui.ColorFg), fill, 0)
	end -= rendering.VisibleWidth(key) + 3
	lead := s.home.lead.Bounds()
	room := end - (ox + lead.X + lead.W + 2)
	for _, where := range b.places() {
		if width := rendering.VisibleWidth(where); width <= room {
			buf.WriteString(end-width, y+3, where, muted, fill, 0)
			break
		}
	}
}

// places says where the work happens, from the longest to the shortest text.
func (b *promptBox) places() []string {
	branch := b.owner.place.Branch
	if branch == "" {
		return []string{b.name}
	}
	branch = ui.BranchIcon.Prefix(b.owner.nerd, branch)
	return []string{b.name + "  " + branch, branch, b.name}
}

// Handle edits the text. The keys that a line of text has no use for move
// through the page.
func (b *promptBox) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	if b.owner.starting && event.IsKey() && event.Key.Code != tea.KeyTab {
		return ui.EventResult{Handled: true}
	}
	if event.IsKey() {
		empty := b.field.Value() == ""
		switch event.Key.Code {
		case tea.KeyUp, tea.KeyDown, tea.KeyTab:
			return ui.EventResult{} // the page's own keys
		case tea.KeyLeft, tea.KeyRight, tea.KeyHome:
			if empty {
				return ui.EventResult{}
			}
		case tea.KeyEnter:
			return b.owner.start()
		case tea.KeyEsc:
			if empty {
				return ui.EventResult{}
			}
			if !b.field.HasSelection() {
				b.field.ClearWithHistory()
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
			}
		}
		if empty && event.Key.Text == "/" {
			return ui.EventResult{} // the search of the workspaces
		}
	}
	if event.Kind == ui.EventMouseClick && event.MouseClick.Button == tea.MouseLeft {
		b.owner.filterOn = b.owner.Query() != ""
		b.owner.focusID(NewSessionID)
	}
	r := b.field.Bounds()
	ctx.LocalX -= r.X
	ctx.LocalY = 0
	return b.field.Handle(ctx, event)
}

func (b *promptBox) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleTextInput, Label: "New chat", Value: b.field.Value(), Selected: b.owner.current() == NewSessionID}
}

// RoundBoxes are the boxes of the page whose corners the shell rounds.
func (s *Screen) RoundBoxes() []ui.Rect {
	if r := s.home.prompt.Bounds(); !s.phone && r.H >= 3 {
		return []ui.Rect{r}
	}
	return nil
}

func sparkleFrame(frame int) string {
	frames := [...]string{"✨", "🌟", "✨", "💫", "✨", "⭐"}
	return frames[(frame/10000)%len(frames)]
}
