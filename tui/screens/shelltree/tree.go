// Package shelltree provides the native file-tree sidebar shell surface.
package shelltree

import (
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/filetree"
	"crude/tui/screens/panelchrome"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

const (
	ScreenID    ui.ComponentID = "shelltree"
	FilterID    ui.ComponentID = "shelltree/filter"
	TreeID      ui.ComponentID = "shelltree/tree"
	ScrollbarID ui.ComponentID = "shelltree/scrollbar"
	DividerID   ui.ComponentID = "shelltree/divider"
)

// Screen paints the workspace file tree, gutter, scrollbar, and divider.
type Screen struct {
	ui.Base
	th                *theme.Theme
	tokens            *ui.TokenSet
	model             *filetree.Model
	searchModel       *filetree.Model
	searchActive      bool
	resultQuery       string
	pathSearchHandler func(string) tea.Cmd
	icons             *filetree.IconResolver
	cfg               filetree.PaintConfig
	width             int
	height            int
	visible           bool
	breadcrumb        string
	viewportContext   filetree.TreeViewportContext
	revealCursor      bool // next layout, after accounting for the sticky path

	press   *treePress
	marks   ui.RowMarks
	compact bool
	// phone lays the tree out for a finger: the phone search bar, one
	// touch target per file and the phone row painter.
	phone bool

	filter    *treeFilterField
	tree      *fileTreeView
	scrollbar *ui.ScrollbarControl
	layoutCtx ui.LayoutContext // of the last Layout
	split     *ui.SplitModel
	divider   *ui.SplitDivider
}

type treeFilterField struct {
	ui.Base
	field *ui.FilterField
	owner *Screen
}

type fileTreeView struct {
	ui.Base
	owner      *Screen
	tree       *ui.Tree
	breadcrumb *ui.Breadcrumbs
	wheel      ui.WheelRest
}

func newFileTreeView(owner *Screen, tree *ui.Tree) *fileTreeView {
	trail := ui.NewBreadcrumbs(ui.NewID(TreeID, "breadcrumb"))
	trail.SetWheelTarget(TreeID)
	return &fileTreeView{Base: ui.NewBase(TreeID), owner: owner, tree: tree, breadcrumb: trail}
}

// AheadScroll implements ui.AheadPainter.
func (v *fileTreeView) AheadScroll() (*ui.ScrollModel, ui.Rect) { return v.tree.AheadScroll() }

// AheadReady implements ui.AheadPainter.
func (v *fileTreeView) AheadReady(row int) bool { return v.tree.AheadReady(row) }

// PaintAhead implements ui.AheadPainter.
func (v *fileTreeView) PaintAhead(buf *surface.CellBuffer, first, rows, width int, ctx ui.PaintContext) {
	v.tree.PaintAhead(buf, first, rows, width, ctx)
}

func (s *Screen) displayModel() *filetree.Model {
	if s != nil && s.searchActive && s.searchModel != nil {
		return s.searchModel
	}
	if s == nil {
		return nil
	}
	return s.model
}

// Keep the last paint while a search runs, but don't send keys to stale rows.
func (s *Screen) awaitingResults() bool {
	return s.searchActive && (s.searchModel == nil || s.resultQuery != s.filter.field.Value())
}

func focusControl(id ui.ComponentID) ui.EventResult {
	return ui.EventResult{
		Handled:    true,
		Action:     &ui.Action{ID: "ui.focus", Payload: id},
		Invalidate: ui.InvalidateFocus | ui.InvalidatePaint,
	}
}

func searchTab(key tea.KeyPressMsg) bool {
	return key.Code == tea.KeyTab && key.Mod&^tea.ModShift == 0
}

func typeToFilter(key tea.KeyPressMsg) bool {
	return key.Text != "" && key.Mod&(tea.ModCtrl|tea.ModAlt|tea.ModSuper) == 0
}

func (v *fileTreeView) Children() []ui.Component {
	if v.breadcrumb.Bounds().Empty() {
		return nil
	}
	return []ui.Component{v.breadcrumb}
}

// RowAnchor is the row that the keys act on: a prompt about a file opens there.
func (v *fileTreeView) RowAnchor() (ui.Rect, bool) { return v.tree.RowAnchor() }

func (v *fileTreeView) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return v.tree.Measure(ui.LayoutContext{}, cs)
}

func (v *fileTreeView) Layout(ctx ui.LayoutContext, r ui.Rect) {
	v.SetBounds(r)
	v.tree.Layout(ctx, r)
	if v.owner.breadcrumb == "" {
		v.breadcrumb.Layout(ctx, ui.Rect{})
		return
	}
	projection := v.owner.viewportContext
	labels, sep := projection.BreadcrumbParts()
	v.breadcrumb.SetAppearance(v.owner.tokens, ui.ColorBg, ui.ColorMuted, true)
	v.breadcrumb.SetTrail(labels, sep, "tree.breadcrumb.reveal", len(labels))
	if projection.BreadcrumbPath(0) == "" {
		v.breadcrumb.SkipParents(1)
	}
	v.breadcrumb.Layout(ctx, ui.Rect{W: r.W, H: min(r.H, 1)})
}

func (v *fileTreeView) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	// Hovering a breadcrumb cannot retain the previous file row's hover.
	v.tree.SyncHover(-1)
	if ctx.Hovered {
		if model := v.owner.displayModel(); model != nil {
			v.tree.SyncHover(model.Hover.Index)
		}
	}
	if v.owner.awaitingResults() {
		ctx.Focused = false
	}
	v.tree.Paint(buf, ox, oy, ctx)
	v.paintFilterEmptyState(buf, ox, oy)
	v.paintDrag(buf, ox, oy)
}

// paintFilterEmptyState shows a hint row when an active filter matches
// nothing, so the sidebar does not silently go blank.
func (v *fileTreeView) paintFilterEmptyState(buf *surface.CellBuffer, ox, oy int) {
	if v.owner == nil || v.owner.displayModel() == nil || buf == nil {
		return
	}
	model := v.owner.displayModel()
	if (!v.owner.searchActive && model.Filter() == "") || len(model.VisibleNodes()) > 0 {
		return
	}
	r := v.Bounds()
	if r.Empty() {
		return
	}
	tokens := v.owner.tokens
	ui.NoMatches.Paint(buf, ox, oy, r, tokens, tokens.Color(ui.ColorBg), v.owner.phone)
}

func (v *fileTreeView) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	index, ok := action.Payload.(int)
	if action.ID != "tree.breadcrumb.reveal" || !ok {
		return ui.EventResult{}
	}
	path := v.owner.viewportContext.BreadcrumbPath(index)
	if model := v.owner.displayModel(); path != "" && model != nil {
		// The nearest preceding occurrence owns the visible branch.
		for i := model.ScrollOffset() - 1; i >= 0; i-- {
			if node := model.VisibleNodeAt(i); node != nil && node.Path == path {
				model.SetCursorIndex(i)
				model.SetScrollOffset(i)
				v.owner.clearHover()
				v.owner.syncFromModel()
				return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: v.ID()}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
			}
		}
	}
	return ui.EventResult{Handled: true}
}

func (v *fileTreeView) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if v.owner == nil || v.owner.displayModel() == nil {
		return ui.EventResult{}
	}
	model := v.owner.displayModel()
	localY := ctx.LocalY
	if v.owner.breadcrumb != "" {
		localY--
	}
	localY = v.owner.fileRow(localY)
	// A press owns motion and release wherever the pointer goes, including
	// the breadcrumb row and outside the tree.
	if v.owner.press != nil && (evt.Kind == ui.EventMouseMotion || evt.Kind == ui.EventMouseRelease) {
		if res, ok := v.handlePointer(ctx, evt, localY); ok {
			return res
		}
	}
	localY = ctx.LocalY
	// ctx.LocalY comes from the Host hit tree relative to the tree view's own
	// screen rect. The shell places that rect BELOW the filter row (treeY=1),
	// and the filter row is a sibling painted by the Screen above this rect;
	// it is not inside the tree view's bounds. So Host-local Y 0 is already
	// the first tree row and no filter offset may be applied. Only the
	// breadcrumb is mounted inside the tree view's own rect (as its
	// first row), so that one offset translates Host-local row into the
	// filetree model's item-row space.
	if v.owner.breadcrumb != "" && evt.IsMouse() && evt.Kind != ui.EventMouseWheel {
		if localY == 0 {
			v.owner.clearHover()

			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
		localY--
	}
	localY = v.owner.fileRow(localY)
	if evt.IsKey() {
		key := evt.Key
		if searchTab(key) {
			return focusControl(FilterID)
		}
		if key.Code == '.' && key.Mod.Contains(tea.ModCtrl) {
			cmd := v.owner.SetShowHidden(!v.owner.model.ShowHidden())
			return ui.EventResult{Handled: true, Cmd: cmd, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
		}
		if v.owner.searchActive || model.FilterActive() {
			empty := v.owner.awaitingResults() || model.VisibleNodeCount() == 0
			if key.Code == tea.KeyUp && key.Mod == 0 && (empty || model.AtSearchStart()) {
				return focusControl(FilterID)
			}
			if empty && key.Code != tea.KeyEsc {
				if typeToFilter(key) || key.Code == tea.KeyBackspace {
					return v.owner.filter.editFromTree(evt)
				}
				return ui.EventResult{Handled: true}
			}
		}
	}
	if !model.FilterActive() || evt.IsMouse() || evt.IsKey() && evt.Key.Code == tea.KeyEsc && v.owner.marks.Count() > 0 {
		if res, ok := v.owner.rowGroup(model).Handle(ctx, evt); ok {
			v.owner.syncFromModel()
			return res
		}
	}
	if evt.Kind == ui.EventMouseClick {
		if res, ok := v.handlePointer(ctx, evt, localY); ok {
			return res
		}
	}
	switch evt.Kind {
	case ui.EventKey:
		if id := fileKeyAction(evt.Key); id != "" && !model.FilterActive() {
			if node := model.SelectedNode(); node != nil || id == ActionPaste || id == ActionUndo {
				path := ""
				if node != nil {
					path = node.Path
				}
				return ui.EventResult{Handled: true, Action: &ui.Action{ID: id, Payload: path}}
			}
		}
		if evt.Key.Code == tea.KeyEsc && (v.owner.searchActive || model.FilterActive()) {
			return v.owner.filter.Handle(ui.EventContext{Focused: true}, evt)
		}
		if typeToFilter(evt.Key) {
			return v.owner.filter.editFromTree(evt)
		}
		filterWas := model.FilterActive()
		before := model.CursorIndex()
		offset := model.ScrollOffset()
		cmd := model.Update(filetree.TreeKeyPressMsg{Key: evt.Key})
		if !filterWas && evt.Key.Mod.Contains(tea.ModShift) && before != model.CursorIndex() {
			g := v.owner.rowGroup(model)
			g.Marks.Extend(len(g.Rows), before, model.CursorIndex(), g.Key)
		}
		v.owner.syncFromModel()
		inv := ui.InvalidatePaint
		if model.ScrollOffset() != offset {
			v.owner.revealCursor = true
			inv |= ui.InvalidateLayout
		}
		var action *ui.Action
		if !filterWas && model.FilterActive() {
			action = &ui.Action{ID: "ui.focus", Payload: FilterID}
			inv |= ui.InvalidateFocus
		}
		return ui.EventResult{Handled: true, Cmd: cmd, Action: action, Invalidate: inv}
	default:
		var cmd tea.Cmd
		inv := ui.InvalidatePaint
		if evt.Kind == ui.EventMouseWheel {
			model.ScrollBy(v.wheel.Items(evt, v.owner.pitch()))
			v.owner.clearHover()
			inv |= ui.InvalidateLayout
		} else {
			cmd = model.Update(filetree.TreeMouseMsg{Mouse: translateMouseY(evt, localY)})
		}
		v.owner.syncFromModel()
		return ui.EventResult{Handled: true, Cmd: cmd, Invalidate: inv}
	}
}

func (v *fileTreeView) Semantics() ui.Semantics { return v.tree.Semantics() }

// fileRow maps a row inside the file list to the file it shows: a phone
// file takes a whole touch target. Rows above the list stay negative.
func (s *Screen) fileRow(y int) int {
	if y < 0 {
		return y
	}
	return y / s.pitch()
}

func translateMouseY(evt ui.Event, y int) tea.Msg {
	switch evt.Kind {
	case ui.EventMouseClick:
		m := evt.MouseClick
		return tea.MouseClickMsg{X: m.X, Y: y, Button: m.Button}
	case ui.EventMouseMotion:
		m := evt.MouseMotion
		return tea.MouseMotionMsg{X: m.X, Y: y, Button: m.Button}
	case ui.EventMouseRelease:
		m := evt.MouseRelease
		return tea.MouseReleaseMsg{X: m.X, Y: y, Button: m.Button}
	}
	return evt.Custom
}

// New creates a shell tree screen bound to model.
func New(th *theme.Theme, model *filetree.Model) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	s := &Screen{
		Base:    ui.NewBase(ScreenID),
		th:      th,
		tokens:  tokens,
		model:   model,
		visible: true,
	}
	s.applyConfig()
	s.filter = &treeFilterField{
		Base:  ui.NewBase(FilterID),
		field: ui.NewFilterField(FilterID, tokens),
		owner: s,
	}
	s.filter.field.SetPrompt(ui.SearchGlyphEnd(tokens))
	s.filter.field.SetPromptPlacement(ui.PromptEnd)
	s.syncSearchPlaceholder()
	s.filter.field.OnChanged(func(value string) {
		if s.model == nil {
			return
		}
		if !s.model.FilterActive() {
			_ = s.model.EnterFilterMode()
		}
		if s.pathSearchHandler != nil {
			return
		}
		s.model.SetFilter(value)
		s.revealCursor = value != ""
		s.syncFromModel()
	})
	s.split = ui.NewSplitModel(ui.Horizontal)
	s.split.SetMinSizes(12, 0)
	s.divider = ui.NewSplitDivider(DividerID, s.split)
	s.divider.SetTokens(tokens)
	s.divider.SetForeground(tokens.TreeBorderFg())
	s.rebuildTree()
	return s
}

// SetPathSearchHandler installs the app-owned asynchronous path search route.
// A nil handler preserves the legacy in-memory filter behavior for isolated
// screen users.
func (s *Screen) SetPathSearchHandler(fn func(string) tea.Cmd) {
	if s != nil {
		s.pathSearchHandler = fn
	}
}

// SetShowHidden updates both the retained tree and its search projection. A
// recursive search must be rerun because its catalog is visibility-specific.
func (s *Screen) SetShowHidden(show bool) tea.Cmd {
	if s == nil || s.model == nil || s.model.ShowHidden() == show {
		return nil
	}
	s.model.SetShowHidden(show)
	if s.searchModel != nil {
		s.searchModel.SetShowHidden(show)
	}
	s.syncFromModel()
	if s.searchActive && s.pathSearchHandler != nil {
		return s.pathSearchHandler(s.filter.field.Value())
	}
	return nil
}

// Programmatic searches set the same editor as typing. Replacing an unchanged
// value would discard the caret, selection and undo history.
func (s *Screen) setPathQuery(query string) {
	s.searchActive = strings.TrimSpace(query) != ""
	if s.filter != nil && s.filter.field.Value() != query {
		s.filter.field.SetValue(query)
	}
}

// BeginPathSearch marks the sidebar as presenting the asynchronous path
// projection while retaining the authoritative workspace model.
func (s *Screen) BeginPathSearch(query string) bool {
	if s == nil || s.model == nil {
		return false
	}
	s.setPathQuery(query)
	s.syncFromModel()
	return true
}

// ApplyPathSearch installs a tree-shaped search projection. The authoritative
// workspace model remains available for file operations and status updates.
func (s *Screen) ApplyPathSearch(query string, matches []filetree.PathMatch) bool {
	if s == nil || s.model == nil || strings.TrimSpace(query) == "" {
		return false
	}
	s.setPathQuery(query)
	before := s.searchModel
	same := s.resultQuery == query && before != nil
	s.resultQuery = query
	s.searchModel = filetree.NewSearchModelFromBase(s.model, matches)
	if same { // the files changed under an open search
		s.searchModel.KeepPlace(before)
	}
	s.rebuildTree()
	s.syncFromModel()
	return true
}

// ClearPathSearch restores the persistent workspace tree and its state.
func (s *Screen) ClearPathSearch() {
	if s == nil {
		return
	}
	s.setPathQuery("")
	s.resultQuery = ""
	s.searchModel = nil
	if s.model != nil {
		s.model.ClearFilter()
	}
	s.rebuildTree()
	s.syncFromModel()
}

// RefreshStatus keeps filtered rows in step with the authoritative tree without
// reconstructing the user's search, selection or scroll position.
func (s *Screen) RefreshStatus() {
	if s.searchModel != nil {
		s.searchModel.RefreshStatusFrom(s.model)
	}
}

func (s *Screen) applyConfig() {
	s.cfg = filetree.PaintConfigFromTheme(s.th)
	if s.model != nil {
		s.icons = s.model.IconResolver()
		if s.icons != nil {
			s.icons.ApplyTheme(s.th)
			s.icons.SetGlyphs(s.th.Glyphs)
		}
	}
}

// rowPainter builds the painter from the theme's configuration. The layout
// owns the phone form of the rows (Screen.phone), so a new theme or a new
// file model never changes it.
func (s *Screen) rowPainter() ui.TreeRowPainter {
	s.cfg.Phone, s.cfg.Inset = s.phone, s.rowMargin()
	paint := filetree.NewTreeRowPainter(s.displayModel(), s.icons, s.cfg)
	return func(buf *surface.CellBuffer, x, y, row, w int, item ui.TreeItem, state ui.TreeRowState, tokens *ui.TokenSet) {
		state.Selected = s.marks.Has(item.ID)
		showMenu := s.compact && !s.phone && (state.Hovered || state.Cursor && s.tree.tree.HoverIndex() < 0)
		g, margin := s.treeGutters(w), s.rowMargin()
		// The tree painter already leaves the last cell clear for the menu.
		paint(buf, x+g.Left, y, row, w-g.Left, item, state, tokens)
		fill := buf.Get(x+g.Left, y+row).BG
		if g.Left > 0 && margin > 0 {
			buf.Set(x, y+row, cell.BlankCell(fill))
		}
		g.Paint(buf, tokens, x+margin, y+row, w-margin, state.Selected, showMenu, fill)
	}
}

// rowMargin is the blank cell before a row. The round end of a filled row
// stands in it, so the text keeps the column of the search above.
func (s *Screen) rowMargin() int {
	if s.phone {
		return 0
	}
	return panelchrome.PadLeft
}

func (s *Screen) treeGutters(width int) ui.RowGutters {
	// A finger long-presses a file for its menu; no menu column.
	g := ui.ResourceGutters(s.tokens, width, true, &s.marks, s.compact && !s.phone)
	g.Right = min(1, g.Right)
	return g
}

func (s *Screen) rebuildTree() {
	s.revealCursor = s.searchModel != nil
	tree := ui.NewTree(TreeID+"/list", s.tokens)
	tree.SetRowPainter(s.rowPainter())
	s.tree = newFileTreeView(s, tree)
	s.scrollbar = ui.NewScrollbarControl(ScrollbarID, tree.Scroll(), s.tokens)
	s.scrollbar.SetPointerTargetSize(ui.ScrollbarWidth)
	s.scrollbar.OnScroll(func(_, _ int) {
		model := s.displayModel()
		if model == nil || s.tree == nil || s.tree.tree == nil {
			return
		}
		filetree.ApplyScrollToModel(model, s.tree.tree.Scroll())
	})
}

// ClearMarks releases the checked rows. It reports whether there were any.
func (s *Screen) ClearMarks() bool {
	marked := s.marks.Count() > 0
	s.marks.Clear()
	return marked
}

// SetModel rebinds the file tree model.
func (s *Screen) SetModel(model *filetree.Model) {
	s.marks.Clear()
	s.model = model
	s.searchModel = nil
	s.setPathQuery("")
	s.resultQuery = ""
	s.applyConfig()
	s.rebuildTree()
	s.syncSearchPlaceholder()
	s.syncFromModel()
}

// SetTokens updates runtime theme tokens.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	if s.tree != nil && s.tree.tree != nil {
		s.tree.tree.SetTokens(tokens)
		s.tree.tree.SetRowPainter(s.rowPainter())
	}
	if s.scrollbar != nil {
		s.scrollbar.SetTokens(tokens)
	}
	if s.filter != nil && s.filter.field != nil {
		s.filter.field.SetTokens(tokens)
		s.filter.field.SetPrompt(ui.SearchGlyphEnd(tokens))
		s.filter.field.SetPromptPlacement(ui.PromptEnd)
	}
	if s.divider != nil {
		s.divider.SetTokens(tokens)
		if tokens != nil {
			s.divider.SetForeground(tokens.TreeBorderFg())
		}
	}
}

// SetTheme replaces the active theme without rebuilding the component tree.
// Replacing children here used to leave zero-bound tree nodes when the host
// only invalidated paint (color-only preset switches), blanking the sidebar.
func (s *Screen) SetTheme(th *theme.Theme) {
	if th == nil {
		return
	}
	s.th = th
	s.tokens = ui.NewTokenSet(th)
	s.applyConfig()
	s.SetTokens(s.tokens)
}

func (s *Screen) SetWidth(w int)    { s.width = w }
func (s *Screen) SetVisible(v bool) { s.visible = v }
func (s *Screen) Visible() bool     { return s.visible }

func (s *Screen) TreeControl() *ui.Tree {
	if s.tree == nil {
		return nil
	}
	return s.tree.tree
}

func (s *Screen) Children() []ui.Component {
	kids := make([]ui.Component, 0, 4)
	if s.filter != nil {
		kids = append(kids, s.filter)
	}
	if s.tree != nil {
		kids = append(kids, s.tree)
	}
	if s.scrollbar != nil {
		kids = append(kids, s.scrollbar)
	}
	if s.divider != nil {
		kids = append(kids, s.divider)
	}
	return kids
}

// SetSplitMaxFirst caps sidebar drag at half the screen (viewmodel supplies
// the live terminal width).
func (s *Screen) SetSplitMaxFirst(n int) {
	if s.split != nil {
		s.split.SetMaxFirst(n)
	}
}

// SplitFirst returns the first-pane size after a divider drag, or 0 when the
// model is still following the laid-out slot width.
func (s *Screen) SplitFirst() int {
	if s.split == nil {
		return 0
	}
	return s.split.FirstSize()
}

func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// Layout fits the filter, sticky path and visible files beside the divider.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.compact = ctx.Compact
	s.layoutCtx = ctx
	if phone := ctx.Phone(); phone != s.phone {
		s.phone = phone
		if s.tree != nil && s.tree.tree != nil {
			s.tree.tree.SetRowPainter(s.rowPainter())
		}
	}
	if s.tree != nil && s.tree.tree != nil {
		s.tree.tree.SetPitch(s.pitch())
	}
	s.SetBounds(r)
	s.width = r.W
	if r.W > 1 && !ctx.Phone() {
		s.width-- // shared divider column
	}
	if r.H > 0 {
		s.height = r.H
	}
	if model := s.displayModel(); model != nil {
		rows := max(1, (r.H-s.topRows())/s.pitch())
		context := s.layoutViewport(model, rows)
		s.viewportContext = context
		s.breadcrumb = context.Breadcrumb
		if s.tree != nil && s.tree.tree != nil {
			if s.cfg.IndentBaseDepth != context.BaseDepth {
				s.cfg.IndentBaseDepth = context.BaseDepth
				s.tree.tree.SetRowPainter(s.rowPainter())
			}
			s.tree.tree.SetBreadcrumb(s.breadcrumb, true)
		}
	}
	s.layoutChildren(r)
	s.syncFromModel()
}

// Choose the file row count before clamping. Clamping to the full height
// first would discard the last offset whenever a path takes the top row.
func (s *Screen) layoutViewport(model *filetree.Model, rows int) filetree.TreeViewportContext {
	count, offset := model.VisibleNodeCount(), model.ScrollOffset()
	// A new projection has not seen the panel height yet. Navigation used
	// the previous height, which can include a row now needed for the path.
	// Resolve that request once, not when a wheel or thumb moves the view.
	reveal := s.revealCursor
	s.revealCursor = false
	if reveal && model.VisibleHeight() == 0 {
		offset = max(0, model.CursorIndex()-rows+1)
	}
	sticky := false
	if rows > 1 && count > rows && offset > 0 && !s.phone {
		// If a drag or End reached the bottom before the path appeared,
		// keep the last file visible when the path takes its row.
		if offset == count-rows && model.VisibleHeight() == rows {
			offset++
		}
		first := model.VisibleNodeAt(min(offset, count-rows+1))
		if first != nil && first.Parent != nil && first.Parent != model.Root {
			rows--
			sticky = true
		}
	}
	if reveal {
		offset = max(offset, model.CursorIndex()-rows+1)
	}
	model.Update(filetree.TreeHeightMsg{Height: rows})
	if offset != model.ScrollOffset() {
		model.SetScrollOffset(offset)
	}
	if sticky {
		return filetree.ViewportContext(model, rows, panelchrome.BodyWidth(s.width, true), s.icons)
	}
	return filetree.TreeViewportContext{}
}

func (s *Screen) headerRows() int {
	rows := s.topRows()
	if s.breadcrumb != "" {
		rows++
	}
	return rows
}

// topRows is the chrome above the files: the search row, or on a phone a
// blank row, the search bar and a gap row.
func (s *Screen) topRows() int {
	if s.phone {
		return phoneSearchTop + ui.PhoneTargetRows + 1
	}
	return panelchrome.HeaderRows
}

// phoneSearchTop is the blank row between the app bar and the search bar.
const phoneSearchTop = 1

// pitch is the rows one file takes: one touch target on a phone.
func (s *Screen) pitch() int {
	if s.phone {
		return ui.PhoneTargetRows
	}
	return 1
}

func (s *Screen) viewportHeight() int {
	h := max(s.height, 1)
	if rows := s.headerRows(); rows > 0 && h > 0 {
		if rows >= h {
			return 1
		}
		h -= rows
	}
	return max(1, h/s.pitch())
}

func (s *Screen) layoutChildren(r ui.Rect) {
	if s.tree == nil {
		return
	}
	treePanelW := s.width
	treeH := r.H
	top := s.topRows()
	if top > 0 && treeH > 0 {
		if top >= treeH {
			treeH = 1
		} else {
			treeH -= top
		}
	}
	barW := 0
	if model := s.displayModel(); model != nil && model.VisibleNodeCount() > s.viewportHeight() {
		barW = min(ui.ScrollbarWidth, treePanelW)
	}
	treeW := panelchrome.BodyWidth(treePanelW, barW > 0)
	treeX := panelchrome.PadLeft
	if s.phone {
		// Icons start on the phone margin; the painter keeps the margin at
		// the end of each row.
		treeX, treeW = ui.PhoneMargin, treePanelW
	}
	if treeX -= s.rowMargin(); treeX >= treeW {
		treeX = 0
	}
	s.tree.Layout(ui.LayoutContext{}, ui.Rect{
		X: treeX, Y: top, W: maxInt(1, treeW-treeX), H: maxInt(1, treeH),
	})
	if s.filter != nil {
		_, field := s.selectionRow(treeW)
		s.filter.Layout(ui.LayoutContext{Touch: s.phone, Compact: s.compact}, field)
	}
	if s.scrollbar != nil && treePanelW >= 1 {
		s.scrollbar.Layout(s.layoutCtx.Undocked(), ui.Rect{
			X: treePanelW - barW,
			Y: top,
			W: barW,
			H: maxInt(1, r.H-top),
		})
	}
	if s.divider != nil && s.width == r.W {
		s.divider.Layout(ui.LayoutContext{}, ui.Rect{})
	} else if s.divider != nil && r.W > 0 {
		if s.split != nil && !s.split.Dragging() {
			s.split.SetFirstSize(s.width)
		}
		s.divider.SetCurrentFirst(s.width)
		s.divider.Layout(ui.LayoutContext{}, ui.Rect{X: r.W - 1, Y: 0, W: 1, H: r.H})
	}
}

func (s *Screen) syncFromModel() {
	model := s.displayModel()
	if model == nil || s.tree == nil || s.tree.tree == nil {
		return
	}
	s.tree.tree.SetItems(filetree.TreeItems(model))
	if s.marks.Count() > 0 {
		group := s.rowGroup(model)
		s.marks.Retain(len(group.Rows), group.Key)
	}
	cursor := model.CursorIndex()
	if cursor >= 0 {
		s.tree.tree.SelectIndex(cursor)
	}
	// Hover lives on the filetree model; ui.Tree.Handle never sees mouse
	// (fileTreeView routes to the model). Sync paint hover from the model.
	s.tree.tree.SyncHover(model.Hover.Index)
	if s.filter != nil && s.pathSearchHandler == nil && !s.searchActive {
		filter := model.Filter()
		if s.filter.field.Value() != filter {
			s.filter.field.SetValue(filter)
		}
	}
	s.syncSearchPlaceholder()
	s.tree.tree.SetBreadcrumb(s.breadcrumb, true)
	filetree.SyncScrollModel(model, s.tree.tree.Scroll(), s.viewportHeight())
	if s.scrollbar != nil {
		s.scrollbar.SetScroll(s.tree.tree.Scroll())
	}
}

func (s *Screen) syncSearchPlaceholder() {
	if s.filter == nil || s.filter.field == nil {
		return
	}
	label := ""
	if s.model != nil {
		label = s.model.WorkspaceLabel()
	}
	if label == "" {
		s.filter.field.SetPlaceholder("Search files")
		return
	}
	s.filter.field.SetPlaceholder("Search in " + label)
}

func (s *Screen) clearHover() {
	model := s.displayModel()
	if model == nil {
		return
	}
	model.Hover.Clear()
	if s.tree != nil && s.tree.tree != nil {
		s.tree.tree.SyncHover(-1)
	}
}

func (s *Screen) selectionHeader() ui.SelectionHeader {
	model := s.displayModel()
	if model == nil || s.awaitingResults() {
		return ui.SelectionHeader{}
	}
	// The file tree projection omits the workspace root.
	return ui.SelectionHeader{Marks: &s.marks, Tokens: s.tokens, Total: model.VisibleNodeCount(), SelectAll: func() {
		group := s.rowGroup(model)
		s.marks.SelectAll(len(group.Rows), group.Key)
	}}
}

func (s *Screen) selectionRow(width int) (ui.Rect, ui.Rect) {
	field := s.headerTitle().FieldRect(width)
	if s.phone {
		field.Y += phoneSearchTop
	}
	return s.selectionHeader().Split(field, 6)
}

func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	b := s.Bounds()
	if b.Empty() || buf == nil {
		return
	}
	bg := s.tokens.Color(ui.ColorBg)
	if !bg.IsDefault() {
		// FillRect adds origin; pass bounds in component-local coords.
		ui.FillRect(buf, ox, oy, b, cell.BlankCell(bg))
	}
	s.syncFromModel()
	title := ui.Rect{X: b.X, Y: b.Y, W: s.ContentWidth(), H: b.H}
	if s.phone {
		title.Y, title.H = title.Y+phoneSearchTop, max(0, title.H-phoneSearchTop)
	}
	panelchrome.PaintTitle(buf, ox, oy, title, s.tokens, s.headerTitle())
	head, _ := s.selectionRow(s.tree.Bounds().X + s.tree.Bounds().W)
	s.selectionHeader().Paint(buf, ox+b.X, oy+b.Y, head, s.tokens)
	// Children (tree, scrollbar, divider) are painted by Host.paintNode.
}

func (s *Screen) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if s.tree != nil {
		if evt.Kind == ui.EventMouseClick {
			head, _ := s.selectionRow(s.tree.Bounds().X + s.tree.Bounds().W)
			if result := s.selectionHeader().Handle(ctx, evt, head); result.Handled {
				return result
			}
		}
		return s.tree.Handle(ui.ChildEventContext(ctx, s.tree.Bounds()), evt)
	}
	return ui.EventResult{}
}

func (s *Screen) Semantics() ui.Semantics {
	if s.tree != nil {
		return s.tree.Semantics()
	}
	return ui.Semantics{Role: ui.RoleTree, Label: "File tree"}
}

func (s *Screen) ContentWidth() int {
	return panelchrome.BodyWidth(s.width, s.scrollbar != nil && s.scrollbar.Bounds().W > 0)
}

// NodeAtLocalY resolves a screen-local row in the displayed tree or search.
// The icon+search header and sticky breadcrumb rows are chrome and never
// resolve to a file. This is the canonical hit path for adaptive context menus.
func (s *Screen) NodeAtLocalY(localY int) *filetree.TreeNode {
	model := s.displayModel()
	if model == nil {
		return nil
	}
	row := localY - s.topRows()
	if row < 0 {
		return nil
	}
	row /= s.pitch()
	if s.breadcrumb != "" {
		if row == 0 {
			return nil
		}
		row--
	}
	return model.VisibleNodeAt(model.ScrollOffset() + row)
}

// ToggleFolder changes the displayed tree, including while search is active.
func (s *Screen) ToggleFolder(path string) tea.Cmd {
	model := s.displayModel()
	if model == nil {
		return nil
	}
	cmd := model.ToggleExpand(path)
	s.syncFromModel()
	return cmd
}

// BodyTop is the first row owned by the tree control (before an optional
// sticky breadcrumb).
func (s *Screen) BodyTop() int { return s.topRows() }

func (s *Screen) headerTitle() panelchrome.Title {
	title := panelchrome.Title{Phone: s.phone}
	if s.marks.Count() == 0 {
		title.Icon = s.explorerIcon()
	}
	if s.model != nil {
		if !s.searchActive {
			for _, m := range filetree.HeaderMarks(s.model.Root, s.cfg, s.tokens) {
				title.BadgeParts = append(title.BadgeParts, panelchrome.BadgePart{Text: m.Text, FG: m.FG})
			}
		}
		if s.searchActive || s.model.Filter() != "" {
			title.BadgeParts = append(title.BadgeParts, panelchrome.BadgePart{
				Text: strconv.Itoa(s.displayModel().VisibleNodeCount()),
			})
		}
	}
	return title
}

func (s *Screen) explorerIcon() string {
	if panelchrome.NerdFont(s.th) {
		return ui.FolderIcon.Nerd
	}
	return ""
}

func (s *Screen) PaintTestBuffer(w, h int) *surface.CellBuffer {
	buf := surface.NewCellBuffer(w, h)
	s.ResizeLayout(w, h)
	host := ui.NewHost(s.th, s)
	host.Resize(w, h)
	host.Layout()
	host.Paint(buf)
	return buf
}

func (s *Screen) ResizeLayout(w, h int) {
	s.width = w
	s.height = h
	s.Layout(ui.LayoutContext{}, ui.Rect{W: w, H: h})
}

func PlainRow(buf *surface.CellBuffer, y, maxW int) string {
	if buf == nil {
		return ""
	}
	var b strings.Builder
	for x := 0; x < maxW && x < buf.Width(); x++ {
		c := buf.Get(x, y)
		if c.Char != 0 {
			b.WriteRune(c.Char)
		}
	}
	return strings.TrimRight(b.String(), " ")
}

func (f *treeFilterField) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return ui.Size{W: cs.MaxW, H: 1}
}

func (f *treeFilterField) Layout(ctx ui.LayoutContext, r ui.Rect) {
	f.SetBounds(r)
	if f.field != nil {
		// A phone's touch context gives the field its search bar.
		f.field.Layout(ctx, ui.Rect{W: r.W, H: r.H})
	}
}

func (f *treeFilterField) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	if f.field == nil || f.owner == nil {
		return
	}
	f.field.Paint(buf, ox+f.Bounds().X, oy+f.Bounds().Y, ctx)
}

func (f *treeFilterField) editFromTree(evt ui.Event) ui.EventResult {
	_ = f.owner.model.EnterFilterMode()
	res := focusControl(FilterID)
	if evt.Key.String() != "/" {
		edit := f.Handle(ui.EventContext{Focused: true}, evt)
		res.Cmd = edit.Cmd
		res.Invalidate |= edit.Invalidate
	}
	return res
}

func (f *treeFilterField) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if f.owner == nil || f.owner.displayModel() == nil {
		return ui.EventResult{}
	}
	model := f.owner.displayModel()
	if evt.Kind == ui.EventMouseClick && evt.MouseClick.Button == tea.MouseLeft {
		_ = f.owner.model.EnterFilterMode()
		ctx.Focused = true
		before := f.field.Value()
		res := f.field.Handle(ctx, evt)
		res = f.finishSearch(before, res)
		res.Handled = true
		res.Invalidate |= ui.InvalidateFocus | ui.InvalidatePaint
		return res
	}
	if evt.IsKey() {
		key := evt.Key
		if searchTab(key) || key.Mod == 0 && (key.Code == tea.KeyDown || key.Code == tea.KeyUp) {
			res := focusControl(TreeID)
			if f.owner.awaitingResults() {
				// The incoming projection already selects the first hit.
				return res
			}
			if model.VisibleNodeCount() == 0 {
				return ui.EventResult{Handled: true}
			}
			if f.field.Value() != "" {
				model.SelectFirstMatch()
				f.owner.revealCursor = true
				res.Invalidate |= ui.InvalidateLayout
			}
			return res
		}
		switch evt.Key.Code {
		case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown, tea.KeyHome, tea.KeyEnd, tea.KeyEnter:
			if f.owner.awaitingResults() || model.VisibleNodeCount() == 0 {
				return ui.EventResult{Handled: true}
			}
			cmd := model.Update(filetree.TreeKeyPressMsg{Key: evt.Key})
			f.owner.syncFromModel()
			return ui.EventResult{Handled: true, Cmd: cmd, Invalidate: ui.InvalidatePaint}
		case tea.KeyEsc:
			if f.field.Value() != "" {
				before := f.field.Value()
				f.field.SetValue("")
				if f.owner.pathSearchHandler != nil {
					f.owner.ClearPathSearch()
					res := ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
					return f.finishSearch(before, res)
				}
				f.owner.model.ClearFilter()
				f.owner.syncFromModel()
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
			}
			model.ClearFilter()
			f.owner.syncFromModel()
			return focusControl(TreeID)
		case 'r', '.':
			if evt.Key.Mod.Contains(tea.ModCtrl) {
				if evt.Key.Code == '.' {
					cmd := f.owner.SetShowHidden(!f.owner.model.ShowHidden())
					return ui.EventResult{Handled: true, Cmd: cmd, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
				}
				cmd := model.Update(filetree.TreeKeyPressMsg{Key: evt.Key})
				return ui.EventResult{Handled: true, Cmd: cmd, Invalidate: ui.InvalidatePaint}
			}
		}
	}
	ctx.Focused = true
	before := f.field.Value()
	res := f.field.Handle(ctx, evt)
	return f.finishSearch(before, res)
}

func (f *treeFilterField) finishSearch(before string, result ui.EventResult) ui.EventResult {
	if f.owner == nil {
		return result
	}
	if before != f.field.Value() && f.owner.pathSearchHandler != nil {
		result.Cmd = f.owner.pathSearchHandler(f.field.Value())
	}
	f.owner.syncFromModel()
	return result
}

// TextEditor is the search text: clipboard commands and the keyboard of a
// phone act on it.
func (f *treeFilterField) TextEditor() ui.TextClipboardTarget {
	if f.field == nil {
		return nil
	}
	return f.field.TextEditor()
}

func (f *treeFilterField) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleTextInput, Label: "Filter files"}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// ActionRowMenu requests the same file actions as right-click.
const ActionRowMenu = "tree.row-menu"

func (s *Screen) rowGroup(model *filetree.Model) ui.RowGroup[*filetree.TreeNode] {
	nodes := model.VisibleNodes()
	width := s.tree.Bounds().W
	gutters := s.treeGutters(width)
	if gutters.Left > 0 {
		gutters.Left += s.rowMargin()
	}
	return ui.RowGroup[*filetree.TreeNode]{Marks: &s.marks, Rows: nodes, Action: ActionRowMenu, Width: width, Index: model.CursorIndex(), Gutters: gutters,
		Key: func(i int) string {
			if nodes[i] == nil || nodes[i] == model.Root {
				return ""
			}
			return nodes[i].Path
		},
		At: func(y int) int {
			if s.breadcrumb != "" {
				y--
			}
			if y < 0 {
				return -1
			}
			return model.ScrollOffset() + y/s.pitch()
		},
		Select: func(i int) bool { model.SetCursorIndex(i); return true }}
}

// ActionPaths resolves the displayed paths, never the unfiltered backing tree.
func (s *Screen) ActionPaths(path string) ([]string, []ui.ContextMenuItem) {
	model := s.displayModel()
	if model == nil || path == "" {
		return nil, nil
	}
	group := s.rowGroup(model)
	var paths []string
	if s.marks.Has(path) {
		for i := range group.Rows {
			if id := group.Key(i); s.marks.Has(id) {
				paths = append(paths, id)
			}
		}
	} else {
		paths = []string{path}
	}
	return paths, s.marks.Menu(path, func() {
		if s.displayModel() == model {
			current := s.rowGroup(model)
			s.marks.SelectAll(len(current.Rows), current.Key)
		}
	})
}
