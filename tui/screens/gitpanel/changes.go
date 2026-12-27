package gitpanel

import (
	"fmt"
	"slices"
	"strings"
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

// sectionTitles name the sections in their order.
var sectionTitles = [sectionCount]string{"Merge Conflicts", "Staged", "Changes", "Untracked"}

type entry struct {
	header  bool
	section section
	count   int
	change  gitrepo.Change
}

// changeList keeps the preview cursor separate from the checked file sets.
type changeList struct {
	ui.Base
	wheel    ui.WheelRest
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
	// phone lays the list out for a finger (Layout): every entry is one
	// touch target, PhoneTargetRows high.
	phone bool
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

// stageChecked reports whether files outside the index are checked.
func (list *changeList) stageChecked() bool {
	checked, _ := list.stageSelection()
	return checked > 0
}

// changes lists every shown change, folded or not.
func (list *changeList) changes() []gitrepo.Change { return slices.Concat(list.groups[:]...) }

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
	list.owner.syncCommit()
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
	list.owner.syncCommit()
	// A phone shows the selection actions only while files are checked.
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus | ui.InvalidateLayout, Action: &ui.Action{ID: actionSelect}}
}

func (list *changeList) Children() []ui.Component {
	if list.bar.Bounds().Empty() {
		return nil
	}
	return []ui.Component{list.bar}
}

func (list *changeList) Layout(ctx ui.LayoutContext, bounds ui.Rect) {
	list.SetBounds(bounds)
	list.phone = ctx.Phone()
	viewport := bounds.H / list.pitch()
	list.scroll.SetViewport(viewport)
	list.scroll.SetStep(list.pitch())
	list.scroll.SetContent(len(list.entries))
	barW := 0
	if list.bar.NeededForViewport(viewport) {
		barW = min(ui.ScrollbarWidth, bounds.W)
	}
	list.bar.Layout(ctx, ui.Rect{X: bounds.W - barW, W: barW, H: bounds.H})
}

// pitch is the height of one entry: one row, or one touch target on a
// phone. The scroll model counts entries, so paint, pointing and scrolling
// all go through pitch and entryAt.
func (list *changeList) pitch() int {
	if list.phone {
		return ui.PhoneTargetRows
	}
	return 1
}

// entryAt is the entry at list-local row localY, or -1.
func (list *changeList) entryAt(localY int) int {
	if localY < 0 {
		return -1
	}
	index := list.scroll.Offset() + localY/list.pitch()
	if index >= len(list.entries) {
		return -1
	}
	return index
}

// anyChecked reports checked files in any section: a phone list is then in
// selection mode, and a tap changes a check instead of opening the file.
func (list *changeList) anyChecked() bool {
	for _, checked := range list.checked {
		if len(checked) > 0 {
			return true
		}
	}
	return false
}

// rowWidth is the width of a row beside the scrollbar. A phone's scroll
// position stands on the margin, so its rows never move for it.
func (list *changeList) rowWidth() int {
	if list.phone {
		return list.Bounds().W
	}
	return list.Bounds().W - list.bar.Bounds().W
}

func (panel *Panel) discardButton(action string) ui.RowButton {
	label := ui.ActionIcon{Text: "D", Nerd: "\uf0e2"}.ForFont(panel.tokens.NerdFont())
	return ui.RowButton{Action: action, Label: label, Variant: ui.VariantDanger}
}

// rowActions are what one row offers under the pointer or the cursor: a
// file goes to the next commit or leaves it, a section does that for all of
// its files, and an edit can be undone.
func (list *changeList) rowActions(index int) []ui.RowButton {
	item := list.entries[index]
	stage := ui.RowButton{Action: ActionStage, Label: "Stage", Variant: ui.VariantSecondary}
	if item.section == sectionStaged {
		stage.Action, stage.Label = ActionUnstage, "Unstage"
	}
	var actions []ui.RowButton
	switch {
	case item.section == sectionConflicts && item.header:
		return nil
	case item.section == sectionConflicts:
		stage.Label = "Mark resolved"
		actions = []ui.RowButton{stage}
	case item.header:
		stage.Label += " all"
		actions = []ui.RowButton{stage}
	case item.section == sectionChanges:
		actions = []ui.RowButton{stage, list.owner.discardButton(ActionDiscard)}
	default:
		actions = []ui.RowButton{stage}
	}
	return list.owner.placeRowActions(list.Bounds().W, list.bar, actions...)
}

// placeRowActions puts the actions of a row at the end of a list of width
// columns. They reserve the same trailing cells with or without overflow, so
// folding a section or changing the viewport height does not move them.
func (panel *Panel) placeRowActions(width int, bar *ui.ScrollbarControl, actions ...ui.RowButton) []ui.RowButton {
	track := ui.Rect{X: width - ui.ScrollbarWidth, W: ui.ScrollbarWidth}
	end := bar.PointerHitBounds(track).X - 1
	for i := len(actions) - 1; i >= 0; i-- {
		w := ui.ButtonWidth(actions[i].Label)
		if end-w < changeTextX+minNameCols {
			return actions[i+1:] // a narrow row keeps its name
		}
		end -= w
		actions[i].Rect = ui.Rect{X: end, W: w, H: 1}
		actions[i].Disabled = panel.selectionBlocked()
		end--
	}
	return actions
}

// minNameCols is the least room of a file name before the actions of its row.
const minNameCols = 16

// actionsShown reports a row whose actions are on the screen.
func (list *changeList) actionsShown(index int) bool {
	return index == list.selected || list.hovered && index == list.hover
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
	for local := 0; local+list.pitch() <= bounds.H; local += list.pitch() {
		index := list.entryAt(local)
		if index < 0 {
			break
		}
		if list.phone {
			list.paintPhoneRow(buf, x, y+local, width, index)
			continue
		}
		list.paintRow(buf, x, y+local, width, index, ctx.Focused)
	}
}

// AheadScroll implements ui.AheadPainter.
func (list *changeList) AheadScroll() (*ui.ScrollModel, ui.Rect) {
	r := list.Bounds()
	return list.scroll, ui.Rect{W: r.W, H: r.H / list.pitch() * list.pitch()}
}

// AheadReady implements ui.AheadPainter.
func (list *changeList) AheadReady(row int) bool {
	return row >= 0 && row < len(list.entries)*list.pitch()
}

// PaintAhead implements ui.AheadPainter.
func (list *changeList) PaintAhead(buf *surface.CellBuffer, first, rows, width int, ctx ui.PaintContext) {
	at := *list
	at.scroll = list.scroll.ScrolledTo(first, rows)
	at.SetBounds(ui.Rect{W: width, H: rows})
	at.Paint(buf, 0, 0, ctx)
}

// paintPhoneRow draws entry index as a phone row from row y, the way Files
// draws a file: the large file icon on the margin, the name and its folder,
// and at the end the Git status, after a check when the file is selected.
// A section is a phone section title on the row's last line, close to its
// files. A finger leaves no cursor.
func (list *changeList) paintPhoneRow(buf *surface.CellBuffer, x, y, width, index int) {
	tokens := list.owner.tokens
	item := list.entries[index]
	bg, muted := tokens.Color(ui.ColorBg), tokens.Color(ui.ColorMuted)
	buf.FillRect(surface.Rect{X: x, Y: y, W: width, H: ui.PhoneTargetRows}, cell.BlankCell(bg))
	if item.header {
		title := ui.DisclosureRow{Y: ui.PhoneTargetRows - 1, W: width, H: 1, Label: sectionTitles[item.section],
			Count: item.count, Expanded: !list.folded[item.section], Phone: true}
		title.Paint(buf, x, y, tokens, ui.StateDefault)
		return
	}
	mid := y + ui.PhoneTargetRows/2
	name, dir := gitdiff.SplitPath(item.change.Path)
	col := x
	if icon, ink := tokens.FileIcon(name); icon != "" {
		ui.PaintIcon(buf, col, mid, icon, ink, bg, true, false)
		col = x + ui.PhoneLabelCol - ui.PhoneMargin
	}
	end := x + width
	code := strings.TrimSpace(item.change.Code)
	end -= rendering.VisibleWidth(code)
	buf.WriteString(end, mid, code, tokens.Color(gitdiff.CodeRole(item.change.Code, item.change.Area)), bg, cell.AttrBold)
	if list.checkbox(item).Checked {
		check := ui.CheckIcon.ForFont(tokens.NerdFont())
		end -= rendering.VisibleWidth(check) + 1
		buf.WriteString(end, mid, check, tokens.Color(ui.ColorAccent), bg, cell.AttrBold)
	}
	limit := end - 2
	if limit <= col {
		return
	}
	col = buf.WriteString(col, mid, rendering.TruncateVisual(name, limit-col, "…"), tokens.Color(ui.ColorFg), bg, 0)
	if dir != "" && col+2 < limit {
		buf.WriteString(col+2, mid, rendering.TruncateVisual(dir, limit-col-2, "…"), muted, bg, 0)
	}
}

// tap is a finger's press on entry index. A section title folds or opens
// the section. A file opens its review; while files are checked, a tap
// changes the file's check instead, as a phone list in selection mode does.
func (list *changeList) tap(index int) ui.EventResult {
	item := list.entries[index]
	if item.header {
		return list.toggleSection(index)
	}
	if list.anyChecked() && item.section != sectionConflicts {
		return list.toggleCheck(index)
	}
	list.selected, list.lastRow = index, -1
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus,
		Action: &ui.Action{ID: ActionReview, Payload: list.selectedKey()}}
}

// ChangeAt reports the changed file at row localY of the change list, for
// the file's context menu. A section title is not a file.
func (panel *Panel) ChangeAt(localY int) (gitrepo.Change, bool) {
	index := panel.list.entryAt(localY)
	if index < 0 || panel.list.entries[index].header {
		return gitrepo.Change{}, false
	}
	return panel.list.entries[index].change, true
}

// ChangeChecked reports whether the change is checked for staging.
func (panel *Panel) ChangeChecked(change gitrepo.Change) bool {
	for sec, group := range panel.list.groups {
		for _, c := range group {
			if c.Path == change.Path && c.Area == change.Area {
				return panel.list.checked[sec][c.Path]
			}
		}
	}
	return false
}

// SetChangeChecked checks or clears the change for staging, as its check
// box does.
func (panel *Panel) SetChangeChecked(change gitrepo.Change, on bool) {
	for index, item := range panel.list.entries {
		if !item.header && item.change.Path == change.Path && item.change.Area == change.Area {
			if panel.list.checked[item.section][item.change.Path] != on {
				panel.list.toggleCheck(index)
			}
			return
		}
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
	var actions []ui.RowButton
	if list.actionsShown(index) {
		actions = list.rowActions(index)
	}
	limit := width
	if len(actions) > 0 {
		limit = actions[0].X - 1
	}
	box := list.checkbox(item)
	role := ui.ColorMuted
	if box.Checked || box.Mixed {
		role = ui.ColorAccent
	}
	atCheck := hovered && box.Contains(list.hoverX, 0)
	box.Paint(buf, x, y, tokens, fill, role, ui.ResolveControlState(false, index == list.selected && focused, false, false, atCheck))
	if item.header {
		label := sectionTitles[item.section]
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
	for _, action := range actions {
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
		index := list.entryAt(ctx.LocalY)
		if index != list.hover || ctx.LocalX != list.hoverX {
			list.hover, list.hoverX = index, ctx.LocalX
			return paint
		}
		return ui.EventResult{Handled: true}
	case ui.EventMouseWheel:
		list.scroll.ScrollBy(list.wheel.Items(evt, list.pitch()))
		return paint
	case ui.EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft {
			return ui.EventResult{}
		}
		index := list.entryAt(ctx.LocalY)
		if index < 0 {
			return ui.EventResult{Handled: true}
		}
		if list.phone {
			return list.tap(index)
		}
		paint.Invalidate |= ui.InvalidateFocus
		if list.checkbox(list.entries[index]).Contains(ctx.LocalX, 0) {
			return list.toggleCheck(index)
		}
		if list.actionsShown(index) {
			for _, action := range list.rowActions(index) {
				if id := action.ActionAt(ctx.LocalX, 0); id != "" {
					paint.Action = list.intent(id, index)
					return paint
				}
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

// intent builds an action for one row: a file, or every file of a section.
func (list *changeList) intent(id string, index int) *ui.Action {
	item := list.entries[index]
	if item.header {
		return &ui.Action{ID: id, Payload: slices.Clone(list.groups[item.section])}
	}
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
	if key.String() == "esc" && list.owner.AnyChecked() {
		// As in every list with checks: Esc clears them before it leaves.
		list.owner.ClearChecks()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateLayout}
	}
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
	return ui.Semantics{Role: ui.RoleList, Label: "Changed files", Value: value, Description: "Space checks a row. Ctrl+A selects all unstaged files. Esc clears the checks. Enter opens the review or folds a section."}
}
