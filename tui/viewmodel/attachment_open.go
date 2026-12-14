package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"crude/workspace/promptrefs"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/core/shellport"
	"crude/tui/editor"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/types/setting"
	"crude/workspace"
)

// Preparation and launch have separate Update admissions: a download/import
// cannot open an OS application after its session, pane or reference changes.
type attachmentOpenState struct {
	session       *workspace.Session
	store         promptrefs.SessionStore
	ref           sessiondb.Reference
	generation    uint64
	agentID       string
	destination   string
	historyWindow string
	group         window.GroupID
	ctx           context.Context
	cancel        context.CancelFunc
}

type attachmentPreparedMsg struct {
	owner    *attachmentOpenState
	ref      sessiondb.Reference
	path     string
	imported bool
	copied   bool
	err      error
}

type attachmentOpenedMsg struct {
	owner  *attachmentOpenState
	copied bool
	err    error
}

func (m *App) attachmentDestination() string {
	return m.ws.LoadAppSettings().UI.AttachmentOpenOrDefault()
}

func (m *App) attachmentDestinationFor(ref sessiondb.Reference) string {
	if ref.Kind == sessiondb.KindCodeSelection {
		return setting.AttachmentOpenCrude
	}
	return m.attachmentDestination()
}

func (c *composerFeature) cancelAttachmentOpen() {
	if c.attachmentOpen != nil {
		c.attachmentOpen.cancel()
		c.attachmentOpen = nil
	}
}

func (m *App) newAttachmentOpen(ref sessiondb.Reference, destination string) *attachmentOpenState {
	m.composer.cancelAttachmentOpen()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	state := &attachmentOpenState{session: m.ActiveSession, store: m.RefStore(), ref: ref,
		generation: m.workspaces.switchGen.Load(), agentID: m.activeAgentTabID(), destination: destination, group: m.Win.ActiveGroup(), ctx: ctx, cancel: cancel}
	m.composer.attachmentOpen = state
	return state
}

func (m *App) ownsAttachmentOpen(state *attachmentOpenState) bool {
	return state != nil && m.composer.attachmentOpen == state &&
		state.session == m.ActiveSession && state.store == m.RefStore() &&
		m.Win != nil && m.Win.ActiveGroup() == state.group &&
		state.generation == m.workspaces.switchGen.Load() && state.agentID == m.activeAgentTabID() && !m.asyncIOStopped.Load()
}

func (m *App) openHistoricalAttachment(key string) tea.Cmd {
	id, rawIndex, ok := strings.Cut(key, ":")
	index, err := strconv.Atoi(rawIndex)
	if !ok || err != nil || index < 0 || m.composer.history == nil {
		return nil
	}
	for _, entry := range m.composer.history.Entries() {
		if entry.ID != id || index >= len(entry.Attachments) {
			continue
		}
		attachment := entry.Attachments[index]
		if attachment.Unavailable {
			return nil
		}
		if m.RefStore() == nil {
			m.Feedback.NotifyError("Open an agent session to view attachments")
			return nil
		}
		state := m.newAttachmentOpen(attachment.Reference, m.attachmentDestinationFor(attachment.Reference))
		m.overlayHost.Close(ui.OverlayPromptHistory)
		if state.destination == setting.AttachmentOpenCrude && attachment.Reference.SourcePath == "" {
			// Import creates a new session reference ID. The saved slot,
			// not that new ID, identifies this immutable history capture.
			state.historyWindow = attachmentWindowPrefix + "history/" + key
			if tab := m.openedAttachment(state.historyWindow, state.group); tab != 0 {
				m.composer.cancelAttachmentOpen()
				m.focusAttachmentTab(tab, nil)
				return nil
			}
		}
		history, connected := m.ws.(shellport.PromptHistoryAttachments)
		return m.clientIOCommand(state.ctx, func(ctx context.Context) tea.Msg {
			var ref sessiondb.Reference
			var err error
			if connected {
				ref, err = history.ImportPromptHistoryAttachment(ctx, state.session.SessionID, entry.ID, index)
			} else {
				ref, err = state.store.ImportReference(state.ref)
			}
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			return attachmentPreparedMsg{owner: state, ref: ref, imported: true, err: err}
		})
	}
	return nil
}

func (m *App) openAttachment(id string, reveal bool) tea.Cmd {
	destination := ""
	if reveal {
		destination = setting.AttachmentOpenFileManager
	}
	return m.openAttachmentIn(id, destination)
}

// Explicit menu actions name their destination; only ordinary activation reads
// the preference. In particular "Open with default app" must never show Crude.
func (m *App) openAttachmentIn(id, destination string) tea.Cmd {
	store := m.RefStore()
	if store == nil {
		return nil
	}
	ref, ok := store.Reference(id)
	if !ok || !ref.Active() || m.ActiveSession == nil || ref.SessionID != m.ActiveSession.SessionID {
		return nil
	}
	if destination == "" {
		destination = m.attachmentDestinationFor(ref)
	}
	return m.openReferenceIn(ref, false, destination)
}

// attachmentTab prefers the initiating group, then an already shown view,
// then the first matching tab in window order. Hidden tabs still count.
func (m *App) attachmentTab(path string, group window.GroupID) window.TabID {
	var first, visible window.TabID
	for i := 0; i < m.Win.TabCount(); i++ {
		tab, _ := m.Win.TabAt(i)
		if tab.Resource.Kind != window.ResourceDocument ||
			(tab.Resource.ID != path && m.chatFilePath(tab.Resource.ID) != path) {
			continue
		}
		if tab.Group == group {
			return tab.ID
		}
		if first == 0 {
			first = tab.ID
		}
		if active := m.Win.GroupActiveTab(tab.Group); visible == 0 && active != nil && active.ID == tab.ID {
			visible = tab.ID
		}
	}
	if visible != 0 {
		return visible
	}
	return first
}

func (m *App) focusAttachmentTab(tab window.TabID, position *editor.Position) {
	m.Win.SwitchTo(m.Win.IndexOf(tab))
	m.focusMainGroup(m.Win.GroupOf(tab))
	m.syncPaneWindowFocus()
	m.revealAttachmentWindow()
	if ed := m.editorForTab(tab); ed != nil && position != nil {
		m.landSourcePosition(ed, *position)
	}
}

func (m *App) revealAttachmentWindow() {
	if group := m.Win.ActiveGroup(); m.Win.IsFloating(group) && m.windowManager != nil {
		m.windowManager.ConstrainWindow(string(paneWindowID(group)), m.width, m.height)
	}
}

func (m *App) openReferenceIn(ref sessiondb.Reference, readOnly bool, destination string) tea.Cmd {
	if ref.Kind.IsCapabilityMention() {
		return m.openCapabilityMention(ref)
	}
	if destination == setting.AttachmentOpenCrude {
		if ref.SourcePath != "" {
			return m.openAttachmentDocument(m.newAttachmentOpen(ref, destination), ref, ref.SourcePath, false)
		}
		if !readOnly && (ref.Kind == sessiondb.KindPastedText || ref.Kind == sessiondb.KindPastedTextFile) {
			state := m.newAttachmentOpen(ref, destination)
			if ref.Kind == sessiondb.KindPastedTextFile && ref.FilePath != "" {
				return m.openAttachmentDocument(state, ref, ref.FilePath, true)
			}
			return m.clientIOCommand(state.ctx, func(ctx context.Context) tea.Msg {
				file, err := state.store.PreparePastedTextFile(ctx, ref)
				return attachmentPreparedMsg{owner: state, ref: file, err: err}
			})
		}
		return m.openAttachmentWindow(ref)
	}
	state := m.newAttachmentOpen(ref, destination)
	local := true
	if _, connected := m.ws.(shellport.ClientFiles); connected {
		host, ok := m.ws.(shellport.LocalHostAuthority)
		local = ok && host.LocalHost()
	}
	async := asyncIOStateFor(m)
	return m.clientIOCommand(state.ctx, func(ctx context.Context) tea.Msg {
		// Selected files on an authenticated local host remain real source files.
		// Captured/posted content is opened as a private snapshot, so another app
		// cannot silently edit the canonical attachment behind Crude's back.
		if local && ref.SourcePath != "" && (destination == setting.AttachmentOpenFileManager ||
			ref.Kind == sessiondb.KindSelectedFile || ref.Kind == sessiondb.KindCodeSelection) {
			return attachmentPreparedMsg{owner: state, ref: ref, path: ref.SourcePath}
		}
		if local && ref.Kind == sessiondb.KindSelectedFile && ref.FilePath != "" {
			return attachmentPreparedMsg{owner: state, ref: ref, path: ref.FilePath}
		}
		path, err := prepareAttachmentCopy(ctx, async, state.store, ref)
		return attachmentPreparedMsg{owner: state, ref: ref, path: path, copied: true, err: err}
	})
}

func (m *App) openAttachmentDocument(state *attachmentOpenState, ref sessiondb.Reference, path string, displayCaption bool) tea.Cmd {
	if !m.ownsAttachmentOpen(state) || path == "" || !m.Win.HasGroup(state.group) {
		return nil
	}
	state.ref = ref
	path = m.chatFilePath(path)
	var position *editor.Position
	if ref.SourceLine > 0 && ref.NotebookCell() == "" {
		position = &editor.Position{Line: ref.SourceLine - 1, Col: max(0, ref.SourceColumn-1)}
	}
	if tab := m.attachmentTab(path, state.group); tab != 0 {
		m.composer.cancelAttachmentOpen()
		m.panes.fileOpenSeq++
		m.focusAttachmentTab(tab, position)
		m.revealCellReference(ref)
		return nil
	}
	cmd := m.openPaneFilesChecked(state.ctx, []string{path}, state.group, true)
	if cmd == nil {
		m.composer.cancelAttachmentOpen()
		return nil
	}
	return func() tea.Msg {
		msg := cmd().(paneFilesOpenedMsg)
		msg.attachment, msg.filePosition, msg.attachmentCaption = state, position, displayCaption
		return msg
	}
}

func prepareAttachmentCopy(ctx context.Context, async *appAsyncIOState, store promptrefs.SessionStore, ref sessiondb.Reference) (string, error) {
	data := []byte(ref.Content)
	name := ref.DisplayName() + ".txt"
	if ref.FilePath != "" {
		reader, ok := store.(interface {
			ReadReferenceMedia(context.Context, sessiondb.Reference) ([]byte, error)
		})
		if !ok {
			return "", fmt.Errorf("original attachment media is unavailable")
		}
		var err error
		data, err = reader.ReadReferenceMedia(ctx, ref)
		if err != nil {
			return "", err
		}
		name = ref.FilePath
	} else if ref.Kind == sessiondb.KindPastedImage {
		return "", fmt.Errorf("attachment has no captured image")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(data) > 64<<20 {
		return "", fmt.Errorf("attachment exceeds 64 MiB")
	}
	cache, err := os.MkdirTemp("", "crude-attachment-")
	if err != nil {
		return "", err
	}
	path := filepath.Join(cache, desktopTargetName(name))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		_ = os.RemoveAll(cache)
		return "", err
	}
	async.mu.Lock()
	defer async.mu.Unlock()
	if err := ctx.Err(); err != nil {
		_ = os.RemoveAll(cache)
		return "", err
	}
	async.desktopCaches = append(async.desktopCaches, cache)
	return path, nil
}

func (m *App) applyAttachmentPrepared(msg attachmentPreparedMsg) tea.Cmd {
	state := msg.owner
	if !m.ownsAttachmentOpen(state) {
		return nil
	}
	if msg.err != nil {
		m.applyAttachmentOpened(attachmentOpenedMsg{owner: state, err: msg.err})
		return nil
	}
	if msg.imported && msg.ref.Active() && msg.ref.SessionID == state.session.SessionID {
		if _, exists := state.store.Reference(msg.ref.ID); !exists {
			state.store.AddExisting(msg.ref)
		}
	}
	current, ok := state.store.Reference(msg.ref.ID)
	if !ok || !current.Active() || current != msg.ref || current.SessionID != state.session.SessionID {
		m.applyAttachmentOpened(attachmentOpenedMsg{owner: state, err: fmt.Errorf("attachment changed while opening; open it again")})
		return nil
	}
	if msg.imported {
		if state.historyWindow != "" {
			state.ref = msg.ref
			if attachmentWindowImage(msg.ref) {
				return m.prepareAttachmentWindow(state, state.historyWindow)
			}
			return m.openAttachmentCopy(state, state.historyWindow)
		}
		return m.openReferenceIn(msg.ref, true, state.destination)
	}
	if state.destination == setting.AttachmentOpenCrude {
		return m.openAttachmentDocument(state, msg.ref, msg.ref.FilePath, true)
	}
	async := asyncIOStateFor(m)
	async.mu.Lock()
	launch := async.desktopLaunch
	async.mu.Unlock()
	return m.clientIOCommand(state.ctx, func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if current, ok := state.store.Reference(msg.ref.ID); !ok || current != msg.ref {
			return attachmentOpenedMsg{owner: state, err: fmt.Errorf("attachment changed before opening; open it again")}
		}
		err := launch(ctx, msg.path, state.destination == setting.AttachmentOpenFileManager)
		return attachmentOpenedMsg{owner: state, copied: msg.copied, err: err}
	})
}

func (m *App) applyAttachmentOpened(msg attachmentOpenedMsg) {
	if !m.ownsAttachmentOpen(msg.owner) {
		return
	}
	m.composer.cancelAttachmentOpen()
	if m.Feedback == nil {
		return
	}
	if msg.err != nil && !errors.Is(msg.err, context.Canceled) {
		m.Feedback.NotifyFailure("Could not open the attachment", msg.err)
	} else if msg.copied && msg.err == nil {
		m.Feedback.NotifyInfo("Opened a copy. The attachment is unchanged.")
	}
}

func (m *App) revealCellReference(ref sessiondb.Reference) {
	key := ref.NotebookCell()
	if key == "" {
		return
	}
	tab := m.Win.ActiveTab()
	view := m.ensureMainPanes().view(tab)
	if view == nil || view.notebook == nil {
		return
	}
	ed := m.editorForTab(tab.ID)
	if ed == nil {
		return
	}
	m.syncNotebookDocument(view, ed)
	if !view.notebook.RevealReference(key) {
		m.Feedback.NotifyInfo("The referenced cell is no longer available.")
		return
	}
	view.notebookSource = false
	m.markNotebookChanged(view.notebook)
}
