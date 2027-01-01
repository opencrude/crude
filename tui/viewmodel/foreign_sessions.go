package viewmodel

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/agent/sessionimport"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/types/usertext"
	"crude/workspace"
	"crude/workspace/projectstore"
)

// Claude Code, Codex and other agents keep their sessions in files of their
// own. The ones of this folder stand among the earlier agents, each with the
// logo of its agent, and open like any other: Crude saves the conversation as
// a chat and goes on with it. Their files stay as they are.

const (
	// sidebarItemForeignPrefix keys a session that another agent keeps.
	sidebarItemForeignPrefix = "foreign:"
	foreignSessionRows       = 500
	foreignSessionsEvery     = 45 * time.Second
)

// foreignSessions is this shell's copy of the core's index for one folder.
type foreignSessions struct {
	owner      shellport.Workspace
	generation uint64
	entries    []sessionimport.Entry // newest first, saved ones too
	revision   uint64
	read       bool // the index was read once
	fresh      bool // the agents' files were looked at once
	busy       bool
	next       time.Time
}

type foreignSessionsMsg struct {
	owner      shellport.Workspace
	generation uint64
	entries    []sessionimport.Entry
	refreshed  bool
	err        error
}

// foreignSessionsTick reads the index at once and then looks for changes in the
// agents' files, while a person works here.
func (m *App) foreignSessionsTick(now time.Time) tea.Cmd {
	state := &m.agents.foreign
	if generation := m.workspaces.switchGen.Load(); state.owner != m.ws || state.generation != generation {
		*state = foreignSessions{owner: m.ws, generation: generation, revision: state.revision + 1}
	}
	port, ok := m.ws.(shellport.HistoryPickup)
	if !ok || state.busy || now.Before(state.next) || m.workspaces.attachPending || m.ws.RootPath() == "" ||
		state.fresh && now.Sub(m.LastInteractionTime) > 2*foreignSessionsEvery {
		return nil
	}
	state.busy = true
	msg := foreignSessionsMsg{owner: m.ws, generation: state.generation, refreshed: state.read}
	query := sessionimport.Query{Workspace: m.ws.RootPath(), Limit: foreignSessionRows}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		if msg.refreshed {
			if _, msg.err = port.HistoryRefresh(ctx); msg.err != nil {
				return msg
			}
		}
		page, err := port.HistoryBrowse(ctx, query)
		msg.entries, msg.err = page.Entries, err
		return msg
	})
}

func (m *App) applyForeignSessions(msg foreignSessionsMsg) {
	state := &m.agents.foreign
	if msg.owner != state.owner || msg.generation != state.generation {
		return
	}
	state.busy = false
	state.next = time.Now().Add(foreignSessionsEvery)
	if !msg.refreshed {
		state.next = time.Time{} // the index can be old: look at the files now
	}
	state.read = true
	if msg.err != nil {
		return // the rows that it had stay; the next look tries again
	}
	same := slices.EqualFunc(state.entries, msg.entries, func(a, b sessionimport.Entry) bool {
		return a.Locator == b.Locator && a.Source == b.Source && a.Title == b.Title && a.Parent == b.Parent && a.Updated.Equal(b.Updated) && a.Imported == b.Imported && len(a.Programs) == len(b.Programs)
	})
	state.entries = msg.entries
	if !same {
		state.revision++
	}
	if msg.refreshed && !state.fresh {
		state.fresh = true
		if m.launcher.screen != nil {
			m.refreshLauncherAsync(m.ws.RootPath()) // it lists the folders of other agents too
		}
	}
}

// earlierAgent is one of the earlier agents: a saved chat of Crude, or a
// session that another agent keeps.
type earlierAgent struct {
	meta  *sessiondb.SessionMeta
	entry *sessionimport.Entry
	below *foreignFamilies // of an entry
}

// foreignFamilies are the subagent sessions of other programs by the session
// that started them. A subagent is no chat of its own.
type foreignFamilies struct {
	entries []sessionimport.Entry
	below   map[string][]int
}

func foreignKey(source, id string) string { return source + "\x00" + id }

// foreignChats splits sessions into chats and the subagents below them. A
// subagent whose chat is not here stands alone.
func foreignChats(entries []sessionimport.Entry) (chats []*sessionimport.Entry, families *foreignFamilies) {
	families = &foreignFamilies{entries: entries}
	known := make(map[string]bool, len(entries))
	for i := range entries {
		known[foreignKey(entries[i].Source, entries[i].ID)] = true
	}
	for i := range entries {
		entry := &entries[i]
		if parent := foreignKey(entry.Source, entry.Parent); entry.Parent != "" && entry.Parent != entry.ID && known[parent] {
			if families.below == nil {
				families.below = make(map[string][]int)
			}
			families.below[parent] = append(families.below[parent], i)
		} else if entry.Imported == "" {
			chats = append(chats, entry)
		}
	}
	return chats, families
}

func (f *foreignFamilies) of(entry *sessionimport.Entry) []int {
	return f.below[foreignKey(entry.Source, entry.ID)]
}

func hasChatHistory(meta *sessiondb.SessionMeta) bool {
	return meta.TurnCount > 0 || meta.MessageCount > 0 || strings.TrimSpace(meta.FirstPrompt.String) != ""
}

// earlierAgents lists the agents that are not open, the one used last first.
func (m *App) earlierAgents() []earlierAgent {
	m.refreshWorkspaceSessions(false)
	open := m.ws.SessionsByID()
	saved, entries := m.workspaces.sessions.sessions, m.agents.foreign.entries
	if m.agents.foreign.owner != m.ws {
		entries = nil
	}
	list := make([]earlierAgent, 0, len(saved)+len(entries))
	chats, families := foreignChats(entries)
	for _, entry := range chats {
		list = append(list, earlierAgent{entry: entry, below: families})
	}
	foreign := len(list)
	for i := range saved {
		meta := &saved[i]
		if open[meta.ID] == nil && hasChatHistory(meta) {
			list = append(list, earlierAgent{meta: meta})
		}
	}
	if foreign > 0 {
		slices.SortStableFunc(list, func(a, b earlierAgent) int { return b.used().Compare(a.used()) })
	}
	return list
}

func (a earlierAgent) used() time.Time {
	if a.entry != nil {
		return a.entry.Updated
	}
	return time.Unix(0, max(a.meta.LastUsedAt, a.meta.CreatedAt))
}

// foreignSessionItem is the row of a session that another agent keeps. The logo
// says whose it is.
func (m *App) foreignSessionItem(entry sessionimport.Entry, now time.Time) ui.ListItem {
	source := historySourceName(entry.Source)
	title := firstNonempty(taskTitle(entry.Title), "Untitled chat")
	item := ui.ListItem{
		ID: sidebarItemForeignPrefix + entry.Source + "\x00" + entry.Locator, Label: title, Prose: true, Icon: m.sourceLogo(entry.Source), IconMark: m.elsewhereMark(),
		SearchText: source + " " + entry.ID, Payload: entry,
	}
	folder := ""
	if entry.Workspace != "" && !samePath(entry.Workspace, m.ws.RootPath()) {
		folder = ui.ShortPath(entry.Workspace)
	}
	item.Tooltip = chatTooltip(title, "From "+source, usedAgo(entry.Updated, now), folder)
	return item
}

// elsewhereMark is the small arrow at the logo of a chat that began in another
// program.
func (m *App) elsewhereMark() string { return ui.ElsewhereMark.ForFont(m.rootHost.Tokens().NerdFont()) }

// foreignRows is a chat of another program with the subagents that it started.
func (m *App) foreignRows(chat earlierAgent, now time.Time, searching bool) []ui.ListItem {
	var items []ui.ListItem
	var add func(entry *sessionimport.Entry, depth int, last bool)
	add = func(entry *sessionimport.Entry, depth int, last bool) {
		item, below := m.foreignSessionItem(*entry, now), chat.below.of(entry)
		item.Depth, item.TreeLast = depth, last
		item.Foldable = len(below) > 0 && !searching
		item.Folded = item.Foldable && !m.agents.openFamilies[item.ID]
		if item.Folded {
			item.Trailing = ui.RowBadges{strconv.Itoa(len(below))}
		}
		items = append(items, item)
		if item.Folded || depth == foreignDepth {
			return
		}
		for i, child := range below {
			add(&chat.below.entries[child], depth+1, i == len(below)-1)
		}
	}
	add(chat.entry, 0, false)
	return items
}

// foreignDepth ends a family whose sessions name each other as parents.
const foreignDepth = 8

func (m *App) foreignMenuItem(entry sessionimport.Entry, now time.Time, fence func(func()) func()) ui.ContextMenuItem {
	return chatMenuItem(m.foreignSessionItem(entry, now), fence(func() { m.runDetachedAsyncCmd(m.openForeignSession(entry)) }))
}

// sourceOf is the agent whose sessions an agent program writes, when Crude can
// read them from their files.
func sourceOf(account provider.Account) (sessionimport.Source, bool) {
	name := strings.TrimPrefix(settingsui.AccountAgent(account), "acp-")
	for _, source := range sessionimport.Sources() {
		if slices.Contains(source.Agents, name) {
			return source, true
		}
	}
	return sessionimport.Source{}, false
}

// olderSessionsItem lists the sessions that an agent program keeps for this
// folder. Crude starts the program for them only when it cannot read its files.
func (m *App) olderSessionsItem(id string, fence func(func()) func()) ui.ContextMenuItem {
	account := m.ws.AllAccounts()[id]
	item := m.withMenuIcon(ui.HistoryIcon, ui.ContextMenuItem{Label: "Older sessions"})
	source, readable := sourceOf(account)
	if !readable {
		item.Action = fence(func() { m.runDetachedAsyncCmd(m.listAgentSessions(account)) })
		return item
	}
	item.Submenu = m.sourceSessionsMenu(source, "Older sessions", fence)
	return item
}

// sourceSessionsMenu lists the chats that one program keeps for this folder.
func (m *App) sourceSessionsMenu(source sessionimport.Source, title string, fence func(func()) func()) *ui.ContextMenuState {
	return &ui.ContextMenuState{Title: title, SearchPlaceholder: "Find a session", Lazy: true, Prepare: func(menu *ui.ContextMenuState) {
		var items []ui.ContextMenuItem
		now := time.Now()
		chats, _ := foreignChats(m.agents.foreign.entries)
		for _, entry := range chats {
			if entry.Source == source.ID {
				items = append(items, m.foreignMenuItem(*entry, now, fence))
			}
		}
		if len(items) == 0 {
			items = append(items, ui.ContextMenuItem{Label: "No sessions in this folder", Disabled: true})
		}
		menu.Sections = []ui.ContextMenuSection{{SectionLabel: source.Name, Searchable: true, Items: items}}
	}}
}

// programSessionItems is the menu of every program that can have chats for this
// folder. Crude reads the files of most of them, so their chats are in the list
// already and the menu says how many; it asks the others when the person
// chooses them.
func (m *App) programSessionItems(fence func(func()) func()) []ui.ContextMenuItem {
	counts := map[string]int{}
	if m.agents.foreign.owner == m.ws {
		chats, _ := foreignChats(m.agents.foreign.entries)
		for _, entry := range chats {
			counts[entry.Source]++
		}
	}
	var listed, asked []ui.ContextMenuItem
	programs := map[string]bool{}
	for _, agent := range m.programs() {
		if source, readable := sourceOf(m.ws.AllAccounts()[agent.ID]); readable {
			programs[source.ID] = true
			continue
		}
		item := m.olderSessionsItem(agent.ID, fence)
		item.Label, item.Mark = agent.Name, m.rootHost.Tokens().AgentLogo(agent.Provider)
		asked = append(asked, item)
	}
	for _, source := range sessionimport.Sources() {
		count := counts[source.ID]
		if count == 0 && !programs[source.ID] {
			continue
		}
		item := ui.ContextMenuItem{Label: source.Name, Mark: m.sourceLogo(source.ID), Detail: strconv.Itoa(count), Submenu: m.sourceSessionsMenu(source, source.Name, fence)}
		if count == 0 {
			item.Detail, item.Submenu, item.Disabled = "None here", nil, true
		}
		listed = append(listed, item)
	}
	if len(listed)+len(asked) == 0 {
		return nil
	}
	menu := &ui.ContextMenuState{Title: otherProgramsLabel}
	if len(listed) > 0 {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{SectionLabel: "In your chats", Items: listed})
	}
	if len(asked) > 0 {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{SectionLabel: "Ask the program", Items: asked})
	}
	menu.Build()
	return []ui.ContextMenuItem{m.withMenuIcon(ui.HistoryIcon, ui.ContextMenuItem{Label: otherProgramsLabel, Submenu: menu})}
}

const otherProgramsLabel = "Chats from other programs"

// sourceLogo is the logo of the agent that keeps a session, or the robot.
func (m *App) sourceLogo(source string) string {
	tokens := m.rootHost.Tokens()
	if info, ok := sessionimport.SourceByID(source); ok {
		for _, agent := range info.Agents {
			if logo := tokens.AgentLogo(agent); logo != "" {
				return logo
			}
		}
	}
	return ui.AgentIcon.ForFont(tokens.NerdFont())
}

func historySourceName(source string) string {
	if info, ok := sessionimport.SourceByID(source); ok {
		return info.Name
	}
	return source
}

// samePath compares two paths of the core's computer, which can be another one
// than this window's. A path with a drive letter ignores the case.
func samePath(a, b string) bool {
	a, b = strings.TrimRight(a, `/\`), strings.TrimRight(b, `/\`)
	return a == b || len(a) > 1 && a[1] == ':' && strings.EqualFold(a, b)
}

// foreignFolders is the most folders of other agents that stand among the
// workspaces.
const foreignFolders = 5

// withForeignFolders adds the folders where only other agents worked lately, so
// that a person can open one and go on there. They have no ID: Crude keeps
// nothing for them yet.
func withForeignFolders(ctx context.Context, port shellport.HistoryIndex, infos []projectstore.Info) []projectstore.Info {
	page, err := port.HistoryFolders(ctx, sessionimport.Query{Limit: 10 * foreignFolders})
	if err != nil {
		return infos // the workspaces of Crude are complete without them
	}
	added, since := 0, time.Now().AddDate(0, -1, 0)
	for _, folder := range page.Folders {
		if added == foreignFolders || folder.Updated.Before(since) {
			break
		}
		if !folder.Missing && !slices.ContainsFunc(infos, func(info projectstore.Info) bool { return samePath(info.ProjectDir, folder.Path) }) {
			infos = append(infos, projectstore.Info{ProjectDir: folder.Path, SessionCount: folder.Count, LastAccessed: folder.Updated.UnixNano()})
			added++
		}
	}
	slices.SortStableFunc(infos, func(a, b projectstore.Info) int { return cmp.Compare(b.LastAccessed, a.LastAccessed) })
	return infos
}

// openForeignSession opens a session that another agent keeps as a chat of
// Crude, which is ready to go on.
func (m *App) openForeignSession(entry sessionimport.Entry) tea.Cmd {
	var destination paneMenuOwner
	if m.emptyPaneActive() && m.ensureMainPanes().group(m.Win.ActiveGroup()).restore != nil {
		destination = m.paneOwner(0, m.Win.ActiveGroup())
	}
	if busy, kept := m.sessionLifecycleBusy(func() tea.Cmd { return m.openForeignSession(entry) }); busy {
		if !kept {
			m.Feedback.NotifyInfo("A session is already starting. Wait until it opens.")
		}
		return nil
	}
	if entry.Imported != "" {
		return m.sessionCommand(remoteSessionReadyMsg{sessionID: entry.Imported, destination: destination})
	}
	return m.sessionCommand(remoteSessionReadyMsg{foreign: &entry, destination: destination})
}

// pickUpSession saves the newest state of another agent's session and returns
// the chat of Crude that holds it. The agent can write to the session at the
// same time, so a session that changed on the way is found and read again.
func pickUpSession(ctx context.Context, owner shellport.Workspace, entry sessionimport.Entry) (string, error) {
	port, ok := owner.(shellport.HistoryPickup)
	if !ok {
		return "", usertext.InputError("This window cannot read the sessions of other agents.")
	}
	for attempt := 0; ; attempt++ {
		opened, err := port.HistoryLatest(ctx, entry)
		if err == nil {
			var saved workspace.HistorySaved
			if saved, err = port.HistorySave(ctx, workspace.HistorySaveRequest{Entry: opened.Entry, Version: opened.Version}); err == nil {
				return saved.SessionID, nil
			}
		}
		if attempt == 2 || !sourceChanged(err) {
			return "", err
		}
		if _, err := port.HistoryRefresh(ctx); err != nil {
			return "", err
		}
		page, err := port.HistoryBrowse(ctx, sessionimport.Query{Sources: []string{entry.Source}, Text: entry.ID, Limit: foreignSessionRows})
		if err != nil {
			return "", err
		}
		for _, now := range page.Entries {
			if now.Locator == entry.Locator && now.Store == entry.Store {
				entry = now
			}
		}
	}
}

// sourceChanged reports that the other agent wrote to the session meanwhile.
func sourceChanged(err error) bool {
	var fault *coreprotocol.Fault
	return errors.Is(err, sessionimport.ErrSourceChanged) || errors.As(err, &fault) && fault.Code == "history_source_changed"
}

// notePickedUp moves the row of a session to the chat that holds it now.
func (state *foreignSessions) notePickedUp(entry sessionimport.Entry, sessionID string) {
	for i := range state.entries {
		if state.entries[i].Source == entry.Source && state.entries[i].Locator == entry.Locator {
			state.entries = slices.Clone(state.entries)
			state.entries[i].Imported = sessionID
			state.revision++
			state.next = time.Time{}
			return
		}
	}
}

// foreignSessionMenu is the context menu of a session that another agent keeps.
func (m *App) foreignSessionMenu(item ui.ListItem, entry sessionimport.Entry) *ui.ContextMenuState {
	fence := m.agentMenuFence(0)
	return &ui.ContextMenuState{Title: item.Label, Sections: []ui.ContextMenuSection{
		{SectionLabel: historySourceName(entry.Source), Items: []ui.ContextMenuItem{
			{Label: "Open chat", Mark: m.menuMark(m.rootHost.Tokens().ChatIcon()), Action: fence(func() { m.runDetachedAsyncCmd(m.openForeignSession(entry)) })},
			{Label: "Copy title", Mark: m.menuMark(ui.CopyIcon), Action: func() { m.copyToClipboard(item.Label) }},
			{Label: "Copy session ID", Mark: m.menuMark(ui.CopyIcon), Action: func() { m.copyToClipboard(entry.ID) }},
		}},
		m.agentViewActions(),
	}}
}

// pickedUpFrom is the session of another agent that a chat came from.
func (m *App) pickedUpFrom(sessionID string) (sessionimport.Entry, bool) {
	for _, entry := range m.agents.foreign.entries {
		if sessionID != "" && entry.Imported == sessionID {
			return entry, true
		}
	}
	return sessionimport.Entry{}, false
}

// ownProgramItems let a chat that came from another agent go on in that agent's
// own session, on each account that can run it. Crude still shows the chat, asks
// for permissions and keeps the history.
func (c *agentHeaderMenu) ownProgramItems(m *App) []ui.ContextMenuItem {
	port, can := m.ws.(shellport.HistoryContinuation)
	entry, ok := m.pickedUpFrom(c.owner.SessionID)
	if !can || !ok || c.node.Parent != nil {
		return nil
	}
	name, accounts := historySourceName(entry.Source), m.ws.AllAccounts()
	var items []ui.ContextMenuItem
	for _, program := range entry.Programs {
		if _, known := accounts[program.AccountID]; !known {
			continue
		}
		item := ui.ContextMenuItem{ID: "own/" + program.AccountID, Label: m.ws.AccountName(program.AccountID), Mark: m.sourceLogo(entry.Source),
			Detail: "Its own session", SearchText: name, Checked: program.AccountID == c.identity.AccountID,
			Action: func() {
				if c.current(m) {
					m.menus.command = m.continueInOwnProgram(port, c.owner, program.AccountID, name)
				}
			}}
		if program.Installed == "no" {
			item.Detail = "Not installed"
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		items = append(items, ui.ContextMenuItem{ID: "own/add", Label: name, Mark: m.sourceLogo(entry.Source), Detail: "Add its account", Action: m.openApplicationAccounts})
	}
	return items
}

type ownProgramMsg struct {
	owner shellport.Workspace
	name  string
	err   error
}

func (m *App) continueInOwnProgram(port shellport.HistoryContinuation, owner *workspace.Session, account, name string) tea.Cmd {
	msg := ownProgramMsg{owner: m.ws, name: name}
	request := workspace.HistoryContinuationRequest{SessionID: owner.SessionID, AccountID: account, Model: session.AgentDefaultModel, Original: true, ExpectedRevision: owner.SettingsRevision()}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		_, msg.err = port.SetHistoryContinuation(ctx, request)
		return msg
	})
}

func (m *App) applyOwnProgram(msg ownProgramMsg) {
	if msg.owner != m.ws {
		return
	}
	if msg.err != nil {
		m.Feedback.NotifyErrorDetail("This chat cannot go on in the session of "+msg.name+". It changed there, or "+msg.name+" is not ready. The chat goes on in Crude as before.", msg.err.Error())
		return
	}
	m.refreshAllSessionSettingsProjections()
	m.Feedback.NotifyInfo("Your next message goes on in the session of " + msg.name + ".")
}
