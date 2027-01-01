package viewmodel

import (
	"context"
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
	owner     shellport.Workspace
	path      string
	paths     []string
	cut       bool
	sequence  uint32
	localOnly bool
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
	if a.ID == shelltree.ActionHiddenFolders {
		menu, ok := a.Payload.(*ui.ContextMenuState)
		if ok {
			return m.openMenuFor(ui.Rect{}, menu), true
		}
		return nil, true
	}
	if a.ID == shelltree.ActionRowMenu {
		item, _ := a.Payload.(ui.TreeItem)
		node, _ := item.Payload.(*filetree.TreeNode)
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
	if m.tree.screen != nil && (a.ID == shelltree.ActionCopy || a.ID == shelltree.ActionDuplicate || a.ID == shelltree.ActionDelete) {
		if paths := m.tree.screen.ActionPaths(path); len(paths) > 1 {
			return m.treeGroupAction(a.ID, paths), true
		}
	}
	switch a.ID {
	case shelltree.ActionRename:
		m.startRenameInTree(path)
	case shelltree.ActionDelete:
		m.startDeleteInTree(path)
	case shelltree.ActionCut, shelltree.ActionCopy:
		return m.setTreeClipboard(path, a.ID == shelltree.ActionCut), true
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
	case m.tree.screen.DisplayedFolder(path) || m.Tree.Model.IsDir(path):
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
		files := drop.Files
		if len(files) == 0 || proposed == nil {
			return nil
		}
		if proposed.group == 0 && m.windowDropAt(drop.X, drop.Y) {
			return m.detachToWindow(0, files[0])
		}
		confirmed := m.fileDropAt(drop.Source, drop.X, drop.Y)
		if confirmed == nil || confirmed.group != proposed.group || confirmed.edge != proposed.edge || confirmed.rect != proposed.rect {
			return nil
		}
		return m.openFileDrop(confirmed, files)
	}
	if drop.TargetDir == "" {
		return nil
	}
	return m.proposeTreeMove(drop)
}

func (m *App) treeMoveConfirmKey(msg tea.KeyPressMsg) tea.Cmd {
	_, cmd := m.confirmModalInput(overlayTreeMove, msg, false, m.activateTreeMove)
	return cmd
}

func (m *App) setTreeClipboard(path string, cut bool) tea.Cmd {
	if path == "" {
		return nil
	}
	m.tree.clip = &treeClipboard{owner: m.ws, path: path, cut: cut}
	verb := "Copied"
	if cut {
		verb = "Cut"
	}
	m.Feedback.NotifyInfo(verb + " " + filepath.Base(path) + ". Select a folder and press Ctrl+V to paste.")
	return m.publishTreeFiles()
}

func (m *App) treeClipboardReady() bool {
	return m.tree.clip != nil && m.tree.clip.owner == m.ws
}

func (m *App) pasteLocalTreeEntry(dir string) tea.Cmd {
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
		return m.runTreeMove(&treeMove{owner: m.ws, generation: m.workspaces.switchGen.Load(), entries: []treeRelocation{{from: clip.path, to: filepath.Join(dir, filepath.Base(clip.path)), folder: m.tree.screen.DisplayedFolder(clip.path)}}, cut: m.tree.clip})
	}
	return m.copyTreeEntry(clip.path, dir, "Pasted", nil)
}

// copyTreeEntry copies off the update goroutine: a folder copy can be large.
// given holds the names that other copies of the same action take.
func (m *App) copyTreeEntry(source, dir, verb string, given map[string]bool) tea.Cmd {
	if source == "" {
		return nil
	}
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		names, err := treeNames(ctx, owner, dir)
		result := fileops.ResultMsg{OldPath: source, Err: err}
		if err == nil {
			target := freeTreeName(dir, filepath.Base(source), names, given)
			if given != nil {
				given[target] = true
			}
			if ctx.Err() != nil {
				return nil
			}
			result = owner.CopyPath(source, target)
		}
		return treeCopyResultMsg{owner: owner, generation: generation, result: result, verb: verb}
	})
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

// A grouped copy runs in a sequence. Reserve earlier targets in addition
// to the actual directory entries, not the disclosure state of the tree.
func freeTreeName(dir, name string, names, given map[string]bool) string {
	free := func(path string) bool { return !given[path] && !names[treeNameKey(dir, filepath.Base(path))] }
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
		if !m.tree.screen.DisplayedFolder(path) && !m.Tree.Model.IsDir(path) {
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
		return m.publishTreeFiles()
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
