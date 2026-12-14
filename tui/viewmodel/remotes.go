package viewmodel

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"crude/core/remoteconn"
	"crude/core/shellport"
	"crude/tui/editor"
	remotesscreen "crude/tui/screens/remotes"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/usertext"
)

const remoteEditorOverlay ui.OverlayID = "remote-connection"

// remotePairingLimit covers the host's five-minute pairing window.
const remotePairingLimit = 5 * time.Minute

type remoteManagerState struct {
	manager   shellport.RemoteManager
	current   string
	snapshot  remoteconn.Snapshot
	status    map[string]shellport.RemoteStatus
	errors    map[string]string
	expanded  map[string]bool
	loading   bool
	loadError string
	sequence  uint64
	latest    map[string]uint64
	hosts     []string
	jobs      map[*remoteManagerJob]struct{}
	editor    *remotesscreen.ConnectionEditor
	editorID  string
	// pairing waits for the person to compare emoji in editor.
	pairing shellport.RemotePairing
	cancel  context.CancelFunc
	stopped bool
	notice  string
	install *remoteInstallConsent
}
type remoteManagerJob struct {
	cancel context.CancelFunc
	start  tea.Cmd
	done   chan struct{}
	editor *remotesscreen.ConnectionEditor
	action string
}
type remoteManagerResult struct {
	owner      shellport.Workspace
	generation uint64
	state      *remoteManagerState
	sequence   uint64
	job        *remoteManagerJob
	editor     *remotesscreen.ConnectionEditor
	action, id string
	snapshot   remoteconn.Snapshot
	hosts      []string
	status     shellport.RemoteStatus
	err        error
	draft      shellport.RemoteConnectionDraft
	pairing    shellport.RemotePairing
}

func (remoteManagerResult) String() string     { return "[remote manager result redacted]" }
func (r remoteManagerResult) GoString() string { return r.String() }

type remoteRecordUseMsg struct {
	manager shellport.RemoteManager
	err     error
}

// SetRemoteManager is configured once by the client host, alongside its private
// draft profile. It never imports the selected core's files or credentials.
func (m *App) SetRemoteManager(manager shellport.RemoteManager, initialBackend string) {
	retainedJobs := map[*remoteManagerJob]struct{}{}
	if old := m.remotes; old != nil {
		m.cancelRemoteEditor()
		old.stopped = true
		for job := range old.jobs {
			job.cancel()
			retainedJobs[job] = struct{}{}
		}
	}
	if initialBackend == "" {
		initialBackend = remoteconn.Local
	}
	m.remotes = &remoteManagerState{manager: manager, current: initialBackend, status: map[string]shellport.RemoteStatus{}, errors: map[string]string{}, expanded: map[string]bool{}, jobs: retainedJobs, latest: map[string]uint64{}}
}
func (m *App) StopRemotes() {
	m.cancelRemoteSettings()
	m.cancelRemoteEditor()
	s := m.remotes
	if s == nil {
		return
	}
	s.stopped = true
	if s.cancel != nil {
		s.cancel()
	}
	for job := range s.jobs {
		job.cancel()
	}
	for job := range s.jobs {
		job.start()
		<-job.done
		delete(s.jobs, job)
	}
}
func (m *App) remoteJob(action, id string, p *remotesscreen.ConnectionEditor, work func(context.Context, *remoteManagerResult)) tea.Cmd {
	return m.remoteJobFor(action, id, p, 40*time.Second, work)
}

// remoteJobFor runs work with its own limit. Finishing a pairing waits for
// the host owner's answer, which can take the whole pairing window.
func (m *App) remoteJobFor(action, id string, p *remotesscreen.ConnectionEditor, limit time.Duration, work func(context.Context, *remoteManagerResult)) tea.Cmd {
	s := m.remotes
	if s == nil || s.stopped {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	job := &remoteManagerJob{cancel: cancel, done: make(chan struct{}), editor: p, action: action}
	s.jobs[job] = struct{}{}
	s.sequence++
	sequence := s.sequence
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	s.latest[action+":"+id] = sequence
	var once sync.Once
	var result remoteManagerResult
	job.start = func() tea.Msg {
		once.Do(func() {
			defer close(job.done)
			defer cancel()
			result = remoteManagerResult{owner: owner, generation: generation, state: s, sequence: sequence, job: job, editor: p, action: action, id: id}
			if err := ctx.Err(); err != nil {
				result.err = err
			} else {
				work(ctx, &result)
				if ctx.Err() != nil {
					result.err = ctx.Err()
				}
			}
		})
		return result
	}
	s.cancel = cancel
	return job.start
}
func (m *App) OpenRemotes() tea.Cmd {
	m.setActivity(activityRemotes, true)
	if m.FocusStack != nil {
		m.FocusStack.Clear()
		m.FocusStack.Push(FocusTree)
	}
	return m.refreshRemotes()
}
func (m *App) refreshRemotes() tea.Cmd {
	s := m.remotes
	if s == nil || s.manager == nil || s.loading || s.stopped {
		return nil
	}
	s.loading = true
	s.loadError = ""
	if m.activity.view == activityRemotes {
		m.refreshActivityList()
	}
	manager := s.manager
	return m.remoteJob("snapshot", "", nil, func(ctx context.Context, r *remoteManagerResult) {
		r.snapshot, r.err = manager.Snapshot(ctx)
		if source, ok := manager.(shellport.SSHConfigHostSource); ok && r.err == nil {
			r.hosts, _ = source.SSHConfigHosts(ctx)
		}
	})
}
func (m *App) remoteBackendName() string {
	s := m.remotes
	if s == nil {
		return "Local"
	}
	name := "Local"
	if s.current != remoteconn.Local {
		name = s.current
		for _, c := range s.snapshot.Connections {
			if c.ID == s.current {
				name = c.Name
			}
		}
	}
	return name
}
func remoteStatusText(s shellport.RemoteStatus) string {
	text := s.State
	if text == "" {
		text = "offline"
	}
	if s.Carrier != "" {
		text += " · " + s.Carrier
	}
	if s.RTT.Milliseconds() > 0 {
		text += fmt.Sprintf(" · %d ms", s.RTT.Milliseconds())
	}
	return text
}

type remoteSidebarAction struct{ action, id, root string }

func (m *App) remoteSidebarItems() []ui.ListItem {
	s := m.remotes
	if s == nil {
		return []ui.ListItem{{ID: "remote.unavailable", Label: "Connection manager unavailable", Disabled: true}}
	}
	nerd := m.rootHost.Tokens().NerdFont()
	items := []ui.ListItem{{ID: "remote.add", Label: "Add connection", Icon: ui.AddIcon.ForFont(nerd), Command: true, Payload: remoteSidebarAction{action: "add"}}}
	if s.notice != "" {
		items = append(items, ui.ListItem{ID: "remote.notice", Label: s.notice, Disabled: true})
	}
	appendConnection := func(id, name, host string) {
		status := s.status[id]
		if id == s.current {
			if link, ok := m.ws.(shellport.BackendLink); ok {
				status = link.BackendStatus()
			}
		}
		detail := status.State
		if detail == "" {
			detail = "offline"
		}
		if id == s.current && (status.State == "connected" || status.State == "") {
			detail = "Current"
		}
		if id != remoteconn.Local {
			if status.Carrier != "" && !strings.HasPrefix(host, status.Carrier+" · ") {
				host += " · " + status.Carrier
			}
			if ms := status.RTT.Milliseconds(); ms > 0 {
				host += fmt.Sprintf(" · %d ms", ms)
			}
		} else if id != s.current && status.State == "" {
			detail = ""
		}
		if reason := s.errors[id]; reason != "" {
			host += " · " + reason
		}
		icon := ui.ActionIcon{Nerd: "\uf233"} // server
		if id == remoteconn.Local {
			icon.Nerd = "\uf108" // desktop
		}
		items = append(items, ui.ListItem{ID: "remote:" + id, Icon: icon.ForFont(nerd), Label: name, Detail: detail, Subtitle: host, Tooltip: host, Active: id == s.current, Payload: remoteSidebarAction{action: "expand", id: id}})
		if !s.expanded[id] {
			return
		}
		command := func(action, label, root string) {
			items = append(items, ui.ListItem{ID: "remote:" + id + ":" + action + ":" + root, Label: label, Depth: 1, Command: true, Payload: remoteSidebarAction{action: action, id: id, root: root}})
		}
		command("open", "Connect / Open workspace…", "")
		for _, recent := range s.snapshot.Recent[id] {
			command("open", "Open "+recent.Path, recent.Path)
		}
		if id == s.current && id != remoteconn.Local {
			command("disconnect", "Disconnect / Switch to Local…", "")
		}
		if id != remoteconn.Local {
			command("test", "Test connection", "")
			command("edit", "Edit / Pair…", "")
			command("remove", "Remove…", "")
		}
	}
	appendConnection(remoteconn.Local, "Local", "This computer")
	for _, c := range s.snapshot.Connections {
		appendConnection(c.ID, c.Name, c.Kind+" · "+c.Destination())
	}
	if s.loadError != "" {
		items = append(items, ui.ListItem{ID: "remote.error", Label: "Couldn’t refresh · " + s.loadError, Disabled: true})
	}
	return items
}

func (m *App) remoteMenuAction(a remoteSidebarAction) func() {
	s, owner, generation := m.remotes, m.ws, m.workspaces.switchGen.Load()
	return func() {
		if s == nil || m.remotes != s || s.stopped || s.manager == nil || m.ws != owner || m.workspaces.switchGen.Load() != generation {
			return
		}
		if a.id != "" && a.id != remoteconn.Local {
			if _, exists := m.remoteConnection(a.id); !exists {
				return
			}
		}
		if a.action == "remove" && a.id == s.current {
			return
		}
		m.runDetachedAsyncCmd(m.handleRemoteSidebar(ui.ListItem{Payload: a}))
	}
}

func (m *App) remoteNavigationActions() ui.ContextMenuSection {
	unavailable := m.remotes == nil || m.remotes.manager == nil || m.remotes.stopped
	return ui.ContextMenuSection{SectionLabel: "Connections", Items: []ui.ContextMenuItem{
		{Label: "Add connection", Disabled: unavailable, Action: m.remoteMenuAction(remoteSidebarAction{action: "add"})},
		{Label: "Refresh connections", Disabled: unavailable || m.remotes.loading, Action: m.remoteMenuAction(remoteSidebarAction{action: "refresh"})},
	}}
}

func (m *App) buildRemoteSidebarContextMenu(mouse tea.Mouse) *ui.ContextMenuState {
	if item, hit := m.activityItemAtMouse(mouse); hit {
		return m.sidebarItemMenu(item)
	}
	return m.remoteItemMenu(ui.ListItem{})
}
func (m *App) remoteItemMenu(item ui.ListItem) *ui.ContextMenuState {
	menu := &ui.ContextMenuState{Title: "Remotes"}
	if item.ID != "" {
		if a, ok := item.Payload.(remoteSidebarAction); ok && a.id != "" {
			connection, saved := m.remoteConnection(a.id)
			if saved || a.id == remoteconn.Local {
				menu.Title = connection.Name
				if a.id == remoteconn.Local {
					menu.Title = "Local"
				}
				section := ui.ContextMenuSection{SectionLabel: "Connection"}
				add := func(action, label, root string, disabled bool) {
					section.Items = append(section.Items, ui.ContextMenuItem{Label: label, Disabled: disabled,
						Action: m.remoteMenuAction(remoteSidebarAction{action: action, id: a.id, root: root})})
				}
				add("open", "Connect / Open workspace…", a.root, false)
				if a.id != remoteconn.Local {
					if m.remotes.current == a.id {
						add("disconnect", "Disconnect / Switch to Local…", "", false)
					}
					add("test", "Test connection", "", false)
					add("edit", "Edit / Pair…", "", false)
					add("remove", "Remove…", "", m.remotes.current == a.id)
				}
				menu.Sections = append(menu.Sections, section)
				return menu
			}
		}
	}
	menu.Sections = append(menu.Sections, m.remoteNavigationActions())
	return menu
}

func (m *App) remoteConnection(id string) (remoteconn.Connection, bool) {
	if m.remotes != nil {
		for _, c := range m.remotes.snapshot.Connections {
			if c.ID == id {
				return c, true
			}
		}
	}
	return remoteconn.Connection{}, false
}
func (m *App) handleRemoteSidebar(item ui.ListItem) tea.Cmd {
	a, ok := item.Payload.(remoteSidebarAction)
	s := m.remotes
	if !ok || s == nil || s.stopped {
		return nil
	}
	switch a.action {
	case "expand":
		s.expanded[a.id] = !s.expanded[a.id]
		m.refreshActivityList()
	case "refresh":
		return m.refreshRemotes()
	case "add":
		m.openRemoteEditor(remoteconn.Connection{ID: fmt.Sprintf("connection-%d", time.Now().UnixNano()), Kind: remoteconn.KindSSH}, false, "Add connection", "")
	case "edit", "remove":
		if c, ok := m.remoteConnection(a.id); ok {
			m.openRemoteEditor(c, false, "Edit connection · "+c.Name, "")
			if a.action == "remove" {
				s.editor.ConfirmRemove()
				if fw := m.overlayHost.Window(remoteEditorOverlay); fw != nil {
					if frame, ok := fw.Content.(*ui.WindowFrameWidget); ok {
						frame.Host().Focus(remotesscreen.ActionsID)
					}
				}
				m.dirtyRemoteEditor()
			}
		}
	case "open", "disconnect":
		id := a.id
		if a.action == "disconnect" {
			id = remoteconn.Local
		}
		name := "Local"
		if c, ok := m.remoteConnection(id); ok {
			name = c.Name
		}
		m.openRemoteEditor(remoteconn.Connection{ID: id}, true, "Open workspace · "+name, a.root)
	case "test":
		if c, ok := m.remoteConnection(a.id); ok {
			manager := s.manager
			return m.remoteJob("test", a.id, nil, func(ctx context.Context, r *remoteManagerResult) {
				r.draft = shellport.RemoteConnectionDraft{Connection: c}
				r.status, r.err = manager.Test(ctx, c)
			})
		}
	}
	return nil
}
func (m *App) openRemoteEditor(c remoteconn.Connection, open bool, title, root string) {
	s := m.remotes
	if s == nil || m.overlayHost == nil {
		return
	}
	m.cancelRemoteEditor()
	p := remotesscreen.NewConnection(m.Theme, c, open)
	if !open {
		p.SetSSHHosts(s.hosts)
	}
	s.editor, s.editorID = p, c.ID
	if open {
		p.SetRoot(root)
	}
	w, h := min(90, max(1, m.width-4)), min(32, max(1, m.height-4))
	if open {
		h = min(13, h)
	}
	frame := ui.NewWindowFrameWidget(m.Theme, "remotes/frame", ui.FrameDialog, title, p, nil, false, w, h)
	frame.Host().Focus(remotesscreen.FormID)
	if open {
		frame.Host().Focus(remotesscreen.ActionsID)
		p.Actions.FocusLast()
	}
	fw := wm.NewFloatingWindow(string(remoteEditorOverlay), "", frame, w, h, wm.WithDecoration(true), wm.WithMovable(true), wm.WithResizable(true), wm.WithModal(true), wm.WithFocusable(true), wm.WithClosable(true), wm.WithClickOutside(wm.ClickOutsideIgnore))
	wm.CenterOnScreen(fw, m.width, m.height)
	m.overlayHost.Open(remoteEditorOverlay, fw, ui.ModalDialogPolicy(), func() {
		if s.editor == p {
			m.overlayHost.Close(remoteInstallOverlay)
			s.editor = nil
			if s.pairing != nil {
				s.pairing.Cancel()
				s.pairing = nil
			}
		}
		for job := range s.jobs {
			if job.editor == p {
				job.cancel()
			}
		}
	})
}
func (m *App) dirtyRemoteEditor() {
	if fw := m.overlayHost.Window(remoteEditorOverlay); fw != nil {
		if frame, ok := fw.Content.(*ui.WindowFrameWidget); ok {
			frame.Host().MarkLayout()
			frame.MarkContentDirty()
		}
	}
	m.forceFrame()
}

// HandleRemoteMessage returns true only for the manager's own message family.
// The host calls this before normal Update dispatch so queued results cannot be
// interpreted as chat input or applied to a replacement editor.
func (m *App) HandleRemoteMessage(msg tea.Msg) (bool, tea.Cmd) {
	s := m.remotes
	switch r := msg.(type) {
	case remoteRecordUseMsg:
		if s != nil && s.manager == r.manager {
			m.Feedback.NotifyFailure("Could not save the list of recent connections", r.err)
		}
		return true, nil
	case remotesscreen.ActionMsg:
		if s == nil || s.stopped || s.editor != r.Target {
			return true, nil
		}
		p := r.Target
		if r.Action == "cancel" {
			m.overlayHost.Close(remoteEditorOverlay)
			return true, nil
		}
		if r.Action == "open" {
			root, id := p.Root(), s.editorID
			if strings.TrimSpace(root) == "" {
				p.SetStatus("Enter the workspace path on the remote computer.")
				m.dirtyRemoteEditor()
				return true, nil
			}
			m.overlayHost.Close(remoteEditorOverlay)
			return true, m.switchRemoteBackend(id, root)
		}
		if s.install != nil {
			return true, nil
		}
		for job := range s.jobs {
			if job.editor == p {
				return true, nil
			}
		}
		id, manager := s.editorID, s.manager
		if r.Action == "remove" {
			if id == s.current {
				p.SetStatus("Switch to another connection before you remove this one.")
				m.dirtyRemoteEditor()
				return true, nil
			}
			p.SetBusy(true)
			m.dirtyRemoteEditor()
			return true, m.remoteJob("remove", id, p, func(ctx context.Context, r *remoteManagerResult) { r.err = manager.Remove(ctx, id) })
		}
		if r.Action == "match" || r.Action == "mismatch" {
			pairing := s.pairing
			if pairing == nil || !p.Pairing() {
				return true, nil
			}
			s.pairing = nil
			match := r.Action == "match"
			p.SetBusy(true)
			p.SetStatus("Waiting for the host owner to accept this device…")
			if !match {
				p.SetStatus("Stopping the pairing…")
			}
			m.dirtyRemoteEditor()
			draft, _ := p.Draft()
			return true, m.remoteJobFor("finish", id, p, remotePairingLimit, func(ctx context.Context, r *remoteManagerResult) {
				r.draft = draft
				r.status, r.err = pairing.Finish(ctx, match)
			})
		}
		draft, err := p.Draft()
		if err != nil {
			p.SetStatus(usertext.ReasonOr(err, "Could not check the connection settings"))
			m.dirtyRemoteEditor()
			return true, nil
		}
		action := r.Action
		if draft.Connection.Kind == remoteconn.KindWeb && draft.Connection.Fingerprint == "" {
			if action == "test" {
				p.SetStatus("Choose Pair & save to pair this device with the host first.")
				m.dirtyRemoteEditor()
				return true, nil
			}
			action = "pair"
		}
		p.SetBusy(true)
		p.SetStatus("Testing connection…")
		if action == "pair" {
			p.SetStatus("Asking the host to pair… On the host, Remote access must show Pair a device as open.")
		}
		m.dirtyRemoteEditor()
		return true, m.remoteJob(action, id, p, func(ctx context.Context, r *remoteManagerResult) {
			r.draft = draft
			switch action {
			case "save":
				r.status, r.err = manager.Save(ctx, draft)
			case "pair":
				r.pairing, r.err = manager.Pair(ctx, draft)
			default:
				r.status, r.err = manager.Test(ctx, draft.Connection)
			}
		})
	case remoteManagerResult:
		// A pairing that no editor shows must end, so the host's pairing
		// window does not wait for an answer nobody can give.
		adopted := false
		defer func() {
			if r.pairing != nil && !adopted {
				r.pairing.Cancel()
			}
		}()
		if r.state != nil {
			delete(r.state.jobs, r.job)
			if s != nil {
				delete(s.jobs, r.job)
			}
		}
		if s == nil || s != r.state || s.stopped {
			return true, nil
		}
		if r.owner != m.ws || r.generation != m.workspaces.switchGen.Load() {
			if r.action == "snapshot" && s.latest["snapshot:"] == r.sequence {
				s.loading = false
				m.refreshActivityList()
			}
			return true, nil
		}
		if s.latest[r.action+":"+r.id] != r.sequence {
			return true, nil
		}
		if r.editor != nil && s.editor != r.editor {
			return true, nil
		}
		if r.action == "snapshot" {
			s.loading = false
			s.loadError = ""
			if r.err == nil {
				s.snapshot = r.snapshot
				s.hosts = r.hosts
			} else {
				s.loadError = r.err.Error()
			}
			m.refreshActivityList()
			return true, nil
		}
		if r.action == "pair" {
			if r.editor != nil && s.editor == r.editor {
				r.editor.SetBusy(false)
				if r.err != nil {
					r.editor.SetStatus("Not paired. " + remoteSafeError(r.err))
				} else {
					s.pairing, adopted = r.pairing, true
					r.editor.ShowPairing(r.pairing.Emoji(), r.pairing.EmojiNames())
				}
				m.dirtyRemoteEditor()
			}
			return true, nil
		}
		if r.action == "finish" && r.editor != nil {
			r.editor.EndPairing()
		}
		if handled := m.offerRemoteInstall(r); handled {
			return true, nil
		}
		if r.action == "install" {
			return true, m.finishRemoteInstall(r)
		}
		if r.status.Notice != "" {
			s.notice = r.status.Notice
		}
		if r.err != nil {
			s.errors[r.id] = remoteSafeError(r.err)
			s.status[r.id] = shellport.RemoteStatus{State: "offline"}
		} else {
			delete(s.errors, r.id)
			s.status[r.id] = r.status
		}
		if r.editor != nil && s.editor == r.editor {
			r.editor.SetBusy(false)
			if r.err != nil {
				r.editor.SetStatus("Connection not saved. " + remoteSafeError(r.err))
			} else {
				r.editor.SetStatus("Connection test succeeded · " + remoteStatusText(r.status))
				if r.action == "save" || r.action == "finish" || r.action == "remove" {
					m.overlayHost.Close(remoteEditorOverlay)
				}
			}
			m.dirtyRemoteEditor()
		}
		m.refreshActivityList()
		if r.err == nil && (r.action == "save" || r.action == "finish" || r.action == "remove") {
			// A pre-mutation catalog may still be in flight. Cancel its exact
			// owner and supersede it before observing the just-saved inventory.
			for job := range s.jobs {
				if job.action == "snapshot" {
					job.cancel()
				}
			}
			s.loading = false
			return true, m.refreshRemotes()
		}
		return true, nil
	}
	return false, nil
}

func (m *App) switchRemoteBackend(id, root string) tea.Cmd {
	s := m.remotes
	if s == nil || s.manager == nil || s.stopped || m.asyncIOStopped.Load() {
		return nil
	}
	if id == s.current {
		return m.attachRemoteWorkspace(root, "")
	}
	if reason := m.settingsLeaveReason(); reason != "" {
		m.showOperationFailure("Could not switch connections", reason)
		return nil
	}
	m.workspaces.pruneRemotePreparations()
	if m.workspaces.switchIntent != nil || m.workspaces.attachPending {
		return nil
	}
	if _, ok := m.ws.(shellport.Connection); !ok {
		m.showOperationFailure("Backend could not be opened", "Open a workspace before you connect to another computer.")
		return nil
	}
	if m.editor.dirtyPromptPath != "" {
		m.showOperationFailure("Could not switch connections", "Finish the open editor prompt first.")
		return nil
	}
	if len(m.workspaces.switchPreparations) >= 4 {
		m.showOperationFailure("Could not switch connections", "Earlier connection attempts are still closing. Try again in a moment.")
		return nil
	}
	manager := s.manager
	m.workspaces.attachSequence++
	m.workspaces.switchIntent = &remoteWorkspaceSwitchIntent{owner: m.ws, sequence: m.workspaces.attachSequence, root: root, keepShared: map[*editor.Editor]workspaceSwitchEditorSeal{}, backendID: id, prepare: func(ctx context.Context) (shellport.Workspace, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return manager.Attach(ctx, id, root)
	}}
	m.workspaces.attachPending = true
	if m.rootHost != nil {
		m.rootHost.CancelPointerCapture()
	}
	return m.continueRemoteWorkspaceSwitch()
}

// Remote UI commands are drained once by App.Update. Opening a retained surface
// never starts I/O or sends synchronously through the workspace event bus.
func (s *settingsFeature) drainSurfaceCommands() tea.Cmd {
	cmds := s.surfaceCommands
	s.surfaceCommands = nil
	return tea.Batch(cmds...)
}
func (m *App) bindSettingsServices(body *settingsui.WorkspaceSettingsSurface) {
	switch body.Model().Page() {
	case settingsui.PageLanguageTools:
		m.bindCodeToolsSettings(body)
		return
	case "remote-access":
	default:
		return
	}
	admin, _ := m.ws.(shellport.RemoteAccessAdmin)
	authority, ok := m.ws.(shellport.LocalHostAuthority)
	local := ok && authority.LocalHost()
	if cmd := body.SetRemoteAccessAdmin(admin, local); cmd != nil {
		m.settings.surfaceCommands = append(m.settings.surfaceCommands, cmd)
	}
}
func (m *App) cancelRemoteSettings() {
	for _, body := range m.settings.pages {
		body.CancelSignIn()
		body.CancelCodeTools()
		body.CancelRemoteAccess()
	}
}
func (m *App) cancelRemoteEditor() {
	if m.overlayHost != nil {
		m.overlayHost.Close(remoteInstallOverlay)
		m.overlayHost.Close(remoteEditorOverlay)
	}
}
func (m *App) applyRemoteSettingsMessage(target *settingsui.Model, msg tea.Msg) tea.Cmd {
	body := m.settingsOwner(target)
	if body == nil {
		return nil
	}
	_, cmd := target.Update(msg)
	body.SetModel(target)
	m.markSettingsChanged(body)
	return cmd
}
