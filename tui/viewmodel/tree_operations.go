package viewmodel

import (
	"cmp"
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

// treeMutationMsg brings one finished file change back to Update.
type treeMutationMsg struct {
	owner      shellport.Workspace
	generation uint64
	result     fileops.ResultMsg
	paths      []string // the entries that it was about
	finish     func(fileops.ResultMsg) tea.Cmd
}

// mutateTree changes files off Update. finish runs on Update, for success and
// failure, while the workspace is still the same.
func (m *App) mutateTree(paths []string, run func(shellport.Workspace) fileops.ResultMsg, finish func(fileops.ResultMsg) tea.Cmd) tea.Cmd {
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	return func() tea.Msg {
		return treeMutationMsg{owner: owner, generation: generation, result: run(owner), paths: paths, finish: finish}
	}
}

func (m *App) applyTreeMutation(msg treeMutationMsg) tea.Cmd {
	if m.asyncIOStopped.Load() || msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() {
		return nil
	}
	return tea.Batch(m.readTreeAround(msg.result, msg.paths), msg.finish(msg.result))
}

// readTreeAround reads the folders of paths again after Crude changed them. It
// does so after a failure too: "already exists" names an entry that the tree
// must show.
func (m *App) readTreeAround(result fileops.ResultMsg, paths []string) tea.Cmd {
	if m.Tree == nil || m.Tree.Model == nil {
		return nil
	}
	if _, connected := m.ws.(shellport.ClientFiles); connected {
		folders := make(map[string]bool, len(paths))
		for _, path := range paths {
			folders[filepath.Dir(path)] = true
		}
		return m.treeReader().want(folders, time.Now())
	}
	// An in-process workspace reads its own disk.
	switch {
	case !result.Succeeded():
	case result.Op == fileops.OpRename:
		m.Tree.Model.ApplyLocalMutation(filetree.FileChangeEvent{Type: filetree.FileRenamed, OldPath: result.OldPath, Path: result.NewPath})
	case result.Op == fileops.OpDelete:
		m.Tree.Model.ApplyLocalMutation(filetree.FileChangeEvent{Type: filetree.FileDeleted, Path: paths[0]})
	default:
		m.Tree.Model.ApplyLocalMutation(filetree.FileChangeEvent{Type: filetree.FileCreated, Path: paths[0]})
	}
	return nil
}

// treeNamePrompt asks for one name. run starts the change; a refusal opens the
// prompt again with the same name and the reason.
func (m *App) treeNamePrompt(kind ui.TextPromptKind, title, detail, initial, value string, check func(string) error,
	paths func(string) []string, run func(shellport.Workspace, string) fileops.ResultMsg, done func(string) tea.Cmd) {
	prompt := ui.NewTextPromptState(kind, title, detail, initial)
	if value != "" {
		prompt.Edit.SetValue(value)
		prompt.SyncFromEdit()
	}
	prompt.SubmitCommand = func(name string) (tea.Cmd, error) {
		if name == "" {
			return nil, usertext.InputError("Enter a name.")
		}
		if check != nil {
			if err := check(name); err != nil {
				return nil, err
			}
		}
		return m.mutateTree(paths(name), func(owner shellport.Workspace) fileops.ResultMsg { return run(owner, name) }, func(result fileops.ResultMsg) tea.Cmd {
			if result.Succeeded() {
				return done(name)
			}
			if m.TextPrompt != nil || m.focusedPopup() != nil {
				m.Feedback.NotifyFailure(title+" "+name, result.Err) // the person went on
				return nil
			}
			m.treeNamePrompt(kind, title, detail, initial, name, check, paths, run, done)
			m.TextPrompt.Error = usertext.Sentence(result.Err.Error())
			m.refreshTextPrompt()
			return nil
		}), nil
	}
	m.mountTextPrompt(prompt)
}

// startNewFileInTree asks for the name of a new empty file in dir, makes it,
// shows it in the tree and opens it.
func (m *App) startNewFileInTree(dir string) {
	target := func(name string) string { return filepath.Join(dir, name) }
	m.treeNamePrompt(ui.TextPromptNewFile, "New file", "In "+m.treeRel(dir), "", "", nil,
		func(name string) []string { return []string{target(name)} },
		func(owner shellport.Workspace, name string) fileops.ResultMsg { return owner.CreateFile(target(name)) },
		func(name string) tea.Cmd {
			m.Feedback.NotifyInfo("Created " + name)
			show := m.showInTree(target(name))
			open, err := m.openEditorTab(target(name))
			if err != nil {
				m.Feedback.NotifyFailure("Could not open "+name, err)
			}
			return tea.Batch(show, open)
		})
}

// startNewFolderInTree asks for the name of a new folder in dir, makes it and
// shows it in the tree.
func (m *App) startNewFolderInTree(dir string) {
	target := func(name string) string { return filepath.Join(dir, name) }
	m.treeNamePrompt(ui.TextPromptNewFolder, "New folder", "In "+m.treeRel(dir), "", "", nil,
		func(name string) []string { return []string{target(name)} },
		func(owner shellport.Workspace, name string) fileops.ResultMsg {
			return owner.CreateFolder(target(name))
		},
		func(name string) tea.Cmd {
			m.Feedback.NotifyInfo("Created folder " + name)
			return m.showInTree(target(name))
		})
}

// startRenameInTree asks for a new name. Open tabs follow the file.
func (m *App) startRenameInTree(path string) {
	if path == "" {
		return
	}
	base := filepath.Base(path)
	target := func(name string) string { return filepath.Join(filepath.Dir(path), name) }
	m.treeNamePrompt(ui.TextPromptRename, "Rename", m.treeRel(path), base, "", func(name string) error {
		if name == base {
			return usertext.InputError("The name is the same.")
		}
		return nil
	}, func(name string) []string { return []string{path, target(name)} },
		func(owner shellport.Workspace, name string) fileops.ResultMsg {
			return owner.RenamePath(path, target(name))
		},
		func(name string) tea.Cmd {
			if err := m.followRelocation(path, target(name)); err != nil {
				m.Feedback.NotifyFailure("Could not follow "+name, err)
				return nil
			}
			m.Feedback.NotifyInfo("Renamed to " + name)
			return m.showInTree(target(name))
		})
}

// relocateTreePath moves path to newPath through the workspace file owner and
// carries open editors with it. Drag and drop, paste and undo use it.
func (m *App) relocateTreePath(path, newPath string, done func(error) tea.Cmd) tea.Cmd {
	return m.mutateTree([]string{path, newPath}, func(owner shellport.Workspace) fileops.ResultMsg { return owner.RenamePath(path, newPath) },
		func(result fileops.ResultMsg) tea.Cmd {
			err := result.Err
			if err == nil {
				err = m.followRelocation(path, newPath)
			}
			if err != nil {
				return done(err)
			}
			return tea.Batch(done(nil), m.showInTree(newPath))
		})
}

// followRelocation gives open tabs the new path of their file.
func (m *App) followRelocation(path, newPath string) error {
	isDir := m.Tree != nil && m.Tree.Model != nil && m.Tree.Model.IsDir(newPath)
	if !isDir {
		for tabPath := range m.EditorState.Tabs {
			isDir = isDir || strings.HasPrefix(tabPath, path+string(filepath.Separator))
		}
	}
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
		if isDir {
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
	m.retargetViewerTabs(path, newPath, true)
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

	question := fmt.Sprintf("Delete %q?", base)
	if isDir {
		question = fmt.Sprintf("Delete folder %q and all its contents?", base)
	}
	var notes []string
	for tabPath, tab := range m.EditorState.Tabs {
		if tab == nil || tab.Editor == nil || !tab.Editor.Modified() {
			continue
		}
		rel, err := filepath.Rel(path, tabPath)
		if tabPath == path || isDir && err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			if tab.Editor.DocumentState().DocumentID != "" {
				notes = append(notes, "Shared unsaved work is protected; deletion will be refused.")
			} else {
				notes = append(notes, "Unsaved editor changes will be discarded.")
			}
			break
		}
	}
	if m.ws.LoadAppSettings().LocalHistory.EnabledValue() {
		notes = append(notes, "Local History keeps a copy, so you can restore it.")
	}
	detail := strings.Join(notes, "\n")
	if place := m.deletePlace(path); place != "" {
		detail = strings.TrimSpace(place + "\n\n" + detail)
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
	m.placeWindow(fw)
	m.overlayHost.Open(ui.OverlayTreeDelete, fw, ui.ModalDialogPolicy(), func() {
		m.tree.deletePending = ""
	})
	m.tree.deletePending = path
}

// deletePlace says where a file is, from the workspace folder on. The question
// has its name already, so a file in that folder itself needs no place.
func (m *App) deletePlace(path string) string {
	rel, err := filepath.Rel(m.ws.RootPath(), path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ui.ShortPath(path)
	}
	if !strings.ContainsRune(rel, filepath.Separator) {
		return ""
	}
	return rel
}

// openTextPrompt opens the focused text-input popup shared by
// new-file / new-folder / rename / go-to-line.
// Centralizes the popup creation so the callers stay small. The
// submit callback returns a non-nil error to surface validation
// issues; the popup stays open in that case so the user can fix
// the value.
func (m *App) openTextPrompt(kind ui.TextPromptKind, title, prompt, initial string, onSubmit func(value string) error) *ui.TextPromptState {
	return m.openActionPrompt(kind, "", title, prompt, initial, onSubmit)
}

// openActionPrompt is openTextPrompt with the words of its button.
func (m *App) openActionPrompt(kind ui.TextPromptKind, submit, title, prompt, initial string, onSubmit func(value string) error) *ui.TextPromptState {
	if onSubmit == nil {
		return nil
	}
	st := ui.NewTextPromptState(kind, title, prompt, initial)
	st.SubmitLabel = cmp.Or(submit, st.SubmitLabel)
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
	m.placeWindow(fw)
	m.overlayHost.Open(ui.OverlayTextPrompt, fw, ui.ModalDialogPolicy(), func() {
		m.TextPrompt = nil
	})
	m.TextPrompt = st
}

// handleTextPromptInput routes a key or bracketed paste to the text prompt.
// Enter submits and Esc cancels at once, also when the prompt selected its first
// value. Everything else
// edits the name through the shared TextField contract, whose field is bound
// to the prompt's TextEdit.
func (m *App) handleTextPromptInput(input tea.Msg) tea.Cmd {
	if m.TextPrompt == nil || m.windowManager == nil {
		return nil
	}
	st := m.TextPrompt
	if msg, ok := input.(tea.KeyPressMsg); ok {
		action, onButton := m.textPromptButtonKey(msg)
		switch {
		case action == ui.ConfirmActionCancel:
			msg.Code = tea.KeyEsc
		case onButton && action == "":
			return nil
		}
		switch msg.Code {
		case tea.KeyEsc:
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

// textPromptButtonKey gives Tab, and the keys of a focused button, to the
// buttons of the prompt. Every other key belongs to the text.
func (m *App) textPromptButtonKey(key tea.KeyPressMsg) (action string, handled bool) {
	fw, field := m.textPromptField()
	if field == nil {
		return "", false
	}
	host := fw.Content.(interface{ Host() *ui.Host }).Host()
	host.Resize(fw.Size())
	host.Layout()
	bar, ok := host.Component(ui.TextPromptActionsID).(*ui.ActionBar)
	if !ok {
		return "", false
	}
	focus := func(id ui.ComponentID) {
		host.Focus(id)
		fw.MarkContentDirty()
	}
	if host.Focused() != bar.ID() {
		if key.Code != tea.KeyTab {
			return "", false
		}
		bar.FocusFirst()
		if key.Mod.Contains(tea.ModShift) {
			bar.FocusLast()
		}
		focus(bar.ID())
		return "", true
	}
	if key.Text != "" && key.Code != tea.KeySpace {
		focus(field.ID())
		return "", false
	}
	result := host.Handle(key)
	fw.MarkContentDirty()
	if result.Action == nil {
		return "", result.Handled
	}
	switch result.Action.ID {
	case ui.ConfirmActionYes, ui.ConfirmActionCancel:
		return result.Action.ID, true
	}
	focus(field.ID()) // the row of buttons ended
	return "", true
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
		frame, _ := m.newTextPromptPopover(state)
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
	refresh := m.readTreeAround(msg, []string{path})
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
