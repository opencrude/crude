package viewmodel

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"time"

	"crude/workspace/docsave"
	"crude/workspace/fileio"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/text/textencoding"
	"crude/tui/editor"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/workspace/document"
)

const diskConflictOverlay ui.OverlayID = "disk-conflict"

// diskConflictPrompt is the one decision for a file that changed on disk while
// it had unsaved changes. Save, close-with-save and the save result all open
// it, so the choices never differ by entry point.
type diskConflictPrompt struct {
	editor     *editor.Editor
	owner      shellport.Workspace
	generation uint64
	closeAfter bool
}

// openDiskConflict asks Overwrite, Discard, Compare or Cancel. closeAfter
// closes the view once Overwrite or Discard succeeds.
func (m *App) openDiskConflict(ed *editor.Editor, closeAfter bool) {
	if ed == nil || !ed.IsOpen() || m.overlayHost == nil {
		return
	}
	ed = ed.Primary()
	if _, removed := m.editor.diskState(ed); removed {
		m.cancelEditorClose(ed)
		return
	}
	if p := m.editor.diskConflict; p != nil && p.editor == ed && m.overlayHost.Window(diskConflictOverlay) != nil {
		p.closeAfter = p.closeAfter || closeAfter
		return
	}
	m.overlayHost.Close(diskConflictOverlay)
	// The question replaces a waiting unsaved-changes prompt for this file. A
	// workspace switch waiting on it stops: the file needs a choice first.
	if intent := m.workspaces.switchIntent; intent != nil && intent.prompt != nil && intent.prompt.Primary() == ed {
		m.cancelRemoteWorkspaceSwitch(false)
		m.Feedback.NotifyInfo("Workspace switch stopped. Choose which version of " + ed.BaseTitle() + " to keep.")
	}
	if m.editor.dirtyPromptPath != "" {
		m.overlayHost.Close(ui.OverlayDirtyClose)
	}
	p := &diskConflictPrompt{editor: ed, owner: m.ws, generation: m.workspaces.switchGen.Load(), closeAfter: closeAfter}
	m.editor.diskConflict = p
	m.openConfirmModal(diskConflictOverlay, ui.BuildDiskConflictFrame(m.Theme, ed.BaseTitle(), ui.DiskConflictCancel),
		func(index int) tea.Cmd { return m.resolveDiskConflict(p, index) },
		func() {
			if m.editor.diskConflict != p {
				return
			}
			// Esc or Cancel: nothing changes, and a waiting close stops.
			m.editor.diskConflict = nil
			m.cancelEditorClose(p.editor)
		})
}

// resolveDiskConflict carries out the chosen button.
func (m *App) resolveDiskConflict(p *diskConflictPrompt, choice int) tea.Cmd {
	if choice < 0 || m.editor.diskConflict != p {
		return nil
	}
	if choice == ui.DiskConflictCancel {
		m.overlayHost.Close(diskConflictOverlay)
		return nil
	}
	m.editor.diskConflict = nil
	m.overlayHost.Close(diskConflictOverlay)
	if p.owner != m.ws || p.generation != m.workspaces.switchGen.Load() {
		return nil
	}
	return m.applyDiskChoice(p.editor, choice, p.closeAfter)
}

// applyDiskChoice is the one place a disk-conflict choice takes effect, from
// the dialog or the editor's disk bar: Overwrite keeps the text and saves it
// over the file, Discard loads the file, Compare opens both versions.
func (m *App) applyDiskChoice(ed *editor.Editor, choice int, closeAfter bool) tea.Cmd {
	if ed == nil || !ed.IsOpen() {
		return nil
	}
	ed = ed.Primary()
	switch choice {
	case ui.DiskConflictOverwrite:
		if m.editor.resolveLiveDisk(ed, &document.Resolution{}, 0, closeAfter) {
			return nil
		}
		return m.resolveLocalDisk(ed, true, closeAfter)
	case ui.DiskConflictDiscard:
		if m.discardLiveEditor(ed, closeAfter) {
			return nil
		}
		return m.resolveLocalDisk(ed, false, closeAfter)
	case ui.DiskConflictCompare:
		m.cancelEditorClose(ed)
		return m.compareEditorWithDisk(ed)
	}
	return nil
}

// Disk bar actions. The payload is the editor of the view that shows the bar.
const (
	actionDiskCompare   = "editor.disk.compare"
	actionDiskOverwrite = "editor.disk.overwrite"
	actionDiskRecreate  = "editor.disk.recreate"
	actionDiskDiscard   = "editor.disk.discard"
	actionDiskClose     = "editor.disk.close"
)

// editorDiskBar is the state row above an editor whose file changed on disk
// in a way Crude could not merge, or was deleted. It shows on every view of
// the file while the state lasts and goes as soon as the state ends, whoever
// settled it. It returns nil when the file needs no decision.
func (m *App) editorDiskBar(v *mainPaneView, tab window.TabID, ed *editor.Editor) *ui.NoticeBar {
	conflict, removed := m.editor.diskState(ed)
	missing := ed != nil && ed.IsOpen() && ed.DiskMissing()
	if v == nil || !conflict && !missing {
		return nil
	}
	if v.diskBar == nil {
		v.diskBar = ui.NewNoticeBar(ui.ComponentID(fmt.Sprintf("main-panes/view-%d/disk", tab)), m.rootHost.Tokens())
	}
	switch {
	case missing:
		// Without the bar, a deleted file reads as an empty one.
		v.diskBar.Set("This file is not on disk.", ui.ColorWarning, ed,
			ui.ActionBarButton{Label: "Create", Action: actionDiskRecreate, Enabled: !ed.ReadOnly(), Variant: ui.VariantSecondary},
			ui.ActionBarButton{Label: "Close", Action: actionDiskClose, Enabled: true, Variant: ui.VariantSecondary})
	case removed:
		v.diskBar.Set("File deleted from disk.", ui.ColorWarning, ed,
			ui.ActionBarButton{Label: "Recreate", Action: actionDiskRecreate, Enabled: !ed.ReadOnly(), Variant: ui.VariantSecondary},
			ui.ActionBarButton{Label: "Close", Action: actionDiskClose, Enabled: true, Variant: ui.VariantSecondary})
	case ed.Modified():
		v.diskBar.Set("Changed on disk. Conflicts with your unsaved edits.", ui.ColorWarning, ed,
			ui.ActionBarButton{Label: "Compare", Action: actionDiskCompare, Enabled: true, Variant: ui.VariantSecondary},
			ui.ActionBarButton{Label: "Overwrite", Action: actionDiskOverwrite, Enabled: !ed.ReadOnly(), Variant: ui.VariantSecondary},
			ui.ActionBarButton{Label: "Discard", Action: actionDiskDiscard, Enabled: true, Variant: ui.VariantSecondary})
	default:
		// Saved text that could not follow the file: reading it failed.
		v.diskBar.Set("Changed on disk. Crude cannot read the new file.", ui.ColorWarning, ed,
			ui.ActionBarButton{Label: "Reload", Action: actionDiskDiscard, Enabled: true, Variant: ui.VariantSecondary},
			ui.ActionBarButton{Label: "Compare", Action: actionDiskCompare, Enabled: true, Variant: ui.VariantSecondary})
	}
	return v.diskBar
}

// handleEditorDiskAction carries out a disk bar button.
func (m *App) handleEditorDiskAction(action ui.Action) (tea.Cmd, bool) {
	choice := -1
	switch action.ID {
	case actionDiskCompare:
		choice = ui.DiskConflictCompare
	case actionDiskOverwrite:
		choice = ui.DiskConflictOverwrite
	case actionDiskDiscard:
		choice = ui.DiskConflictDiscard
	case actionDiskRecreate, actionDiskClose:
	default:
		return nil, false
	}
	ed, _ := action.Payload.(*editor.Editor)
	if ed == nil || !ed.IsOpen() {
		return nil, true
	}
	conflict, removed := m.editor.diskState(ed)
	if gone := removed || ed.DiskMissing(); !conflict && !gone || gone != (action.ID == actionDiskRecreate || action.ID == actionDiskClose) {
		return nil, true // the file changed or the conflict ended since the click
	}
	if action.ID == actionDiskRecreate {
		return m.requestEditorSave(ed, docsave.Manual, false), true
	}
	if choice >= 0 {
		return m.applyDiskChoice(ed, choice, false), true
	}
	if v := m.editorViewOf(ed); v != nil {
		return m.handleAgentTabClose(m.Win.IndexOf(v.Tab)), true
	}
	return nil, true
}

// discardEditorChanges returns the file to its saved text without closing it.
// The core change is undoable, so it needs no extra confirmation.
func (m *App) discardEditorChanges(ed *editor.Editor) tea.Cmd {
	if ed == nil || !ed.IsOpen() || ed.ReadOnly() || !ed.Modified() {
		return nil
	}
	if m.discardLiveEditor(ed, false) {
		m.Feedback.NotifyInfo("Changes discarded. Undo brings them back.")
		return nil
	}
	if ed.FilePath() == "" {
		return nil
	}
	return m.resolveLocalDisk(ed, false, false)
}

// liveEditorNeedsDecision reports edits that did not reach the shared
// document, which only the changes-not-applied dialog settles.
func (e *editorFeature) liveEditorNeedsDecision(ed *editor.Editor) bool {
	state := e.live[ed.Primary()]
	return state != nil && (state.err != nil || state.uncertain != nil || ed.DocumentState().Conflict != nil)
}

// cancelEditorClose stops a close that waits on a save decision.
func (m *App) cancelEditorClose(ed *editor.Editor) {
	if ed == nil {
		return
	}
	if state := m.editor.live[ed.Primary()]; state != nil {
		state.closeAfter, state.closeView = false, false
	}
	if state := m.editor.saves[ed.BufferID()]; state != nil {
		state.closeAfter = false
	}
	m.panes.abortTabClose()
}

// discardLiveEditor restores saved text as one undoable change. If the file
// was deleted, its retained savepoint is restored and the file stays missing.
// closeView then closes the view. It reports false for a local editor.
func (m *App) discardLiveEditor(ed *editor.Editor, closeView bool) bool {
	state := m.editor.live[ed.Primary()]
	if state == nil {
		return false
	}
	state.reload, state.resolve, state.resolveRevision = true, nil, 0
	state.save, state.format, state.closeAfter = false, false, false
	state.closeView, state.due = closeView, time.Time{}
	if state.uncertain == nil {
		state.err = nil
	}
	return true
}

// resolveLiveDisk makes the current file the save baseline with the resolved
// text, then saves. revision, when nonzero, is the editor revision the
// resolution was made against; a newer edit refuses it.
func (e *editorFeature) resolveLiveDisk(ed *editor.Editor, resolve *document.Resolution, revision uint64, closeAfter bool) bool {
	state := e.live[ed.Primary()]
	if state == nil {
		return false
	}
	state.reload, state.resolve, state.resolveRevision = true, resolve, revision
	state.save, state.reason = true, docsave.Manual
	state.format = e.settings.FormatOnSave
	state.closeAfter, state.closeView, state.due = closeAfter, false, time.Time{}
	if state.uncertain == nil {
		state.err = nil
	}
	return true
}

type localDiskResolvedMsg struct {
	ed                   *editor.Editor
	generation, revision uint64
	keep, closeAfter     bool
	data                 []byte
	encoding             textencoding.Encoding
	hash                 [32]byte
	exists               bool
	err                  error
}

// resolveLocalDisk settles a disk conflict for an editor without a core
// document: keep saves the current text over the file; otherwise the file
// text replaces it.
func (m *App) resolveLocalDisk(ed *editor.Editor, keep, closeAfter bool) tea.Cmd {
	path := ed.FilePath()
	msg := localDiskResolvedMsg{ed: ed, generation: m.workspaces.switchGen.Load(), revision: ed.Revision(), keep: keep, closeAfter: closeAfter}
	return func() tea.Msg {
		raw, err := fileio.ReadFileSharedDelete(path)
		msg.exists = err == nil
		if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
		msg.hash = sha256.Sum256(raw)
		if err == nil {
			msg.data, msg.encoding, err = textencoding.DecodeText(raw)
		}
		msg.err = err
		return msg
	}
}

func (m *App) applyLocalDiskResolved(msg localDiskResolvedMsg) tea.Cmd {
	ed := msg.ed
	if msg.generation != m.workspaces.switchGen.Load() || !ed.IsOpen() {
		return nil
	}
	if msg.err != nil {
		m.Feedback.NotifyFailure("Could not read the file", msg.err)
		return nil
	}
	if ed.Revision() != msg.revision {
		m.Feedback.NotifyInfo("Your text changed. Save again to choose a version.")
		return nil
	}
	delete(m.editor.saves, ed.BufferID())
	if msg.keep {
		ed.AcceptDiskBaseline(msg.data, msg.hash, msg.exists)
		return m.requestEditorSave(ed, docsave.Manual, msg.closeAfter)
	}
	if !msg.exists {
		m.Feedback.NotifyError("The file no longer exists. Save it with a new name or restore it from Local History.")
		return nil
	}
	ed.ApplyDisk(msg.data, msg.encoding, msg.hash)
	if msg.closeAfter {
		m.closeEditorTabForce(editorDocumentKey(ed))
		m.continuePendingTabClose()
	}
	return nil
}
