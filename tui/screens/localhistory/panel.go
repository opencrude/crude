package localhistory

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/gitdiff"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace/localhistory"
)

// Panel is the Local History tab of the Workspace panel. The timeline lists
// every recorded point with what changed and who changed it; the filter
// shows one agent's exact file edits instead. The selected row's diff shows
// beside the list. Every restore opens the restore preview first; the panel
// itself never changes files.
type Panel struct {
	ui.Base
	tokens *ui.TokenSet
	mode   Mode

	events      *ui.List
	eventsBox   *selectList
	eventsBar   *ui.ScrollbarControl
	timeline    []localhistory.Event
	path        string
	summary     string
	loading     bool
	loadErr     string
	names       map[string]string
	undo        *ui.Button
	restore     *ui.Button
	showAll     *ui.Button
	kept        *ui.Button
	safetyShown bool

	receiptTarget   localhistory.AgentReceiptQuery
	receipts        *ui.List
	receiptsBox     *selectList
	receiptsBar     *ui.ScrollbarControl
	agent           AgentRef
	coverage        string
	receiptsAfter   int64
	receiptsLoading bool
	receiptsErr     string
	filter          *ui.Button
	selection       *ui.ActionBar
	undoAgent       *ui.Button
	back            *ui.Button
	activity        []float64 // changes per day, oldest first
	pendingMessage  [2]string // session and message to select when they arrive

	split          *ui.SplitModel
	splitter       *ui.SplitDivider
	preview        *gitdiff.Document
	more           *ui.Button
	previewKey     string
	previewTitle   string
	previewMeta    string
	previewAfter   string
	previewLoading bool
	previewOnly    bool

	wide          bool
	phone         bool // setPhone
	statusRow     ui.Rect
	headerRow     ui.Rect
	actionRow     ui.Rect
	titleW, metaW int
	focus         func(ui.ComponentID) bool
	focusedID     func() ui.ComponentID
}

// Mode is what the list shows: the timeline or one agent's file edits.
type Mode string

// The panel's modes.
const (
	ModeTimeline Mode = "timeline"
	ModeAgent    Mode = "agent"
)

// AgentRef names the agent whose edits the list shows in ModeAgent.
type AgentRef struct {
	SessionID        string
	AgentID          string
	RunID, MessageID string
	Name             string
}

// Component IDs of the panel and its controls, for focus and tests.
const (
	PanelID         ui.ComponentID = "history-panel"
	EventsID        ui.ComponentID = "history-panel/events"
	ReceiptsID      ui.ComponentID = "history-panel/receipts"
	PanelPreviewID  ui.ComponentID = "history-panel/preview"
	PanelDividerID  ui.ComponentID = "history-panel/divider"
	UndoButtonID    ui.ComponentID = "history-panel/undo"
	RestoreButtonID ui.ComponentID = "history-panel/restore"
	ShowAllID       ui.ComponentID = "history-panel/show-all"
	KeptID          ui.ComponentID = "history-panel/kept"
	FilterID        ui.ComponentID = "history-panel/filter"
	UndoAgentID     ui.ComponentID = "history-panel/undo-agent"
	MoreFilesID     ui.ComponentID = "history-panel/more-files"
)

// Panel intents. The viewmodel reads and plans off the UI goroutine.
const (
	// ActionSelectEvent asks for one point's files (payload localhistory.EventQuery).
	ActionSelectEvent = "historypanel.select-event"
	// ActionUndoEvent previews reversing one point's changes (payload localhistory.Event).
	ActionUndoEvent = "historypanel.undo-event"
	// ActionRestoreEvent previews restoring the files, or the filtered path,
	// to one point (payload EventRestore).
	ActionRestoreEvent = "historypanel.restore-event"
	ActionShowAll      = "historypanel.show-all"
	ActionKept         = "historypanel.kept"
	ActionRefresh      = "historypanel.refresh"
	// ActionSelectReceipt reads one receipt's versions (payload localhistory.AgentReceiptQuery).
	ActionSelectReceipt = "historypanel.select-receipt"
	// ActionMoreReceipts reads the next page (payload localhistory.AgentReceiptQuery).
	ActionMoreReceipts = "historypanel.more-receipts"
	// ActionFilter asks the owner for the filter menu: every change, or
	// one agent's file edits.
	ActionFilter = "historypanel.filter"
	// ActionUndoAgent previews undoing the agent's latest changes (payload AgentRef).
	ActionUndoAgent = "historypanel.undo-agent"

	actionEventMoved   = "historypanel.event-moved"
	actionReceiptMoved = "historypanel.receipt-moved"
	actionOpenPreview  = "historypanel.open-preview"
)

// EventRestore restores Paths, or every file when Paths is empty, to Event.
type EventRestore struct {
	Event localhistory.Event
	Paths []string
}

const panelWideWidth = 96

// ActionRowMenu opens the menu for an exact timeline or receipt row.
const ActionRowMenu = "historypanel.row-menu"

// NewPanel builds the Local History tab showing the timeline.
func NewPanel(tokens *ui.TokenSet) *Panel {
	p := &Panel{Base: ui.NewBase(PanelID), tokens: tokens, mode: ModeTimeline, names: map[string]string{}}
	p.events = ui.NewList(EventsID, tokens)
	p.events.SetMarkStyle(ui.RowChecksBesideText)
	p.events.SetRowActions(ActionRowMenu)
	p.events.SetActivateAction(actionOpenPreview)
	p.events.SetDefaultRowBackground(ui.ColorBg)
	p.events.SetFlushRows(true)
	p.eventsBox = &selectList{owner: p, list: p.events, onMove: func() *ui.Action { return &ui.Action{ID: actionEventMoved} }}
	p.eventsBar = ui.NewScrollbarControl(ui.NewID(EventsID, "scrollbar"), p.events.Scroll(), tokens)
	p.eventsBar.SetSurfaceBackground(ui.ColorBg)
	p.receipts = ui.NewList(ReceiptsID, tokens)
	p.receipts.SetMarkStyle(ui.RowChecksBesideText)
	p.receipts.SetRowActions(ActionRowMenu)
	p.receipts.SetActivateAction(actionOpenPreview)
	p.receipts.SetDefaultRowBackground(ui.ColorBg)
	p.receipts.SetFlushRows(true)
	p.receipts.SetRowPainter(paintReceipt)
	p.receiptsBox = &selectList{owner: p, list: p.receipts, onMove: func() *ui.Action { return &ui.Action{ID: actionReceiptMoved} }}
	p.receiptsBar = ui.NewScrollbarControl(ui.NewID(ReceiptsID, "scrollbar"), p.receipts.Scroll(), tokens)
	p.receiptsBar.SetSurfaceBackground(ui.ColorBg)
	p.undo = ui.NewButton(UndoButtonID, "Undo changes…", ActionUndoEvent)
	p.restore = ui.NewButton(RestoreButtonID, "Restore to here…", ActionRestoreEvent)
	p.showAll = ui.NewButton(ShowAllID, "Show all files", ActionShowAll)
	p.kept = ui.NewButton(KeptID, "Kept for review", ActionKept)
	p.selection = ui.NewSelectionBar(ui.NewID(PanelID, "selection"), tokens)
	p.filter = ui.NewButton(FilterID, "All changes ▾", ActionFilter)
	p.back = ui.NewButton(ui.NewID(PanelID, "back"), "Back", "historypanel.back")
	p.undoAgent = ui.NewButton(UndoAgentID, "Undo latest changes…", ActionUndoAgent)
	p.more = ui.NewButton(MoreFilesID, "More files", ActionSelectEvent)
	for _, button := range p.buttons() {
		button.SetVariant(ui.VariantSecondary)
	}
	p.split = ui.NewSplitModel(ui.Horizontal)
	p.split.SetMinSizes(34, 30)
	p.split.SetFraction(0.4)
	p.split.SetCollapsible(true)
	p.splitter = ui.NewSplitDivider(PanelDividerID, p.split)
	p.splitter.SetColorRole(ui.ColorBorder)
	p.splitter.SetFill(true)
	p.preview = gitdiff.New(PanelPreviewID, tokens)
	p.preview.SetReadOnly(true)
	p.preview.SetEmptyText("Select a change to see its files")
	p.SetTokens(tokens)
	p.loading = true
	p.sync()
	return p
}

func (p *Panel) buttons() []*ui.Button {
	return []*ui.Button{p.filter, p.undo, p.restore, p.showAll, p.kept, p.undoAgent, p.more, p.back}
}

// SetTokens applies a theme to every child.
func (p *Panel) SetTokens(tokens *ui.TokenSet) {
	if tokens == nil {
		return
	}
	p.tokens = tokens
	p.events.SetTokens(tokens)
	p.selection.SetTokens(tokens)
	p.eventsBar.SetTokens(tokens)
	p.receipts.SetTokens(tokens)
	p.receiptsBar.SetTokens(tokens)
	p.splitter.SetTokens(tokens)
	p.preview.SetTokens(tokens)
	for _, button := range p.buttons() {
		button.SetTokens(tokens)
		button.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	}
}

// SetFocusHandler installs the host's focus request and focus query.
func (p *Panel) SetFocusHandler(handler func(ui.ComponentID) bool, focused func() ui.ComponentID) {
	p.focus, p.focusedID = handler, focused
}

func (p *Panel) focusID(id ui.ComponentID) {
	if p.focus != nil {
		p.focus(id)
	}
}

// Mode is what the list shows.
func (p *Panel) Mode() Mode { return p.mode }

// SetMode shows the timeline or the agent's edits.
func (p *Panel) SetMode(mode Mode) {
	if mode == ModeTimeline || mode == ModeAgent {
		p.mode = mode
		p.previewOnly = false
		p.sync()
	}
}

// PreferredFocus is where keyboard focus lands when the panel appears.
func (p *Panel) PreferredFocus() ui.ComponentID {
	if p.previewOnly && !p.wide {
		return PanelPreviewID
	}
	if p.mode == ModeAgent {
		return ReceiptsID
	}
	return EventsID
}

// FocusOrder follows the reading order: the top row, the row actions above
// a narrow list, the list, then the preview heading's actions and the
// preview. Hidden and unavailable buttons are skipped.
func (p *Panel) FocusOrder() []ui.ComponentID {
	var order []ui.ComponentID
	add := func(buttons ...*ui.Button) {
		for _, button := range buttons {
			if !button.Bounds().Empty() && !button.Semantics().Disabled {
				order = append(order, button.ID())
			}
		}
	}
	add(p.filter)
	add(p.viewButtons()...)
	if !p.selection.Bounds().Empty() {
		order = append(order, p.selection.ID())
	}
	if !p.actionRow.Empty() {
		add(p.rowButtons()...)
	}
	if list, _ := p.activeList(); !list.Bounds().Empty() {
		order = append(order, list.ID())
	}
	if !p.headerRow.Empty() {
		add(p.rowButtons()...)
		add(p.more)
	}
	if !p.preview.Bounds().Empty() {
		if id := p.preview.FoldBarID(); id != "" {
			order = append(order, id)
		}
		order = append(order, PanelPreviewID)
	}
	return order
}

// OwnsFocus reports whether id belongs to this panel's tree.
func (p *Panel) OwnsFocus(id ui.ComponentID) bool {
	return id == PanelID || strings.HasPrefix(string(id), string(PanelID)+"/")
}

// Path is the file or folder the Timeline shows, or "" for every file.
func (p *Panel) Path() string { return p.path }

// SetSafetyAvailable shows Kept for review when this shell can read them.
func (p *Panel) SetSafetyAvailable(available bool) { p.safetyShown = available; p.sync() }

// SetAgentNames resolves agent IDs to the names that rows show.
func (p *Panel) SetAgentNames(names map[string]string) {
	p.names = names
	if name := names[p.agent.AgentID]; name != "" && p.agent.Name != name {
		p.agent.Name = name
		p.sync()
	}
	p.syncEvents()
}

// BeginTimeline shows that the Timeline for path is being read.
func (p *Panel) BeginTimeline(path string) {
	if path != p.path {
		p.timeline, p.previewKey = nil, ""
		p.events.SetItems(nil)
		p.preview.SetFiles(nil)
	}
	p.path, p.loading, p.loadErr = path, true, ""
	p.sync()
}

// SetActivity installs the number of recorded changes per day, oldest
// first, for the small chart beside the summary.
func (p *Panel) SetActivity(days []float64) { p.activity = days }

// SetTimeline installs the recorded points, newest first. The selection
// stays on the same point when it is still kept.
func (p *Panel) SetTimeline(path string, events []localhistory.Event, summary string, err string) {
	if path != p.path {
		return
	}
	p.loading, p.loadErr, p.summary = false, err, summary
	if err == "" {
		p.timeline = events
	}
	p.syncEvents()
	p.selectPendingMessage()
	p.sync()
}

// SelectedEvent is the highlighted Timeline point.
func (p *Panel) SelectedEvent() (localhistory.Event, bool) {
	row, ok := p.events.Selected()
	if !ok {
		return localhistory.Event{}, false
	}
	event, ok := row.Payload.(localhistory.Event)
	return event, ok
}

// Events are the timeline points the list holds, newest first.
func (p *Panel) Events() []localhistory.Event { return p.timeline }

// SelectMessage selects the agent turn of messageID once the timeline holds
// it; until then the first matching point to arrive is selected.
func (p *Panel) SelectMessage(sessionID, messageID string) {
	p.pendingMessage = [2]string{sessionID, messageID}
	p.selectPendingMessage()
}

func (p *Panel) selectPendingMessage() {
	if p.pendingMessage[1] == "" {
		return
	}
	for index, event := range p.timeline {
		if event.SessionID == p.pendingMessage[0] && event.MessageID == p.pendingMessage[1] {
			p.events.SelectIndex(index)
			p.pendingMessage = [2]string{}
			return
		}
	}
}

// SelectionAction is the preview read for the highlighted row, or nil when
// the preview already shows it.
func (p *Panel) SelectionAction() *ui.Action {
	if p.Bounds().Empty() && p.previewKey != "" {
		return nil
	}
	return p.selectionAction()
}

// SelectEvent moves the Timeline selection to the point with id.
func (p *Panel) SelectEvent(id string) bool {
	for index, event := range p.timeline {
		if event.ID == id {
			p.events.SelectIndex(index)
			p.sync()
			return true
		}
	}
	return false
}

// PreviewKey names what the preview shows or is reading.
func (p *Panel) PreviewKey() string { return p.previewKey }

// BeginPreview starts a read for key. Only a different point clears the
// visible comparison; more pages retain its heading as well as its files.
func (p *Panel) BeginPreview(key, title, meta string, more bool) {
	if key != p.previewKey {
		p.preview.SetFiles(nil)
		p.previewAfter = ""
	}
	p.previewKey, p.previewLoading = key, true
	if !more {
		p.previewTitle, p.previewMeta = title, meta
		p.previewAfter = ""
	}
	p.preview.SetEmptyText("Reading the changed files…")
	p.sync()
}

// SetPreview shows files for key. after continues a long list.
func (p *Panel) SetPreview(key string, files []gitdiff.File, after string, empty string) {
	if key != p.previewKey {
		return
	}
	p.previewLoading, p.previewAfter = false, after
	p.preview.SetEmptyText(empty)
	p.preview.SetFiles(files)
	p.sync()
}

// PreviewFiles are the files the preview shows, in order.
func (p *Panel) PreviewFiles() []gitdiff.File { return p.preview.Files() }

// PreviewDocument is the shared Git diff document of the preview, so the
// owner can colour the files in view.
func (p *Panel) PreviewDocument() *gitdiff.Document { return p.preview }

// SetPreviewError explains why the preview could not be read.
func (p *Panel) SetPreviewError(key, problem string) {
	if key != p.previewKey {
		return
	}
	p.previewLoading = false
	p.preview.SetFiles(nil)
	p.preview.SetEmptyText(problem + " Select the row again to retry.")
	p.sync()
}

// Agent is the agent the Agent changes tab shows.
func (p *Panel) Agent() AgentRef { return p.agent }

// SetAgent selects whose edits the Agent changes tab lists.
func (p *Panel) SetAgent(agent AgentRef) {
	p.receiptTarget = localhistory.AgentReceiptQuery{}
	if agent != p.agent {
		p.agent = agent
		p.previewOnly = false
		p.previewTitle, p.previewMeta = "", ""
		p.receipts.Marks().Clear()
		p.receipts.SetItems(nil)
		p.receiptsAfter, p.coverage, p.receiptsErr = 0, "", ""
		if p.mode == ModeAgent {
			p.previewKey = ""
			p.preview.SetFiles(nil)
		}
	}
	p.receiptsLoading = agent.AgentID != ""
	p.sync()
}

func agentLabel(agent AgentRef) string {
	if agent.Name != "" {
		return agent.Name
	}
	return "Agent"
}

// Query keeps refresh, paging and preview on the same recorded scope.
func (a AgentRef) Query() localhistory.AgentReceiptQuery {
	return localhistory.AgentReceiptQuery{SessionID: a.SessionID, AgentID: a.AgentID, RunID: a.RunID, MessageID: a.MessageID}
}

func (a AgentRef) turn() bool { return a.RunID != "" || a.MessageID != "" }

// RevealReceipt chooses an exact recorded edit on the next page of this turn.
func (p *Panel) RevealReceipt(q localhistory.AgentReceiptQuery) { p.receiptTarget = q }

// SetReceipts adds one page of the agent's receipts. A query with After
// continues the list; otherwise the list starts again.
func (p *Panel) SetReceipts(q localhistory.AgentReceiptQuery, page localhistory.RunChangePage, err string) {
	if q.SessionID != p.agent.SessionID || q.AgentID != p.agent.AgentID || q.RunID != p.agent.RunID || q.MessageID != p.agent.MessageID {
		return
	}
	p.receiptsLoading, p.receiptsErr = false, err
	if err != "" {
		p.sync()
		return
	}
	p.coverage = page.Coverage
	var rows []ui.ListItem
	if q.After != 0 {
		for _, row := range p.receipts.Items() {
			if row.ID != "more" {
				rows = append(rows, row)
			}
		}
	}
	first := len(rows)
	now := time.Now()
	for _, change := range page.Changes {
		exact := p.agent.Query()
		exact.OperationID, exact.Path = change.OperationID, change.Path
		rows = append(rows, ui.ListItem{ID: change.OperationID + ":" + change.Path, Label: change.Path, FilePath: change.Path,
			Detail: receiptSource(change.Source) + "  " + ui.RelativeAge(time.Unix(0, change.CreatedAt), now), Payload: exact})
	}
	if page.After > 0 {
		next := p.agent.Query()
		next.After = page.After
		rows = append(rows, ui.ListItem{ID: "more", Label: "Show more changes", Command: true, Payload: next})
	}
	p.receiptsAfter = page.After
	p.receipts.SetItemsStable(rows)
	if target := p.receiptTarget; target.Path != "" && q.After == 0 {
		p.receiptTarget = localhistory.AgentReceiptQuery{}
		for i, row := range rows {
			if row.Payload == target {
				p.receipts.SelectIndex(i)
				p.previewOnly = !p.wide
				break
			}
		}
	}
	if p.agent.turn() && q.After == 0 && !p.wide && len(rows) == 1 && page.After == 0 {
		p.previewOnly = true
	}
	if q.After != 0 {
		p.receipts.SelectIndex(first)
	}
	p.sync()
}

// SelectedReceipt is the highlighted receipt, if any.
func (p *Panel) SelectedReceipt() (localhistory.AgentReceiptQuery, bool) {
	row, ok := p.receipts.Selected()
	if !ok || row.ID == "more" {
		return localhistory.AgentReceiptQuery{}, false
	}
	q, ok := row.Payload.(localhistory.AgentReceiptQuery)
	return q, ok
}

func receiptSource(source string) string {
	switch source {
	case "write_file":
		return "wrote"
	case "edit_file", "apply_patch", "multi_edit":
		return "edited"
	case "delete_file":
		return "deleted"
	case "move_file", "rename_file":
		return "moved"
	}
	return "changed"
}

// EventTitle names a point by what happened, in the user's words.
func EventTitle(event localhistory.Event, name func(string) string) string {
	files := countLabel(len(event.Paths), "file")
	switch event.Kind {
	case "after_message":
		var who []string
		for _, id := range event.AgentIDs {
			who = append(who, name(id))
		}
		if len(who) == 0 {
			return "Changed during a turn · " + files
		}
		return strings.Join(who, ", ") + " changed " + files
	case "before_message", "external_change", "reconcile", "automatic":
		return "Changed outside agents · " + files
	case "startup_reconcile":
		return "Changed while Crude was closed · " + files
	case "baseline":
		return "History started"
	case "safety_before_restore":
		return "Before a restore · " + files
	case "after_restore":
		return "Restored " + files
	case "safety":
		if event.Label != "" {
			return event.Label
		}
		return "Kept a copy for safety"
	case "manual":
		if event.Label != "" && event.Label != "Manual snapshot" {
			return event.Label + " · " + files
		}
		return "Saved snapshot · " + files
	}
	if event.Label != "" {
		return event.Label
	}
	return "Changed " + files
}

func (p *Panel) agentName(id string) string {
	if name := p.names[id]; name != "" {
		return name
	}
	return "Agent"
}

func (p *Panel) syncEvents() {
	now := time.Now()
	rows := make([]ui.ListItem, 0, len(p.timeline))
	for _, event := range p.timeline {
		icon, ok := eventIcons[event.Kind]
		if !ok {
			icon = outsideIcon
		}
		row := ui.ListItem{ID: event.ID, Icon: icon.ForFont(p.tokens.NerdFont()), Label: EventTitle(event, p.agentName), Detail: ui.RelativeAge(time.Unix(0, event.CreatedAt), now),
			Tooltip: snapshotTime(time.Unix(0, event.CreatedAt), now), Payload: event}
		if p.phone {
			row = p.phoneEvent(row, event)
		}
		rows = append(rows, row)
	}
	p.events.SetItemsStable(rows)
}

func (p *Panel) sync() {
	chevron, only := " "+ui.DropdownChevron(p.tokens), 0
	p.filter.SetLabel("All changes" + chevron)
	if p.mode == ModeAgent {
		p.filter.SetLabel(agentLabel(p.agent) + "'s edits" + chevron)
		only = 1
	}
	icon := ui.ActionIcon{}
	if p.phone { // a desktop has room for the name of what the list shows
		icon = ui.FilterIcon
	}
	p.filter.SetIcon(icon, only)
	event, selected := p.SelectedEvent()
	p.undo.SetDisabled(!selected || len(event.Paths) == 0 || event.BaseID == "" && event.MessageID == "")
	p.restore.SetDisabled(!selected)
	if p.path != "" {
		p.restore.SetLabel("Restore this version…")
	} else {
		p.restore.SetLabel("Restore to here…")
	}
	if p.phone {
		p.undo.SetLabel("Undo…") // the title above it names the change
	} else {
		p.undo.SetLabel("Undo changes…")
	}
	p.undoAgent.SetDisabled(p.agent.AgentID == "")
	p.more.SetDisabled(p.previewLoading)
}

// viewButtons act on the whole list and sit at the end of the top row.
func (p *Panel) viewButtons() []*ui.Button {
	switch {
	case p.mode == ModeAgent:
		return nil
	case p.path != "":
		return []*ui.Button{p.showAll}
	case p.safetyShown:
		return []*ui.Button{p.kept}
	}
	return nil
}

// rowButtons act on the selected row: they sit in the preview heading, or
// in their own row above the list when the preview is not beside it.
func (p *Panel) rowButtons() []*ui.Button {
	if p.mode == ModeAgent {
		if p.agent.turn() {
			if p.previewOnly && !p.wide && !p.phone {
				return []*ui.Button{p.back}
			}
			return nil
		}
		return []*ui.Button{p.undoAgent}
	}
	return []*ui.Button{p.undo, p.restore}
}

func buttonRowWidth(ctx ui.LayoutContext, buttons []*ui.Button) int {
	width := max(0, len(buttons)-1)
	for _, button := range buttons {
		width += button.Measure(ctx, ui.Loose(30, 1)).W
	}
	return width
}

// placeEnd lays buttons out from the right end of row and returns the width
// left for text. A button that does not fit stays hidden.
func placeEnd(ctx ui.LayoutContext, row ui.Rect, buttons []*ui.Button, keep int) int {
	end := row.X + row.W
	for _, button := range slices.Backward(buttons) {
		w := button.Measure(ctx, ui.Loose(min(row.W, 30), 1)).W
		if end-w < row.X+keep {
			break
		}
		end -= w
		button.Layout(ctx, ui.Rect{X: end, Y: row.Y, W: w, H: 1})
		end--
	}
	return max(0, end-row.X)
}

func (p *Panel) activeList() (*selectList, *ui.ScrollbarControl) {
	if p.mode == ModeAgent {
		return p.receiptsBox, p.receiptsBar
	}
	return p.eventsBox, p.eventsBar
}

// CopyRows formats a timeline or agent selection in display order.
func CopyRows(rows []ui.ListItem) string {
	var lines []string
	for _, row := range rows {
		lines = append(lines, strings.TrimSpace(row.Label+"  "+row.Detail))
	}
	return strings.Join(lines, "\n")
}

// RowList returns the mounted collection for reviewed row actions.
func (p *Panel) RowList() *ui.List { box, _ := p.activeList(); return box.list }

// RowAt returns the history row under the pointer without changing selection.
func (p *Panel) RowAt(x, y int) (ui.ListItem, bool) {
	list, _ := p.activeList()
	bounds := list.Bounds()
	if !bounds.Contains(x, y) {
		return ui.ListItem{}, false
	}
	return list.list.ItemAtRow(y - bounds.Y)
}

// ActivateRow applies the regular panel action to the exact menu row.
func (p *Panel) ActivateRow(id, action string) ui.EventResult {
	list, _ := p.activeList()
	for i, row := range list.list.Items() {
		if row.ID == id {
			list.list.SelectIndex(i)
			p.sync()
			if action == "" {
				action = actionOpenPreview
			}
			return p.HandleAction(ui.EventContext{}, ui.Action{ID: action})
		}
	}
	return ui.EventResult{}
}

// Children lists the laid-out children in paint order.
func (p *Panel) Children() []ui.Component {
	if p.Bounds().Empty() {
		return nil
	}
	var children []ui.Component
	for _, child := range []ui.Component{p.eventsBox, p.eventsBar, p.receiptsBox, p.receiptsBar, p.splitter, p.preview, p.selection} {
		if !child.Bounds().Empty() {
			children = append(children, child)
		}
	}
	for _, button := range p.buttons() {
		if !button.Bounds().Empty() {
			children = append(children, button)
		}
	}
	return children
}

// Measure fills the space the dock gives it.
func (p *Panel) Measure(_ ui.LayoutContext, constraints ui.Constraints) ui.Size {
	return constraints.ClampSize(ui.Size{W: constraints.MaxW, H: constraints.MaxH})
}

// Layout places the top row, the list and the preview beside or instead of
// it.
func (p *Panel) Layout(ctx ui.LayoutContext, bounds ui.Rect) {
	p.SetBounds(bounds)
	width, height := bounds.W, bounds.H
	for _, child := range []ui.Component{p.eventsBox, p.eventsBar, p.receiptsBox, p.receiptsBar, p.splitter, p.preview, p.selection} {
		child.Layout(ctx, ui.Rect{})
	}
	for _, button := range p.buttons() {
		button.Layout(ctx, ui.Rect{})
	}
	// The top row spans the tab: the filter, what the list holds, the
	// activity chart and the list-wide action.
	p.statusRow, p.headerRow, p.actionRow = ui.Rect{}, ui.Rect{}, ui.Rect{}
	p.setPhone(ctx.Phone())
	if p.phone {
		p.layoutPhone(ctx, width, height)
		return
	}
	top := min(1, height)
	marked := p.RowList().Marks().Count()
	if top > 0 && marked > 0 && !p.previewOnly && (width >= panelWideWidth || height < 4) {
		row := ui.Rect{W: width, H: 1}
		left := p.selection.LayoutSelection(ctx, row, 0, marked)
		if w := p.filter.Measure(ctx, ui.Loose(30, 1)).W; w+12 <= left {
			p.filter.Layout(ctx, ui.Rect{W: w, H: 1})
			p.statusRow = ui.Rect{X: w + 1, W: left - w - 1, H: 1}
		} else if left >= 10 {
			p.statusRow = ui.Rect{W: left, H: 1}
		}
	} else if top > 0 {
		w := p.filter.Measure(ctx, ui.Loose(min(width, 30), 1)).W
		p.filter.Layout(ctx, ui.Rect{W: w, H: 1})
		x := min(width, w+1)
		view := p.viewButtons()
		if height >= 5 && width-x < max(12, buttonRowWidth(ctx, view)) {
			x, top = 0, 2
		}
		p.statusRow = ui.Rect{X: x, Y: top - 1, W: width - x, H: 1}
		p.statusRow.W = placeEnd(ctx, p.statusRow, view, 0)
		if p.statusRow.W < 15 && height-top >= 5 {
			p.statusRow = ui.Rect{Y: top, W: width, H: 1}
			top++
		}
	}
	if height-top >= 12 {
		top++ // the bar stands clear of the rows
	}
	bodyH := max(0, height-top)
	inset := 1 // the round ends of the selected row
	if ctx.DockInset > 0 {
		inset = 0 // they stand in the margin of the panel
	}
	p.events.SetInset(inset)
	p.receipts.SetInset(inset)
	p.wide = width >= panelWideWidth && bodyH >= 4
	p.receipts.SetActivateOnClick(!p.wide && p.agent.turn())
	leftW := width
	right := ui.Rect{Y: top, W: width, H: bodyH}
	if p.wide {
		var left ui.Rect
		left, right = p.splitter.LayoutSplit(ctx, right)
		leftW = left.W
	} else if p.previewOnly {
		leftW = 0
	}
	y := top
	if marked > 0 && leftW > 0 && !p.wide && p.selection.Bounds().Empty() && bodyH > 1 {
		// Reuse the narrow action row. Keep the filter and the first checked
		// item in place rather than jumping up to replace the header.
		p.selection.LayoutSelection(ctx, ui.Rect{Y: y, W: leftW, H: 1}, 0, marked)
		y++
	} else if marked == 0 && leftW > 0 && !p.wide && bodyH > 2 && len(p.rowButtons()) > 0 {
		// Wrap whole actions instead of dropping Undo on a narrow panel.
		p.actionRow = ui.Rect{Y: y, W: leftW, H: 1}
		buttons := p.rowButtons()
		if len(buttons) > 1 && bodyH >= 4 && buttonRowWidth(ctx, buttons) > leftW {
			placeEnd(ctx, p.actionRow, buttons[:1], 0)
			p.actionRow.Y++
			buttons = buttons[1:]
		}
		placeEnd(ctx, p.actionRow, buttons, 0)
		y = p.actionRow.Y + 1
	}
	if leftW > 0 {
		list, bar := p.activeList()
		listH := max(0, height-y)
		if p.wide {
			leftW-- // the times do not touch the divider
		}
		list.Layout(ctx, bar.LayoutRight(ctx, ui.Rect{Y: y, W: leftW, H: listH}, 0))
	}
	if (p.wide || p.previewOnly) && right.W > 2 && right.H > 2 {
		// The preview heading: the selected row's title with its actions,
		// then when it happened and More files for a long change.
		// It starts and ends on the columns of the diff's file headers.
		p.headerRow = ui.Rect{X: right.X + 1, Y: right.Y, W: right.W - 1 - ui.ScrollbarWidth - 1, H: 2}
		titleRow, metaRow := p.headerRow, p.headerRow
		titleRow.H, metaRow.Y, metaRow.H = 1, p.headerRow.Y+1, 1
		buttons := p.rowButtons()
		if marked > 0 {
			buttons = nil
		}
		p.titleW = placeEnd(ctx, titleRow, buttons, 16)
		p.metaW = p.headerRow.W
		if p.mode == ModeTimeline && p.previewAfter != "" {
			p.metaW = placeEnd(ctx, metaRow, []*ui.Button{p.more}, 10)
		} else if title := p.headerTitle(); rendering.VisibleWidth(title) > p.titleW {
			// A long title keeps its row: the actions move beside the time
			// when they fit there.
			need := buttonRowWidth(ctx, buttons) + 1
			if meta := rendering.VisibleWidth(p.headerMeta()); len(buttons) > 0 && meta+need <= metaRow.W {
				p.metaW = placeEnd(ctx, metaRow, buttons, meta)
				p.titleW = titleRow.W
			}
		}
		p.preview.Layout(ctx, ui.Rect{X: right.X, Y: right.Y + 2, W: right.W, H: right.H - 2})
	}
}

// Paint fills the panel and draws the top row and the preview heading.
func (p *Panel) Paint(buf *surface.CellBuffer, originX, originY int, _ ui.PaintContext) {
	bounds := p.Bounds()
	bg := p.tokens.Color(ui.ColorBg)
	ui.FillRect(buf, originX, originY, bounds, cell.BlankCell(bg))
	x, y := originX+bounds.X, originY+bounds.Y
	if p.phone {
		p.paintPhone(buf, x, y, bg)
		return
	}
	if row := p.statusRow; row.W > 0 && row.H > 0 {
		text, role := p.statusText()
		if !p.previewOnly || p.wide {
			header := p.RowList().SelectionHeader()
			head, rest := header.Split(row, 0)
			header.Paint(buf, x, y, head, p.tokens)
			row = rest
		}
		textW := row.W
		if spark := len(p.activity); p.selection.Bounds().Empty() && p.mode == ModeTimeline && p.path == "" && spark > 0 && row.W >= rendering.VisibleWidth(text)+spark+4 {
			textW = row.W - spark - 2
			p.paintActivity(buf, x+row.X+row.W-spark, y+row.Y, bg)
		}
		buf.WriteString(x+row.X, y+row.Y, rendering.TruncateVisual(text, textW, "…"), p.tokens.Color(role), bg, 0)
	}
	if row := p.headerRow; row.W > 0 {
		meta, title := p.headerMeta(), p.headerTitle()
		if p.mode == ModeAgent {
			title = rendering.TruncateMiddleVisual(title, p.titleW, "…") // a path: keep the file name
		}
		buf.WriteString(x+row.X, y+row.Y, rendering.TruncateVisual(title, p.titleW, "…"), p.tokens.Color(ui.ColorFg), bg, cell.AttrBold)
		buf.WriteString(x+row.X, y+row.Y+1, rendering.TruncateVisual(meta, p.metaW, "…"), p.tokens.Color(ui.ColorMuted), bg, 0)
	}
}

// paintReceipt draws one recorded edit: the file as Git Changes shows it, then
// what happened and when at the end.
func paintReceipt(buf *surface.CellBuffer, x, y, width int, item ui.ListItem, state ui.ControlState, _ ui.PaintContext, tokens *ui.TokenSet) {
	ink, fill := tokens.ListRowColors(state)
	if state == ui.StateDefault || state == ui.StateDisabled {
		fill = tokens.Color(ui.ColorBg)
	}
	ink, muted := tokens.MenuInk(state, ink)
	attr, iconInk := cell.Attrs(0), cell.NoColor
	switch state {
	case ui.StateFocused:
		attr, iconInk = cell.AttrBold, ink
	case ui.StateSelected:
		attr = cell.AttrBold
	}
	end := x + width
	if detail := rendering.VisibleWidth(item.Detail); detail > 0 && detail+receiptNameCols <= width {
		end -= detail
		buf.WriteString(end, y, item.Detail, muted, fill, 0)
		end -= 2
	}
	if item.FilePath == "" { // Show more changes
		buf.WriteString(x, y, rendering.TruncateVisual(item.Label, end-x, "…"), ink, fill, attr)
		return
	}
	gitdiff.PaintPath(buf, x, y, end, tokens, item.FilePath, ink, iconInk, muted, fill, attr)
}

// receiptNameCols is the least room of a file name beside its detail.
const receiptNameCols = 20

// headerTitle names what the preview shows.
func (p *Panel) headerTitle() string {
	switch {
	case p.previewTitle != "":
		return p.previewTitle
	case p.mode == ModeAgent:
		return "Select an edit to see its diff"
	}
	return "Select a change to see its files"
}

// headerMeta is the line under the title: when it happened, and whether the
// files are still being read.
func (p *Panel) headerMeta() string {
	if p.previewLoading {
		return strings.TrimSpace(p.previewMeta + "  · reading…")
	}
	return p.previewMeta
}

// paintActivity draws changes per day as one row of columns, today last.
func (p *Panel) paintActivity(buf *surface.CellBuffer, x, y int, bg cell.Color) {
	peak := 0.0
	for _, count := range p.activity {
		peak = max(peak, count)
	}
	for i, count := range p.activity {
		glyph, role := ui.ColumnCell(ui.ColumnLevel(count, peak, 1), 0), ui.ColorAccent2
		if glyph == ' ' {
			glyph, role = '·', ui.ColorBorder
		}
		buf.Set(x+i, y, cell.NewCell(glyph, p.tokens.Color(role), bg, 0))
	}
}

// emptyState is what the list shows in place of its rows, once it is read.
func (p *Panel) emptyState() (ui.EmptyState, bool) {
	state := ui.EmptyState{Icon: ui.HistoryIcon}
	switch {
	case len(p.RowList().Items()) > 0 || p.loadErr != "" || p.loading:
		return state, false
	case p.mode == ModeAgent && (p.agent.AgentID == "" || p.receiptsErr != "" || p.receiptsLoading):
		return state, false
	case p.mode == ModeAgent && p.agent.turn():
		state.Title = "No changes remain for this turn"
	case p.mode == ModeAgent:
		state.Title, state.Hint = "No recorded file edits", agentLabel(p.agent)+" did not edit a file in this session."
	case p.path != "":
		state.Title, state.Hint = "No recorded changes", "Crude has no earlier version of "+p.path+"."
	default:
		state.Title, state.Hint = "No changes recorded yet", "Crude records each agent turn and outside change."
	}
	return state, true
}

// statusText states what the list shows, or why it shows nothing.
func (p *Panel) statusText() (string, ui.SemanticColor) {
	if p.mode == ModeAgent {
		switch {
		case p.agent.AgentID == "":
			return "Open an agent to see its file edits.", ui.ColorMuted
		case p.receiptsErr != "":
			return p.receiptsErr, ui.ColorError
		case p.receiptsLoading:
			return "Reading " + agentLabel(p.agent) + "'s file edits…", ui.ColorMuted
		case len(p.receipts.Items()) == 0:
			return agentLabel(p.agent), ui.ColorMuted // emptyState says the rest
		}
		if p.agent.turn() {
			return p.coverage, ui.ColorMuted
		}
		return agentLabel(p.agent) + " · " + p.coverage, ui.ColorMuted
	}
	switch {
	case p.loadErr != "":
		return p.loadErr, ui.ColorError
	case p.loading:
		return "Reading Local History…", ui.ColorMuted
	case len(p.timeline) == 0:
		return "", ui.ColorMuted // emptyState says it
	case p.path != "":
		return "History of " + p.path, ui.ColorFg
	}
	return p.summary, ui.ColorMuted
}

// Handle owns the panel's keyboard shortcuts; children handle the rest.
func (p *Panel) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.Kind == ui.EventMouseClick && !p.phone && (!p.previewOnly || p.wide) {
		header := p.RowList().SelectionHeader()
		head, _ := header.Split(p.statusRow, 0)
		return header.Handle(ctx, evt, head)
	}
	if !evt.IsKey() {
		return ui.EventResult{}
	}
	switch evt.Key.String() {
	case "ctrl+r":
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionRefresh}}
	case "esc":
		if !p.selection.Bounds().Empty() {
			return p.RowList().Marks().ClearSelection(p.PreferredFocus())
		}
		if p.previewOnly {
			p.closePreview()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
		}
	case "[", "]":
		if p.wide {
			side := ui.SplitFirst
			if evt.Key.String() == "]" {
				side = ui.SplitSecond
			}
			p.split.ToggleCollapsed(side)
			if p.split.Collapsed() == ui.SplitFirst {
				p.focusID(PanelPreviewID)
			} else {
				p.focusID(p.PreferredFocus())
			}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
		}
	}
	return ui.EventResult{}
}

// closePreview goes from the preview in place of the list back to the list.
func (p *Panel) closePreview() {
	p.previewOnly = false
	p.focusID(p.PreferredFocus())
}

// selectionAction asks for the preview of the highlighted row.
func (p *Panel) selectionAction() *ui.Action {
	if p.mode == ModeAgent {
		row, ok := p.receipts.Selected()
		if !ok {
			return nil
		}
		q, ok := row.Payload.(localhistory.AgentReceiptQuery)
		if !ok {
			return nil
		}
		if row.ID == "more" {
			return &ui.Action{ID: ActionMoreReceipts, Payload: q}
		}
		if p.previewKey == receiptKey(q) {
			return nil
		}
		return &ui.Action{ID: ActionSelectReceipt, Payload: q}
	}
	event, ok := p.SelectedEvent()
	if !ok || p.previewKey == event.ID {
		return nil
	}
	return &ui.Action{ID: ActionSelectEvent, Payload: localhistory.EventQuery{SnapshotID: event.ID}}
}

// HandleAction turns child actions into panel intents.
func (p *Panel) HandleAction(ctx ui.EventContext, action ui.Action) ui.EventResult {
	result := ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	switch action.ID {
	case ui.SelectionClear:
		return p.RowList().Marks().ClearSelection(p.PreferredFocus())
	case ui.SelectionCopy:
		return ui.EventResult{Handled: true, Cmd: ctx.CopyText(CopyRows(p.RowList().MarkedRows()))}
	case "historypanel.back":
		p.closePreview()
		result.Invalidate |= ui.InvalidateFocus
		return result
	case actionEventMoved, actionReceiptMoved:
		p.sync()
		result.Action = p.selectionAction()
		return result
	case actionOpenPreview:
		if row, ok := p.receipts.Selected(); p.mode == ModeAgent && ok && row.ID == "more" {
			result.Action = p.selectionAction()
			return result
		}
		result.Action = p.selectionAction()
		if !p.wide {
			p.previewOnly = true
		}
		p.focusID(PanelPreviewID)
		result.Invalidate |= ui.InvalidateFocus
		return result
	case ActionUndoEvent:
		if event, ok := p.SelectedEvent(); ok && len(event.Paths) > 0 {
			result.Action = &ui.Action{ID: ActionUndoEvent, Payload: event}
		}
		return result
	case ActionRestoreEvent:
		if event, ok := p.SelectedEvent(); ok {
			restore := EventRestore{Event: event}
			if p.path != "" {
				restore.Paths = []string{p.path}
			}
			result.Action = &ui.Action{ID: ActionRestoreEvent, Payload: restore}
		}
		return result
	case ActionSelectEvent:
		if p.previewAfter != "" && !p.previewLoading {
			result.Action = &ui.Action{ID: ActionSelectEvent, Payload: localhistory.EventQuery{SnapshotID: p.previewKey, After: p.previewAfter}}
		}
		return result
	case ActionUndoAgent:
		if p.agent.AgentID != "" && !p.agent.turn() {
			result.Action = &ui.Action{ID: ActionUndoAgent, Payload: p.agent}
		}
		return result
	case ui.ActionSplitResize:
		if resize, ok := action.Payload.(ui.SplitResize); ok && resize.ID == PanelDividerID {
			return result
		}
		return ui.EventResult{Action: &action}
	}
	if strings.HasPrefix(action.ID, "historypanel.") || action.ID == gitdiff.ActionFile || action.ID == gitdiff.ActionMore {
		result.Action = &action
		return result
	}
	return ui.EventResult{Action: &action}
}

// Semantics describes the panel for assistive and control surfaces.
func (p *Panel) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Local History", Description: fmt.Sprintf("%d recorded changes", len(p.timeline))}
}

func receiptKey(q localhistory.AgentReceiptQuery) string {
	return "receipt:" + q.RunID + ":" + q.MessageID + ":" + q.OperationID + ":" + q.Path
}

// ReceiptKey is the preview key of one receipt.
func ReceiptKey(q localhistory.AgentReceiptQuery) string { return receiptKey(q) }

var _ ui.Component = (*Panel)(nil)
var _ ui.Parent = (*Panel)(nil)
var _ ui.ActionHandler = (*Panel)(nil)

// selectList wraps a ui.List so keyboard and pointer movement can request a
// preview, as the Git History list does.
type selectList struct {
	list   *ui.List
	onMove func() *ui.Action
	owner  *Panel // paints its emptyState in place of the rows
}

func (box *selectList) ID() ui.ComponentID                     { return box.list.ID() }
func (box *selectList) Bounds() ui.Rect                        { return box.list.Bounds() }
func (box *selectList) SetBounds(r ui.Rect)                    { box.list.SetBounds(r) }
func (box *selectList) Layout(ctx ui.LayoutContext, r ui.Rect) { box.list.Layout(ctx, r) }
func (box *selectList) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return box.list.Measure(ctx, cs)
}
func (box *selectList) Paint(buf *surface.CellBuffer, originX, originY int, ctx ui.PaintContext) {
	box.list.Paint(buf, originX, originY, ctx)
	if state, empty := box.owner.emptyState(); empty {
		tokens := box.owner.tokens
		state.Paint(buf, originX, originY, box.Bounds(), tokens, tokens.Color(ui.ColorBg), box.owner.phone)
	}
}
func (box *selectList) Semantics() ui.Semantics { return box.list.Semantics() }

func (box *selectList) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	before := box.list.SelectedIndex()
	result := box.list.Handle(ctx, evt)
	if box.onMove == nil || box.list.SelectedIndex() == before || evt.IsKey() && evt.Key.Code == tea.KeyEnter {
		return result
	}
	if action := box.onMove(); action != nil && result.Action == nil {
		result.Action = action
		result.Handled = true
	}
	return result
}
