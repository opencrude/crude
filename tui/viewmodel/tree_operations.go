package viewmodel

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"crude/core/shellport"
	"crude/workspace/fileops"

	tea "charm.land/bubbletea/v2"

	"crude/tui/filetree"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/usertext"
)

// treeNodeUnderMouse resolves the exact displayed entry, including search results.
func (m *App) treeNodeUnderMouse(mouse tea.Mouse) *filetree.TreeNode {
	if m.Tree == nil || m.Tree.Model == nil || m.tree.screen == nil || m.rootHost == nil {
		return nil
	}
	rect, ok := m.rootHost.ScreenRect(m.tree.screen.ID())
	if !ok || !rect.Contains(mouse.X, mouse.Y) {
		return nil
	}
	return m.tree.screen.NodeAtLocalY(mouse.Y - rect.Y)
}

// openFileFromTree opens a file in the editor when triggered from
// the file tree context menu.
func (m *App) openFileFromTree(path string) (tea.Cmd, error) {
	return m.openEditorTab(path)
}

// startNewFileInTree starts a small prompt for naming a new file
// inside the given directory. Opens a focused text-input popup
// above the active editor. On Enter, the file is created (empty)
// and the tree is updated.
func (m *App) startNewFileInTree(dir string) {
	m.openTextPrompt(ui.TextPromptNewFile, "New file",
		"in "+dir, "", func(value string) error {
			if value == "" {
				return fmt.Errorf("name cannot be empty")
			}
			full := filepath.Join(dir, value)
			msg := m.ws.CreateFile(full)
			if !msg.Succeeded() {
				return msg.Err
			}
			m.Tree.Model.ApplyLocalMutation(filetree.FileChangeEvent{
				Type: filetree.FileCreated, Path: full,
			})
			m.Feedback.NotifyInfo("Created " + value)
			// Open the new file in the editor so the user can
			// start typing immediately.
			if _, err := m.openEditorTab(full); err != nil {
				m.Feedback.NotifyFailure("Could not open "+value, err)
			}
			return nil
		})
}

// startNewFolderInTree starts a small prompt for naming a new
// folder inside the given directory. On Enter, the folder is
// created and the tree is updated.
func (m *App) startNewFolderInTree(dir string) {
	m.openTextPrompt(ui.TextPromptNewFolder, "New folder",
		"in "+dir, "", func(value string) error {
			if value == "" {
				return fmt.Errorf("name cannot be empty")
			}
			full := filepath.Join(dir, value)
			msg := m.ws.CreateFolder(full)
			if !msg.Succeeded() {
				return msg.Err
			}
			m.Tree.Model.ApplyLocalMutation(filetree.FileChangeEvent{
				Type: filetree.FileCreated, Path: full,
			})
			// Expand the parent so the new folder is visible.
			m.Tree.Model.ExpandToPath(full)
			m.Feedback.NotifyInfo("Created folder " + value)
			return nil
		})
}

// startRenameInTree starts a rename prompt prefilled with the
// current name of the path. On Enter, the file or folder is
// renamed; if it was open in an editor, the tab key is updated
// to follow the new path.
func (m *App) startRenameInTree(path string) {
	if path == "" {
		return
	}
	base := filepath.Base(path)
	m.openTextPrompt(ui.TextPromptRename, "Rename",
		path, base, func(value string) error {
			if value == "" {
				return fmt.Errorf("name cannot be empty")
			}
			if value == base {
				return fmt.Errorf("name unchanged")
			}
			if err := m.relocateTreePath(path, filepath.Join(filepath.Dir(path), value)); err != nil {
				return err
			}
			m.Feedback.NotifyInfo(fmt.Sprintf("Renamed to %s", value))
			return nil
		})
}

// relocateTreePath renames or moves path to newPath through the workspace
// file owner and carries open editors with it. Rename, drag and drop, paste
// and undo all use it, so they keep editors and the tree identical.
func (m *App) relocateTreePath(path, newPath string) error {
	msg := m.ws.RenamePath(path, newPath)
	if !msg.Succeeded() {
		return msg.Err
	}
	m.Tree.Model.ApplyLocalMutation(filetree.FileChangeEvent{
		Type: filetree.FileRenamed, OldPath: path, Path: newPath,
	})
	type editorRetarget struct {
		oldPath, newPath string
		tab              *EditorTab
	}
	var retargets []editorRetarget
	_, connected := m.ws.(shellport.ClientFiles)
	for tabPath, tab := range m.EditorState.Tabs {
		// Shared path metadata belongs to canonical snapshot synchronization,
		// never local Retarget (which starts a second disk watcher/LSP view).
		if connected || tab != nil && tab.Editor != nil && tab.Editor.DocumentState().DocumentID != "" {
			continue
		}
		target := ""
		if tabPath == path {
			target = newPath
		}
		if msg.IsDir {
			rel, err := filepath.Rel(path, tabPath)
			if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				target = filepath.Join(newPath, rel)
			}
		}
		if target != "" {
			retargets = append(retargets, editorRetarget{tabPath, target, tab})
		}
	}
	for _, item := range retargets {
		if m.ws.Documents() != nil {
			m.ws.Documents().Cancel(item.tab.Editor.BufferID())
		}
		if m.editor.buffers != nil {
			if err := m.editor.buffers.Retarget(item.oldPath, item.newPath); err != nil {
				return err
			}
		}
		if err := item.tab.Editor.Retarget(item.newPath); err != nil {
			return err
		}
		delete(m.EditorState.Tabs, item.oldPath)
		item.tab.Path = item.newPath
		m.EditorState.Tabs[item.newPath] = item.tab
		if m.EditorState.ActiveView == item.oldPath {
			m.EditorState.ActiveView = item.newPath
		}
		m.retitleEditorWindowTab(item.oldPath, item.newPath, item.tab.Editor)
	}
	m.retargetViewerTabs(path, newPath, msg.IsDir)
	if len(retargets) > 0 {
		m.editor.markGitStaleNow()
	}
	return nil
}

// startDeleteInTree starts a destructive-action confirmation. For
// directories the warning is more emphatic; for files it's brief.
// On Yes, the file or directory is removed, the tree updates, and
// any open editor tab for the file is closed.
func (m *App) startDeleteInTree(path string) {
	if path == "" {
		return
	}
	isDir := m.Tree.Model.IsDir(path)
	base := filepath.Base(path)

	var question, detail string
	if isDir {
		question = fmt.Sprintf("Delete folder %q and all its contents?", base)
		detail = path
	} else {
		question = fmt.Sprintf("Delete %q?", base)
		detail = path
	}
	for tabPath, tab := range m.EditorState.Tabs {
		if tab == nil || tab.Editor == nil || !tab.Editor.Modified() {
			continue
		}
		rel, err := filepath.Rel(path, tabPath)
		if tabPath == path || isDir && err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			if tab.Editor.DocumentState().DocumentID != "" {
				detail += "\nShared unsaved work is protected; deletion will be refused."
			} else {
				detail += "\nUnsaved editor changes will be discarded."
			}
			break
		}
	}
	if m.ws.LoadAppSettings().LocalHistory.EnabledValue() {
		detail += "\nLocal History keeps a copy, so you can restore it."
	}
	// Default focus No (safe) so accidental Enter does not delete.
	m.git.discardPending = nil
	m.tree.deleteChoice = 1
	frame := ui.BuildTreeDeleteFrame(m.Theme, question, detail, m.tree.deleteChoice)
	w, h := frame.Measure(80, 40)
	fw := wm.NewFloatingWindow(string(ui.OverlayTreeDelete), "", frame,
		w, h,
		wm.WithDecoration(false),
		wm.WithMovable(true), // drag by frame title row
		wm.WithResizable(false),
		wm.WithClosable(false),
		wm.WithModal(true),
		wm.WithFocusable(true),
		wm.WithClickOutside(wm.ClickOutsideIgnore),
	)
	wm.CenterOnScreen(fw, m.width, m.height)
	m.overlayHost.Open(ui.OverlayTreeDelete, fw, ui.ModalDialogPolicy(), func() {
		m.tree.deletePending = ""
	})
	m.tree.deletePending = path
}

// openTextPrompt opens the focused text-input popup shared by
// new-file / new-folder / rename / go-to-line.
// Centralizes the popup creation so the callers stay small. The
// submit callback returns a non-nil error to surface validation
// issues; the popup stays open in that case so the user can fix
// the value.
func (m *App) openTextPrompt(kind ui.TextPromptKind, title, prompt, initial string, onSubmit func(value string) error) *ui.TextPromptState {
	if onSubmit == nil {
		return nil
	}
	st := ui.NewTextPromptState(kind, title, prompt, initial)
	st.OnSubmit = onSubmit
	st.OnCancel = func() {}
	m.mountTextPrompt(st)
	return st
}

func (m *App) textPromptWidth(st *ui.TextPromptState) int {
	width := ui.TextPromptPopupWidth(st)
	if m.width > 0 {
		width = min(width, max(1, m.width-4))
	}
	return width
}

func (m *App) mountTextPrompt(st *ui.TextPromptState) {
	// First product surface on unified WindowFrame chrome.
	frame := ui.BuildTextPromptFrame(m.Theme, st)
	fw := wm.NewFloatingWindow(string(ui.OverlayTextPrompt), "", frame,
		m.textPromptWidth(st),
		ui.TextPromptPopupHeight(st),
		wm.WithDecoration(false),
		wm.WithMovable(true), // drag by frame title row
		wm.WithResizable(false),
		wm.WithClosable(false),
		wm.WithModal(true),
		wm.WithFocusable(true),
		wm.WithClickOutside(wm.ClickOutsideIgnore),
	)
	wm.CenterOnScreen(fw, m.width, m.height)
	m.overlayHost.Open(ui.OverlayTextPrompt, fw, ui.ModalDialogPolicy(), func() {
		m.TextPrompt = nil
	})
	m.TextPrompt = st
}

// handleTextPromptInput routes a key or bracketed paste to the text prompt.
// Enter submits and Esc cancels (after dropping a selection); everything else
// edits the name through the shared TextField contract, whose field is bound
// to the prompt's TextEdit.
func (m *App) handleTextPromptInput(input tea.Msg) tea.Cmd {
	if m.TextPrompt == nil || m.windowManager == nil {
		return nil
	}
	st := m.TextPrompt
	if msg, ok := input.(tea.KeyPressMsg); ok {
		switch msg.Code {
		case tea.KeyEsc:
			if st.Edit.HasSelection() {
				break
			}
			if st.OnCancel != nil {
				st.OnCancel()
			}
			m.closeTextPrompt()
			return nil
		case tea.KeyEnter:
			st.SyncFromEdit()
			var command tea.Cmd
			var err error
			if st.SubmitCommand != nil {
				command, err = st.SubmitCommand(st.ValueText())
			} else if st.OnSubmit != nil {
				err = st.OnSubmit(st.ValueText())
			}
			if err != nil {
				st.Error = err.Error()
				if st.SubmitCommand != nil {
					st.Error = usertext.Sentence(st.Error)
				}
				m.refreshTextPrompt()
				return nil
			}
			m.closeTextPrompt()
			return command
		}
	}
	// The first edit answers the complaint: drop it before the field moves so
	// the dialog never shows a stale reason beside a corrected value.
	if st.Error != "" {
		st.Error = ""
		m.refreshTextPrompt()
	}
	fw, field := m.textPromptField()
	if field == nil {
		return nil
	}
	deliver := func(content string) tea.Cmd {
		if m.TextPrompt != st {
			return nil
		}
		return m.handleTextPromptInput(tea.PasteMsg{Content: content})
	}
	_, cmd := m.routeOverlayText(fw, field, input, deliver)
	st.SyncFromEdit()
	return cmd
}

// textPromptField returns the mounted prompt window and its bound field.
func (m *App) textPromptField() (*wm.FloatingWindow, *ui.TextField) {
	fw := m.windowManager.Window(string(ui.OverlayTextPrompt))
	if fw == nil {
		return nil, nil
	}
	cw, ok := fw.Content.(interface{ Root() ui.Component })
	if !ok || cw == nil {
		return nil, nil
	}
	return fw, ui.TextPromptField(cw)
}

func (m *App) closeTextPrompt() {
	m.overlayHost.Close(ui.OverlayTextPrompt)
}

// refreshTextPrompt swaps the mounted prompt's content for a fresh frame built
// from its state, keeping the window, its position and the shared TextEdit (so
// the value, caret and selection survive). It is used only when the state
// shown by chrome changes: a rejected value, or the return to guidance.
func (m *App) refreshTextPrompt() {
	if m.TextPrompt == nil || m.windowManager == nil {
		return
	}
	fw := m.windowManager.Window(string(ui.OverlayTextPrompt))
	if fw == nil {
		return
	}
	if anchor := m.editor.textPromptAnchor; anchor != nil {
		state := m.TextPrompt
		body := ui.TextPromptBody(m.Theme, state)
		frame, _ := m.newEditorPopover(ui.OverlayTextPrompt, state.Title, body, ui.TextPromptFieldID,
			ui.Rect{W: ui.TextPromptPopupWidth(state), H: ui.TextPromptPopupHeight(state)})
		fw.SetContent(frame)
		anchor.width = ui.TextPromptPopupWidth(state)
		m.positionSourcePopover(ui.OverlayTextPrompt, anchor)
		return
	}
	frame := ui.BuildTextPromptFrame(m.Theme, m.TextPrompt)
	fw.SetContent(frame)
	fw.SetSize(m.textPromptWidth(m.TextPrompt), ui.TextPromptPopupHeight(m.TextPrompt))
	fw.MarkContentDirty()
	w, h := fw.Size()
	// A longer message can widen the dialog past the screen edge it was
	// centred against; keep the whole frame visible.
	x, y := fw.Position()
	fw.SetPosition(min(x, max(0, m.width-w)), min(y, max(0, m.height-h)))
	if host := frame.Host(); host != nil {
		host.Resize(w, h)
		host.Layout()
	}
}

// handleTreeDeleteConfirmKey is the keyboard handler for the
// destructive confirm popup (delete file/folder). Arrows/Tab move focus
// in place via the shared confirm helpers (no tree rebuild); Enter
// activates the focused button; y/n are direct shortcuts; Esc cancels.
// Default focus is No.
func (m *App) handleTreeDeleteConfirmKey(msg tea.KeyPressMsg) tea.Cmd {
	if m.windowManager == nil {
		return nil
	}
	fw := m.windowManager.Window("tree-delete-confirm")
	if fw == nil {
		return nil
	}
	cw, ok := fw.Content.(*ui.ComponentWidget)
	if !ok {
		return nil
	}
	switch msg.Code {
	case tea.KeyEsc:
		m.cancelTreeDelete()
		return nil
	case tea.KeyEnter:
		if m.tree.deleteChoice == 0 {
			return m.confirmTreeDelete()
		} else {
			m.cancelTreeDelete()
		}
		return nil
	case tea.KeyLeft, tea.KeyUp:
		if n := ui.MoveConfirmFocus(cw, -1, 2); n >= 0 {
			m.tree.deleteChoice = n
		}
		return nil
	case tea.KeyRight, tea.KeyDown, tea.KeyTab:
		delta := 1
		if msg.Code == tea.KeyTab && msg.Mod.Contains(tea.ModShift) {
			delta = -1
		}
		if n := ui.MoveConfirmFocus(cw, delta, 2); n >= 0 {
			m.tree.deleteChoice = n
		}
		return nil
	}
	switch msg.String() {
	case "y", "Y":
		m.tree.deleteChoice = 0
		return m.confirmTreeDelete()
	case "n", "N":
		m.cancelTreeDelete()
		return nil
	}
	return nil
}

type treeDeleteResultMsg struct {
	owner      shellport.Workspace
	generation uint64
	path       string
	result     fileops.ResultMsg
	operation  *treeDeleteOperation
}

type treeDeleteOperation struct {
	owner      shellport.Workspace
	generation uint64
	path       string
	phase      string
	progress   chan string
	remaining  []string
}

// Progress is presentation-only and coalesced. Only Update installs its latest
// phase; the worker never mutates shell state or waits for a UI acknowledgement.
func (op *treeDeleteOperation) report(phase string) {
	select {
	case op.progress <- phase:
	default:
		select {
		case <-op.progress:
		default:
		}
		select {
		case op.progress <- phase:
		default:
		}
	}
}

func (m *App) drainTreeDeleteProgress() {
	active := m.tree.deletes[:0]
	for _, op := range m.tree.deletes {
		if op.owner != m.ws || op.generation != m.workspaces.switchGen.Load() {
			continue
		}
		select {
		case op.phase = <-op.progress:
		default:
		}
		active = append(active, op)
	}
	m.tree.deletes = active
}

func (m *App) treeDeleteProgress() string {
	for _, op := range m.tree.deletes {
		if op.owner == m.ws && op.generation == m.workspaces.switchGen.Load() {
			label := op.phase + " " + filepath.Base(op.path)
			if len(m.tree.deletes) > 1 {
				label += fmt.Sprintf(" · %d deletions", len(m.tree.deletes))
			}
			return label
		}
	}
	return ""
}

func (m *App) confirmTreeDelete() tea.Cmd {
	if m.git.discardPending != nil {
		if m.git.discardPreview == nil {
			m.Feedback.NotifyError("Wait for the preview before you discard changes.")
			return nil
		}
		preview := *m.git.discardPreview
		m.overlayHost.Close(ui.OverlayTreeDelete)
		m.startSourceControlMutation(m.discardGitChange(preview))
		return nil
	}
	path := m.tree.deletePending
	m.overlayHost.Close(ui.OverlayTreeDelete)
	if path == "" {
		return nil
	}
	return m.deleteTreePaths([]string{path})
}
func (m *App) deleteTreePaths(paths []string) tea.Cmd {
	path := paths[0]
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	op := &treeDeleteOperation{remaining: paths[1:], owner: owner, generation: generation, path: path, phase: "Preparing to delete", progress: make(chan string, 1)}
	m.tree.deletes = append(m.tree.deletes, op)
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		// A large safety copy can legitimately take minutes. The shell's I/O
		// owner cancels and joins this request at a lifecycle boundary.
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		return treeDeleteResultMsg{owner: owner, generation: generation, path: path, result: owner.DeletePath(ctx, path, op.report), operation: op}
	})
}

func (m *App) applyTreeDeleteResult(done treeDeleteResultMsg) tea.Cmd {
	for i, op := range m.tree.deletes {
		if op == done.operation {
			m.tree.deletes = append(m.tree.deletes[:i], m.tree.deletes[i+1:]...)
			break
		}
	}
	if m.asyncIOStopped.Load() || done.owner != m.ws || done.generation != m.workspaces.switchGen.Load() {
		return nil
	}
	path, msg := done.path, done.result
	if !msg.Succeeded() {
		m.Feedback.NotifyFailure("Could not delete "+filepath.Base(path), msg.Err)
		return nil
	}
	var refresh tea.Cmd
	if m.Tree != nil && m.Tree.Model != nil {
		if _, connected := m.ws.(shellport.ClientFiles); connected {
			// A remote tree cannot reload client disk. Refresh the affected
			// directory explicitly, including dot-folders, without a watcher.
			refresh = m.Tree.Model.RequestRemoteDirectory(filepath.Dir(path))
		} else {
			m.Tree.Model.ApplyLocalMutation(filetree.FileChangeEvent{Type: filetree.FileDeleted, Path: path})
		}
	}
	// Folder deletion also retires the editors of its descendants.
	for tabPath := range m.EditorState.Tabs {
		rel, err := filepath.Rel(path, tabPath)
		if tabPath == path || msg.IsDir && err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			m.closeEditorTabForce(tabPath)
		}
	}
	m.closeViewerTabsUnder(path)
	m.Feedback.NotifyInfo("Deleted " + filepath.Base(path))
	if op := done.operation; op != nil && len(op.remaining) > 0 {
		return tea.Batch(refresh, m.deleteTreePaths(op.remaining))
	}
	return refresh
}

func (m *App) cancelTreeDelete() {
	m.overlayHost.Close(ui.OverlayTreeDelete)
}
