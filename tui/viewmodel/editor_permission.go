package viewmodel

import (
	"fmt"
	"path/filepath"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/editor"
	"crude/tui/ui"
	"crude/workspace/docsave"
)

const savePermissionOverlay ui.OverlayID = "save-permission"

// accessWindow names how long approved access stays on, as a sudo timestamp.
var accessWindow = fmt.Sprintf("%d minutes", int(docsave.SessionIdle/time.Minute))

// protectedSaveNotice confirms the first save with approved access.
var protectedSaveNotice = "Saved with administrator access. It stays on in this window until it is not used for " + accessWindow + "."

type savePermissionRetry struct {
	port                                shellport.ProtectedSaver
	state                               *liveEditorState
	editor                              *editor.Editor
	first                               *untitledSaveOwner
	reason                              docsave.Reason
	generation, revision, localRevision uint64
	path, refusal                       string
}

func (m *App) currentSaveRetry(r *savePermissionRetry) bool {
	ed := r.editor
	if r.generation != m.workspaces.switchGen.Load() || !ed.IsOpen() || m.editor.live[ed.Primary()] != r.state || ed.Revision() != r.localRevision {
		return false
	}
	conflict, removed := m.editor.diskState(ed)
	if conflict != removed || removed != (r.reason == docsave.Recreate) {
		return false
	}
	ds := ed.DocumentState()
	if ds.Revision != r.revision || ds.PendingEdits != 0 || ds.Conflict != nil || !r.port.LocalHost() {
		return false
	}
	if r.first != nil {
		return r.first == m.editor.untitledSave && ed.FilePath() == "" && r.path == filepath.Join(r.first.directory, r.first.name)
	}
	return ed.FilePath() == r.path
}

func (m *App) rejectStaleSave(r *savePermissionRetry) {
	const reason = "The file changed. Review it and save again."
	r.state.closeAfter = false
	if r.first != nil {
		m.failUntitledSave(r.editor, reason)
	} else {
		m.Feedback.NotifyError(reason)
	}
}

func (m *App) offerSavePermission(msg liveEditorResult, reason string) {
	state, ed := msg.state, msg.ed
	closeAfter := state.closeAfter
	state.save, state.closeAfter, state.closeView = false, false, false
	state.due = time.Time{}
	m.panes.abortTabClose()
	if m.editor.dirtyPromptPath != "" {
		m.overlayHost.Close(ui.OverlayDirtyClose)
	}
	port, ok := msg.owner.(shellport.ProtectedSaver)
	r := &savePermissionRetry{port: port, editor: ed, state: state, reason: msg.reason, generation: msg.generation, revision: msg.saveRevision, localRevision: msg.localRevision, path: ed.FilePath(), refusal: msg.requestID}
	if msg.kind == "save-untitled" {
		r.first = m.editor.untitledSave
		if r.first == nil || r.first.editor != ed {
			return
		}
		r.path = filepath.Join(r.first.directory, r.first.name)
		m.failUntitledSave(ed, reason)
	}
	if !ok || !port.LocalHost() || m.overlayHost.Window(savePermissionOverlay) != nil {
		if r.first == nil {
			m.Feedback.NotifyError("Could not save " + ed.BaseTitle() + ". " + reason)
		}
		return
	}
	if !m.currentSaveRetry(r) {
		m.rejectStaleSave(r)
		return
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title: "Save protected file", Question: "Request administrator access to save protected files?",
		Detail:   r.path + "\nAccess stays on in this window until it is not used for " + accessWindow + ". Automatic saves and agents cannot use it.",
		Severity: ui.ConfirmPromptWarning, Width: min(72, max(26, m.width-4)), FocusedIndex: 1,
		Buttons: []ui.ConfirmButtonSpec{{Label: "Request access", ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}},
	})
	m.openOneShotConfirm(savePermissionOverlay, frame, func(index int) tea.Cmd {
		if index != 0 {
			return nil
		}
		if state.busy || state.uncertain != nil || !m.currentSaveRetry(r) {
			m.rejectStaleSave(r)
			return nil
		}
		state.permission, state.save, state.reason, state.format, state.closeAfter = r, true, r.reason, false, closeAfter
		if f := r.first; f != nil {
			state.saveDirectory, state.saveName, state.saveEncoding = f.directory, f.name, f.encoding
			f.picker.SetSavePending(true, "Waiting for permission…")
			m.markFilePickerDirty()
		}
		return m.drainLiveEditorCommands()
	})
}
