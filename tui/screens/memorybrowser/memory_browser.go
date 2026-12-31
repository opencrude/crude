package memorybrowser

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/memory"
	"crude/agent/prompthistory"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/tools"
	"crude/tui/ui"
)

const (
	ScreenID     ui.ComponentID = "memorybrowser"
	TitleID      ui.ComponentID = "memorybrowser/title"
	TabsID       ui.ComponentID = "memorybrowser/tabs"
	SearchID     ui.ComponentID = "memorybrowser/search"
	ListID       ui.ComponentID = "memorybrowser/list"
	ScrollbarID  ui.ComponentID = "memorybrowser/scrollbar"
	StatusID     ui.ComponentID = "memorybrowser/status"
	DetailID     ui.ComponentID = "memorybrowser/detail"
	FormID       ui.ComponentID = "memorybrowser/correction"
	FormScrollID ui.ComponentID = "memorybrowser/correction-scroll"
	ActionsID    ui.ComponentID = "memorybrowser/actions"
	ActionListID ui.ComponentID = "memorybrowser/action-list"
	BrowseMoreID ui.ComponentID = "memorybrowser/browse-more"
)

const pageBrowseActions = "browse-actions"

type Screen struct {
	lastQuery    string
	paths        *rendering.ProjectPaths
	readerSource string
	ui.Base
	th               *theme.Theme
	tokens           *ui.TokenSet
	mode             string
	page             string
	open             bool
	epoch            uint64
	searchSequence   uint64
	detailSequence   uint64
	mutationSequence uint64
	mutationIntent   MutationMsg
	loading          bool
	detailLoading    bool
	mutating         bool
	searchError      error
	detailError      error
	mutationError    error
	records          []memory.ScoredRecord
	episodes         []memory.Episode
	detail           DetailData
	draft            *memory.Record
	deletePreview    *DetailData
	deleteReview     *ui.BatchReview[deleteItem]
	returnPage       string
	discardArmed     bool
	notice           string
	actionSpecs      []ui.ActionBarButton
	compactActions   bool
	dockHeaderInset  int
	browseOverflow   bool
	phone            bool // setPhone
	title            *ui.Label
	tabs             *ui.Tabs
	search           *searchField
	list             *browserList
	prompts          *promptTable
	scrollbar        *ui.ScrollbarControl
	status           *ui.Label
	selectionRow     ui.Rect
	rule             ui.Rect // the line below the search field
	emptyRect        ui.Rect // the place of emptyState
	reader           *readingArea
	form             *ui.Form
	formModel        *ui.FormModel
	formScroll       *ui.ScrollbarControl
	actions          *ui.ActionBar
	actionList       *ui.List
	browseMore       *ui.Button
	focus            func(ui.ComponentID)
	clipboardCopy    func(string) tea.Cmd
}

func New(th *theme.Theme) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	s := &Screen{Base: ui.NewBase(ScreenID), th: th, tokens: tokens, mode: ModeKnowledge, page: pageBrowse, clipboardCopy: rendering.CopyToClipboardCmd}
	s.title = ui.NewLabel(TitleID, "Workspace Memory", th)
	s.tabs = ui.NewTabs(TabsID, tokens)
	s.tabs.SetChrome(ui.TabsShell)
	s.tabs.SetNested(true)
	s.tabs.SetItems(memoryTabs(), s.mode)

	field := ui.NewFilterField(SearchID, tokens)
	field.SetPrompt(ui.SearchGlyphEnd(tokens))
	field.SetPromptPlacement(ui.PromptEnd)
	field.SetPlaceholder("Search workspace knowledge")
	field.SetSubmitAction("")
	s.search = &searchField{Base: ui.NewBase(SearchID), field: field, owner: s}

	list := ui.NewList(ui.NewID(ListID, "control"), tokens)
	list.SetActivateAction("memorybrowser.activate")
	list.SetMarkStyle(ui.RowChecksBesideText)
	list.SetRowActions("memorybrowser.row-menu")
	list.SetDefaultRowBackground(ui.ColorBg)
	list.SetFlushRows(true)
	s.list = &browserList{Base: ui.NewBase(ListID), list: list, owner: s}
	s.prompts = newPromptTable(s, tokens)
	s.scrollbar = ui.NewScrollbarControl(ScrollbarID, list.Scroll(), tokens)
	s.scrollbar.SetSurfaceBackground(ui.ColorBg)
	s.status = ui.NewLabel(StatusID, "", th)
	s.status.SetColorRole(ui.ColorMuted)
	area := ui.NewTextArea(ui.NewID(DetailID, "control"), tokens, true)
	area.SetReadOnly(true)
	area.SetLinks(true)
	area.SetSubmitAction("")
	area.SetBackgroundColor(tokens.Color(ui.ColorBg))
	s.reader = &readingArea{Base: ui.NewBase(DetailID), area: area, owner: s}
	s.actions = ui.NewDockedActionBar(ActionsID, tokens)
	s.actions.SetBubbleTab(true)
	s.actions.SetCancelAction("memorybrowser.back")
	s.actionList = ui.NewList(ActionListID, tokens)
	s.actionList.SetFlushRows(true)
	s.actionList.SetDefaultRowBackground(ui.ColorBg)
	s.actionList.SetActivateAction("memorybrowser.action")
	s.actionList.SetActivateOnClick(true)
	s.browseMore = ui.NewButton(BrowseMoreID, "More", "memorybrowser.browse-actions")
	s.browseMore.SetTokens(tokens)
	s.browseMore.SetVariant(ui.VariantSecondary)
	s.browseMore.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	s.syncActions()
	return s
}

func (s *Screen) Open() tea.Cmd {
	if !s.open {
		s.open = true
		s.epoch++
	}
	return s.Refresh()
}

func (s *Screen) Close() {
	if s.mutating {
		s.mutationError = errors.New("panel hidden while saving; reload the revision before retrying")
	}
	s.marks().Clear()
	s.open = false
	s.epoch++
	s.loading, s.detailLoading, s.mutating = false, false, false
	s.freezeCorrection(false)
	s.syncActions()
	s.syncStatus()
}

func (s *Screen) IsOpen() bool { return s.open }

func (s *Screen) SetDockHeaderInset(width int) { s.dockHeaderInset = max(0, width) }
func (s *Screen) Epoch() uint64                { return s.epoch }
func (s *Screen) Query() string                { return s.search.field.Value() }
func (s *Screen) Mode() string                 { return s.mode }
func (s *Screen) SearchError() error           { return s.searchError }
func (s *Screen) MutationError() error         { return s.mutationError }
func (s *Screen) HasDraft() bool               { return s.draft != nil }

func (s *Screen) Refresh() tea.Cmd {
	if !s.open {
		return nil
	}
	s.searchSequence++
	s.loading, s.searchError = true, nil
	s.syncActions()
	s.syncStatus()
	msg := SearchMsg{Target: s, Epoch: s.epoch, Sequence: s.searchSequence, Query: s.Query(), Mode: s.mode}
	if s.mode == ModeKnowledge && strings.TrimSpace(msg.Query) == "" {
		msg.Status = "all"
	}
	return func() tea.Msg { return msg }
}

func (s *Screen) OwnsSearch(msg SearchMsg) bool {
	return s.open && msg.Target == s && msg.Epoch == s.epoch && msg.Sequence == s.searchSequence && msg.Mode == s.mode && msg.Query == s.Query()
}

func (s *Screen) ApplySearch(msg SearchMsg, records []memory.ScoredRecord, episodes []memory.Episode, err error) bool {
	if !s.OwnsSearch(msg) {
		return false
	}
	s.loading, s.searchError = false, err
	if err == nil {
		s.records, s.episodes = records, episodes
		s.syncList()
	}
	s.syncStatus()
	s.syncActions()
	return true
}

func (s *Screen) OwnsDetail(msg DetailMsg) bool {
	return s.open && msg.Target == s && msg.Epoch == s.epoch && msg.Sequence == s.detailSequence && msg.Mode == s.mode && msg.ID == s.detail.ID()
}

func (s *Screen) ApplyDetail(msg DetailMsg, detail DetailData, err error) bool {
	if !s.OwnsDetail(msg) {
		return false
	}
	s.detailLoading, s.detailError = false, err
	if err == nil {
		s.detail = detail
		if s.page == pageDetail {
			s.setReader(detailText(detail))
		}
		if s.draft != nil && !s.formModel.AnyDirty() && detail.Record.Revision != s.draft.Revision && editable(detail.Record) {
			s.loadEditor(detail.Record)
		}
	}
	s.syncActions()
	s.syncStatus()
	return true
}

func (s *Screen) OwnsMutation(msg MutationMsg) bool {
	intent := s.mutationIntent
	return s.open && s.mutating && msg.Target == s && msg.Epoch == s.epoch && msg.Sequence == s.mutationSequence && msg.ID == intent.ID && msg.Kind == intent.Kind && msg.ExpectedRevision == intent.ExpectedRevision && msg.Pinned == intent.Pinned && slices.Equal(msg.Targets, intent.Targets)
}

func (s *Screen) ApplyMutation(msg MutationMsg, record memory.Record, err error) bool {
	if !s.OwnsMutation(msg) {
		return false
	}
	s.mutating, s.mutationError = false, err
	s.freezeCorrection(false)
	if err == nil {
		switch msg.Kind {
		case MutationDelete, MutationDeleteEpisode, MutationDeletePrompt:
			if msg.Kind == MutationDeletePrompt {
				rows := slices.DeleteFunc(slices.Clone(s.prompts.Rows()), func(row ui.TableRow) bool { return msg.Removes(row.ID) })
				s.prompts.SetRows(rows)
			}
			s.marks().Clear()
			s.deleteReview = nil
			s.notice = "Deleted."
			s.detail, s.draft, s.deletePreview = DetailData{}, nil, nil
			s.showPage(pageBrowse)
		case MutationCorrect:
			s.detail.Record = record
			s.loadEditor(record)
			s.notice = fmt.Sprintf("Saved as revision %d.", record.Revision)
		case MutationPin:
			s.detail.Record = record
			if s.draft != nil {
				s.draft.Revision, s.draft.Pinned = record.Revision, record.Pinned
			}
			s.returnToEditor()
		}
	}
	s.syncActions()
	if err != nil && s.page == pageDelete {
		s.actions.FocusFirst()
		s.actionList.SelectIndex(0)
	}
	s.syncStatus()
	return true
}

func (s *Screen) SetFocusHandler(fn func(ui.ComponentID)) { s.focus = fn }

func (s *Screen) FocusSearch() {
	if s.focus != nil {
		s.focus(SearchID)
	}
}

func (s *Screen) FocusList() {
	if s.focus == nil {
		return
	}
	if !s.hasRows() {
		s.focus(SearchID)
		return
	}
	s.focus(s.collectionID())
}

func (s *Screen) Selected() (memory.ScoredRecord, bool) {
	item, ok := s.list.list.Selected()
	if !ok {
		return memory.ScoredRecord{}, false
	}
	record, ok := item.Payload.(memory.ScoredRecord)
	return record, ok
}

func (s *Screen) syncList() {
	var items []ui.ListItem
	if s.mode == ModeEpisodes {
		for _, episode := range s.episodes {
			items = append(items, s.episodeRow(episode))
		}
	} else {
		for _, record := range s.records {
			items = append(items, s.recordRow(record))
		}
	}
	if s.lastQuery != s.Query() {
		s.lastQuery = s.Query()
		s.list.list.SetItems(items)
		s.list.list.Scroll().ScrollTo(0)
	} else {
		s.list.list.SetItemsStable(items)
	}
}

// episodeRow says what an agent tried, how it went and when. A call without a
// known result says nothing about one.
func (s *Screen) episodeRow(episode memory.Episode) ui.ListItem {
	icon, detail := ui.HistoryIcon, []string{ui.RelativeAge(time.Unix(0, episode.CreatedAt), time.Now())}
	switch episode.Outcome {
	case memory.OutcomeSucceeded:
		icon = ui.ActionIcon{Nerd: ui.SuccessIcon.Nerd}
	case memory.OutcomeFailed, memory.OutcomeCancelled:
		icon = ui.ActionIcon{Nerd: ui.ErrorIcon.Nerd}
		detail = slices.Insert(detail, 0, episode.Outcome)
	}
	return ui.ListItem{ID: episode.ID, Label: tools.CallLabel(episode.Method), Payload: episode, Icon: icon.ForFont(s.tokens.NerdFont()), IconTone: ui.ColorMuted, Detail: strings.Join(detail, " · ")}
}

func (s *Screen) syncStatus() {
	text, role := "", ui.ColorMuted
	deleting := s.mutationIntent.Kind == MutationDelete || s.mutationIntent.Kind == MutationDeleteEpisode || s.mutationIntent.Kind == MutationDeletePrompt
	switch {
	case s.mutating && deleting:
		text = "Deleting…"
	case s.mutating:
		text = "Saving…"
	case s.mutationError != nil && deleting && errors.Is(s.mutationError, memory.ErrRevisionConflict):
		text, role = "This memory changed after you opened it. Open it again, check it, then delete.", ui.ColorError
	case s.mutationError != nil && deleting:
		text, role = "Delete failed: "+s.mutationError.Error(), ui.ColorError
	case s.mutationError != nil && (errors.Is(s.mutationError, memory.ErrRevisionConflict) || errors.Is(s.mutationError, memory.ErrRetired)):
		text, role = "This memory changed in another place. Your text is kept: copy it, go back and open the memory again.", ui.ColorError
	case s.mutationError != nil:
		text, role = "Save failed: "+s.mutationError.Error(), ui.ColorError
	case s.discardArmed && s.phone:
		text, role = "You have unsaved changes. Save them, or go back again to discard them.", ui.ColorWarning
	case s.discardArmed:
		text, role = "You have unsaved changes. Press Esc again to discard them, or Ctrl+S to save.", ui.ColorWarning
	case s.notice != "":
		text = s.notice
	case s.page == pageDetail && s.detailError != nil:
		text, role = "Could not load the history: "+s.detailError.Error(), ui.ColorError
	case s.page == pageDetail && s.detailLoading:
		text = "Loading revisions, evidence and feedback…"
	case s.searchError != nil:
		text, role = "Search failed: "+s.searchError.Error()+" · Retry", ui.ColorError
	case s.loading:
		text = "Loading…"
	case s.page == pageDelete:
		text = "Check the selection below."
		if s.phone {
			text = "" // the question is the page
		}
		if s.deleteReview != nil {
			if pos, n := s.deleteReview.Position(); pos > 0 && pos <= n {
				text = "Crude applies your choices after the last item."
			}
		}
	case s.page == pageEdit && s.phone:
		text = fmt.Sprintf("%s · updated %s", s.detail.Record.Kind, memoryDay(s.detail.Record.UpdatedAt))
	case s.page == pageEdit:
		record := s.detail.Record
		text = fmt.Sprintf("%s · revision %d · updated %s · Ctrl+S save · Esc back", record.Kind, record.Revision, memoryDay(record.UpdatedAt))
	}
	s.status.SetText(text)
	s.status.SetColorRole(role)
}

func (s *Screen) Children() []ui.Component {
	if s.phone {
		var kids []ui.Component
		for _, child := range []ui.Component{s.tabs, s.search, s.status, s.list, s.prompts, s.scrollbar, s.reader, s.actionList, s.actions} {
			if !child.Bounds().Empty() {
				kids = append(kids, child)
			}
		}
		if s.page == pageEdit {
			kids = append(kids, s.form, s.formScroll)
		}
		return kids
	}
	kids := []ui.Component{s.status}
	switch s.page {
	case pageBrowse:
		kids = append(kids, s.tabs, s.search)
		if s.hasRows() {
			if s.mode == ModePrompts {
				kids = append(kids, s.prompts, s.scrollbar)
			} else {
				kids = append(kids, s.list, s.scrollbar)
			}
		}
	case pageEdit:
		kids = append(kids, s.title, s.form, s.formScroll)
	case pageMenu, pageBrowseActions:
		kids = append(kids, s.title, s.actionList)
		return kids
	default:
		kids = append(kids, s.title, s.reader)
	}
	if s.page == pageBrowse && len(s.actionSpecs) == 0 {
		return kids
	}
	if s.page == pageBrowse && s.browseOverflow {
		kids = append(kids, s.browseMore)
	} else if s.compactActions {
		kids = append(kids, s.actionList)
	} else {
		kids = append(kids, s.actions)
	}
	return kids
}

func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	s.title.SetTokens(tokens)
	s.tabs.SetTokens(tokens)
	s.search.SetTokens(tokens)
	s.list.SetTokens(tokens)
	s.prompts.SetTokens(tokens)
	s.scrollbar.SetTokens(tokens)
	s.status.SetTokens(tokens)
	s.reader.area.SetTokens(tokens)
	s.reader.area.SetBackgroundColor(tokens.Color(ui.ColorBg))
	s.actions.SetTokens(tokens)
	s.actionList.SetTokens(tokens)
	s.browseMore.SetTokens(tokens)
	s.browseMore.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	if s.form != nil {
		s.form.SetTokens(tokens)
		s.formScroll.SetTokens(tokens)
	}
	if s.search != nil && s.search.field != nil {
		s.search.field.SetPrompt(ui.SearchGlyphEnd(tokens))
		s.search.field.SetPromptPlacement(ui.PromptEnd)
	}
}

func (s *Screen) SetTheme(th *theme.Theme) {
	if th == nil {
		return
	}
	s.th = th
	s.SetTokens(ui.NewTokenSet(th))
}

func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.selectionRow, s.emptyRect, s.rule = ui.Rect{}, ui.Rect{}, ui.Rect{}
	width, height := max(0, r.W), max(0, r.H)
	s.setPhone(ctx.Phone())
	if s.phone {
		s.layoutPhone(ctx, width, height)
		return
	}
	headerW := max(0, width-s.dockHeaderInset)
	actionWidth := s.actions.Measure(ctx, ui.Loose(1000, 2)).W
	canShare := s.page == pageBrowse && height >= ui.StripHeight+2
	gap := 2
	if len(s.actionSpecs) == 0 {
		actionWidth, gap = 0, 0
	}
	fullActions := canShare && (width >= actionWidth+14 || gap == 0)
	moreWidth := s.browseMore.Measure(ctx, ui.Loose(1000, 1)).W
	s.browseOverflow = canShare && !fullActions && width >= moreWidth+6
	shared := fullActions || s.browseOverflow
	if s.browseOverflow {
		actionWidth = moreWidth
	}
	s.actions.SetShowRule(!shared)
	s.actions.SetAlignEnd(shared)
	s.actions.SetRuleBleed(ctx.DockRule(width))
	s.compactActions = !shared && (actionWidth > width || height < s.actions.PreferredHeight())
	actionHeight := s.actions.PreferredHeight()
	if s.compactActions {
		actionHeight = len(s.actionSpecs)
	}
	if shared {
		actionHeight = 0
	}
	actionHeight = min(actionHeight, height)
	if s.dockHeaderInset > 0 {
		actionHeight = min(actionHeight, max(0, height-1))
	}
	footerY := height - actionHeight
	if shared {
		actions := ui.Rect{X: width - actionWidth, Y: ui.StripHeight, W: actionWidth, H: 1}
		if s.browseOverflow {
			s.browseMore.Layout(ctx, actions)
			s.actions.Layout(ctx, ui.Rect{})
		} else {
			s.browseMore.Layout(ctx, ui.Rect{})
			s.actions.Layout(ctx, actions)
		}
		s.actionList.Layout(ctx, ui.Rect{})
	} else {
		s.browseMore.Layout(ctx, ui.Rect{})
		s.actions.Layout(ctx, ui.Rect{Y: footerY, W: width, H: actionHeight})
		s.actionList.Layout(ctx, ui.Rect{Y: footerY, W: width, H: actionHeight})
	}
	layoutRow := func(component ui.Component, top, rows int) {
		component.Layout(ctx, ui.Rect{Y: min(top, footerY), W: width, H: min(rows, max(0, footerY-top))})
	}
	if s.page == pageBrowse {
		s.tabs.SetRuleFullBleed(true)
		s.tabs.SetRuleBleed(ctx.DockRule(width))
		s.tabs.Layout(ctx, ui.Rect{W: headerW, H: min(ui.StripHeight, footerY)})
		if s.tabs.Bounds().H < ui.StripHeight {
			s.tabs.Layout(ctx, ui.Rect{})
		}
		if shared {
			s.search.Layout(ctx, ui.Rect{Y: ui.StripHeight, W: width - actionWidth - gap, H: 1})
		} else {
			layoutRow(s.search, ui.StripHeight, 1)
		}
		layoutRow(s.status, ui.StripHeight+1, 1)
		if s.mode != ModePrompts && !s.loading && !s.mutating && s.searchError == nil && s.mutationError == nil {
			var status ui.Rect
			s.selectionRow, status = s.list.list.SelectionHeader().Split(s.status.Bounds(), 0)
			s.status.Layout(ctx, status)
		}
		if s.status.Text() == "" && s.selectionRow.Empty() && !s.status.Bounds().Empty() {
			// The row of a message shows the line below a search field at rest.
			offset, length := ctx.DockRule(width)
			s.rule = ui.Rect{X: -offset, Y: s.status.Bounds().Y, W: length, H: 1}
			s.status.Layout(ctx, ui.Rect{})
		}
		bodyY := min(ui.StripHeight+2, footerY)
		bodyH := max(0, footerY-bodyY)
		header := 0
		if s.mode == ModePrompts {
			s.scrollbar.SetScroll(s.prompts.Scroll())
			header = 1
		} else {
			s.scrollbar.SetScroll(s.list.list.Scroll())
		}
		collection := s.scrollbar.LayoutRight(ctx, ui.Rect{Y: bodyY, W: width, H: bodyH}, header)
		if s.mode == ModePrompts {
			s.prompts.Layout(ctx, collection)
		} else {
			s.list.Layout(ctx, collection)
		}
		if !s.hasRows() {
			s.emptyRect = ui.Rect{Y: bodyY, W: width, H: bodyH}
		}
		return
	}
	if s.page == pageMenu || s.page == pageBrowseActions {
		s.title.Layout(ctx, ui.Rect{W: headerW, H: min(1, height)})
		s.status.Layout(ctx, ui.Rect{Y: min(1, height), W: width, H: min(1, max(0, height-1))})
		s.actionList.Layout(ctx, ui.Rect{Y: min(2, height), W: width, H: max(0, height-2)})
		return
	}
	s.title.Layout(ctx, ui.Rect{W: headerW, H: min(1, footerY)})
	layoutRow(s.status, 1, 1)
	bodyY := min(2, footerY)
	body := ui.Rect{Y: bodyY, W: width, H: max(0, footerY-bodyY)}
	if s.page == pageEdit {
		barW := 0
		if s.formScroll.NeededForViewport(body.H) {
			barW = min(ui.ScrollbarWidth, width)
		}
		body.W -= barW
		s.form.Layout(ctx, body)
		s.formScroll.Layout(ctx, ui.Rect{X: body.W, Y: bodyY, W: barW, H: body.H})
	} else {
		s.reader.Layout(ctx, body)
	}
}

func (s *Screen) Paint(buf *surface.CellBuffer, originX, originY int, _ ui.PaintContext) {
	ui.FillRect(buf, originX, originY, s.Bounds(), cell.BlankCell(s.tokens.Color(ui.ColorBg)))
	ui.PaintPageRule(buf, originX+s.Bounds().X, originY+s.Bounds().Y, s.rule, s.tokens)
	if !s.selectionRow.Empty() {
		s.list.list.SelectionHeader().Paint(buf, originX+s.Bounds().X, originY+s.Bounds().Y, s.selectionRow, s.tokens)
	}
	if !s.emptyRect.Empty() {
		r := s.emptyRect
		r.X, r.Y = r.X+s.Bounds().X, r.Y+s.Bounds().Y
		s.emptyState().Paint(buf, originX, originY, r, s.tokens, s.tokens.Color(ui.ColorBg), s.phone)
	}
}

// emptyState is what the collection shows in place of its rows.
func (s *Screen) emptyState() ui.EmptyState {
	state := ui.EmptyState{Icon: ui.MemoryIcon}
	switch {
	case s.searchError != nil:
		state.Title, state.Hint = "Search failed", "Choose Retry to search again."
	case s.loading:
		state.Title = "Loading workspace memory…"
	case strings.TrimSpace(s.Query()) != "":
		state = ui.NoMatches
		state.Hint = fmt.Sprintf("No %s match %q.", s.mode, s.Query())
	case s.mode == ModePrompts:
		state.Title, state.Hint = "No prompts in history", "The prompts you send stay here."
	case s.mode == ModeEpisodes:
		state.Title, state.Hint = "No episodes yet", "Agents keep short notes about finished work here."
	default:
		state.Title, state.Hint = "No saved knowledge yet", "Agents save facts about this workspace here."
	}
	return state
}

// Handle routes screen-level navigation and editing shortcuts.
func (s *Screen) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if !s.selectionRow.Empty() && evt.Kind == ui.EventMouseClick {
		return s.afterRowEvent(s.list.list.SelectionHeader().Handle(ctx, evt, s.selectionRow))
	}
	if !evt.IsKey() {
		return ui.EventResult{}
	}
	if evt.Key.Code == tea.KeyEsc {
		return s.back()
	}
	if evt.Key.Code == tea.KeyTab {
		if !ctx.Focused {
			return ui.EventResult{}
		}
		return s.focusResult(s.preferredBody())
	}
	if evt.Key.String() == "ctrl+s" && s.page == pageEdit {
		return s.saveCorrection()
	}
	if s.page == pageBrowse {
		collection := ui.Component(s.list)
		if s.mode == ModePrompts {
			collection = s.prompts
		}
		result := collection.Handle(ui.EventContext{}, evt)
		if result.Action != nil {
			response := s.HandleAction(ui.EventContext{}, *result.Action)
			result = result.Merge(response)
			result.Action = response.Action
		}
		return result
	}
	return ui.EventResult{}
}

func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case "tabs.activate":
		mode, _ := action.Payload.(string)
		if mode != s.mode && (mode == ModeKnowledge || mode == ModeEpisodes || mode == ModePrompts) {
			s.mode = mode
			s.records, s.episodes = nil, nil
			s.tabs.SetItems(memoryTabs(), mode)
			placeholder := "Search workspace " + mode
			if mode == ModePrompts {
				placeholder = "Search prompts in all projects"
			}
			s.prompts.SetRows(nil)
			s.search.field.SetPlaceholder(placeholder)
			s.syncList()
			return s.commandResult(s.Refresh())
		}
		return ui.EventResult{Handled: true}
	case "tabs.enter":
		return s.focusResult(SearchID)
	case "memorybrowser.row-menu":
		item, ok := action.Payload.(ui.ListItem)
		if !ok {
			row, _ := action.Payload.(ui.TableRow)
			item = promptListItem(row)
		}
		msg := s.rowMenu(item)
		return s.commandResult(func() tea.Msg { return msg })
	case "memorybrowser.all":
		if s.mode == ModePrompts {
			s.prompts.MarkAll()
		} else {
			s.list.list.MarkAll()
		}
		s.showPage(pageBrowse)
		return s.focusResult(s.collectionID())
	case "memorybrowser.clear":
		s.marks().Clear()
		s.showPage(pageBrowse)
		return s.focusResult(s.collectionID())
	case "memorybrowser.prompt":
		row, _ := action.Payload.(ui.TableRow)
		return s.openRow(row.ID, false)
	case "memorybrowser.activate", "memorybrowser.inspect":
		return s.inspectSelected()
	case "memorybrowser.action":
		item, ok := s.actionList.Selected()
		if ok {
			return s.HandleAction(ui.EventContext{}, ui.Action{ID: item.ID})
		}
		return ui.EventResult{Handled: true}
	case "memorybrowser.retry":
		return s.commandResult(s.Refresh())
	case "memorybrowser.reload":
		return s.commandResult(s.ReloadDetail())
	case "memorybrowser.back", "form.cancel":
		return s.back()
	case "memorybrowser.menu":
		s.returnPage = s.page
		s.showPage(pageMenu)
		return s.focusResult(ActionListID)
	case "memorybrowser.details":
		s.showPage(pageDetail)
		s.setReader(detailText(s.detail))
		return s.focusResult(DetailID)
	case "memorybrowser.browse-actions":
		s.showPage(pageBrowseActions)
		return s.focusResult(ActionListID)
	case "memorybrowser.copy":
		return s.copyDetail()
	case "memorybrowser.pin":
		if !s.canMutate() {
			return ui.EventResult{Handled: true}
		}
		record := cloneRecord(s.detail.Record)
		return s.mutation(MutationPin, record, !record.Pinned)
	case "memorybrowser.delete":
		if s.page == pageBrowseActions {
			s.showPage(pageBrowse)
		}
		if s.page == pageBrowse {
			return s.deleteSelected()
		}
		return s.beginDelete()
	case "memorybrowser.save":
		return s.saveCorrection()
	case "memorybrowser.review", "memorybrowser.skip", "memorybrowser.confirm-delete":
		return s.reviewDecision(action.ID)
	case "form.exit.forward", "form.exit.backward":
		return s.focusResult(s.actionFocus())
	case "actionbar.exit.forward", "actionbar.exit.backward":
		return s.focusResult(s.preferredBody())
	case "form.changed":
		if s.discardArmed || s.notice != "" || s.mutationError != nil {
			s.discardArmed, s.notice, s.mutationError = false, "", nil
			s.syncStatus()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	return ui.EventResult{Action: &action}
}

func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Workspace memory browser", Value: s.mode}
}

func (s *Screen) SetClipboardCopy(fn func(string) tea.Cmd) {
	if fn == nil {
		fn = rendering.CopyToClipboardCmd
	}
	s.clipboardCopy = fn
	s.reader.area.SetClipboardCopy(fn)
	s.search.field.TextEditor().(*ui.TextField).SetClipboardCopy(fn)
	s.wireCorrectionClipboard()
}

func (s *Screen) commandResult(cmd tea.Cmd) ui.EventResult {
	return ui.EventResult{Handled: true, Cmd: cmd, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
}

func (s *Screen) inspectSelected() ui.EventResult {
	item, ok := s.selectedItem()
	if !ok {
		return ui.EventResult{Handled: true}
	}
	s.openItem(item)
	reload := s.ReloadDetail()
	if s.page == pageEdit {
		return s.commandResult(reload).Merge(s.focusResult(FormID))
	}
	return s.commandResult(reload).Merge(s.focusResult(DetailID))
}

// selectItem makes one list row the current memory without opening it.
func (s *Screen) selectItem(item ui.ListItem) {
	s.detail, s.draft, s.deletePreview = DetailData{}, nil, nil
	s.mutationError, s.notice, s.discardArmed = nil, "", false
	switch value := item.Payload.(type) {
	case memory.ScoredRecord:
		s.detail.Record = cloneRecord(value.Record)
	case memory.Episode:
		s.detail.Episode = value
	case prompthistory.Entry:
		s.detail.Prompt = value
	}
}

// openItem shows a knowledge record as its editor and anything that cannot be
// edited (an episode or retired knowledge) in the reader.
func (s *Screen) openItem(item ui.ListItem) {
	s.selectItem(item)
	if editable(s.detail.Record) {
		s.loadEditor(s.detail.Record)
		s.showPage(pageEdit)
		return
	}
	s.showPage(pageDetail)
	s.setReader(detailText(s.detail))
}

func (s *Screen) ReloadDetail() tea.Cmd {
	if !s.open || s.detail.ID() == "" || s.mode == ModePrompts {
		return nil
	}
	s.detailSequence++
	s.detailLoading, s.detailError = true, nil
	s.syncStatus()
	s.syncActions()
	msg := DetailMsg{Target: s, Epoch: s.epoch, Sequence: s.detailSequence, ID: s.detail.ID(), Mode: s.mode, Episode: s.detail.Episode}
	return func() tea.Msg { return msg }
}

func editable(record memory.Record) bool {
	return record.ID != "" && record.Revision > 0 && record.Status != memory.StatusSuperseded
}

// loadEditor fills the edit form from one exact revision; that revision fences
// the save. Reloading the open record keeps the form and its focus.
func (s *Screen) loadEditor(record memory.Record) {
	record = cloneRecord(record)
	values := []struct{ id, value string }{
		{"title", record.Title},
		{"content", record.Content},
		{"applies_when", record.AppliesWhen},
		{"paths", strings.Join(record.ScopePaths, "\n")},
		{"evidence", evidenceText(record.Evidence)},
	}
	reload := s.draft != nil && s.draft.ID == record.ID && s.form != nil
	s.draft, s.discardArmed = &record, false
	if reload {
		for _, value := range values {
			field := s.formModel.Field(value.id)
			field.Value = ui.StringValue(value.value)
			field.Initial, field.Dirty = field.Value, false
		}
		s.form.SetForm(s.formModel, "", "")
		return
	}
	s.formModel = ui.NewFormModel()
	for index, field := range []*ui.FieldState{
		{Label: "Title", Type: ui.FieldText, Required: true},
		{Label: "Content", Type: ui.FieldTextArea, Rows: 8, Required: true},
		{Label: "Applies when", Type: ui.FieldTextArea, Rows: 2},
		{Label: "Scope paths", Type: ui.FieldTextArea, Rows: 2, Placeholder: "One path per line"},
		{Label: "Evidence", Type: ui.FieldTextArea, Rows: evidenceRows(values[4].value), ReadOnly: true},
	} {
		field.ID, field.Value = values[index].id, ui.StringValue(values[index].value)
		field.Initial = field.Value
		s.formModel.AddField(field)
	}
	s.form = ui.NewDockedForm(FormID, s.formModel, "", "", s.tokens)
	s.form.SetCompact(false)
	// A memory is a short document: its text gets the whole panel width
	// rather than the settings reading measure.
	s.form.SetFillWidth(true)
	s.form.SetFieldGap(0)
	s.form.SetChordAction("ctrl+s", "memorybrowser.save")
	s.wireCorrectionClipboard()
	s.formScroll = ui.NewScrollbarControl(FormScrollID, s.form.Scroll(), s.tokens)
	s.formScroll.SetSurfaceBackground(ui.ColorBg)
}

func (s *Screen) Draft() (memory.Record, bool) {
	if s.draft == nil {
		return memory.Record{}, false
	}
	record := cloneRecord(*s.draft)
	record.Title = s.formModel.Field("title").Value.String()
	record.Content = s.formModel.Field("content").Value.String()
	record.AppliesWhen = s.formModel.Field("applies_when").Value.String()
	record.ScopePaths = []string{}
	for path := range strings.SplitSeq(s.formModel.Field("paths").Value.String(), "\n") {
		if path = strings.TrimSpace(path); path != "" {
			record.ScopePaths = append(record.ScopePaths, path)
		}
	}
	return record, true
}

func (s *Screen) saveCorrection() ui.EventResult {
	record, ok := s.Draft()
	if !ok || s.mutating || s.page != pageEdit {
		return ui.EventResult{Handled: true}
	}
	if !s.formModel.AnyDirty() {
		s.notice, s.discardArmed = "No changes to save.", false
		s.syncStatus()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	s.formModel.ValidateAll()
	if s.formModel.AnyErrors() || strings.TrimSpace(record.Content) == "" || strings.TrimSpace(record.Title) == "" {
		s.mutationError = errors.New("title and content are required")
		s.syncStatus()
		return s.focusResult(FormID)
	}
	return s.mutation(MutationCorrect, record, record.Pinned)
}

// deleteSelected asks to delete the selected list row without opening it.
func rowText(item ui.ListItem) string {
	switch v := item.Payload.(type) {
	case memory.ScoredRecord:
		return v.Title + "\n" + v.Content
	case memory.Episode:
		return v.Method + "\n" + v.Outcome
	case prompthistory.Entry:
		return promptDetail(v)
	}
	return item.Label
}

func (s *Screen) deleteSelected() ui.EventResult {
	item, ok := s.selectedItem()
	if !ok || s.mutating || s.loading || s.searchError != nil {
		return ui.EventResult{Handled: true}
	}
	if s.marks().Count() > 0 {
		if s.mode == ModePrompts {
			for _, row := range s.prompts.Rows() {
				if s.marks().Has(row.ID) {
					return s.reviewRows(s.actionRows(row.ID))
				}
			}
		} else {
			for _, row := range s.list.list.Items() {
				if s.marks().Has(row.ID) {
					return s.reviewRows(s.actionRows(row.ID))
				}
			}
		}
		return ui.EventResult{Handled: true}
	}
	return s.reviewRows([]ui.ListItem{item})
}

type deleteItem struct {
	ref  memory.RevisionRef
	text string
}

func (s *Screen) reviewRows(rows []ui.ListItem) ui.EventResult {
	if len(rows) == 0 || s.loading || s.searchError != nil || s.mutating {
		return ui.EventResult{Handled: true}
	}
	s.selectItem(rows[0])
	result := s.beginDelete()
	if len(rows) == 1 {
		return result
	}
	items := make([]deleteItem, len(rows))
	var b strings.Builder
	fmt.Fprintf(&b, "Delete %d items permanently?\n", len(rows))
	if s.mode == ModePrompts {
		b.WriteString(promptWarning)
	} else {
		b.WriteString("You cannot undo this.")
	}
	for i, item := range rows {
		ref := memory.RevisionRef{ID: item.ID}
		if record, ok := item.Payload.(memory.ScoredRecord); ok {
			ref.Revision = record.Revision
		}
		items[i] = deleteItem{ref: ref, text: rowText(item)}
		fmt.Fprintf(&b, "\n\n%d. %s", i+1, items[i].text)
	}
	s.deleteReview = ui.NewBatchReview(items)
	s.setReader(b.String())
	return s.resetReviewFocus()
}
func (s *Screen) resetReviewFocus() ui.EventResult {
	s.syncActions()
	s.actions.FocusFirst()
	s.actionList.SelectIndex(0)
	return s.focusResult(s.actionFocus())
}
func (s *Screen) reviewDecision(action string) ui.EventResult {
	r := s.deleteReview
	if s.mutating || s.page != pageDelete || r == nil {
		return ui.EventResult{Handled: true}
	}
	pos, n := r.Position()
	switch {
	case action == "memorybrowser.review" && pos == 0 && n > 1:
		r.Start()
	case pos > 0 && pos <= n && (action == "memorybrowser.skip" || action == "memorybrowser.confirm-delete"):
		r.Decide(action == "memorybrowser.confirm-delete")
	case action != "memorybrowser.confirm-delete":
		return ui.EventResult{Handled: true}
	}
	pos, n = r.Position()
	if pos > 0 && pos <= n {
		s.detailSequence++
		warning := "You cannot undo this."
		if s.mode == ModePrompts {
			warning = promptWarning
		}
		s.setReader(fmt.Sprintf("Delete item %d of %d?\n%s\n\n%s", pos, n, warning, r.Current().text))
		return s.resetReviewFocus()
	}
	items := r.Approved()
	if len(items) == 0 {
		return s.back()
	}
	kind := MutationDelete
	switch s.mode {
	case ModeEpisodes:
		kind = MutationDeleteEpisode
	case ModePrompts:
		kind = MutationDeletePrompt
	}
	return s.mutation(kind, memory.Record{ID: items[0].ref.ID, Revision: items[0].ref.Revision}, false)
}

func (s *Screen) beginDelete() ui.EventResult {
	if s.mutating || s.detail.ID() == "" {
		return ui.EventResult{Handled: true}
	}
	if s.page == pageMenu {
		s.page = s.returnPage
	}
	preview := s.detail
	s.deleteReview = ui.NewBatchReview([]deleteItem{{ref: memory.RevisionRef{ID: preview.ID(), Revision: preview.Record.Revision}}})
	s.deletePreview, s.returnPage = &preview, s.page
	s.mutationError, s.notice, s.discardArmed = nil, "", false
	s.showPage(pageDelete)
	s.setReader(deleteText(preview))
	s.actions.FocusFirst()
	s.actionList.SelectIndex(0)
	return s.focusResult(s.actionFocus())
}

const promptWarning = "This also deletes memories learned from the prompt. The original conversation stays. You cannot undo this."

func deleteText(detail DetailData) string {
	if detail.Prompt.ID != "" {
		return "Remove this prompt from history?\n\n" + promptWarning + "\n\n" + promptDetail(detail.Prompt)
	}
	if detail.Record.ID == "" {
		episode := detail.Episode
		return fmt.Sprintf("Delete this episode permanently?\n\n%s\nOutcome: %s\n\nYou cannot undo this.", episode.Method, episode.Outcome)
	}
	record := detail.Record
	return fmt.Sprintf("Delete %q permanently?\n\nThis removes the memory, all its revisions, feedback and search entries. Agents cannot recall it again. You cannot undo this.\n\n%s", record.Title, record.Content)
}

func (s *Screen) canMutate() bool {
	return s.mode == ModeKnowledge && editable(s.detail.Record) && !s.mutating
}

func (s *Screen) mutation(kind string, record memory.Record, pinned bool) ui.EventResult {
	if s.mutating || record.ID == "" {
		return ui.EventResult{Handled: true}
	}
	if kind != MutationDeleteEpisode && kind != MutationDeletePrompt && record.Revision < 1 {
		return ui.EventResult{Handled: true}
	}
	if (kind == MutationPin || kind == MutationCorrect) && !editable(record) {
		return ui.EventResult{Handled: true}
	}
	s.mutationSequence++
	s.mutating, s.mutationError, s.notice = true, nil, ""
	s.freezeCorrection(true)
	msg := MutationMsg{Target: s, Epoch: s.epoch, Sequence: s.mutationSequence, Kind: kind, ID: record.ID, ExpectedRevision: record.Revision, Pinned: pinned, Replacement: cloneRecord(record)}
	if s.page == pageDelete {
		for _, item := range s.deleteReview.Approved() {
			msg.Targets = append(msg.Targets, item.ref)
		}
	}
	s.mutationIntent = msg
	s.mutationIntent.Targets = slices.Clone(msg.Targets)
	s.syncActions()
	s.syncStatus()
	return s.commandResult(func() tea.Msg { return msg })
}

// returnToEditor leaves a secondary page for the record's editor when there
// is one, otherwise for the list.
func (s *Screen) returnToEditor() {
	if s.draft != nil {
		s.showPage(pageEdit)
		return
	}
	s.showPage(pageBrowse)
}

func (s *Screen) back() ui.EventResult {
	if s.mutating {
		return ui.EventResult{Handled: true}
	}
	s.notice = ""
	switch s.page {
	case pageBrowse:
		if s.marks().Count() != 0 {
			s.marks().Clear()
			s.syncActions()
			s.syncStatus()
			return s.focusResult(s.collectionID())
		}
		msg := CancelMsg{Target: s, Epoch: s.epoch}
		return s.commandResult(func() tea.Msg { return msg })
	case pageBrowseActions:
		s.showPage(pageBrowse)
		return s.focusResult(SearchID)
	case pageEdit:
		if s.formModel.AnyDirty() && !s.discardArmed {
			s.discardArmed = true
			s.syncStatus()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
		return s.closeRecord()
	case pageDelete:
		s.deleteReview = nil
		s.deletePreview, s.mutationError = nil, nil
		if s.returnPage == pageBrowse {
			return s.closeRecord()
		}
		s.showPage(s.returnPage)
		if s.page == pageEdit {
			return s.focusResult(FormID)
		}
		s.setReader(detailText(s.detail))
		return s.focusResult(DetailID)
	case pageMenu, pageDetail:
		s.mutationError = nil
		if s.draft == nil {
			return s.closeRecord()
		}
		s.showPage(pageEdit)
		return s.focusResult(FormID)
	}
	return s.closeRecord()
}

func (s *Screen) closeRecord() ui.EventResult {
	s.detailSequence++
	s.detailLoading = false
	s.detail, s.draft, s.deletePreview = DetailData{}, nil, nil
	s.mutationError, s.discardArmed = nil, false
	s.showPage(pageBrowse)
	return s.focusResult(s.collectionID())
}

func (s *Screen) showPage(page string) {
	s.page = page
	label := page
	if page == pageBrowseActions {
		label = "Actions"
	}
	title := "Workspace Memory"
	if s.mode == ModePrompts {
		title = "Prompts"
	}
	s.title.SetText(title + " · " + label)
	s.syncActions()
	s.syncStatus()
}

func (s *Screen) syncActions() {
	button := func(label, action string, enabled bool) ui.ActionBarButton {
		return ui.ActionBarButton{ID: ui.NewID(ActionsID, action), Label: label, Action: "memorybrowser." + action, Variant: ui.VariantSecondary, Enabled: enabled}
	}
	switch s.page {
	case pageBrowse, pageBrowseActions:
		// The panel has its own hide control, and a command shows only while
		// it has something to act on.
		ready := s.hasRows() && !s.loading && s.searchError == nil && !s.mutating
		s.actionSpecs = nil
		switch n := s.marks().Count(); {
		case s.searchError != nil:
			s.actionSpecs = []ui.ActionBarButton{button("Retry", "retry", true)}
		case n > 0:
			s.actionSpecs = []ui.ActionBarButton{button(fmt.Sprintf("Delete %d", n), "delete", ready), button("Clear", "clear", true)}
		case s.hasRows():
			s.actionSpecs = []ui.ActionBarButton{button("Open", "inspect", ready), button("Delete", "delete", ready)}
		}
		if s.page == pageBrowseActions {
			s.actionSpecs = append(s.actionSpecs, button("Select all", "all", ready))
			s.actionSpecs = append(s.actionSpecs, button("Back", "back", true))
		}
	case pageEdit:
		save := button("Save", "save", !s.mutating)
		save.Shortcut, save.Variant = "ctrl+s", ui.VariantPrimary
		s.actionSpecs = []ui.ActionBarButton{button("Back", "back", !s.mutating), save, button("Delete", "delete", !s.mutating), button("More", "menu", !s.mutating)}
	case pageDelete:
		s.actionSpecs = []ui.ActionBarButton{button("Cancel", "back", !s.mutating), button("Delete", "confirm-delete", !s.mutating)}
		s.actionSpecs[1].Variant = ui.VariantDanger
		if s.deleteReview != nil {
			pos, n := s.deleteReview.Position()
			if n > 1 {
				if pos == 0 {
					s.actionSpecs[1].Label = fmt.Sprintf("Delete %d", n)
					s.actionSpecs = append(s.actionSpecs, button("Review one by one", "review", !s.mutating))
				} else if pos <= n {
					s.actionSpecs = append(s.actionSpecs, button("Skip", "skip", !s.mutating))
				} else {
					s.actionSpecs[1].Label = fmt.Sprintf("Delete %d", len(s.deleteReview.Approved()))
				}
			}
		}
	case pageMenu:
		pin := "Pin"
		if s.detail.Record.Pinned {
			pin = "Unpin"
		}
		s.actionSpecs = []ui.ActionBarButton{button("Back", "back", true), button(pin, "pin", s.canMutate()), button("History and details", "details", true), button("Copy", "copy", true)}
	default:
		s.actionSpecs = []ui.ActionBarButton{button("Back", "back", !s.mutating), button("Copy", "copy", true), button("Delete", "delete", !s.mutating && s.detail.ID() != "")}
	}
	if s.phone {
		s.actionSpecs = s.phoneActions(s.actionSpecs)
	}
	s.actions.SetButtons(s.actionSpecs...)
	items := make([]ui.ListItem, 0, len(s.actionSpecs))
	for _, spec := range s.actionSpecs {
		items = append(items, ui.ListItem{ID: spec.Action, Label: spec.Label, Disabled: !spec.Enabled})
	}
	s.actionList.SetItemsStable(items)
}

func (s *Screen) actionFocus() ui.ComponentID {
	if s.page == pageBrowse && len(s.actionSpecs) == 0 {
		return TabsID // an empty list has no commands
	}
	if s.phone && s.page != pageMenu {
		return ActionsID
	}
	if s.page == pageBrowse && s.browseOverflow {
		return BrowseMoreID
	}
	bounds := s.Bounds()
	compact := s.actions.Measure(ui.LayoutContext{}, ui.Loose(1000, 2)).W > bounds.W || bounds.H < s.actions.PreferredHeight()
	if compact || s.page == pageMenu || s.page == pageBrowseActions {
		return ActionListID
	}
	return ActionsID
}

func (s *Screen) preferredBody() ui.ComponentID {
	switch s.page {
	case pageBrowse:
		return SearchID
	case pageEdit:
		return FormID
	case pageMenu, pageBrowseActions:
		return ActionListID
	default:
		return DetailID
	}
}

func (s *Screen) focusResult(id ui.ComponentID) ui.EventResult {
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: id}, Invalidate: ui.InvalidateLayout | ui.InvalidateFocus | ui.InvalidatePaint}
}

func (s *Screen) PreferredFocus() ui.ComponentID { return s.preferredBody() }

// FocusOrder includes only the controls of the current Memory page.
func (s *Screen) FocusOrder() []ui.ComponentID {
	if s.page == pageBrowse {
		order := []ui.ComponentID{TabsID, SearchID}
		if s.hasRows() {
			order = append(order, s.collectionID())
		}
		if len(s.actionSpecs) == 0 {
			return order
		}
		return append(order, s.actionFocus())
	}
	body, actions := s.preferredBody(), s.actionFocus()
	if body == actions {
		return []ui.ComponentID{body}
	}
	return []ui.ComponentID{body, actions}
}

func (s *Screen) wireCorrectionClipboard() {
	if s.form == nil || s.formModel == nil {
		return
	}
	for _, state := range s.formModel.Fields() {
		field := s.form.Field(state.ID)
		if control := field.Control(); control != nil {
			control.SetClipboardCopy(s.clipboardCopy)
		}
		if area := field.Area(); area != nil {
			area.SetClipboardCopy(s.clipboardCopy)
		}
	}
}

func (s *Screen) freezeCorrection(frozen bool) {
	if s.formModel == nil || s.form == nil {
		return
	}
	for _, state := range s.formModel.Fields() {
		state.ReadOnly = frozen || state.ID == "evidence"
		s.form.Field(state.ID).Sync()
	}
}

// SetProjectPaths binds read-only links without rewriting a memory or prompt.
func (s *Screen) SetProjectPaths(paths *rendering.ProjectPaths) { s.paths = paths }

func (s *Screen) setReader(text string) {
	s.readerSource = text
	s.reader.area.SetLinkedValue(text, s.paths)
	s.reader.area.SetCursorFlat(0)
}

func (s *Screen) copyDetail() ui.EventResult {
	text := s.readerSource
	if draft, ok := s.Draft(); ok && (s.page == pageEdit || s.page == pageMenu) {
		payload, err := json.MarshalIndent(draft, "", "  ")
		if err == nil {
			text = string(payload)
		}
	}
	return s.commandResult(s.clipboardCopy(text))
}

type browserList struct {
	ui.Base
	list  *ui.List
	owner *Screen
}

func (p *browserList) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return p.list.Measure(ctx, cs)
}
func (p *browserList) Layout(ctx ui.LayoutContext, r ui.Rect) {
	p.SetBounds(r)
	p.list.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}
func (p *browserList) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	p.list.Paint(buf, ox+p.Bounds().X, oy+p.Bounds().Y, ctx)
}
func (p *browserList) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if p.owner != nil && evt.IsKey() {
		key := evt.Key
		switch {
		case key.Code == tea.KeyF10 && key.Mod.Contains(tea.ModShift):
			return p.owner.selectedRowMenu()
		case key.Code == tea.KeyEsc:
			return p.owner.back()
		case key.Code == tea.KeyTab:
			return p.owner.focusResult(p.owner.actionFocus())
		case key.Code == tea.KeyDelete:
			return p.owner.deleteSelected()
		case key.String() == "/":
			p.owner.FocusSearch()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus}
		case key.String() == "k":
			return p.list.Handle(ctx, ui.KeyEvent(tea.KeyPressMsg{Code: tea.KeyUp}))
		case key.String() == "j":
			return p.list.Handle(ctx, ui.KeyEvent(tea.KeyPressMsg{Code: tea.KeyDown}))
		}
	}
	result := p.owner.afterRowEvent(p.list.Handle(ctx, evt))
	result.Invalidate |= ui.InvalidatePaint
	return result
}
func (p *browserList) Semantics() ui.Semantics       { return p.list.Semantics() }
func (p *browserList) SetTokens(tokens *ui.TokenSet) { p.list.SetTokens(tokens) }

type searchField struct {
	ui.Base
	field *ui.FilterField
	owner *Screen
}

func (f *searchField) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return f.field.Measure(ctx, cs)
}
func (f *searchField) Layout(ctx ui.LayoutContext, r ui.Rect) {
	f.SetBounds(r)
	f.field.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}
func (f *searchField) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	f.field.Paint(buf, ox+f.Bounds().X, oy+f.Bounds().Y, ctx)
}
func (f *searchField) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() {
		switch evt.Key.Code {
		case tea.KeyEsc:
			if f.field.Value() == "" {
				return f.owner.back()
			}
		case tea.KeyDown, tea.KeyEnter:
			return f.owner.focusResult(f.owner.collectionID())
		case tea.KeyTab:
			if evt.Key.Mod.Contains(tea.ModShift) {
				return f.owner.focusResult(TabsID)
			}
			if !f.owner.hasRows() {
				return f.owner.focusResult(f.owner.actionFocus())
			}
			return f.owner.focusResult(f.owner.collectionID())
		}
	}
	before := f.field.Value()
	result := f.field.Handle(ctx, evt)
	if before != f.field.Value() {
		result = result.Merge(f.owner.commandResult(f.owner.Refresh()))
	}
	return result
}
func (f *searchField) Semantics() ui.Semantics            { return f.field.Semantics() }
func (f *searchField) SetTokens(tokens *ui.TokenSet)      { f.field.SetTokens(tokens) }
func (f *searchField) TextEditor() ui.TextClipboardTarget { return f.field.TextEditor() }

type readingArea struct {
	ui.Base
	area  *ui.TextArea
	owner *Screen
}

func (r *readingArea) Measure(ctx ui.LayoutContext, constraints ui.Constraints) ui.Size {
	return r.area.Measure(ctx, constraints)
}
func (r *readingArea) Layout(ctx ui.LayoutContext, bounds ui.Rect) {
	r.SetBounds(bounds)
	local := ui.Rect{W: bounds.W, H: bounds.H}
	if r.area.Bounds() != local {
		r.area.Layout(ctx, local)
	}
}
func (r *readingArea) Paint(buf *surface.CellBuffer, originX, originY int, ctx ui.PaintContext) {
	r.area.Paint(buf, originX+r.Bounds().X, originY+r.Bounds().Y, ctx)
}
func (r *readingArea) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() {
		if evt.Key.Code == tea.KeyTab {
			return r.owner.focusResult(r.owner.actionFocus())
		}
		if evt.Key.Code == tea.KeyEsc {
			if result, handled := r.area.HandleClipboardKey(evt.Key); handled {
				return result
			}
			return r.owner.back()
		}
	}
	return r.area.Handle(ctx, evt)
}
func (r *readingArea) Semantics() ui.Semantics            { return r.area.Semantics() }
func (r *readingArea) TextEditor() ui.TextClipboardTarget { return r.area }
func (r *readingArea) CancelPointerCapture()              { r.area.CancelPointerCapture() }

var _ ui.Component = (*Screen)(nil)
var _ ui.Parent = (*Screen)(nil)
var _ ui.ActionHandler = (*Screen)(nil)
