package shellchat

import (
	"cmp"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/chatprojection"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/activity"
	"crude/types/statuscenter"
)

const (
	ScreenID       ui.ComponentID = "shellchat"
	AreaID         ui.ComponentID = "shellchat/area"
	ScrollbarID    ui.ComponentID = "shellchat/scrollbar"
	ActivityHeight                = 2 // one gap and one fixed activity line
)

type chatLayout struct {
	padLR         int
	mainSBVisible bool
	sbInMargin    bool // the scrollbar stands at the edge of the side margin
}

// Screen paints composed agent-chat viewport rows through a native
// ui.VirtualList RowPainter. ScrollModel, main scrollbar drag, and mouse
// text selection live here; chatprojection.Renderer exports message rows.
type Screen struct {
	loading       bool
	clipboardCopy func(string) tea.Cmd
	ui.Base
	th                *theme.Theme
	tokens            *ui.TokenSet
	list              *ui.VirtualList
	scrollbar         *chatScrollbar
	jumpLatest        *latestButton
	privacy           *privacyButton
	showPrivacy       bool
	selection         textSelection
	wheelGesture      ui.WheelGesture
	wheelNow          func() time.Time
	wheelModifiers    tea.KeyMod
	wheelModels       map[string]*ui.ScrollModel
	wheelChain        []string
	paneDrag          *paneGutterDrag
	paneHover         string
	transcriptHover   transcriptTarget
	rowsSourceID      uint64
	rowsGeneration    uint64
	onPaneScroll      func(string)
	onPaneScrollChain func([]string)
	paneRows          func(string) ([]chatprojection.MessageRow, bool)
	rows              []chatprojection.MessageRow
	layout            chatLayout
	paintState        messagePaintState
	width             int
	height            int
	activity          statuscenter.AgentActivityView
	// touch lays the strip out for a finger.
	touch bool
	// emptyTitle and emptyHint name an empty chat on a phone (SetEmptyState);
	// emptyY is the row of its picture, or -1 when it is not shown.
	emptyTitle, emptyHint     string
	emptyLogo                 string // of the model, instead of the robot
	emptyY                    int
	activitySet               bool
	activityStrip             chatprojection.ActivityStrip
	activityFrame             int
	activityLine              chatprojection.ActivityLine
	reasoning                 *activityAction[chatprojection.ChatTogglePayload]
	review                    *activityAction[TurnReview]
	reviewData                TurnReview
	stopTarget                string
	jobs                      JobsSummary
	accessTarget, accessLabel string
	runActions                ui.ActionSpans
	activityWidth             int
	agentID                   string
	find                      chatFind
	findOpen                  bool
	findDirty                 bool
	// findSeen is when rows were last counted, so a chat that stopped being
	// shown never keeps the shell awake.
	findSeen time.Time
	// onFindChanged tells the owner of the find window that a count or the
	// selected match moved.
	onFindChanged func()
	// document shows a read-only document instead of a conversation: rows
	// start at the top and nothing follows new rows to the bottom.
	document bool
	// surface is the background the screen sits on; pictures blend their
	// transparent pixels with it. images are the graphics of the last paint.
	surface ui.SemanticColor
	images  ui.ImageGraphics
}

// SetSurfaceBackground names the background the screen sits on, such as
// ColorPopupBg in an editor popover.
func (s *Screen) SetSurfaceBackground(role ui.SemanticColor) {
	s.surface = role
	if s.scrollbar != nil {
		s.scrollbar.SetSurfaceBackground(role)
	}
}

func (s *Screen) SetAgentID(id string) { s.agentID = id }

// SetClipboardCopy connects the shell's existing asynchronous clipboard owner,
// as for shared text controls. Standalone hosts use the shared terminal command.
func (s *Screen) SetClipboardCopy(copy func(string) tea.Cmd) { s.clipboardCopy = copy }
func (s *Screen) copyText(text string) tea.Cmd {
	if s.clipboardCopy != nil {
		return s.clipboardCopy(text)
	}
	return rendering.CopyToClipboardCmd(text)
}

// AgentID is the agent whose conversation this chat shows.
func (s *Screen) AgentID() string { return s.agentID }

// SetDocument makes the screen a reader for one document, such as a rendered
// Markdown file. Rows start at the top, the view never follows new rows to
// the bottom, and Up and Down scroll by one row. Selection, copy, links and
// find work as in a conversation.
func (s *Screen) SetDocument(document bool) {
	s.document = document
	s.list.SetBottomGravity(!document)
	s.list.Scroll().SetAutoScroll(!document)
}

// IncognitoAction is a human-only request addressed to the clicked chat.
const IncognitoAction = "shellchat.incognito"

type privacyButton struct {
	*ui.ToggleButton
	screen *Screen
}

func (b *privacyButton) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	result := b.ToggleButton.Handle(ctx, evt)
	if result.Action != nil {
		result.Action.Payload = b.screen.agentID
	}
	return result
}

func (b *privacyButton) Tooltip() (string, ui.Rect, bool) {
	text := "Clear this chat when you disconnect or terminate the agent."
	if b.Checked() {
		text = "Turn off Incognito before the first message."
		if b.Semantics().Disabled {
			text = "Incognito is locked after the first message. This chat clears on disconnect."
		}
	}
	return text, ui.Rect{W: b.Bounds().W, H: b.Bounds().H}, !b.Bounds().Empty()
}

// SetEmptyState names the chat for its empty state on a phone: the agent,
// a short line on what to do first, and the logo of its account, if any.
func (s *Screen) SetEmptyState(title, hint, logo string) {
	s.emptyTitle, s.emptyHint, s.emptyLogo = title, hint, logo
}

// SetPrivacy keeps the switch beside Idle, then shows the confirmed state.
func (s *Screen) SetPrivacy(available, enabled, busy bool) {
	s.showPrivacy = available || enabled || busy
	s.privacy.SetChecked(enabled)
	s.privacy.SetBusy(busy)
	s.privacy.SetDisabled(!available || busy)
}

// SetProjectPaths binds the activity preview to its chat's workspace.
func (s *Screen) SetProjectPaths(paths *rendering.ProjectPaths) {
	s.activityStrip.SetProjectPaths(paths)
}

// SetActivity stores the activity view that the chat screen shows.
func (s *Screen) SetActivity(activity statuscenter.AgentActivityView, frame int) {
	s.activity = activity
	s.activitySet = true
	s.activityFrame = frame
}

// SetLiveStep stores the call in progress for the activity strip. brief says
// that the chat shows the compact view.
func (s *Screen) SetLiveStep(step chatprojection.LiveStep, brief bool) {
	s.activityStrip.SetStep(step, brief)
}

// ActivityPlan returns the retained immutable plan without storage access.
func (s *Screen) ActivityPlan() *activity.Plan { return s.activity.Plan }

// ActivityBounds is the final activity line in screen-local coordinates.
func (s *Screen) ActivityBounds() ui.Rect {
	if !s.activitySet || ActivityRows(s.height) == 0 || s.width <= 0 {
		return ui.Rect{}
	}
	return ui.Rect{Y: s.height - 1, W: s.width, H: 1}
}

// ActivityRows preserves one readable transcript row in extremely short grids.
// Reservation depends only on geometry, never the current lifecycle phase.
func ActivityRows(height int) int { return min(ActivityHeight, max(0, height-1)) }

// New creates an agent-chat shell screen.
func New(th *theme.Theme) *Screen {
	return NewWithID(th, ScreenID)
}

// NewWithID creates an independently retained chat viewport in the shell tree.
func NewWithID(th *theme.Theme, id ui.ComponentID) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	list := ui.NewVirtualList(ui.NewID(id, "area"), tokens)
	list.SetPointerPolicy(ui.PointerPolicyPassthrough)
	list.SetSelectionAnchorsScroll(false)
	list.SetBottomGravity(true) // short chats anchor above the input prompt
	list.SetOpaqueRowFill(false)
	list.Scroll().SetAutoScroll(true)
	s := &Screen{
		Base:    ui.NewBase(id),
		th:      th,
		tokens:  tokens,
		list:    list,
		surface: ui.ColorBg,
	}
	s.privacy = &privacyButton{ToggleButton: ui.NewToggleButton(ui.NewID(id, "incognito"), "Incognito", IncognitoAction, tokens), screen: s}
	s.privacy.SetChip(true)
	s.privacy.SetInline()
	s.jumpLatest = &latestButton{Button: ui.NewButton(ui.NewID(id, "latest"), "↓ Latest", "shellchat.latest"), screen: s}
	s.jumpLatest.SetVariant(ui.VariantSecondary)
	s.jumpLatest.SetTokens(tokens)
	s.jumpLatest.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	s.review = &activityAction[TurnReview]{Button: ui.NewButton(ui.NewID(id, "review"), "Review changes", ReviewAction), owner: s}
	s.reasoning = &activityAction[chatprojection.ChatTogglePayload]{
		Button: ui.NewButton(ui.NewID(id, "reasoning"), "Show or hide reasoning", chatprojection.ChatToggleActionID),
		owner:  s,
	}
	list.SetRowPainter(s.paintMessageRow)
	list.SetAheadReady(func(item ui.VirtItem) bool {
		i, ok := item.Payload.(int)
		return ok && i < len(s.rows) && s.rows[i].Version != 0
	})
	s.scrollbar = &chatScrollbar{ScrollbarControl: ui.NewScrollbarControl(ui.NewID(id, "scrollbar"), list.Scroll(), tokens), owner: s}
	// The nested pane gutter sits two columns left of the main track. Claim the
	// separator, but never expand across it and steal nested-pane interaction.
	s.scrollbar.SetPointerTargetSize(2)
	s.scrollbar.OnScroll(func(_, _ int) { s.syncScrollAfterUserScroll() })
	return s
}

type chatScrollbar struct {
	*ui.ScrollbarControl
	owner *Screen
}

func (bar *chatScrollbar) WheelTarget() ui.ComponentID { return bar.owner.ID() }

// SetTheme replaces the active theme.
func (s *Screen) SetTheme(th *theme.Theme) {
	if th == nil {
		return
	}
	s.th = th
	s.tokens = ui.NewTokenSet(th)
	s.list.SetTokens(s.tokens)
	s.jumpLatest.SetTokens(s.tokens)
	s.jumpLatest.SetSurfaceBackground(s.tokens.Color(ui.ColorBg))
	if s.scrollbar != nil {
		s.scrollbar.SetTokens(s.tokens)
	}
}

// SetTokens updates runtime theme tokens.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	s.list.SetTokens(tokens)
	s.jumpLatest.SetTokens(tokens)
	s.jumpLatest.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	if s.scrollbar != nil {
		s.scrollbar.SetTokens(tokens)
	}
}

// VirtualList exposes the native list for tests and scroll binding.
func (s *Screen) VirtualList() *ui.VirtualList { return s.list }

// ScrollModel returns the authoritative chat scroll state.
func (s *Screen) ScrollModel() *ui.ScrollModel { return s.list.Scroll() }

// StickToBottom pins the viewport and arms auto-scroll.
func (s *Screen) StickToBottom() { s.list.StickToBottom() }

// SyncScrollMetrics updates viewport/content row counts before chat export render.
func (s *Screen) SyncScrollMetrics(viewportH, contentH int) {
	scroll := s.list.Scroll()
	scroll.SetViewport(viewportH)
	scroll.SetContent(contentH)
}

// ClearSelection drops an in-progress or completed mouse selection.
func (s *Screen) ClearSelection() { s.selection.Clear() }

// CancelPointerCapture ends selection and scrollbar drag without copying text.
func (s *Screen) CancelPointerCapture() {
	s.ResetWheelGesture()
	s.ClearSelection()
	s.CancelPaneGutterCapture()
	if s.scrollbar != nil {
		s.scrollbar.CancelPointerCapture()
	}
}

// HasActiveSelection reports a non-empty text selection range.
func (s *Screen) HasActiveSelection() bool { return s.selection.HasActive() }

// IsSelecting reports whether a mouse-drag selection is in progress.
func (s *Screen) IsSelecting() bool { return s.selection.IsSelecting() }

// IsScrollbarDragging reports main-chat scrollbar thumb drag.
func (s *Screen) IsScrollbarDragging() bool {
	return s.scrollbar != nil && s.scrollbar.IsDragging()
}

// SelectionRange returns normalized global line/col bounds of the painted
// selection. A selection in a pane paints only the rows its window shows.
func (s *Screen) SelectionRange() (startLine, startCol, endLine, endCol int) {
	if s.selection.pane != "" {
		st := s.paintState
		return st.selSL, st.selSC, st.selEL, st.selEC
	}
	return s.selection.Range()
}

// SelectedText returns text inside the current selection.
func (s *Screen) SelectedText() string { return s.selectedText() }

// CopySelection writes selected source text through the reader's clipboard owner.
func (s *Screen) CopySelection() tea.Cmd {
	if text := s.selectedText(); text != "" {
		return s.copyText(text)
	}
	return nil
}

// ViewportPaneLineMap maps viewport row → subpane line for inline-pane wheel routing.
func (s *Screen) ViewportPaneLineMap() []chatprojection.PaneLineInfo {
	scroll := s.list.Scroll()
	viewportH := scroll.Viewport()
	contentH := scroll.Content()
	if viewportH <= 0 {
		return nil
	}
	globalMap := s.paintState.paneLineMap
	visible := make([]chatprojection.PaneLineInfo, viewportH)
	scrollY := scroll.Offset()
	for i := range visible {
		var globalLine int
		if contentH <= viewportH {
			emptyTop := viewportH - contentH
			if i < emptyTop {
				continue
			}
			globalLine = i - emptyTop
		} else {
			globalLine = scrollY + i
			if globalLine >= contentH {
				continue
			}
		}
		if globalLine >= 0 && globalLine < len(globalMap) {
			visible[i] = globalMap[globalLine]
		}
	}
	return visible
}

func (s *Screen) Children() []ui.Component {
	children := []ui.Component{s.list}
	children = append(children, s.runActions.Children()...)
	if s.mainScrollbarVisible() {
		children = append(children, s.scrollbar)
	}
	if s.latestVisible() {
		children = append(children, s.jumpLatest)
	}
	if !s.privacy.Bounds().Empty() {
		children = append(children, s.privacy)
	}
	if !s.review.Bounds().Empty() {
		children = append(children, s.review)
	}
	if !s.reasoning.Bounds().Empty() {
		children = append(children, s.reasoning)
	}
	return children
}

func (s *Screen) latestVisible() bool {
	return s.activitySet && ActivityRows(s.height) == ActivityHeight && s.width >= 5 &&
		s.list.Scroll().Content() > s.list.Scroll().Viewport() && !s.list.Scroll().NearBottom(0)
}

// ContentSurfaceWidth is the chat surface width for compose InnerW and PadLR.
func ContentSurfaceWidth(innerW, padLR int, _ bool) int {
	return innerW + padLR*2
}

func (s *Screen) mainScrollbarVisible() bool {
	if s.scrollbar == nil || !s.layout.mainSBVisible || s.width <= 1 {
		return false
	}
	sb := s.scrollbarLayoutRect(ui.Rect{W: s.width, H: s.height})
	listW := s.listLayoutRect(ui.Rect{W: s.width, H: s.height}).W
	return sb.W > 0 && sb.X >= listW
}

func (s *Screen) listLayoutRect(r ui.Rect) ui.Rect {
	list := r
	if s.activitySet {
		list.H -= ActivityRows(list.H)
	}
	if !s.layout.mainSBVisible || s.scrollbar == nil {
		return list
	}
	sb := s.scrollbarLayoutRect(r)
	if sb.W <= 0 || sb.X <= 0 || r.W <= 1 {
		return list
	}
	list.W = max(sb.X, 0)
	return list
}

func (s *Screen) scrollbarLayoutRect(r ui.Rect) ui.Rect {
	if s.activitySet {
		r.H -= ActivityRows(r.H)
	}
	gw := ui.ScrollbarWidth
	sbX := r.W - s.layout.padLR - gw
	if sbX < 0 || s.layout.sbInMargin {
		sbX = r.W - gw
	}
	if sbX < 0 {
		return ui.Rect{}
	}
	return ui.Rect{X: sbX, Y: 0, W: gw, H: r.H}
}

func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	h := max(s.list.Scroll().Content(), 1)
	if cs.MaxH > 0 && h > cs.MaxH {
		h = cs.MaxH
	}
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: h})
}

// Layout lays out children with PARENT-LOCAL rects. Host.paintNode paints
// children at (parent origin + child bounds), so a child whose bounds repeat
// the slot origin would be painted twice-offset (the shellchat double-origin
// bug that shifted chat content into the input prompt and status bar under
// the root host). Children must never see the screen's absolute slot rect.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.touch = ctx.Touch
	s.SetBounds(r)
	s.width = r.W
	s.height = r.H
	local := ui.Rect{X: 0, Y: 0, W: r.W, H: r.H}
	listRect := s.listLayoutRect(local)
	s.list.Layout(ui.LayoutContext{}, listRect)
	if s.mainScrollbarVisible() {
		s.scrollbar.SetScroll(s.list.Scroll())
		s.scrollbar.Layout(ctx.Undocked(), s.scrollbarLayoutRect(local))
	}
	if s.latestVisible() && ctx.Phone() && !s.findOpen {
		// A round button over the end of the text, in reach of the thumb.
		s.jumpLatest.SetLabel(ui.ActionIcon{Text: "↓", Nerd: "\uf063"}.ForFont(s.tokens.NerdFont()))
		size := s.jumpLatest.Measure(ctx, ui.Constraints{MaxW: r.W, MaxH: ui.PhoneTargetRows})
		s.jumpLatest.Layout(ctx, ui.Rect{X: max(0, r.W-ui.PhoneMargin-size.W), Y: max(0, listRect.H-size.H), W: size.W, H: size.H})
	} else if s.latestVisible() && !ctx.Phone() {
		s.jumpLatest.SetLabel("↓ Latest")
		if r.W < 12 {
			s.jumpLatest.SetLabel("↓")
		}
		size := s.jumpLatest.Measure(ui.LayoutContext{}, ui.Constraints{MaxW: r.W, MaxH: 1})
		s.jumpLatest.Layout(ui.LayoutContext{}, ui.Rect{X: (r.W - size.W) / 2, Y: r.H - 2, W: size.W, H: 1})
	} else {
		s.jumpLatest.Layout(ui.LayoutContext{}, ui.Rect{})
	}
	s.reasoning.Layout(ctx, ui.Rect{})
	s.review.Layout(ctx, ui.Rect{})
	s.privacy.Layout(ctx, ui.Rect{})
	s.layoutEmpty(ctx, listRect)
	s.runActions.Begin(s.ID(), s.tokens)
	defer s.runActions.End()
	if s.activitySet && ActivityRows(r.H) > 0 {
		width := max(0, r.W-2*s.layout.padLR)
		width = s.layoutStop(ctx, width)
		width = s.layoutAccess(ctx, width)
		if s.showPrivacy && width >= 20 && !ctx.Touch {
			s.privacy.SetTokens(s.tokens)
			s.privacy.SetSurfaceBackground(s.surface)
			label := "Incognito"
			if ctx.Touch && s.tokens.NerdFont() {
				// A phone keeps the switch as its icon beside the composer.
				label = ui.IncognitoIcon.ForFont(true)
			} else if s.tokens.NerdFont() {
				label = ui.IncognitoIcon.Prefix(true, label)
			} else if s.privacy.Checked() {
				label = "Incognito on"
			} else {
				label = "Incognito off"
			}
			s.privacy.SetLabel(label)
			size := s.privacy.Measure(ctx, ui.Constraints{MaxW: width - 6, MaxH: 1})
			s.privacy.Layout(ctx, ui.Rect{X: s.layout.padLR + width - size.W, Y: r.H - 1, W: size.W, H: 1})
			width -= size.W + 1
		}
		width = s.layoutReview(ctx, width)
		width = s.layoutJobs(ctx, width)
		s.activityWidth = width
		s.activityStrip.Update(s.activity, width, s.th, s.tokens)
		line, interactive := s.activityStrip.Presentation(s.activityFrame)
		s.activityLine = line
		if interactive {
			s.reasoning.update(line, chatprojection.ChatTogglePayload{AgentID: s.agentID, MessageID: s.activity.ThinkingID})
			s.reasoning.Layout(ctx, ui.Rect{X: s.layout.padLR, Y: r.H - 1, W: min(width, line.VisibleWidth()), H: 1})
		}
	}
}

// Paint draws passive activity text. Mounted controls paint their own rows.
// The phone empty state: the picture (three rows), a blank row, the title,
// the hint, two blank rows, then the Incognito switch row.
const (
	emptyCardRows = ui.PhoneTargetRows + 1
)

// layoutEmpty places the empty state of a new chat, centred in the chat area:
// the agent's picture and name, and what to do first. A phone also has the
// Incognito switch here, while it can still change, as a card that the thumb
// can reach.
func (s *Screen) layoutEmpty(ctx ui.LayoutContext, area ui.Rect) {
	s.emptyY = -1
	if len(s.rows) != 0 || s.emptyTitle == "" {
		return
	}
	state := s.emptyState()
	if !ctx.Touch {
		if rows := state.Rows(area.W-2*s.layout.padLR, false); area.H >= rows+2 && area.W >= 24 {
			s.emptyY = area.Y + state.Top(area.H, rows)
		}
		return
	}
	rows := state.Rows(area.W-2*ui.PhoneMargin, true)
	h := rows
	if s.showPrivacy {
		h += 2 + emptyCardRows
	}
	if area.H < h+2 || area.W < 24 {
		return
	}
	s.emptyY = area.Y + state.Top(area.H, h)
	if s.showPrivacy {
		label, detail := "Incognito", "Cleared on disconnect"
		if s.privacy.Checked() {
			// The empty state above says what Incognito does.
			detail = "Locks when you send"
		}
		s.privacy.SetLabel(label)
		s.privacy.SetCard(ui.IncognitoIcon.ForFont(s.tokens.NerdFont()), detail)
		s.privacy.SetTokens(s.tokens)
		s.privacy.SetSurfaceBackground(ui.ColorBg)
		y := s.emptyY + rows + 2
		s.privacy.Layout(ctx, ui.Rect{X: area.X + ui.PhoneMargin, Y: y, W: max(0, area.W-2*ui.PhoneMargin), H: emptyCardRows})
	}
}

// emptyState has the agent's picture, or the mask of an Incognito chat.
func (s *Screen) emptyState() ui.EmptyState {
	icon := cmp.Or(s.emptyLogo, ui.AgentIcon.Nerd)
	state := ui.EmptyState{Icon: ui.ActionIcon{Nerd: icon}, Title: s.emptyTitle, Hint: s.emptyHint, Accent: true}
	if s.privacy.Checked() {
		state.Icon.Nerd = ui.IncognitoIcon.Nerd
	}
	return state
}

// paintEmpty paints the picture and words of layoutEmpty.
func (s *Screen) paintEmpty(buf *surface.CellBuffer, ox, oy int) {
	r, state := s.Bounds(), s.emptyState()
	margin := s.layout.padLR
	if s.touch {
		margin = ui.PhoneMargin
	}
	w := max(1, r.W-2*margin)
	at := ui.Rect{X: r.X + margin, Y: r.Y + s.emptyY, W: w, H: state.Rows(w, s.touch)}
	state.Paint(buf, ox, oy, at, s.tokens, s.tokens.Color(ui.ColorBg), s.touch)
}

func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	s.loading = false
	if s.emptyY >= 0 {
		s.paintEmpty(buf, ox, oy)
	}
	if !s.activitySet || ActivityRows(s.height) == 0 || !s.reasoning.Bounds().Empty() {
		return
	}
	if phase := s.activity.Status.Phase; s.touch && (phase == statuscenter.AgentIdle || phase == statuscenter.AgentCompleted) && s.activity.CompactionPhase == "" {
		return // a phone names work in progress, not a finished turn
	}
	r := s.Bounds()
	width := s.activityWidth
	s.activityLine.Paint(buf, ox+r.X+s.layout.padLR, oy+r.Y+r.H-1, width, s.tokens, nil, cell.NoColor)
}

func (s *Screen) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if s == nil {
		return ui.EventResult{}
	}
	if evt.IsKey() || evt.Kind == ui.EventMouseClick {
		s.ResetWheelGesture()
	}
	if evt.IsKey() && s.document && IsSelectAllKey(evt.Key) {
		// A document reader selects its whole text, as a read-only text
		// field does; Ctrl+C then copies it.
		s.SelectAll()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	if s.document && evt.IsKey() && s.extendDocumentSelection(evt.Key) {
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	}
	if evt.IsKey() && s.HasActiveSelection() {
		if ui.IsCopyChord(evt.Key) {
			return ui.EventResult{Handled: true, Cmd: s.CopySelection()}
		}
		if evt.Key.Code == tea.KeyEsc {
			s.ClearSelection()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
	}
	if evt.Kind == ui.EventMouseClick || evt.Kind == ui.EventMouseRelease {
		ctx = s.touchLastRow(ctx)
	}
	if s.activitySet && ctx.LocalY >= s.height-ActivityRows(s.height) && (evt.Kind == ui.EventMouseClick || evt.Kind == ui.EventMouseMotion) && !s.selection.selecting && s.paneDrag == nil {
		return ui.EventResult{Handled: true, Invalidate: s.setTranscriptHover(transcriptTarget{})}
	}

	if evt.Kind == ui.EventCustom {
		if _, ok := evt.Custom.(SelectionTickMsg); ok {
			return s.handleSelectionTick()
		}
	}

	if s.paneDrag != nil {
		switch evt.Kind {
		case ui.EventMouseMotion:
			return s.handlePaneGutterMotion(ctx, evt.MouseMotion)
		case ui.EventMouseRelease:
			return s.handlePaneGutterRelease(ctx, evt.MouseRelease)
		}
	}

	if evt.Kind == ui.EventMouseClick {
		if res := s.handlePaneGutterClick(ctx, evt.MouseClick); res.Handled {
			return res
		}
	}

	switch evt.Kind {
	case ui.EventMouseClick:
		s.setTranscriptHover(transcriptTarget{})
		return s.handleSelectionClick(ctx, evt.MouseClick)
	case ui.EventMouseMotion:
		if s.selection.selecting {
			return s.handleSelectionMotion(ctx)
		}
		oldGutter := s.paneHover
		s.updatePaneGutterHover(ctx)
		var target transcriptTarget
		if s.paneHover == "" {
			target = s.transcriptTargetAt(ctx)
		}
		invalidation := s.setTranscriptHover(target)
		if oldGutter != s.paneHover {
			invalidation |= ui.InvalidatePaint
		}
		return ui.EventResult{Handled: s.paneHover != "" || target != (transcriptTarget{}), Invalidate: invalidation}
	case ui.EventMouseRelease:
		if s.selection.selecting {
			return s.handleSelectionRelease(ctx, evt.MouseRelease)
		}
	}

	if evt.Kind == ui.EventMouseWheel {
		res := s.handleNestedWheel(ctx, evt)
		if s.selection.selecting {
			// The wheel moved other text under the held pointer: the drag
			// now ends there, as it does after a pointer motion.
			follow := s.handleSelectionMotion(ctx)
			res.Cmd = tea.Batch(res.Cmd, follow.Cmd)
		} else if s.paneHover == "" {
			res.Invalidate |= s.setTranscriptHover(s.transcriptTargetAt(ctx))
		}
		return res
	}

	if s.handleScrollInput(evt) {
		s.setTranscriptHover(transcriptTarget{})
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	}
	return ui.EventResult{}
}

func (s *Screen) syncScrollAfterUserScroll() {
	scroll := s.list.Scroll()
	if s.document {
		return
	}
	if scroll.NearBottom(0) {
		scroll.SetAutoScroll(true)
	} else {
		scroll.SetAutoScroll(false)
	}
}

// PaintTestBuffer lays out and paints into a fresh buffer for tests.
func (s *Screen) PaintTestBuffer(w, h int) *surface.CellBuffer {
	buf := surface.NewCellBuffer(w, h)
	s.Layout(ui.LayoutContext{}, ui.Rect{W: w, H: h})
	host := ui.NewHost(s.th, s)
	host.Resize(w, h)
	host.Layout()
	host.Paint(buf)
	return buf
}

// PlainRow extracts a plain-text row from a painted buffer for tests.
func PlainRow(buf *surface.CellBuffer, y, maxW int) string {
	if buf == nil {
		return ""
	}
	var b strings.Builder
	for x := 0; x < maxW && x < buf.Width(); x++ {
		c := buf.Get(x, y)
		if c.Char != 0 {
			b.WriteRune(c.Char)
		} else if !c.Transparent && c.Width > 0 {
			b.WriteRune(' ')
		}
	}
	return strings.TrimRight(b.String(), " ")
}

// NonEmptyCellCount counts cells with a non-zero rune (excludes continuations).
func NonEmptyCellCount(buf *surface.CellBuffer) int {
	if buf == nil {
		return 0
	}
	n := 0
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x < buf.Width(); x++ {
			c := buf.Get(x, y)
			if c.Char != 0 && c.Width > 0 {
				n++
			}
		}
	}
	return n
}
