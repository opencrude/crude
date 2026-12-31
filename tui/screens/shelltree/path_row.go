package shelltree

import (
	"path/filepath"
	"strings"

	"crude/tui/cell"
	"crude/tui/filetree"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// pathRow is the folder of the tree above its files. While the tree is scrolled
// it leads to the folder whose contents are in view: a click on a part goes
// there. New file and the other commands stand at its end.
type pathRow struct {
	ui.Base
	owner     *Screen
	trail     *ui.Breadcrumbs
	add, more *ui.IconButton
	hidden    []string
	targets   []string // the folder of each part
}

const actionReveal = "tree.path.reveal"

func newPathRow(owner *Screen) *pathRow {
	p := &pathRow{Base: ui.NewBase("shelltree/path"), owner: owner, trail: ui.NewBreadcrumbs("shelltree/path/trail")}
	p.trail.SetWheelTarget(owner.ID())
	p.add = ui.NewIconButton(NewFileID, "", "New file", ActionNewFile, owner.tokens)
	p.more = ui.NewIconButton(MoreID, "", "More commands", ActionMore, owner.tokens)
	p.SetTokens(owner.tokens)
	return p
}

func (p *pathRow) SetTokens(tokens *ui.TokenSet) {
	p.add.SetTokens(tokens)
	p.more.SetTokens(tokens)
	p.add.SetGlyph(ui.AddIcon.ForFont(tokens.NerdFont()))
	p.more.SetGlyph(ui.MoreIcon.ForFont(tokens.NerdFont()))
}

func (p *pathRow) Children() []ui.Component { return []ui.Component{p.trail, p.add, p.more} }

func (p *pathRow) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: 1})
}

func (p *pathRow) Layout(ctx ui.LayoutContext, r ui.Rect) {
	p.SetBounds(r)
	if r.Empty() || p.owner.model == nil || p.owner.marks.Count() > 0 {
		// The count of the checked files takes the row.
		for _, child := range p.Children() {
			child.Layout(ctx, ui.Rect{})
		}
		return
	}
	const button = 3
	p.more.Layout(ctx, ui.Rect{X: r.W - button, W: button, H: 1})
	p.add.Layout(ctx, ui.Rect{X: r.W - 2*button, W: button, H: 1})
	x := p.trailX()
	width := max(0, r.W-2*button-x)
	root := p.owner.model.RootPath()
	parts, targets := []string{filepath.Base(root)}, []string{root}
	for _, folder := range p.owner.viewportContext.Folders {
		parts, targets = append(parts, folder.Name), append(targets, folder.Path)
	}
	parts, p.targets, p.hidden = fitPath(parts, targets, width)
	p.trail.SetAppearance(p.owner.tokens, ui.ColorBg, ui.ColorFg, true)
	p.trail.SetTrail(parts, pathSeparator, actionReveal, len(parts))
	p.trail.Layout(ctx, ui.Rect{X: x, W: width, H: 1})
}

const pathSeparator = " › "

// trailX is the column of the first part: the names of the files.
func (p *pathRow) trailX() int {
	if !p.owner.tokens.NerdFont() {
		return p.owner.rowMargin()
	}
	return p.owner.rowMargin() + ui.RowIconColumns
}

// fitPath leaves out parts from the middle, so the root and the current folder
// stay in sight. The mark maps to an explicit list, never a guessed folder.
func fitPath(parts, targets []string, width int) ([]string, []string, []string) {
	total := -rendering.VisibleWidth(pathSeparator)
	for _, part := range parts {
		total += rendering.VisibleWidth(part) + rendering.VisibleWidth(pathSeparator)
	}
	if total <= width {
		return parts, targets, nil
	}
	if len(parts) < 2 {
		return []string{rendering.TruncateVisual(parts[0], max(1, width), "…")}, targets, nil
	}
	total += 1 + rendering.VisibleWidth(pathSeparator)
	first := 1
	for ; first < len(parts)-1 && total > width; first++ {
		total -= rendering.VisibleWidth(parts[first]) + rendering.VisibleWidth(pathSeparator)
	}
	keep := []string{parts[0], "…"}
	to := []string{targets[0], ""}
	hidden := targets[1:first]
	if total > width { // the current folder is worth more than the root
		keep, to = keep[1:], to[1:]
		hidden = targets[:first]
	}
	keep, to = append(keep, parts[first:]...), append(to, targets[first:]...)
	last := len(keep) - 1
	before := rendering.VisibleWidth(strings.Join(keep[:last], pathSeparator) + pathSeparator)
	keep[last] = rendering.TruncateVisual(keep[last], max(1, width-before), "…")
	return keep, to, hidden
}

func (p *pathRow) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r, tokens := p.Bounds(), p.owner.tokens
	if r.Empty() || p.trail.Bounds().Empty() || !tokens.NerdFont() {
		return
	}
	buf.WriteString(ox+r.X+p.owner.rowMargin(), oy+r.Y, ui.OpenFolderIcon.Nerd, tokens.TreeDirIcon(), cell.NoColor, 0)
}

func (p *pathRow) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	index, ok := action.Payload.(int)
	if action.ID != actionReveal || !ok || index < 0 || index >= len(p.targets) {
		return ui.EventResult{}
	}
	if p.owner.SearchPending() {
		return ui.EventResult{Handled: true}
	}
	if p.targets[index] == "" {
		model := p.owner.displayModel()
		rev := model.RowRevision()
		menu := filetree.FolderMenu(model.RootPath(), p.hidden, p.owner.tokens, func(path string) {
			if p.owner.displayModel() == model && !p.owner.SearchPending() && model.RowRevision() == rev {
				p.owner.reveal(path)
			}
		})
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionHiddenFolders, Payload: menu}}
	}
	p.owner.reveal(p.targets[index])
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: TreeID}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
}

func (p *pathRow) Handle(_ ui.EventContext, _ ui.Event) ui.EventResult { return ui.EventResult{} }

func (p *pathRow) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Folder of the files"}
}

// reveal scrolls to a folder above the view and selects it.
func (s *Screen) reveal(path string) {
	model := s.displayModel()
	if model == nil {
		return
	}
	at := 0 // the root has no row of its own
	for i := model.ScrollOffset() - 1; i >= 0; i-- {
		// The nearest one before the view owns the branch: a search can
		// show a folder more than once.
		if node := model.VisibleNodeAt(i); node != nil && node.Path == path {
			at = i
			break
		}
	}
	model.SetCursorIndex(at)
	model.SetScrollOffset(at)
	s.clearHover()
	s.syncFromModel()
}

// ActionHiddenFolders opens the overflow of the path above Files.
const ActionHiddenFolders = "tree.hidden-folders"

func (p *pathRow) folderAt(x int) string {
	i := p.trail.PartAt(x - p.trail.Bounds().X)
	if i < 0 || i >= len(p.targets) {
		return ""
	}
	return p.targets[i]
}

func (p *pathRow) WheelTarget() ui.ComponentID { return p.owner.ID() }
