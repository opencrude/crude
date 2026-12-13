package filepicker

import (
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// locations is a single-choice navigator, not another folder model. The
// open directory controls its selection; arrows only browse until Enter.
type locations struct {
	*ui.List
	owner   *Screen
	current string
}

// SetDrives uses only locations supplied by the browsing host. Start returns
// to the directory the picker opened on; it need not be the user's home.
func (s *Screen) SetDrives(roots []string) {
	var items []ui.ListItem
	if s.mode == ModeFolder {
		root := filepath.VolumeName(s.root) + string(filepath.Separator)
		if len(roots) == 0 && filepath.IsAbs(s.root) {
			roots = []string{root}
		}
		if s.root != root {
			items = append(items, ui.ListItem{ID: s.root, Label: "Start", Tooltip: s.root})
		}
	}
	for _, path := range roots {
		if path == "" {
			continue
		}
		label := strings.TrimRight(path, `\/`)
		if label == "" {
			label = path
		}
		items = append(items, ui.ListItem{ID: path, Label: label, Tooltip: path})
	}
	s.drives.SetItems(items)
	s.drives.refreshIcons()
	s.drives.current = ""
	s.drives.syncCurrent(s.current)
}

func (l *locations) refreshIcons() {
	items := l.Items()
	nerd := l.owner.tokens.NerdFont()
	for i := range items {
		icon := ui.ActionIcon{Nerd: "\uf0a0"} // nf-fa-hard_drive
		if items[i].ID == l.owner.root && items[i].Label == "Start" {
			icon.Nerd = fileicons.OpenFolder
		}
		items[i].Icon = icon.ForFont(nerd)
	}
}

func (l *locations) syncCurrent(path string) {
	if l.current == path {
		return
	}
	l.current = path
	for i, item := range l.Items() {
		if item.ID == path || strings.EqualFold(filepath.VolumeName(path)+string(filepath.Separator), item.ID) {
			l.SelectIndex(i)
			return
		}
	}
	l.Selection().ClearSelection()
}

func (l *locations) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if l.owner.creating {
		l.owner.focusID(FolderNameID)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus}
	}
	if l.owner.savePending {
		return ui.EventResult{Handled: true}
	}
	if evt.IsKey() && evt.Key.Code == tea.KeyTab {
		if evt.Key.Mod.Contains(tea.ModShift) {
			l.owner.actions.FocusLast()
			l.owner.focusID(ActionsID)
		} else {
			l.owner.FocusFilter()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	return l.List.Handle(ctx, evt)
}

func (s *Screen) layoutNavigation(ctx ui.LayoutContext, content ui.Rect) int {
	s.newFolder.Layout(ctx, ui.Rect{})
	if s.mode != ModeFolder {
		s.filter.Layout(ctx, pickerRect(content, 1, 0, content.W-2, 1))
		s.breadcrumb.Layout(ctx, pickerRect(content, 1, 1, content.W-2, 1))
		if content.H >= 10 {
			return 3
		}
		return 2
	}
	// Let a long path use the full row. Search and creation remain in reach
	// even when a host has more drives than will fit in the viewport.
	s.breadcrumb.Layout(ctx, pickerRect(content, 1, 0, content.W-2, 1))
	buttonW := s.newFolder.Measure(ctx, ui.Loose(max(0, content.W-8), 1)).W
	s.newFolder.Layout(ctx, pickerRect(content, content.W-buttonW-1, 1, buttonW, 1))
	s.filter.Layout(ctx, pickerRect(content, 1, 1, content.W-buttonW-3, 1))
	if content.H >= 6 {
		return 3
	}
	return 2
}

func (s *Screen) layoutLocations(ctx ui.LayoutContext, content ui.Rect, y, height int) int {
	if len(s.drives.Items()) == 0 || content.W < 12 {
		s.drives.Layout(ctx, ui.Rect{})
		s.driveScroll.Layout(ctx, ui.Rect{})
		s.locationDivider.Layout(ctx, ui.Rect{})
		return 1
	}
	width := min(13, max(7, content.W/6))
	bar := 0
	if s.driveScroll.NeededForViewport(height) {
		bar = ui.ScrollbarWidth
	}
	if s.tokens.NerdFont() {
		width = max(width, min(10+bar, content.W-5))
	}
	s.locationDivider.Layout(ctx, pickerRect(content, width, y, 1, height))
	s.drives.Layout(ctx, pickerRect(content, 0, y, width-bar, height))
	s.driveScroll.Layout(ctx, pickerRect(content, width-bar, y, bar, height))
	return width + 2
}

func (s *Screen) paintNavigation(buf *surface.CellBuffer, x, y int) {
	tree := s.tree.Bounds()
	if tree.Empty() {
		return
	}
	bg, stroke := s.tokens.Color(ui.ColorPopupBg), s.tokens.Color(ui.ColorPopupDivider)
	if s.mode == ModeFolder && tree.Y == 3 {
		buf.WriteString(x, y+tree.Y-1, strings.Repeat(string(ui.FirstRune(s.tokens.Glyphs().BorderH, '─')), s.Bounds().W), stroke, bg, 0)
	}
}

func (s *Screen) layoutFolderDraft(ctx ui.LayoutContext, content ui.Rect) {
	tree := s.tree.Bounds()
	scroll := s.tree.tree.Scroll()
	scroll.EnsureVisible(s.createRow)
	y := tree.Y + s.createRow - scroll.Offset()
	indent := rendering.VisibleWidth(ui.NewFolderIcon.ForFont(s.tokens.NerdFont())) + 1
	if s.createRow > 0 {
		indent += 3 * (1 + s.tree.tree.Items()[s.createRow-1].Depth)
	}
	indent = min(indent, max(0, tree.W-13))
	x := tree.X + indent
	width := tree.W - indent - 1
	actions := s.actions.Measure(ctx, ui.Loose(1000, 1)).W
	if width >= actions+14 {
		width -= actions + 1
		s.actions.Layout(ctx, pickerRect(content, x+width+1, y, actions, 1))
	}
	s.folderName.Layout(ctx, pickerRect(content, x, y, width, 1))
}

func (s *Screen) paintFolderDraft(buf *surface.CellBuffer, x, y int) {
	icon := ui.NewFolderIcon.ForFont(s.tokens.NerdFont())
	offset := s.folderName.Bounds().X - s.tree.Bounds().X - rendering.VisibleWidth(icon) - 1
	if offset < 0 {
		return
	}
	bg := s.tokens.Color(ui.ColorPopupBg)
	if s.createRow > 0 && offset >= 3 {
		branch := "└─"
		items := s.tree.tree.Items()
		if s.createRow+1 < len(items) && items[s.createRow+1].Depth > items[s.createRow-1].Depth {
			branch = "├─"
		}
		buf.WriteString(x+offset-3, y, branch, s.tokens.TreeIndentFg(), bg, 0)
	}
	buf.WriteString(x+offset, y, icon, s.tokens.Color(ui.ColorAccent), bg, cell.AttrBold)
}
