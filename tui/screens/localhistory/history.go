package localhistory

import (
	"fmt"
	"strings"
	"time"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/gitdiff"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/localhistory"
)

const (
	ScreenID         ui.ComponentID = "local-history"
	ListID           ui.ComponentID = "local-history/list"
	ScrollbarID      ui.ComponentID = "local-history/scrollbar"
	DiffID           ui.ComponentID = "local-history/diff"
	ActionsID        ui.ComponentID = "local-history/actions"
	ActionPreview                   = "history.preview"
	ActionApply                     = "history.apply"
	ActionCheck                     = "history.check_result"
	ActionSafetyOpen                = "history.safety.open"

	barRestore = "history.restore"
	barCancel  = "history.cancel"
	barUndo    = "history.undo"
	barCheck   = "history.check"
	toggleRow  = "history.toggle"
)

// PlanMsg delivers the immutable restore plan a preview reads.
// PlanReady builds it with the changes prepared for the screen.
type PlanMsg struct {
	Plan  localhistory.RestorePlan
	Files map[string]gitdiff.File // by path
	Error string
	// Generation is the preview this plan answers. A plan for an earlier
	// preview is dropped, so it can never be restored under a later heading.
	Generation uint64
}

// AppliedMsg is the outcome of Restore.
type AppliedMsg struct {
	Result     localhistory.RestoreResult
	Error      string
	Warning    string
	RequestID  string // unresolved original mutation; only observation is allowed
	Incomplete bool   // retained safety evidence, not a fully completed restore
}

// PreviewRequest names what to restore. Heading is the dialog's question in
// the user's words, such as "Undo Bisi's changes?".
type PreviewRequest struct {
	SnapshotID string
	Paths      []string
	SessionID  string
	MessageID  string
	AgentID    string
	Heading    string
	// Generation is set by Begin; the plan read for it carries it back.
	Generation uint64
}

// ApplyRequest restores the reviewed plan with the chosen files.
type ApplyRequest struct {
	PlanID  string
	Choices []localhistory.RestoreChoice
}

// Screen is the body of the Restore preview dialog. It lists the files a
// restore changes with a check box each, shows the selected file's diff, and
// restores only with Restore. Its state grants no authority: the owner plans,
// applies, keeps receipts and checks generations.
type Screen struct {
	ui.Base
	tokens      *ui.TokenSet
	list        *changeList
	listBar     *ui.ScrollbarControl
	diff        *changeDiff
	files       map[string]gitdiff.File // the prepared change of each path
	bar         *ui.ActionBar
	request     PreviewRequest
	plan        *localhistory.RestorePlan
	selected    map[string]bool
	exact       map[string]bool
	loading     bool
	applying    bool
	errorText   string
	status      string
	lastRestore *localhistory.RestoreResult
	incomplete  bool
	requestID   string
	generation  uint64
	divider     *ui.SplitDivider
	phone       bool // setPhone
}

// New builds an empty dialog body that shows it is reading the plan.
func New(th *theme.Theme) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	s := &Screen{Base: ui.NewBase(ScreenID), tokens: tokens, selected: map[string]bool{}, exact: map[string]bool{}, loading: true}
	split := ui.NewSplitModel(ui.Horizontal)
	split.SetMinSizes(22, 32)
	split.SetDefaultSize(func(w int) int { return max(30, min(w*2/5, 56)) })
	s.divider = ui.NewSplitDivider(ui.NewID(ScreenID, "divider"), split)
	s.divider.SetColorRole(ui.ColorPopupDivider)
	s.divider.SetSurfaceBackground(ui.ColorPopupBg)
	s.list = &changeList{List: ui.NewList(ListID, tokens), owner: s}
	s.list.SetWrap(false)
	s.list.SetActivateAction(toggleRow)
	s.list.SetActivateOnClick(true)
	s.list.SetDefaultRowBackground(ui.ColorPopupBg)
	s.listBar = ui.NewScrollbarControl(ScrollbarID, s.list.Scroll(), tokens)
	s.diff = &changeDiff{gitdiff.New(DiffID, tokens)}
	s.diff.SetReviewOnly(ui.ColorPopupBg)
	s.bar = ui.NewActionBar(ActionsID, tokens)
	s.bar.SetShowRule(true)
	s.bar.SetSurfaceBackground(ui.ColorPopupBg)
	s.bar.SetCancelAction(barCancel)
	s.SetTokens(tokens)
	s.sync()
	return s
}

// SetTokens applies a theme.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	s.divider.SetTokens(tokens)
	s.list.SetTokens(tokens)
	s.listBar.SetTokens(tokens)
	s.listBar.SetSurfaceBackground(ui.ColorPopupBg)
	s.diff.SetTokens(tokens)
	s.bar.SetTokens(tokens)
}

// Begin shows that request's plan is being read.
func (s *Screen) Begin(request PreviewRequest) {
	if s.requestID != "" {
		return // An unknown outcome allows only checking that outcome.
	}
	s.generation++
	request.Generation = s.generation
	s.request = request
	s.plan, s.lastRestore, s.errorText, s.status = nil, nil, "", ""
	s.loading, s.applying = true, false
	s.sync()
}

// FocusedAction is the action of the focused button: Restore, Cancel, Undo
// this restore or Check the result.
func (s *Screen) FocusedAction() string { return s.bar.FocusedAction() }

// Restoring reports whether the focused button applies the reviewed plan.
func (s *Screen) Restoring() bool { return s.bar.FocusedAction() == barRestore }

// Request is what the dialog previews.
func (s *Screen) Request() PreviewRequest { return s.request }

// PreferredFocus is the file list, so the review starts with the files;
// without files to review it is the buttons.
func (s *Screen) PreferredFocus() ui.ComponentID {
	if s.plan == nil || len(s.plan.Changes) == 0 {
		return ActionsID
	}
	return ListID
}

// Children are the list, the diff and the actions.
func (s *Screen) Children() []ui.Component {
	var children []ui.Component
	for _, child := range []ui.Component{s.list, s.listBar, s.diff, s.divider, s.bar} {
		if !child.Bounds().Empty() {
			children = append(children, child)
		}
	}
	return children
}

// ComparisonDocuments is the diff of the selected file.
func (s *Screen) ComparisonDocuments() []*gitdiff.Document {
	return []*gitdiff.Document{s.diff.Document}
}

// Measure prefers room for the list and a readable diff.
func (s *Screen) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	if ctx.Phone() {
		return s.measurePhone(ctx, cs)
	}
	return cs.ClampSize(ui.Size{W: 100, H: 30})
}

const reviewHeader = 3 // question, detail, gap

// Layout places the question, the list beside or above the diff, and the
// action row at the bottom.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	for _, child := range []ui.Component{s.list, s.listBar, s.diff, s.divider, s.bar} {
		child.Layout(ctx, ui.Rect{})
	}
	s.setPhone(ctx.Phone())
	if s.phone {
		s.layoutPhone(ctx, r.W, r.H)
		return
	}
	barH := min(r.H, s.bar.PreferredHeightAtWidth(r.W))
	s.bar.Layout(ctx, ui.Rect{Y: r.H - barH, W: r.W, H: barH})
	top := min(reviewHeader, r.H-barH)
	bodyH := max(0, r.H-barH-top)
	if s.plan == nil || len(s.plan.Changes) == 0 || bodyH < 3 {
		return
	}
	listRect := ui.Rect{Y: top, W: r.W, H: bodyH}
	var diffRect ui.Rect
	if r.W >= 90 {
		listRect, diffRect = s.divider.LayoutSplit(ctx, listRect)
	} else {
		listH := min(len(s.plan.Changes), max(2, bodyH/3))
		listRect.H = listH
		diffRect = ui.Rect{Y: top + listH + 1, W: r.W, H: max(0, bodyH-listH-1)}
	}
	barW := 0
	if s.listBar.NeededForViewport(listRect.H) {
		barW = ui.ScrollbarWidth
	}
	s.list.Layout(ctx, ui.Rect{X: listRect.X, Y: listRect.Y, W: max(0, listRect.W-barW), H: listRect.H})
	s.listBar.Layout(ctx, ui.Rect{X: listRect.X + listRect.W - barW, Y: listRect.Y, W: barW, H: listRect.H})
	s.diff.Layout(ctx, diffRect)
}

// Paint draws the question, the detail line and the rule in the stacked layout.
func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := s.Bounds()
	bg := s.tokens.Color(ui.ColorPopupBg)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	x, y := ox+r.X, oy+r.Y
	if s.phone {
		s.paintPhone(buf, x, y, r.W, bg)
		return
	}
	question, detail, role := s.text()
	buf.WriteString(x, y, truncate(question, r.W), s.tokens.Color(ui.ColorFg), bg, cell.AttrBold)
	if r.H > 1 {
		buf.WriteString(x, y+1, truncate(detail, r.W), s.tokens.Color(role), bg, 0)
	}
	if diff := s.diff.Bounds(); diff.X == 0 && !diff.Empty() && diff.Y > 0 {
		line := s.tokens.Color(ui.ColorPopupDivider)
		for col := 0; col < r.W; col++ {
			buf.Set(x+col, y+diff.Y-1, cell.NewCell('─', line, bg, 0))
		}
	}
}

// text is the question, the detail line and its color for the state.
func (s *Screen) text() (string, string, ui.SemanticColor) {
	question := s.request.Heading
	if question == "" {
		question = "Restore files?"
	}
	switch {
	case s.requestID != "":
		return "Check the restore result", s.errorText, ui.ColorWarning
	case s.lastRestore != nil:
		return s.status, "Undo this restore puts back the files as they were before it.", ui.ColorMuted
	case s.applying:
		return question, "Restoring the files…", ui.ColorMuted
	case s.loading:
		return question, "Preparing the restore preview…", ui.ColorMuted
	case s.errorText != "":
		return question, s.errorText, ui.ColorError
	case s.plan == nil:
		return question, "", ui.ColorMuted
	case len(s.plan.Changes) == 0:
		if s.plan.MessageID != "" {
			return question, "These changes are already undone. No file needs to change.", ui.ColorMuted
		}
		return question, "The files already match this point. No file needs to change.", ui.ColorMuted
	case s.status != "":
		return question, s.status, ui.ColorWarning
	}
	if exact := s.exactCount(); exact > 0 {
		return question, fmt.Sprintf("Later edits in %s will be lost. Crude keeps a copy of the current files first.", fileCount(exact)), ui.ColorWarning
	}
	return question, "Choose the files to restore. Crude keeps a copy of the current files first.", ui.ColorMuted
}

func (s *Screen) exactCount() int {
	n := 0
	for path, exact := range s.exact {
		if exact && s.selected[path] {
			n++
		}
	}
	return n
}

func (s *Screen) choices() []localhistory.RestoreChoice {
	if s.plan == nil {
		return nil
	}
	choices := make([]localhistory.RestoreChoice, 0, len(s.plan.Changes))
	for _, c := range s.plan.Changes {
		if s.selected[c.Path] {
			choices = append(choices, localhistory.RestoreChoice{Path: c.Path, Exact: s.exact[c.Path]})
		}
	}
	return choices
}

// sync rebuilds the action row for the state. Cancel stays focused while a
// restore is possible, so a stray Enter never changes files.
func (s *Screen) sync() {
	button := func(label, action string, variant ui.ButtonVariant, enabled bool) ui.ActionBarButton {
		return ui.ActionBarButton{Label: label, Action: action, Variant: variant, Enabled: enabled}
	}
	switch {
	case s.requestID != "":
		s.bar.SetButtons(button("Check the result", barCheck, ui.VariantPrimary, !s.loading), button("Close", barCancel, ui.VariantSecondary, true))
		s.bar.FocusFirst()
	case s.lastRestore != nil:
		s.bar.SetButtons(button("Undo this restore", barUndo, ui.VariantSecondary, s.lastRestore.SafetySnapshotID != ""), button("Close", barCancel, ui.VariantSecondary, true))
		s.bar.FocusLast()
	case s.applying:
		s.bar.SetButtons(button("Restoring…", barRestore, ui.VariantPrimary, false))
	case s.plan != nil && len(s.plan.Changes) > 0:
		count := len(s.choices())
		label, variant := "Restore "+fileCount(count), ui.VariantPrimary
		if count == 0 {
			label = "Restore files"
		}
		if s.exactCount() > 0 {
			variant = ui.VariantDanger
		}
		s.bar.SetButtons(button(label, barRestore, variant, count > 0), button("Cancel", barCancel, ui.VariantSecondary, true))
		s.bar.FocusLast()
	case s.loading:
		s.bar.SetButtons(button("Cancel", barCancel, ui.VariantSecondary, true))
	default:
		s.bar.SetButtons(button("Close", barCancel, ui.VariantSecondary, true))
	}
	s.bar.SetHint(s.hint())
}

func (s *Screen) hint() string {
	if s.plan == nil || len(s.plan.Changes) == 0 || s.applying || s.lastRestore != nil || s.requestID != "" {
		return ""
	}
	for _, c := range s.plan.Changes {
		if c.ConflictReason != "" && c.ExactAllowed {
			return "space select · e replace later edits · esc cancel"
		}
	}
	return "space select · esc cancel"
}

// Handle owns the dialog keys; the list, diff and actions handle the rest.
func (s *Screen) Handle(_ ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.Kind == ui.EventCustom {
		switch msg := evt.Custom.(type) {
		case PlanMsg:
			s.setPlan(msg)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
		case AppliedMsg:
			s.setApplied(msg)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
		}
		return ui.EventResult{}
	}
	if !evt.IsKey() {
		return ui.EventResult{}
	}
	switch evt.Key.String() {
	case "esc":
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "window.close"}}
	case "u", "U":
		if s.lastRestore != nil && s.lastRestore.SafetySnapshotID != "" {
			return s.HandleAction(ui.EventContext{}, ui.Action{ID: barUndo})
		}
	}
	return ui.EventResult{}
}

// focusTo moves keyboard focus inside the dialog: list, diff, then actions.
func focusTo(id ui.ComponentID) ui.EventResult {
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: id}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
}

// HandleAction turns the action row, list rows and the diff into intents.
func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case ui.ActionSplitResize:
		return ui.EventResult{Handled: true}
	case barCancel:
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "window.close"}}
	case barRestore:
		if s.plan == nil || s.loading || s.applying || s.requestID != "" {
			return ui.EventResult{Handled: true}
		}
		choices := s.choices()
		if len(choices) == 0 {
			s.status = "Select a file to restore. Press Space to select it."
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
		s.applying = true
		s.sync()
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionApply, Payload: ApplyRequest{PlanID: s.plan.ID, Choices: choices}}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	case barUndo:
		if s.lastRestore == nil || s.lastRestore.SafetySnapshotID == "" {
			return ui.EventResult{Handled: true}
		}
		s.Begin(PreviewRequest{SnapshotID: s.lastRestore.SafetySnapshotID, Heading: "Undo this restore?"})
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionPreview, Payload: s.request}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	case barCheck:
		if s.requestID == "" || s.loading {
			return ui.EventResult{Handled: true}
		}
		s.loading = true
		s.sync()
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionCheck, Payload: s.requestID}, Invalidate: ui.InvalidatePaint}
	case toggleRow:
		s.toggleSelected()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	case "actionbar.exit.forward":
		if s.list.Bounds().Empty() {
			return ui.EventResult{Handled: true}
		}
		return focusTo(ListID)
	case "actionbar.exit.backward":
		if s.diff.Bounds().Empty() {
			return ui.EventResult{Handled: true}
		}
		return focusTo(DiffID)
	}
	return ui.EventResult{Action: &action}
}

// CancelPointerCapture ends a scrollbar drag when the dialog closes.
func (s *Screen) CancelPointerCapture() {
	s.listBar.CancelPointerCapture()
	s.diff.CancelPointerCapture()
}

func (s *Screen) setPlan(msg PlanMsg) {
	if s.requestID != "" || msg.Generation != s.request.Generation {
		return
	}
	s.loading, s.applying, s.status = false, false, ""
	s.errorText = msg.Error
	if msg.Error != "" {
		s.plan = nil
		s.sync()
		return
	}
	plan := msg.Plan
	s.plan, s.files = &plan, msg.Files
	s.selected, s.exact = map[string]bool{}, map[string]bool{}
	for _, c := range plan.Changes {
		if c.UnsafeReason == "" && c.ConflictReason == "" {
			s.selected[c.Path] = true
		}
	}
	s.rebuildPlan()
	s.list.SelectIndex(0)
	s.showSelected()
	s.sync()
}

func (s *Screen) setApplied(msg AppliedMsg) {
	s.loading, s.applying = false, false
	switch {
	case msg.RequestID != "":
		s.requestID, s.errorText = msg.RequestID, msg.Error
		s.plan, s.lastRestore = nil, nil
	case msg.Error != "":
		// A refusal invalidates the reviewed plan; restoring needs a new
		// preview of the current files.
		s.requestID, s.plan, s.lastRestore = "", nil, nil
		s.errorText = msg.Error + " Close this preview and open it again to review the current files."
	default:
		s.errorText, s.requestID = "", ""
		result := msg.Result
		s.lastRestore, s.plan, s.incomplete = &result, nil, msg.Incomplete
		s.status = "Restored " + fileCount(len(result.Paths)) + "."
		if msg.Incomplete {
			s.status = "The restore did not complete. Undo this restore puts back the files as they were."
		}
		if msg.Warning != "" {
			s.status += " " + msg.Warning
		}
	}
	s.list.SetItems(nil)
	s.diff.SetFiles(nil)
	s.sync()
}

func (s *Screen) rebuildPlan() {
	if s.plan == nil {
		return
	}
	items := make([]ui.ListItem, 0, len(s.plan.Changes))
	for _, c := range s.plan.Changes {
		mark := "[ ]"
		if s.selected[c.Path] {
			mark = "[x]"
		}
		row := ui.ListItem{ID: c.Path, Label: mark + " " + c.Path, FilePath: c.Path, Detail: s.changeDetail(c), Disabled: c.UnsafeReason != "", Payload: c}
		if s.phone {
			row = s.phoneRow(row, c)
		}
		items = append(items, row)
	}
	s.list.SetItemsStable(items)
}

func (s *Screen) changeDetail(c localhistory.Change) string {
	exact := s.exact[c.Path]
	switch {
	case c.UnsafeReason != "":
		return "cannot restore: " + c.UnsafeReason
	case c.ConflictReason != "" && exact:
		return "replace · later edits are lost"
	case c.ConflictReason != "" && c.ExactAllowed && s.phone:
		return "changed later"
	case c.ConflictReason != "" && c.ExactAllowed:
		return "changed later · e to replace"
	case c.ConflictReason != "":
		return "changed later"
	case c.AutoMerged:
		return "keeps later edits"
	case c.MovePeer != "":
		return "moves with " + c.MovePeer
	}
	switch c.Action {
	case localhistory.ChangeCreate:
		return "comes back"
	case localhistory.ChangeDelete:
		return "is removed"
	}
	return "restored"
}

func (s *Screen) selectedChange() (localhistory.Change, bool) {
	item, ok := s.list.Selected()
	if !ok {
		return localhistory.Change{}, false
	}
	c, ok := item.Payload.(localhistory.Change)
	return c, ok
}

// showSelected shows the selected file's diff.
func (s *Screen) showSelected() {
	c, ok := s.selectedChange()
	if !ok {
		s.diff.SetEmptyText("Select a file to see what changes.")
		s.diff.SetFiles(nil)
		return
	}
	empty := "Only the file's type or permissions change."
	if c.Action == localhistory.ChangeDelete {
		empty = "This file is removed."
	}
	if text := strings.TrimSpace(c.TextDiff); text != "" {
		empty = text // the store names a change that has no lines to show
	}
	s.diff.SetEmptyText(empty)
	if file, ok := s.files[c.Path]; ok {
		s.diff.SetFiles([]gitdiff.File{file})
		return
	}
	s.diff.SetFiles(nil)
}

func (s *Screen) toggleSelected() {
	c, ok := s.selectedChange()
	if !ok || c.UnsafeReason != "" || s.applying {
		return
	}
	if s.phone && c.ConflictReason != "" && c.ExactAllowed {
		s.toggleExact() // the detail line then says that later edits are lost
		return
	}
	if c.ConflictReason != "" && !s.exact[c.Path] {
		s.status = "This file changed later. Press E to replace it, or leave it as it is."
		if !c.ExactAllowed {
			s.status = "This file changed later and cannot be replaced safely."
		}
		return
	}
	selected := !s.selected[c.Path]
	paths := c.AtomicPaths
	if len(paths) == 0 {
		paths = []string{c.Path}
	}
	for _, path := range paths {
		s.selected[path] = selected
	}
	s.status = ""
	s.rebuildPlan()
	s.sync()
}

func (s *Screen) toggleExact() {
	c, ok := s.selectedChange()
	if !ok || c.ConflictReason == "" || !c.ExactAllowed || s.applying {
		return
	}
	s.exact[c.Path] = !s.exact[c.Path]
	s.selected[c.Path] = s.exact[c.Path]
	s.status = ""
	s.rebuildPlan()
	s.sync()
}

// Semantics names the dialog body.
func (s *Screen) Semantics() ui.Semantics {
	question, detail, _ := s.text()
	return ui.Semantics{Role: ui.RoleGroup, Label: question, Description: detail}
}

// changeList is the file list. Space and Enter tick a file; E replaces a file
// that changed later; moving the selection shows that file's diff.
type changeList struct {
	*ui.List
	owner *Screen
}

func (l *changeList) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() {
		switch evt.Key.String() {
		case "tab":
			return focusTo(DiffID)
		case "shift+tab":
			return focusTo(ActionsID)
		case "space", " ":
			l.owner.toggleSelected()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		case "e", "E":
			l.owner.toggleExact()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
	}
	before := l.SelectedIndex()
	result := l.List.Handle(ctx, evt)
	if l.owner.phone && evt.Kind == ui.EventMouseClick && ctx.LocalX >= phoneCheckCols {
		result.Action = nil // the row shows its changes; the check box chooses the file
	}
	if l.SelectedIndex() != before {
		l.owner.showSelected()
		result.Handled = true
		result.Invalidate |= ui.InvalidatePaint
	}
	return result
}

// changeDiff is the change of the selected file. Tab leaves it for the buttons.
type changeDiff struct{ *gitdiff.Document }

func (d *changeDiff) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() {
		switch evt.Key.String() {
		case "tab":
			return focusTo(ActionsID)
		case "shift+tab":
			return focusTo(ListID)
		}
	}
	return d.Document.Handle(ctx, evt)
}

// PlanReady is the message for a finished plan, with its changes prepared for
// the screen. Call it off the UI goroutine.
func PlanReady(plan localhistory.RestorePlan, generation uint64) PlanMsg {
	files := make(map[string]gitdiff.File, len(plan.Changes))
	for _, c := range plan.Changes {
		if prepared, err := gitdiff.PatchFiles(c.TextDiff); err == nil && len(prepared) == 1 {
			file := prepared[0]
			file.Change.Path, file.Comparison.Path = c.Path, c.Path
			switch c.Action {
			case localhistory.ChangeCreate:
				file.Change.Code = "A"
			case localhistory.ChangeDelete:
				file.Change.Code = "D"
			}
			files[c.Path] = file
		}
	}
	return PlanMsg{Plan: plan, Files: files, Generation: generation}
}

func truncate(text string, width int) string { return rendering.TruncateVisual(text, width, "…") }

// PointTime names when a history point was recorded: today and yesterday by
// name, other days by date.
func PointTime(at, now time.Time) string {
	return strings.Join(strings.Fields(snapshotTime(at, now)), " ")
}

func snapshotTime(at, now time.Time) string {
	const day = "2006-01-02"
	switch at.Format(day) {
	case now.Format(day):
		return "Today     " + at.Format("15:04:05")
	case now.AddDate(0, 0, -1).Format(day):
		return "Yesterday " + at.Format("15:04:05")
	}
	if at.Year() == now.Year() {
		return at.Format("Jan 02    15:04:05")
	}
	return at.Format("2006-01-02 15:04")
}

func countLabel(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func fileCount(n int) string { return countLabel(n, "file") }

var _ ui.Parent = (*Screen)(nil)
var _ ui.ActionHandler = (*Screen)(nil)
