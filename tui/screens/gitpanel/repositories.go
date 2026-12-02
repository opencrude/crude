package gitpanel

import (
	"slices"
	"strings"
	"unicode"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/panelchrome"
	"crude/tui/surface"
	"crude/tui/ui"
)

// RepositoryRow describes a worktree. Root is its exact identity; the other
// fields are display text.
type RepositoryRow struct {
	Root, Name, Path, Branch string
}

const (
	repositoryListID         = "gitpanel/repositories"
	actionRepositoryActivate = "gitpanel.repository-activate"
	noRepositoriesText       = "No repositories found."
)

// SetRepositories updates the repository inventory without switching the panel
// to another worktree. State is optional loading, empty or error copy.
func (panel *Panel) SetRepositories(rows []RepositoryRow, state string) {
	rail := panel.repositories
	rail.state = repositoryLabel(state)
	if slices.Equal(rail.rows, rows) {
		return
	}
	rail.rows = slices.Clone(rows)
	rail.setItems()
	if panel.snapshot.RepositoryRoot == "" {
		panel.syncPreview()
	}
}

type repositorySidebar struct {
	ui.Base
	owner       *Panel
	list        *ui.VirtualList
	bar         *ui.ScrollbarControl
	open, more  *ui.Button
	rows        []RepositoryRow
	state       string
	stateLines  []string
	stateY      int
	heading     bool
	compactRows bool
}

func newRepositorySidebar(owner *Panel) *repositorySidebar {
	rail := &repositorySidebar{Base: ui.NewBase("gitpanel/repository-sidebar"), owner: owner}
	rail.list = ui.NewVirtualList(repositoryListID, owner.tokens)
	rail.list.SetActivateAction(actionRepositoryActivate)
	rail.list.SetRowPainter(rail.paintRow)
	rail.list.SetOpaqueRowFill(false)
	rail.list.SetPointerTextSelectable(false)
	rail.bar = ui.NewScrollbarControl(ui.NewID(repositoryListID, "scrollbar"), rail.list.Scroll(), owner.tokens)
	rail.bar.SetSurfaceBackground(ui.ColorSubPaneBg)
	rail.open = ui.NewButton("gitpanel/open-repository-path", "Open repository path", ActionOpenRepositoryPath)
	rail.more = ui.NewButton("gitpanel/repository-actions", "Repository actions", ActionRepositories)
	for _, button := range []*ui.Button{rail.open, rail.more} {
		button.SetVariant(ui.VariantSecondary)
	}
	return rail
}

func repositorySidebarWidth(width int) int {
	// Give the body most of a narrow grid, but keep a real list and Open path
	// rather than replacing the list with a popup.
	return min(29, max(min(10, width/2), width/6))
}

func (rail *repositorySidebar) setTokens(tokens *ui.TokenSet) {
	rail.list.SetTokens(tokens)
	rail.bar.SetTokens(tokens)
	for _, button := range []*ui.Button{rail.open, rail.more} {
		button.SetTokens(tokens)
		button.SetSurfaceBackground(tokens.Color(ui.ColorSubPaneBg))
	}
}

func repositoryLabel(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '�'
		}
		return r
	}, s)
}

func (rail *repositorySidebar) setItems() {
	previous, _ := rail.list.Selected()
	previousOffset := rail.list.Scroll().Offset()
	items := make([]ui.VirtItem, 0, len(rail.rows))
	selected, current := -1, -1
	for _, row := range rail.rows {
		if row.Root == "" {
			continue
		}
		name := repositoryLabel(row.Name)
		path := repositoryLabel(row.Path)
		if path == "" {
			path = repositoryLabel(row.Root)
		}
		if name == "" {
			name = path
		}
		height := 2
		if rail.compactRows {
			height = 1
		}
		if row.Root == previous.ID {
			selected = len(items)
		}
		if row.Root == rail.owner.snapshot.RepositoryRoot {
			current = len(items)
		}
		items = append(items, ui.VirtItem{ID: row.Root, Label: name, Detail: repositoryLabel(row.Branch), Height: height, Payload: path})
	}
	rail.list.SetItems(items)
	if selected >= 0 {
		rail.list.Selection().SetIndex(selected) // publishing rows must not move a wheel-scrolled viewport
		rail.list.Scroll().ScrollTo(previousOffset)
	} else if current >= 0 {
		rail.list.SelectIndex(current)
	}
}

func (rail *repositorySidebar) revealRoot(root string) {
	for index, item := range rail.list.Items() {
		if root == item.ID {
			rail.list.SelectIndex(index)
			return
		}
	}
}

func (rail *repositorySidebar) Children() []ui.Component {
	children := make([]ui.Component, 0, 4)
	for _, child := range []ui.Component{rail.list, rail.bar, rail.open, rail.more} {
		if !child.Bounds().Empty() {
			children = append(children, child)
		}
	}
	return children
}

func (rail *repositorySidebar) appendFocusOrder(order []ui.ComponentID) []ui.ComponentID {
	for _, child := range []ui.Component{rail.list, rail.open, rail.more} {
		if !child.Bounds().Empty() {
			order = append(order, child.ID())
		}
	}
	return order
}

func (rail *repositorySidebar) Layout(ctx ui.LayoutContext, bounds ui.Rect) {
	rail.SetBounds(bounds)
	rail.heading = bounds.H >= 5
	top, bottom := 0, bounds.H
	if rail.heading {
		top++
	}
	more := ui.Rect{}
	if bounds.H >= 4 && bounds.W >= 5 {
		bottom--
		rail.more.SetLabel("Repository actions")
		if bounds.W < 22 {
			rail.more.SetLabel("More")
		}
		more = ui.Rect{Y: bottom, W: rail.more.Measure(ctx, ui.Loose(bounds.W, 1)).W, H: 1}
	}
	open := ui.Rect{}
	if bottom > top && bounds.W > 0 {
		bottom--
		rail.open.SetLabel("Open repository path")
		if bounds.W < 24 {
			rail.open.SetLabel("Open path")
		}
		if bounds.W < 13 {
			rail.open.SetLabel("Open")
		}
		open = ui.Rect{Y: bottom, W: rail.open.Measure(ctx, ui.Loose(bounds.W, 1)).W, H: 1}
	}
	rail.open.Layout(ctx, open)
	rail.more.Layout(ctx, more)
	rail.stateLines = nil
	listH := max(0, bottom-top)
	haveRows := len(rail.list.Items()) > 0
	if listH > 0 && (!haveRows || rail.state != "") {
		state := rail.state
		if state == "" {
			state = noRepositoriesText
		}
		if width := max(0, bounds.W-2); width > 0 {
			if haveRows {
				if listH > 2 {
					rail.stateLines = []string{state}
				}
			} else {
				lines := rendering.WordWrap(state, width)
				if len(lines) > listH {
					lines[listH-1] = strings.Join(lines[listH-1:], " ")
				}
				rail.stateLines = lines[:min(listH, len(lines))]
			}
			rail.stateY = top
			top += len(rail.stateLines)
			listH -= len(rail.stateLines)
		}
	}
	compact := listH == 1
	offset := -1
	if compact != rail.compactRows {
		offset = rail.list.Scroll().Offset()
		if compact {
			offset /= 2
		} else {
			offset *= 2
		}
		rail.compactRows = compact
		rail.setItems()
	}
	barW := 0
	if bounds.W > ui.ScrollbarWidth && rail.bar.NeededForViewport(listH) {
		barW = ui.ScrollbarWidth
	}
	list := ui.Rect{}
	if haveRows {
		list = ui.Rect{Y: top, W: bounds.W - barW, H: listH}
	}
	rail.list.Layout(ctx, list)
	if offset >= 0 {
		rail.list.Scroll().ScrollTo(offset)
	}
	rail.bar.Layout(ctx, ui.Rect{X: bounds.W - barW, Y: top, W: barW, H: listH})
}

func (rail *repositorySidebar) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	bounds := rail.Bounds()
	tokens := rail.owner.tokens
	bg := tokens.Color(ui.ColorSubPaneBg)
	ui.FillRect(buf, ox, oy, bounds, cell.BlankCell(bg))
	width := bounds.W - 2
	if width <= 0 {
		return
	}
	x, y := ox+bounds.X+1, oy+bounds.Y
	if rail.heading {
		heading := "Repositories"
		if width < rendering.VisibleWidth(heading) {
			heading = "Repos"
		}
		buf.WriteString(x, y, rendering.TruncateVisual(heading, width, "…"), tokens.Color(ui.ColorFg), bg, cell.AttrBold)
	}
	for index, line := range rail.stateLines {
		buf.WriteString(x, y+rail.stateY+index, rendering.TruncateVisual(line, width, "…"), tokens.Color(ui.ColorMuted), bg, 0)
	}
}

func (rail *repositorySidebar) paintRow(buf *surface.CellBuffer, x, y, width int, item ui.VirtItem, line int, state ui.ControlState, ctx ui.PaintContext, tokens *ui.TokenSet) {
	active := item.ID == rail.owner.snapshot.RepositoryRoot
	focused := state == ui.StateFocused
	switch {
	case active:
		state = ui.StateSelected
	case focused:
	case state == ui.StateHovered && ctx.Hovered:
	default:
		state = ui.StateDefault
	}
	fg, bg, attr := panelchrome.RowColors(tokens, state)
	if state == ui.StateDefault {
		bg = tokens.Color(ui.ColorSubPaneBg)
	}
	if active && focused {
		attr |= cell.AttrUnderline
	}
	ui.FillRect(buf, 0, 0, ui.Rect{X: x, Y: y, W: width, H: 1}, cell.BlankCell(bg))
	if width <= 0 {
		return
	}
	if width > 2 {
		x++
		width -= 2
	}
	muted := tokens.Color(ui.ColorMuted)
	if focused && !active {
		muted = fg
	}
	if line == 1 {
		path, _ := item.Payload.(string)
		buf.WriteString(x, y, rendering.TruncateMiddleVisual(path, width, "…"), muted, bg, attr&cell.AttrUnderline)
		return
	}
	if branchW := rendering.VisibleWidth(item.Detail); branchW > 0 && branchW+6 <= width {
		width -= branchW + 2
		buf.WriteString(x+width+2, y, item.Detail, muted, bg, 0)
	}
	buf.WriteString(x, y, rendering.TruncateVisual(item.Label, width, "…"), fg, bg, attr)
}
