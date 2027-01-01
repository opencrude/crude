package viewmodel

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"time"

	"crude/workspace/docsave"
	"crude/workspace/fileio"
	"crude/workspace/livedoc"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/text/textencoding"
	"crude/tui/editor"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/types/usertext"
	"crude/workspace"
)

type editorSaveState struct {
	inFlight   bool
	pending    bool
	closeAfter bool
	reason     docsave.Reason
	cancel     context.CancelFunc
	discard    bool
	err        error
	// removed marks a conflict whose file was deleted on disk.
	removed bool
}

type editorSaveResultMsg struct {
	result              docsave.Result
	text                []byte
	workspaceGeneration uint64
	state               *editorSaveState
}

type editorFormatResultMsg struct {
	ed         *editor.Editor
	revision   uint64
	state      *editorSaveState
	generation uint64
	data       []byte
	err        error
}

type editorFormatOnlyResultMsg struct {
	ed         *editor.Editor
	bufferID   string
	revision   uint64
	generation uint64
	data       []byte
	err        error
}

// requestActiveEditorFormat formats the current buffer as one undo group. A
// connected editor sends the exact revision to the core formatter; a local
// editor formats its immutable snapshot without writing the file.
func (m *App) requestActiveEditorFormat() tea.Cmd {
	if m.EditorState == nil || m.EditorState.Editor == nil || !m.EditorState.Editor.IsOpen() {
		if m.Feedback != nil {
			m.Feedback.NotifyInfo("Open a file to format it.")
		}
		return nil
	}
	ed := m.EditorState.Editor
	if ed.ReadOnly() {
		if m.Feedback != nil {
			m.Feedback.NotifyInfo("This file is read-only.")
		}
		return nil
	}
	if state := m.editor.live[ed.Primary()]; state != nil {
		if state.busy || state.save || state.formatOnly || state.reload || state.closeView {
			if m.Feedback != nil {
				m.Feedback.NotifyInfo("Wait for the current file operation to finish.")
			}
			return nil
		}
		state.formatOnly = true
		state.notifyFormat = true
		if m.Feedback != nil {
			m.Feedback.NotifyInfo("Formatting…")
		}
		return nil
	}
	snapshot := ed.BufferSnapshot()
	if snapshot.ID == "" || snapshot.Path == "" {
		if m.Feedback != nil {
			m.Feedback.NotifyInfo("Save the file before you format it.")
		}
		return nil
	}
	generation := m.workspaces.switchGen.Load()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		data, err := livedoc.FormatDocument(ctx, snapshot.Path, snapshot.Data)
		return editorFormatOnlyResultMsg{ed: ed, bufferID: snapshot.ID, revision: snapshot.Revision, generation: generation, data: data, err: err}
	}
}

// formatJob identifies one request even if a failed workspace switch
// restores the same workspace generation.
type formatJob struct {
	generation uint64
	git        bool
}

func (m *App) finishFormat(job *formatJob) bool {
	if job == nil || job != m.editor.projectFormatting || job.generation != m.workspaces.switchGen.Load() {
		return false
	}
	m.editor.projectFormatting = nil
	return true
}

type projectFormatResultMsg struct {
	job    *formatJob
	result workspace.FormatProjectResult
	err    error
}

// requestProjectFormat formats saved project files in the core. Open documents
// are skipped because the editor owns their live text.
func (m *App) requestProjectFormat() tea.Cmd {
	formatter, ok := m.ws.(shellport.ProjectFormatter)
	if !ok {
		if m.Feedback != nil {
			m.Feedback.NotifyInfo("Project formatting is not available in this shell.")
		}
		return nil
	}
	if m.editor.projectFormatting != nil {
		if m.Feedback != nil {
			m.Feedback.NotifyInfo("Project formatting is already running.")
		}
		return nil
	}
	job := &formatJob{generation: m.workspaces.switchGen.Load()}
	m.editor.projectFormatting = job
	if m.Feedback != nil {
		m.Feedback.NotifyInfo("Formatting project…")
	}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		result, err := formatter.FormatProject(ctx)
		return projectFormatResultMsg{job: job, result: result, err: err}
	})
}

func (m *App) handleProjectFormatResult(msg projectFormatResultMsg) {
	if !m.finishFormat(msg.job) || m.Feedback == nil {
		return
	}
	if msg.err != nil {
		m.Feedback.NotifyFailure("Could not format the project", msg.err)
		return
	}
	unreadable := ""
	if n := msg.result.SkippedUnreadable; n > 0 {
		noun := "files"
		if n == 1 {
			noun = "file"
		}
		unreadable = fmt.Sprintf(" Skipped %d unreadable %s. Check the file encoding.", n, noun)
	}
	if msg.result.Changed == 0 {
		m.Feedback.NotifyInfo("No files were formatted." + unreadable)
		return
	}
	message := fmt.Sprintf("Formatted %d files.", msg.result.Changed)
	if msg.result.SkippedOpen != 0 {
		message += fmt.Sprintf(" Skipped %d open files; use Format Document for those.", msg.result.SkippedOpen)
	}
	message += " You can restore the files from Local History."
	message += unreadable
	m.Feedback.NotifyInfo(message)
}

func (m *App) handleEditorFormatOnlyResult(msg editorFormatOnlyResultMsg) {
	ed := msg.ed
	// Revisions restart per buffer; the buffer identity rejects another file.
	if ed == nil || msg.generation != m.workspaces.switchGen.Load() || !ed.IsOpen() || ed.BufferID() != msg.bufferID || ed.Revision() != msg.revision {
		return
	}
	if msg.err != nil {
		if m.Feedback != nil {
			m.Feedback.NotifyFailure("Could not format the file", msg.err)
		}
		return
	}
	if string(msg.data) == ed.Value() {
		if m.Feedback != nil {
			m.Feedback.NotifyInfo("No formatting changes were needed, or no formatter is configured for this file.")
		}
		return
	}
	ed.ApplyFormatted(string(msg.data))
	if m.Feedback != nil {
		m.Feedback.NotifyInfo("Formatted")
	}
}

func (m *App) handleEditorFormatResult(msg editorFormatResultMsg) tea.Cmd {
	ed := msg.ed
	if msg.generation != m.workspaces.switchGen.Load() || !ed.IsOpen() || m.editor.saves[ed.BufferID()] != msg.state {
		return nil
	}
	state := msg.state
	state.inFlight = false
	if state.discard {
		delete(m.editor.saves, ed.BufferID())
		m.closeEditorTabForce(ed.FilePath())
		return nil
	}
	if msg.err == nil && ed.Revision() == msg.revision {
		ed.ApplyFormatted(string(msg.data))
	} else if m.Feedback != nil {
		m.Feedback.NotifyError("Crude could not format the file. Saving it as it is.")
	}
	return m.requestEditorSaveWithFormat(ed, docsave.Manual, state.closeAfter, false)
}

type editorDiskResultMsg struct {
	ed             *editor.Editor
	revision       uint64
	generation     uint64
	diskGeneration uint64
	data           []byte
	encoding       textencoding.Encoding
	hash           [32]byte
	err            error
	missing        bool
}

func (m *App) refreshEditorDiskCmd(ed *editor.Editor) tea.Cmd {
	path, revision, generation, diskGeneration := ed.FilePath(), ed.Revision(), m.workspaces.switchGen.Load(), ed.DiskGeneration()
	return func() tea.Msg {
		data, err := fileio.ReadFileSharedDelete(path)
		missing := errors.Is(err, os.ErrNotExist)
		if missing {
			err = nil
		}
		hash := sha256.Sum256(data)
		var encoding textencoding.Encoding
		if err == nil {
			data, encoding, err = textencoding.DecodeText(data)
		}
		return editorDiskResultMsg{ed: ed, revision: revision, generation: generation, diskGeneration: diskGeneration, data: data, encoding: encoding, hash: hash, err: err, missing: missing}
	}
}

func (m *App) applyEditorDisk(msg editorDiskResultMsg) {
	ed := msg.ed
	if msg.generation != m.workspaces.switchGen.Load() || !ed.IsOpen() {
		return
	}
	if state := m.editor.saves[ed.BufferID()]; state != nil && state.inFlight {
		ed.SignalDiskChanged()
		return
	}
	if ed.Revision() != msg.revision || ed.DiskGeneration() != msg.diskGeneration {
		ed.SignalDiskChanged()
		return
	}
	if msg.missing {
		m.markEditorDiskConflict(ed, true)
		return
	}
	if msg.err != nil {
		m.markEditorDiskConflict(ed, false)
		return
	}
	if !ed.MatchesDisk(msg.hash) && ed.Modified() {
		m.markEditorDiskConflict(ed, false)
		return
	}
	if conflict, _ := m.editor.diskState(ed); conflict {
		delete(m.editor.saves, ed.BufferID())
		m.observeDiskState(ed, false, true)
	}
	if !ed.MatchesDisk(msg.hash) {
		ed.ApplyDisk(msg.data, msg.encoding, msg.hash)
	}
}

// markEditorDiskConflict records a conflict of an editor without a core
// document; the disk-awareness policy presents it like a core conflict.
func (m *App) markEditorDiskConflict(ed *editor.Editor, removed bool) {
	if m.editor.saves == nil {
		m.editor.saves = make(map[string]*editorSaveState)
	}
	state := m.editor.saves[ed.BufferID()]
	if state != nil && errors.Is(state.err, docsave.ErrConflict) && state.removed == removed {
		return
	}
	m.editor.saves[ed.BufferID()] = &editorSaveState{err: docsave.ErrConflict, removed: removed}
	m.observeDiskState(ed, false, false)
}

func (m *App) onEditorContentChanged(ed *editor.Editor, filePath string) {
	m.projectTreeDiagnostic(filePath, m.lsp.facts[filePath])
	if m.find.target == ui.FindTarget(bufferTarget{ed}) {
		m.refreshFindReplacePopup()
	}
	if state := m.editor.live[ed.Primary()]; state != nil {
		if ed.FilePath() != "" {
			state.due = time.Now().Add(time.Duration(m.editor.settings.AutoSaveDelay) * time.Millisecond)
		} else {
			state.due = time.Time{}
		}
		m.editor.markGitDirty(time.Now())
		return
	}
	if m.editor.changes != nil && m.editor.changes.source == ed {
		m.overlayHost.Close(editorChangesOverlay)
	}
	m.editor.markGitDirty(time.Now())
	if m.ws == nil || m.ws.Documents() == nil || ed == nil {
		return
	}
	if state := m.editor.saves[ed.BufferID()]; state != nil && (state.err != nil || state.discard || state.closeAfter) {
		return
	}
	if !ed.Modified() {
		m.ws.Documents().Cancel(ed.BufferID())
		return
	}
	if filePath != "" && m.editor.settings.AutoSave == setting.AutoSaveAfterDelay && ed.Modified() && m.editor.dirtyPromptPath != filePath {
		delay := time.Duration(m.editor.settings.AutoSaveDelay) * time.Millisecond
		m.ws.Documents().Schedule(ed.BufferID(), filePath, ed.Revision(), delay)
	}
}

func (m *App) requestActiveEditorSave(reason docsave.Reason) tea.Cmd {
	if m.EditorState == nil || m.EditorState.Editor == nil || !m.EditorState.Editor.IsOpen() {
		if m.Feedback != nil && reason == docsave.Manual {
			m.Feedback.NotifyInfo("No file open to save")
		}
		return nil
	}
	return m.requestEditorSave(m.EditorState.Editor, reason, false)
}

func (m *App) requestEditorSave(ed *editor.Editor, reason docsave.Reason, closeAfter bool) tea.Cmd {
	return m.requestEditorSaveWithFormat(ed, reason, closeAfter, true)
}

func (m *App) requestEditorSaveWithFormat(ed *editor.Editor, reason docsave.Reason, closeAfter, format bool) tea.Cmd {
	if ed == nil {
		return nil
	}
	if ed.FilePath() == "" {
		if reason == docsave.Manual {
			m.openUntitledSave(ed, closeAfter)
		}
		return nil
	}
	if _, removed := m.editor.diskState(ed); removed {
		if reason != docsave.Manual || ed.ReadOnly() {
			return nil
		}
		// Save exactly what is open. Do not format or adopt a file that
		// reappears between this gesture and the checked create.
		reason = docsave.Recreate
	}
	if state := m.editor.live[ed.Primary()]; state != nil {
		if reason != docsave.Manual && (state.reload || m.editor.reload != nil && m.editor.reload.editor.Primary() == ed.Primary()) {
			return nil
		}
		if ed.DiskConflict() && reason != docsave.Recreate {
			// The file changed on disk: ask which version to keep instead of
			// sending a save the core refuses.
			if reason == docsave.Manual {
				m.openDiskConflict(ed, closeAfter)
			}
			return nil
		}
		state.save, state.reason, state.closeAfter = true, reason, closeAfter
		state.format = format && reason == docsave.Manual && m.editor.settings.FormatOnSave
		if state.uncertain == nil {
			state.err = nil
		}
		return nil
	}
	if m.ws == nil || ed == nil || ed.ReadOnly() {
		return nil
	}
	m.ws.EnsureDocuments(m.eventBus)
	if m.editor.saves == nil {
		m.editor.saves = make(map[string]*editorSaveState)
	}
	snapshot := ed.BufferSnapshot()
	if snapshot.ID == "" || snapshot.Path == "" {
		if m.Feedback != nil && reason == docsave.Manual {
			m.Feedback.NotifyError("This file has no name yet. Use Save File to choose one.")
		}
		return nil
	}
	m.ws.Documents().Cancel(snapshot.ID)
	state := m.editor.saves[snapshot.ID]
	if state == nil {
		state = &editorSaveState{}
		m.editor.saves[snapshot.ID] = state
	}
	if state.inFlight {
		state.pending = true
		state.closeAfter = state.closeAfter || closeAfter
		state.reason = reason
		return nil
	}
	if state.err != nil && !reason.Explicit() {
		return nil
	}
	shouldFormat := format && reason == docsave.Manual && m.editor.settings.FormatOnSave
	if !ed.Modified() && !shouldFormat && reason != docsave.Recreate {
		if closeAfter {
			m.overlayHost.Close(ui.OverlayDirtyClose)
			m.closeEditorTabForce(snapshot.Path)
			m.continuePendingTabClose()
		}
		return nil
	}
	state.inFlight = true
	state.closeAfter = closeAfter
	state.reason = reason
	state.err = nil
	ctx, cancel := context.WithCancel(context.Background())
	state.cancel = cancel
	if shouldFormat {
		generation := m.workspaces.switchGen.Load()
		return func() tea.Msg {
			defer cancel()
			formatCtx, stop := context.WithTimeout(ctx, 10*time.Second)
			defer stop()
			data, err := livedoc.FormatDocument(formatCtx, snapshot.Path, snapshot.Data)
			return editorFormatResultMsg{ed: ed, revision: snapshot.Revision, state: state, generation: generation, data: data, err: err}
		}
	}
	request := docsave.Request{
		BufferID: snapshot.ID, Path: snapshot.Path, Data: snapshot.Data, Revision: snapshot.Revision,
		ExpectedHash: snapshot.ExpectedHash, ExpectedExist: snapshot.ExpectedExists, Reason: reason,
	}
	if reason == docsave.Recreate {
		request.ExpectedExist, request.ExpectedHash = false, [32]byte{}
	}
	service := m.ws.Documents()
	generation := m.workspaces.switchGen.Load()
	return func() tea.Msg {
		defer cancel()
		encoded, err := textencoding.EncodeText(snapshot.Data, snapshot.Encoding)
		request.Data = encoded
		result := docsave.Result{Request: request, Err: err}
		if err == nil {
			result = service.Save(ctx, request)
		}
		return editorSaveResultMsg{result: result, text: snapshot.Data, workspaceGeneration: generation, state: state}
	}
}

func (m *App) handleEditorSaveResult(msg editorSaveResultMsg) tea.Cmd {
	result := msg.result
	id := result.Request.BufferID
	if msg.workspaceGeneration != m.workspaces.switchGen.Load() {
		return nil
	}
	state := m.editor.saves[id]
	if state == nil || state != msg.state {
		return nil
	}
	state.inFlight = false
	// Resolve the target by buffer lifetime, not by the path captured when the
	// save was requested: a rename during the write must not drop this
	// acknowledgement, which would leave the buffer dirty with a stale disk
	// baseline and turn the next save into a false conflict.
	tab, tabPath := m.editorTabByBufferID(id, result.Request.Path)
	if tab == nil {
		delete(m.editor.saves, id)
		return nil
	}
	if state.discard {
		if result.Committed && m.Feedback != nil {
			m.Feedback.NotifyInfo("Crude saved the file before you discarded the changes.")
		}
		delete(m.editor.saves, id)
		m.closeEditorTabForce(tabPath)
		m.continuePendingTabClose()
		return nil
	}
	if result.Committed || result.Unchanged {
		tab.Editor.AcceptSave(result.Request.Revision, result.DiskHash, msg.text)
	}
	if result.Err != nil {
		state.err = result.Err
		if result.Request.Reason == docsave.Recreate && !result.Committed {
			state.err, state.closeAfter, state.pending = docsave.ErrConflict, false, false
			m.overlayHost.Close(ui.OverlayDirtyClose)
			m.panes.abortTabClose()
			m.Feedback.NotifyFailure("Could not recreate the file", result.Err)
			return m.refreshEditorDiskCmd(tab.Editor)
		}
		if errors.Is(result.Err, context.Canceled) {
			delete(m.editor.saves, id)
			return nil
		}
		if errors.Is(result.Err, docsave.ErrConflict) {
			if result.Request.Reason == docsave.Manual {
				m.openDiskConflict(tab.Editor, state.closeAfter)
			} else {
				// Autosave met an outside edit: the disk-awareness policy
				// presents the conflict, like any other.
				m.observeDiskState(tab.Editor, false, false)
			}
			return nil
		}
		if m.Feedback != nil {
			if result.Committed {
				m.Feedback.NotifyErrorDetail(usertext.Join("Saved. Crude could not confirm that the file is on the disk", usertext.Reason(result.Err)), usertext.Detail(result.Err))
			} else {
				m.Feedback.NotifyFailure("Could not save the file", result.Err)
			}
		}
		return nil
	}
	if state.closeAfter && !tab.Editor.Modified() {
		m.overlayHost.Close(ui.OverlayDirtyClose)
		m.closeEditorTabForce(tabPath)
		delete(m.editor.saves, id)
		m.continuePendingTabClose()
		return nil
	}
	if result.Request.Reason == docsave.Manual && m.Feedback != nil {
		m.Feedback.NotifyInfo("Saved")
	}
	if state.pending {
		reason := state.reason
		state.pending = false
		return m.requestEditorSave(tab.Editor, reason, state.closeAfter)
	}
	delete(m.editor.saves, id)
	return nil
}

func (m *App) handleAutosaveDue(msg docsave.Due) tea.Cmd {
	if m.editor.settings.AutoSave != setting.AutoSaveAfterDelay || m.ws.Documents() == nil || !m.ws.Documents().AcceptDue(msg) {
		return nil
	}
	// The deadline carries the buffer lifetime; a rename between scheduling and
	// firing must not strand the dirty buffer with no further deadline.
	tab, _ := m.editorTabByBufferID(msg.BufferID, msg.Path)
	if tab == nil || tab.Editor.Revision() != msg.Revision || !tab.Editor.Modified() {
		return nil
	}
	return m.requestEditorSave(tab.Editor, docsave.AfterDelay, false)
}

func (m *App) applyEditorSettings(settings setting.Editor) {
	settings = setting.NormalizeEditor(settings)
	m.editor.settings = settings
	m.refreshPictures()
	if m.panes.layout != nil {
		for _, view := range m.panes.layout.views {
			if view.pdf != nil && m.configurePDFGraphics(view.pdf) {
				m.markScenePaint(view.pdf.ID())
			}
		}
	}
	if m.EditorState == nil {
		return
	}
	for _, tab := range m.EditorState.Tabs {
		if tab == nil || tab.Editor == nil {
			continue
		}
		ed := tab.Editor
		choice := ed.LanguageChoice()
		ed.SetPresentation(settings)
		if choice != ed.LanguageChoice() {
			m.followDocumentPreview(ed)
		}
		if m.ws.Documents() == nil {
			continue
		}
		m.ws.Documents().Cancel(ed.BufferID())
		if state := m.editor.saves[ed.BufferID()]; state != nil && state.inFlight && state.reason != docsave.Manual {
			state.pending = false
			state.cancel()
		}
		if ed.FilePath() != "" && settings.AutoSave == setting.AutoSaveAfterDelay && ed.Modified() {
			m.ws.Documents().Schedule(ed.BufferID(), ed.FilePath(), ed.Revision(), time.Duration(settings.AutoSaveDelay)*time.Millisecond)
		}
	}
}

func (m *App) logicalEditorFocus() *editor.Editor {
	if m.EditorState == nil || m.EditorState.Editor == nil || !m.EditorState.Editor.IsOpen() || m.EditorState.ActiveView == "" {
		return nil
	}
	if m.windowManager != nil {
		if fw := m.focusedPopup(); fw != nil {
			if isContextMenuWindow(fw.ID) {
				return m.EditorState.Editor
			}
			switch fw.ID {
			case string(ui.OverlayFindReplace), "completion-popup", "diag-hover", "editor-changes", "dirty-close-prompt":
				return m.EditorState.Editor
			default:
				return nil
			}
		}
	}
	if m.focusTarget() == FocusEditor {
		return m.EditorState.Editor
	}
	return nil
}
