package shelltree

import (
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/filetree"
	"crude/tui/ui"
)

// File-tree pointer gesture.
//
// A press selects the row. Release without movement activates it exactly as
// a click always did (open the file, toggle the folder). Movement past the
// drag threshold turns the press into a drag: the dragged row dims, the folder
// that would receive the entry is highlighted, every
// motion emits tree.drag and release emits tree.drop. The shell paints the
// pointer ghost and pane targets from DragState. The tree never changes files;
// the shell owns every mutation and its confirmation, so pointer, keyboard and
// menu actions share one path.

// Tree action IDs. Payloads are TreeDrop for tree.drop and the selected path
// for the keyboard file actions.
const (
	ActionDrag      = "tree.drag"
	ActionDrop      = "tree.drop"
	ActionRename    = "tree.rename"
	ActionDelete    = "tree.delete"
	ActionCut       = "tree.cut"
	ActionCopy      = "tree.copy"
	ActionPaste     = "tree.paste"
	ActionDuplicate = "tree.duplicate"
	ActionUndo      = "tree.undo"
)

// TreeDrop is a drag in progress (tree.drag, DragState) or completed
// (tree.drop). InTree reports the pointer over the tree; TargetDir is then the
// folder that receives Source, or empty when no folder can. X and Y are the
// pointer in screen cells, for drops on other surfaces such as panes.
type TreeDrop struct {
	Entries   []DragEntry
	Files     []string // in pane tab order, without folders
	Source    string
	IsDir     bool
	TargetDir string
	InTree    bool
	X, Y      int
}

// DragEntry is one unique checked path, in the order it appears in the tree.
type DragEntry struct {
	Path  string
	IsDir bool
}

type treePress struct {
	path               string
	isDir              bool
	screenX, screenY   int
	dragging, inTree   bool
	target             string
	pointerX, pointerY int
	ctx                ui.EventContext
	revision           uint64
	index              int
	entries            []DragEntry
	files              []string
	candidate          string // last folder tested for a legal move
	sources            map[string]bool
	rest, scrolled     time.Time
}

func (p *treePress) state() TreeDrop {
	return TreeDrop{Source: p.path, IsDir: p.isDir, Entries: p.entries, Files: p.files, TargetDir: p.target, InTree: p.inTree, X: p.pointerX, Y: p.pointerY}
}

// MoveEntries omits descendants that already travel with a selected folder.
func (d TreeDrop) MoveEntries() []DragEntry {
	folders := map[string]bool{}
	for _, e := range d.Entries {
		if e.IsDir {
			folders[e.Path] = true
		}
	}
	var result []DragEntry
next:
	for _, e := range d.Entries {
		for dir := filepath.Dir(e.Path); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
			if folders[dir] {
				continue next
			}
		}
		result = append(result, e)
	}
	return result
}

// fileKeyAction maps the explorer's file-action keys.
func fileKeyAction(key tea.KeyPressMsg) string {
	switch key.String() {
	case "f2":
		return ActionRename
	case "delete":
		return ActionDelete
	case "ctrl+x":
		return ActionCut
	case "ctrl+c":
		return ActionCopy
	case "ctrl+v":
		return ActionPaste
	case "ctrl+d":
		return ActionDuplicate
	case "ctrl+z":
		return ActionUndo
	}
	return ""
}

// ValidMoveTarget reports whether moving source into dir changes anything and
// keeps a folder out of itself.
func ValidMoveTarget(source, dir string) bool {
	if source == "" || dir == "" || filepath.Dir(source) == dir || dir == source {
		return false
	}
	rel, err := filepath.Rel(source, dir)
	return err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Dragging reports an active tree drag.
func (s *Screen) Dragging() bool { return s != nil && s.press != nil && s.press.dragging }

// DragState is the drag in progress, if any.
func (s *Screen) DragState() (TreeDrop, bool) {
	if !s.Dragging() {
		return TreeDrop{}, false
	}
	return s.press.state(), true
}

// DragIcon is the tree's own icon for the dragged entry.
func (s *Screen) DragIcon() filetree.IconResult {
	if s == nil || s.press == nil || s.icons == nil {
		return filetree.IconResult{}
	}
	return s.icons.ResolveIcon(filepath.Base(s.press.path), s.press.isDir, false, false)
}

// CancelDrag ends a press or drag without any action.
func (s *Screen) CancelDrag() {
	if s.tree != nil {
		s.tree.tree.CancelPointerCapture()
	}
	if s.press != nil {
		s.press = nil
		s.clearHover()
	}
}

func (v *fileTreeView) CancelPointerCapture() { v.tree.CancelPointerCapture(); v.owner.CancelDrag() }

// DragNeedsFocus ends a move of files when another place takes the keyboard.
func (v *fileTreeView) DragNeedsFocus() {}

func (v *fileTreeView) handlePointer(ctx ui.EventContext, evt ui.Event) (ui.EventResult, bool) {
	s := v.owner
	model := s.displayModel()
	p := s.press
	done := ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	if p != nil && !p.dragging && p.revision != model.RowRevision() {
		s.CancelDrag()
		p = nil
	}
	switch evt.Kind {
	case ui.EventMouseClick:
		s.CancelDrag()
		if evt.MouseClick.Button != tea.MouseLeft {
			return ui.EventResult{}, false
		}
		revision := model.RowRevision()
		i := v.tree.PressRow(ctx, evt.MouseClick, revision)
		node := model.VisibleNodeAt(i)
		if node == nil {
			return done, true
		}
		s.press = &treePress{path: node.Path, isDir: node.IsDir, screenX: ctx.ScreenX, screenY: ctx.ScreenY, revision: revision, index: model.CursorIndex()}
		model.SetCursorIndex(i)
		s.syncFromModel()
		return done, true
	case ui.EventMouseMotion:
		if p == nil {
			return ui.EventResult{}, false
		}
		if evt.MouseMotion.Button != tea.MouseLeft {
			s.CancelDrag()
			return done, true
		}
		dx, dy := ctx.ScreenX-p.screenX, ctx.ScreenY-p.screenY
		if !p.dragging && dx < 2 && dx > -2 && dy == 0 {
			if v.tree.TrackRow(ctx, model.RowRevision()) < 0 {
				s.CancelDrag()
			}
			return done, true
		}
		if !p.dragging {
			v.tree.CancelPointerCapture()
			p.dragging = true
			p.sources = map[string]bool{}
			paths, _ := s.ActionPaths(p.path)
			for _, path := range paths {
				p.sources[path] = true
				folder := s.DisplayedFolder(path)
				p.entries = append(p.entries, DragEntry{Path: path, IsDir: folder})
				if !folder {
					p.files = append(p.files, path)
				}
			}
		}
		v.updateDropTarget(p, ctx, time.Now())
		done.Action = &ui.Action{ID: ActionDrag, Payload: p.state()}
		return done, true
	case ui.EventMouseRelease:
		if p == nil || evt.MouseRelease.Button != tea.MouseLeft {
			return done, true
		}
		s.press = nil
		if p.dragging {
			v.updateDropTarget(p, ctx, time.Now())
			done.Action = &ui.Action{ID: ActionDrop, Payload: p.state()}
			return done, true
		}
		i, click := v.tree.ReleaseRow(ctx, model.RowRevision())
		if i < 0 {
			return done, true
		}
		group := s.rowGroup(model)
		group.Index = p.index
		if result, ok := group.Handle(ctx, ui.MouseClickEvent(click)); ok {
			s.syncFromModel()
			return result, true
		}
		model.SetCursorIndex(i)
		done.Cmd = model.ToggleExpandOrSelect()
		done.Invalidate |= ui.InvalidateLayout
		s.syncFromModel()
		return done, true
	case ui.EventMouseWheel:
		s.CancelDrag()
	}
	return ui.EventResult{}, false
}

func (v *fileTreeView) updateDropTarget(p *treePress, ctx ui.EventContext, now time.Time) {
	s := v.owner
	model := s.displayModel()
	r := v.Bounds()
	s.clearHover()
	if ctx.ScreenX != p.pointerX || ctx.ScreenY != p.pointerY || p.rest.IsZero() {
		p.rest = now
		p.scrolled = now
	}
	p.pointerX, p.pointerY, p.ctx = ctx.ScreenX, ctx.ScreenY, ctx
	p.inTree = ctx.LocalX >= 0 && ctx.LocalX < r.W && ctx.LocalY >= 0 && ctx.LocalY < r.H
	target := ""
	if p.inTree {
		node := model.VisibleNodeAt(v.tree.RowAt(ctx.LocalY))
		switch {
		case node == nil:
			if ctx.LocalY < r.H/v.tree.Pitch()*v.tree.Pitch() {
				target = model.RootPath()
			}
		case node.IsDir:
			target = node.Path
		default:
			target = filepath.Dir(node.Path)
		}
	} else if ctx.LocalY == -1 && !s.phone {
		target = s.path.folderAt(ctx.LocalX)
		p.inTree = target != ""
	}
	if target == p.candidate {
		return
	}
	p.candidate = target
	if target != "" {
		any := false
		for _, e := range p.entries {
			if filepath.Dir(e.Path) == target {
				continue
			}
			if !ValidMoveTarget(e.Path, target) {
				any = false
				break
			}
			any = true
		}
		if !any {
			target = ""
		}
	}
	if p.target != target {
		p.rest = now
	}
	p.target = target
}

// TickDrag follows a stationary pointer on the shell clock. There is no timer
// that can outlive capture or act on a replacement screen.
func (s *Screen) TickDrag(now time.Time) (tea.Cmd, bool) {
	if !s.Dragging() || s.SearchPending() {
		return nil, false
	}
	p := s.press
	v := s.tree
	model := s.displayModel()
	ctx := p.ctx
	if !p.inTree || ctx.LocalY < 0 {
		return nil, false
	}
	v.updateDropTarget(p, ctx, now)
	if p.target != "" && now.Sub(p.rest) >= 700*time.Millisecond {
		if n := model.VisibleNodeAt(v.tree.RowAt(ctx.LocalY)); n != nil && n.Path == p.target && n.CanDisclose() && !n.IsExpanded && !n.Loading {
			p.rest = now
			cmd := model.Expand(n.Path)
			s.syncFromModel()
			return cmd, true
		}
	}
	if now.Sub(p.scrolled) < 100*time.Millisecond {
		return nil, false
	}
	row := ctx.LocalY / v.tree.Pitch()
	delta := 0
	if row == 0 {
		delta = -1
	} else if row == v.Bounds().H/v.tree.Pitch()-1 {
		delta = 1
	}
	if delta == 0 {
		return nil, false
	}
	before := model.ScrollOffset()
	model.ScrollBy(delta)
	if model.ScrollOffset() == before {
		return nil, false
	}
	p.scrolled = now
	p.rest = now
	s.syncFromModel()
	return nil, true
}
