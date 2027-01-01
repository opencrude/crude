package filetree

import (
	"slices"
	"unicode/utf8"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/insight"
)

// PaintConfig holds tree paint options from the active theme.
type PaintConfig struct {
	RegularWeight   bool // the picker distinguishes folders and selection by ink and background
	RootRow         bool // the folder of the tree has a row above it, so its contents have a line
	Inset           int  // blank cells of the row before its first line
	IndentBaseDepth int  // lines start at this depth
	ShowIcons       bool
	ShowGitStatus   bool
	ShowDiagnostics bool
	UseNerdFont     bool
	Background      cell.Color
	BackgroundSet   bool
	// Phone lays rows out for a finger: the item's icon large on the phone
	// grid, children indented to their parent's label, no tree lines, and
	// no cursor or hover fill (the page answers a press with a ripple).
	Phone bool
}

// PaintConfigFromTheme extracts paint config from a theme.
func PaintConfigFromTheme(th *theme.Theme) PaintConfig {
	cfg := PaintConfig{ShowIcons: true, ShowGitStatus: true, ShowDiagnostics: true}
	if th == nil {
		return cfg
	}
	c := th.Tree.Config
	cfg.ShowIcons = c.ShowIcons
	cfg.ShowGitStatus = c.ShowGitStatus
	cfg.ShowDiagnostics = c.ShowDiagnostics
	if c.UseNerdFont != nil {
		cfg.UseNerdFont = *c.UseNerdFont
	}
	return cfg
}

// RowProjection retains the immutable row identities used for paint and input.
// A cursor, a hover, or a status change updates the live nodes, not this slice.
// A new model can have the same revision; a reordering can keep the same length.
type RowProjection struct {
	model    *Model
	revision uint64
	items    []ui.TreeItem
}

// PreparedRows adopts the worker's rows for the model that produced them.
func PreparedRows(model *Model, items []ui.TreeItem) RowProjection {
	if model == nil || len(items) != model.VisibleNodeCount() {
		return RowProjection{}
	}
	return RowProjection{model: model, revision: model.RowRevision(), items: items}
}

// Rows returns the read-only rows and whether this call replaced the projection.
func (p *RowProjection) Rows(model *Model) ([]ui.TreeItem, bool) {
	if model == nil {
		changed := p.model != nil
		*p = RowProjection{}
		return nil, changed
	}
	revision := model.RowRevision()
	if p.model == model && p.revision == revision {
		return p.items, false
	}
	*p = RowProjection{model: model, revision: revision, items: TreeItems(model)}
	return p.items, true
}

// TreeItems projects visible file-tree nodes into ui.TreeItem values.
func TreeItems(model *Model) []ui.TreeItem {
	if model == nil {
		return nil
	}
	model.mu.RLock()
	defer model.mu.RUnlock()
	items := make([]ui.TreeItem, 0, len(model.visibleNodes))
	for _, node := range model.visibleNodes {
		if node == nil {
			continue
		}
		items = append(items, ui.TreeItem{
			ID:      node.Path,
			Label:   node.Name,
			Depth:   node.Depth,
			Payload: node,
		})
	}
	return items
}

// NewTreeRowPainter returns a native cell-buffer row painter for file-tree rows.
func NewTreeRowPainter(model *Model, icons *IconResolver, cfg PaintConfig) ui.TreeRowPainter {
	return func(buf *surface.CellBuffer, ox, oy, rowY, width int, item ui.TreeItem, st ui.TreeRowState, tokens *ui.TokenSet) {
		node, _ := item.Payload.(*TreeNode)
		if node == nil || buf == nil || tokens == nil || width <= cfg.Inset {
			return
		}
		y := oy + rowY
		x := ox + cfg.Inset
		bg := cell.NoColor
		if cfg.BackgroundSet {
			bg = cfg.Background
		}
		hovered := st.Hovered && !cfg.Phone
		if !hovered && !cfg.Phone && model != nil && model.Hover.Index >= 0 {
			if model.VisibleNodeAt(model.Hover.Index) == node {
				hovered = true
			}
		}
		// Explicit checks survive focus and hover changes. Only the keyboard
		// cursor gets the stronger, focus-dependent cursor fill.
		switch {
		case st.DropTarget:
			bg = tokens.Color(ui.ColorHover)
		case st.Cursor && !cfg.Phone:
			bg = tokens.TreeCursorBg()
		case st.Selected:
			bg = tokens.Color(ui.ColorSelection)
		case hovered:
			bg = tokens.TreeHoverBg()
		}
		if st.DropTarget {
			ui.PaintPlace(buf, ui.Rect{X: ox, Y: y, W: width, H: 1}, bg, tokens.Color(ui.ColorBg), tokens)
		} else if !bg.IsDefault() {
			ui.FillRect(buf, 0, 0, ui.Rect{X: ox, Y: y, W: width, H: 1}, cell.BlankCell(bg))
		}

		expanded := node.CanDisclose() && node.IsExpanded
		icon, ink := "", tokens.TreeFileFg()
		checked := st.Selected || node.Selected || node.source != nil && node.source.Selected
		switch {
		case st.CheckIcon:
			icon = ui.ChoiceMark(tokens, true, checked)
			ink = tokens.Color(ui.ColorMuted)
			if checked {
				ink = tokens.Color(ui.ColorAccent2)
			}
		case cfg.ShowIcons && icons != nil:
			resolved := icons.ResolveIcon(node.Name, node.IsDir, node.IsSymlink, expanded)
			icon = resolved.Icon
			if resolved.Color != nil {
				if c := rendering.ThemeColorToCell(resolved.Color); !c.IsDefault() {
					ink = c
				}
			}
		case node.IsDir:
			ink = tokens.TreeDirIcon()
			icon = string(ui.FirstRune(tokens.Glyphs().TreeCollapsed, '▸'))
			if expanded {
				icon = string(ui.FirstRune(tokens.Glyphs().TreeExpanded, '▾'))
			}
			if icons != nil && icons.UseNerdFont {
				icon = icons.ResolveIcon(node.Name, true, node.IsSymlink, expanded).Icon
			}
		}
		iconWidth := 0
		if icon != "" {
			iconWidth = rendering.VisibleWidth(icon) + 1
			if cfg.Phone {
				iconWidth = ui.PhoneLabelCol - ui.PhoneMargin
			} else if st.CheckIcon || icons != nil && icons.UseNerdFont {
				iconWidth = max(iconWidth, ui.RowIconColumns)
			}
		}
		inset := 1
		if cfg.Phone {
			inset = ui.PhoneMargin
		}
		room := width - cfg.Inset - inset
		if room < 1 {
			return
		}
		if iconWidth >= room {
			icon = ""
			iconWidth = 0
		}
		count := node.Depth - cfg.IndentBaseDepth
		if cfg.RootRow {
			count++
		}
		if cfg.Phone {
			step := ui.PhoneLabelCol - ui.PhoneMargin
			x += step * min(max(0, count), max(0, (room-iconWidth-8)/step))
		} else if count > 0 {
			free, step := max(0, room-iconWidth-8), 2
			if model != nil {
				// Where the deepest rows leave no room for two columns a level, every
				// row has one, so that a child still stands under its folder. The
				// names then give up some of their room before a level does.
				if deepest := count + max(0, model.MaxVisibleDepth()-node.Depth); 2*deepest > free {
					free, step = max(0, room-iconWidth-4), 1
				}
				count -= model.HScrollOffset() / step
			}
			x = paintBranches(buf, x, y, min(count, free/step), step, node, tokens, bg)
		}
		if st.Muted {
			ink = tokens.Color(ui.ColorMuted)
		}
		if icon != "" {
			if cfg.Phone {
				ui.PaintIcon(buf, x, y, icon, ink, bg, true, false)
			} else {
				buf.WriteString(x, y, icon, ink, bg, 0)
			}
			x += iconWidth
		}

		contextOnly := node.contextOnly
		if node.source != nil {
			node = node.source
		}
		displayGit := node.GitStatus
		if node.IsDir && displayGit == GitNone && node.AggregateStatus != GitNone {
			displayGit = node.AggregateStatus
		}
		type indicatorSegment struct {
			text string
			fg   cell.Color
		}
		indicators := make([]indicatorSegment, 0, 5)
		if node.Selected && !st.CheckIcon {
			indicators = append(indicators, indicatorSegment{text: ui.CheckIcon.ForFont(tokens.NerdFont()), fg: tokens.Color(ui.ColorAccent2)})
		}
		if node.Loading {
			indicators = append(indicators, indicatorSegment{text: "…", fg: tokens.Color(ui.ColorMuted)})
		}
		if cfg.ShowGitStatus && displayGit != GitNone {
			if gitStr := StatusString(displayGit); gitStr != "" {
				if cfg.Phone {
					// A phone marks a changed file with a dot in the
					// status color, as phone apps do, not a Git letter.
					gitStr = "●"
				}
				indicators = append(indicators, indicatorSegment{text: gitStr, fg: gitColor(tokens, displayGit)})
			}
		}
		if cfg.ShowDiagnostics && node.DiagnosticCount > 0 {
			if node.DiagErrors > 0 {
				indicators = append(indicators, indicatorSegment{text: ui.DiagnosticCount(insight.DiagError, node.DiagErrors, tokens.NerdFont()), fg: tokens.TreeDiagError()})
			}
			if node.DiagWarnings > 0 {
				indicators = append(indicators, indicatorSegment{text: ui.DiagnosticCount(insight.DiagWarning, node.DiagWarnings, tokens.NerdFont()), fg: tokens.TreeDiagWarning()})
			}
			if node.DiagHints > 0 {
				indicators = append(indicators, indicatorSegment{text: ui.DiagnosticCount(insight.DiagInfo, node.DiagHints, tokens.NerdFont()), fg: tokens.Color(ui.ColorAccent2)})
			}
		}
		indicatorW := 0
		for i, indicator := range indicators {
			if i > 0 {
				indicatorW++
			}
			indicatorW += rendering.VisibleWidth(indicator.text)
		}
		indicatorX := ox + width - inset
		nameMax := indicatorX - x
		if indicatorW > 0 {
			indicatorX = ox + width - indicatorW - inset
			if indicatorX-x < 1+min(8, rendering.VisibleWidth(node.Name)) {
				indicators = nil
				indicatorX = ox + width - inset
			} else {
				nameMax = indicatorX - x - 1
			}
		}
		if nameMax < 1 {
			nameMax = 1
		}
		nameText := node.Name
		truncated := false
		if rendering.VisibleWidth(node.Name) > nameMax {
			nameText = rendering.TruncateVisual(node.Name, nameMax, "…")
			truncated = true
		}
		nameFG := tokens.TreeFileFg()
		nameAttr := cell.Attrs(0)
		switch {
		case cfg.Phone:
			// One name style on a phone: the large icon tells a folder
			// from a file, and a finger leaves no cursor.
		case node.IsDir:
			nameFG = tokens.TreeDirFg()
		case node.IsSymlink:
			nameFG = tokens.TreeSymlinkFg()
		}
		if st.Cursor && !cfg.Phone && !st.DropTarget {
			if fg := tokens.TreeCursorFg(); !fg.IsDefault() {
				nameFG = fg
			}
			nameAttr = cell.AttrBold
		}
		if cfg.RegularWeight {
			nameAttr = 0
		}
		var matchPos []int
		if model != nil && !contextOnly {
			matchPos = model.FilterMatchPositions(node.Path)
		}
		if st.Muted {
			nameFG = tokens.Color(ui.ColorMuted)
			matchPos = nil
		}
		if len(matchPos) == 0 {
			x = buf.WriteString(x, y, nameText, nameFG, bg, nameAttr)
		} else {
			x = writeNameHighlighted(buf, x, y, nameText, truncated, matchPos, nameFG, tokens.Color(ui.ColorAccent), bg, nameAttr)
		}

		for fx := x; fx < indicatorX; fx++ {
			buf.Set(fx, y, cell.NewCell(' ', cell.NoColor, bg, 0))
		}
		x = indicatorX
		for i, indicator := range indicators {
			if i > 0 {
				buf.Set(x, y, cell.NewCell(' ', cell.NoColor, bg, 0))
				x++
			}
			x = buf.WriteString(x, y, indicator.text, indicator.fg, bg, 0)
		}
		for fx := x; fx < ox+width-inset; fx++ {
			buf.Set(fx, y, cell.NewCell(' ', cell.NoColor, bg, 0))
		}
	}
}

// Keep the nearest branches. A level has step columns: the line, and its arm
// where there is room.
func paintBranches(buf *surface.CellBuffer, x, y, count, step int, node *TreeNode, tokens *ui.TokenSet, bg cell.Color) int {
	if count <= 0 {
		return x
	}
	glyphs := tokens.Glyphs()
	vertical, branch, last, arm := '│', '├', ui.FirstRune(glyphs.CornerBL, '└'), '╴'
	if glyphs.BorderV == "|" {
		vertical, branch, last, arm = '|', '|', '`', '-'
	}
	if !node.hasNextSibling {
		branch = last
	}
	end := x + step*count
	fg := tokens.TreeIndentFg()
	buf.Set(end-step, y, cell.NewCell(branch, fg, bg, 0))
	if step > 1 {
		buf.Set(end-1, y, cell.NewCell(arm, fg, bg, 0))
	}
	ancestor := node.Parent
	for col := end - 2*step; col >= x && ancestor != nil; col -= step {
		if ancestor.hasNextSibling {
			buf.Set(col, y, cell.NewCell(vertical, fg, bg, 0))
		}
		ancestor = ancestor.Parent
	}
	return end
}

// Match positions are rune offsets, but accents and emoji belong to their
// whole cluster. Arrange the complete label only once, after highlighting.
func writeNameHighlighted(buf *surface.CellBuffer, x, y int, nameText string, truncated bool, positions []int, fg, matchFG cell.Color, bg cell.Color, attr cell.Attrs) int {
	start := x
	offset := 0
	for rest := nameText; len(rest) > 0; {
		cluster, _ := rendering.FirstGrapheme(rest)
		rest = rest[len(cluster):]
		end := offset + utf8.RuneCountInString(cluster)
		for len(positions) > 0 && positions[0] < offset {
			positions = positions[1:]
		}
		if len(positions) > 0 && positions[0] < end && (!truncated || rest != "") {
			x = buf.WriteLogical(x, y, cluster, matchFG, bg, attr|cell.AttrBold)
		} else {
			x = buf.WriteLogical(x, y, cluster, fg, bg, attr)
		}
		offset = end
	}
	// The name is one label: a right-to-left name keeps its reading order
	// and its highlighted letters.
	buf.ArrangeLabel(start, y, x, nameText)
	return x
}

func gitColor(tokens *ui.TokenSet, st GitStatus) cell.Color {
	switch st {
	case GitStaged:
		return tokens.TreeGitAdded()
	case GitDeleted, GitConflicted:
		return tokens.TreeGitDeleted()
	case GitUntracked:
		return tokens.TreeGitUntracked()
	default:
		return tokens.TreeGitModified()
	}
}

// TreeViewportContext names the folders above the rows of a scrolled tree.
type TreeViewportContext struct {
	// Folders lead from the first folder below the root to the one whose
	// contents start the view. A row above the tree shows them.
	Folders []*TreeNode
	// BaseDepth is the depth that all rows of the view share. A narrow tree
	// starts its lines there.
	BaseDepth int
}

// ViewportContext describes the folders above the first of rows visible rows.
func ViewportContext(model *Model, rows int) TreeViewportContext {
	var result TreeViewportContext
	if model == nil {
		return result
	}
	ancestor, shared := model.ViewportAncestor(rows)
	if ancestor == nil {
		return result
	}
	if shared {
		result.BaseDepth = ancestor.Depth + 1
	}
	for p := ancestor; p != nil && p != model.Root; p = p.Parent {
		result.Folders = append(result.Folders, p)
	}
	slices.Reverse(result.Folders)
	return result
}

// SyncScrollModel copies model scroll state into a ui.ScrollModel.
func SyncScrollModel(model *Model, scroll *ui.ScrollModel, viewport int) {
	if model == nil || scroll == nil {
		return
	}
	n := model.VisibleNodeCount()
	scroll.SetViewport(viewport)
	scroll.SetContent(n)
	scroll.ScrollTo(model.ScrollOffset())
}

// ApplyScrollToModel writes scroll model offset back to the file tree model.
func ApplyScrollToModel(model *Model, scroll *ui.ScrollModel) {
	if model == nil || scroll == nil {
		return
	}
	model.SetScrollOffset(scroll.Offset())
}

// SidebarContentWidth leaves only the painted scrollbar outside the row.
func SidebarContentWidth(totalWidth int, scrolling bool) int {
	if scrolling {
		totalWidth -= ui.ScrollbarWidth
	}
	return max(0, totalWidth)
}
