package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/remoteconn"
	"crude/core/shellport"
	"crude/tui/editor"
	"crude/tui/screens/activitylist"
	remotesscreen "crude/tui/screens/remotes"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/types/statuscenter"
	"crude/types/usertext"
)

// The Remote sidebar lists the computers that this one can work on. Adding one,
// and letting a device in, have a window of their own, or on a narrow screen the
// place of the list.
const (
	remotePageAdd  = "add"
	remotePagePair = "pair"

	remoteRemoveOverlay ui.OverlayID = "remote-remove"
	remoteGuideOverlay  ui.OverlayID = "remote-guide"
)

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
	jobs      map[*remoteManagerJob]struct{}
	cancel    context.CancelFunc
	stopped   bool
	notice    string
	open      string       // the page or window on screen, or ""
	guide     *remoteGuide // the window of open, or nil
	add       *remotesscreen.AddConnection
	// pairing is this computer's side of a pairing that waits for the
	// person to compare the emoji in add, for connection pairingID.
	pairing     shellport.RemotePairing
	pairingID   string
	pairingName string
	host        remoteHostState
	folders     *remoteFolderPicker
	// focus is the body control that takes the keyboard when it mounts.
	focus ui.ComponentID
}

type remoteManagerJob struct {
	cancel context.CancelFunc
	start  tea.Cmd
	done   chan struct{}
	action string
	// flow marks the jobs of the Add a connection form; stale is set when
	// the person stops the form, so a late answer changes nothing.
	flow, stale bool
}

type remoteManagerResult struct {
	owner      shellport.Workspace
	generation uint64
	state      *remoteManagerState
	sequence   uint64
	job        *remoteManagerJob
	action, id string
	snapshot   remoteconn.Snapshot
	status     shellport.RemoteStatus
	err        error
	pairing    shellport.RemotePairing
	folders    shellport.RemoteFolders
	start      string
	name       string
	matched    bool
	pinned     bool // the link named the computer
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
		m.endRemoteFlows(old)
		old.stopped = true
		for job := range old.jobs {
			job.cancel()
			retainedJobs[job] = struct{}{}
		}
	}
	if initialBackend == "" {
		initialBackend = remoteconn.Local
	}
	m.remotes = &remoteManagerState{manager: manager, current: initialBackend, status: map[string]shellport.RemoteStatus{}, errors: map[string]string{}, expanded: map[string]bool{},
		jobs: retainedJobs, latest: map[string]uint64{},
		add: remotesscreen.NewAddConnection(m.Theme, activitylist.PageID(remotePageAdd))}
	m.remotes.host.body = remotesscreen.NewPairDevice(m.Theme, activitylist.PageID(remotePagePair))
	m.syncLargeText()
}

// syncLargeText tells the pairing screens whether the terminal draws text at
// twice the size.
func (m *App) syncLargeText() {
	if s := m.remotes; s != nil && s.host.body != nil {
		s.add.SetLargeText(m.terminals.textSizing)
		s.host.body.SetLargeText(m.terminals.textSizing)
	}
	for _, body := range m.settings.pages {
		body.SetLargeText(m.terminals.textSizing)
	}
}

func (m *App) StopRemotes() {
	m.cancelRemoteSettings()
	s := m.remotes
	if s == nil {
		return
	}
	m.endRemoteFlows(s)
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

// endRemoteFlows ends what the inline forms started: the pairing, the
// host's long poll and the remote folder picker. A workspace switch and
// shutdown are boundaries for all of them.
func (m *App) endRemoteFlows(s *remoteManagerState) {
	s.stopFlows()
	if s.add != nil && s.add.Phase() != remotesscreen.AddIdle {
		s.add.SetPhase(remotesscreen.AddIdle, "", false)
	}
	if s.open == remotePagePair {
		s.open = ""
	}
	m.resetRemoteHost(s)
	if m.overlayHost != nil {
		m.overlayHost.Close(remoteGuideOverlay)
		m.overlayHost.Close(remoteRemoveOverlay)
	}
	m.releaseRemoteFolders()
}

// stopFlows cancels a pairing and what else the person waits for.
func (s *remoteManagerState) stopFlows() {
	if s.pairing != nil {
		s.pairing.Cancel()
		s.pairing = nil
	}
	for job := range s.jobs {
		if job.flow {
			job.stale = true
			job.cancel()
		}
	}
}

// leaveRemoteAdd ends the page Add a computer. No pairing goes on that the person
// cannot see. The link stays for the next time, unless it did its work.
func (m *App) leaveRemoteAdd() {
	s := m.remotes
	switch s.add.Phase() {
	case remotesscreen.AddIdle:
	case remotesscreen.AddDone:
		s.add.Reset()
	default:
		s.stopFlows()
		s.add.SetPhase(remotesscreen.AddIdle, "", false)
	}
}

func (m *App) remoteJob(action, id string, work func(context.Context, *remoteManagerResult)) tea.Cmd {
	return m.remoteJobFor(action, id, 40*time.Second, false, work)
}

// remoteJobFor runs work with its own limit. Finishing a pairing waits for
// the host owner's answer, which can take the whole pairing window.
func (m *App) remoteJobFor(action, id string, limit time.Duration, flow bool, work func(context.Context, *remoteManagerResult)) tea.Cmd {
	s := m.remotes
	if s == nil || s.stopped {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	job := &remoteManagerJob{cancel: cancel, done: make(chan struct{}), action: action, flow: flow}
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
			result = remoteManagerResult{owner: owner, generation: generation, state: s, sequence: sequence, job: job, action: action, id: id}
			if err := ctx.Err(); err != nil {
				result.err = err
			} else {
				work(ctx, &result)
				if ctx.Err() != nil && result.err == nil {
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
	return m.remoteJob("snapshot", "", func(ctx context.Context, r *remoteManagerResult) {
		r.snapshot, r.err = manager.Snapshot(ctx)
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

// remoteTestText is the result of a successful Test connection: the
// computer answered, and how fast when the round trip was measured.
func remoteTestText(name string, s shellport.RemoteStatus) string {
	if ms := s.RTT.Milliseconds(); ms > 0 {
		return fmt.Sprintf("%s answered in %d ms.", name, ms)
	}
	return name + " answered."
}

// remoteSafeError is the text of a connection failure. No connection
// result carries a secret: device identities stay in the manager.
func remoteSafeError(err error) string {
	return usertext.ReasonOr(err, "That computer did not answer. Make sure that it is on and that Crude runs there")
}

type remoteSidebarAction struct{ action, id, root string }

// remotePage is the page that covers the list of computers, or nil.
func (m *App) remotePage() *activitylist.Page {
	s := m.remotes
	if s == nil || s.manager == nil {
		return nil
	}
	m.syncRemoteHost(time.Now())
	switch {
	case m.activity.view != activityRemotes || s.guide != nil:
		return nil
	case s.open == remotePageAdd:
		return &activitylist.Page{Title: "Add a computer", Body: s.add}
	case s.open == remotePagePair:
		return &activitylist.Page{Title: "Use my phone", Body: s.host.body}
	}
	return nil
}

// remoteStarts are the ways to use Crude from more than one device.
func (m *App) remoteStarts() []activitylist.Start {
	if m.remotes == nil || m.remotes.manager == nil {
		return nil
	}
	return []activitylist.Start{
		{Icon: ui.AddIcon, Label: "Add a computer", Quiet: true},
		{Icon: ui.PhoneIcon, Label: "Use my phone"},
	}
}

// remoteHint says what Remote is for until there is another computer.
func (m *App) remoteHint() ui.EmptyState {
	if s := m.remotes; s == nil || s.manager == nil || len(s.snapshot.Connections) > 0 {
		return ui.EmptyState{}
	}
	return ui.EmptyState{Icon: ui.PhoneIcon, Title: "Crude on all your devices",
		Hint: "Work on another computer, or follow your chats from your phone."}
}

// openRemotePage shows a page of the Remote sidebar and gives it the keyboard:
// a pasted link goes straight into it.
func (m *App) openRemotePage(id string) {
	s := m.remotes
	if s == nil || s.manager == nil || m.activity.list == nil {
		return
	}
	m.setActivity(activityRemotes, true)
	s.open = id
	// The body mounts with the next frame's layout; the frame gives it the
	// keyboard then.
	s.focus = s.add.EnterFocus(false)
	if id == remotePagePair {
		s.focus = s.host.body.EnterFocus(false)
	}
	if !m.compactShell() {
		m.openRemoteGuide(id)
		m.refreshActivityList()
		return
	}
	m.refreshActivityList()
	m.setFocusTree()
	if m.rootHost == nil {
		return
	}
	m.rootHost.MarkLayout()
	m.applyRemoteFocus()
	m.rootHost.MarkComponentPaint(m.activity.list.ID())
}

// closeRemotePage goes back to the list of computers.
func (m *App) closeRemotePage() {
	s := m.remotes
	if s == nil || s.open == "" {
		return
	}
	if s.guide != nil {
		m.overlayHost.Close(remoteGuideOverlay) // its owner does the rest
		return
	}
	m.leaveRemoteAdd()
	s.open, s.focus = "", ""
	m.refreshActivityList()
	if m.rootHost != nil {
		m.rootHost.MarkLayout()
		if m.activity.view == activityRemotes {
			m.rootHost.Focus(activitylist.ListID)
		}
	}
}

// applyRemoteFocus gives the keyboard to the page that asked for it, once it is
// mounted.
func (m *App) applyRemoteFocus() ui.ComponentID {
	s := m.remotes
	if s == nil || s.focus == "" || m.rootHost == nil {
		return ""
	}
	if s.guide != nil {
		if s.guide.frame.Host().Focus(s.focus) {
			s.focus = ""
		}
		return ""
	}
	if m.activity.view != activityRemotes {
		return ""
	}
	if _, mounted := m.rootHost.ScreenRect(s.focus); !mounted || !m.rootHost.Focus(s.focus) {
		return ""
	}
	focus := s.focus
	s.focus = ""
	return focus
}

// remoteSwitching is the connection that a workspace switch is opening.
func (m *App) remoteSwitching() string {
	if intent := m.workspaces.switchIntent; intent != nil {
		return intent.backendID
	}
	return ""
}

// remoteConnectionItems are the computers, each with the folders that were open
// on it. The menu of a row has what one does with a connection.
func (m *App) remoteConnectionItems() []ui.ListItem {
	s := m.remotes
	if s == nil || s.manager == nil {
		return nil
	}
	nerd := m.rootHost.Tokens().NerdFont()
	var items []ui.ListItem
	if s.notice != "" {
		items = append(items, ui.ListItem{ID: "remote.notice", Label: s.notice, Disabled: true})
	}
	switching := m.remoteSwitching()
	appendComputer := func(c remoteconn.Connection) {
		id, here := c.ID, c.ID == remoteconn.Local
		status := s.status[id]
		if id == s.current {
			if link, ok := m.ws.(shellport.BackendLink); ok {
				status = link.BackendStatus()
			}
		}
		item := ui.ListItem{ID: "remote:" + id, Icon: remoteIcon(here).ForFont(nerd), Label: c.Name, Prose: true, Active: id == s.current,
			Payload: remoteSidebarAction{action: "expand", id: id}}
		place, reply := c.Destination(), ""
		if here {
			item.Label, place = "This computer", ""
		} else if ms := status.RTT.Milliseconds(); ms > 0 && status.State == "connected" {
			reply = fmt.Sprintf("answers in %d ms", ms)
		}
		unpaired := !here && c.NeedsPairing()
		switch {
		case id == switching, id == s.current && status.State == "reconnecting":
			item.Detail, item.DetailTone, item.Busy = ui.ActivityArc(0), agentProgressTone, true
		case id == s.current && status.State != "connected" && status.State != "", id != s.current && s.errors[id] != "":
			item.Detail, reply = "offline", ""
		case unpaired:
			item.Detail, item.DetailTone, reply = "pair again", ui.ColorWarning, ""
			item.Payload = remoteSidebarAction{action: "pair-again", id: id}
		}
		item.Tooltip = chatTooltip(item.Label, place, reply, s.errors[id])
		item.Foldable = !unpaired
		item.Folded = item.Foldable && !s.expanded[id]
		items = append(items, item)
		if unpaired || item.Folded {
			return
		}
		for _, recent := range s.snapshot.Recent[id] {
			if id == s.current && recent.Path == m.ws.RootPath() {
				continue
			}
			items = append(items, ui.ListItem{ID: "remote:" + id + ":open:" + recent.Path, Icon: ui.FolderIcon.ForFont(nerd), Label: lastPathName(recent.Path), Prose: true, Depth: 1,
				SearchText: recent.Path, Tooltip: recent.Path, Payload: remoteSidebarAction{action: "open", id: id, root: recent.Path}})
		}
		items = append(items, ui.ListItem{ID: "remote:" + id + ":folder", Icon: ui.AddIcon.ForFont(nerd), Label: "Open a folder…", Depth: 1, TreeLast: true,
			Payload: remoteSidebarAction{action: "folder", id: id}})
	}
	appendComputer(remoteconn.Connection{ID: remoteconn.Local})
	for _, c := range s.snapshot.Connections {
		appendComputer(c)
	}
	if m.phoneChrome() {
		// A phone shows only the first start as its button.
		items = append(items, ui.ListItem{ID: "remote.pair", Icon: ui.PhoneIcon.ForFont(nerd), Label: "Pair a device", Command: true,
			Payload: remoteSidebarAction{action: "pair-device"}})
	}
	if s.loadError != "" {
		items = append(items, ui.ListItem{ID: "remote.error", Label: "Could not refresh. " + s.loadError, Disabled: true})
	}
	return items
}

// remoteIcon is a screen for this computer and a server for another one.
func remoteIcon(here bool) ui.ActionIcon {
	if here {
		return ui.ComputerIcon
	}
	return ui.ServerIcon
}

// lastPathName is the folder at the end of a path of any computer.
func lastPathName(path string) string {
	trimmed := strings.TrimRight(path, `/\`)
	if name := trimmed[strings.LastIndexAny(trimmed, `/\`)+1:]; name != "" {
		return name
	}
	return path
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
		m.runDetachedAsyncCmd(m.handleRemoteSidebar(ui.ListItem{Payload: a}))
	}
}

func (m *App) remoteNavigationActions() ui.ContextMenuSection {
	unavailable := m.remotes == nil || m.remotes.manager == nil || m.remotes.stopped
	return ui.ContextMenuSection{SectionLabel: "Remote", Items: []ui.ContextMenuItem{
		m.withMenuIcon(ui.AddIcon, ui.ContextMenuItem{Label: "Add a computer", Disabled: unavailable, Action: func() { m.openRemotePage(remotePageAdd) }}),
		m.withMenuIcon(ui.PhoneIcon, ui.ContextMenuItem{Label: "Use my phone", Disabled: unavailable, Action: func() { m.openRemotePage(remotePagePair) }}),
		m.withMenuIcon(ui.RefreshIcon, ui.ContextMenuItem{Label: "Refresh", Disabled: unavailable || m.remotes.loading, Action: m.remoteMenuAction(remoteSidebarAction{action: "refresh"})}),
	}}
}

func (m *App) buildRemoteSidebarContextMenu(mouse tea.Mouse) *ui.ContextMenuState {
	if item, hit := m.activityItemAtMouse(mouse); hit {
		return m.sidebarItemMenu(item)
	}
	return m.remoteItemMenu(ui.ListItem{})
}

func (m *App) remoteItemMenu(item ui.ListItem) *ui.ContextMenuState {
	menu := &ui.ContextMenuState{Title: "Remote"}
	if a, ok := item.Payload.(remoteSidebarAction); ok && a.id != "" && m.remotes != nil {
		c, saved := m.remoteConnection(a.id)
		if saved || a.id == remoteconn.Local {
			menu.Title = c.Name
			if a.id == remoteconn.Local {
				menu.Title = "This computer"
			}
			section := ui.ContextMenuSection{}
			add := func(icon ui.ActionIcon, action, label, root string) {
				section.Items = append(section.Items, m.withMenuIcon(icon, ui.ContextMenuItem{Label: label, Danger: action == "remove", Action: m.remoteMenuAction(remoteSidebarAction{action: action, id: a.id, root: root})}))
			}
			unpaired := a.id != remoteconn.Local && c.NeedsPairing()
			switch {
			case unpaired:
				add(ui.ConnectIcon, "pair-again", "Pair again…", "")
			case a.action == "open" && a.root != "":
				add(ui.OpenFolderIcon, "open", "Open "+a.root, a.root)
				add(ui.FolderIcon, "folder", "Open a folder…", "")
			default:
				add(ui.FolderIcon, "folder", "Open a folder…", "")
			}
			if a.id != remoteconn.Local && !unpaired {
				if m.remotes.current == a.id {
					add(ui.CloseIcon, "disconnect", "Disconnect", "")
				}
				add(ui.RefreshIcon, "test", "Test the connection", "")
			}
			if a.id != remoteconn.Local && m.remotes.current != a.id {
				add(ui.TrashIcon, "remove", "Remove…", "")
			}
			menu.Sections = append(menu.Sections, section)
			return menu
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
	case "open":
		return m.switchRemoteBackend(a.id, a.root)
	case "folder":
		if a.id == s.current {
			m.openFolderPicker()
			return nil
		}
		return m.openRemoteFolders(a.id)
	case "disconnect":
		if recent := s.snapshot.Recent[remoteconn.Local]; len(recent) > 0 {
			return m.switchRemoteBackend(remoteconn.Local, recent[0].Path)
		}
		return m.openRemoteFolders(remoteconn.Local)
	case "pair-device":
		m.openRemotePage(remotePagePair)
	case "pair-again":
		if c, ok := m.remoteConnection(a.id); ok && c.NeedsPairing() && s.add.Phase() == remotesscreen.AddIdle {
			s.add.SetTarget(c)
			m.openRemotePage(remotePageAdd)
		}
	case "remove":
		if c, ok := m.remoteConnection(a.id); ok && a.id != s.current {
			m.confirmRemoteRemoval(c)
		}
	case "test":
		if _, ok := m.remoteConnection(a.id); ok {
			manager, id := s.manager, a.id
			return m.remoteJob("test", id, func(ctx context.Context, r *remoteManagerResult) {
				r.status, r.err = manager.Test(ctx, id)
			})
		}
	}
	return nil
}

// confirmRemoteRemoval asks before this computer forgets a connection.
func (m *App) confirmRemoteRemoval(c remoteconn.Connection) {
	s, owner, generation := m.remotes, m.ws, m.workspaces.switchGen.Load()
	detail := "This computer forgets the address and its identity for that computer. Its workspaces stay on it."
	if !c.NeedsPairing() {
		detail += " To stop this device from connecting, remove it on that computer too."
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title:    "Remove connection",
		Question: fmt.Sprintf("Remove %s from this computer?", c.Name),
		Detail:   detail,
		Severity: ui.ConfirmPromptDanger,
		Buttons: []ui.ConfirmButtonSpec{
			{Label: "Remove", ActionID: ui.ConfirmActionDiscard},
			{Label: "Cancel", ActionID: ui.ConfirmActionCancel},
		},
		FocusedIndex: 1,
		Width:        64,
	})
	m.openOneShotConfirm(remoteRemoveOverlay, frame, func(index int) tea.Cmd {
		if index != 0 || m.remotes != s || s.stopped || m.ws != owner || m.workspaces.switchGen.Load() != generation || c.ID == s.current {
			return nil
		}
		manager, id := s.manager, c.ID
		return m.remoteJob("remove", id, func(ctx context.Context, r *remoteManagerResult) { r.err = manager.Remove(ctx, id) })
	})
}

// HandleRemoteMessage returns true only for the manager's own message family.
// The host calls this before normal Update dispatch so queued results cannot be
// interpreted as chat input or applied to a replaced form.
func (m *App) HandleRemoteMessage(msg tea.Msg) (bool, tea.Cmd) {
	s := m.remotes
	switch r := msg.(type) {
	case remoteRecordUseMsg:
		if s != nil && s.manager == r.manager {
			m.Feedback.NotifyFailure("Could not save the list of recent connections", r.err)
		}
		return true, nil
	case remotesscreen.AddMsg:
		if s == nil || s.stopped || s.add != r.Target || s.open != remotePageAdd {
			return true, nil
		}
		return true, m.handleRemoteAdd(r.Action)
	case remotesscreen.GuideClosedMsg:
		if s != nil && s.guide != nil && s.guide.screen == r.Target {
			m.closeRemotePage()
		}
		return true, nil
	case remotesscreen.PairMsg:
		if s == nil || s.stopped || s.host.body != r.Target {
			return true, nil
		}
		return true, m.handleRemoteHostAction(r)
	case remoteHostResultMsg:
		return true, m.applyRemoteHostResult(r)
	case remoteHostWatchMsg:
		return true, m.applyRemoteHostWatch(r)
	case remoteManagerResult:
		return true, m.applyRemoteResult(r)
	}
	return false, nil
}

// handleRemoteAdd runs one decision of the Add a connection form.
func (m *App) handleRemoteAdd(action string) tea.Cmd {
	defer m.markRemoteGuide()
	s := m.remotes
	add, manager := s.add, s.manager
	switch action {
	case remotesscreen.ActionPair:
		if add.Phase() != remotesscreen.AddIdle {
			return nil
		}
		address, pin, err := remoteconn.ParseWebAddress(add.Link())
		if err != nil {
			add.SetPhase(remotesscreen.AddIdle, remoteLinkProblem(add.Link()), true)
			m.refreshActivityList()
			return nil
		}
		c := add.Target()
		if c.ID == "" {
			c = remoteconn.Connection{ID: fmt.Sprintf("connection-%d", time.Now().UnixNano()), Name: remoteconn.UniqueName(s.snapshot.Connections, remotesscreen.ConnectionName(address))}
		}
		c.URL, c.Fingerprint = address, ""
		draft := shellport.RemoteConnectionDraft{Connection: c, Pin: pin, AllowFileFallback: add.AllowFileFallback(), NameByAddress: add.Target().ID == ""}
		host := address
		if u, err := url.Parse(address); err == nil {
			host = u.Host
		}
		add.SetPhase(remotesscreen.AddConnecting, "Connecting to "+host+"…", false)
		m.refreshActivityList()
		return m.remoteJobFor("pair", c.ID, remotePairingLimit, true, func(ctx context.Context, r *remoteManagerResult) {
			r.name, r.pinned = c.Name, pin != ""
			r.pairing, r.err = manager.Pair(ctx, draft)
		})
	case remotesscreen.ActionFolder, remotesscreen.ActionClose:
		if add.Phase() != remotesscreen.AddDone {
			return nil
		}
		add.Reset()
		m.closeRemotePage()
		if action == remotesscreen.ActionFolder {
			return m.openRemoteFolders(s.pairingID)
		}
	case remotesscreen.ActionMatch, remotesscreen.ActionMismatch:
		if s.pairing == nil || add.Phase() != remotesscreen.AddComparing {
			return nil
		}
		match, status := action == remotesscreen.ActionMatch, ""
		if !match {
			status = "Stopping the pairing…"
		}
		add.SetPhase(remotesscreen.AddWaiting, status, false)
		m.refreshActivityList()
		return m.finishRemotePairing(match)
	case remotesscreen.ActionCancel:
		s.stopFlows()
		if add.Phase() == remotesscreen.AddIdle {
			add.Reset()
		} else {
			add.SetPhase(remotesscreen.AddIdle, "Pairing stopped. Nothing was saved.", false)
		}
		m.refreshActivityList()
	}
	return nil
}

// remoteLinkProblem says how to get a link that works.
func remoteLinkProblem(link string) string {
	if link == "" {
		return "Paste the pairing link from the other computer."
	}
	return "This is not a pairing link. On the other computer, choose Copy link."
}

// finishRemotePairing gives this side's answer and waits for the owner of the
// other computer.
func (m *App) finishRemotePairing(match bool) tea.Cmd {
	s := m.remotes
	pairing, id := s.pairing, s.pairingID
	s.pairing = nil
	return m.remoteJobFor("finish", id, remotePairingLimit, true, func(ctx context.Context, r *remoteManagerResult) {
		r.matched = match
		r.status, r.err = pairing.Finish(ctx, match)
	})
}

func (m *App) applyRemoteResult(r remoteManagerResult) tea.Cmd {
	s := m.remotes
	// A pairing that no form shows must end, so the host's pairing window
	// does not wait for an answer nobody can give.
	adopted := false
	defer func() {
		if r.pairing != nil && !adopted {
			r.pairing.Cancel()
		}
		if r.folders != nil && (s == nil || s.folders == nil || s.folders.folders != r.folders) {
			folders := r.folders
			m.runDetachedAsyncCmd(func() tea.Msg { _ = folders.Close(); return nil })
		}
	}()
	if r.state != nil {
		delete(r.state.jobs, r.job)
	}
	if s == nil || s != r.state || s.stopped {
		return nil
	}
	if r.owner != m.ws || r.generation != m.workspaces.switchGen.Load() {
		if r.action == "snapshot" && s.latest["snapshot:"] == r.sequence {
			s.loading = false
			m.refreshActivityList()
		}
		return nil
	}
	if s.latest[r.action+":"+r.id] != r.sequence {
		return nil
	}
	if r.job != nil && r.job.stale {
		// The form stopped this work. A pairing that finished anyway saved
		// its connection, so the list reads it again.
		if r.action == "finish" && r.err == nil {
			return m.afterRemoteMutation()
		}
		return nil
	}
	if r.action == "pair" || r.action == "finish" {
		defer m.markRemoteGuide()
	}
	switch r.action {
	case "snapshot":
		s.loading = false
		s.loadError = ""
		if r.err == nil {
			s.snapshot = r.snapshot
		} else {
			s.loadError = remoteSafeError(r.err)
		}
		m.refreshActivityList()
		return nil
	case "pair":
		switch {
		case errors.Is(r.err, shellport.ErrRemoteIdentityStorage):
			s.add.OfferFileFallback()
			s.add.SetPhase(remotesscreen.AddIdle, "The keychain cannot save this device. Turn on Use a private file to save its identity here.", true)
		case errors.Is(r.err, context.Canceled):
		case r.err != nil:
			s.add.SetPhase(remotesscreen.AddIdle, "Not paired. "+remoteSafeError(r.err), true)
		default:
			s.pairing, s.pairingID, s.pairingName, adopted = r.pairing, r.id, r.name, true
			s.add.ShowComparison(r.pairing.Emoji(), r.pairing.EmojiNames(), !r.pinned)
			if r.pinned {
				// The link named the computer and the handshake proved it.
				// Only the owner still compares, on that computer.
				m.refreshActivityList()
				return m.finishRemotePairing(true)
			}
		}
		m.refreshActivityList()
		return nil
	case "finish":
		if r.err != nil {
			if !errors.Is(r.err, context.Canceled) {
				// Refusing a code that did not match is the person's choice.
				s.add.SetPhase(remotesscreen.AddIdle, remoteSafeError(r.err), r.matched)
			}
			m.refreshActivityList()
			return nil
		}
		// The new computer shows its folders, ready to open one.
		s.add.ShowDone(firstNonempty(r.status.Name, s.pairingName, "the computer"))
		if s.open == remotePageAdd {
			s.focus = s.add.EnterFocus(false)
		} else {
			s.add.Reset()
		}
		s.expanded[r.id] = r.id != ""
		if r.status.Notice != "" {
			s.notice = r.status.Notice
		}
		return m.afterRemoteMutation()
	case "folders":
		if r.err != nil {
			m.presentOperationIssuePrompt(operationIssuePrompt{
				OperationIssue: statuscenter.OperationIssue{Title: "Could not open folders on " + r.name, Summary: usertext.Sentence(remoteSafeError(r.err))},
				action:         operationIssueAction{label: "Try again", run: func() tea.Cmd { return m.openRemoteFolders(r.id) }},
			}, "")
			return nil
		}
		m.openRemoteFolderPicker(&remoteFolderPicker{id: r.id, name: r.name, folders: r.folders}, r.start)
		return nil
	}
	if r.status.Notice != "" {
		s.notice = r.status.Notice
	}
	if r.err != nil {
		s.errors[r.id] = remoteSafeError(r.err)
		s.status[r.id] = shellport.RemoteStatus{State: "offline"}
		if r.action == "test" || r.action == "remove" {
			m.showOperationFailure(map[string]string{"test": "Connection test failed", "remove": "Could not remove the connection"}[r.action], remoteSafeError(r.err))
		}
	} else {
		delete(s.errors, r.id)
		s.status[r.id] = r.status
		if c, ok := m.remoteConnection(r.id); ok && r.action == "test" {
			m.Feedback.NotifyInfo(remoteTestText(c.Name, r.status))
		}
	}
	m.refreshActivityList()
	if r.err == nil && r.action == "remove" {
		return m.afterRemoteMutation()
	}
	return nil
}

// afterRemoteMutation reads the saved connections again. A catalog read
// that started before the change cannot overwrite it.
func (m *App) afterRemoteMutation() tea.Cmd {
	s := m.remotes
	for job := range s.jobs {
		if job.action == "snapshot" {
			job.cancel()
		}
	}
	s.loading = false
	m.refreshActivityList()
	return m.refreshRemotes()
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
	m.refreshActivityList()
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
	case settingsui.PageRemoteAccess:
	default:
		return
	}
	body.SetLargeText(m.terminals.textSizing)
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

// cancelRemoteFlows is the workspace-switch boundary of the Remotes forms.
func (m *App) cancelRemoteFlows() {
	if s := m.remotes; s != nil {
		m.endRemoteFlows(s)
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
