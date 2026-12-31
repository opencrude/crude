package viewmodel

import (
	"fmt"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/filetree"
	"crude/tui/screens/shelltree"
	"crude/tui/ui"
	"crude/workspace/fileops"
)

// File-tree file actions: drag and drop, cut/copy/paste, duplicate and undo
// of the last move. Every pointer, keyboard and menu entry ends here, and
// every mutation goes through the workspace file owner (RenamePath,
// CopyPath), which refuses an existing target and leaves nothing behind on
// failure.

// treeClipboard is a cut or copied tree entry, owned by one workspace.
type treeClipboard struct {
	owner shellport.Workspace
	path  string
	paths []string
	cut   bool
}

// treeMove is the last move, kept so Ctrl+Z in the tree can put it back.
type treeMove struct {
	owner    shellport.Workspace
	from, to string
}

// treeMoveRequest is a dropped move awaiting confirmation.
type treeMoveRequest struct {
	owner       shellport.Workspace
	generation  uint64
	source, dir string
}

type treeCopyResultMsg struct {
	owner      shellport.Workspace
	generation uint64
	result     fileops.ResultMsg
	verb       string
}

const overlayTreeMove ui.OverlayID = "tree-move-confirm"

func (m *App) handleTreeAction(a *ui.Action) (tea.Cmd, bool) {
	if a == nil || !strings.HasPrefix(a.ID, "tree.") {
		return nil, false
	}
	if a.ID == shelltree.ActionDrag || a.ID == shelltree.ActionDrop {
		drop, ok := a.Payload.(shelltree.TreeDrop)
		switch {
		case !ok:
		case a.ID == shelltree.ActionDrag:
			m.trackTreeDrag(drop)
		default:
			return m.dropTreeEntry(drop), true
		}
		return nil, true
	}
	if a.ID == shelltree.ActionRowMenu {
		node, _ := a.Payload.(*filetree.TreeNode)
		if node == nil {
			return nil, true
		}
		if m.tree.screen == nil {
			return nil, true
		}
		rect, _ := m.mountedRowRect(m.tree.screen)
		return m.openRowMenu(rect, func(y int) bool { return m.tree.screen.NodeAtLocalY(y) == node }, m.treeResourceMenu(node)), true
	}
	path, _ := a.Payload.(string)
	if m.tree.screen != nil {
		paths, _ := m.tree.screen.ActionPaths(path)
		if len(paths) > 1 && (a.ID == shelltree.ActionCopy || a.ID == shelltree.ActionDuplicate || a.ID == shelltree.ActionDelete) {
			return m.treeGroupAction(a.ID, paths), true
		}
	}
	switch a.ID {
	case shelltree.ActionRename:
		m.startRenameInTree(path)
	case shelltree.ActionDelete:
		m.startDeleteInTree(path)
	case shelltree.ActionCut, shelltree.ActionCopy:
		m.setTreeClipboard(path, a.ID == shelltree.ActionCut)
	case shelltree.ActionPaste:
		return m.pasteTreeEntry(m.treeTargetDir(path)), true
	case shelltree.ActionDuplicate:
		return m.copyTreeEntry(path, filepath.Dir(path), "Duplicated", nil), true
	case shelltree.ActionUndo:
		return m.undoTreeMove(), true
	default:
		return nil, false
	}
	return nil, true
}

// treeTargetDir is the folder that receives a paste at path: the folder
// itself, the folder of a file, or the workspace root.
func (m *App) treeTargetDir(path string) string {
	switch {
	case path == "":
		return m.ws.RootPath()
	case m.Tree.Model.IsDir(path):
		return path
	default:
		return filepath.Dir(path)
	}
}

func (m *App) treeRel(path string) string {
	rel, err := filepath.Rel(m.ws.RootPath(), path)
	if err != nil || rel == "." {
		return m.workspaceName()
	}
	return filepath.ToSlash(rel)
}

func (m *App) dropTreeEntry(drop shelltree.TreeDrop) tea.Cmd {
	proposed := m.panes.treeFileDrop(drop.Source)
	if m.panes.layout != nil {
		m.panes.layout.drop = nil
	}
	if !drop.InTree {
		// A file released over a pane opens exactly where the preview showed.
		if drop.IsDir || proposed == nil {
			return nil
		}
		if proposed.group == 0 && m.windowDropAt(drop.X, drop.Y) {
			return m.detachToWindow(0, drop.Source)
		}
		confirmed := m.fileDropAt(drop.Source, drop.X, drop.Y)
		if confirmed == nil || confirmed.group != proposed.group || confirmed.edge != proposed.edge || confirmed.rect != proposed.rect {
			return nil
		}
		return m.openFileDrop(confirmed)
	}
	if drop.TargetDir == "" {
		return nil
	}
	m.confirmTreeMove(drop.Source, drop.TargetDir)
	return nil
}

// confirmTreeMove asks before a pointer move: a drop is easy to make by
// accident, a paste is not.
func (m *App) confirmTreeMove(source, dir string) {
	m.tree.movePending = &treeMoveRequest{owner: m.ws, generation: m.workspaces.switchGen.Load(), source: source, dir: dir}
	name := filepath.Base(source)
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title:    "Move",
		Question: fmt.Sprintf("Move %s to %s?", name, m.treeRel(dir)),
		Detail:   "From " + m.treeRel(source) + "\nTo " + m.treeRel(filepath.Join(dir, name)) + "\nPress Ctrl+Z in the file tree to move it back.",
		Buttons:  []ui.ConfirmButtonSpec{{Label: "Move", ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionNo}},
		Width:    64, FocusedIndex: 0,
	})
	m.openConfirmModal(overlayTreeMove, frame, m.activateTreeMove, func() { m.tree.movePending = nil })
}

// activateTreeMove serves both the mouse and Enter. Only the exact pending
// request of this workspace generation moves anything.
func (m *App) activateTreeMove(choice int) tea.Cmd {
	request := m.tree.movePending
	m.overlayHost.Close(overlayTreeMove)
	if choice == 0 && request != nil && request.owner == m.ws && request.generation == m.workspaces.switchGen.Load() {
		return m.moveTreeEntry(request.source, request.dir)
	}
	return nil
}

func (m *App) treeMoveConfirmKey(msg tea.KeyPressMsg) tea.Cmd {
	_, cmd := m.confirmModalInput(overlayTreeMove, msg, false, m.activateTreeMove)
	return cmd
}

func (m *App) moveTreeEntry(source, dir string) tea.Cmd {
	target, cut := filepath.Join(dir, filepath.Base(source)), m.tree.clip
	return m.relocateTreePath(source, target, func(err error) tea.Cmd {
		if err != nil {
			m.Feedback.NotifyFailure("Could not move "+filepath.Base(source), err)
			return nil
		}
		if clip := m.tree.clip; clip != nil && clip == cut && clip.cut && clip.path == source {
			m.tree.clip = nil // a cut entry is pasted once
		}
		m.tree.lastMove = &treeMove{owner: m.ws, from: target, to: source}
		m.Tree.Model.Select(target)
		m.Feedback.NotifyInfo("Moved " + filepath.Base(source) + " to " + m.treeRel(dir) + ". Press Ctrl+Z in the file tree to undo.")
		return nil
	})
}

func (m *App) undoTreeMove() tea.Cmd {
	move := m.tree.lastMove
	if move == nil || move.owner != m.ws {
		m.Feedback.NotifyInfo("There is no move to undo.")
		return nil
	}
	m.tree.lastMove = nil
	return m.relocateTreePath(move.from, move.to, func(err error) tea.Cmd {
		if err != nil {
			m.Feedback.NotifyFailure("Could not move "+filepath.Base(move.from)+" back", err)
			return nil
		}
		m.Tree.Model.Select(move.to)
		m.Feedback.NotifyInfo("Moved " + filepath.Base(move.to) + " back to " + m.treeRel(filepath.Dir(move.to)) + ".")
		return nil
	})
}

func (m *App) setTreeClipboard(path string, cut bool) {
	if path == "" {
		return
	}
	m.tree.clip = &treeClipboard{owner: m.ws, path: path, cut: cut}
	verb := "Copied"
	if cut {
		verb = "Cut"
	}
	m.Feedback.NotifyInfo(verb + " " + filepath.Base(path) + ". Select a folder and press Ctrl+V to paste.")
}

func (m *App) treeClipboardReady() bool {
	return m.tree.clip != nil && m.tree.clip.owner == m.ws
}

func (m *App) pasteTreeEntry(dir string) tea.Cmd {
	if !m.treeClipboardReady() {
		m.Feedback.NotifyInfo("Nothing to paste. Cut or copy a file first.")
		return nil
	}
	clip := *m.tree.clip
	if len(clip.paths) > 0 {
		var cmds []tea.Cmd
		given := make(map[string]bool, len(clip.paths))
		for _, p := range clip.paths {
			// Its own folder is right: the copy gets a new name there.
			if dir != filepath.Dir(p) && !shelltree.ValidMoveTarget(p, dir) {
				m.Feedback.NotifyError("Cannot copy a folder into itself.")
				return nil
			}
			cmds = append(cmds, m.copyTreeEntry(p, dir, "Pasted", given))
		}
		return tea.Sequence(cmds...)
	}
	if clip.cut {
		if filepath.Dir(clip.path) == dir {
			return nil
		}
		if !shelltree.ValidMoveTarget(clip.path, dir) {
			m.Feedback.NotifyError("Cannot move " + filepath.Base(clip.path) + " into itself.")
			return nil
		}
		return m.moveTreeEntry(clip.path, dir)
	}
	return m.copyTreeEntry(clip.path, dir, "Pasted", nil)
}

// copyTreeEntry copies off the update goroutine: a folder copy can be large.
// given holds the names that other copies of the same action take.
func (m *App) copyTreeEntry(source, dir, verb string, given map[string]bool) tea.Cmd {
	if source == "" {
		return nil
	}
	target := m.freeTreeName(dir, filepath.Base(source), given)
	if given != nil {
		given[target] = true
	}
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	return func() tea.Msg {
		return treeCopyResultMsg{owner: owner, generation: generation, result: owner.CopyPath(source, target), verb: verb}
	}
}

func (m *App) applyTreeCopyResult(msg treeCopyResultMsg) tea.Cmd {
	if msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() {
		return nil
	}
	name := filepath.Base(msg.result.OldPath)
	if !msg.result.Succeeded() {
		m.Feedback.NotifyFailure("Could not copy "+name, msg.result.Err)
		return nil
	}
	refresh := m.readTreeAround(msg.result, []string{msg.result.NewPath})
	m.Tree.Model.Select(msg.result.NewPath)
	m.Feedback.NotifyInfo(msg.verb + " " + filepath.Base(msg.result.NewPath) + " in " + m.treeRel(filepath.Dir(msg.result.NewPath)) + ".")
	return tea.Batch(refresh, m.showInTree(msg.result.NewPath))
}

// freeTreeName picks the first unused "name copy", "name copy 2" … in dir,
// from the tree's own inventory and given. The workspace refuses a name that is
// taken on disk anyway, so this never overwrites.
func (m *App) freeTreeName(dir, name string, given map[string]bool) string {
	free := func(path string) bool { return !given[path] && m.Tree.Model.NodeByPath(path) == nil }
	candidate := filepath.Join(dir, name)
	if free(candidate) {
		return candidate
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if strings.HasPrefix(name, ".") && stem == "" {
		stem, ext = name, ""
	}
	for index := 1; ; index++ {
		suffix := " copy"
		if index > 1 {
			suffix = fmt.Sprintf(" copy %d", index)
		}
		candidate = filepath.Join(dir, stem+suffix+ext)
		if free(candidate) {
			return candidate
		}
	}
}

func (m *App) treeGroupMenu(paths []string, selection []ui.ContextMenuItem, guard func(func()) func()) *ui.ContextMenuState {
	var files, relative []string
	for _, path := range paths {
		relative = append(relative, m.treeRel(path))
		if !m.Tree.Model.IsDir(path) {
			files = append(files, path)
		}
	}
	action := func(id string) func() { return guard(func() { m.runDetachedAsyncCmd(m.treeGroupAction(id, paths)) }) }
	menu := ui.QuickMenu(fmt.Sprintf("%d selected", len(paths)),
		ui.ContextMenuItem{Label: "Open files", Mark: m.menuMark(ui.OpenFileIcon), Disabled: len(files) == 0, Action: guard(func() { m.runDetachedAsyncCmd(m.openPaneFiles(files, m.Win.ActiveGroup())) })},
		ui.ContextMenuItem{Label: "Copy", Mark: m.menuMark(ui.CopyIcon), Detail: "Ctrl+C", Action: action(shelltree.ActionCopy)},
		ui.ContextMenuItem{Label: "Duplicate", Mark: m.menuMark(ui.DuplicateIcon), Detail: "Ctrl+D", Action: action(shelltree.ActionDuplicate)},
		ui.ContextMenuItem{Label: "Delete…", Mark: m.menuMark(ui.TrashIcon), Danger: true, Detail: "Del", Action: action(shelltree.ActionDelete)},
		ui.ContextMenuItem{Label: "Copy paths", Mark: m.menuMark(ui.CopyIcon), Action: guard(func() { m.copyToClipboard(strings.Join(paths, "\n")) })},
		ui.ContextMenuItem{Label: "Copy relative paths", Mark: m.menuMark(ui.CopyIcon), Action: guard(func() { m.copyToClipboard(strings.Join(relative, "\n")) })})
	menu.Sections = append(menu.Sections, m.selectionSection(selection))
	return menu
}

func (m *App) treeGroupAction(id string, paths []string) tea.Cmd {
	// A checked parent already includes every nested selection. Never perform
	// the same operation twice, or offer to skip a child covered by its parent.
	selected := make(map[string]bool, len(paths))
	for _, p := range paths {
		selected[p] = true
	}
	var roots []string
	for _, path := range paths {
		covered := false
		for dir := filepath.Dir(path); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
			if selected[dir] {
				covered = true
				break
			}
		}
		if !covered {
			roots = append(roots, path)
		}
	}
	if len(roots) == 0 {
		return nil
	}
	switch id {
	case shelltree.ActionCopy:
		m.tree.clip = &treeClipboard{owner: m.ws, path: roots[0], paths: roots}
		m.Feedback.NotifyInfo(fmt.Sprintf("Copied %d items. Select a folder and press Ctrl+V.", len(roots)))
	case shelltree.ActionDuplicate:
		var cmds []tea.Cmd
		given := make(map[string]bool, len(roots))
		for _, path := range roots {
			cmds = append(cmds, m.copyTreeEntry(path, filepath.Dir(path), "Duplicated", given))
		}
		return tea.Sequence(cmds...)
	case shelltree.ActionDelete:
		detail := "Deleting a folder also deletes its contents. Unsaved changes can be lost. Crude stops at the first error."
		if m.ws.LoadAppSettings().LocalHistory.EnabledValue() {
			detail += " Local History keeps a copy."
		}
		reviewBatch(m, "tree-batch-delete", "Delete", "item", detail, roots, func(path string) string { return path }, m.deleteTreePaths)
	}
	return nil
}
