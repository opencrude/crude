package filepicker

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/fileicons"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace/folderkind"
	"crude/workspace/pathbrowse"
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
	s.SetLocations(roots, nil)
}

// SetLocations installs the browsing host's shortcuts, never the shell's.
func (s *Screen) SetLocations(roots []string, places []folderkind.Place) {
	var items []ui.ListItem
	seen := map[string]bool{}
	add := func(label, path, glyph string) {
		if path == "" || seen[path] {
			return
		}
		seen[path] = true
		items = append(items, ui.ListItem{ID: path, Label: label, Tooltip: path, Payload: glyph})
	}
	if s.mode == ModeFolder || len(places) > 0 || len(roots) > 0 {
		parts, _ := breadcrumbPathParts(s.root)
		root := parts[0]
		if len(roots) == 0 && pathbrowse.LiteralPath(s.root) != "" {
			roots = []string{root}
		}
		if s.root != root {
			add("Start", s.root, ui.OpenFolderIcon.Nerd)
		}
	}
	if len(places) > 0 {
		items = append([]ui.ListItem{{Label: "Places", Header: true}}, items...)
	}
	for _, place := range places {
		add(place.Name, place.Path, fileicons.Directory(place.Name, false))
	}
	if len(roots) > 0 && len(items) > 0 {
		section := "Drives"
		if roots[0] == "/" {
			section = "File system"
		}
		if len(places) > 0 {
			items = append(items, ui.ListItem{Spacer: true})
		}
		items = append(items, ui.ListItem{Label: section, Header: true})
	}
	for _, path := range roots {
		if path == "" {
			continue
		}
		label := strings.TrimRight(path, `\/`)
		if label == "" {
			label = path
		}
		add(label, path, ui.StorageIcon.Nerd)
	}
	s.drives.SetItems(items)
	s.drives.SetRegularWeight(true)
	s.drives.refreshIcons()
	s.drives.current = ""
	s.drives.syncCurrent(s.current)
}

func (l *locations) refreshIcons() {
	items := l.Items()
	nerd := l.owner.tokens.NerdFont()
	column := 0
	for i := range items {
		if !items[i].Selectable() {
			continue
		}
		glyph, _ := items[i].Payload.(string)
		items[i].Icon = ui.ActionIcon{Nerd: glyph}.ForFont(nerd)
		column = max(column, rendering.VisibleWidth(items[i].Icon))
	}
	for i := range items {
		if !items[i].Selectable() {
			continue
		}
		items[i].Icon += strings.Repeat(" ", column-rendering.VisibleWidth(items[i].Icon))
	}
}

func (l *locations) syncCurrent(path string) {
	if l.current == path {
		return
	}
	l.current = path
	best, depth := -1, -1
	for i, item := range l.Items() {
		if !item.Selectable() {
			continue
		}
		_, under := pathbrowse.Descendant(item.ID, path)
		if (item.ID == path || under) && len(item.ID) > depth {
			best, depth = i, len(item.ID)
		}
	}
	if best >= 0 {
		l.SelectIndex(best)
		return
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

// The first row has the search, the sort order and, in a folder picker, New
// folder. The places stand below it at the start, and the path stands above the
// files that it leads to. It returns the first row of the files.
func (s *Screen) layoutNavigation(ctx ui.LayoutContext, content ui.Rect) int {
	const inset = ui.WindowInset
	width := max(0, content.W-2*inset)
	end := inset + width
	s.newFolder.Layout(ctx, ui.Rect{})
	if s.mode == ModeFolder {
		w := s.newFolder.Measure(ctx, ui.Loose(width, 1)).W
		s.newFolder.Layout(ctx, pickerRect(content, end-w, 0, w, 1))
		end -= w + 1
	}
	// Never replace the word Sort with an ambiguous icon. Shorten the
	// order first. Keep the unshortened name in the menu in every size.
	s.sort.SetLabel("Sort")
	s.sort.SetChoice(SortLabel(s.SortOrder()))
	measure := func() int { return s.sort.Measure(ctx, ui.Loose(width, 1)).W }
	if end-inset-measure()-1 < s.filter.hintWidth() {
		s.sort.SetChoice("")
	}
	if w := measure(); end-w-2 >= 9 {
		s.sort.Layout(ctx, pickerRect(content, end-w, 0, w, 1))
		end -= w + 1
	} else {
		s.sort.Layout(ctx, ui.Rect{})
	}
	s.filter.Layout(ctx, pickerRect(content, inset, 0, end-inset, 1))
	if content.H >= 8 || s.mode == ModeFolder && content.H >= 6 {
		s.rules = append(s.rules, 1)
		return 3
	}
	return 2
}

// focusAfterSort is the next stop after the sort control.
func (s *Screen) focusAfterSort() {
	switch {
	case s.mode == ModeFolder:
		s.focusID(NewFolderID)
	case s.VisibleCount() > 0:
		s.FocusTree()
	default:
		s.actions.FocusFirst()
		s.focusID(ActionsID)
	}
}

func (s *Screen) layoutLocations(ctx ui.LayoutContext, content ui.Rect, y, height int) int {
	if len(s.drives.Items()) == 0 || content.W < 12 {
		s.drives.Layout(ctx, ui.Rect{})
		s.driveScroll.Layout(ctx, ui.Rect{})
		s.locationDivider.Layout(ctx, ui.Rect{})
		return ui.WindowInset
	}
	width := 7
	bar := 0
	if s.driveScroll.NeededForViewport(height) {
		bar = ui.ScrollbarWidth
	}
	for _, item := range s.drives.Items() {
		prefix := 0
		if item.Icon != "" {
			prefix = rendering.VisibleWidth(item.Icon) + 2
		}
		width = max(width, prefix+rendering.VisibleWidth(item.Label)+2*ui.WindowInset)
	}
	width = min(width, max(7, content.W/2-2))
	s.locationDivider.Layout(ctx, pickerRect(content, width, y, 1, height))
	s.drives.Layout(ctx, pickerRect(content, 0, y, width, height))
	s.driveScroll.Layout(ctx, pickerRect(content, width-bar, y, bar, height))
	return width + 2
}

func (s *Screen) paintNavigation(buf *surface.CellBuffer, x, y int) {
	if !s.phone && len(s.rules) > 0 && s.rules[len(s.rules)-1] == 1 {
		ui.PaintWindowRule(buf, x, y, ui.Rect{Y: 1, W: s.Bounds().W, H: 1}, s.tokens)
	}
}

func (s *Screen) layoutFolderDraft(ctx ui.LayoutContext, content ui.Rect) {
	tree := s.tree.Bounds()
	scroll := s.tree.tree.Scroll()
	scroll.EnsureVisible(s.createRow)
	pitch := s.tree.tree.Pitch() // the name sits on a touch row's middle line
	y := tree.Y + (s.createRow-scroll.Offset())*pitch + (pitch-1)/2
	indent := s.draftIconColumns()
	if s.createRow > 0 {
		indent += 3 * (1 + s.tree.tree.Items()[s.createRow-1].Depth)
	}
	indent = min(indent, max(0, tree.W-13))
	inset := 1
	if s.phone {
		inset = 0
	}
	x := tree.X + inset + indent
	width := tree.W - inset - indent - 1
	actions := s.actions.Measure(ctx, ui.Loose(1000, 1)).W
	if width >= actions+14 {
		width -= actions + 1
		s.actions.Layout(ctx, pickerRect(content, x+width+1, y, actions, 1))
	}
	s.folderName.Layout(ctx, pickerRect(content, x, y, width, 1))
}

// draftIconColumns are the columns of the icon before the name of a new folder.
// The name starts where the names of the rows about it do.
func (s *Screen) draftIconColumns() int {
	if s.tokens.NerdFont() {
		return 3
	}
	return rendering.VisibleWidth(ui.NewFolderIcon.ForFont(false)) + 1
}

func (s *Screen) paintFolderDraft(buf *surface.CellBuffer, x, y int) {
	icon := ui.NewFolderIcon.ForFont(s.tokens.NerdFont())
	offset := s.folderName.Bounds().X - s.tree.Bounds().X - s.draftIconColumns()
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
	buf.WriteString(x+offset, y, icon, s.tokens.Color(ui.ColorAccent), bg, 0)
}
