package viewmodel

import (
	"context"
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/tui/editor"
	"crude/tui/imagepreview"
	"crude/types/setting"
)

const attachmentWindowPrefix = "attachment:"

// An attachment window owns a captured document, not a local or core filename.
// The resource key is stable across renames and cannot alias a named editor.
func attachmentWindowPath(ref sessiondb.Reference) string {
	suffix := ".txt"
	if attachmentWindowImage(ref) {
		suffix = ".png"
	}
	return attachmentWindowPrefix + ref.SessionID + "/" + ref.ID + suffix
}

func isAttachmentWindowPath(path string) bool { return strings.HasPrefix(path, attachmentWindowPrefix) }

func attachmentWindowImage(ref sessiondb.Reference) bool {
	return ref.Kind == sessiondb.KindPastedImage || strings.HasPrefix(ref.Mime, "image/")
}

type attachmentWindowLoadedMsg struct {
	owner *attachmentOpenState
	path  string
	text  *editor.Editor
	image *paneImageSnapshot
	err   error
}

func (m *App) openAttachmentWindow(ref sessiondb.Reference) tea.Cmd {
	if m.Win == nil || m.RefStore() == nil || m.ActiveSession == nil || !ref.Active() || ref.SessionID != m.ActiveSession.SessionID {
		return nil
	}
	return m.prepareAttachmentWindow(m.newAttachmentOpen(ref, setting.AttachmentOpenCrude), attachmentWindowPath(ref))
}

func (m *App) prepareAttachmentWindow(state *attachmentOpenState, path string) tea.Cmd {
	ref := state.ref
	if tab := m.attachmentTab(path, state.group); tab != 0 {
		m.composer.cancelAttachmentOpen()
		m.focusAttachmentTab(tab, nil)
		return nil
	}
	theme := m.Theme
	store, lane := m.images.residency.snapshotOwner()
	return m.clientIOCommand(state.ctx, func(ctx context.Context) tea.Msg {
		msg := attachmentWindowLoadedMsg{owner: state, path: path}
		if attachmentWindowImage(ref) {
			msg.image, msg.err = prepareAttachmentImage(ctx, state, store, lane)
		} else {
			var content string
			content, _, msg.err = state.store.ReadReferenceContent(ref.ID)
			if msg.err == nil {
				msg.err = ctx.Err()
			}
			if msg.err == nil {
				msg.text = editor.NewPreview(theme, path, content, 1)
			}
		}
		return msg
	})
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
		if msg.text != nil {
			msg.text.Close()
		}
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
	if msg.image != nil {
		if !m.showPaneImage(msg.path, a.group, true, msg.image) {
			return
		}
	} else if msg.text != nil {
		msg.text.SetTheme(m.Theme)
		msg.text.SetDisplayTitle(a.ref.Caption())
		msg.text.SetPresentation(m.editor.settings)
		m.bindEditorClipboard(msg.text)
		m.EditorState.Tabs[msg.path] = NewEditorTab(msg.path, msg.text)
		if m.showDocument(msg.path, a.group, true) == nil {
			delete(m.EditorState.Tabs, msg.path)
			return
		}
		msg.text = nil // The normal document tab owns the editor now.
	} else {
		return
	}
	if tab := m.Win.ActiveTab(); tab != nil && tab.Resource.ID == msg.path {
		tab.DisplayTitle = a.ref.Caption()
		m.openTabInWindow(tab.ID)
	}
}
