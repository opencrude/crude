package boardbrowser

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/collaboration"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace"
)

const ScreenID ui.ComponentID = "boardbrowser"

type Request struct {
	Target    *Screen
	Sequence  uint64
	Operation string
	Query     string
	Thread    string
	Page      string
	Since     int64
	Snapshot  int64
	Through   int64
}

type Screen struct {
	phone bool // setPhone
	ui.Base
	tokens          *ui.TokenSet
	paths           *rendering.ProjectPaths
	tabs            *ui.Tabs
	filter          *ui.FilterField
	table           *ui.Table
	detail          *ui.TextArea
	bar             *ui.ActionBar
	selection       *ui.ActionBar
	scroll          *ui.ScrollbarControl
	snapshot        workspace.BoardSnapshot
	page            string
	thread          string
	sequence        uint64
	loading         bool
	errorText       string
	statusStale     bool
	latestPage      bool
	actionSpecs     []ui.ActionBarButton
	narrowActions   *ui.List
	dockHeaderInset int
	compactActions  bool
	statusY         int
	rule            ui.Rect // the line below the search field
	overflowActions *ui.Button
	moreActions     bool
	actionsMenu     bool
}

// SetDockHeaderInset sets the width that the dock header takes from the screen header.
func (s *Screen) SetDockHeaderInset(width int) { s.dockHeaderInset = max(0, width) }

// SetProjectPaths binds links in thread messages to their workspace.
func (s *Screen) SetProjectPaths(paths *rendering.ProjectPaths) { s.paths = paths }

func New(th *theme.Theme) *Screen {
	tokens := ui.NewTokenSet(th)
	screen := &Screen{Base: ui.NewBase(ScreenID), tokens: tokens, page: "threads"}
	screen.tabs = ui.NewTabs("boardbrowser/tabs", tokens)
	screen.tabs.SetChrome(ui.TabsShell)
	screen.tabs.SetNested(true)
	screen.tabs.SetRuleFullBleed(true)
	screen.tabs.SetItems([]ui.TabItem{
		{ID: "threads", Label: "Threads"},
		{ID: "agents", Label: "Agents"},
		{ID: "reports", Label: "Reports"},
	}, "threads")
	screen.filter = ui.NewFilterField("boardbrowser/filter", tokens)
	screen.filter.SetPlaceholder("Search board")
	screen.filter.SetPromptPlacement(ui.PromptEnd)
	screen.table = ui.NewTable("boardbrowser/table", tokens)
	screen.table.SetSurfaceBackground(ui.ColorBg)
	screen.table.SetShowHeader(true)
	screen.table.SetMarkStyle(ui.RowChecksBesideText)
	screen.table.SetRowActions("board.row-menu")
	screen.table.SetActivateAction("board.inspect")
	screen.detail = ui.NewTextArea("boardbrowser/detail", tokens, true)
	screen.detail.SetReadOnly(true)
	screen.detail.SetLinks(true)
	screen.selection = ui.NewSelectionBar("boardbrowser/selection", tokens)
	screen.bar = ui.NewActionBar("boardbrowser/actions", tokens)
	screen.bar.SetSurfaceBackground(ui.ColorBg)
	screen.bar.SetAlignEnd(false)
	screen.bar.SetBubbleTab(true)
	screen.narrowActions = ui.NewList("boardbrowser/action-list", tokens)
	screen.narrowActions.SetDefaultRowBackground(ui.ColorBg)
	screen.narrowActions.SetFlushRows(true)
	screen.narrowActions.SetActivateAction("board.action")
	screen.narrowActions.SetActivateOnClick(true)
	screen.overflowActions = ui.NewButton("boardbrowser/more", "More", "board.menu")
	screen.overflowActions.SetVariant(ui.VariantSecondary)
	screen.scroll = ui.NewScrollbarControl("boardbrowser/scroll", screen.table.Scroll(), tokens)
	screen.scroll.SetSurfaceBackground(ui.ColorBg)
	screen.SetTokens(tokens)
	screen.updateRows()
	return screen
}

// SetTokens replaces the token set of the screen and of its children.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	s.tabs.SetTokens(tokens)
	s.filter.SetTokens(tokens)
	s.filter.SetPrompt(ui.SearchGlyphEnd(tokens))
	s.table.SetTokens(tokens)
	s.detail.SetTokens(tokens)
	s.bar.SetTokens(tokens)
	s.selection.SetTokens(tokens)
	s.narrowActions.SetTokens(tokens)
	s.overflowActions.SetTokens(tokens)
	s.overflowActions.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	s.scroll.SetTokens(tokens)
	s.detail.SetBackgroundColor(tokens.Color(ui.ColorBg))
}

// Request builds the next board request with a fresh sequence.
func (s *Screen) Request(operation string) Request {
	s.sequence++
	s.loading = true
	s.errorText = ""
	request := Request{
		Target: s, Sequence: s.sequence, Operation: operation,
		Query: s.filter.Value(), Thread: s.thread, Page: s.page,
	}
	if operation == "next" {
		request.Since = s.snapshot.Page.Cursor
		request.Snapshot = s.snapshot.Page.Snapshot
	}
	if operation == "mark-read" {
		request.Through = s.snapshot.Page.Snapshot
	}
	s.latestPage = request.Query == "" && request.Thread == "" && operation != "next" && operation != "mark-read"
	return request
}

// Apply stores the board snapshot when its sequence is still current.
func (s *Screen) Apply(sequence uint64, snapshot workspace.BoardSnapshot, err error) {
	if sequence != s.sequence {
		return
	}
	s.loading = false
	if err != nil {
		s.errorText = err.Error()
		return
	}
	s.snapshot = snapshot
	s.updateRows()
}

// UpdateTopicStatus retains the view on failure and refreshes the latest page
// on recovery, without rewriting an explicit search, thread or historical page.
func (s *Screen) UpdateTopicStatus(stale bool, recovered *workspace.BoardSnapshot) {
	s.statusStale = stale
	if recovered != nil && s.latestPage {
		s.sequence++
		s.errorText = ""
		s.Apply(s.sequence, *recovered, nil)
	}
}

// FinishUnavailableTopicRead ends loading without hiding the retained page.
func (s *Screen) FinishUnavailableTopicRead(sequence uint64) {
	if sequence == s.sequence {
		s.loading = false
	}
}

func (s *Screen) updateRows() {
	var rows []ui.TableRow
	switch s.page {
	case "agents":
		s.table.SetColumns([]ui.TableColumn{
			{ID: "name", Label: "Agent"},
			{ID: "state", Label: "State"},
			{ID: "run", Label: "Work"},
		})
		for _, participant := range s.snapshot.Participants {
			state, work := participantState(participant)
			rows = append(rows, ui.TableRow{
				ID: participant.ID, Payload: participant,
				Cells: []ui.TableCell{
					{Text: participant.Name, Icon: ui.ActionIcon{Nerd: ui.AgentIcon.Nerd}.ForFont(s.tokens.NerdFont())},
					{Text: state, Role: ui.ColorMuted},
					{Text: work, Role: ui.ColorMuted},
				},
			})
		}
	case "reports":
		s.table.SetColumns([]ui.TableColumn{
			{ID: "route", Label: "From → To"},
			{ID: "kind", Label: "Type"},
			{ID: "body", Label: "Report"},
			{ID: "age", Label: "Age", Align: ui.TableAlignRight},
		})
		for _, event := range s.snapshot.Page.Events {
			if event.Kind != collaboration.EventReportPublished {
				continue
			}
			rows = append(rows, s.eventRow(event))
		}
	default:
		s.table.SetColumns([]ui.TableColumn{
			{ID: "route", Label: "From → To"},
			{ID: "kind", Label: "Type"},
			{ID: "body", Label: "Message"},
			{ID: "age", Label: "Age", Align: ui.TableAlignRight},
		})
		seen := make(map[string]bool)
		for _, event := range s.snapshot.Page.Events {
			if seen[event.ThreadID] {
				continue
			}
			seen[event.ThreadID] = true
			rows = append(rows, s.eventRow(event))
		}
	}
	s.table.SetRows(rows)
	if s.thread != "" && s.thread != "agent" {
		var detail strings.Builder
		for _, event := range s.snapshot.Page.Events {
			detail.WriteString(eventText(event))
			if s.phone {
				detail.WriteString("\n\n\n")
				continue
			}
			fmt.Fprintf(&detail, "\n\nEvent %s\n", event.ID)
			if event.RequestID != "" {
				fmt.Fprintf(&detail, "Request %s · revision %d\n", event.RequestID, event.RequestRevision)
			}
			if event.RunID != "" {
				fmt.Fprintf(&detail, "Run %s\n", event.RunID)
			}
			for _, reference := range event.References {
				fmt.Fprintf(&detail, "Evidence %s: %s", reference.Kind, reference.ID)
				if reference.Revision > 0 {
					fmt.Fprintf(&detail, " · revision %d", reference.Revision)
				}
				detail.WriteByte('\n')
			}
			detail.WriteString("\n\n")
		}
		s.detail.SetLinkedValue(strings.TrimSpace(detail.String()), s.paths)
	}
	// The Board refreshes itself and the search field searches as you type.
	var buttons []ui.ActionBarButton
	if s.thread != "" {
		buttons = []ui.ActionBarButton{{Label: "Back", Action: "board.back", Enabled: true}}
	}
	if s.snapshot.Page.HasMore {
		buttons = append(buttons, ui.ActionBarButton{Label: "Next page", Action: "board.next", Enabled: true})
	}
	if s.snapshot.Page.Snapshot > s.snapshot.Page.HumanReadThrough {
		buttons = append(buttons, ui.ActionBarButton{Label: "Mark as read", Action: "board.mark-read", Enabled: true})
	}
	for i := range buttons {
		buttons[i].Variant = ui.VariantSecondary
	}
	if s.phone {
		buttons = phoneActions(buttons)
	}
	s.bar.SetButtons(buttons...)
	s.actionSpecs = buttons
	items := make([]ui.ListItem, 0, len(buttons)+1)
	for _, button := range buttons {
		items = append(items, ui.ListItem{ID: button.Action, Label: button.Label, Command: true})
	}
	if s.actionsMenu {
		items = append(items, ui.ListItem{ID: "board.close-menu", Label: "Back", Command: true})
	}
	s.narrowActions.SetItemsStable(items)
}

func (s *Screen) eventRow(event collaboration.Event) ui.TableRow {
	body, _, _ := strings.Cut(event.Body, "\n")
	if s.phone {
		return phoneEventRow(event, body)
	}
	return ui.TableRow{
		ID: event.ID, Payload: event,
		Cells: []ui.TableCell{
			{Text: senderName(event) + " → " + recipientNames(event.Recipients), Icon: eventIcon(event).ForFont(s.tokens.NerdFont())},
			{Text: eventType(event.Kind), Role: ui.ColorMuted},
			{Text: body},
			{Text: ui.RelativeAge(event.CreatedAt, time.Now()), Role: ui.ColorMuted},
		},
	}
}

// senderName is who wrote a message. A command is called by its handle: the
// icon and the type say already that it is one.
func senderName(event collaboration.Event) string {
	if event.Kind == collaboration.EventCommandOutcome {
		return strings.TrimPrefix(event.SenderName, "Background command ")
	}
	return event.SenderName
}

func recipientNames(recipients []collaboration.Recipient) string {
	names := make([]string, 0, len(recipients))
	for _, recipient := range recipients {
		name := recipient.Name
		if name == "" {
			name = recipient.ID
		}
		names = append(names, name)
	}
	return strings.Join(names, ", ")
}

func eventKindLabel(kind collaboration.EventKind) string {
	switch kind {
	case collaboration.EventWorkRequest:
		return "Work request"
	case collaboration.EventWorkRevision:
		return "Work revision"
	case collaboration.EventRequestDisposition:
		return "Request response"
	case collaboration.EventReportPublished:
		return "Report"
	case collaboration.EventRunOutcome:
		return "Run outcome"
	case collaboration.EventLifecycleControl:
		return "Control"
	case collaboration.EventControlOutcome:
		return "Control outcome"
	case collaboration.EventCommandOutcome:
		return "Command outcome"
	case collaboration.EventPeerReply:
		return "Reply"
	default:
		return plainMessage
	}
}

const plainMessage = "Message"

// eventType is the kind of a message in a list: empty for an ordinary one.
func eventType(kind collaboration.EventKind) string {
	if label := eventKindLabel(kind); label != plainMessage {
		return label
	}
	return ""
}

// eventIcon tells who or what wrote a message: a person, an agent, a command or
// Crude itself. A report is a document.
func eventIcon(event collaboration.Event) ui.ActionIcon {
	switch {
	case event.Kind == collaboration.EventReportPublished:
		return ui.OpenFileIcon
	case event.Kind == collaboration.EventCommandOutcome:
		return ui.ActionIcon{Nerd: ui.TerminalIcon.Nerd}
	case event.Origin == collaboration.OriginHuman:
		return ui.PersonIcon
	case event.Origin == collaboration.OriginRuntime:
		return ui.InfoIcon
	}
	return ui.AgentIcon
}

// eventText is a message of an open thread, to read.
func eventText(event collaboration.Event) string {
	return fmt.Sprintf("%s → %s\n%s · %s\n\n%s", event.SenderName, recipientNames(event.Recipients),
		eventKindLabel(event.Kind), event.CreatedAt.Local().Format("Jan 2, 15:04"), strings.TrimSpace(event.Body))
}

// participantState says in plain words whether an agent can answer and what
// it does now.
func participantState(p workspace.BoardParticipant) (state, work string) {
	state, work = "Ready", "No task"
	switch {
	case p.State == collaboration.AgentClosed:
		state = "Closed"
	case p.State == collaboration.AgentSuspended:
		state = "Paused"
	case p.Presence == collaboration.RuntimeOffline:
		state = "Offline"
	case p.Presence == collaboration.RuntimeUnresponsive:
		state = "Does not respond"
	}
	if p.CurrentRunID != "" {
		work = "Works on a task"
	}
	return state, work
}

// Children returns the components that the screen shows.
func (s *Screen) Children() []ui.Component {
	if s.Bounds().Empty() {
		return nil
	}
	if s.actionsMenu {
		return visibleChildren(s.tabs, s.narrowActions)
	}
	candidates := []ui.Component{s.tabs, s.filter, s.actionComponent()}
	if s.thread != "" {
		candidates = append(candidates, s.detail)
	} else if _, empty := s.emptyState(); !empty {
		candidates = append(candidates, s.table, s.scroll)
	}
	return visibleChildren(candidates...)
}

func visibleChildren(candidates ...ui.Component) []ui.Component {
	children := make([]ui.Component, 0, len(candidates))
	for _, child := range candidates {
		if child != nil && !child.Bounds().Empty() {
			children = append(children, child)
		}
	}
	return children
}

// PreferredFocus starts keyboard navigation at the Board's own tabs.
func (s *Screen) PreferredFocus() ui.ComponentID { return s.tabs.ID() }

// FocusOrder lets Tab leave the last visible Board control for Workspace.
func (s *Screen) FocusOrder() []ui.ComponentID {
	var ids []ui.ComponentID
	for _, control := range s.Children() {
		if control != s.scroll {
			ids = append(ids, control.ID())
		}
	}
	return ids
}

// Measure reports the whole constraint box as the size of the screen.
func (s *Screen) Measure(_ ui.LayoutContext, constraints ui.Constraints) ui.Size {
	return constraints.ClampSize(ui.Size{W: constraints.MaxW, H: constraints.MaxH})
}

// Layout places the header, filter, actions and content in the given rect.
func (s *Screen) Layout(ctx ui.LayoutContext, rect ui.Rect) {
	s.SetBounds(rect)
	width, height := max(0, rect.W), max(0, rect.H)
	s.setPhone(ctx.Phone())
	if s.phone {
		s.layoutPhone(ctx, width, height)
		return
	}
	headerW := max(0, width-s.dockHeaderInset)
	marked := s.table.Marks().Count()
	if s.thread != "" || s.actionsMenu {
		marked = 0
	}
	barWidth := s.bar.Measure(ctx, ui.Loose(1000, 1)).W
	canShare := height > ui.StripHeight+2
	gap := 2
	if len(s.actionSpecs) == 0 {
		barWidth, gap = 0, 0
	}
	fullActions := canShare && (width >= barWidth+14 || gap == 0)
	moreWidth := s.overflowActions.Measure(ctx, ui.Loose(1000, 1)).W
	s.moreActions = canShare && !fullActions && width >= moreWidth+6
	shared := fullActions || s.moreActions
	if s.moreActions {
		barWidth = moreWidth
	}
	s.compactActions = !shared && barWidth > width
	barH := 0
	if !shared && marked == 0 && len(s.actionSpecs) > 0 {
		barH = 1
		if s.compactActions {
			barH = len(s.actionSpecs)
		}
		barH = min(barH, height)
	}
	footerY := height - barH
	s.statusY = max(0, footerY-1)
	air := 0
	if s.statusY > 12 {
		air = 1 // the last row does not touch the line of facts
	}
	filterY := min(ui.StripHeight, s.statusY)
	s.selection.Layout(ctx, ui.Rect{})
	if marked > 0 {
		s.bar.Layout(ctx, ui.Rect{})
		s.overflowActions.Layout(ctx, ui.Rect{})
		s.narrowActions.Layout(ctx, ui.Rect{})
		row := ui.Rect{Y: filterY, W: width, H: min(1, height-filterY)}
		row.W = s.selection.LayoutSelection(ctx, row, 0, marked)
		s.filter.Layout(ctx, row)
	} else if shared {
		filterW := max(0, width-barWidth-gap)
		s.bar.SetAlignEnd(false)
		actions := ui.Rect{X: filterW + gap, Y: filterY, W: barWidth, H: min(1, height-filterY)}
		if s.moreActions {
			s.overflowActions.Layout(ctx, actions)
			s.bar.Layout(ctx, ui.Rect{})
		} else {
			s.overflowActions.Layout(ctx, ui.Rect{})
			s.bar.Layout(ctx, actions)
		}
		s.narrowActions.Layout(ctx, ui.Rect{})
		s.filter.Layout(ctx, ui.Rect{Y: filterY, W: filterW, H: min(1, height-filterY)})
	} else {
		s.overflowActions.Layout(ctx, ui.Rect{})
		s.bar.Layout(ctx, ui.Rect{Y: footerY, W: width, H: barH})
		s.narrowActions.Layout(ctx, ui.Rect{Y: footerY, W: width, H: barH})
		s.filter.Layout(ctx, ui.Rect{Y: filterY, W: width, H: min(1, height-filterY)})
	}
	s.tabs.SetRuleBleed(ctx.DockRule(width))
	s.tabs.Layout(ctx, ui.Rect{W: headerW, H: min(ui.StripHeight, height)})
	bodyY := min(filterY+1, s.statusY)
	s.rule = ui.Rect{}
	if s.statusY-bodyY >= 6 {
		// The line below a search field, as on the other pages of the panel.
		offset, length := ctx.DockRule(width)
		s.rule = ui.Rect{X: -offset, Y: bodyY, W: length, H: 1}
		bodyY++
	}
	body := ui.Rect{Y: bodyY, W: width, H: max(0, s.statusY-air-bodyY)}
	s.detail.Layout(ctx, body)
	s.table.Layout(ctx, s.scroll.LayoutRight(ctx, body, 1))
	if s.actionsMenu {
		s.narrowActions.Layout(ctx, ui.Rect{
			Y: min(ui.StripHeight, height), W: width,
			H: max(0, s.statusY-ui.StripHeight),
		})
	}
}

// summary keeps complete counts and omits the hint if it does not fit.
func (s *Screen) summary(width int) string {
	var parts []string
	if n := s.snapshot.Unread; n > 0 {
		parts = append(parts, fmt.Sprintf("%d unread", n))
	}
	if n := len(s.snapshot.Participants); n == 1 {
		parts = append(parts, "1 agent")
	} else if n > 1 {
		parts = append(parts, fmt.Sprintf("%d agents", n))
	}
	const hint = "Agents receive messages automatically."
	if len(parts) == 0 {
		return hint
	}
	text := strings.Join(parts, " · ")
	if full := text + " · " + hint; rendering.VisibleWidth(full) <= width {
		return full
	}
	return text
}

// Paint fills the screen background and draws its status line.
func (s *Screen) Paint(buffer *surface.CellBuffer, originX, originY int, _ ui.PaintContext) {
	rect := s.Bounds()
	ui.FillRect(buffer, originX, originY, rect, cell.BlankCell(s.tokens.Color(ui.ColorBg)))
	if !s.rule.Empty() && !s.phone && !s.actionsMenu {
		ui.PaintPageRule(buffer, originX+rect.X, originY+rect.Y, s.rule, s.tokens)
	}
	text, role := s.status(rect.W)
	state, empty := s.emptyState()
	if empty && !s.actionsMenu {
		at := ui.Rect{X: rect.X, Y: rect.Y + s.statusY, W: rect.W, H: rect.H - s.statusY}
		if !s.phone {
			// Below the search field, without the header of a table that has no rows.
			top := s.filter.Bounds().Y + s.filter.Bounds().H + s.rule.H
			at.Y, at.H = rect.Y+top, max(0, s.statusY-top)
		}
		state.Paint(buffer, originX, originY, at, s.tokens, s.tokens.Color(ui.ColorBg), s.phone)
	}
	if s.phone {
		if empty {
			return
		}
		for i, line := range s.phoneStatus(rect.W) {
			if s.statusY+i < rect.H {
				buffer.WriteString(originX+rect.X, originY+rect.Y+s.statusY+i, line, s.tokens.Color(role), s.tokens.Color(ui.ColorBg), 0)
			}
		}
		return
	}
	if rect.W > 0 && rect.H > 0 && (s.statusY > 0 || s.dockHeaderInset == 0) {
		buffer.WriteString(originX+rect.X, originY+rect.Y+s.statusY,
			rendering.TruncateVisual(text, rect.W, "…"),
			s.tokens.Color(role), s.tokens.Color(ui.ColorBg), 0)
	}
}

// status is the line about the Board: its counts, or what needs attention.
func (s *Screen) status(width int) (string, ui.SemanticColor) {
	text := s.summary(width)
	role := ui.ColorMuted
	if s.loading {
		text = "Loading messages…"
	}
	if s.errorText != "" {
		text = s.errorText
		role = ui.ColorError
	}
	if s.statusStale && s.errorText == "" {
		text = "Board is not up to date. Crude checks it again when it changes."
		role = ui.ColorWarning
	}
	return text, role
}

// Handle closes the action menu or leaves a thread when the user presses Escape.
func (s *Screen) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	if event.IsKey() && event.Key.Code == tea.KeyF10 && event.Key.Mod.Contains(tea.ModShift) && s.thread == "" {
		if row, ok := s.table.Selected(); ok {
			return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return RowMenuMsg{Target: s, ID: row.ID} }}
		}
	}

	if event.IsKey() && event.Key.Code == tea.KeyEsc && !s.selection.Bounds().Empty() {
		return s.table.Marks().ClearSelection(s.table.ID())
	}
	if event.IsKey() && event.Key.Code == tea.KeyEsc && s.actionsMenu {
		return s.HandleAction(ui.EventContext{}, ui.Action{ID: "board.close-menu"})
	}
	if event.IsKey() && event.Key.Code == tea.KeyEsc && s.thread != "" {
		s.thread = ""
		s.updateRows()
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "board.refresh"}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	}
	return ui.EventResult{}
}

// HandleAction opens the action menu, switches tabs and moves focus.
func (s *Screen) HandleAction(ctx ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case ui.SelectionClear:
		return s.table.Marks().ClearSelection(s.table.ID())
	case ui.SelectionCopy:
		return ui.EventResult{Handled: true, Cmd: ctx.CopyText(CopyRows(s.table.MarkedRows()))}
	case "board.row-menu":
		row, _ := action.Payload.(ui.TableRow)
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return RowMenuMsg{Target: s, ID: row.ID} }}
	case "board.menu":
		s.actionsMenu = true
		s.updateRows()
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: s.narrowActions.ID()}, Invalidate: ui.InvalidateLayout | ui.InvalidateFocus | ui.InvalidatePaint}
	case "board.close-menu":
		s.actionsMenu = false
		s.updateRows()
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: s.filter.ID()}, Invalidate: ui.InvalidateLayout | ui.InvalidateFocus | ui.InvalidatePaint}
	case "tabs.enter":
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: s.filter.ID()}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "tabs.activate":
		mode, _ := action.Payload.(string)
		if mode == "threads" || mode == "agents" || mode == "reports" {
			s.actionsMenu = false
			s.table.Marks().Clear()
			s.page = mode
			s.thread = ""
			s.tabs.SetItems([]ui.TabItem{
				{ID: "threads", Label: "Threads"},
				{ID: "agents", Label: "Agents"},
				{ID: "reports", Label: "Reports"},
			}, s.page)
			s.updateRows()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
		}
	case "board.action":
		if selected, ok := s.narrowActions.Selected(); ok {
			return s.HandleAction(ui.EventContext{}, ui.Action{ID: selected.ID})
		}
	case "form.changed":
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "board.refresh"}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	case "board.inspect":
		if selected, ok := s.table.Selected(); ok {
			if event, ok := selected.Payload.(collaboration.Event); ok {
				s.thread = event.ThreadID
				return ui.EventResult{Handled: true, Action: &ui.Action{ID: "board.refresh"}}
			}
			if participant, ok := selected.Payload.(workspace.BoardParticipant); ok && s.phone {
				s.detail.SetValue(phoneParticipant(participant))
				s.thread = "agent"
				s.updateRows()
			} else if ok {
				s.detail.SetValue(participantText(participant))
				s.thread = "agent"
				s.updateRows()
			}
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	case "board.back":
		s.thread = ""
		s.updateRows()
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "board.refresh"}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	}
	if strings.HasPrefix(action.ID, "board.") {
		return ui.EventResult{Handled: true, Action: &action}
	}
	return ui.EventResult{}
}

func (s *Screen) actionComponent() ui.Component {
	if !s.selection.Bounds().Empty() {
		return s.selection
	}
	if s.moreActions {
		return s.overflowActions
	}
	if s.compactActions {
		return s.narrowActions
	}
	return s.bar
}

// Semantics describes the screen to accessibility tools.
func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Workspace collaboration", Value: s.snapshot.WorkspaceID}
}

// RowMenuMsg identifies the Board row for a keyboard context menu.
type RowMenuMsg struct {
	Target *Screen
	ID     string
}

// RowMenuAt maps a table-local row to its original Board resource.
func (s *Screen) RowMenuAt(y int) (RowMenuMsg, bool) {
	if s.thread != "" || s.actionsMenu {
		return RowMenuMsg{}, false
	}
	row, ok := s.table.ItemAtRow(y)
	return RowMenuMsg{Target: s, ID: row.ID}, ok
}

// CopyRows formats the same cells for the selection bar and the row menu.
func CopyRows(rows []ui.TableRow) string {
	var lines []string
	for _, row := range rows {
		var cells []string
		for _, cell := range row.Cells {
			cells = append(cells, cell.Text)
		}
		lines = append(lines, strings.Join(cells, "\t"))
	}
	return strings.Join(lines, "\n")
}

// RowTable returns the mounted collection used to locate visible row menus.
func (s *Screen) RowTable() *ui.Table { return s.table }

// OpenRow resolves its identity again before using the normal inspection path.
func (s *Screen) OpenRow(id string) ui.EventResult {
	if s.thread != "" || s.actionsMenu {
		return ui.EventResult{}
	}
	for i, row := range s.table.Rows() {
		if row.ID == id {
			s.table.SelectIndex(i)
			return s.HandleAction(ui.EventContext{}, ui.Action{ID: "board.inspect"})
		}
	}
	return ui.EventResult{}
}

// participantText is the page of an agent: what it does, then the identities
// that other tools name it by.
func participantText(p workspace.BoardParticipant) string {
	state, work := participantState(p)
	var text strings.Builder
	fmt.Fprintf(&text, "%s\n%s · %s\n", p.Name, state, work)
	for _, line := range []struct{ name, value string }{
		{"Agent", p.ID}, {"Session", p.SessionID}, {"Started by", p.ParentID}, {"Run", p.CurrentRunID},
	} {
		if line.value != "" {
			fmt.Fprintf(&text, "\n%s: %s", line.name, line.value)
		}
	}
	return text.String()
}
