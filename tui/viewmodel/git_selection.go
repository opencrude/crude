package viewmodel

import (
	"fmt"

	"crude/tui/ui"
)

// gitSelectionRow is one file or repository that a Git action can take.
type gitSelectionRow struct {
	id, label, filePath, search string
}

// gitSelection asks which rows an action takes. It starts with the rows that
// the person already checked in the panel.
type gitSelection struct {
	title, search, empty string
	one, many            string // "file", "files"
	limit                int    // most rows at a time; 0 has no limit
	rows                 []gitSelectionRow
	checked              func(id string) bool
	current              func() bool
	submit               func(ids []string)
}

// openGitSelection shows the rows with a check in front of each, one command
// for all of them and one that goes on with the checked ones.
func (m *App) openGitSelection(spec gitSelection) {
	if !spec.current() {
		return
	}
	menu := &ui.ContextMenuState{Title: spec.title, SearchPlaceholder: spec.search}
	selected := make(map[string]bool)
	for _, row := range spec.rows {
		if spec.checked != nil && spec.checked(row.id) && (spec.limit == 0 || len(selected) < spec.limit) {
			selected[row.id] = true
		}
	}
	items := make([]ui.ContextMenuItem, len(spec.rows))
	controls := make([]ui.ContextMenuItem, 0, 2)
	count := func(n int) string {
		if n == 1 {
			return "1 " + spec.one
		}
		return fmt.Sprintf("%d %s", n, spec.many)
	}
	everything := func() bool { return len(selected) == len(spec.rows) }
	tokens := m.rootHost.Tokens()
	sync := func() {
		for i, row := range spec.rows {
			items[i].Mark, items[i].MarkTone = ui.ChoiceMark(tokens, true, selected[row.id]), ui.ColorFg
			if selected[row.id] {
				items[i].MarkTone = ui.ColorAccent
			}
		}
		next := &controls[len(controls)-1]
		next.Disabled, next.Label = len(selected) == 0, "Select at least one "+spec.one
		if len(selected) > 0 {
			next.Label = "Continue with " + count(len(selected)) + "…"
		}
		if len(controls) > 1 {
			controls[0].Label = "Select all " + count(len(spec.rows))
			if everything() {
				controls[0].Label = "Clear selection"
			}
		}
	}
	change := func(run func()) func() {
		return func() {
			if !spec.current() || m.LastContextMenu != menu {
				return
			}
			run()
			sync()
			m.refreshGitSelection(menu)
		}
	}
	for i, row := range spec.rows {
		items[i] = ui.ContextMenuItem{ID: row.id, FilePath: row.filePath, Label: row.label, SearchText: row.search, KeepOpen: true, Action: change(func() {
			switch {
			case selected[row.id]:
				delete(selected, row.id)
			case spec.limit > 0 && len(selected) >= spec.limit:
				m.Feedback.NotifyError(fmt.Sprintf("Select at most %s at a time.", count(spec.limit)))
			default:
				selected[row.id] = true
			}
		})}
	}
	if len(spec.rows) > 1 && (spec.limit == 0 || len(spec.rows) <= spec.limit) {
		controls = append(controls, ui.ContextMenuItem{ID: "git-select-all", KeepOpen: true, Action: change(func() {
			if everything() {
				clear(selected)
				return
			}
			for _, row := range spec.rows {
				selected[row.id] = true
			}
		})})
	}
	controls = append(controls, ui.ContextMenuItem{ID: "git-select-continue", Action: func() {
		if !spec.current() || len(selected) == 0 {
			return
		}
		ids := make([]string, 0, len(selected))
		for _, row := range spec.rows {
			if selected[row.id] {
				ids = append(ids, row.id)
			}
		}
		spec.submit(ids)
	}})
	sync()
	if len(items) == 0 {
		items = append(items, ui.ContextMenuItem{Label: spec.empty, Disabled: true})
		controls = nil
	}
	menu.Sections = []ui.ContextMenuSection{{SectionLabel: spec.title, Searchable: true, Items: items}, {Items: controls}}
	m.openContextMenuState(m.gitMenuAnchor(), menu)
}

func (m *App) refreshGitSelection(menu *ui.ContextMenuState) {
	menu.Build()
	if fw := m.overlayHost.Window(ui.OverlayContextMenu); fw != nil {
		if frame, ok := fw.Content.(*ui.ComponentWidget); ok {
			ui.RefreshContextMenu(frame)
		}
	}
}
