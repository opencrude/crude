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
	NewFileID   ui.ComponentID = "shelltree/new-file"
	MoreID      ui.ComponentID = "shelltree/more"

	// ActionNewFile starts a new file, and ActionMore opens the other commands
	// of the tree.
	ActionNewFile = "tree.new-file"
	ActionMore    = "tree.more"
)

// edge is the space between the side of the sidebar and the fill of a row.
const edge = 1

// Screen paints the workspace file tree, gutter, scrollbar, and divider.
type Screen struct {
	ui.Base
	th                *theme.Theme
	tokens            *ui.TokenSet
	model             *filetree.Model
	searchModel       *filetree.Model
	searchActive      bool
	searchPending     bool
	resultQuery       string
	pathSearchHandler func(string) tea.Cmd
	icons             *filetree.IconResolver
	cfg               filetree.PaintConfig
	width             int
	height            int
	visible           bool
	viewportContext   filetree.TreeViewportContext
	revealCursor      bool // next layout, after accounting for the sticky path

	press   *treePress
	marks   ui.RowMarks
	compact bool
	// phone lays the tree out for a finger: the phone search bar, one
	// touch target per file and the phone row painter.
	phone bool

	filter    *treeFilterField
	path      *pathRow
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
	owner *Screen
	rows  filetree.RowProjection
	tree  *ui.Tree
	wheel ui.WheelRest
}

func newFileTreeView(owner *Screen, tree *ui.Tree) *fileTreeView {
	return &fileTreeView{Base: ui.NewBase(TreeID), owner: owner, tree: tree}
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

// SearchPending reports whether the last paint must ignore input until results arrive.
func (s *Screen) SearchPending() bool {
	return s.searchActive && (s.searchPending || s.searchModel == nil || s.resultQuery != s.filter.field.Value())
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

// RowAnchor is the row that the keys act on: a prompt about a file opens there.
func (v *fileTreeView) RowAnchor() (ui.Rect, bool) { return v.tree.RowAnchor() }

func (v *fileTreeView) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return v.tree.Measure(ui.LayoutContext{}, cs)
}

func (v *fileTreeView) Layout(ctx ui.LayoutContext, r ui.Rect) {
	if r != v.Bounds() {
		v.CancelPointerCapture()
	}
	v.SetBounds(r)
	v.tree.Layout(ctx, r)
}

func (v *fileTreeView) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	v.tree.SyncHover(-1)
	if ctx.Hovered {
		if model := v.owner.displayModel(); model != nil {
			v.tree.SyncHover(model.Hover.Index)
		}
	}
	if v.owner.SearchPending() {
		ctx.Focused = false
	}
	v.tree.Paint(buf, ox, oy, ctx)
	v.paintEmptyState(buf, ox, oy)
}

func (v *fileTreeView) paintEmptyState(buf *surface.CellBuffer, ox, oy int) {
	if v.owner == nil || v.owner.displayModel() == nil || buf == nil {
		return
	}
	model := v.owner.displayModel()
	if model.VisibleNodeCount() > 0 || v.owner.SearchPending() || model.Root == nil || model.Root.Loading {
		return
	}
	r := v.Bounds()
	if r.Empty() {
		return
	}
	tokens := v.owner.tokens
	state := ui.NoMatches
	if !v.owner.searchActive && model.Filter() == "" {
		state = ui.EmptyState{Icon: ui.FolderIcon, Title: "This folder is empty", Hint: "Choose + to make a file."}
	}
	state.Paint(buf, ox, oy, r, tokens, tokens.Color(ui.ColorBg), v.owner.phone)
}

func (v *fileTreeView) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if v.owner == nil || v.owner.displayModel() == nil {
		return ui.EventResult{}
	}
	model := v.owner.displayModel()
	if evt.IsMouse() && v.owner.SearchPending() {
		v.owner.CancelDrag()
		return ui.EventResult{Handled: true}
	}
	if evt.IsKey() && v.owner.press != nil {
		v.owner.CancelDrag()
		if evt.Key.Code == tea.KeyEsc {
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
	}
	if res, ok := v.handlePointer(ctx, evt); ok {
		return res
	}
	if evt.IsKey() {
		key := evt.Key
		if searchTab(key) {
			return focusControl(FilterID)
		}
		if key.Code == tea.KeyUp && key.Mod == 0 && !v.owner.searchActive && !model.FilterActive() && model.CursorIndex() <= 0 {
			return focusControl(FilterID)
		}
		if key.Code == '.' && key.Mod.Contains(tea.ModCtrl) {
			cmd := v.owner.SetShowHidden(!v.owner.model.ShowHidden())
			return ui.EventResult{Handled: true, Cmd: cmd, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
		}
		if v.owner.searchActive || model.FilterActive() {
			empty := v.owner.SearchPending() || model.VisibleNodeCount() == 0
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
	// Windows Terminal may deliver an empty bracketed paste when the
	// desktop selection contains files rather than text.
	if paste, ok := evt.Custom.(tea.PasteMsg); ok && paste.Content == "" && !model.FilterActive() {
		path := ""
		if node := model.SelectedNode(); node != nil {
			path = node.Path
		}
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionPaste, Payload: path}}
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
		inv := ui.InvalidatePaint
		switch evt.Kind {
		case ui.EventMouseWheel:
			model.ScrollBy(v.wheel.Items(evt, v.owner.pitch()))
			v.owner.clearHover()
			inv |= ui.InvalidateLayout
		case ui.EventMouseMotion:
			model.Hover.Set(v.tree.RowAt(ctx.LocalY))
		}
		v.owner.syncFromModel()
		return ui.EventResult{Handled: true, Invalidate: inv}
	}
}

func (v *fileTreeView) Semantics() ui.Semantics { return v.tree.Semantics() }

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
	s.path = newPathRow(s)
	s.filter = &treeFilterField{
		Base:  ui.NewBase(FilterID),
		field: ui.NewFilterField(FilterID, tokens),
		owner: s,
	}
	s.filter.field.SetPlaceholder("Search files")
	s.syncPrompt()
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
	s.split.SetMinSizes(20, 0)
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
	s.searchPending = false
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
	s.CancelDrag()
	s.setPathQuery(query)
	s.searchPending = true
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
	s.cfg.Phone, s.cfg.Inset, s.cfg.RootRow = s.phone, s.rowMargin(), !s.phone
	paint := filetree.NewTreeRowPainter(s.displayModel(), s.icons, s.cfg)
	return func(buf *surface.CellBuffer, x, y, row, w int, item ui.TreeItem, state ui.TreeRowState, tokens *ui.TokenSet) {
		state.Selected = s.marks.Has(item.ID)
		state.CheckIcon = s.tokens.NerdFont() && !s.phone && s.marks.Count() > 0
		if p := s.press; p != nil && p.dragging {
			state.Muted = p.sources[item.ID]
			state.DropTarget = p.target == item.ID
		}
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
	if s.tokens.NerdFont() && !s.phone {
		g.Left = 0
	}
	g.Right = min(1, g.Right)
	return g
}

func (s *Screen) rebuildTree() {
	s.CancelDrag()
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
	s.syncFromModel()
}

// SetTokens updates runtime theme tokens.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	s.path.SetTokens(tokens)
	if s.tree != nil && s.tree.tree != nil {
		s.tree.tree.SetTokens(tokens)
		s.tree.tree.SetRowPainter(s.rowPainter())
	}
	if s.scrollbar != nil {
		s.scrollbar.SetTokens(tokens)
	}
	if s.filter != nil && s.filter.field != nil {
		s.filter.field.SetTokens(tokens)
		s.syncPrompt()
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

// SetWidth sets the columns of the sidebar.
func (s *Screen) SetWidth(w int) { s.width = w }

// SetVisible shows or hides the sidebar.
func (s *Screen) SetVisible(v bool) {
	if !v {
		s.CancelDrag()
	}
	s.visible = v
}

// Visible reports whether the sidebar shows.
func (s *Screen) Visible() bool { return s.visible }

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
	kids = append(kids, s.path)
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
		s.viewportContext = s.layoutViewport(model, max(1, (r.H-s.topRows())/s.pitch()))
		// The lines start at the root, so nothing moves while the tree
		// scrolls. Only a tree too deep for its width starts them later.
		base := 0
		if s.ContentWidth()-2*model.MaxVisibleDepth() < narrowName {
			base = s.viewportContext.BaseDepth
		}
		if s.tree != nil && s.tree.tree != nil && s.cfg.IndentBaseDepth != base {
			s.cfg.IndentBaseDepth = base
			s.tree.tree.SetRowPainter(s.rowPainter())
		}
	}
	s.layoutChildren(r)
	s.syncFromModel()
}

// narrowName is the room that a name and its icon need beside the lines.
const narrowName = 20

func (s *Screen) layoutViewport(model *filetree.Model, rows int) filetree.TreeViewportContext {
	offset := model.ScrollOffset()
	// A new projection has not seen the panel height yet. Resolve that request
	// once, not when a wheel or thumb moves the view.
	if s.revealCursor {
		s.revealCursor = false
		if model.VisibleHeight() == 0 {
			offset = 0
		}
		offset = max(offset, model.CursorIndex()-rows+1)
	}
	model.Update(filetree.TreeHeightMsg{Height: rows})
	if offset != model.ScrollOffset() {
		model.SetScrollOffset(offset)
	}
	if s.phone {
		return filetree.TreeViewportContext{}
	}
	return filetree.ViewportContext(model, rows)
}

// topRows is the chrome above the files: the search, a blank row and the folder of
// the tree, or on a phone a blank row, the search bar and a gap row. A short
// window gives the blank row to the files.
func (s *Screen) topRows() int {
	switch {
	case s.phone:
		return phoneSearchTop + ui.PhoneTargetRows + 1
	case s.height < 14:
		return 2
	}
	return 3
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
	return max(1, (h-s.topRows())/s.pitch())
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
	// The fill of a row keeps a margin at both ends of the sidebar. The
	// scrollbar stands in the last one.
	tree := ui.Rect{X: edge, Y: top, W: maxInt(1, treePanelW-2*edge), H: maxInt(1, treeH)}
	if s.phone {
		// Icons start on the phone margin; the painter keeps the margin at
		// the end of each row.
		tree.X, tree.W = ui.PhoneMargin, maxInt(1, treePanelW-ui.PhoneMargin)
	}
	s.tree.Layout(ui.LayoutContext{}, tree)
	if s.filter != nil {
		s.filter.Layout(ui.LayoutContext{Touch: s.phone, Compact: s.compact}, s.searchRect())
	}
	path := ui.Rect{}
	if !s.phone && top > 1 {
		path = ui.Rect{X: tree.X, Y: top - 1, W: tree.W, H: 1}
	}
	s.path.Layout(ui.LayoutContext{}, path)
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
	s.syncRows(model)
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
	filetree.SyncScrollModel(model, s.tree.tree.Scroll(), s.viewportHeight())
	if s.scrollbar != nil {
		s.scrollbar.SetScroll(s.tree.tree.Scroll())
	}
}

// syncPrompt puts the search icon on the icon column of the files, as every
// sidebar does.
func (s *Screen) syncPrompt() {
	if !s.tokens.NerdFont() {
		s.filter.field.SetPrompt("")
		return
	}
	s.filter.field.SetPrompt(ui.SearchIcon(s.tokens) + strings.Repeat(" ", ui.RowIconColumns-1))
	s.filter.field.SetPromptPlacement(ui.PromptStart)
}

// searchRect is the place of the search. The number of results stands after it.
func (s *Screen) searchRect() ui.Rect {
	if s.phone {
		r := panelchrome.Title{Phone: true}.FieldRect(s.width)
		r.Y += phoneSearchTop
		return r
	}
	w := s.width - 2*edge - s.rowMargin()
	if count := s.resultCount(); count != "" {
		w -= len(count) + 2
	}
	return ui.Rect{X: edge + s.rowMargin(), W: max(1, w), H: 1}
}

func (s *Screen) resultCount() string {
	if s.model == nil || !s.searchActive && s.model.Filter() == "" {
		return ""
	}
	count := s.displayModel().MatchCount()
	if count == 0 || s.SearchPending() {
		return ""
	}
	return strconv.Itoa(count)
}

// TakesFocus reports whether id is a control of the sidebar other than its files.
func (s *Screen) TakesFocus(id ui.ComponentID) bool {
	return id == FilterID || id == NewFileID || id == MoreID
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
	if model == nil || s.SearchPending() {
		return ui.SelectionHeader{}
	}
	// The file tree projection omits the workspace root.
	return ui.SelectionHeader{Marks: &s.marks, Tokens: s.tokens, Total: model.VisiblePathCount(), SelectAll: func() {
		group := s.rowGroup(model)
		s.marks.SelectAll(len(group.Rows), group.Key)
	}}
}

// selectionRect is the place of the count of checked files. It takes the place of
// the folder above them, or on a phone the row below the search bar.
func (s *Screen) selectionRect() ui.Rect {
	if s.marks.Count() == 0 {
		return ui.Rect{}
	}
	tree := s.tree.Bounds()
	return ui.Rect{X: tree.X + s.rowMargin(), Y: tree.Y - 1, W: max(0, tree.W-s.rowMargin()), H: 1}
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
	if count := s.resultCount(); count != "" && !s.phone {
		buf.WriteString(ox+b.X+s.width-edge-1-len(count), oy+b.Y, count, s.tokens.Color(ui.ColorMuted), bg, 0)
	}
	head := s.selectionRect()
	s.selectionHeader().Paint(buf, ox+b.X, oy+b.Y, head, s.tokens)
	// Children (tree, scrollbar, divider) are painted by Host.paintNode.
}

func (s *Screen) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() && evt.Key.Mod == 0 && evt.Key.Code == tea.KeyDown {
		return focusControl(TreeID) // a button above the files passes it on
	}
	if s.tree != nil {
		if evt.Kind == ui.EventMouseClick {
			if result := s.selectionHeader().Handle(ctx, evt, s.selectionRect()); result.Handled {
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
// The search and the folder above the files never resolve to a file. This is the canonical hit path for adaptive context menus.
func (s *Screen) NodeAtLocalY(localY int) *filetree.TreeNode {
	model := s.displayModel()
	if model == nil || s.tree == nil || s.SearchPending() {
		return nil
	}
	return model.VisibleNodeAt(s.tree.tree.RowAt(localY - s.tree.Bounds().Y))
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

// BodyTop is the first row of the files.
func (s *Screen) BodyTop() int { return s.topRows() }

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
			if f.owner.SearchPending() {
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
			if f.owner.SearchPending() || model.VisibleNodeCount() == 0 {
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

// syncRows updates the mounted tree and checked paths together. Both pointer
// and keyboard events can arrive before the first paint of a changed model.
func (s *Screen) syncRows(model *filetree.Model) []ui.TreeItem {
	items, changed := s.tree.rows.Rows(model)
	if changed {
		s.tree.tree.SetPreparedItems(items)
		s.marks.Retain(len(items), func(i int) string { return items[i].ID })
	}
	return items
}

func (s *Screen) rowGroup(model *filetree.Model) ui.RowGroup[ui.TreeItem] {
	items := s.syncRows(model)
	width := s.tree.Bounds().W
	gutters := s.treeGutters(width)
	if gutters.Left > 0 {
		gutters.Left += s.rowMargin()
	}
	return ui.RowGroup[ui.TreeItem]{Marks: &s.marks, Rows: items, Action: ActionRowMenu, Width: width, Index: model.CursorIndex(), Gutters: gutters,
		Key:    func(i int) string { return items[i].ID },
		At:     s.tree.tree.RowAt,
		Select: func(i int) bool { model.SetCursorIndex(i); return true }}
}

// ActionPaths resolves the displayed paths, never the unfiltered backing tree.
func (s *Screen) ActionPaths(path string) []string {
	model := s.displayModel()
	if model == nil || path == "" || s.SearchPending() {
		return nil
	}
	items := s.syncRows(model)
	if !s.marks.Has(path) {
		return []string{path}
	}
	var paths []string
	seen := make(map[string]bool, s.marks.Count())
	for i := range items {
		if id := items[i].ID; s.marks.Has(id) && !seen[id] {
			seen[id] = true
			paths = append(paths, id)
		}
	}
	return paths
}

// SelectionItems builds menu actions only when a menu actually opens.
func (s *Screen) SelectionItems(path string) []ui.ContextMenuItem {
	model := s.displayModel()
	if model == nil || path == "" || s.SearchPending() {
		return nil
	}
	return s.marks.Menu(path, func() {
		if s.displayModel() == model {
			current := s.rowGroup(model)
			s.marks.SelectAll(len(current.Rows), current.Key)
		}
	})
}

// DisplayedFolder reports the folder under a menu or keyboard action, also
// when the backing workspace has never loaded its parent.
func (s *Screen) DisplayedFolder(path string) bool {
	if s == nil || s.displayModel() == nil || s.SearchPending() {
		return false
	}
	node := s.displayModel().NodeByPath(path)
	return node != nil && node.IsDir
}

// SearchFolder returns the current folder hit for New file.
func (s *Screen) SearchFolder() string {
	if s != nil && s.searchActive && !s.SearchPending() {
		if n := s.displayModel().SelectedNode(); n != nil && n.IsDir {
			return n.Path
		}
	}
	return ""
}

// KeepChecks retains only the checked sources that did not move.
func (s *Screen) KeepChecks(stayed map[string]bool) {
	if s == nil {
		return
	}
	for path := range s.marks.IDs() {
		if !stayed[path] {
			s.marks.Toggle(path)
		}
	}
}
