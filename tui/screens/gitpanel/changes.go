package gitpanel

import (
	"fmt"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/gitdiff"
	"crude/tui/surface"
	"crude/tui/ui"
)

type section uint8

const (
	sectionConflicts section = iota
	sectionStaged
	sectionChanges
	sectionUntracked
	sectionCount
)

type entry struct {
	header  bool
	section section
	count   int
	change  gitrepo.Change
}

// changeList keeps the preview cursor separate from the checked file sets.
type changeList struct {
	ui.Base
	owner    *Panel
	entries  []entry
	groups   [sectionCount][]gitrepo.Change
	checked  [sectionCount]map[string]bool
	folded   [sectionCount]bool
	selected int
	scroll   *ui.ScrollModel
	bar      *ui.ScrollbarControl
	hover    int
	hoverX   int
	hovered  bool
	lastRow  int
	lastAt   time.Time
}

func newChangeList(owner *Panel) *changeList {
	list := &changeList{Base: ui.NewBase(ListID), owner: owner, scroll: ui.NewScrollModel(), hover: -1, lastRow: -1}
	list.bar = ui.NewScrollbarControl(ui.NewID(ListID, "scrollbar"), list.scroll, owner.tokens)
	list.bar.SetSurfaceBackground(ui.ColorBg)
	return list
}

func (list *changeList) setTokens(tokens *ui.TokenSet) { list.bar.SetTokens(tokens) }

// setChanges rebuilds the rows, keeping the selected change by identity.
func (list *changeList) setChanges(changes []gitrepo.Change) {
	selectedKey, previous := list.selectedKey(), list.selected
	selectedHeader := sectionCount
	if previous >= 0 && previous < len(list.entries) && list.entries[previous].header {
		selectedHeader = list.entries[previous].section
	}
	var groups [sectionCount][]gitrepo.Change
	for _, change := range changes {
		switch change.Area {
		case gitrepo.AreaConflict:
			groups[sectionConflicts] = append(groups[sectionConflicts], change)
		case gitrepo.AreaUntracked:
			groups[sectionUntracked] = append(groups[sectionUntracked], change)
		case gitrepo.AreaStaged:
			groups[sectionStaged] = append(groups[sectionStaged], change)
		default:
			groups[sectionChanges] = append(groups[sectionChanges], change)
		}
	}
	list.groups = groups
	for sec, checked := range list.checked {
		if len(checked) == 0 {
			continue
		}
		retained := make(map[string]bool, len(checked))
		for _, change := range groups[sec] {
			if checked[change.Path] {
				retained[change.Path] = true
			}
		}
		list.checked[sec] = retained
	}
	list.rebuild(selectedKey, selectedHeader, previous)
}

func (list *changeList) rebuild(selectedKey string, selectedHeader section, previous int) {
	list.entries = list.entries[:0]
	for index, group := range list.groups {
		if len(group) == 0 {
			continue
		}
		list.entries = append(list.entries, entry{header: true, section: section(index), count: len(group)})
		if list.folded[index] {
			continue
		}
		for _, change := range group {
			list.entries = append(list.entries, entry{section: section(index), change: change})
		}
	}
	list.selected = -1
	for index, item := range list.entries {
		if (item.header && item.section == selectedHeader) || (!item.header && gitdiff.ChangeKey(item.change) == selectedKey) {
			list.selected = index
			break
		}
	}
	if list.selected < 0 && previous >= 0 {
		// The selected change moved (staged, unstaged, committed): keep the
		// cursor at the same place so the next file is one keypress away.
		list.selected = list.next(min(previous, len(list.entries))-1, 1)
		if list.selected < 0 {
			list.selected = list.next(len(list.entries), -1)
		}
	}
	if list.selected < 0 {
		list.selected = list.next(-1, 1)
	}
	if list.selected < 0 && len(list.entries) > 0 {
		list.selected = 0
	}
	list.scroll.SetContent(len(list.entries))
	list.scroll.Clamp()
}

func (list *changeList) selectedKey() string {
	if change, ok := list.selectedChange(); ok {
		return gitdiff.ChangeKey(change)
	}
	return ""
}

func (list *changeList) selectedChange() (gitrepo.Change, bool) {
	if list.selected < 0 || list.selected >= len(list.entries) || list.entries[list.selected].header {
		return gitrepo.Change{}, false
	}
	return list.entries[list.selected].change, true
}

func (list *changeList) selectKey(key string) bool {
	for i, folded := range list.folded {
		if folded {
			for _, change := range list.groups[i] {
				if gitdiff.ChangeKey(change) == key {
					list.folded[i] = false
					list.rebuild(key, sectionCount, -1)
					list.scroll.EnsureVisible(list.selected)
					return true
				}
			}
		}
	}
	for index, item := range list.entries {
		if !item.header && gitdiff.ChangeKey(item.change) == key {
			list.selected = index
			list.scroll.EnsureVisible(index)
			return true
		}
	}
	return false
}

func (list *changeList) next(from, direction int) int {
	for index := from + direction; index >= 0 && index < len(list.entries); index += direction {
		if !list.entries[index].header {
			return index
		}
	}
	return -1
}

func (list *changeList) stageSelection() (int, int) {
	return len(list.checked[sectionChanges]) + len(list.checked[sectionUntracked]),
		len(list.groups[sectionChanges]) + len(list.groups[sectionUntracked])
}

func (list *changeList) checkedChanges(sections ...section) []gitrepo.Change {
	var changes []gitrepo.Change
	for _, sec := range sections {
		for _, change := range list.groups[sec] {
			if list.checked[sec][change.Path] {
				changes = append(changes, change)
			}
		}
	}
	return changes
}

func (list *changeList) setSectionChecked(sec section, on bool) {
	if !on {
		list.checked[sec] = nil
		return
	}
	set := make(map[string]bool, len(list.groups[sec]))
	for _, change := range list.groups[sec] {
		set[change.Path] = true
	}
	list.checked[sec] = set
}

func (list *changeList) setStageSelection(on bool) {
	list.setSectionChecked(sectionChanges, on)
	list.setSectionChecked(sectionUntracked, on)
	list.owner.syncSelection()
}

func (list *changeList) toggleCheck(index int) ui.EventResult {
	item := list.entries[index]
	sec := item.section
	if item.header {
		list.setSectionChecked(sec, len(list.checked[sec]) != item.count)
	} else if list.checked[sec][item.change.Path] {
		delete(list.checked[sec], item.change.Path)
	} else {
		if list.checked[sec] == nil {
			list.checked[sec] = make(map[string]bool)
		}
		list.checked[sec][item.change.Path] = true
	}
	list.selected, list.lastRow = index, -1
	list.owner.syncSelection()
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus, Action: &ui.Action{ID: actionSelect}}
}

func (list *changeList) Children() []ui.Component {
	if list.bar.Bounds().Empty() {
		return nil
	}
	return []ui.Component{list.bar}
}

func (list *changeList) Layout(ctx ui.LayoutContext, bounds ui.Rect) {
	list.SetBounds(bounds)
	list.scroll.SetViewport(bounds.H)
	list.scroll.SetContent(len(list.entries))
	barW := 0
	if list.bar.NeededForViewport(bounds.H) {
		barW = min(ui.ScrollbarWidth, bounds.W)
	}
	list.bar.Layout(ctx, ui.Rect{X: bounds.W - barW, W: barW, H: bounds.H})
}

func (list *changeList) rowWidth() int { return list.Bounds().W - list.bar.Bounds().W }

func (panel *Panel) discardButton(action string) ui.RowButton {
	label := ui.ActionIcon{Text: "D", Nerd: "\uea7e"}.ForFont(panel.tokens.NerdFont())
	return ui.RowButton{Action: action, Label: label, Variant: ui.VariantDanger}
}

func (list *changeList) rowAction(index int) ui.RowButton {
	item := list.entries[index]
	if item.header {
		return ui.RowButton{}
	}
	var action ui.RowButton
	switch item.section {
	case sectionChanges:
		action = list.owner.discardButton(ActionDiscard)
	case sectionConflicts:
		action = ui.RowButton{Action: ActionStage, Label: "Mark resolved", Variant: ui.VariantSecondary}
	default:
		return ui.RowButton{}
	}
	// Reserve the same trailing cells with or without overflow, so folding a
	// section or changing the viewport height does not move row actions.
	track := ui.Rect{X: list.Bounds().W - ui.ScrollbarWidth, W: ui.ScrollbarWidth}
	w := ui.ButtonWidth(action.Label)
	x := list.bar.PointerHitBounds(track).X - w - 1
	if x < changeTextX+4 {
		return ui.RowButton{}
	}
	action.Rect = ui.Rect{X: x, W: w, H: 1}
	return action
}

const (
	changeCheckX = 1
	changeCodeX  = changeCheckX + ui.CheckboxWidth + 1
	changeTextX  = changeCodeX + 3
)

func (list *changeList) checkbox(item entry) ui.RowCheckbox {
	if item.section == sectionConflicts || list.rowWidth() < changeTextX {
		return ui.RowCheckbox{}
	}
	box := ui.RowCheckbox{X: changeCheckX, W: ui.CheckboxWidth, H: 1}
	checked := list.checked[item.section]
	if item.header {
		box.Checked = len(checked) == item.count
		box.Mixed = len(checked) > 0 && !box.Checked
	} else {
		box.Checked = checked[item.change.Path]
	}
	return box
}

func (list *changeList) Paint(buf *surface.CellBuffer, originX, originY int, ctx ui.PaintContext) {
	bounds := list.Bounds()
	tokens := list.owner.tokens
	bg := tokens.Color(ui.ColorBg)
	ui.FillRect(buf, originX, originY, bounds, cell.BlankCell(bg))
	list.hovered = ctx.Hovered
	x, y := originX+bounds.X, originY+bounds.Y
	width := list.rowWidth()
	if len(list.entries) == 0 {
		text, role := list.owner.emptyChangesText()
		for row, line := range rendering.WrapText(text, max(1, width-2)) {
			if row >= bounds.H {
				break
			}
			buf.WriteString(x+1, y+row, line, tokens.Color(role), bg, 0)
		}
		return
	}
	for local := 0; local < bounds.H; local++ {
		index := list.scroll.Offset() + local
		if index >= len(list.entries) {
			break
		}
		list.paintRow(buf, x, y+local, width, index, ctx.Focused)
	}
}

func (list *changeList) paintRow(buf *surface.CellBuffer, x, y, width, index int, focused bool) {
	tokens := list.owner.tokens
	item := list.entries[index]
	hovered := list.hovered && index == list.hover
	state := ui.StateDefault
	switch {
	case index == list.selected && focused:
		state = ui.StateFocused
	case index == list.selected:
		state = ui.StateSelected
	case hovered:
		state = ui.StateHovered
	}
	fill, ink, muted := paintRowFrame(buf, x, y, width, tokens, state)
	action := list.rowAction(index)
	limit := width
	if !action.Empty() {
		limit = action.X - 1
	}
	box := list.checkbox(item)
	role := ui.ColorMuted
	if box.Checked || box.Mixed {
		role = ui.ColorAccent
	}
	atCheck := hovered && box.Contains(list.hoverX, 0)
	box.Paint(buf, x, y, tokens, fill, role, ui.ResolveControlState(false, index == list.selected && focused, false, false, atCheck))
	if item.header {
		label := [...]string{"Merge Conflicts", "Staged", "Changes", "Untracked"}[item.section]
		mark := ui.DisclosureMark{X: changeCodeX, W: min(ui.DisclosureMarkWidth, max(0, width-changeCodeX)), H: 1, Expanded: !list.folded[item.section]}
		mark.Paint(buf, x, y, tokens, muted, fill, ui.StateDefault)
		text := fmt.Sprintf("%s  %d", label, item.count)
		buf.WriteString(x+changeTextX, y, rendering.TruncateVisual(text, max(0, limit-changeTextX), "…"), muted, fill, cell.AttrBold)
	} else {
		code := item.change.Code
		buf.WriteString(x+changeCodeX, y, rendering.TruncateVisual(code, min(2, max(0, width-changeCodeX)), ""), tokens.Color(gitdiff.CodeRole(code, item.change.Area)), fill, cell.AttrBold)
		name, dir := gitdiff.SplitPath(item.change.Path)
		col := changeTextX
		iconInk := cell.NoColor
		if state == ui.StateFocused {
			iconInk = ink
		}
		col += tokens.PaintFileIcon(buf, x+col, y, limit-col, name, iconInk, fill)
		nameText := rendering.TruncateVisual(name, max(0, limit-col), "…")
		attr := cell.Attrs(0)
		if index == list.selected {
			attr = cell.AttrBold
		}
		buf.WriteString(x+col, y, nameText, ink, fill, attr)
		col += rendering.VisibleWidth(nameText) + 1
		if dir != "" && col < limit {
			buf.WriteString(x+col, y, rendering.TruncateVisual(dir, limit-col, "…"), muted, fill, 0)
		}
	}
	if !action.Empty() && (hovered || index == list.selected) {
		hoveredAction := hovered && action.ActionAt(list.hoverX, 0) != ""
		action.Paint(buf, x, y, tokens, fill, ui.ResolveControlState(false, false, false, false, hoveredAction))
	}
}

func (list *changeList) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	paint := ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	if evt.IsKey() {
		return list.handleKey(evt.Key)
	}
	switch evt.Kind {
	case ui.EventMouseMotion:
		index := list.scroll.Offset() + ctx.LocalY
		if ctx.LocalY < 0 || index >= len(list.entries) {
			index = -1
		}
		if index != list.hover || ctx.LocalX != list.hoverX {
			list.hover, list.hoverX = index, ctx.LocalX
			return paint
		}
		return ui.EventResult{Handled: true}
	case ui.EventMouseWheel:
		switch evt.MouseWheel.Button {
		case tea.MouseWheelUp:
			list.scroll.ScrollBy(-3)
		case tea.MouseWheelDown:
			list.scroll.ScrollBy(3)
		}
		return paint
	case ui.EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft {
			return ui.EventResult{}
		}
		index := list.scroll.Offset() + ctx.LocalY
		if ctx.LocalY < 0 || index >= len(list.entries) {
			return ui.EventResult{Handled: true}
		}
		paint.Invalidate |= ui.InvalidateFocus
		if list.checkbox(list.entries[index]).Contains(ctx.LocalX, 0) {
			return list.toggleCheck(index)
		}
		if index == list.selected || list.hovered && index == list.hover {
			if id := list.rowAction(index).ActionAt(ctx.LocalX, 0); id != "" {
				paint.Action = list.intent(id, index)
				return paint
			}
		}
		if list.entries[index].header {
			return list.toggleSection(index)
		}
		now := time.Now()
		double := index == list.lastRow && now.Sub(list.lastAt) <= 400*time.Millisecond
		list.lastRow, list.lastAt = index, now
		list.selected = index
		paint.Action = &ui.Action{ID: actionSelect}
		if double {
			paint.Action = &ui.Action{ID: ActionReview, Payload: list.selectedKey()}
		}
		return paint
	}
	return ui.EventResult{}
}

// intent builds an action for a single file row.
func (list *changeList) intent(id string, index int) *ui.Action {
	item := list.entries[index]
	if id == ActionDiscard || id == ActionOpenFile {
		return &ui.Action{ID: id, Payload: item.change}
	}
	return &ui.Action{ID: id, Payload: []gitrepo.Change{item.change}}
}

func (list *changeList) move(direction int) bool {
	next := list.selected + direction
	if next < 0 || next >= len(list.entries) {
		return false
	}
	list.selected = next
	list.scroll.EnsureVisible(next)
	if direction < 0 && next > 0 && list.entries[next-1].header {
		list.scroll.EnsureVisible(next - 1)
	}
	return true
}

func (list *changeList) toggleSection(index int) ui.EventResult {
	target := list.entries[index].section
	list.folded[target] = !list.folded[target]
	list.rebuild("", target, index)
	list.scroll.EnsureVisible(list.selected)
	list.lastRow = -1
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: actionSelect}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
}

func (list *changeList) handleKey(key tea.KeyPressMsg) ui.EventResult {
	paint := ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	selectAction := &ui.Action{ID: actionSelect}
	if list.selected >= 0 && list.selected < len(list.entries) {
		item := list.entries[list.selected]
		switch key.String() {
		case "left":
			if !list.folded[item.section] {
				return list.toggleSection(list.selected)
			}
			return paint
		case "right":
			if item.header && list.folded[item.section] {
				return list.toggleSection(list.selected)
			}
		case "enter":
			if item.header {
				return list.toggleSection(list.selected)
			}
		case "space":
			if item.section != sectionConflicts {
				return list.toggleCheck(list.selected)
			}
		}
	}
	switch key.String() {
	case "up", "k":
		if list.move(-1) {
			paint.Action = selectAction
		}
	case "down", "j":
		if list.move(1) {
			paint.Action = selectAction
		}
	case "home":
		list.selected = list.next(-1, 1)
		list.scroll.ScrollTo(0)
		paint.Action = selectAction
	case "end":
		list.selected = list.next(len(list.entries), -1)
		list.scroll.EnsureVisible(list.selected)
		paint.Action = selectAction
	case "pgup", "pgdown":
		direction := 1
		if key.String() == "pgup" {
			direction = -1
		}
		for step := 0; step < max(1, list.scroll.Viewport()-1); step++ {
			if !list.move(direction) {
				break
			}
		}
		paint.Action = selectAction
	case "enter":
		if _, ok := list.selectedChange(); ok {
			paint.Action = &ui.Action{ID: ActionReview, Payload: list.selectedKey()}
		}
	case "o":
		if _, ok := list.selectedChange(); ok {
			paint.Action = list.intent(ActionOpenFile, list.selected)
		}
	case "d", "delete":
		if change, ok := list.selectedChange(); ok && change.Area == gitrepo.AreaWorking {
			paint.Action = list.intent(ActionDiscard, list.selected)
		}
	case "ctrl+a":
		list.setStageSelection(true)
	case "space":
		return paint // Unresolved conflicts are never part of bulk staging.
	default:
		return ui.EventResult{}
	}
	return paint
}

func (list *changeList) Semantics() ui.Semantics {
	value := ""
	if change, ok := list.selectedChange(); ok {
		value = change.Path
	}
	return ui.Semantics{Role: ui.RoleList, Label: "Changed files", Value: value, Description: "Space checks a row. Ctrl+A selects all unstaged files. Enter opens the review or folds a section."}
}
