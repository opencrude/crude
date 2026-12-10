package viewmodel

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/core/shellport"
	"crude/tui/fileicons"
	"crude/tui/imagepreview"
	"crude/tui/window"
	"crude/types/setting"
)

// Captured attachments open in the ordinary viewers. An image opens in the
// regular image window. Text without a source location opens as an editable
// copy: an unnamed document with the attachment's caption and text. Edits
// never change the attachment, and Save asks where to store the copy.

const attachmentWindowPrefix = "attachment:"

// attachmentKey identifies a captured attachment of one session. A history
// capture uses its saved prompt slot instead (see openHistoricalAttachment).
func attachmentKey(ref sessiondb.Reference) string {
	return attachmentWindowPrefix + ref.SessionID + "/" + ref.ID
}

// An image window owns captured media, not a local or core filename. The
// resource key is stable across renames and cannot alias a named editor.
func attachmentWindowPath(ref sessiondb.Reference) string {
	return attachmentKey(ref) + ".png"
}

func isAttachmentWindowPath(path string) bool { return strings.HasPrefix(path, attachmentWindowPrefix) }

func attachmentWindowImage(ref sessiondb.Reference) bool {
	return ref.Kind == sessiondb.KindPastedImage || strings.HasPrefix(ref.Mime, "image/")
}

type attachmentWindowLoadedMsg struct {
	owner *attachmentOpenState
	path  string
	image *paneImageSnapshot
	err   error
}

// openAttachmentWindow opens a captured attachment of the active session.
func (m *App) openAttachmentWindow(ref sessiondb.Reference) tea.Cmd {
	if m.Win == nil || m.RefStore() == nil || m.ActiveSession == nil || !ref.Active() || ref.SessionID != m.ActiveSession.SessionID {
		return nil
	}
	state := m.newAttachmentOpen(ref, setting.AttachmentOpenCrude)
	if attachmentWindowImage(ref) {
		return m.prepareAttachmentWindow(state, attachmentWindowPath(ref))
	}
	return m.openAttachmentCopy(state, attachmentKey(ref))
}

// openedAttachment returns the tab that already shows an attachment: its
// image window or its editable copy.
func (m *App) openedAttachment(key string, group window.GroupID) window.TabID {
	if path := m.editor.attachmentCopies[key]; path != "" {
		if tab := m.attachmentTab(path, group); tab != 0 {
			return tab
		}
	}
	return m.attachmentTab(key, group)
}

// prepareAttachmentWindow loads a captured image into the image window.
func (m *App) prepareAttachmentWindow(state *attachmentOpenState, path string) tea.Cmd {
	if tab := m.attachmentTab(path, state.group); tab != 0 {
		m.composer.cancelAttachmentOpen()
		m.focusAttachmentTab(tab, nil)
		return nil
	}
	store, lane := m.images.residency.snapshotOwner()
	return m.clientIOCommand(state.ctx, func(ctx context.Context) tea.Msg {
		msg := attachmentWindowLoadedMsg{owner: state, path: path}
		msg.image, msg.err = prepareAttachmentImage(ctx, state, store, lane)
		return msg
	})
}

// openAttachmentCopy shows captured text as an editable unnamed document in
// its own window. The core creates the document; a late or superseded result
// releases it through the ordinary pane-open lifecycle.
func (m *App) openAttachmentCopy(state *attachmentOpenState, key string) tea.Cmd {
	if tab := m.openedAttachment(key, state.group); tab != 0 {
		m.composer.cancelAttachmentOpen()
		m.focusAttachmentTab(tab, nil)
		return nil
	}
	live, ok := m.ws.(shellport.LiveDocuments)
	if _, untitled := m.ws.(shellport.UntitledDocuments); !ok || !untitled || m.editor.buffers == nil || !m.Win.HasGroup(state.group) {
		m.applyAttachmentOpened(attachmentOpenedMsg{owner: state, err: errors.New("this workspace cannot open an editable copy")})
		return nil
	}
	if m.editor.openRefs == nil || m.editor.openRefs.owner != m.ws {
		m.editor.openRefs = &liveDocumentRefs{owner: m.ws, live: live, counts: make(map[string]int)}
	}
	m.panes.fileOpenSeq++
	msg := paneFilesOpenedMsg{seq: m.panes.fileOpenSeq, generation: m.workspaces.switchGen.Load(), configGeneration: m.editor.configGeneration,
		manager: m.editor.buffers, win: m.Win, group: state.group, initiated: m.Win.ActiveGroup(), refs: m.editor.openRefs,
		attachment: state, attachmentCaption: true, attachmentCopy: key, window: true}
	if tab := m.Win.ActiveTab(); tab != nil {
		msg.selected = tab.ID
	}
	name := attachmentCopyName(state.ref)
	return m.clientIOCommand(state.ctx, func(owner context.Context) tea.Msg {
		content, _, err := state.store.ReadReferenceContent(state.ref.ID)
		if err == nil {
			err = owner.Err()
		}
		if err != nil {
			return attachmentOpenedMsg{owner: state, err: err}
		}
		ctx, cancel := context.WithTimeout(owner, 30*time.Second)
		defer cancel()
		snapshot, err := msg.refs.createUntitled(ctx, name, content)
		msg.files = []paneFilePrepared{{path: documentEditorKey(snapshot), snapshot: &snapshot, err: err}}
		return msg
	})
}

// sourceLines is the line range a code caption ends with, such as ":3-9".
var sourceLines = regexp.MustCompile(`:\d+(-\d+)?$`)

// attachmentCopyName keeps the captured file's extension for language
// detection. Renaming a chip changes the tab caption, not its source type.
func attachmentCopyName(ref sessiondb.Reference) string {
	if (ref.Kind == sessiondb.KindSelectedFile || ref.Kind == sessiondb.KindCodeSelection) && ref.Title != "" {
		return fileicons.Base(sourceLines.ReplaceAllString(ref.Title, ""))
	}
	return fileicons.Base(sourceLines.ReplaceAllString(ref.Caption(), ""))
}

func prepareAttachmentImage(ctx context.Context, state *attachmentOpenState, store *paneImageStore, lane chan struct{}) (*paneImageSnapshot, error) {
	if err := claimPaneImageWork(ctx, lane); err != nil {
		return nil, err
	}
	defer func() { <-lane }()
	reader, ok := state.store.(interface {
		ReadReferenceMedia(context.Context, sessiondb.Reference) ([]byte, error)
	})
	if !ok {
		return nil, errors.New("original attachment media is unavailable")
	}
	data, err := reader.ReadReferenceMedia(ctx, state.ref)
	if err != nil {
		return nil, err
	}
	if err := imagepreview.CheckHeader(ctx, data); err != nil {
		return nil, err
	}
	return store.save(ctx, data)
}

func (m *App) applyAttachmentWindow(msg attachmentWindowLoadedMsg) {
	defer func() {
		if msg.image.take() {
			m.discardPaneImageSnapshot(msg.image)
		}
	}()
	a := msg.owner
	if !m.ownsAttachmentOpen(a) {
		return
	}
	current, ok := a.store.Reference(a.ref.ID)
	if !ok || !current.Active() || current != a.ref {
		msg.err = errors.New("attachment changed while opening; open it again")
	}
	if msg.err != nil {
		m.applyAttachmentOpened(attachmentOpenedMsg{owner: a, err: msg.err})
		return
	}
	m.composer.cancelAttachmentOpen()
	if tab := m.attachmentTab(msg.path, a.group); tab != 0 {
		m.focusAttachmentTab(tab, nil)
		return
	}
	if msg.image == nil || !m.showPaneImage(msg.path, a.group, true, msg.image) {
		return
	}
	if tab := m.Win.ActiveTab(); tab != nil && tab.Resource.ID == msg.path {
		tab.DisplayTitle = a.ref.Caption()
		m.openTabInWindow(tab.ID)
	}
}
