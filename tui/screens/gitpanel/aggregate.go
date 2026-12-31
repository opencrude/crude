package gitpanel

import (
	"fmt"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/gitdiff"
	"crude/tui/surface"
	"crude/tui/ui"
)

const (
	// ChangesScopeID toggles between changes in one worktree and all worktrees.
	ChangesScopeID ui.ComponentID = "gitpanel/changes-scope"
	// AllChangesID identifies the grouped workspace Changes list.
	AllChangesID ui.ComponentID = "gitpanel/all-changes"

	// ActionToggleChangesScope requests the other Changes scope.
	ActionToggleChangesScope = "gitpanel.toggle-changes-scope"
	// ActionOpenRepositoryChange opens a change in its owning worktree.
	ActionOpenRepositoryChange = "gitpanel.open-repository-change"
	// ActionStageRepositories stages the exact checked changes of each
	// worktree (payload []RepositoryChangeSet).
	ActionStageRepositories = "gitpanel.stage-repositories"
	// ActionUnstageRepositories unstages them (payload []RepositoryChangeSet).
	ActionUnstageRepositories = "gitpanel.unstage-repositories"
	// ActionDiscardRepositoryChange reviews one working change of a worktree
	// before it discards it (payload RepositoryChangeSet with one change).
	ActionDiscardRepositoryChange = "gitpanel.discard-repository-change"
	// ActionCommitRepositories commits the staged changes of every worktree
	// that has some, with one message (payload string).
	ActionCommitRepositories = "gitpanel.commit-repositories"
)

// RepositoryChange identifies a change by both its worktree and its path/area key.
type RepositoryChange struct{ Root, Key string }

// RepositoryChanges is one worktree's group in the workspace Changes list.
type RepositoryChanges struct {
	Root, Label string
	Changes     []gitrepo.Change
	Stale       bool
}

// RepositoryChangeSet is the exact changes chosen in one worktree.
type RepositoryChangeSet struct {
	Root    string
	Changes []gitrepo.Change
}

// AllRepositoryChanges reports whether the grouped Changes scope is selected.
func (panel *Panel) AllRepositoryChanges() bool { return panel.allChanges }

// SetAllRepositoryChanges records the user's scope choice. It does not change
// the open repository or its commit message.
func (panel *Panel) SetAllRepositoryChanges(all bool) {
	panel.scopeChosen = len(panel.repos.rows) > 0
	panel.setAllChanges(all)
}

func (panel *Panel) setAllChanges(all bool) {
	if all == panel.allChanges {
		return
	}
	panel.allChanges = all
	label := "All repositories"
	if all {
		label = "Current repository"
	}
	panel.scope.SetLabel(label)
	panel.syncTabs()
	panel.syncCommit()
}

// preferAllRepositories shows every repository's changes when the workspace
// has more than one, until the user picks a scope. Nobody should have to pick
// a repository before staging or committing.
func (panel *Panel) preferAllRepositories() {
	if !panel.scopeChosen {
		panel.setAllChanges(len(panel.repos.rows) > 1)
	}
}

// SetAllChanges installs grouped rows only when their evidence changes. The
// progress text is separate so checking a clean repository cannot move focus.
func (panel *Panel) SetAllChanges(groups []RepositoryChanges, status string, rowsChanged bool) {
	panel.allChangesStatus = status
	if !rowsChanged {
		return
	}
	panel.allList.setGroups(groups)
	panel.syncTabs()
	panel.syncCommit()
}

// RepositoryChangeGroups returns the groups that every repository's Changes shows.
func (panel *Panel) RepositoryChangeGroups() []RepositoryChanges { return panel.allList.groups }

// SelectRepositoryChange selects one change of one worktree in every
// repository's Changes, unfolding its group. It reports whether it is listed.
func (panel *Panel) SelectRepositoryChange(target RepositoryChange) bool {
	list := panel.allList
	if list.folded[target.Root] {
		list.folded[target.Root] = false
		list.rebuild(target.Root, target.Key, false, list.selected)
	}
	for index, item := range list.entries {
		if !item.header && item.key == target.Key && list.groups[item.group].Root == target.Root {
			list.selected = index
			list.scroll.EnsureVisible(index)
			return true
		}
	}
	return false
}

// AllChangesStatus describes coverage separately from the rows it qualifies.
func AllChangesStatus(remaining, failed, changed int, discovering bool) string {
	switch {
	case discovering:
		return "Finding repositories…"
	case remaining != 0:
		return fmt.Sprintf("Checking %d…", remaining)
	case failed != 0:
		return fmt.Sprintf("%d unavailable", failed)
	case changed != 0:
		return "All changes"
	default:
		return "No changes"
	}
}

// allEntry is a repository header or one of its changes.
type allEntry struct {
	header bool
	group  int
	change gitrepo.Change
	key    string
}

// allChangesList is Changes for every repository: collapsible groups with
// the same checkboxes, codes and row actions as one repository's list.
type allChangesList struct {
	changeRows
	groups  []RepositoryChanges
	entries []allEntry
	folded  map[string]bool
	checked map[string]map[string]bool // root → change key
	// Counts change with the snapshot or a checkbox, never with layout.
	files, stagedFiles, stagedRoots, stageableFiles int
	checkedWorking, checkedIndex                    int
}

func newAllChangesList(owner *Panel) *allChangesList {
	return &allChangesList{changeRows: newChangeRows(owner, AllChangesID), folded: map[string]bool{}, checked: map[string]map[string]bool{}}
}

// setGroups keeps the selection and the checks of every change still listed.
func (list *allChangesList) setGroups(groups []RepositoryChanges) {
	root, key, header := list.selectedTarget()
	previous := list.selected
	list.groups = groups
	old := list.checked
	list.checked = make(map[string]map[string]bool, len(old))
	list.files, list.stagedFiles, list.stagedRoots, list.stageableFiles = 0, 0, 0, 0
	list.checkedWorking, list.checkedIndex = 0, 0
	list.hover = -1
	if len(groups) == 0 {
		clear(list.folded)
	}
	for _, group := range groups {
		list.files += len(group.Changes)
		if group.Stale {
			continue
		}
		before := list.stagedFiles
		set := old[group.Root]
		for _, change := range group.Changes {
			switch {
			case stageable(change):
				list.stageableFiles++
			case change.Area == gitrepo.AreaStaged:
				list.stagedFiles++
			default:
				continue
			}
			if len(set) != 0 {
				k := gitdiff.ChangeKey(change)
				if set[k] {
					list.check(group.Root, k, change.Area, true)
				}
			}
		}
		if before != list.stagedFiles {
			list.stagedRoots++
		}
	}
	list.rebuild(root, key, header, previous)
}

func (list *allChangesList) rebuild(root, key string, header bool, previous int) {
	list.entries = list.entries[:0]
	for index, group := range list.groups {
		list.entries = append(list.entries, allEntry{header: true, group: index})
		if list.folded[group.Root] {
			continue
		}
		for _, change := range group.Changes {
			list.entries = append(list.entries, allEntry{group: index, change: change, key: gitdiff.ChangeKey(change)})
		}
	}
	list.selected = -1
	for index, item := range list.entries {
		if list.groups[item.group].Root == root && item.header == header && (header || item.key == key) {
			list.selected = index
			break
		}
	}
	if list.selected < 0 && len(list.entries) > 0 {
		list.selected = min(max(previous, 0), len(list.entries)-1)
	}
	list.scroll.SetContent(len(list.entries))
	list.scroll.Clamp()
}

func (list *allChangesList) selectedTarget() (root, key string, header bool) {
	if list.selected < 0 || list.selected >= len(list.entries) {
		return "", "", false
	}
	item := list.entries[list.selected]
	return list.groups[item.group].Root, item.key, item.header
}

func stageable(change gitrepo.Change) bool {
	return change.Area == gitrepo.AreaWorking || change.Area == gitrepo.AreaUntracked
}

func (list *allChangesList) stageSelection() (checked, total int) {
	return list.checkedWorking, list.stageableFiles
}

// checkedSets returns checked changes matching keep, grouped in display order.
func (list *allChangesList) checkedSets(keep func(gitrepo.Change) bool) []RepositoryChangeSet {
	return list.changeSets(func(root string, change gitrepo.Change) bool {
		return keep(change) && list.checked[root][gitdiff.ChangeKey(change)]
	})
}

// stageableSets returns every change that Stage can take.
func (list *allChangesList) stageableSets() []RepositoryChangeSet {
	return list.changeSets(func(_ string, change gitrepo.Change) bool { return stageable(change) })
}

func (list *allChangesList) changeSets(keep func(string, gitrepo.Change) bool) []RepositoryChangeSet {
	var sets []RepositoryChangeSet
	for _, group := range list.groups {
		if group.Stale {
			continue
		}
		var changes []gitrepo.Change
		for _, change := range group.Changes {
			if keep(group.Root, change) {
				changes = append(changes, change)
			}
		}
		if len(changes) > 0 {
			sets = append(sets, RepositoryChangeSet{Root: group.Root, Changes: changes})
		}
	}
	return sets
}

// setStageSelection checks every stageable change, or clears every check.
func (list *allChangesList) setStageSelection(on bool) {
	clear(list.checked)
	list.checkedWorking, list.checkedIndex = 0, 0
	if on {
		for _, group := range list.groups {
			if group.Stale {
				continue
			}
			for _, change := range group.Changes {
				if stageable(change) {
					list.check(group.Root, gitdiff.ChangeKey(change), change.Area, true)
				}
			}
		}
	}
	list.owner.syncSelection()
}

func (list *allChangesList) check(root, key string, area gitrepo.ChangeArea, on bool) {
	if list.checked[root][key] == on {
		return
	}
	count := &list.checkedWorking
	if area == gitrepo.AreaStaged {
		count = &list.checkedIndex
	}
	if !on {
		*count--
		delete(list.checked[root], key)
		return
	}
	if list.checked[root] == nil {
		list.checked[root] = make(map[string]bool)
	}
	*count++
	list.checked[root][key] = true
}

// groupState reports whether every or some checkable change of a group is checked.
func (list *allChangesList) groupState(group RepositoryChanges) (all, some bool) {
	checked := len(list.checked[group.Root])
	if checked == 0 {
		return false, false
	}
	total := 0
	for _, change := range group.Changes {
		if change.Area == gitrepo.AreaConflict {
			continue
		}
		total++
	}
	return total > 0 && checked == total, checked > 0 && checked < total
}

func (list *allChangesList) toggleCheck(index int) ui.EventResult {
	item := list.entries[index]
	group := list.groups[item.group]
	if group.Stale {
		return ui.EventResult{Handled: true}
	}
	if item.header {
		all, _ := list.groupState(group)
		for _, change := range group.Changes {
			if change.Area != gitrepo.AreaConflict {
				list.check(group.Root, gitdiff.ChangeKey(change), change.Area, !all)
			}
		}
	} else if item.change.Area != gitrepo.AreaConflict {
		list.check(group.Root, item.key, item.change.Area, !list.checked[group.Root][item.key])
	}
	list.selected = index
	list.owner.syncSelection()
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus | ui.InvalidateLayout}
}

func (list *allChangesList) toggleGroup(index int) ui.EventResult {
	group := list.groups[list.entries[index].group]
	list.folded[group.Root] = !list.folded[group.Root]
	list.rebuild(group.Root, "", true, index)
	list.scroll.EnsureVisible(list.selected)
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
}

// Tooltip names an action of the row under the pointer.
func (list *allChangesList) Tooltip() (string, ui.Rect, bool) {
	if list.hover < 0 || list.hover >= len(list.entries) {
		return "", ui.Rect{}, false
	}
	return list.actionTooltip(list.rowActions(list.hover))
}

// rowActions are the actions of a change, on the same cells as in the
// single-repository list so the two scopes keep their controls in place.
func (list *allChangesList) rowActions(index int) []ui.RowButton {
	item := list.entries[index]
	if item.header || item.change.Area == gitrepo.AreaConflict || list.groups[item.group].Stale {
		return nil
	}
	stage := ui.RowButton{Action: ActionStageRepositories, Label: "Stage", Icon: ui.StageIcon, Variant: ui.VariantSecondary}
	switch item.change.Area {
	case gitrepo.AreaStaged:
		stage.Action, stage.Label, stage.Icon = ActionUnstageRepositories, "Unstage", ui.UnstageIcon
	case gitrepo.AreaWorking:
		return list.owner.placeRowActions(list.Bounds().W, stage, list.owner.discardButton(ActionDiscardRepositoryChange))
	}
	return list.owner.placeRowActions(list.Bounds().W, stage)
}

func (list *allChangesList) checkbox(item allEntry) ui.RowCheckbox {
	if list.groups[item.group].Stale || list.rowWidth() < list.textX() || !item.header && item.change.Area == gitrepo.AreaConflict {
		return ui.RowCheckbox{}
	}
	box := ui.RowCheckbox{X: changeCheckX, W: ui.CheckboxWidth(list.owner.tokens), H: 1}
	group := list.groups[item.group]
	if item.header {
		box.Checked, box.Mixed = list.groupState(group)
	} else {
		box.Checked = list.checked[group.Root][item.key]
	}
	return box
}

func (list *allChangesList) Paint(buf *surface.CellBuffer, originX, originY int, ctx ui.PaintContext) {
	bounds := list.Bounds()
	tokens := list.owner.tokens
	bg := tokens.Color(ui.ColorBg)
	ui.FillRect(buf, originX, originY, bounds, cell.BlankCell(bg))
	list.hovered = ctx.Hovered
	x, y := originX+bounds.X, originY+bounds.Y
	width := list.rowWidth()
	if len(list.entries) == 0 {
		text, role := list.owner.emptyAllChangesText()
		list.owner.paintEmptyList(buf, originX, originY, bounds, text, role)
		return
	}
	if !list.phone {
		defer ui.RoundRows(buf, ui.Rect{X: x, Y: y, W: width, H: bounds.H}, bg, tokens)
	}
	for local := 0; local+list.pitch() <= bounds.H; local += list.pitch() {
		index := list.entryAt(local)
		if index < 0 {
			break
		}
		if !list.phone {
			list.paintRow(buf, x, y+local, width, index, ctx.Focused)
			continue
		}
		item := list.entries[index]
		group := list.groups[item.group]
		if item.header {
			title := ui.DisclosureRow{Label: group.Label, Count: len(group.Changes), Expanded: !list.folded[group.Root]}
			if group.Stale {
				title.Detail = "Read failed"
			}
			list.paintHeading(buf, x, y+local, width, title)
		} else {
			list.paintFile(buf, x, y+local, width, item.change, list.checkbox(item).Checked)
		}
	}
}

// PaintAhead implements ui.AheadPainter.
func (list *allChangesList) PaintAhead(buf *surface.CellBuffer, first, rows, width int, ctx ui.PaintContext) {
	at := *list
	at.scroll = list.scroll.ScrolledTo(first, rows)
	at.SetBounds(ui.Rect{W: width, H: rows})
	at.Paint(buf, 0, 0, ctx)
}

func (list *allChangesList) paintRow(buf *surface.CellBuffer, x, y, width, index int, focused bool) {
	tokens := list.owner.tokens
	item := list.entries[index]
	group := list.groups[item.group]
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
	} else if state == ui.StateFocused {
		role = ui.ColorFg // as clear as the text of the row that the keys act on
	}
	box.Paint(buf, x, y, tokens, fill, role, ui.ResolveControlState(false, false, false, false, hovered && box.Contains(list.hoverX, 0)))
	if item.header {
		mark := ui.DisclosureMark{X: list.codeX(), W: min(ui.DisclosureMarkWidth, max(0, width-list.codeX())), H: 1, Expanded: !list.folded[group.Root]}
		mark.Paint(buf, x, y, tokens, muted, fill, ui.StateDefault)
		text := fmt.Sprintf("%s  %d", group.Label, len(group.Changes))
		if group.Stale {
			text, ink = "! "+text, tokens.Color(ui.ColorWarning)
		}
		col := x + list.textX()
		written := rendering.TruncateVisual(text, max(0, limit-list.textX()), "…")
		buf.WriteString(col, y, written, ink, fill, cell.AttrBold)
		col += rendering.VisibleWidth(written)
		if note := "  Could not read. Press Ctrl+R."; group.Stale && col+rendering.VisibleWidth(note) <= x+limit {
			buf.WriteString(col, y, note, tokens.Color(ui.ColorWarning), fill, 0)
		}
		return
	}
	code := item.change.Code
	buf.WriteString(x+list.codeX(), y, rendering.TruncateVisual(code, min(2, max(0, width-list.codeX())), ""), tokens.Color(gitdiff.CodeRole(code, item.change.Area)), fill, cell.AttrBold)
	if item.change.Area == gitrepo.AreaStaged && len(actions) == 0 {
		// The word ends where the actions of the other rows do.
		if at := actionEnd(list.Bounds().W) - rendering.VisibleWidth("Staged"); at >= list.textX()+12 {
			buf.WriteString(x+at, y, "Staged", muted, fill, 0)
			limit = at - 1
		}
	}
	iconInk, attr := cell.NoColor, cell.Attrs(0)
	if state == ui.StateFocused {
		iconInk = ink
	}
	if index == list.selected {
		attr = cell.AttrBold
	}
	gitdiff.PaintPath(buf, x+list.textX(), y, x+limit, tokens, item.change.Path, ink, iconInk, muted, fill, attr)
	for _, action := range actions {
		action.Paint(buf, x, y, tokens, fill, ui.ResolveControlState(false, false, false, false, hovered && action.ActionAt(list.hoverX, 0) != ""))
	}
}

// intent builds the action of a change row.
func (list *allChangesList) intent(id string, index int) *ui.Action {
	item := list.entries[index]
	root := list.groups[item.group].Root
	switch id {
	case ActionDiscardRepositoryChange:
		return &ui.Action{ID: id, Payload: RepositoryChangeSet{Root: root, Changes: []gitrepo.Change{item.change}}}
	case ActionStageRepositories, ActionUnstageRepositories:
		return &ui.Action{ID: id, Payload: []RepositoryChangeSet{{Root: root, Changes: []gitrepo.Change{item.change}}}}
	case ActionOpenFile:
		return &ui.Action{ID: id, Payload: item.change}
	}
	return &ui.Action{ID: ActionOpenRepositoryChange, Payload: RepositoryChange{Root: root, Key: item.key}}
}

func (list *allChangesList) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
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
		paint.Invalidate |= ui.InvalidateFocus
		if list.phone {
			if list.clickChecks(index) {
				return list.toggleCheck(index)
			}
		} else if list.checkbox(list.entries[index]).Contains(ctx.LocalX, 0) {
			return list.toggleCheck(index)
		}
		if !list.phone && list.actionsShown(index) {
			for _, action := range list.rowActions(index) {
				if action.Contains(ctx.LocalX, 0) {
					// A disabled button still owns its cells. Do not open the row.
					if !action.Disabled {
						paint.Action = list.intent(action.Action, index)
					}
					return paint
				}
			}
		}
		if list.entries[index].header {
			list.selected = index
			return list.toggleGroup(index)
		}
		if list.clickChecks(index) {
			return list.toggleCheck(index)
		}
		list.selected = index
		paint.Action = list.intent(ActionOpenRepositoryChange, index)
		return paint
	}
	return ui.EventResult{}
}

// clickChecks reports whether a click on entry index changes its check: while
// a file is checked, a click on a file never opens it.
func (list *allChangesList) clickChecks(index int) bool {
	item := list.entries[index]
	return !item.header && list.owner.AnyChecked() && item.change.Area != gitrepo.AreaConflict
}

func (list *allChangesList) move(direction int) bool {
	next := list.selected + direction
	if next < 0 || next >= len(list.entries) {
		return false
	}
	list.selected = next
	list.scroll.EnsureVisible(next)
	return true
}

func (list *allChangesList) handleKey(key tea.KeyPressMsg) ui.EventResult {
	if key.String() == "esc" && list.owner.AnyChecked() {
		// As in every list with checks: Esc clears them before it leaves.
		list.owner.ClearChecks()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateLayout}
	}
	paint := ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	if list.selected >= 0 && list.selected < len(list.entries) {
		item := list.entries[list.selected]
		folded := list.folded[list.groups[item.group].Root]
		switch key.String() {
		case "left":
			if item.header && !folded {
				return list.toggleGroup(list.selected)
			}
			if !item.header {
				// Left from a change goes to its repository, as in a tree.
				for list.selected > 0 && !list.entries[list.selected].header {
					list.selected--
				}
				list.scroll.EnsureVisible(list.selected)
			}
			return paint
		case "right":
			if item.header && folded {
				return list.toggleGroup(list.selected)
			}
			return paint
		case "enter":
			if item.header {
				return list.toggleGroup(list.selected)
			}
			paint.Action = list.intent(ActionOpenRepositoryChange, list.selected)
			return paint
		case "space":
			return list.toggleCheck(list.selected)
		case "o":
			if !item.header {
				paint.Action = list.intent(ActionOpenFile, list.selected)
			}
			return paint
		case "d", "delete":
			if !item.header && item.change.Area == gitrepo.AreaWorking && !list.groups[item.group].Stale {
				paint.Action = list.intent(ActionDiscardRepositoryChange, list.selected)
			}
			return paint
		}
	}
	switch key.String() {
	case "up", "k":
		list.move(-1)
	case "down", "j":
		list.move(1)
	case "home":
		list.selected = min(0, len(list.entries)-1)
		list.scroll.ScrollTo(0)
	case "end":
		list.selected = len(list.entries) - 1
		list.scroll.EnsureVisible(list.selected)
	case "pgup", "pgdown":
		direction := 1
		if key.String() == "pgup" {
			direction = -1
		}
		for range max(1, list.scroll.Viewport()-1) {
			if !list.move(direction) {
				break
			}
		}
	case "ctrl+a":
		list.setStageSelection(true)
	default:
		return ui.EventResult{}
	}
	return paint
}

func (list *allChangesList) Semantics() ui.Semantics {
	value := ""
	if root, _, header := list.selectedTarget(); root != "" {
		value = list.groups[list.entries[list.selected].group].Label
		if !header {
			value += ": " + list.entries[list.selected].change.Path
		}
	}
	return ui.Semantics{Role: ui.RoleList, Label: "Changed files in all repositories", Value: value, Description: "Space checks a row. Ctrl+A selects all unstaged files. Esc clears the checks. Enter opens the change or folds a repository."}
}
